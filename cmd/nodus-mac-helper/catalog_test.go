package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCatalogActionsAllKindsAndRedaction(t *testing.T) {
	created := metav1.NewTime(time.Unix(1700010000, 0))
	startTime := metav1.NewTime(time.Unix(1700010100, 0))
	completeTime := metav1.NewTime(time.Unix(1700010142, 0))
	lastSched := metav1.NewTime(time.Unix(1700010200, 0))
	i32 := func(v int32) *int32 { return &v }
	bTrue := true
	tz := "UTC"
	sc := "fast-ssd"
	envCanary := []corev1.EnvVar{{Name: "ENV_KEY", Value: "CANARY_ENV_VALUE"}}
	annCanary := map[string]string{"note": "CANARY_ANNOTATION"}

	cases := []struct {
		action     string
		wantPath   string
		payload    any
		wantFields map[string]string
		wantLists  map[string][]string
		canaries   []string
	}{
		{
			action:   "namespaceList",
			wantPath: "/api/v1/namespaces",
			payload: corev1.NamespaceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NamespaceList"},
				Items: []corev1.Namespace{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-ns", Name: "apps", CreationTimestamp: created, Annotations: annCanary},
					Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
				}},
			},
			wantFields: map[string]string{"status": "Active"},
			wantLists:  map[string][]string{},
			canaries:   []string{"CANARY_ANNOTATION"},
		},
		{
			action:   "replicaSets",
			wantPath: "/apis/apps/v1/replicasets",
			payload: appsv1.ReplicaSetList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSetList"},
				Items: []appsv1.ReplicaSet{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-rs", Name: "api-abc", Namespace: "apps", CreationTimestamp: created, Annotations: annCanary},
					Spec: appsv1.ReplicaSetSpec{
						Replicas: i32(3),
						Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
							{Name: "api", Image: "ghcr.io/org/api:1", Env: envCanary},
							{Name: "dup", Image: "ghcr.io/org/api:1"},
						}}},
					},
					Status: appsv1.ReplicaSetStatus{Replicas: 3, ReadyReplicas: 2},
				}},
			},
			wantFields: map[string]string{"desired": "3", "current": "3", "ready": "2"},
			wantLists:  map[string][]string{"images": {"ghcr.io/org/api:1"}},
			canaries:   []string{"CANARY_ANNOTATION", "CANARY_ENV_VALUE"},
		},
		{
			action:   "statefulSets",
			wantPath: "/apis/apps/v1/statefulsets",
			payload: appsv1.StatefulSetList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSetList"},
				Items: []appsv1.StatefulSet{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-ss", Name: "db", Namespace: "apps", CreationTimestamp: created},
					Spec: appsv1.StatefulSetSpec{
						Replicas: i32(2),
						Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pg", Image: "postgres:16", Env: envCanary}}}},
					},
					Status: appsv1.StatefulSetStatus{Replicas: 2, ReadyReplicas: 2, UpdatedReplicas: 1},
				}},
			},
			wantFields: map[string]string{"desired": "2", "current": "2", "ready": "2", "updated": "1"},
			wantLists:  map[string][]string{"images": {"postgres:16"}},
			canaries:   []string{"CANARY_ENV_VALUE"},
		},
		{
			action:   "daemonSets",
			wantPath: "/apis/apps/v1/daemonsets",
			payload: appsv1.DaemonSetList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DaemonSetList"},
				Items: []appsv1.DaemonSet{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-ds", Name: "agent", Namespace: "ops", CreationTimestamp: created},
					Spec: appsv1.DaemonSetSpec{
						Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent", Image: "agent:v1", Env: envCanary}}}},
					},
					Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 4, CurrentNumberScheduled: 4, NumberReady: 3, UpdatedNumberScheduled: 4, NumberAvailable: 3},
				}},
			},
			wantFields: map[string]string{"desired": "4", "current": "4", "ready": "3", "updated": "4", "available": "3"},
			wantLists:  map[string][]string{"images": {"agent:v1"}},
			canaries:   []string{"CANARY_ENV_VALUE"},
		},
		{
			action:   "jobs",
			wantPath: "/apis/batch/v1/jobs",
			payload: batchv1.JobList{
				TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "JobList"},
				Items: []batchv1.Job{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-job", Name: "migrate", Namespace: "apps", CreationTimestamp: created},
					Spec: batchv1.JobSpec{
						Completions: i32(2),
						Template:    corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "mig", Image: "mig:1", Env: envCanary}}}},
					},
					Status: batchv1.JobStatus{
						Succeeded:      1,
						Active:         1,
						Failed:         0,
						StartTime:      &startTime,
						CompletionTime: &completeTime,
					},
				}},
			},
			wantFields: map[string]string{"completions": "1/2", "duration": "42", "active": "1", "failed": "0", "status": "Running"},
			wantLists:  map[string][]string{"images": {"mig:1"}},
			canaries:   []string{"CANARY_ENV_VALUE"},
		},
		{
			action:   "cronJobs",
			wantPath: "/apis/batch/v1/cronjobs",
			payload: batchv1.CronJobList{
				TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "CronJobList"},
				Items: []batchv1.CronJob{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-cj", Name: "backup", Namespace: "ops", CreationTimestamp: created},
					Spec: batchv1.CronJobSpec{
						Schedule: "0 * * * *",
						Suspend:  &bTrue,
						TimeZone: &tz,
						JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{
							Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "bkp", Image: "bkp:2", Env: envCanary}}}},
						}},
					},
					Status: batchv1.CronJobStatus{
						Active:           []corev1.ObjectReference{{Name: "backup-1"}},
						LastScheduleTime: &lastSched,
					},
				}},
			},
			wantFields: map[string]string{"schedule": "0 * * * *", "suspend": "true", "active": "1", "lastSchedule": "1700010200", "timeZone": "UTC"},
			wantLists:  map[string][]string{"images": {"bkp:2"}},
			canaries:   []string{"CANARY_ENV_VALUE"},
		},
		{
			action:   "networkPolicies",
			wantPath: "/apis/networking.k8s.io/v1/networkpolicies",
			payload: networkingv1.NetworkPolicyList{
				TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicyList"},
				Items: []networkingv1.NetworkPolicy{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-np", Name: "deny-all", Namespace: "apps", CreationTimestamp: created, Annotations: annCanary},
					Spec: networkingv1.NetworkPolicySpec{
						PodSelector: metav1.LabelSelector{
							MatchLabels: map[string]string{"app": "api", "tier": "web"},
							MatchExpressions: []metav1.LabelSelectorRequirement{
								{Key: "env", Operator: metav1.LabelSelectorOpIn, Values: []string{"prod", "stage"}},
							},
						},
						Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
						Egress:      []networkingv1.NetworkPolicyEgressRule{{}, {}},
						PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
					},
				}},
			},
			wantFields: map[string]string{"podSelector": "app=api, tier=web, env In (prod,stage)", "ingressRules": "1", "egressRules": "2"},
			wantLists:  map[string][]string{"policyTypes": {"Ingress", "Egress"}},
			canaries:   []string{"CANARY_ANNOTATION"},
		},
		{
			action:   "configMaps",
			wantPath: "/api/v1/configmaps",
			payload: corev1.ConfigMapList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMapList"},
				Items: []corev1.ConfigMap{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-cm", Name: "app-cfg", Namespace: "apps", CreationTimestamp: created, Annotations: annCanary},
					Immutable:  &bTrue,
					Data:       map[string]string{"z.conf": "CANARY_CM_VALUE"},
					BinaryData: map[string][]byte{"a.bin": []byte("CANARY_CM_BINARY")},
				}},
			},
			wantFields: map[string]string{"dataCount": "2", "immutable": "true"},
			wantLists:  map[string][]string{"dataKeys": {"a.bin", "z.conf"}},
			canaries:   []string{"CANARY_ANNOTATION", "CANARY_CM_VALUE", "CANARY_CM_BINARY", "Q0FOQVJZX0NNX0JJTkFSWQ=="},
		},
		{
			action:   "secrets",
			wantPath: "/api/v1/secrets",
			payload: corev1.SecretList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"},
				Items: []corev1.Secret{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-sec", Name: "creds", Namespace: "apps", CreationTimestamp: created, Annotations: annCanary},
					Type:       corev1.SecretTypeTLS,
					Immutable:  &bTrue,
					Data:       map[string][]byte{"tls.key": []byte("CANARY_SECRET_DATA")},
					StringData: map[string]string{"tls.crt": "CANARY_SECRET_STRING"},
				}},
			},
			wantFields: map[string]string{"type": "kubernetes.io/tls", "dataCount": "2", "immutable": "true"},
			wantLists:  map[string][]string{"dataKeys": {"tls.crt", "tls.key"}},
			canaries:   []string{"CANARY_ANNOTATION", "CANARY_SECRET_DATA", "CANARY_SECRET_STRING", "Q0FOQVJZX1NFQ1JFVF9EQVRB"},
		},
		{
			action:   "persistentVolumeClaims",
			wantPath: "/api/v1/persistentvolumeclaims",
			payload: corev1.PersistentVolumeClaimList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaimList"},
				Items: []corev1.PersistentVolumeClaim{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-pvc", Name: "data-0", Namespace: "apps", CreationTimestamp: created, Annotations: annCanary},
					Spec: corev1.PersistentVolumeClaimSpec{
						VolumeName:       "pv-1",
						AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						StorageClassName: &sc,
						Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}},
					},
					Status: corev1.PersistentVolumeClaimStatus{
						Phase:    corev1.ClaimBound,
						Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
					},
				}},
			},
			wantFields: map[string]string{"status": "Bound", "volume": "pv-1", "capacity": "10Gi", "accessModes": "ReadWriteOnce", "storageClass": "fast-ssd"},
			wantLists:  map[string][]string{},
			canaries:   []string{"CANARY_ANNOTATION"},
		},
		{
			action:   "persistentVolumes",
			wantPath: "/api/v1/persistentvolumes",
			payload: corev1.PersistentVolumeList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeList"},
				Items: []corev1.PersistentVolume{{
					ObjectMeta: metav1.ObjectMeta{UID: "u-pv", Name: "pv-1", CreationTimestamp: created, Annotations: annCanary},
					Spec: corev1.PersistentVolumeSpec{
						Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("20Gi")},
						AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce, corev1.ReadOnlyMany},
						PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
						StorageClassName:              sc,
						ClaimRef:                      &corev1.ObjectReference{Namespace: "apps", Name: "data-0"},
						PersistentVolumeSource: corev1.PersistentVolumeSource{
							HostPath: &corev1.HostPathVolumeSource{Path: "/CANARY_HOST_PATH"},
						},
					},
					Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
				}},
			},
			wantFields: map[string]string{"status": "Bound", "capacity": "20Gi", "accessModes": "ReadWriteOnce, ReadOnlyMany", "reclaimPolicy": "Retain", "claim": "apps/data-0", "storageClass": "fast-ssd"},
			wantLists:  map[string][]string{},
			canaries:   []string{"CANARY_ANNOTATION", "CANARY_HOST_PATH"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			var seenPath string
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				seenPath = r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tc.payload)
			}))
			defer srv.Close()

			kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
			_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
				"action":     tc.action,
				"kubeconfig": kc,
			}), 5*time.Second)

			if seenPath != tc.wantPath {
				t.Fatalf("got path %q, want %q", seenPath, tc.wantPath)
			}
			if strings.Contains(raw, "null") {
				t.Fatalf("unexpected null in response: %s", raw)
			}
			for _, canary := range tc.canaries {
				if strings.Contains(raw, canary) {
					t.Fatalf("leaked canary %q in %s response: %s", canary, tc.action, raw)
				}
			}

			var resp CatalogResponse
			if err := json.Unmarshal([]byte(raw), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Truncated || len(resp.Items) != 1 {
				t.Fatalf("unexpected response: %+v", resp)
			}
			got := resp.Items[0]
			if got.CreatedAt != 1700010000 {
				t.Fatalf("unexpected createdAt: %d", got.CreatedAt)
			}
			if !reflect.DeepEqual(got.Fields, tc.wantFields) {
				t.Fatalf("fields mismatch:\ngot:  %#v\nwant: %#v", got.Fields, tc.wantFields)
			}
			if !reflect.DeepEqual(got.Lists, tc.wantLists) {
				t.Fatalf("lists mismatch:\ngot:  %#v\nwant: %#v", got.Lists, tc.wantLists)
			}
		})
	}
}

