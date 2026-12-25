package fixture

import (
	"encoding/json"
	"net/http"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
)

func TestReliabilityScenariosDefaultDisabled(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if code, _ := getFixture(t, f, "/apis/policy/v1/poddisruptionbudgets"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for PDBs when disabled, got %d", code)
	}
	code, body := getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments")
	if code != http.StatusOK {
		t.Fatalf("GET deployments: %d", code)
	}
	var deps appsv1.DeploymentList
	if err := json.Unmarshal(body, &deps); err != nil {
		t.Fatal(err)
	}
	for _, d := range deps.Items {
		if d.Name == "rel-api" {
			t.Fatalf("rel-api must not exist when --reliability-scenarios is disabled")
		}
	}
}

func TestReliabilityScenariosEnabledIdempotentAndComposable(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	f.EnableOperationsScenarios()
	f.EnableStorageScenarios()
	f.EnableReliabilityScenarios()
	f.EnableReliabilityScenarios() // idempotent

	// GET-only PDBs (cluster-wide + namespaced + 405 + 403).
	if code, _ := doFixtureRequest(t, f, http.MethodPost, "/apis/policy/v1/namespaces/apps/poddisruptionbudgets", "application/json", `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST PDBs, got %d", code)
	}
	if code, _ := getFixture(t, f, "/apis/policy/v1/namespaces/forbidden/poddisruptionbudgets"); code != http.StatusForbidden {
		t.Fatalf("expected 403 on forbidden PDBs, got %d", code)
	}
	code, body := getFixture(t, f, "/apis/policy/v1/poddisruptionbudgets")
	if code != http.StatusOK {
		t.Fatalf("GET cluster PDBs: %d: %s", code, body)
	}
	var pdbs policyv1.PodDisruptionBudgetList
	if err := json.Unmarshal(body, &pdbs); err != nil {
		t.Fatal(err)
	}
	if len(pdbs.Items) != 2 || pdbs.Items[0].Name != "rel-api-pdb" || pdbs.Items[1].Name != "rel-solo-pdb" {
		t.Fatalf("unexpected PDBs: %+v", pdbs.Items)
	}
	if pdbs.Items[1].Generation == pdbs.Items[1].Status.ObservedGeneration {
		t.Fatalf("expected stale observedGeneration on rel-solo-pdb")
	}

	// Composed deployments + no duplicates.
	code, body = getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments")
	if code != http.StatusOK {
		t.Fatalf("GET deployments: %d", code)
	}
	var deps appsv1.DeploymentList
	if err := json.Unmarshal(body, &deps); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, d := range deps.Items {
		counts[d.Name]++
	}
	if counts["rel-api"] != 1 || counts["ops-api"] != 1 {
		t.Fatalf("expected composed rel-api and ops-api deployments once each, got %+v", counts)
	}

	// Local PV reciprocal claimRef + unverified PVC present alongside store-cache.
	code, body = getFixture(t, f, "/api/v1/persistentvolumes")
	if code != http.StatusOK {
		t.Fatalf("GET pvs: %d", code)
	}
	var pvs corev1.PersistentVolumeList
	if err := json.Unmarshal(body, &pvs); err != nil {
		t.Fatal(err)
	}
	foundLocalPV, foundStorePV := false, false
	for _, pv := range pvs.Items {
		if pv.Name == "pv-rel-local" && pv.Spec.Local != nil && pv.Spec.ClaimRef != nil && pv.Spec.ClaimRef.UID == "rel-local-pvc-uid" {
			foundLocalPV = true
		}
		if pv.Name == "pv-store-cache" {
			foundStorePV = true
		}
	}
	if !foundLocalPV || !foundStorePV {
		t.Fatalf("expected pv-rel-local (%v) and pv-store-cache (%v)", foundLocalPV, foundStorePV)
	}

	// NetworkPolicies rel-client-egress and rel-server-ingress with named port & endPort.
	code, body = getFixture(t, f, "/apis/networking.k8s.io/v1/namespaces/apps/networkpolicies")
	if code != http.StatusOK {
		t.Fatalf("GET networkpolicies: %d", code)
	}
	var nps networkingv1.NetworkPolicyList
	if err := json.Unmarshal(body, &nps); err != nil {
		t.Fatal(err)
	}
	foundEg, foundIn := false, false
	for _, np := range nps.Items {
		if np.Name == "rel-client-egress" && len(np.Spec.Egress) == 1 && np.Spec.Egress[0].Ports[0].Port.StrVal == "https" {
			foundEg = true
		}
		if np.Name == "rel-server-ingress" && len(np.Spec.Ingress) == 1 && np.Spec.Ingress[0].Ports[0].EndPort != nil && *np.Spec.Ingress[0].Ports[0].EndPort == 450 {
			foundIn = true
		}
	}
	if !foundEg || !foundIn {
		t.Fatalf("expected rel-client-egress (%v) and rel-server-ingress (%v)", foundEg, foundIn)
	}

	// Namespace label kubernetes.io/metadata.name=apps present for namespaceSelector evaluation.
	code, body = getFixture(t, f, "/api/v1/namespaces/apps")
	if code != http.StatusOK {
		t.Fatalf("GET namespace apps: %d", code)
	}
	var ns corev1.Namespace
	if err := json.Unmarshal(body, &ns); err != nil {
		t.Fatal(err)
	}
	if ns.Labels["kubernetes.io/metadata.name"] != "apps" {
		t.Fatalf("expected kubernetes.io/metadata.name=apps label, got %+v", ns.Labels)
	}
}
