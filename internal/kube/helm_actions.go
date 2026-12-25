package kube

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	api "k8s.io/client-go/tools/clientcmd/api"

	"nodus/internal/security"
)

type HelmIntent struct {
	Action      string        `json:"action"`
	Current     HelmIdentity  `json:"current"`
	Target      *HelmIdentity `json:"target"`
	ChartBase64 string        `json:"chartBase64,omitempty"`
	ValuesYAML  string        `json:"valuesYaml,omitempty"`
}

// PreparedHelmIntent holds validated Helm operation inputs without logging or
// persisting chart archives or values overrides outside an active invocation.
type PreparedHelmIntent struct {
	intent     HelmIntent
	chartBytes []byte
	hasValues  bool
}

func PrepareHelmIntent(i HelmIntent) (*PreparedHelmIntent, error) {
	cur, t := i.Current, i.Target
	switch i.Action {
	case "rollback":
		if i.ChartBase64 != "" || i.ValuesYAML != "" {
			return nil, workloadInvalid("Rollback does not accept chart or values overrides")
		}
		if !cur.valid() || t == nil || !t.valid() || t.Namespace != cur.Namespace || t.Name != cur.Name || t.Revision >= cur.Revision {
			return nil, workloadInvalid("Select an earlier revision of this release")
		}
		return &PreparedHelmIntent{intent: i}, nil
	case "uninstall":
		if i.ChartBase64 != "" || i.ValuesYAML != "" {
			return nil, workloadInvalid("Uninstall does not accept chart or values overrides")
		}
		if !cur.valid() {
			return nil, workloadInvalid("Invalid Helm release")
		}
		if t != nil {
			return nil, workloadInvalid("Unexpected uninstall target")
		}
		return &PreparedHelmIntent{intent: i}, nil
	case "install":
		if !cur.validInstall() {
			return nil, workloadInvalid("Install requires a valid release name and namespace with revision 0 and empty uid/resourceVersion")
		}
		if t != nil {
			return nil, workloadInvalid("Unexpected install target")
		}
		chartBytes, err := DecodeAndValidateHelmChart(i.ChartBase64)
		if err != nil {
			return nil, err
		}
		hasValues, err := ValidateHelmValuesYAML(i.ValuesYAML)
		if err != nil {
			return nil, err
		}
		return &PreparedHelmIntent{intent: i, chartBytes: chartBytes, hasValues: hasValues}, nil
	case "upgrade":
		if !cur.valid() {
			return nil, workloadInvalid("Invalid Helm release")
		}
		if t != nil {
			return nil, workloadInvalid("Unexpected upgrade target")
		}
		chartBytes, err := DecodeAndValidateHelmChart(i.ChartBase64)
		if err != nil {
			return nil, err
		}
		hasValues, err := ValidateHelmValuesYAML(i.ValuesYAML)
		if err != nil {
			return nil, err
		}
		return &PreparedHelmIntent{intent: i, chartBytes: chartBytes, hasValues: hasValues}, nil
	default:
		return nil, workloadInvalid("Unsupported Helm operation")
	}
}

// BindingHash produces a collision-free SHA-256 digest covering the action,
// release identity, optional target identity, chartBase64, and exact values YAML
// bytes without retaining those payloads in preview storage. Because chartBase64
// is validated with strict canonical base64 and no whitespace, it binds the exact
// decoded chart bytes 1:1.
func (i HelmIntent) BindingHash() [sha256.Size]byte {
	h := sha256.New()
	writeLenString := func(s string) {
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
		h.Write(lenBuf[:])
		h.Write([]byte(s))
	}
	writeIdentity := func(id HelmIdentity) {
		writeLenString(id.Namespace)
		writeLenString(id.Name)
		writeLenString(strconv.Itoa(id.Revision))
		writeLenString(id.UID)
		writeLenString(id.ResourceVersion)
	}
	writeLenString(i.Action)
	writeIdentity(i.Current)
	if i.Target != nil {
		h.Write([]byte{1})
		writeIdentity(*i.Target)
	} else {
		h.Write([]byte{0})
	}
	writeLenString(i.ChartBase64)
	writeLenString(i.ValuesYAML)
	var out [sha256.Size]byte
	h.Sum(out[:0])
	return out
}

