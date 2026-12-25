package fixture

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var (
	bulkDeploymentNames  = []string{"bulk-worker-a", "bulk-worker-b"}
	bulkStatefulSetNames = []string{"bulk-state-a", "bulk-state-b"}
)

func isBulkDeploymentName(name string) bool  { return slices.Contains(bulkDeploymentNames, name) }
func isBulkStatefulSetName(name string) bool { return slices.Contains(bulkStatefulSetNames, name) }

// EnableBulkWorkloadScenarios appends 2 scalable/restartable Deployments and
// 2 StatefulSets in apps for opt-in bulk workload tests. Pair with
// EnableResourceActionScenarios to permit /scale and restart patches.
func (f *FakeK8sServer) EnableBulkWorkloadScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := metav1.Now()
	for _, spec := range []struct {
		name, uid, rv string
		replicas      int32
	}{
		{"bulk-worker-a", "bulk-deploy-uid-01", "2900", 2},
		{"bulk-worker-b", "bulk-deploy-uid-02", "2950", 1},
	} {
		if slices.ContainsFunc(f.deployments, func(d appsv1.Deployment) bool { return d.Namespace == "apps" && d.Name == spec.name }) {
			continue
		}
		replicas := spec.replicas
		f.deployments = append(f.deployments, appsv1.Deployment{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              spec.name,
				Namespace:         "apps",
				UID:               types.UID(spec.uid),
				CreationTimestamp: now,
				ResourceVersion:   spec.rv,
				Generation:        1,
				Labels:            map[string]string{"app": spec.name},
			},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": spec.name}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": spec.name}},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "worker", Image: "ghcr.io/nodus/worker:v1.0"}},
					},
				},
			},
			Status: appsv1.DeploymentStatus{
				ObservedGeneration: 1,
				Replicas:           replicas,
				ReadyReplicas:      replicas,
				AvailableReplicas:  replicas,
				UpdatedReplicas:    replicas,
			},
		})
	}
	for _, spec := range []struct {
		name, uid, rv string
		replicas      int32
	}{
		{"bulk-state-a", "bulk-sts-uid-01", "3100", 2},
		{"bulk-state-b", "bulk-sts-uid-02", "3150", 1},
	} {
		if slices.ContainsFunc(f.statefulSets, func(ss appsv1.StatefulSet) bool { return ss.Namespace == "apps" && ss.Name == spec.name }) {
			continue
		}
		replicas := spec.replicas
		f.statefulSets = append(f.statefulSets, appsv1.StatefulSet{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
			ObjectMeta: metav1.ObjectMeta{
				Name:              spec.name,
				Namespace:         "apps",
				UID:               types.UID(spec.uid),
				CreationTimestamp: now,
				ResourceVersion:   spec.rv,
				Generation:        1,
				Labels:            map[string]string{"app": spec.name},
			},
			Spec: appsv1.StatefulSetSpec{
				Replicas:       &replicas,
				ServiceName:    spec.name,
				UpdateStrategy: appsv1.StatefulSetUpdateStrategy{Type: appsv1.RollingUpdateStatefulSetStrategyType},
				Selector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": spec.name}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": spec.name}},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "state", Image: "ghcr.io/nodus/state:v1.0"}},
					},
				},
			},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 1,
				Replicas:           replicas,
				ReadyReplicas:      replicas,
				CurrentReplicas:    replicas,
				UpdatedReplicas:    replicas,
			},
		})
	}
}

func parseWorkloadActionTarget(method, path string) (resource, name string, scale, ok bool) {
	const (
		deploymentsPrefix = "/apis/apps/v1/namespaces/apps/deployments/"
		statefulPrefix    = "/apis/apps/v1/namespaces/apps/statefulsets/"
	)
	if rest, matched := strings.CutPrefix(path, deploymentsPrefix); matched {
		resource = "deployments"
		name, scale = strings.CutSuffix(rest, "/scale")
		if name == "" || strings.Contains(name, "/") || (name != "web-frontend" && !isBulkDeploymentName(name)) {
			return "", "", false, false
		}
	} else if rest, matched := strings.CutPrefix(path, statefulPrefix); matched {
		resource = "statefulsets"
		name, scale = strings.CutSuffix(rest, "/scale")
		if name == "" || strings.Contains(name, "/") || !isBulkStatefulSetName(name) {
			return "", "", false, false
		}
	} else {
		return "", "", false, false
	}
	if (scale && (method == http.MethodGet || method == http.MethodPatch)) || (!scale && method == http.MethodPatch) {
		return resource, name, scale, true
	}
	return "", "", false, false
}

