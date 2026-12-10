package fixture

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func getFixture(t *testing.T, f *FakeK8sServer, path string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.Token)
	resp, err := f.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func TestAcceptanceScenariosKeepDefaultsIntactAndAddSecondReplicaSetChain(t *testing.T) {
	defaultServer, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(defaultServer.Close)

	// Enabling telemetry without acceptance must still leave opt-in acceptance pods absent (404).
	defaultServer.EnableTelemetryScenarios()
	code, _ := getFixture(t, defaultServer, "/api/v1/namespaces/apps/pods/web-frontend-6b4c9-broken/log?container=frontend&previous=true&limitBytes=524288")
	if code != http.StatusNotFound {
		t.Fatalf("expected default fixture to return 404 for opt-in broken pod previous logs, got %d", code)
	}

	rsDefaultCode, rsDefaultBody := getFixture(t, defaultServer, "/apis/apps/v1/namespaces/apps/replicasets")
	if rsDefaultCode != http.StatusOK {
		t.Fatalf("unexpected default replicasets status %d", rsDefaultCode)
	}
	var rsDefaultList appsv1.ReplicaSetList
	if err := json.Unmarshal(rsDefaultBody, &rsDefaultList); err != nil {
		t.Fatalf("decode default replicasets: %v", err)
	}
	if len(rsDefaultList.Items) != 1 {
		t.Fatalf("expected 1 default replicaset, got %d", len(rsDefaultList.Items))
	}

	optInServer, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(optInServer.Close)
	optInServer.EnableTelemetryScenarios()
	optInServer.EnableAcceptanceScenarios()
	optInServer.EnableAcceptanceScenarios() // verify idempotency

	rsCode, rsBody := getFixture(t, optInServer, "/apis/apps/v1/namespaces/apps/replicasets")
	if rsCode != http.StatusOK {
		t.Fatalf("unexpected opt-in replicasets status %d", rsCode)
	}
	var rsList appsv1.ReplicaSetList
	if err := json.Unmarshal(rsBody, &rsList); err != nil {
		t.Fatalf("decode opt-in replicasets: %v", err)
	}
	if len(rsList.Items) != 2 {
		t.Fatalf("expected 2 replicasets after EnableAcceptanceScenarios, got %d", len(rsList.Items))
	}

	podCode, podBody := getFixture(t, optInServer, "/api/v1/namespaces/apps/pods")
	if podCode != http.StatusOK {
		t.Fatalf("unexpected opt-in pods status %d", podCode)
	}
	var podList corev1.PodList
	if err := json.Unmarshal(podBody, &podList); err != nil {
		t.Fatalf("decode opt-in pods: %v", err)
	}
	var foundBroken, foundLive bool
	for _, pod := range podList.Items {
		if pod.Name == "web-frontend-6b4c9-broken" {
			foundBroken = true
			if len(pod.OwnerReferences) != 1 || pod.OwnerReferences[0].UID != "rs-uid-02" {
				t.Fatalf("unexpected ownerReferences on broken pod: %+v", pod.OwnerReferences)
			}
		}
		if pod.Name == "web-frontend-6b4c9-live" {
			foundLive = true
			if pod.UID != "pod-uid-frontend-03" || pod.Status.Phase != corev1.PodRunning {
				t.Fatalf("unexpected live pod state: %+v", pod)
			}
			if len(pod.OwnerReferences) != 1 || pod.OwnerReferences[0].UID != "rs-uid-02" {
				t.Fatalf("unexpected ownerReferences on live pod: %+v", pod.OwnerReferences)
			}
		}
	}
	if !foundBroken || !foundLive {
		t.Fatalf("expected both web-frontend-6b4c9-broken and web-frontend-6b4c9-live in opt-in pods (broken=%v, live=%v)", foundBroken, foundLive)
	}

	depCode, depBody := getFixture(t, optInServer, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	if depCode != http.StatusOK {
		t.Fatalf("unexpected deployment status %d", depCode)
	}
	var dep appsv1.Deployment
	if err := json.Unmarshal(depBody, &dep); err != nil {
		t.Fatalf("decode opt-in deployment: %v", err)
	}
	if dep.Annotations["deployment.kubernetes.io/revision"] != "2" || dep.Status.ObservedGeneration != 2 {
		t.Fatalf("unexpected deployment rollout metadata: rev=%q observedGen=%d", dep.Annotations["deployment.kubernetes.io/revision"], dep.Status.ObservedGeneration)
	}

	prevCode, prevBody := getFixture(t, optInServer, "/api/v1/namespaces/apps/pods/web-frontend-6b4c9-broken/log?container=frontend&previous=true&limitBytes=524288")
	if prevCode != http.StatusOK || !strings.Contains(string(prevBody), "synthetic previous startup") {
		t.Fatalf("expected 200 previous logs for broken frontend pod, got %d %q", prevCode, string(prevBody))
	}
}
