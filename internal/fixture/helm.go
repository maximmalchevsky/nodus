package fixture

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
)

// EnableHelmScenarios adds fictional Helm Secret records for isolated Helm lifecycle tests.
func (f *FakeK8sServer) EnableHelmScenarios() {
	f.EnableAPIDiscoveryScenarios()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.secrets {
		if s.Type == "helm.sh/release.v1" {
			return
		}
	}
	f.helmScenarios.Store(true)
	for _, r := range []struct {
		ns, name, chart, status string
		revisions               int
	}{
		{"apps", "gateway", "edge-proxy", "deployed", 4},
		{"default", "gateway", "edge-proxy", "deployed", 2},
		{"apps", "orders", "worker", "failed", 3},
		{"apps", "search", "indexer", "pending-upgrade", 2},
		{"kube-system", "metrics", "metrics-server", "deployed", 1},
		{"default", "demo-cache", "redis", "uninstalled", 2},
	} {
		if r.status != "uninstalled" {
			f.configMaps = append(f.configMaps, corev1.ConfigMap{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
				ObjectMeta: metav1.ObjectMeta{Name: r.name + "-settings", Namespace: r.ns, UID: types.UID("fixture-cm-" + r.ns + "-" + r.name), ResourceVersion: "1", Labels: map[string]string{"app.kubernetes.io/managed-by": "Helm"}, Annotations: map[string]string{"meta.helm.sh/release-name": r.name, "meta.helm.sh/release-namespace": r.ns}},
				Data:       map[string]string{"mode": "fixture-only", "revision": strconv.Itoa(r.revisions)},
			})
		}
		for v := 1; v <= r.revisions; v++ {
			status := "superseded"
			if r.revisions == v {
				status = r.status
			}
			stamp := time.Now().UTC().Add(-time.Duration((r.revisions-v)*24+v) * time.Hour)
			name := fmt.Sprintf("sh.helm.release.v1.%s.v%d", r.name, v)
			meta := map[string]any{"apiVersion": "v2", "name": r.chart, "version": fmt.Sprintf("1.%d.0", v), "appVersion": fmt.Sprintf("2.%d.1", v)}
			manifest := fmt.Sprintf("---\n# Source: %s/templates/configmap.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s-settings\n  namespace: %s\ndata:\n  mode: fixture-only\n  revision: %q\n", r.chart, r.name, r.ns, strconv.Itoa(v))
			record := map[string]any{"name": r.name, "namespace": r.ns, "version": v, "chart": map[string]any{"metadata": meta},
				"info":   map[string]any{"status": status, "last_deployed": stamp, "first_deployed": stamp.Add(-96 * time.Hour), "description": "Synthetic release"},
				"config": map[string]any{"replicaCount": v, "mode": "synthetic-values-only"}, "manifest": manifest}
			var b bytes.Buffer
			z := gzip.NewWriter(&b)
			_ = json.NewEncoder(z).Encode(record)
			_ = z.Close()
			f.secrets = append(f.secrets, corev1.Secret{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
				ObjectMeta: metav1.ObjectMeta{Namespace: r.ns, Name: name, UID: types.UID(r.ns + "-" + name), ResourceVersion: strconv.Itoa(len(f.secrets) + 1), CreationTimestamp: metav1.NewTime(stamp), Labels: map[string]string{"owner": "helm", "name": r.name, "version": strconv.Itoa(v), "status": status}},
				Type:       "helm.sh/release.v1", Data: map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(b.Bytes()))},
			})
		}
	}
}

// Limit the synthetic Helm driver to its own release records and demo ConfigMaps.
func (f *FakeK8sServer) handleHelmWrite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == "GET" || r.Method == "HEAD" || !strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	ns := parts[0]
	f.mu.Lock()
	defer f.mu.Unlock()
	if parts[1] == "configmaps" && len(parts) == 3 && strings.HasSuffix(parts[2], "-settings") {
		for j, cm := range f.configMaps {
			if cm.Namespace != ns || cm.Name != parts[2] || !strings.HasPrefix(string(cm.UID), "fixture-cm-") {
				continue
			}
			if r.Method == "DELETE" {
				f.configMaps = slices.Delete(f.configMaps, j, j+1)
				apiFixtureJSON(w, metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Success"})
				return true
			}
			if r.Method == "PATCH" {
				var patch struct{ Data map[string]string }
				if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&patch) != nil {
					apiFixtureStatus(w, 400)
					return true
				}
				if v := patch.Data["revision"]; v != "" {
					cm.Data["revision"] = v
				}
				rv, _ := strconv.Atoi(cm.ResourceVersion)
				cm.ResourceVersion = strconv.Itoa(rv + 1)
				f.configMaps[j] = cm
				apiFixtureJSON(w, cm)
				return true
			}
		}
		return false
	}
	if parts[1] != "secrets" {
		return false
	}
	if r.Method != "POST" && r.Method != "PUT" {
		apiFixtureStatus(w, 405)
		return true
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		apiFixtureStatus(w, 400)
		return true
	}
	var secret corev1.Secret
	if _, _, err := scheme.Codecs.UniversalDeserializer().Decode(payload, nil, &secret); err != nil ||
		secret.Type != "helm.sh/release.v1" || secret.Labels["owner"] != "helm" || !strings.HasPrefix(secret.Name, "sh.helm.release.v1.") ||
		(secret.Namespace != "" && secret.Namespace != ns) || (len(parts) == 3 && parts[2] != secret.Name) {
		apiFixtureStatus(w, 400)
		return true
	}
	secret.Namespace = ns
	secret.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"}
	index := slices.IndexFunc(f.secrets, func(s corev1.Secret) bool { return s.Namespace == ns && s.Name == secret.Name })
	if r.Method == "POST" {
		if index >= 0 {
			apiFixtureStatus(w, 409)
			return true
		}
		secret.UID = types.UID(ns + "-" + secret.Name)
		secret.ResourceVersion = strconv.Itoa(len(f.secrets) + 1)
		secret.CreationTimestamp = metav1.Now()
		f.secrets = append(f.secrets, secret)
	} else {
		if index < 0 {
			apiFixtureStatus(w, 404)
			return true
		}
		prior := f.secrets[index]
		secret.UID = prior.UID
		rv, _ := strconv.Atoi(prior.ResourceVersion)
		secret.ResourceVersion = strconv.Itoa(rv + 1)
		secret.CreationTimestamp = prior.CreationTimestamp
		f.secrets[index] = secret
	}
	apiFixtureJSON(w, secret)
	return true
}
