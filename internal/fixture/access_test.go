package fixture

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestAccessScenariosDefaultDisabled(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	for _, path := range []string{
		"/apis/rbac.authorization.k8s.io/v1/namespaces/apps/roles",
		"/apis/rbac.authorization.k8s.io/v1/namespaces/apps/rolebindings",
		"/apis/rbac.authorization.k8s.io/v1/clusterroles",
		"/apis/rbac.authorization.k8s.io/v1/clusterrolebindings",
	} {
		resp, _ := fixtureGet(t, f, path)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 when disabled for %s, got %d", path, resp.StatusCode)
		}
	}

	resp, body := fixtureGet(t, f, "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET networkpolicies: %d", resp.StatusCode)
	}
	var npList networkingv1.NetworkPolicyList
	if err := json.Unmarshal(body, &npList); err != nil {
		t.Fatal(err)
	}
	if len(npList.Items) != 1 || npList.Items[0].Name != "default-deny-ingress" {
		t.Fatalf("expected only default-deny-ingress when disabled, got %+v", npList.Items)
	}
}

func TestAccessScenariosDataAndGuards(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.EnableAcceptanceScenarios()
	f.EnableAccessScenarios()
	f.EnableAccessScenarios() // idempotent

	resp, body := fixtureGet(t, f, "/api/v1/namespaces/apps/pods")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET pods: %d", resp.StatusCode)
	}
	var pods corev1.PodList
	if err := json.Unmarshal(body, &pods); err != nil {
		t.Fatal(err)
	}
	saByPod := map[string]string{}
	for _, p := range pods.Items {
		saByPod[p.Name] = p.Spec.ServiceAccountName
	}
	if saByPod["web-frontend-7f98d"] != "frontend-sa" || saByPod["backend-api-54a8b"] != "backend-sa" {
		t.Fatalf("unexpected service accounts: %+v", saByPod)
	}

	resp, body = fixtureGet(t, f, "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET networkpolicies: %d", resp.StatusCode)
	}
	var npList networkingv1.NetworkPolicyList
	if err := json.Unmarshal(body, &npList); err != nil {
		t.Fatal(err)
	}
	if len(npList.Items) != 3 {
		t.Fatalf("expected 3 idempotent networkpolicies in apps, got %d", len(npList.Items))
	}

	// Check the exact names after repeated enablement, independent of list order.
	for _, tc := range []struct {
		path string
		list runtime.Object
		want []string
	}{
		{"namespaces/apps/roles", &rbacv1.RoleList{}, []string{
			"apps-workloads-editor", "frontend-config-reader", "unrelated-role",
		}},
		{"namespaces/default/roles", &rbacv1.RoleList{}, []string{"default-pod-reader"}},
		{"namespaces/apps/rolebindings", &rbacv1.RoleBindingList{}, []string{
			"alice-apps-editor-rb", "backend-metrics-rb", "dangling-alice-rb", "frontend-config-rb",
			"ops-deployer-rb", "platform-group-rb", "unrelated-rb",
		}},
		{"namespaces/default/rolebindings", &rbacv1.RoleBindingList{}, []string{"default-group-rb"}},
		{"clusterroles", &rbacv1.ClusterRoleList{}, []string{
			"apps-metrics-reader", "cluster-alice-reader", "cluster-sa-viewer", "unrelated-cluster-role",
		}},
		{"clusterrolebindings", &rbacv1.ClusterRoleBindingList{}, []string{
			"alice-cluster-crb", "apps-serviceaccounts-view", "unrelated-crb",
		}},
	} {
		resp, body := fixtureGet(t, f, "/apis/rbac.authorization.k8s.io/v1/"+tc.path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", tc.path, resp.StatusCode)
		}
		if err := json.Unmarshal(body, tc.list); err != nil {
			t.Fatalf("decode %s: %v", tc.path, err)
		}
		var got []string
		err := meta.EachListItem(tc.list, func(item runtime.Object) error {
			obj, err := meta.Accessor(item)
			if err != nil {
				return err
			}
			got = append(got, obj.GetName())
			return nil
		})
		if err != nil {
			t.Fatalf("read %s: %v", tc.path, err)
		}
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %d names %v, want %d %v", tc.path, len(got), got, len(tc.want), tc.want)
		}
	}

	// Restricted namespace returns 403.
	for _, path := range []string{
		"/apis/rbac.authorization.k8s.io/v1/namespaces/forbidden/roles",
		"/apis/rbac.authorization.k8s.io/v1/namespaces/forbidden/rolebindings",
		"/api/v1/namespaces/forbidden/pods",
		"/apis/networking.k8s.io/v1/namespaces/forbidden/networkpolicies",
	} {
		resp, _ = fixtureGet(t, f, path)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s, got %d", path, resp.StatusCode)
		}
	}

	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}

	// Non-GET rejected with 405 and increments mutationCount.
	postReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.URL+"/apis/rbac.authorization.k8s.io/v1/clusterroles", nil)
	if err != nil {
		t.Fatal(err)
	}
	postReq.Header.Set("Authorization", "Bearer "+f.Token)
	postResp, err := f.Server.Client().Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST to RBAC list, got %d", postResp.StatusCode)
	}
	if f.MutationCount() != 1 {
		t.Fatalf("expected mutationCount=1 after POST, got %d", f.MutationCount())
	}
}
