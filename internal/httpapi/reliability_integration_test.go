package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"nodus/internal/fixture"
)

type relResilienceSourcesDTO struct {
	Deployments  string `json:"deployments"`
	StatefulSets string `json:"statefulsets"`
	ReplicaSets  string `json:"replicasets"`
	Pods         string `json:"pods"`
}

type relResiliencePodDTO struct {
	Name     string `json:"name"`
	NodeName string `json:"nodeName"`
	Ready    bool   `json:"ready"`
}

type relResilienceItemDTO struct {
	Kind             string                `json:"kind"`
	Name             string                `json:"name"`
	Desired          int32                 `json:"desired"`
	Ready            int32                 `json:"ready"`
	MissingReadiness []string              `json:"missingReadiness"`
	Pods             []relResiliencePodDTO `json:"pods"`
}

type relResilienceResponseDTO struct {
	Namespace string                  `json:"namespace"`
	AsOf      int64                   `json:"asOf"`
	Sources   relResilienceSourcesDTO `json:"sources"`
	Items     []relResilienceItemDTO  `json:"items"`
}

type relMaintenanceSourcesDTO struct {
	Pods         string `json:"pods"`
	PDBs         string `json:"pdbs"`
	PVCs         string `json:"pvcs"`
	PVs          string `json:"pvs"`
	ReplicaSets  string `json:"replicasets"`
	Deployments  string `json:"deployments"`
	StatefulSets string `json:"statefulsets"`
}

type relMaintenancePDBDTO struct {
	Name               string `json:"name"`
	DisruptionsAllowed *int32 `json:"disruptionsAllowed"`
}

type relMaintenancePodDTO struct {
	Namespace      string                 `json:"namespace"`
	Name           string                 `json:"name"`
	OwnerKind      string                 `json:"ownerKind"`
	OwnerName      string                 `json:"ownerName"`
	Replicas       *int32                 `json:"replicas"`
	PDBs           []relMaintenancePDBDTO `json:"pdbs"`
	LocalVolumes   []string               `json:"localVolumes"`
	StorageUnknown bool                   `json:"storageUnknown"`
}

type relMaintenanceResponseDTO struct {
	Node    string                   `json:"node"`
	AsOf    int64                    `json:"asOf"`
	Sources relMaintenanceSourcesDTO `json:"sources"`
	Pods    []relMaintenancePodDTO   `json:"pods"`
}

type relPolicyTraceSourcesDTO struct {
	Pods       string `json:"pods"`
	Namespaces string `json:"namespaces"`
	Policies   string `json:"policies"`
}

type relPolicyTraceEntryDTO struct {
	Name         string `json:"name"`
	MatchedRules []int  `json:"matchedRules"`
	UnknownRules []int  `json:"unknownRules"`
}

type relPolicyTraceDirectionDTO struct {
	Status   string                   `json:"status"`
	Policies []relPolicyTraceEntryDTO `json:"policies"`
}

type relPolicyTraceResponseDTO struct {
	AsOf          int64                      `json:"asOf"`
	FromNamespace string                     `json:"fromNamespace"`
	FromPod       string                     `json:"fromPod"`
	ToNamespace   string                     `json:"toNamespace"`
	ToPod         string                     `json:"toPod"`
	Port          int                        `json:"port"`
	Sources       relPolicyTraceSourcesDTO   `json:"sources"`
	Ingress       relPolicyTraceDirectionDTO `json:"ingress"`
	Egress        relPolicyTraceDirectionDTO `json:"egress"`
}

