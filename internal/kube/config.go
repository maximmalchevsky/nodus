package kube

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type SourceType string

const (
	SourceUpload SourceType = "upload"
	SourceMount  SourceType = "mount"

	MaxKubeconfigSize = 2 * 1024 * 1024 // 2MiB
	MaxCertKeySize    = 1 * 1024 * 1024 // 1MiB for CA/cert/key files
)

var validClusterIDRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type ContextSummary struct {
	Name        string `json:"name"`
	Server      string `json:"server"`
	AuthType    string `json:"authType"`
	InsecureTLS bool   `json:"insecureTLS"`
	Supported   bool   `json:"supported"`
	Reason      string `json:"reason"`
}

type ParsedConfig struct {
	Config    *clientcmdapi.Config
	Contexts  []ContextSummary
	Source    SourceType
	MountRoot *os.Root
}

// ParseAndValidate parses kubeconfig bytes and extracts validated context summaries.
func ParseAndValidate(data []byte, source SourceType, mountRoot *os.Root) (*ParsedConfig, error) {
	if len(data) == 0 {
		return nil, errors.New("kubeconfig data is empty")
	}
	if len(data) > MaxKubeconfigSize {
		return nil, errors.New("kubeconfig exceeds maximum size limit (2MiB)")
	}

	cfg, err := clientcmd.Load(data)
	if err != nil {
		return nil, fmt.Errorf("invalid kubeconfig YAML: %w", err)
	}

	if len(cfg.Contexts) == 0 {
		return nil, errors.New("kubeconfig contains no contexts")
	}

	var summaries []ContextSummary
	for ctxName, ctxObj := range cfg.Contexts {
		summary := inspectContext(ctxName, ctxObj, cfg, source, mountRoot)
		summaries = append(summaries, summary)
	}

	return &ParsedConfig{
		Config:    cfg,
		Contexts:  summaries,
		Source:    source,
		MountRoot: mountRoot,
	}, nil
}

