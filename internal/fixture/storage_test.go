package fixture

import (
	"encoding/json"
	"net/http"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
)

func TestStorageScenariosDefaultDisabled(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if code, _ := getFixture(t, f, "/apis/storage.k8s.io/v1/storageclasses"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for storageclasses when disabled, got %d", code)
	}
	code, body := getFixture(t, f, "/api/v1/persistentvolumes")
	if code != http.StatusOK {
		t.Fatalf("GET persistentvolumes: %d: %s", code, body)
	}
	var pvs corev1.PersistentVolumeList
	if err := json.Unmarshal(body, &pvs); err != nil {
		t.Fatal(err)
	}
	if len(pvs.Items) != 1 || pvs.Items[0].Name != "pv-data-01" {
		t.Fatalf("default PVs changed: %+v", pvs.Items)
	}
	code, body = getFixture(t, f, "/api/v1/namespaces/apps/persistentvolumeclaims")
	if code != http.StatusOK {
		t.Fatalf("GET pvcs: %d: %s", code, body)
	}
	var pvcs corev1.PersistentVolumeClaimList
	if err := json.Unmarshal(body, &pvcs); err != nil {
		t.Fatal(err)
	}
	if len(pvcs.Items) != 1 || pvcs.Items[0].Name != "data-pvc" {
		t.Fatalf("default PVCs changed: %+v", pvcs.Items)
	}
}

