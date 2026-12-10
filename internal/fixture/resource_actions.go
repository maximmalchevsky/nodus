package fixture

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// EnableResourceActionScenarios enables writes only in the synthetic API.
func (f *FakeK8sServer) EnableResourceActionScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resourceActionScenarios = true
}

func (f *FakeK8sServer) handleActionFixture(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/api/v1/namespaces/apps/configmaps" {
		return f.handleExistingActionFixture(w, r)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.resourceActionScenarios {
		return false
	}
	var cm corev1.ConfigMap
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&cm) != nil || cm.Kind != "ConfigMap" || cm.APIVersion != "v1" || cm.Namespace != "apps" || !strings.HasPrefix(cm.Name, "action-demo-") {
		apiFixtureStatus(w, http.StatusBadRequest)
		return true
	}
	for _, current := range f.configMaps {
		if current.Namespace == cm.Namespace && current.Name == cm.Name {
			apiFixtureStatus(w, http.StatusConflict)
			return true
		}
	}
	cm.UID = types.UID("fixture-" + cm.Name)
	cm.CreationTimestamp = metav1.Now()
	cm.ResourceVersion = strconv.Itoa(2000 + len(f.configMaps))
	if r.URL.Query().Get("dryRun") != "All" {
		f.configMaps = append(f.configMaps, cm)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(cm)
	return true
}
