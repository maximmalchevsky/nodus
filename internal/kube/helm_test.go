package kube

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHelmStorageRecord(t *testing.T) {
	const raw = `{"name":"web","namespace":"apps","version":2,"chart":{"metadata":{"name":"nginx","appVersion":"1.0"}},"info":{"status":"deployed"},"manifest":"sensitive","config":{"token":"sensitive"}}`
	id := HelmIdentity{"apps", "web", 2, "uid", "rv"}
	s := corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: id.secretName(), Namespace: "apps", UID: "uid", ResourceVersion: "rv", Labels: map[string]string{"version": "2", "owner": "helm", "name": "web", "status": "deployed"}},
		Type:       "helm.sh/release.v1",
		Data:       map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString([]byte(raw)))},
	}
	budget := helmMaxRelease
	got, _, err := decodeHelm(&s, &budget)
	if err != nil || got.HelmIdentity != id || got.Chart != "nginx" || got.AppVersion != "1.0" {
		t.Fatalf("uncompressed record: %+v %v", got, err)
	}
	for _, corrupt := range []func(*corev1.Secret){
		func(s *corev1.Secret) { s.Name = "unrelated" },
		func(s *corev1.Secret) { s.Type = "Opaque" },
		func(s *corev1.Secret) { s.Namespace = "other" },
		func(s *corev1.Secret) { s.Labels["status"] = "failed" },
		func(s *corev1.Secret) { s.Labels["owner"] = "manual" },
		func(s *corev1.Secret) { s.Data["release"] = []byte("malformed") },
		func(s *corev1.Secret) {
			s.Data["release"] = []byte(base64.StdEncoding.EncodeToString([]byte(strings.Replace(raw, "web", "other", 1))))
		},
	} {
		c := s.DeepCopy()
		corrupt(c)
		if _, _, err := decodeHelm(c, &budget); err == nil {
			t.Fatal("malformed record accepted")
		}
	}
	var b bytes.Buffer
	writer := gzip.NewWriter(&b)
	for range 17 {
		if _, err := writer.Write(make([]byte, 1<<20)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	s.Data["release"] = []byte(base64.StdEncoding.EncodeToString(b.Bytes()))
	budget = helmMaxRelease
	if _, _, err := decodeHelm(&s, &budget); err == nil || budget != -1 {
		t.Fatalf("gzip limit not enforced: budget %d", budget)
	}
}
