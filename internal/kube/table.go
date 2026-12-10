package kube

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"

	"nodus/internal/security"
)

type GenericColumn struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Format      string `json:"format,omitempty"`
	Description string `json:"description,omitempty"`
	Priority    int32  `json:"priority,omitempty"`
}
type GenericRow struct {
	Metadata map[string]any `json:"metadata"`
	Cells    []any          `json:"cells"`
}
type GenericCollectionResponse struct {
	Target          ResourceTarget  `json:"target"`
	View            string          `json:"view"`
	Columns         []GenericColumn `json:"columns"`
	Rows            []GenericRow    `json:"rows"`
	ResourceVersion string          `json:"resourceVersion"`
	Continue        string          `json:"continue,omitempty"`
}

func (c *K8sClient) ListGeneric(ctx context.Context, t ResourceTarget, namespace, view, cont string) (GenericCollectionResponse, error) {
	out := GenericCollectionResponse{Target: t, View: "metadata", Columns: []GenericColumn{}, Rows: []GenericRow{}}
	if view != "" && view != "table" && view != "metadata" {
		return out, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Invalid collection view")
	}
	d, err := c.ResolveGeneric(ctx, t, "list", namespace, false)
	if err != nil {
		return out, err
	}
	q := url.Values{"limit": {strconv.Itoa(500)}}
	if cont != "" {
		q.Set("continue", cont)
	}
	accept := "application/json"
	if view != "metadata" {
		accept = "application/json;as=Table;g=meta.k8s.io;v=v1,application/json"
		q.Set("includeObject", "Metadata")
	}
	body, status, err := c.genericGET(ctx, t, namespace, "", accept, q)
	if err != nil {
		if status == 404 {
			if _, refreshErr := c.Discover(ctx, true); refreshErr == nil {
				if _, resolveErr := c.ResolveGeneric(ctx, t, "list", namespace, false); resolveErr != nil {
					return out, resolveErr
				}
			}
		}
		return out, err
	}
	if status == 406 {
		q.Del("includeObject")
		body, _, err = c.genericGET(ctx, t, namespace, "", "application/json", q)
		if err != nil {
			return out, err
		}
	}
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil {
		return out, badPayload()
	}
	if payload["kind"] == "Table" {
		parsed, identityMissing, err := parseGenericTable(d, payload, namespace)
		if err != nil {
			return out, err
		}
		if !identityMissing {
			return parsed, nil
		}
		// A row without trusted metadata cannot be linked using a display cell.
		q.Del("includeObject")
		body, _, err = c.genericGET(ctx, t, namespace, "", "application/json", q)
		if err != nil {
			return out, err
		}
		payload = nil
		if json.Unmarshal(body, &payload) != nil {
			return out, badPayload()
		}
	}
	kind, _ := payload["kind"].(string)
	if payload["apiVersion"] != apiVersion(t) || (kind != d.Kind+"List" && kind != "List") {
		return out, badPayload()
	}
	out.ResourceVersion, out.Continue, err = collectionMeta(payload)
	if err != nil {
		return out, err
	}
	items, ok := payload["items"].([]any)
	if !ok {
		return out, badPayload()
	}
	if len(items) > 500 {
		return out, tooLarge()
	}
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return out, badPayload()
		}
		if obj["apiVersion"] == nil {
			obj["apiVersion"] = apiVersion(t)
		}
		if obj["kind"] == nil {
			obj["kind"] = d.Kind
		}
		projected, err := ProjectGenericObject(d, obj, namespace, "", false)
		if err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, GenericRow{projected.Metadata, []any{}})
	}
	return out, nil
}
func collectionMeta(payload map[string]any) (string, string, error) {
	meta, ok := payload["metadata"].(map[string]any)
	if payload["metadata"] != nil && !ok {
		return "", "", badPayload()
	}
	read := func(key string) (string, bool) {
		v, exists := meta[key]
		if !exists {
			return "", true
		}
		s, ok := v.(string)
		return s, ok
	}
	rv, rvOK := read("resourceVersion")
	next, nextOK := read("continue")
	if !rvOK || !nextOK || (next != "" && rv == "") {
		return "", "", badPayload()
	}
	return rv, next, nil
}
func parseGenericTable(d DiscoveredResource, payload map[string]any, namespace string) (GenericCollectionResponse, bool, error) {
	out := GenericCollectionResponse{Target: d.ResourceTarget, View: "table", Columns: []GenericColumn{}, Rows: []GenericRow{}}
	if payload["apiVersion"] != "meta.k8s.io/v1" {
		return out, false, badPayload()
	}
	columns, ok := payload["columnDefinitions"].([]any)
	if !ok {
		return out, false, badPayload()
	}
	if len(columns) > 64 {
		return out, false, tooLarge()
	}
	for _, v := range columns {
		b, _ := json.Marshal(v)
		var column GenericColumn
		if json.Unmarshal(b, &column) != nil || column.Name == "" || column.Type == "" {
			return out, false, badPayload()
		}
		out.Columns = append(out.Columns, column)
	}
	var metaErr error
	out.ResourceVersion, out.Continue, metaErr = collectionMeta(payload)
	if metaErr != nil {
		return out, false, metaErr
	}
	rows, ok := payload["rows"].([]any)
	if !ok {
		return out, false, badPayload()
	}
	if len(rows) > 500 {
		return out, false, tooLarge()
	}
	for _, v := range rows {
		row, ok := v.(map[string]any)
		if !ok {
			return out, false, badPayload()
		}
		cells, ok := row["cells"].([]any)
		if !ok || len(cells) != len(columns) {
			return out, false, badPayload()
		}
		for _, cell := range cells {
			b, err := json.Marshal(cell)
			if err != nil {
				return out, false, badPayload()
			}
			if len(b) > 64*1024 {
				return out, false, tooLarge()
			}
		}
		obj, ok := row["object"].(map[string]any)
		if !ok {
			return out, true, nil
		}
		metadata, _ := obj["metadata"].(map[string]any)
		if metadata["name"] == nil || metadata["name"] == "" || (d.Namespaced && (metadata["namespace"] == nil || metadata["namespace"] == "")) {
			return out, true, nil
		}
		partial := obj["kind"] == "PartialObjectMetadata"
		projected, err := ProjectGenericObject(d, obj, namespace, "", partial)
		if err != nil {
			return out, false, err
		}
		out.Rows = append(out.Rows, GenericRow{projected.Metadata, cells})
	}
	return out, false, nil
}
