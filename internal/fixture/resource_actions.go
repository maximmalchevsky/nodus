package fixture

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

// EnableResourceActionScenarios enables writes only in the synthetic API.
func (f *FakeK8sServer) EnableResourceActionScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resourceActionScenarios = true
}

func (f *FakeK8sServer) handleActionFixture(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost && r.URL.Path == "/apis/batch/v1/namespaces/apps/jobs" {
		return f.handleCreateJobFixture(w, r)
	}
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

func (f *FakeK8sServer) handleCreateJobFixture(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.resourceActionScenarios {
		return false
	}
	var job batchv1.Job
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&job) != nil ||
		(job.Kind != "" && job.Kind != "Job") ||
		(job.APIVersion != "" && job.APIVersion != "batch/v1") ||
		(job.Namespace != "" && job.Namespace != "apps") ||
		job.GenerateName != "" ||
		!strings.HasPrefix(job.Name, "manual-") ||
		len(validation.IsDNS1123Label(job.Name)) != 0 {
		apiFixtureStatus(w, http.StatusBadRequest)
		return true
	}
	for _, current := range f.jobs {
		if current.Namespace == "apps" && current.Name == job.Name {
			apiFixtureStatus(w, http.StatusConflict)
			return true
		}
	}
	job.TypeMeta = metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"}
	job.Namespace = "apps"
	job.UID = types.UID("fixture-job-" + job.Name)
	job.CreationTimestamp = metav1.Now()
	job.ResourceVersion = strconv.Itoa(3000 + len(f.jobs))
	if r.URL.Query().Get("dryRun") != "All" {
		f.jobs = append(f.jobs, job)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(job)
	return true
}
