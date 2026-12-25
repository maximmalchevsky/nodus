package fixture

import (
	"encoding/json"
	"net/http"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestOperationsScenariosDefaultDisabled(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if code, _ := getFixture(t, f, "/api/v1/namespaces/apps/resourcequotas"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for resourcequotas when disabled, got %d", code)
	}
	if code, _ := getFixture(t, f, "/api/v1/namespaces/apps/limitranges"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for limitranges when disabled, got %d", code)
	}
	if code, _ := getFixture(t, f, "/apis/autoscaling/v2/namespaces/apps/horizontalpodautoscalers"); code != http.StatusNotFound {
		t.Fatalf("expected 404 for horizontalpodautoscalers when disabled, got %d", code)
	}
	code, body := getFixture(t, f, "/api/v1/namespaces/apps/secrets")
	if code != http.StatusOK {
		t.Fatalf("GET secrets: %d: %s", code, body)
	}
	var secs corev1.SecretList
	if err := json.Unmarshal(body, &secs); err != nil {
		t.Fatal(err)
	}
	for _, s := range secs.Items {
		if s.Name == "app-secret" {
			t.Fatalf("app-secret must not exist when --operations-scenarios is disabled")
		}
	}
}

func TestOperationsScenariosEnabledIdempotentAndComposable(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	f.EnableIncidentScenarios()
	f.EnableStorageScenarios()
	f.EnableOperationsScenarios()
	f.EnableOperationsScenarios() // idempotent

	// GET-only ResourceQuotas and LimitRanges.
	if code, _ := doFixtureRequest(t, f, http.MethodPost, "/api/v1/namespaces/apps/resourcequotas", "application/json", `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST resourcequotas, got %d", code)
	}
	if code, _ := getFixture(t, f, "/api/v1/namespaces/forbidden/resourcequotas"); code != http.StatusForbidden {
		t.Fatalf("expected 403 on forbidden resourcequotas, got %d", code)
	}
	if code, _ := getFixture(t, f, "/api/v1/namespaces/forbidden/limitranges"); code != http.StatusForbidden {
		t.Fatalf("expected 403 on forbidden limitranges, got %d", code)
	}

	code, body := getFixture(t, f, "/api/v1/namespaces/apps/resourcequotas")
	if code != http.StatusOK {
		t.Fatalf("GET resourcequotas: %d: %s", code, body)
	}
	var rqs corev1.ResourceQuotaList
	if err := json.Unmarshal(body, &rqs); err != nil {
		t.Fatal(err)
	}
	if len(rqs.Items) != 2 {
		t.Fatalf("expected 2 overlapping quotas, got %d", len(rqs.Items))
	}

	code, body = getFixture(t, f, "/api/v1/namespaces/apps/limitranges")
	if code != http.StatusOK {
		t.Fatalf("GET limitranges: %d: %s", code, body)
	}
	var lrs corev1.LimitRangeList
	if err := json.Unmarshal(body, &lrs); err != nil {
		t.Fatal(err)
	}
	if len(lrs.Items) != 1 || lrs.Items[0].Name != "ops-default-limits" {
		t.Fatalf("unexpected limitranges: %+v", lrs.Items)
	}

	// Clean default quotas/limitranges.
	code, body = getFixture(t, f, "/api/v1/namespaces/default/resourcequotas")
	if code != http.StatusOK {
		t.Fatalf("GET default resourcequotas: %d", code)
	}
	var defRQs corev1.ResourceQuotaList
	if err := json.Unmarshal(body, &defRQs); err != nil {
		t.Fatal(err)
	}
	if len(defRQs.Items) != 0 {
		t.Fatalf("expected empty default quotas, got %+v", defRQs.Items)
	}

	// Composed incident + storage resources remain intact.
	code, body = getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments")
	if code != http.StatusOK {
		t.Fatalf("GET deployments: %d", code)
	}
	var deps appsv1.DeploymentList
	if err := json.Unmarshal(body, &deps); err != nil {
		t.Fatal(err)
	}
	depNames := map[string]int{}
	for _, d := range deps.Items {
		depNames[d.Name]++
	}
	if depNames["diag-shop"] != 1 || depNames["ops-api"] != 1 {
		t.Fatalf("expected composed diag-shop and ops-api deployments, got %+v", depNames)
	}

	code, body = getFixture(t, f, "/api/v1/namespaces/apps/persistentvolumeclaims")
	if code != http.StatusOK {
		t.Fatalf("GET pvcs: %d", code)
	}
	var pvcs corev1.PersistentVolumeClaimList
	if err := json.Unmarshal(body, &pvcs); err != nil {
		t.Fatal(err)
	}
	pvcNames := map[string]bool{}
	for _, p := range pvcs.Items {
		pvcNames[p.Name] = true
	}
	if !pvcNames["data-pvc"] || !pvcNames["store-cache"] {
		t.Fatalf("expected existing data-pvc and composed store-cache, got %+v", pvcNames)
	}

	// CronJob, owned Jobs, and stale UID Job present without duplication.
	code, body = getFixture(t, f, "/apis/batch/v1/namespaces/apps/jobs")
	if code != http.StatusOK {
		t.Fatalf("GET jobs: %d", code)
	}
	var jobs batchv1.JobList
	if err := json.Unmarshal(body, &jobs); err != nil {
		t.Fatal(err)
	}
	jobUIDs := map[string]string{}
	for _, j := range jobs.Items {
		for _, ow := range j.OwnerReferences {
			if ow.Kind == "CronJob" && ow.Name == "ops-nightly" {
				jobUIDs[j.Name] = string(ow.UID)
			}
		}
	}
	if jobUIDs["ops-nightly-run-1"] != "ops-cron-uid-current" ||
		jobUIDs["ops-nightly-run-2"] != "ops-cron-uid-current" ||
		jobUIDs["ops-nightly-stale-job"] != "ops-cron-uid-stale" {
		t.Fatalf("unexpected ops-nightly job owners: %+v", jobUIDs)
	}

	// autoscaling/v2 HPAs (GET-only, 403 forbidden, empty default, CPU at max + missing metrics).
	if code, _ := doFixtureRequest(t, f, http.MethodPost, "/apis/autoscaling/v2/namespaces/apps/horizontalpodautoscalers", "application/json", `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST horizontalpodautoscalers, got %d", code)
	}
	if code, _ := getFixture(t, f, "/apis/autoscaling/v2/namespaces/forbidden/horizontalpodautoscalers"); code != http.StatusForbidden {
		t.Fatalf("expected 403 on forbidden horizontalpodautoscalers, got %d", code)
	}
	code, body = getFixture(t, f, "/apis/autoscaling/v2/namespaces/apps/horizontalpodautoscalers")
	if code != http.StatusOK {
		t.Fatalf("GET horizontalpodautoscalers: %d: %s", code, body)
	}
	var hpas autoscalingv2.HorizontalPodAutoscalerList
	if err := json.Unmarshal(body, &hpas); err != nil {
		t.Fatal(err)
	}
	if len(hpas.Items) != 2 || hpas.Items[0].Name != "ops-api-hpa" || hpas.Items[1].Name != "ops-worker-hpa" {
		t.Fatalf("unexpected HPAs: %+v", hpas.Items)
	}
}