func (p *PreparedHelmIntent) BindingHash() [sha256.Size]byte {
	return p.intent.BindingHash()
}

func ValidateHelmBinary(ctx context.Context, binary string) error {
	if !filepath.IsAbs(binary) {
		return errors.New("--helm-binary must be an absolute path")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version", "--short")
	cmd.Env = []string{"HELM_NO_PLUGINS=1"}
	version, err := cmd.Output()
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(version)), "v4.") {
		return errors.New("--helm-binary must point to a working Helm 4 executable")
	}
	return nil
}

func (p *PreparedHelmIntent) arguments(preview bool, chartPath, valuesPath string) ([]string, error) {
	i := p.intent
	cur, t := i.Current, i.Target
	var args []string
	switch i.Action {
	case "rollback":
		if !cur.valid() || t == nil || !t.valid() || t.Namespace != cur.Namespace || t.Name != cur.Name || t.Revision >= cur.Revision {
			return nil, workloadInvalid("Select an earlier revision of this release")
		}
		args = []string{"rollback", cur.Name, strconv.Itoa(t.Revision), "--history-max=0"}
		if preview {
			args = append(args, "--dry-run=server")
		}
	case "uninstall":
		if !cur.valid() || t != nil {
			return nil, workloadInvalid("Unexpected uninstall target")
		}
		args = []string{"uninstall", cur.Name, "--keep-history"}
		if preview {
			args = append(args, "--dry-run")
		}
	case "install":
		if !cur.validInstall() || t != nil || chartPath == "" {
			return nil, workloadInvalid("Invalid Helm install operation")
		}
		args = []string{"install", cur.Name, chartPath, "--skip-crds"}
		if preview {
			args = append(args, "--dry-run=server")
		}
		if valuesPath != "" {
			args = append(args, "--values", valuesPath)
		}
	case "upgrade":
		if !cur.valid() || t != nil || chartPath == "" {
			return nil, workloadInvalid("Invalid Helm upgrade operation")
		}
		args = []string{"upgrade", cur.Name, chartPath, "--reuse-values", "--skip-crds", "--history-max=0"}
		if preview {
			args = append(args, "--dry-run=server")
		}
		if valuesPath != "" {
			args = append(args, "--values", valuesPath)
		}
	default:
		return nil, workloadInvalid("Unsupported Helm operation")
	}
	return append(args, "--no-hooks", "--timeout=15s", "--namespace", cur.Namespace), nil
}

func (c *K8sClient) RunHelm(ctx context.Context, binary string, i HelmIntent, preview bool) error {
	prepared, err := PrepareHelmIntent(i)
	if err != nil {
		return err
	}
	return c.RunPreparedHelm(ctx, binary, prepared, preview)
}

func (c *K8sClient) RunPreparedHelm(ctx context.Context, binary string, p *PreparedHelmIntent, preview bool) error {
	if p == nil {
		return workloadInvalid("Unsupported Helm operation")
	}
	i := p.intent
	switch i.Action {
	case "install":
		history, err := c.helmHistory(ctx, i.Current.Namespace, i.Current.Name)
		if err != nil {
			return err
		}
		if len(history) != 0 {
			return helmConflict()
		}
	case "upgrade":
		history, err := c.helmHistory(ctx, i.Current.Namespace, i.Current.Name)
		if err != nil {
			return err
		}
		if len(history) == 0 {
			return helmConflict()
		}
		head := history[0]
		if head.HelmIdentity != i.Current || (head.Status != "deployed" && head.Status != "failed") {
			return helmConflict()
		}
	default:
		history, _, err := c.HelmReleases(ctx, i.Current.Namespace, i.Current.Name)
		if err != nil {
			return err
		}
		if len(history) == 0 {
			return helmConflict()
		}
		head := history[0]
		if head.HelmIdentity != i.Current || (head.Status != "deployed" && head.Status != "failed") {
			return helmConflict()
		}
		if i.Target != nil {
			ok := false
			for _, r := range history {
				if r.HelmIdentity == *i.Target && (r.Status == "deployed" || r.Status == "superseded") {
					ok = true
					break
				}
			}
			if !ok {
				return helmConflict()
			}
		}
	}
	return c.helmExecPrepared(ctx, binary, p, preview)
}

