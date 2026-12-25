package fixture

import (
	"encoding/json"
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestCapacityScenariosDefaultUnchanged(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	resp, body := fixtureGet(t, f, "/api/v1/nodes")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET nodes: %d", resp.StatusCode)
	}
	var nodes corev1.NodeList
	if err := json.Unmarshal(body, &nodes); err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes.Items {
		if node.Spec.Unschedulable {
			t.Fatalf("expected default node %s schedulable", node.Name)
		}
		if len(node.Status.Allocatable) != 0 {
			t.Fatalf("expected default node %s allocatable empty, got %+v", node.Name, node.Status.Allocatable)
		}
	}

	resp, body = fixtureGet(t, f, "/api/v1/pods")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET pods: %d", resp.StatusCode)
	}
	var pods corev1.PodList
	if err := json.Unmarshal(body, &pods); err != nil {
		t.Fatal(err)
	}
	if len(pods.Items) != 2 {
		t.Fatalf("expected default 2 pods, got %d", len(pods.Items))
	}
}

func TestCapacityScenariosAdditiveAndIdempotent(t *testing.T) {
	for _, order := range []string{"capacity-only", "capacity-then-telemetry", "telemetry-then-capacity"} {
		t.Run(order, func(t *testing.T) {
			f, err := NewFakeK8sServer()
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()

			switch order {
			case "capacity-only":
				f.EnableCapacityScenarios()
				f.EnableCapacityScenarios()
			case "capacity-then-telemetry":
				f.EnableCapacityScenarios()
				f.EnableTelemetryScenarios()
			case "telemetry-then-capacity":
				f.EnableTelemetryScenarios()
				f.EnableCapacityScenarios()
			}

			resp, body := fixtureGet(t, f, "/api/v1/nodes")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET nodes: %d", resp.StatusCode)
			}
			var nodes corev1.NodeList
			if err := json.Unmarshal(body, &nodes); err != nil {
				t.Fatal(err)
			}
			byNode := map[string]corev1.Node{}
			for _, n := range nodes.Items {
				byNode[n.Name] = n
			}
			w1, w2 := byNode["node-worker-1"], byNode["node-worker-2"]
			if w1.Spec.Unschedulable || w1.Status.Allocatable.Cpu().String() != "3" || w1.Status.Allocatable.Memory().String() != "4Gi" {
				t.Fatalf("unexpected node-worker-1: unschedulable=%v alloc=%+v", w1.Spec.Unschedulable, w1.Status.Allocatable)
			}
			if !w2.Spec.Unschedulable || w2.Status.Allocatable.Cpu().String() != "1" || w2.Status.Allocatable.Memory().String() != "1Gi" {
				t.Fatalf("unexpected node-worker-2: unschedulable=%v alloc=%+v", w2.Spec.Unschedulable, w2.Status.Allocatable)
			}

			resp, body = fixtureGet(t, f, "/api/v1/pods")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET pods: %d", resp.StatusCode)
			}
			var pods corev1.PodList
			if err := json.Unmarshal(body, &pods); err != nil {
				t.Fatal(err)
			}
			if len(pods.Items) != 7 {
				t.Fatalf("expected 7 pods after idempotent EnableCapacityScenarios, got %d", len(pods.Items))
			}

			byPod := map[string]corev1.Pod{}
			for _, p := range pods.Items {
				byPod[p.Namespace+"/"+p.Name] = p
			}
			for _, key := range []string{
				"apps/web-frontend-7f98d",
				"apps/backend-api-54a8b",
				"apps/capacity-worker-cordon",
				"default/capacity-cache",
				"apps/capacity-pending",
				"default/capacity-missing-node",
				"apps/capacity-completed",
			} {
				if _, ok := byPod[key]; !ok {
					t.Fatalf("missing expected pod %s", key)
				}
			}

			fe := byPod["apps/web-frontend-7f98d"].Spec.Containers[0].Resources
			if fe.Requests.Cpu().String() != "250m" || fe.Requests.Memory().String() != "64Mi" ||
				fe.Limits.Cpu().String() != "500m" || fe.Limits.Memory().String() != "128Mi" {
				t.Fatalf("unexpected web-frontend resources: %+v", fe)
			}
			if byPod["apps/capacity-completed"].Status.Phase != corev1.PodSucceeded {
				t.Fatalf("expected capacity-completed Succeeded")
			}
			if byPod["apps/capacity-pending"].Spec.NodeName != "" || byPod["default/capacity-missing-node"].Spec.NodeName != "node-missing" {
				t.Fatalf("unexpected unassigned pod nodeNames")
			}
			if f.MutationCount() != 0 {
				t.Fatalf("expected 0 mutations, got %d", f.MutationCount())
			}
		})
	}
}