// This opt-in handler writes only synthetic action targets. Ordinary fixtures
// and all other routes retain their usual behavior.
func (f *FakeK8sServer) handleExistingActionFixture(w http.ResponseWriter, r *http.Request) bool {
	const cmPrefix = "/api/v1/namespaces/apps/configmaps/"
	path := r.URL.Path
	cmName, cmPath := strings.CutPrefix(path, cmPrefix)
	cmPath = cmPath && strings.HasPrefix(cmName, "action-demo-") && !strings.Contains(cmName, "/") && (r.Method == http.MethodPatch || r.Method == http.MethodDelete)
	resource, workloadName, scale, workloadPath := parseWorkloadActionTarget(r.Method, path)
	if !cmPath && !workloadPath {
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
	} else if resource == "deployments" {
		for i := range f.deployments {
			d := &f.deployments[i]
			if d.Name != workloadName || d.Namespace != "apps" {
				continue
			}
			if d.Name != "web-frontend" && !strings.HasPrefix(string(d.UID), "bulk-deploy-uid-") {
				continue
			}
			if scale {
				handleScaleAction(w, r, d.Name, d.Namespace, d.UID, &d.ResourceVersion, &d.Spec.Replicas)
				return true
			}
			// Unmarshal into a fresh struct so replaced nested maps/fields are not merged with prior values.
			var next appsv1.Deployment
			if !applyFixtureActionPatch(w, r, d, &next) {
				return true
			}
			if r.URL.Query().Get("dryRun") != "All" {
				next.ResourceVersion = bumpActionRV(d.ResourceVersion)
				*d = next
			}
			apiFixtureJSON(w, next)
			return true
		}
	} else if resource == "statefulsets" {
		for i := range f.statefulSets {
			ss := &f.statefulSets[i]
			if ss.Name != workloadName || ss.Namespace != "apps" || !strings.HasPrefix(string(ss.UID), "bulk-sts-uid-") {
				continue
			}
			if scale {
				handleScaleAction(w, r, ss.Name, ss.Namespace, ss.UID, &ss.ResourceVersion, &ss.Spec.Replicas)
				return true
			}
			var next appsv1.StatefulSet
			if !applyFixtureActionPatch(w, r, ss, &next) {
				return true
			}
			if r.URL.Query().Get("dryRun") != "All" {
				next.ResourceVersion = bumpActionRV(ss.ResourceVersion)
				*ss = next
			}
			apiFixtureJSON(w, next)
			return true
		}
	}
	apiFixtureStatus(w, 404)
	return true
}

func handleScaleAction(w http.ResponseWriter, r *http.Request, name, ns string, uid types.UID, rv *string, replicas **int32) {
	obj := autoscalingv1.Scale{
		TypeMeta:   metav1.TypeMeta{APIVersion: "autoscaling/v1", Kind: "Scale"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: uid, ResourceVersion: *rv},
	}
	if *replicas != nil {
		obj.Spec.Replicas = **replicas
	}
	if r.Method == http.MethodGet {
		apiFixtureJSON(w, obj)
		return
	}
	var next autoscalingv1.Scale
	if !applyFixtureActionPatch(w, r, &obj, &next) {
		return
	}
	if r.URL.Query().Get("dryRun") != "All" {
		val := next.Spec.Replicas
		*replicas = &val
		*rv = bumpActionRV(*rv)
		next.ResourceVersion = *rv
	}
	apiFixtureJSON(w, next)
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
