package fixture_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nodus/internal/fixture"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func TestAPIDiscoveryFixtureEndToEnd(t *testing.T) {
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.EnableAPIDiscoveryScenarios()
	f.EnableAPIDiscoveryScenarios()
	config, err := f.GenerateKubeconfig("fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	client, err := kube.NewK8sClient(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	catalog, err := client.Discover(ctx, false)
	if err != nil || !catalog.Partial {
		t.Fatalf("partial discovery: %v", err)
	}
	target := kube.ResourceTarget{Group: "example.test", Version: "v1", Resource: "widgets"}
	first, err := client.ListGeneric(ctx, target, "apps", "table", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Rows) != 500 || first.Continue == "" || first.View != "table" {
		t.Fatal("first native page invalid")
	}
	second, err := client.ListGeneric(ctx, target, "apps", "table", first.Continue)
	if err != nil || len(second.Rows) != 1 || second.ResourceVersion != first.ResourceVersion {
		t.Fatalf("continuation: %v", err)
	}
	encoded, _ := json.Marshal(first)
	if strings.Contains(string(encoded), "fictional-yaml-only") {
		t.Fatal("Table raw body leaked")
	}
	full, err := client.GetGenericYAML(ctx, target, "apps", "demo-widget")
	if err != nil || !strings.Contains(string(full), "fictional-yaml-only") {
		t.Fatalf("explicit YAML: %v", err)
	}
	fallback, err := client.ListGeneric(ctx, kube.ResourceTarget{Group: "fallback.test", Version: "v1", Resource: "things"}, "apps", "table", "")
	if err != nil || fallback.View != "metadata" {
		t.Fatalf("metadata fallback: %v", err)
	}
	_, err = client.ListGeneric(ctx, kube.ResourceTarget{Group: "blocked.test", Version: "v1", Resource: "locked"}, "apps", "table", "")
	if err == nil || security.SanitizeK8sError(err).Status != 403 {
		t.Fatal("403 not preserved")
	}
	definition, err := client.GetGeneric(ctx, kube.ResourceTarget{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, "_cluster", "widgets.example.test")
	if err != nil || definition.Item.Kind != "CustomResourceDefinition" {
		t.Fatalf("definition read: %v", err)
	}
	f.SetAPIDefinitionsForbidden(true)
	_, err = client.GetGeneric(ctx, kube.ResourceTarget{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}, "_cluster", "widgets.example.test")
	if err == nil || security.SanitizeK8sError(err).Status != 403 {
		t.Fatal("CRD definition denial missing")
	}
	if _, err = client.ListGeneric(ctx, target, "apps", "table", ""); err != nil {
		t.Fatalf("definition403 blocked custom instances: %v", err)
	}
	watcher, desc, err := client.WatchGeneric(ctx, target, "apps", second.ResourceVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Stop()
	modified := false
	for !modified {
		select {
		case <-ctx.Done():
			t.Fatal("watch timeout")
		case event, ok := <-watcher.ResultChan():
			if !ok {
				t.Fatal("watch ended")
			}
			obj, err := kube.GenericEventObject(desc, event.Object, "apps", false)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(obj)
			if strings.Contains(string(raw), "fictional-yaml-only") {
				t.Fatal("watch raw body leaked")
			}
			if string(event.Type) == "MODIFIED" {
				modified = true
			}
		}
	}
	refreshed, err := client.ListGeneric(ctx, target, "apps", "table", "")
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Rows[0].Cells[1] != "Updated" {
		t.Fatal("server columns did not refresh")
	}
	_, err = client.ListGeneric(ctx, target, "apps", "table", first.Continue)
	if err == nil {
		t.Fatal("expired continuation accepted")
	}
	if f.MutationCount() != 0 {
		t.Fatal("Kubernetes mutation sent")
	}
}