func TestResilienceIntegrationOnFixture(t *testing.T) {
	s, session, f, _, _ := stages18To21Server(t, false, func(f *fixture.FakeK8sServer) {
		f.EnableReliabilityScenarios()
	})
	assertBadNamespaceRequests(t, s, session, "/api/v1/clusters/fixture/resilience", "")

	resp, body := doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/resilience?namespace=apps", "", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET resilience?namespace=apps: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	var got relResilienceResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Namespace != "apps" || got.AsOf <= 0 {
		t.Fatalf("unexpected header: %+v", got)
	}
	if got.Sources != (relResilienceSourcesDTO{Deployments: "ok", StatefulSets: "ok", ReplicaSets: "ok", Pods: "ok"}) {
		t.Fatalf("unexpected sources: %+v", got.Sources)
	}
	byKey := map[string]relResilienceItemDTO{}
	for _, it := range got.Items {
		if it.MissingReadiness == nil || it.Pods == nil {
			t.Fatalf("resilience arrays must never be null: %+v", it)
		}
		byKey[it.Kind+"/"+it.Name] = it
	}
	apiItem, ok := byKey["Deployment/rel-api"]
	if !ok || apiItem.Desired != 2 || apiItem.Ready != 2 || !slices.Equal(apiItem.MissingReadiness, []string{"api"}) {
		t.Fatalf("unexpected Deployment/rel-api: %+v", apiItem)
	}
	if len(apiItem.Pods) != 2 {
		t.Fatalf("expected 2 live Pods (excluding stale owner rel-api-stale-pod), got %+v", apiItem.Pods)
	}
	for _, p := range apiItem.Pods {
		if p.Name == "rel-api-stale-pod" || p.NodeName != "node-worker-1" {
			t.Fatalf("unexpected pod under rel-api: %+v", p)
		}
	}
	solo, ok := byKey["StatefulSet/rel-solo"]
	if !ok || solo.Desired != 1 || solo.Ready != 1 || !slices.Equal(solo.MissingReadiness, []string{"solo"}) {
		t.Fatalf("unexpected StatefulSet/rel-solo: %+v", solo)
	}
	raw := string(body)
	for _, leaked := range []string{"rel-annotation-marker", "rel-env-marker", "rel-api-rs-uid", "rel-api-deploy-uid", "rel-api-pod-uid-"} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("resilience response leaked %q: %s", leaked, raw)
		}
	}
	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}

func TestMaintenanceIntegrationOnFixture(t *testing.T) {
	s, session, f, _, _ := stages18To21Server(t, false, func(f *fixture.FakeK8sServer) {
		f.EnableReliabilityScenarios()
	})
	for _, bad := range []string{
		"/api/v1/clusters/fixture/maintenance",
		"/api/v1/clusters/fixture/maintenance?node=",
		"/api/v1/clusters/fixture/maintenance?node=node-worker-1&node=node-worker-2",
	} {
		r, _ := doJSONReq(t, s, session, http.MethodGet, bad, "", nil)
		if r.StatusCode != http.StatusBadRequest || r.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d", bad, r.StatusCode)
		}
	}

	resp, body := doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/maintenance?node=node-worker-1", "", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET maintenance: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	var got relMaintenanceResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Node != "node-worker-1" || got.AsOf <= 0 {
		t.Fatalf("unexpected maintenance header: %+v", got)
	}
	if got.Sources != (relMaintenanceSourcesDTO{
		Pods: "ok", PDBs: "ok", PVCs: "ok", PVs: "ok",
		ReplicaSets: "ok", Deployments: "ok", StatefulSets: "ok",
	}) {
		t.Fatalf("unexpected maintenance sources: %+v", got.Sources)
	}
	byPod := map[string]relMaintenancePodDTO{}
	for _, p := range got.Pods {
		if p.PDBs == nil || p.LocalVolumes == nil {
			t.Fatalf("maintenance arrays must never be null: %+v", p)
		}
		byPod[p.Namespace+"/"+p.Name] = p
	}
	podA, ok := byPod["apps/rel-api-7b1-a"]
	if !ok || podA.OwnerKind != "Deployment" || podA.OwnerName != "rel-api" || podA.Replicas == nil || *podA.Replicas != 2 {
		t.Fatalf("unexpected apps/rel-api-7b1-a: %+v", podA)
	}
	if len(podA.PDBs) != 1 || podA.PDBs[0].Name != "rel-api-pdb" || podA.PDBs[0].DisruptionsAllowed == nil || *podA.PDBs[0].DisruptionsAllowed != 1 {
		t.Fatalf("unexpected PDB on rel-api-7b1-a: %+v", podA.PDBs)
	}
	for _, wantVol := range []string{"scratch", "host-logs", "local-data"} {
		if !slices.Contains(podA.LocalVolumes, wantVol) {
			t.Fatalf("missing local volume %q on rel-api-7b1-a: %+v", wantVol, podA.LocalVolumes)
		}
	}
	if podA.StorageUnknown {
		t.Fatalf("expected storageUnknown=false on verified local PV pod rel-api-7b1-a")
	}

	soloPod, ok := byPod["apps/rel-solo-0"]
	if !ok || soloPod.OwnerKind != "StatefulSet" || soloPod.OwnerName != "rel-solo" || soloPod.Replicas == nil || *soloPod.Replicas != 1 {
		t.Fatalf("unexpected apps/rel-solo-0: %+v", soloPod)
	}
	if !soloPod.StorageUnknown {
		t.Fatalf("expected storageUnknown=true for unverified PVC/PV on rel-solo-0")
	}
	if len(soloPod.PDBs) != 1 || soloPod.PDBs[0].Name != "rel-solo-pdb" || soloPod.PDBs[0].DisruptionsAllowed != nil {
		t.Fatalf("expected stale PDB disruptionsAllowed=null on rel-solo-0, got %+v", soloPod.PDBs)
	}

	raw := string(body)
	for _, leaked := range []string{"rel-annotation-marker", "rel-env-marker", "/var/log/rel-api", "/mnt/ssd/rel", "rel-local-pvc-uid", "rel-api-pod-uid-"} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("maintenance response leaked %q: %s", leaked, raw)
		}
	}
	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}