func TestCatalogScopeRBACAndPaging(t *testing.T) {
	t.Run("cluster-scoped-reject-namespace-and-namespaced-scoping", func(t *testing.T) {
		var hits atomic.Int32
		var seenPath string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.ConfigMapList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMapList"},
				ListMeta: metav1.ListMeta{Continue: "stuck-cm"},
				Items:    []corev1.ConfigMap{},
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		for _, clusterAction := range []string{"namespaceList", "persistentVolumes"} {
			resp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
				"action":     clusterAction,
				"kubeconfig": kc,
				"namespace":  "apps",
			}), 5*time.Second)
			assertErrorCode(t, resp, errInvalidRequest)
		}
		badNSResp, _ := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "configMaps",
			"kubeconfig": kc,
			"namespace":  "BAD/NS",
		}), 5*time.Second)
		assertErrorCode(t, badNSResp, errInvalidRequest)
		if hits.Load() != 0 {
			t.Fatalf("expected 0 requests on rejected namespace, got %d", hits.Load())
		}

		_, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "configMaps",
			"kubeconfig": kc,
			"namespace":  "apps",
		}), 5*time.Second)
		if seenPath != "/api/v1/namespaces/apps/configmaps" {
			t.Fatalf("unexpected path: %q", seenPath)
		}
		if !strings.Contains(raw, `"items":[]`) || !strings.Contains(raw, `"truncated":true`) || hits.Load() != 2 {
			t.Fatalf("unexpected duplicate-token/non-null result: raw=%s hits=%d", raw, hits.Load())
		}
	})

	t.Run("rbac-forbidden-no-leak", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Code:     http.StatusForbidden,
				Message:  "secret-catalog-rbac",
			})
		}))
		defer srv.Close()

		kc := makeKubeconfig(t, srv.URL, serverCAPEM(t, srv), "tok-1", false)
		resp, raw := runJSON(t, context.Background(), marshalReq(t, map[string]any{
			"action":     "secrets",
			"kubeconfig": kc,
			"namespace":  "apps",
		}), 5*time.Second)
		assertErrorCode(t, resp, errForbidden)
		if strings.Contains(raw, "secret-catalog-rbac") {
			t.Fatalf("raw RBAC message leaked: %s", raw)
		}
	})
}
