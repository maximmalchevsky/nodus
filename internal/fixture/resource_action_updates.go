package fixture

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// This opt-in handler writes only two synthetic targets. Ordinary fixtures and
// all other routes retain their usual behavior.
func (f *FakeK8sServer) handleExistingActionFixture(w http.ResponseWriter, r *http.Request) bool {
	const cmPrefix = "/api/v1/namespaces/apps/configmaps/"
	const deployment = "/apis/apps/v1/namespaces/apps/deployments/web-frontend"
	path := r.URL.Path
	cmName, cmPath := strings.CutPrefix(path, cmPrefix)
	cmPath = cmPath && strings.HasPrefix(cmName, "action-demo-") && !strings.Contains(cmName, "/") && (r.Method == http.MethodPatch || r.Method == http.MethodDelete)
	scale := path == deployment+"/scale" && (r.Method == http.MethodGet || r.Method == http.MethodPatch)
	restart := path == deployment && r.Method == http.MethodPatch
	if !cmPath && !scale && !restart {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.resourceActionScenarios {
		return false
	}
	if cmPath {
		for i := range f.configMaps {
			cm := &f.configMaps[i]
			if cm.Name != cmName || cm.Namespace != "apps" {
				continue
			}
			if r.Method == http.MethodDelete {
				var options metav1.DeleteOptions
				if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&options) != nil || options.Preconditions == nil || options.Preconditions.UID == nil || options.Preconditions.ResourceVersion == nil || options.PropagationPolicy == nil || *options.PropagationPolicy != metav1.DeletePropagationForeground {
					apiFixtureStatus(w, 400)
					return true
				}
				if *options.Preconditions.UID != cm.UID || *options.Preconditions.ResourceVersion != cm.ResourceVersion {
					apiFixtureStatus(w, 409)
					return true
				}
				if len(options.DryRun) == 0 {
					f.configMaps = append(f.configMaps[:i], f.configMaps[i+1:]...)
				}
				apiFixtureJSON(w, metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusSuccess})
				return true
			}
			next := cm.DeepCopy()
			if !applyFixtureActionPatch(w, r, cm, next) {
				return true
			}
			if r.URL.Query().Get("dryRun") != "All" {
				next.ResourceVersion = bumpActionRV(cm.ResourceVersion)
				*cm = *next
			}
			apiFixtureJSON(w, next)
			return true
		}
	} else {
		for i := range f.deployments {
			d := &f.deployments[i]
			if d.Name != "web-frontend" || d.Namespace != "apps" {
				continue
			}
			if scale {
				obj := autoscalingv1.Scale{TypeMeta: metav1.TypeMeta{APIVersion: "autoscaling/v1", Kind: "Scale"}, ObjectMeta: metav1.ObjectMeta{Name: d.Name, Namespace: d.Namespace, UID: d.UID, ResourceVersion: d.ResourceVersion}}
				if d.Spec.Replicas != nil {
					obj.Spec.Replicas = *d.Spec.Replicas
				}
				if r.Method == http.MethodGet {
					apiFixtureJSON(w, obj)
					return true
				}
				var next autoscalingv1.Scale
				if !applyFixtureActionPatch(w, r, &obj, &next) {
					return true
				}
				if r.URL.Query().Get("dryRun") != "All" {
					d.Spec.Replicas = &next.Spec.Replicas
					d.ResourceVersion = bumpActionRV(d.ResourceVersion)
					next.ResourceVersion = d.ResourceVersion
				}
				apiFixtureJSON(w, next)
				return true
			}
			next := d.DeepCopy()
			if !applyFixtureActionPatch(w, r, d, next) {
				return true
			}
			if r.URL.Query().Get("dryRun") != "All" {
				next.ResourceVersion = bumpActionRV(d.ResourceVersion)
				*d = *next
			}
			apiFixtureJSON(w, next)
			return true
		}
	}
	apiFixtureStatus(w, 404)
	return true
}

func applyFixtureActionPatch(w http.ResponseWriter, r *http.Request, current, next any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024*1024))
	if err != nil {
		apiFixtureStatus(w, 400)
		return false
	}
	patch, err := jsonpatch.DecodePatch(data)
	if err != nil {
		apiFixtureStatus(w, 400)
		return false
	}
	before, err := json.Marshal(current)
	if err != nil {
		apiFixtureStatus(w, 500)
		return false
	}
	after, err := patch.Apply(before)
	if err != nil {
		apiFixtureStatus(w, 409)
		return false
	}
	if json.Unmarshal(after, next) != nil {
		apiFixtureStatus(w, 400)
		return false
	}
	return true
}

func bumpActionRV(rv string) string { n, _ := strconv.Atoi(rv); return strconv.Itoa(n + 1) }
