package kube

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndValidateSecurityRestrictions(t *testing.T) {
	// 1. Exec plugin rejection
	execYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
users:
- name: test-user
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: /bin/sh
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err := ParseAndValidate([]byte(execYaml), SourceUpload, nil)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if len(parsed.Contexts) != 1 || parsed.Contexts[0].Supported {
		t.Fatalf("expected exec context to be unsupported, got %+v", parsed.Contexts)
	}
	if !strings.Contains(parsed.Contexts[0].Reason, "Exec") {
		t.Errorf("expected exec reason, got %s", parsed.Contexts[0].Reason)
	}

	// 2. External file reference in upload rejection
	fileRefYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
    certificate-authority: /etc/ssl/ca.crt
users:
- name: test-user
  user:
    token: secret-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(fileRefYaml), SourceUpload, nil)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected file reference to be unsupported in upload")
	}

	// 3. Userinfo in URL rejection and no credential leaking
	userinfoYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://secretuser:secretpass@127.0.0.1:6443
users:
- name: test-user
  user:
    token: secret-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(userinfoYaml), SourceUpload, nil)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected userinfo to be unsupported")
	}
	// Crucial check: summary.Server must NOT contain secretpass!
	if strings.Contains(parsed.Contexts[0].Server, "secretpass") || strings.Contains(parsed.Contexts[0].Server, "secretuser") {
		t.Fatalf("unsupported context preview leaked credentials: %s", parsed.Contexts[0].Server)
	}

	// 4. Plain http:// rejection
	httpYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: http://127.0.0.1:8080
users:
- name: test-user
  user:
    token: secret-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(httpYaml), SourceUpload, nil)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected plain http to be rejected")
	}
	if !strings.Contains(parsed.Contexts[0].Reason, "HTTPS is required") {
		t.Errorf("expected HTTPS required reason, got %s", parsed.Contexts[0].Reason)
	}

	// 5. Basic auth rejection even with token present
	basicAuthYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
users:
- name: test-user
  user:
    username: admin
    password: hardcoded-secret
    token: valid-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(basicAuthYaml), SourceUpload, nil)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected basic auth to be rejected even with token present")
	}
	if !strings.Contains(parsed.Contexts[0].Reason, "Basic authentication") {
		t.Errorf("expected basic auth reason, got %s", parsed.Contexts[0].Reason)
	}

	// 6. Query and fragment in server URL rejection
	queryUrlYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443/api?debug=true#fragment
users:
- name: test-user
  user:
    token: valid-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(queryUrlYaml), SourceUpload, nil)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected query/fragment to be rejected")
	}
}

func TestMountTraversalProtection(t *testing.T) {
	tempDir := t.TempDir()

	// Create valid CA file inside mount
	caPath := filepath.Join(tempDir, "valid-ca.crt")
	if err := os.WriteFile(caPath, []byte("-----BEGIN CERTIFICATE-----\nFAKECA\n-----END CERTIFICATE-----"), 0644); err != nil {
		t.Fatal(err)
	}

	mountRoot, err := os.OpenRoot(tempDir)
	if err != nil {
		t.Fatalf("OpenRoot failed: %v", err)
	}
	defer mountRoot.Close()

	// 1. Valid mount reference
	validYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
    certificate-authority: valid-ca.crt
users:
- name: test-user
  user:
    token: secret-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err := ParseAndValidate([]byte(validYaml), SourceMount, mountRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Contexts[0].Supported {
		t.Fatalf("expected valid mount context to be supported, got reason: %s", parsed.Contexts[0].Reason)
	}

	// 2. Path traversal attempt (..)
	traversalYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
    certificate-authority: ../../../etc/shadow
users:
- name: test-user
  user:
    token: secret-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(traversalYaml), SourceMount, mountRoot)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected path traversal in mount to be unsupported")
	}

	// 3. Absolute path attempt (/etc/ca.crt)
	absPathYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
    certificate-authority: /etc/ssl/certs/ca-certificates.crt
users:
- name: test-user
  user:
    token: secret-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(absPathYaml), SourceMount, mountRoot)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected absolute path in mount to be unsupported")
	}

	// 4. Oversize CA file rejection
	oversizeCAPath := filepath.Join(tempDir, "oversize.crt")
	oversizeData := bytes.Repeat([]byte("A"), MaxCertKeySize+100)
	if err := os.WriteFile(oversizeCAPath, oversizeData, 0644); err != nil {
		t.Fatal(err)
	}

	oversizeYaml := `
apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
    certificate-authority: oversize.crt
users:
- name: test-user
  user:
    token: secret-token
contexts:
- name: default
  context:
    cluster: test-cluster
    user: test-user
current-context: default
`
	parsed, err = ParseAndValidate([]byte(oversizeYaml), SourceMount, mountRoot)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Contexts[0].Supported {
		t.Fatalf("expected oversize CA file in mount to be unsupported")
	}
}