// Generate a single-context kubeconfig from the imported snapshot. Never
// inherit the host's KUBECONFIG, Helm plugins, credentials or driver settings.
func (c *K8sClient) helmExecPrepared(ctx context.Context, binary string, p *PreparedHelmIntent, preview bool) error {
	if !filepath.IsAbs(binary) {
		return workloadInvalid("Missing Helm executable")
	}
	cfg := c.restConfig
	if !strings.HasPrefix(cfg.Host, "https://") || (cfg.BearerToken == "" && (len(cfg.CertData) == 0 || len(cfg.KeyData) == 0)) {
		return workloadInvalid("Helm requires a self-contained HTTPS connection")
	}
	local := api.NewConfig()
	local.CurrentContext = "nodus"
	local.Contexts["nodus"] = &api.Context{Cluster: "nodus", AuthInfo: "nodus"}
	local.Clusters["nodus"] = &api.Cluster{Server: cfg.Host, CertificateAuthorityData: cfg.CAData, InsecureSkipTLSVerify: cfg.Insecure, TLSServerName: cfg.ServerName}
	local.AuthInfos["nodus"] = &api.AuthInfo{Token: cfg.BearerToken, ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData}
	data, err := clientcmd.Write(*local)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "nodus-helm-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = os.Chmod(dir, 0700); err != nil {
		return err
	}
	kubeconfigPath := filepath.Join(dir, "config")
	if err = os.WriteFile(kubeconfigPath, data, 0600); err != nil {
		return err
	}
	var chartPath, valuesPath string
	if len(p.chartBytes) > 0 {
		chartPath = filepath.Join(dir, "chart.tgz")
		if err = os.WriteFile(chartPath, p.chartBytes, 0600); err != nil {
			return err
		}
	}
	if p.hasValues {
		valuesPath = filepath.Join(dir, "values.yaml")
		if err = os.WriteFile(valuesPath, []byte(p.intent.ValuesYAML), 0600); err != nil {
			return err
		}
	}
	args, err := p.arguments(preview, chartPath, valuesPath)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, binary, append(args, "--kubeconfig", kubeconfigPath, "--kube-context", "nodus")...)
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + dir,
		"TMPDIR=" + dir,
		"HELM_NO_PLUGINS=1",
		"HELM_DRIVER=secret",
		"HELM_CACHE_HOME=" + dir,
		"HELM_CONFIG_HOME=" + dir,
		"HELM_DATA_HOME=" + dir,
		"HELM_REPOSITORY_CONFIG=" + filepath.Join(dir, "repositories.yaml"),
		"HELM_REPOSITORY_CACHE=" + filepath.Join(dir, "repository"),
		"HELM_REGISTRY_CONFIG=" + filepath.Join(dir, "registry.json"),
		"XDG_CACHE_HOME=" + dir,
		"XDG_CONFIG_HOME=" + dir,
		"XDG_DATA_HOME=" + dir,
		"KUBECONFIG=" + kubeconfigPath,
	}
	// Helm output may contain secret data. Never forward it to logs or the browser.
	if err := cmd.Run(); err != nil {
		if preview {
			return security.NewAPIError(422, "HELM_PREVIEW_FAILED", "Helm dry run failed. Check the release and Kubernetes permissions.")
		}
		return security.NewAPIError(502, "HELM_RESULT_UNKNOWN", "Helm did not confirm completion. Refresh history before retrying.")
	}
	return nil
}