func TestPolicyTraceIntegrationOnFixture(t *testing.T) {
	s, session, f, _, _ := stages18To21Server(t, false, func(f *fixture.FakeK8sServer) {
		f.EnableReliabilityScenarios()
	})
	for _, bad := range []string{
		"/api/v1/clusters/fixture/policy-trace",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=*&fromPod=rel-client&toNamespace=apps&toPod=rel-server&port=443",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=rel-client&toNamespace=apps&toPod=rel-server&port=0",
		"/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=rel-client&toNamespace=apps&toPod=rel-server&port=443&port=80",
	} {
		r, _ := doJSONReq(t, s, session, http.MethodGet, bad, "", nil)
		if r.StatusCode != http.StatusBadRequest || r.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected 400/no-store, got %d", bad, r.StatusCode)
		}
	}

	resp, body := doJSONReq(t, s, session, http.MethodGet, "/api/v1/clusters/fixture/policy-trace?fromNamespace=apps&fromPod=rel-client&toNamespace=apps&toPod=rel-server&port=443", "", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET policy-trace: expected 200/no-store, got %d body=%s", resp.StatusCode, body)
	}
	var got relPolicyTraceResponseDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Port != 443 || got.Sources != (relPolicyTraceSourcesDTO{Pods: "ok", Namespaces: "ok", Policies: "ok"}) {
		t.Fatalf("unexpected policy-trace header: %+v", got)
	}
	if got.Egress.Status != "matched" || len(got.Egress.Policies) != 1 || got.Egress.Policies[0].Name != "rel-client-egress" || !slices.Equal(got.Egress.Policies[0].MatchedRules, []int{1}) {
		t.Fatalf("expected egress matched via rel-client-egress rule 1 (named port https), got %+v", got.Egress)
	}
	if got.Ingress.Status != "matched" {
		t.Fatalf("expected ingress status matched, got %+v", got.Ingress)
	}
	var foundRelIngress, foundDefaultDeny bool
	for _, p := range got.Ingress.Policies {
		if p.Name == "rel-server-ingress" && slices.Equal(p.MatchedRules, []int{1}) && len(p.UnknownRules) == 0 {
			foundRelIngress = true
		}
		if p.Name == "default-deny-ingress" && len(p.MatchedRules) == 0 && len(p.UnknownRules) == 0 {
			foundDefaultDeny = true
		}
	}
	if !foundRelIngress || !foundDefaultDeny {
		t.Fatalf("expected additive default-deny-ingress (no rules) and rel-server-ingress rule 1 (endPort 440-450), got %+v", got.Ingress)
	}
	raw := string(body)
	for _, leaked := range []string{"rel-client-pod-uid", "rel-server-pod-uid", "rel-np-egress-uid", "rel-np-ingress-uid", "ghcr.io/nodus/"} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("policy-trace leaked %q: %s", leaked, raw)
		}
	}
	if f.MutationCount() != 0 {
		t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
	}
}