func inspectContext(ctxName string, ctxObj *clientcmdapi.Context, cfg *clientcmdapi.Config, source SourceType, mountRoot *os.Root) ContextSummary {
	summary := ContextSummary{
		Name:      ctxName,
		Supported: false,
		AuthType:  "unsupported",
	}

	if ctxObj == nil {
		summary.Reason = "Context object is nil"
		return summary
	}

	cluster, hasCluster := cfg.Clusters[ctxObj.Cluster]
	if !hasCluster || cluster == nil {
		summary.Reason = fmt.Sprintf("Referenced cluster %q not found", ctxObj.Cluster)
		return summary
	}

	summary.InsecureTLS = cluster.InsecureSkipTLSVerify

	// Validate server URL BEFORE setting summary.Server to prevent leaking credentials
	u, err := url.Parse(cluster.Server)
	if err != nil || u.Scheme == "" || u.Host == "" {
		summary.Reason = "Invalid cluster server URL"
		return summary
	}
	if u.User != nil {
		summary.Reason = "Userinfo in cluster server URL is not allowed"
		return summary
	}
	if u.RawQuery != "" || u.Fragment != "" {
		summary.Reason = "Query parameters and fragments in cluster server URL are not allowed"
		return summary
	}
	if u.Scheme != "https" {
		summary.Reason = "Plain HTTP is not allowed; HTTPS is required"
		return summary
	}
	// Safe validated server URL
	summary.Server = u.String()

	authInfo, hasAuth := cfg.AuthInfos[ctxObj.AuthInfo]
	if !hasAuth || authInfo == nil {
		summary.Reason = fmt.Sprintf("Referenced user/authInfo %q not found", ctxObj.AuthInfo)
		return summary
	}

	// Forbid impersonation and proxy constructs
	if authInfo.Impersonate != "" || len(authInfo.ImpersonateGroups) > 0 || len(authInfo.ImpersonateUserExtra) > 0 {
		summary.Reason = "User impersonation constructs are forbidden"
		return summary
	}
	if cluster.ProxyURL != "" {
		summary.Reason = "ProxyURL constructs are forbidden"
		return summary
	}

	// Forbid basic authentication explicitly
	if authInfo.Username != "" || authInfo.Password != "" {
		summary.Reason = "Basic authentication (username/password) is not allowed"
		return summary
	}

	// Forbid dangerous auth mechanisms
	if authInfo.Exec != nil {
		summary.Reason = "Exec credential plugins are forbidden"
		return summary
	}
	if authInfo.AuthProvider != nil {
		summary.Reason = "Legacy auth-providers are forbidden"
		return summary
	}
	if authInfo.TokenFile != "" {
		summary.Reason = "TokenFile references are forbidden"
		return summary
	}

	// Check upload vs mount path references
	if source == SourceUpload {
		if cluster.CertificateAuthority != "" {
			summary.Reason = "External certificate-authority file references are not allowed in uploaded kubeconfig (use inline certificate-authority-data)"
			return summary
		}
		if authInfo.ClientCertificate != "" || authInfo.ClientKey != "" {
			summary.Reason = "External client certificate/key file references are not allowed in uploaded kubeconfig (use inline data)"
			return summary
		}
	} else if source == SourceMount {
		if mountRoot == nil {
			summary.Reason = "Mount root is missing for mounted configuration"
			return summary
		}
		// Validate external CA file if present
		if cluster.CertificateAuthority != "" {
			if _, err := SafeReadMountFile(mountRoot, cluster.CertificateAuthority, MaxCertKeySize); err != nil {
				summary.Reason = fmt.Sprintf("Cannot access certificate-authority file in mount: %v", err)
				return summary
			}
		}
		// Validate external cert/key files if present
		if authInfo.ClientCertificate != "" {
			if _, err := SafeReadMountFile(mountRoot, authInfo.ClientCertificate, MaxCertKeySize); err != nil {
				summary.Reason = fmt.Sprintf("Cannot access client-certificate file in mount: %v", err)
				return summary
			}
		}
		if authInfo.ClientKey != "" {
			if _, err := SafeReadMountFile(mountRoot, authInfo.ClientKey, MaxCertKeySize); err != nil {
				summary.Reason = fmt.Sprintf("Cannot access client-key file in mount: %v", err)
				return summary
			}
		}
	}

	// Check authentication type
	hasToken := authInfo.Token != ""
	hasCertData := len(authInfo.ClientCertificateData) > 0 && len(authInfo.ClientKeyData) > 0
	hasCertFiles := source == SourceMount && authInfo.ClientCertificate != "" && authInfo.ClientKey != ""

	if hasToken {
		summary.AuthType = "token"
		summary.Supported = true
		return summary
	}

	if hasCertData || hasCertFiles {
		summary.AuthType = "certificate"
		summary.Supported = true
		return summary
	}

	summary.AuthType = "unsupported"
	summary.Reason = "No supported authentication method found (requires token or client certificate)"
	return summary
}

// SafeReadMountFile reads a bounded regular file relative to mount root.
// Explicit policy: rejects absolute paths (starting with '/') and traversal ('..').
func SafeReadMountFile(root *os.Root, filePath string, maxBytes int64) ([]byte, error) {
	if root == nil {
		return nil, errors.New("mount root is nil")
	}
	if strings.HasPrefix(filePath, "/") {
		return nil, fmt.Errorf("absolute paths are not allowed in mount references: %q", filePath)
	}

	cleanPath := filepath.Clean(filePath)
	if strings.HasPrefix(cleanPath, "..") || strings.Contains(cleanPath, "/../") {
		return nil, fmt.Errorf("path traversal is not allowed: %q", filePath)
	}

	f, err := root.Open(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("open file %q in mount root: %w", cleanPath, err)
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat file %q: %w", cleanPath, err)
	}
	if !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("file %q is not a regular file", cleanPath)
	}
	if stat.Size() > maxBytes {
		return nil, fmt.Errorf("file %q exceeds size limit of %d bytes", cleanPath, maxBytes)
	}

	// Bounded read with limit reader
	limitReader := io.LimitReader(f, maxBytes+1)
	var buf bytes.Buffer
	n, err := io.Copy(&buf, limitReader)
	if err != nil {
		return nil, fmt.Errorf("read file %q: %w", cleanPath, err)
	}
	if n > maxBytes {
		return nil, fmt.Errorf("file %q exceeds size limit of %d bytes", cleanPath, maxBytes)
	}

	return buf.Bytes(), nil
}

