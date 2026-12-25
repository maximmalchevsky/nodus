package fixture

import (
	"encoding/json"
	"net/http"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
)

func TestIncidentScenariosDefaultDisabled(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if code, _ := getFixture(t, f, "/apis/storage.k8s.io/v1/storageclasses"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for storageclasses when disabled, got %d", code)
	}
	code, body := getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments")
	if code != http.StatusOK {
		t.Fatalf("GET deployments: %d: %s", code, body)
	}
	var deps appsv1.DeploymentList
	if err := json.Unmarshal(body, &deps); err != nil {
		t.Fatal(err)
	}
	for _, d := range deps.Items {
		if d.Name == "diag-shop" {
			t.Fatalf("diag-shop must not exist when --incident-scenarios is disabled")
		}
	}
	code, body = getFixture(t, f, "/api/v1/nodes")
	if code != http.StatusOK {
		t.Fatalf("GET nodes: %d: %s", code, body)
	}
	var nodes corev1.NodeList
	if err := json.Unmarshal(body, &nodes); err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes.Items {
		if len(n.Spec.Taints) != 0 {
			t.Fatalf("default node %s should have no taints, got %+v", n.Name, n.Spec.Taints)
		}
	}
}

func TestIncidentScenariosEnabledAndIdempotent(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	f.EnableIncidentScenarios()
	f.EnableIncidentScenarios() // idempotent

	// StorageClasses GET-only including WaitForFirstConsumer.
	if code, _ := doFixtureRequest(t, f, http.MethodPost, "/apis/storage.k8s.io/v1/storageclasses", "application/json", `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST storageclasses, got %d", code)
	}
	code, body := getFixture(t, f, "/apis/storage.k8s.io/v1/storageclasses")
	if code != http.StatusOK {
		t.Fatalf("GET storageclasses: %d: %s", code, body)
	}
	var scList storagev1.StorageClassList
	if err := json.Unmarshal(body, &scList); err != nil {
		t.Fatal(err)
	}
	scModes := map[string]storagev1.VolumeBindingMode{}
	for _, sc := range scList.Items {
		if sc.VolumeBindingMode != nil {
			scModes[sc.Name] = *sc.VolumeBindingMode
		}
	}
	if scModes["lazy-ssd"] != storagev1.VolumeBindingWaitForFirstConsumer || scModes["fast-ssd"] != storagev1.VolumeBindingImmediate {
		t.Fatalf("unexpected storageclasses: %+v", scModes)
	}

	// Node taints added without duplicates.
	code, body = getFixture(t, f, "/api/v1/nodes")
	if code != http.StatusOK {
		t.Fatalf("GET nodes: %d: %s", code, body)
	}
	var nodes corev1.NodeList
	if err := json.Unmarshal(body, &nodes); err != nil {
		t.Fatal(err)
	}
	taintCounts := map[string]int{}
	for _, n := range nodes.Items {
		taintCounts[n.Name] = len(n.Spec.Taints)
	}
	if taintCounts["node-worker-1"] != 1 || taintCounts["node-worker-2"] != 1 {
		t.Fatalf("expected 1 taint per node after idempotent enable, got %+v", taintCounts)
	}

	// Deployment diag-shop -> ReplicaSet -> 2 unhealthy Pods.
	code, body = getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments")
	if code != http.StatusOK {
		t.Fatalf("GET deployments: %d: %s", code, body)
	}
	var deps appsv1.DeploymentList
	if err := json.Unmarshal(body, &deps); err != nil {
		t.Fatal(err)
	}
	diagDepCount := 0
	for _, d := range deps.Items {
		if d.Name == "diag-shop" {
			diagDepCount++
		}
	}
	if diagDepCount != 1 {
		t.Fatalf("expected exactly 1 diag-shop Deployment, got %d", diagDepCount)
	}

	code, body = getFixture(t, f, "/apis/apps/v1/namespaces/apps/replicasets")
	if code != http.StatusOK {
		t.Fatalf("GET replicasets: %d: %s", code, body)
	}
	var rss appsv1.ReplicaSetList
	if err := json.Unmarshal(body, &rss); err != nil {
		t.Fatal(err)
	}
	foundRS := false
	for _, rs := range rss.Items {
		if rs.Name == "diag-shop-7f89c" && rs.UID == "diag-shop-rs-uid" && len(rs.OwnerReferences) == 1 && rs.OwnerReferences[0].UID == "diag-shop-deploy-uid" {
			foundRS = true
		}
	}
	if !foundRS {
		t.Fatalf("expected ReplicaSet diag-shop-7f89c owned by diag-shop-deploy-uid")
	}

	code, body = getFixture(t, f, "/api/v1/namespaces/apps/pods")
	if code != http.StatusOK {
		t.Fatalf("GET pods: %d: %s", code, body)
	}
	var pods corev1.PodList
	if err := json.Unmarshal(body, &pods); err != nil {
		t.Fatal(err)
	}
	rsPods := 0
	foundQueue := false
	for _, p := range pods.Items {
		for _, ow := range p.OwnerReferences {
			if ow.Kind == "ReplicaSet" && ow.UID == "diag-shop-rs-uid" {
				rsPods++
			}
		}
		if p.Name == "diag-queue" {
			foundQueue = p.Spec.NodeName == "" &&
				p.Spec.NodeSelector["workload"] == "queue" &&
				len(p.Spec.Tolerations) == 1 &&
				p.Spec.Affinity != nil &&
				len(p.Spec.Volumes) == 1 &&
				p.Spec.Volumes[0].PersistentVolumeClaim != nil &&
				p.Spec.Volumes[0].PersistentVolumeClaim.ClaimName == "diag-data" &&
				len(p.Spec.Containers[0].Resources.Requests) == 2
		}
	}
	if rsPods != 2 || !foundQueue {
		t.Fatalf("unexpected pods: rsPods=%d foundQueue=%v", rsPods, foundQueue)
	}

	// Failed Job diag-backup.
	code, body = getFixture(t, f, "/apis/batch/v1/namespaces/apps/jobs")
	if code != http.StatusOK {
		t.Fatalf("GET jobs: %d: %s", code, body)
	}
	var jobs batchv1.JobList
	if err := json.Unmarshal(body, &jobs); err != nil {
		t.Fatal(err)
	}
	foundFailedJob := false
	for _, j := range jobs.Items {
		if j.Name == "diag-backup" {
			for _, cond := range j.Status.Conditions {
				if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
					foundFailedJob = true
				}
			}
		}
	}
	if !foundFailedJob {
		t.Fatalf("expected Failed=True Job diag-backup")
	}

	// PVCs diag-lazy (WFFC) and diag-data (ProvisioningFailed).
	code, body = getFixture(t, f, "/api/v1/namespaces/apps/persistentvolumeclaims")
	if code != http.StatusOK {
		t.Fatalf("GET pvcs: %d: %s", code, body)
	}
	var pvcs corev1.PersistentVolumeClaimList
	if err := json.Unmarshal(body, &pvcs); err != nil {
		t.Fatal(err)
	}
	pvcSC := map[string]string{}
	for _, pvc := range pvcs.Items {
		if pvc.Spec.StorageClassName != nil {
			pvcSC[pvc.Name] = *pvc.Spec.StorageClassName
		}
	}
	if pvcSC["diag-lazy"] != "lazy-ssd" || pvcSC["diag-data"] != "fast-ssd" {
		t.Fatalf("unexpected PVCs: %+v", pvcSC)
	}

	// Clean default namespace and 403 forbidden namespace.
	code, body = getFixture(t, f, "/api/v1/namespaces/default/pods")
	if code != http.StatusOK {
		t.Fatalf("GET default/pods: %d: %s", code, body)
	}
	var defaultPods corev1.PodList
	if err := json.Unmarshal(body, &defaultPods); err != nil {
		t.Fatal(err)
	}
	if len(defaultPods.Items) != 0 {
		t.Fatalf("expected clean default namespace, got %d pods", len(defaultPods.Items))
	}
	if code, _ := getFixture(t, f, "/api/v1/namespaces/forbidden/pods"); code != http.StatusForbidden {
		t.Fatalf("expected 403 for forbidden namespace, got %d", code)
	}

	// Matching and stale scheduler Events for diag-queue.
	code, body = getFixture(t, f, "/api/v1/namespaces/apps/events")
	if code != http.StatusOK {
		t.Fatalf("GET events: %d: %s", code, body)
	}
	var events corev1.EventList
	if err := json.Unmarshal(body, &events); err != nil {
		t.Fatal(err)
	}
	matchEv, staleEv, provFailEv := false, false, false
	for _, ev := range events.Items {
		switch ev.InvolvedObject.UID {
		case "diag-queue-pod-uid-current":
			if ev.Reason == "FailedScheduling" && ev.Message == "0/2 nodes are available: diag-queue-match-marker" {
				matchEv = true
			}
		case "diag-queue-pod-uid-stale":
			if ev.Reason == "StaleFailedScheduling" && ev.Message == "0/2 nodes are available: diag-queue-stale-marker" {
				staleEv = true
			}
		case "diag-data-pvc-uid":
			if ev.Reason == "ProvisioningFailed" && ev.Message == "diag-data-prov-fail-marker" {
				provFailEv = true
			}
		}
	}
	if !matchEv || !staleEv || !provFailEv {
		t.Fatalf("missing expected events: match=%v stale=%v provFail=%v", matchEv, staleEv, provFailEv)
	}
}
