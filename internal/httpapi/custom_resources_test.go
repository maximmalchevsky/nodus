package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"nodus/internal/clusters"
	"nodus/internal/fixture"
	"nodus/internal/kube"
	"nodus/internal/security"
)

func TestCustomResourceActions(t *testing.T) {
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.EnableAPIDiscoveryScenarios()
	cfg, err := f.GenerateKubeconfig("test")
	if err != nil {
		t.Fatal(err)
	}
	registry := clusters.NewRegistry(nil)
	defer registry.Close()
	inst, err := registry.Register("fixture", "Synthetic", "test", f.URL, "test", false, cfg)
	if err != nil {
		t.Fatal(err)
	}
	sessions := security.NewSessionManager(time.Hour)
	defer sessions.Close()
	const origin = "http://localhost"
	server, err := NewServer(ServerConfig{Registry: registry, Sessions: sessions, SecurityGuard: security.NewSecurityGuard(security.GuardConfig{Sessions: sessions, AllowedHosts: []string{"localhost"}, AllowedOrigins: []string{origin}}), EnableResourceActions: true})
	if err != nil {
		t.Fatal(err)
	}
	session := sessions.CreateSession()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/v1/clusters/fixture/custom-definitions/widgets.example.test", nil)
	req.AddCookie(&http.Cookie{Name: security.SessionCookieName, Value: session.ID})
	resp, err := server.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var def kube.CustomDefinition
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&def) != nil || len(def.Versions) != 2 || !strings.Contains(string(def.Versions[0].Schema), "replicas") {
		t.Fatalf("expected both served schemas, status %d: %+v", resp.StatusCode, def)
	}

	const path = "custom/example.test/v1/widgets/"
	const body = "apiVersion: example.test/v1\nkind: Widget\nmetadata: {name: sample, namespace: default}\nspec: {replicas: 2}\n"
	create := kube.CustomIntent{Action: "create", Name: "sample", Namespace: "default", YAML: body}
	run := func(op string, payload any, code int) map[string]any {
		t.Helper()
		return requestAction(t, server, session, origin, path+op, payload, code)
	}
	preview := func(i kube.CustomIntent) customCommit {
		t.Helper()
		p := run("preview", i, 200)
		if (p["before"] == "") != (i.Action == "create") || (p["after"] == "") != (i.Action == "delete") {
			t.Fatalf("invalid preview for %s", i.Action)
		}
		return customCommit{Intent: i, PreviewID: p["previewId"].(string), Confirmed: true}
	}
	for _, bad := range []string{"custom/_core/v1/pods/preview", "custom/apiextensions.k8s.io/v1/customresourcedefinitions/preview"} {
		requestAction(t, server, session, origin, bad, create, 400)
	}
	for _, manifest := range []string{
		strings.Replace(body, "namespace: default", "namespace: other", 1),
		strings.Replace(body, "kind: Widget", "kind: Another", 1),
		strings.Replace(body, "replicas: 2", "replicas: 2, replicas: 5", 1),
		body + "status: {phase: Ready}\n",
	} {
		invalid := create
		invalid.YAML = manifest
		run("preview", invalid, 400)
	}
	if f.MutationCount() != 0 {
		t.Fatal("invalid intent reached Kubernetes write endpoints")
	}
	invalid := create
	invalid.YAML += "---\nkind: Widget"
	run("preview", invalid, 400)
	invalid.YAML = strings.Replace(body, "replicas: 2", "", 1)
	run("preview", invalid, 422)
	target := kube.ResourceTarget{Group: "example.test", Version: "v1", Resource: "widgets"}
	beta := target
	beta.Version = "v1beta1"
	ctx := t.Context()
	verifyAbsent := func() {
		t.Helper()
		_, err := inst.Client.GetGeneric(ctx, target, "default", "sample")
		if err == nil || security.SanitizeK8sError(err).Status != 404 {
			t.Fatalf("expected object to be absent: %v", err)
		}
	}
	p := preview(create)
	verifyAbsent()
	requestAction(t, server, sessions.CreateSession(), origin, path+"commit", p, 409)
	requestAction(t, server, session, origin, "custom/example.test/v1beta1/widgets/commit", p, 409)
	p = preview(create)
	p.Intent.YAML = strings.Replace(body, "2", "5", 1)
	run("commit", p, 409)
	verifyAbsent()
	p = preview(create)
	run("commit", p, 200)
	run("commit", p, 409)
	live := func(version kube.ResourceTarget) kube.CustomIntent {
		t.Helper()
		raw, err := inst.Client.GetGenericYAML(ctx, version, "default", "sample")
		if err != nil {
			t.Fatal(err)
		}
		var o struct {
			Metadata struct{ UID, ResourceVersion string }
		}
		if err := yaml.Unmarshal(raw, &o); err != nil {
			t.Fatal(err)
		}
		return kube.CustomIntent{Action: "edit", Name: "sample", Namespace: "default", UID: o.Metadata.UID, ResourceVersion: o.Metadata.ResourceVersion, YAML: string(raw)}
	}
	if !strings.Contains(live(beta).YAML, "example.test/v1beta1") {
		t.Fatal("missing served version")
	}
	edit := live(target)
	edit.YAML = strings.Replace(edit.YAML, "replicas: 2", "replicas: 5", 1)
	p = preview(edit)
	stale := preview(edit)
	if strings.Contains(live(beta).YAML, "replicas: 5") {
		t.Fatal("preview persisted")
	}
	run("commit", p, 200)
	run("commit", stale, 409)
	if !strings.Contains(live(beta).YAML, "replicas: 5") {
		t.Fatal("edit not visible across versions")
	}
	del := live(target)
	del.Action = "delete"
	del.YAML = ""
	p = preview(del)
	run("commit", p, 400)
	wrong := "wrong"
	p.TypedName = &wrong
	run("commit", p, 400)
	live(target)
	p.TypedName = &del.Name
	run("commit", p, 200)
	verifyAbsent()
}

func TestCustomActionsDisabled(t *testing.T) {
	f := &workloadFixture{}
	s, session, _ := actionTestServer(t, false, f)
	for _, op := range []string{"preview", "commit"} {
		requestAction(t, s, session, "http://localhost", "custom/example.test/v1/widgets/"+op, kube.CustomIntent{}, 403)
	}
	if f.readCount != 0 || f.patchCount != 0 {
		t.Fatal("disabled actions reached upstream")
	}
}
