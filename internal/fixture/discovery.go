package fixture

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type apiFixtureResource struct {
	group, version, name, kind   string
	namespaced, table, forbidden bool
	verbs                        []string
	items                        []map[string]any
	rv                           string
	mutated                      bool
	revision                     uint64
}
type apiFixtureData struct {
	resources map[string]*apiFixtureResource
}

func fixtureAPIKey(g, v, r string) string { return g + "/" + v + "/" + r }
func fixtureAPIObject(g, v, kind, ns, name string) map[string]any {
	av := v
	if g != "" {
		av = g + "/" + v
	}
	meta := map[string]any{"name": name, "uid": g + "-" + kind + "-" + name, "resourceVersion": "object-1", "creationTimestamp": time.Now().UTC().Format(time.RFC3339), "annotations": map[string]any{"test-private": "fictional-yaml-only"}}
	if ns != "" {
		meta["namespace"] = ns
	}
	return map[string]any{"apiVersion": av, "kind": kind, "metadata": meta, "spec": map[string]any{"replicas": float64(2), "private": "fictional-yaml-only"}, "status": map[string]any{"phase": "Pending"}}
}
func (f *FakeK8sServer) EnableAPIDiscoveryScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.apiDiscovery != nil {
		return
	}
	data := &apiFixtureData{resources: map[string]*apiFixtureResource{}}
	add := func(g, v, name, kind string, ns, table, denied bool) {
		namespace := ""
		if ns {
			namespace = "apps"
		}
		r := &apiFixtureResource{group: g, version: v, name: name, kind: kind, namespaced: ns, table: table, forbidden: denied, rv: "snapshot-1", items: []map[string]any{fixtureAPIObject(g, v, kind, namespace, "demo-"+strings.ToLower(kind))}}
		data.resources[fixtureAPIKey(g, v, name)] = r
	}
	add("example.test", "v1", "widgets", "Widget", true, true, false)
	add("example.test", "v1beta1", "widgets", "Widget", true, true, false)
	add("example.test", "v1", "gadgets", "Gadget", false, true, false)
	add("other.test", "v1", "widgets", "Widget", true, true, false)
	add("recovery.test", "v1", "deleting", "Deleting", true, true, false)
	add("recovery.test", "v1", "deletingdetails", "DeletingDetail", true, true, false)
	add("recovery.test", "v1", "expiring", "Expiring", true, true, false)
	add("fallback.test", "v1", "things", "Thing", true, false, false)
	add("blocked.test", "v1", "locked", "Locked", true, true, true)
	add("apiextensions.k8s.io", "v1", "customresourcedefinitions", "CustomResourceDefinition", false, true, false)
	add("", "v1", "componentstatuses", "ComponentStatus", false, false, false)
	widgets := data.resources[fixtureAPIKey("example.test", "v1", "widgets")]
	widgets.items[0]["status"] = map[string]any{
		"phase": "Pending",
		"conditions": []any{map[string]any{
			"type": "Ready", "status": "False", "reason": "Reconciling",
			"message": "Waiting for replicas", "lastTransitionTime": time.Now().UTC().Format(time.RFC3339),
		}},
	}
	for i := 0; i < 500; i++ {
		widgets.items = append(widgets.items, fixtureAPIObject("example.test", "v1", "Widget", "apps", fmt.Sprintf("widget-%03d", i)))
	}
	definition := data.resources[fixtureAPIKey("apiextensions.k8s.io", "v1", "customresourcedefinitions")].items[0]
	definition["metadata"].(map[string]any)["name"] = "widgets.example.test"
	definition["spec"] = widgetDefinitionSpec()
	definition["status"] = map[string]any{
		"storedVersions": []string{"v1"},
		"conditions":     []any{map[string]any{"type": "Established", "status": "True", "reason": "InitialNamesAccepted"}},
	}
	f.apiDiscovery = data
}
func apiFixtureJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func apiFixtureStatus(w http.ResponseWriter, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Failure", "code": code, "reason": map[int]string{400: "BadRequest", 403: "Forbidden", 404: "NotFound", 405: "MethodNotAllowed", 409: "Conflict", 410: "Expired", 422: "Invalid", 503: "ServiceUnavailable"}[code], "message": "Synthetic API scenario"})
}
func (f *FakeK8sServer) handleAPIDiscovery(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	if f.apiDiscovery == nil {
		f.mu.Unlock()
		return false
	}
	data := f.apiDiscovery
	path := strings.TrimRight(r.URL.Path, "/")
	if path == "/api" {
		f.mu.Unlock()
		apiFixtureJSON(w, map[string]any{"kind": "APIVersions", "apiVersion": "v1", "versions": []string{"v1"}})
		return true
	}
	if path == "/apis" {
		groups := map[string][]string{"broken.test": {"v1"}}
		for _, item := range data.resources {
			if item.group != "" {
				exists := false
				for _, v := range groups[item.group] {
					if v == item.version {
						exists = true
					}
				}
				if !exists {
					groups[item.group] = append(groups[item.group], item.version)
				}
			}
		}
		names := []string{}
		for name := range groups {
			names = append(names, name)
		}
		sort.Strings(names)
		out := []any{}
		for _, name := range names {
			versions := groups[name]
			sort.Strings(versions)
			list := []any{}
			for _, v := range versions {
				list = append(list, map[string]any{"groupVersion": name + "/" + v, "version": v})
			}
			preferred := "v1"
			hasV1 := false
			for _, v := range versions {
				if v == "v1" {
					hasV1 = true
					break
				}
			}
			if !hasV1 && len(versions) > 0 {
				preferred = versions[0]
			}
			out = append(out, map[string]any{"name": name, "versions": list, "preferredVersion": map[string]any{"groupVersion": name + "/" + preferred, "version": preferred}})
		}
		f.mu.Unlock()
		apiFixtureJSON(w, map[string]any{"kind": "APIGroupList", "apiVersion": "v1", "groups": out})
		return true
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	group, version := "", ""
	offset := 0
	if len(parts) >= 2 && parts[0] == "api" {
		version = parts[1]
		offset = 2
	} else if len(parts) >= 3 && parts[0] == "apis" {
		group, version = parts[1], parts[2]
		offset = 3
	} else {
		f.mu.Unlock()
		return false
	}
	if group == "broken.test" {
		f.mu.Unlock()
		apiFixtureStatus(w, 503)
		return true
	}
	if len(parts) == offset {
		resources := []any{}
		for _, item := range data.resources {
			if item.group == group && item.version == version {
				verbs := []string{"get", "list", "watch"}
				if len(item.verbs) > 0 {
					verbs = append([]string(nil), item.verbs...)
				} else if item.group == "example.test" && item.name == "widgets" {
					verbs = append(verbs, "create", "update", "delete")
				}
				resources = append(resources, map[string]any{"name": item.name, "kind": item.kind, "namespaced": item.namespaced, "verbs": verbs})
			}
		}
		if group == "" {
			for _, d := range []struct {
				name, kind string
				ns         bool
			}{{"pods", "Pod", true}, {"secrets", "Secret", true}, {"nodes", "Node", false}, {"namespaces", "Namespace", false}} {
				resources = append(resources, map[string]any{"name": d.name, "kind": d.kind, "namespaced": d.ns, "verbs": []string{"get", "list", "watch"}})
			}
			if f.helmScenarios.Load() {
				resources = append(resources, map[string]any{"name": "configmaps", "kind": "ConfigMap", "namespaced": true, "verbs": []string{"get", "list", "watch", "create", "update", "patch", "delete"}})
			}
			resources = append(resources, map[string]any{"name": "pods/exec", "kind": "PodExecOptions", "verbs": []string{"get", "list"}})
		}
		f.mu.Unlock()
		gv := version
		if group != "" {
			gv = group + "/" + version
		}
		apiFixtureJSON(w, map[string]any{"apiVersion": "v1", "kind": "APIResourceList", "groupVersion": gv, "resources": resources})
		return true
	}
	rest := parts[offset:]
	ns, name := "", ""
	if len(rest) >= 3 && rest[0] == "namespaces" {
		ns = rest[1]
		rest = rest[2:]
	}
	if len(rest) < 1 || len(rest) > 2 {
		f.mu.Unlock()
		return false
	}
	if len(rest) == 2 {
		name = rest[1]
	}
	item := data.resources[fixtureAPIKey(group, version, rest[0])]
	if item == nil {
		f.mu.Unlock()
		return false
	}
	if item.forbidden || ns == "forbidden" {
		f.mu.Unlock()
		apiFixtureStatus(w, 403)
		return true
	}
	widgets := group == "example.test" && item.name == "widgets"
	if widgets {
		// Both served versions use the same storage and resource versions.
		item = data.resources[fixtureAPIKey(group, "v1", item.name)]
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		f.mu.Unlock()
		if widgets {
			f.handleWidgetWrite(w, r, item, version, ns, name)
		} else if isGitOpsFixtureResource(item) {
			f.handleGitOpsWrite(w, r, item, ns, name)
		} else {
			apiFixtureStatus(w, http.StatusMethodNotAllowed)
		}
		return true
	}
	if r.URL.Query().Get("watch") == "true" {
		f.mu.Unlock()
		f.watchAPIFixture(w, r, item, version)
		return true
	}
	objects := []map[string]any{}
	for _, obj := range item.items {
		meta := obj["metadata"].(map[string]any)
		if ns != "" && meta["namespace"] != ns {
			continue
		}
		if name != "" && meta["name"] != name {
			continue
		}
		if item.version != version {
			obj = maps.Clone(obj)
			obj["apiVersion"] = group + "/" + version
		}
		objects = append(objects, obj)
	}
	if name != "" {
		if len(objects) == 0 {
			f.mu.Unlock()
			apiFixtureStatus(w, 404)
			return true
		}
		b, _ := json.Marshal(objects[0])
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
		return true
	}
	start := 0
	if token := r.URL.Query().Get("continue"); token != "" {
		fields := strings.Split(token, "~")
		if len(fields) != 2 || fields[1] != item.rv {
			f.mu.Unlock()
			apiFixtureStatus(w, 410)
			return true
		}
		var err error
		start, err = strconv.Atoi(fields[0])
		if err != nil || start < 0 || start > len(objects) {
			f.mu.Unlock()
			apiFixtureStatus(w, 410)
			return true
		}
	}
	pageSize := 500
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 0 {
			f.mu.Unlock()
			apiFixtureStatus(w, http.StatusBadRequest)
			return true
		}
		if parsed > 0 {
			pageSize = min(parsed, 500)
		}
	}
	end := min(start+pageSize, len(objects))
	next := ""
	if end < len(objects) {
		next = strconv.Itoa(end) + "~" + item.rv
	}
	meta := map[string]any{"resourceVersion": item.rv, "continue": next}
	av := version
	if group != "" {
		av = group + "/" + version
	}
	var out any = map[string]any{"apiVersion": av, "kind": item.kind + "List", "metadata": meta, "items": objects[start:end]}
	if strings.Contains(r.Header.Get("Accept"), "as=Table") && item.table {
		rows := []any{}
		for _, obj := range objects[start:end] {
			status, _ := obj["status"].(map[string]any)
			spec, _ := obj["spec"].(map[string]any)
			rows = append(rows, map[string]any{"cells": []any{obj["metadata"].(map[string]any)["name"], status["phase"], spec["replicas"]}, "object": map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadata", "metadata": obj["metadata"]}})
		}
		out = map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "Table", "metadata": meta, "columnDefinitions": []any{map[string]any{"name": "Name", "type": "string", "format": "name"}, map[string]any{"name": "Phase", "type": "string"}, map[string]any{"name": "Replicas", "type": "integer"}}, "rows": rows}
	}
	encoded, _ := json.Marshal(out)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(encoded)
	return true
}
func (f *FakeK8sServer) watchAPIFixture(w http.ResponseWriter, r *http.Request, item *apiFixtureResource, version string) {
	if item.group == "recovery.test" && item.name == "expiring" {
		f.mu.Lock()
		expired := r.URL.Query().Get("resourceVersion") == "snapshot-1"
		if expired && !item.mutated {
			item.mutated = true
			item.rv = "snapshot-2"
			item.items[0]["status"].(map[string]any)["phase"] = "Recovered"
			item.items[0]["metadata"].(map[string]any)["resourceVersion"] = "object-2"
		}
		f.mu.Unlock()
		if expired {
			apiFixtureStatus(w, http.StatusGone)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}
	send := func(kind string, obj any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"type": kind, "object": obj})
		flusher.Flush()
	}
	f.mu.Lock()
	objects := []any{}
	for _, obj := range item.items {
		meta := obj["metadata"].(map[string]any)
		ns := ""
		parts := strings.Split(r.URL.Path, "/")
		for i, p := range parts {
			if p == "namespaces" && i+1 < len(parts) {
				ns = parts[i+1]
			}
		}
		if ns == "" || meta["namespace"] == ns {
			b, _ := json.Marshal(obj)
			var copy map[string]any
			json.Unmarshal(b, &copy)
			if item.version != version {
				copy["apiVersion"] = item.group + "/" + version
			}
			objects = append(objects, copy)
		}
	}
	f.mu.Unlock()
	flusher.Flush()
	// Deliberately replay one identical row to exercise client duplicate suppression.
	for _, obj := range objects[:min(len(objects), 1)] {
		send("ADDED", obj)
	}
	if item.group == "example.test" && version == "v1" && item.name == "widgets" && len(objects) > 0 {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		}
		f.mu.Lock()
		var modified map[string]any
		if !item.mutated && len(item.items) > 0 {
			item.mutated = true
			item.rv = "snapshot-2"
			item.items[0]["status"].(map[string]any)["phase"] = "Updated"
			item.items[0]["metadata"].(map[string]any)["resourceVersion"] = "object-2"
			b, _ := json.Marshal(item.items[0])
			json.Unmarshal(b, &modified)
		}
		f.mu.Unlock()
		if modified != nil {
			send("MODIFIED", modified)
		}
	}
	if item.group == "recovery.test" && (item.name == "deleting" || item.name == "deletingdetails") && len(objects) > 0 {
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		}
		f.mu.Lock()
		deleted := !item.mutated
		if deleted {
			item.mutated = true
			item.rv = "snapshot-2"
			item.items = nil
		}
		f.mu.Unlock()
		if deleted {
			send("DELETED", objects[0])
		}
	}
	<-r.Context().Done()
}
