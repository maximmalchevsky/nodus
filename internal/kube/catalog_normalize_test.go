package kube

import (
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestNormalizeObjectSerializedGVKAndCopy(t *testing.T) {
	cases := []struct {
		kind, apiVersion string
		newObject        func() runtime.Object
	}{
		{"Node", "v1", func() runtime.Object { return &corev1.Node{} }},
		{"Namespace", "v1", func() runtime.Object { return &corev1.Namespace{} }},
		{"PersistentVolume", "v1", func() runtime.Object { return &corev1.PersistentVolume{} }},
		{"Pod", "v1", func() runtime.Object { return &corev1.Pod{} }},
		{"Event", "v1", func() runtime.Object { return &corev1.Event{} }},
		{"Service", "v1", func() runtime.Object { return &corev1.Service{} }},
		{"ConfigMap", "v1", func() runtime.Object { return &corev1.ConfigMap{} }},
		{"Secret", "v1", func() runtime.Object { return &corev1.Secret{} }},
		{"PersistentVolumeClaim", "v1", func() runtime.Object { return &corev1.PersistentVolumeClaim{} }},
		{"Deployment", "apps/v1", func() runtime.Object { return &appsv1.Deployment{} }},
		{"ReplicaSet", "apps/v1", func() runtime.Object { return &appsv1.ReplicaSet{} }},
		{"StatefulSet", "apps/v1", func() runtime.Object { return &appsv1.StatefulSet{} }},
		{"DaemonSet", "apps/v1", func() runtime.Object { return &appsv1.DaemonSet{} }},
		{"Job", "batch/v1", func() runtime.Object { return &batchv1.Job{} }},
		{"CronJob", "batch/v1", func() runtime.Object { return &batchv1.CronJob{} }},
		{"Ingress", "networking.k8s.io/v1", func() runtime.Object { return &networkingv1.Ingress{} }},
		{"NetworkPolicy", "networking.k8s.io/v1", func() runtime.Object { return &networkingv1.NetworkPolicy{} }},
	}
	for _, tc := range cases {
		for _, mode := range []string{"resource", "bookmark"} {
			t.Run(tc.kind+"/"+mode, func(t *testing.T) {
				obj := tc.newObject()
				accessor, err := meta.Accessor(obj)
				if err != nil {
					t.Fatal(err)
				}
				accessor.SetResourceVersion("123")
				if mode == "resource" {
					accessor.SetName("test-object")
					accessor.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "test-manager"}})
					accessor.SetAnnotations(map[string]string{"last-applied": "test-annotation-canary"})
					if secret, ok := obj.(*corev1.Secret); ok {
						secret.Data = map[string][]byte{"password": []byte("test-data-canary")}
					}
				}
				before, err := json.Marshal(obj)
				if err != nil {
					t.Fatal(err)
				}
				normalized := NormalizeObject(obj)
				encoded, err := json.Marshal(normalized)
				if err != nil {
					t.Fatal(err)
				}
				var envelope struct {
					APIVersion string                     `json:"apiVersion"`
					Kind       string                     `json:"kind"`
					Metadata   map[string]json.RawMessage `json:"metadata"`
				}
				if err := json.Unmarshal(encoded, &envelope); err != nil {
					t.Fatal(err)
				}
				if envelope.APIVersion != tc.apiVersion || envelope.Kind != tc.kind {
					t.Fatalf("serialized GVK = %s/%s, want %s/%s", envelope.APIVersion, envelope.Kind, tc.apiVersion, tc.kind)
				}
				if string(envelope.Metadata["resourceVersion"]) != `"123"` {
					t.Error("resourceVersion lost during projection")
				}
				if _, ok := envelope.Metadata["managedFields"]; ok {
					t.Error("managedFields retained in public object")
				}
				if tc.kind == "Secret" {
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(encoded, &fields); err != nil {
						t.Fatal(err)
					}
					for _, key := range []string{"data", "stringData"} {
						if _, ok := fields[key]; ok {
							t.Errorf("Secret exposes %s", key)
						}
					}
					if _, ok := envelope.Metadata["annotations"]; ok {
						t.Error("Secret exposes annotations")
					}
					for _, canary := range []string{"test-data-canary", "dGVzdC1kYXRhLWNhbmFyeQ==", "test-annotation-canary"} {
						if strings.Contains(string(encoded), canary) {
							t.Fatal("Secret canary leaked")
						}
					}
				}
				after, err := json.Marshal(obj)
				if err != nil {
					t.Fatal(err)
				}
				if string(before) != string(after) {
					t.Error("NormalizeObject mutated the source object")
				}
			})
		}
	}
}