// BuildSnapshot creates a minimal, isolated, self-contained kubeconfig YAML for the chosen context only.
func BuildSnapshot(cfg *clientcmdapi.Config, ctxName string, source SourceType, mountRoot *os.Root, confirmInsecureTLS bool) ([]byte, error) {
	ctxObj, ok := cfg.Contexts[ctxName]
	if !ok || ctxObj == nil {
		return nil, fmt.Errorf("context %q not found", ctxName)
	}

	clusterOrig, ok := cfg.Clusters[ctxObj.Cluster]
	if !ok || clusterOrig == nil {
		return nil, fmt.Errorf("cluster %q not found", ctxObj.Cluster)
	}

	authInfoOrig, ok := cfg.AuthInfos[ctxObj.AuthInfo]
	if !ok || authInfoOrig == nil {
		return nil, fmt.Errorf("authInfo %q not found", ctxObj.AuthInfo)
	}

	// Re-verify context validity
	summary := inspectContext(ctxName, ctxObj, cfg, source, mountRoot)
	if !summary.Supported {
		return nil, fmt.Errorf("selected context is unsupported: %s", summary.Reason)
	}

	if summary.InsecureTLS && !confirmInsecureTLS {
		return nil, errors.New("INSECURE_TLS_CONFIRMATION_REQUIRED")
	}

	// Build new self-contained cluster object
	newCluster := &clientcmdapi.Cluster{
		Server:                clusterOrig.Server,
		InsecureSkipTLSVerify: clusterOrig.InsecureSkipTLSVerify,
		TLSServerName:         clusterOrig.TLSServerName,
	}

	// Client-go TLS semantic assertion: when insecure-skip-tls-verify is true, CA data should not be specified
	if !newCluster.InsecureSkipTLSVerify {
		if len(clusterOrig.CertificateAuthorityData) > 0 {
			newCluster.CertificateAuthorityData = clusterOrig.CertificateAuthorityData
		} else if clusterOrig.CertificateAuthority != "" && source == SourceMount && mountRoot != nil {
			caData, err := SafeReadMountFile(mountRoot, clusterOrig.CertificateAuthority, MaxCertKeySize)
			if err != nil {
				return nil, fmt.Errorf("read CA file: %w", err)
			}
			newCluster.CertificateAuthorityData = caData
		}
	}

	// Build new self-contained authInfo object
	newAuthInfo := &clientcmdapi.AuthInfo{}
	if authInfoOrig.Token != "" {
		newAuthInfo.Token = authInfoOrig.Token
	}

	if len(authInfoOrig.ClientCertificateData) > 0 {
		newAuthInfo.ClientCertificateData = authInfoOrig.ClientCertificateData
	} else if authInfoOrig.ClientCertificate != "" && source == SourceMount && mountRoot != nil {
		certData, err := SafeReadMountFile(mountRoot, authInfoOrig.ClientCertificate, MaxCertKeySize)
		if err != nil {
			return nil, fmt.Errorf("read client cert: %w", err)
		}
		newAuthInfo.ClientCertificateData = certData
	}

	if len(authInfoOrig.ClientKeyData) > 0 {
		newAuthInfo.ClientKeyData = authInfoOrig.ClientKeyData
	} else if authInfoOrig.ClientKey != "" && source == SourceMount && mountRoot != nil {
		keyData, err := SafeReadMountFile(mountRoot, authInfoOrig.ClientKey, MaxCertKeySize)
		if err != nil {
			return nil, fmt.Errorf("read client key: %w", err)
		}
		newAuthInfo.ClientKeyData = keyData
	}

	snapshot := clientcmdapi.NewConfig()
	snapshot.Clusters[ctxObj.Cluster] = newCluster
	snapshot.AuthInfos[ctxObj.AuthInfo] = newAuthInfo
	snapshot.Contexts[ctxName] = &clientcmdapi.Context{
		Cluster:   ctxObj.Cluster,
		AuthInfo:  ctxObj.AuthInfo,
		Namespace: ctxObj.Namespace,
	}
	snapshot.CurrentContext = ctxName

	yamlData, err := clientcmd.Write(*snapshot)
	if err != nil {
		return nil, fmt.Errorf("serialize snapshot kubeconfig: %w", err)
	}

	return yamlData, nil
}
