package fixture

import (
	"encoding/json"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestEnableFleetVariant(t *testing.T) {
	base, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()

	variant, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer variant.Close()

	variant.EnableFleetVariant()
	variant.EnableFleetVariant() // idempotent

	code, baseBody := getFixture(t, base, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	if code != 200 {
		t.Fatalf("base GET web-frontend: expected 200, got %d: %s", code, baseBody)
	}
	var baseDep appsv1.Deployment
	if err := json.Unmarshal(baseBody, &baseDep); err != nil {
		t.Fatal(err)
	}
	if baseDep.Spec.Replicas == nil || *baseDep.Spec.Replicas != 2 {
		t.Fatalf("default fixture replicas mutated: %+v", baseDep.Spec.Replicas)
	}
	if got := baseDep.Spec.Template.Spec.Containers[0].Image; got != "ghcr.io/nodus/frontend:v1.0" {
		t.Fatalf("default fixture image mutated: %s", got)
	}
	if baseDep.Spec.Template.Spec.Containers[0].ReadinessProbe != nil {
		t.Fatalf("default fixture should not have readinessProbe")
	}

	code, varBody := getFixture(t, variant, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	if code != 200 {
		t.Fatalf("variant GET web-frontend: expected 200, got %d: %s", code, varBody)
	}
	var varDep appsv1.Deployment
	if err := json.Unmarshal(varBody, &varDep); err != nil {
		t.Fatal(err)
	}
	if varDep.Spec.Replicas == nil || *varDep.Spec.Replicas != 4 {
		t.Fatalf("expected variant replicas 4, got %+v", varDep.Spec.Replicas)
	}
	c := varDep.Spec.Template.Spec.Containers[0]
	if c.Image != "ghcr.io/nodus/frontend:v2.0" {
		t.Fatalf("expected image ghcr.io/nodus/frontend:v2.0, got %s", c.Image)
	}
	cpuReq := c.Resources.Requests[corev1.ResourceCPU]
	if cpuReq.String() != "250m" {
		t.Fatalf("expected CPU request 250m, got %s", cpuReq.String())
	}
	if c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil || c.ReadinessProbe.HTTPGet.Path != "/healthz" {
		t.Fatalf("expected HTTP readinessProbe /healthz, got %+v", c.ReadinessProbe)
	}
	if c.ReadinessProbe.HTTPGet.Port.IntVal != 8080 {
		t.Fatalf("expected readinessProbe port 8080, got %+v", c.ReadinessProbe.HTTPGet.Port)
	}
	if varDep.ResourceVersion != "902" {
		t.Fatalf("expected bumped ResourceVersion 902, got %s", varDep.ResourceVersion)
	}
	if varDep.UID != baseDep.UID {
		t.Fatalf("UID should remain unchanged: base=%s variant=%s", baseDep.UID, varDep.UID)
	}
}

func TestEnableFleetVariantAfterAcceptance(t *testing.T) {
	f, err := NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	f.EnableAcceptanceScenarios()
	f.EnableFleetVariant()

	code, body := getFixture(t, f, "/apis/apps/v1/namespaces/apps/deployments/web-frontend")
	if code != 200 {
		t.Fatalf("GET web-frontend: expected 200, got %d: %s", code, body)
	}
	var dep appsv1.Deployment
	if err := json.Unmarshal(body, &dep); err != nil {
		t.Fatal(err)
	}
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 4 {
		t.Fatalf("expected fleet-variant replicas 4 after acceptance, got %+v", dep.Spec.Replicas)
	}
	if got := dep.Spec.Template.Spec.Containers[0].Image; got != "ghcr.io/nodus/frontend:v2.0" {
		t.Fatalf("expected v2.0 image after acceptance, got %s", got)
	}
	if dep.Status.AvailableReplicas != 2 {
		t.Fatalf("expected acceptance status preserved, got %+v", dep.Status)
	}
}
