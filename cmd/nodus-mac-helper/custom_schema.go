package main

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"nodus/internal/kube"
)

const (
	maxSchemaBytes     = 1 * 1024 * 1024
	maxSchemaDepth     = 8
	maxSchemaFields    = 250
	maxSchemaNodes     = 2000
	maxSchemaPropBytes = 128
	maxSchemaPathBytes = 256
)

type SchemaVersion struct {
	Name    string `json:"name"`
	Served  bool   `json:"served"`
	Storage bool   `json:"storage"`
}

type SchemaField struct {
	Path     string `json:"path"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
}

type CustomSchema struct {
	Target     kube.ResourceTarget `json:"target"`
	Kind       string              `json:"kind"`
	Namespaced bool                `json:"namespaced"`
	Versions   []SchemaVersion     `json:"versions"`
	Fields     []SchemaField       `json:"fields"`
	Truncated  bool                `json:"truncated"`
}

type CustomSchemaResponse struct {
	CustomSchema CustomSchema `json:"customSchema"`
}

func runCustomSchema(ctx context.Context, client *kube.K8sClient, target kube.ResourceTarget) any {
	discovered, err := client.ResolveGeneric(ctx, target, "list", "", false)
	if err != nil {
		return ErrorResponse{Error: classifyDiscoveryError(err)}
	}

	def, err := client.CustomDefinition(ctx, target.Resource+"."+target.Group)
	if err != nil {
		return ErrorResponse{Error: classifyDiscoveryError(err)}
	}

	if def.Group != target.Group ||
		def.Resource != target.Resource ||
		def.Kind != discovered.Kind ||
		def.Namespaced != discovered.Namespaced {
		return ErrorResponse{Error: errChanged}
	}

	versions := make([]SchemaVersion, 0, len(def.Versions))
	var selected *kube.CustomVersion
	for i := range def.Versions {
		v := &def.Versions[i]
		versions = append(versions, SchemaVersion{
			Name:    v.Name,
			Served:  v.Served,
			Storage: v.Storage,
		})
		if v.Name == target.Version && v.Served {
			selected = v
		}
	}
	if selected == nil {
		return ErrorResponse{Error: errNotFound}
	}

	sort.Slice(versions, func(i, j int) bool {
		return versions[i].Name < versions[j].Name
	})

	fields, truncated, errCode := flattenOpenAPISchema(selected.Schema)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	return CustomSchemaResponse{
		CustomSchema: CustomSchema{
			Target:     target,
			Kind:       def.Kind,
			Namespaced: def.Namespaced,
			Versions:   versions,
			Fields:     fields,
			Truncated:  truncated,
		},
	}
}

type schemaFlattener struct {
	fields    []SchemaField
	truncated bool
	nodes     int
}

func flattenOpenAPISchema(raw json.RawMessage) ([]SchemaField, bool, string) {
	fields := make([]SchemaField, 0)
	if len(raw) == 0 {
		return fields, false, ""
	}
	if len(raw) > maxSchemaBytes {
		return nil, false, errTooLarge
	}

	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, false, errUnreachable
	}
	if root == nil {
		return fields, false, ""
	}

	f := &schemaFlattener{fields: fields}
	f.visitObject(root, "", 0)

	sort.Slice(f.fields, func(i, j int) bool {
		if f.fields[i].Path != f.fields[j].Path {
			return f.fields[i].Path < f.fields[j].Path
		}
		if f.fields[i].Type != f.fields[j].Type {
			return f.fields[i].Type < f.fields[j].Type
		}
		return !f.fields[i].Required && f.fields[j].Required
	})
	return f.fields, f.truncated, ""
}

func (f *schemaFlattener) canContinue() bool {
	if len(f.fields) >= maxSchemaFields || f.nodes >= maxSchemaNodes {
		f.truncated = true
		return false
	}
	return true
}

func (f *schemaFlattener) addField(path, fieldType string, required bool) bool {
	if len(path) > maxSchemaPathBytes {
		f.truncated = true
		return false
	}
	if len(f.fields) >= maxSchemaFields {
		f.truncated = true
		return false
	}
	f.fields = append(f.fields, SchemaField{
		Path:     path,
		Type:     fieldType,
		Required: required,
	})
	return true
}

func (f *schemaFlattener) visitObject(node map[string]any, prefix string, depth int) {
	rawProps, hasProps := node["properties"]
	if !hasProps || rawProps == nil {
		return
	}
	props, ok := rawProps.(map[string]any)
	if !ok {
		f.truncated = true
		return
	}
	if len(props) == 0 {
		return
	}
	if depth >= maxSchemaDepth {
		f.truncated = true
		return
	}

	reqSet := requiredFields(node)
	keys := make([]string, 0, len(props))
	for k := range props {
		if validSchemaPropertyName(k) {
			keys = append(keys, k)
		} else {
			f.truncated = true
		}
	}
	sort.Strings(keys)

	for _, key := range keys {
		if !f.canContinue() {
			return
		}
		f.nodes++

		child, ok := props[key].(map[string]any)
		if !ok {
			f.truncated = true
			continue
		}

		path := formatSchemaPath(prefix, key)
		if !f.addField(path, safeSchemaType(child), reqSet[key]) {
			continue
		}
		f.visitChildren(child, path, depth+1)
	}
}

func formatSchemaPath(prefix, key string) string {
	if strings.Contains(key, ".") {
		return prefix + `["` + key + `"]`
	}
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func (f *schemaFlattener) visitChildren(node map[string]any, path string, depth int) {
	if rawProps, hasProps := node["properties"]; hasProps && rawProps != nil {
		if _, ok := rawProps.(map[string]any); ok {
			f.visitObject(node, path, depth)
		} else {
			f.truncated = true
		}
	}
	if rawItems, hasItems := node["items"]; hasItems && rawItems != nil {
		if items, ok := rawItems.(map[string]any); ok {
			f.visitItems(items, path, depth)
		} else {
			f.truncated = true
		}
	}
}

func (f *schemaFlattener) visitItems(items map[string]any, prefix string, depth int) {
	if !f.canContinue() {
		return
	}
	if depth >= maxSchemaDepth {
		f.truncated = true
		return
	}
	f.nodes++

	itemPath := prefix + "[]"
	if !f.addField(itemPath, safeSchemaType(items), false) {
		return
	}
	f.visitChildren(items, itemPath, depth+1)
}

func requiredFields(node map[string]any) map[string]bool {
	raw, ok := node["required"].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]bool, len(raw))
	for _, entry := range raw {
		if name, ok := entry.(string); ok && name != "" {
			out[name] = true
		}
	}
	return out
}

func safeSchemaType(node map[string]any) string {
	if t, ok := node["type"].(string); ok {
		switch t {
		case "string", "integer", "number", "boolean", "array", "object", "null":
			return t
		}
	}
	if intOrStr, ok := node["x-kubernetes-int-or-string"].(bool); ok && intOrStr {
		return "integer | string"
	}
	if _, hasProps := node["properties"].(map[string]any); hasProps {
		return "object"
	}
	if _, hasItems := node["items"].(map[string]any); hasItems {
		return "array"
	}
	return "any"
}

func validSchemaPropertyName(name string) bool {
	if name == "" || len(name) > maxSchemaPropBytes {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlnum && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}