func TestSnapshotIsolationAndInsecureTLS(t *testing.T) {
	multiContextYaml := `
apiVersion: v1
kind: Config
clusters:
- name: cluster-1
  cluster:
    server: https://cluster1.example:6443
    insecure-skip-tls-verify: true
- name: cluster-2
  cluster:
    server: https://cluster2.example:6443
users:
- name: user-1
  user:
    token: token-1
- name: user-2
  user:
    token: token-2
contexts:
- name: ctx-1
  context:
    cluster: cluster-1
    user: user-1
- name: ctx-2
  context:
    cluster: cluster-2
    user: user-2
current-context: ctx-1
`
	parsed, err := ParseAndValidate([]byte(multiContextYaml), SourceUpload, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Contexts) != 2 {
		t.Fatalf("expected 2 contexts, got %d", len(parsed.Contexts))
	}

	// ctx-1 has insecure TLS, require confirmation
	_, err = BuildSnapshot(parsed.Config, "ctx-1", SourceUpload, nil, false)
	if err == nil || !strings.Contains(err.Error(), "INSECURE_TLS_CONFIRMATION_REQUIRED") {
		t.Fatalf("expected INSECURE_TLS_CONFIRMATION_REQUIRED error, got %v", err)
	}

	// With confirmation, snapshot succeeds
	snapBytes, err := BuildSnapshot(parsed.Config, "ctx-1", SourceUpload, nil, true)
	if err != nil {
		t.Fatalf("expected BuildSnapshot to succeed with confirmation: %v", err)
	}

	// Snapshot should ONLY contain ctx-1 and cluster-1, NOT cluster-2 or user-2
	snapStr := string(snapBytes)
	if strings.Contains(snapStr, "cluster-2") || strings.Contains(snapStr, "user-2") || strings.Contains(snapStr, "token-2") {
		t.Fatalf("snapshot leaked credentials from other contexts: %s", snapStr)
	}
}

func TestSnapshotPreservesTLSServerName(t *testing.T) {
	tlsServerNameYaml := `
apiVersion: v1
kind: Config
clusters:
- name: cluster-tls
  cluster:
    server: https://192.168.1.100:6443
    tls-server-name: k8s.myhomelab.test
    certificate-authority-data: Y2EtZGF0YQ==
users:
- name: user-tls
  user:
    token: token-tls
contexts:
- name: ctx-tls
  context:
    cluster: cluster-tls
    user: user-tls
current-context: ctx-tls
`
	parsed, err := ParseAndValidate([]byte(tlsServerNameYaml), SourceUpload, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapBytes, err := BuildSnapshot(parsed.Config, "ctx-tls", SourceUpload, nil, false)
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if !strings.Contains(string(snapBytes), "tls-server-name: k8s.myhomelab.test") {
		t.Errorf("expected snapshot YAML to contain tls-server-name: k8s.myhomelab.test, got: %s", string(snapBytes))
	}
}

func TestVaultSecurityAndPermissions(t *testing.T) {
	tempDir := t.TempDir()
	vaultDir := filepath.Join(tempDir, "vault")

	v, err := NewVault(vaultDir)
	if err != nil {
		t.Fatal(err)
	}

	dirInfo, err := os.Stat(vaultDir)
	if err != nil {
		t.Fatal(err)
	}
	// Check directory permissions 0700
	if perm := dirInfo.Mode().Perm(); perm != 0700 {
		t.Errorf("expected vault dir perm 0700, got %o", perm)
	}

	// Traversal attempt in clusterID must be rejected
	_, err = v.SaveCredentials("../evil-cluster", []byte("evil"))
	if err == nil {
		t.Fatalf("expected path traversal in clusterID to be rejected")
	}

	_, err = v.SaveCredentials("cluster/slash", []byte("evil"))
	if err == nil {
		t.Fatalf("expected slash in clusterID to be rejected")
	}

	// Valid clusterID
	path, err := v.SaveCredentials("test-cluster-123", []byte("sample-data"))
	if err != nil {
		t.Fatal(err)
	}

	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Check file permissions 0600
	if perm := fileInfo.Mode().Perm(); perm != 0600 {
		t.Errorf("expected file perm 0600, got %o", perm)
	}

	readData, err := v.ReadCredentials("test-cluster-123")
	if err != nil {
		t.Fatal(err)
	}
	if string(readData) != "sample-data" {
		t.Errorf("unexpected content: %s", string(readData))
	}

	if err := v.DeleteCredentials("test-cluster-123"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.ReadCredentials("test-cluster-123"); err == nil {
		t.Errorf("expected error reading deleted credentials")
	}
}
