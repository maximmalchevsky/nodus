package kube

import "testing"

func TestCollectionMetadataMustPreserveOpaqueRV(t *testing.T) {
	for _, meta := range []any{42, map[string]any{"resourceVersion": float64(1)}, map[string]any{"resourceVersion": "rv", "continue": float64(1)}, map[string]any{"continue": "token"}} {
		if _, _, err := collectionMeta(map[string]any{"metadata": meta}); err == nil {
			t.Fatalf("invalid snapshot metadata accepted: %#v", meta)
		}
	}
	rv, next, err := collectionMeta(map[string]any{"metadata": map[string]any{"resourceVersion": "opaque/not-a-number", "continue": "next+/="}})
	if err != nil || rv != "opaque/not-a-number" || next != "next+/=" {
		t.Fatal("opaque RV or token changed")
	}
}