func TestStorageScenariosEnabledIdempotentAndComposable(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	f.EnableIncidentScenarios()
	f.EnableStorageScenarios()
	f.EnableStorageScenarios() // idempotent

	// Shared GET-only StorageClasses with no duplicates.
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
	if len(scList.Items) != 2 {
		t.Fatalf("expected 2 deduplicated storageclasses, got %d", len(scList.Items))
	}
	scByName := map[string]storagev1.StorageClass{}
	for _, sc := range scList.Items {
		scByName[sc.Name] = sc
	}
	if scByName["fast-ssd"].VolumeBindingMode == nil || *scByName["fast-ssd"].VolumeBindingMode != storagev1.VolumeBindingImmediate {
		t.Fatalf("unexpected fast-ssd bindingMode: %+v", scByName["fast-ssd"])
	}
	if scByName["fast-ssd"].ReclaimPolicy == nil || *scByName["fast-ssd"].ReclaimPolicy != corev1.PersistentVolumeReclaimRetain {
		t.Fatalf("unexpected fast-ssd reclaimPolicy: %+v", scByName["fast-ssd"])
	}
	if scByName["lazy-ssd"].VolumeBindingMode == nil || *scByName["lazy-ssd"].VolumeBindingMode != storagev1.VolumeBindingWaitForFirstConsumer {
		t.Fatalf("unexpected lazy-ssd bindingMode: %+v", scByName["lazy-ssd"])
	}

	// Verified reciprocal PV <-> PVC.
	code, body = getFixture(t, f, "/api/v1/persistentvolumes")
	if code != http.StatusOK {
		t.Fatalf("GET persistentvolumes: %d: %s", code, body)
	}
	var pvs corev1.PersistentVolumeList
	if err := json.Unmarshal(body, &pvs); err != nil {
		t.Fatal(err)
	}
	var pvStore *corev1.PersistentVolume
	storePVCount := 0
	for i := range pvs.Items {
		if pvs.Items[i].Name == "pv-store-cache" {
			pvStore = &pvs.Items[i]
			storePVCount++
		}
	}
	if storePVCount != 1 || pvStore.Spec.ClaimRef == nil ||
		pvStore.Spec.ClaimRef.Namespace != "apps" ||
		pvStore.Spec.ClaimRef.Name != "store-cache" ||
		pvStore.Spec.ClaimRef.UID != "store-cache-pvc-uid" ||
		pvStore.Spec.StorageClassName != "fast-ssd" ||
		pvStore.Spec.NodeAffinity == nil {
		t.Fatalf("unexpected pv-store-cache: count=%d pv=%+v", storePVCount, pvStore)
	}

	code, body = getFixture(t, f, "/api/v1/namespaces/apps/persistentvolumeclaims")
	if code != http.StatusOK {
		t.Fatalf("GET pvcs: %d: %s", code, body)
	}
	var pvcs corev1.PersistentVolumeClaimList
	if err := json.Unmarshal(body, &pvcs); err != nil {
		t.Fatal(err)
	}
	pvcByName := map[string]corev1.PersistentVolumeClaim{}
	for _, pvc := range pvcs.Items {
		pvcByName[pvc.Name] = pvc
	}
	cachePVC, okCache := pvcByName["store-cache"]
	lazyPVC, okLazy := pvcByName["store-lazy"]
	brokenPVC, okBroken := pvcByName["store-broken"]
	if !okCache || cachePVC.Spec.VolumeName != "pv-store-cache" || cachePVC.UID != "store-cache-pvc-uid" {
		t.Fatalf("unexpected store-cache PVC: %+v", cachePVC)
	}
	if !okLazy || lazyPVC.Status.Phase != corev1.ClaimPending || lazyPVC.Spec.StorageClassName == nil || *lazyPVC.Spec.StorageClassName != "lazy-ssd" {
		t.Fatalf("unexpected store-lazy PVC: %+v", lazyPVC)
	}
	if !okBroken || brokenPVC.Status.Phase != corev1.ClaimPending || brokenPVC.Spec.StorageClassName == nil || *brokenPVC.Spec.StorageClassName != "fast-ssd" {
		t.Fatalf("unexpected store-broken PVC: %+v", brokenPVC)
	}

	// Consumer Pod store-api mounting store-cache.
	code, body = getFixture(t, f, "/api/v1/namespaces/apps/pods")
	if code != http.StatusOK {
		t.Fatalf("GET pods: %d: %s", code, body)
	}
	var pods corev1.PodList
	if err := json.Unmarshal(body, &pods); err != nil {
		t.Fatal(err)
	}
	storePodCount := 0
	for _, p := range pods.Items {
		if p.Name == "store-api" && p.UID == "store-api-pod-uid-current" && p.Spec.NodeName == "node-worker-1" {
			if len(p.Spec.Volumes) == 1 && p.Spec.Volumes[0].PersistentVolumeClaim != nil && p.Spec.Volumes[0].PersistentVolumeClaim.ClaimName == "store-cache" {
				storePodCount++
			}
		}
	}
	if storePodCount != 1 {
		t.Fatalf("expected 1 store-api Pod mounting store-cache, got %d", storePodCount)
	}

	// Composed incident scenario Deployment remains present.
	code, body = getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments")
	if code != http.StatusOK {
		t.Fatalf("GET deployments: %d: %s", code, body)
	}
	var deps appsv1.DeploymentList
	if err := json.Unmarshal(body, &deps); err != nil {
		t.Fatal(err)
	}
	hasDiagShop := false
	for _, d := range deps.Items {
		if d.Name == "diag-shop" {
			hasDiagShop = true
		}
	}
	if !hasDiagShop {
		t.Fatalf("expected diag-shop preserved when composing with --incident-scenarios")
	}

	// Current and stale Pod mount Events + ProvisioningFailed Event.
	code, body = getFixture(t, f, "/api/v1/namespaces/apps/events")
	if code != http.StatusOK {
		t.Fatalf("GET events: %d: %s", code, body)
	}
	var evs corev1.EventList
	if err := json.Unmarshal(body, &evs); err != nil {
		t.Fatal(err)
	}
	hasCur, hasStale, hasBroken := false, false, false
	for _, ev := range evs.Items {
		switch ev.InvolvedObject.UID {
		case "store-api-pod-uid-current":
			if ev.Reason == "FailedMount" && ev.Message == "store-mount-current-marker" {
				hasCur = true
			}
		case "store-api-pod-uid-stale":
			if ev.Reason == "StaleFailedMount" && ev.Message == "store-mount-stale-marker" {
				hasStale = true
			}
		case "store-broken-pvc-uid":
			if ev.Reason == "ProvisioningFailed" && ev.Message == "store-broken-prov-marker" {
				hasBroken = true
			}
		}
	}
	if !hasCur || !hasStale || !hasBroken {
		t.Fatalf("missing expected storage events: cur=%v stale=%v broken=%v", hasCur, hasStale, hasBroken)
	}

	// Clean default PVCs and forbidden namespace 403.
	code, body = getFixture(t, f, "/api/v1/namespaces/default/persistentvolumeclaims")
	if code != http.StatusOK {
		t.Fatalf("GET default/pvcs: %d: %s", code, body)
	}
	var defPVCs corev1.PersistentVolumeClaimList
	if err := json.Unmarshal(body, &defPVCs); err != nil {
		t.Fatal(err)
	}
	if len(defPVCs.Items) != 0 {
		t.Fatalf("expected clean default namespace PVCs, got %+v", defPVCs.Items)
	}
	if code, _ := getFixture(t, f, "/api/v1/namespaces/forbidden/persistentvolumeclaims"); code != http.StatusForbidden {
		t.Fatalf("expected 403 for forbidden namespace, got %d", code)
	}
}
