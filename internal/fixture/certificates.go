package fixture

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
)

func (f *FakeK8sServer) EnableCertificateScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.ingresses {
		if f.ingresses[i].Namespace == "apps" && f.ingresses[i].Name == "web-ingress" {
			f.ingresses[i].Spec.TLS = []networkingv1.IngressTLS{{Hosts: []string{"example.local"}, SecretName: "web-tls"}}
		}
	}
	f.certificateScenarios.Store(true)
}

func (f *FakeK8sServer) handleCertificateFixture(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/apis/cert-manager.io/v1/namespaces/"
	if !f.certificateScenarios.Load() || r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, prefix) || !strings.HasSuffix(r.URL.Path, "/certificates") {
		return false
	}
	ns := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), "/certificates")
	w.Header().Set("Content-Type", "application/json")
	if ns == "forbidden" {
		w.WriteHeader(403)
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": 403})
		return true
	}
	if ns == "kube-system" {
		http.NotFound(w, r)
		return true
	}
	now := time.Now().UTC().Truncate(time.Second)
	item := func(name, secret string, expiry, renewal time.Time, ready string) map[string]any {
		status := map[string]any{"conditions": []map[string]any{{"type": "Ready", "status": ready, "observedGeneration": 1}}}
		if !expiry.IsZero() {
			status["notAfter"] = expiry
		}
		if !renewal.IsZero() {
			status["renewalTime"] = renewal
			status["conditions"] = append(status["conditions"].([]map[string]any), map[string]any{"type": "Issuing", "status": "True", "observedGeneration": 1})
		}
		return map[string]any{"metadata": map[string]any{"name": name, "namespace": ns, "generation": 1}, "spec": map[string]any{"secretName": secret}, "status": status}
	}
	rows := []map[string]any{}
	if ns == "apps" {
		rows = append(rows, item("pending-cert", "pending-tls", time.Time{}, time.Time{}, "False"), item("web-cert", "web-tls", now.Add(96*time.Hour), now.Add(24*time.Hour), "True"), item("expired-cert", "expired-tls", now.Add(-time.Hour), time.Time{}, "False"))
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "cert-manager.io/v1", "kind": "CertificateList", "metadata": map[string]any{}, "items": rows})
	return true
}
