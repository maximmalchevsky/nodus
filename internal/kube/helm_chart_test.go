package kube

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	api "k8s.io/client-go/tools/clientcmd/api"

	"nodus/internal/security"
)

type chartEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
	mode     int64
}

func buildTestChartTGZ(t *testing.T, entries []chartEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		mode := e.mode
		if mode == 0 {
			if tf == tar.TypeDir {
				mode = 0755
			} else {
				mode = 0644
			}
		}
		size := int64(len(e.body))
		if tf == tar.TypeDir || tf == tar.TypeSymlink || tf == tar.TypeLink || tf == tar.TypeFifo || tf == tar.TypeChar {
			size = 0
		}
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: tf,
			Mode:     mode,
			Size:     size,
			Linkname: e.linkname,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func validChartEntries() []chartEntry {
	return []chartEntry{
		{name: "demo/", typeflag: tar.TypeDir},
		{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\nversion: 1.0.0\nappVersion: \"1.0\"\ntype: application\ndependencies: []\n"},
		{name: "demo/values.yaml", body: "replicaCount: 1\n"},
		{name: "demo/values.schema.json", body: `{"$schema":"https://json-schema.org/draft-07/schema#","type":"object","$defs":{"count":{"type":"integer"}},"properties":{"id":{"type":"string"},"replicaCount":{"$ref":"#/$defs/count"}}}`},
		{name: "demo/templates/configmap.yaml", body: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\ndata:\n  key: value\n"},
	}
}

func TestDecodeAndValidateHelmChartValid(t *testing.T) {
	raw := buildTestChartTGZ(t, validChartEntries())
	b64 := base64.StdEncoding.EncodeToString(raw)
	got, err := DecodeAndValidateHelmChart(b64)
	if err != nil {
		t.Fatalf("expected valid chart, got error: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatal("decoded chart bytes mismatch")
	}

	// Implicit parent dirs (no directory entries) and v1 Chart.yaml.
	raw2 := buildTestChartTGZ(t, []chartEntry{
		{name: "legacy/Chart.yaml", body: "apiVersion: v1\nname: legacy\nversion: 0.1.0+build.1\n"},
		{name: "legacy/templates/cm.yaml", body: "kind: ConfigMap\n"},
	})
	if _, err := DecodeAndValidateHelmChart(base64.StdEncoding.EncodeToString(raw2)); err != nil {
		t.Fatalf("expected valid chart without dir entries, got: %v", err)
	}
}

func TestDecodeAndValidateHelmChartRejections(t *testing.T) {
	// Base64 edge cases.
	for name, b64 := range map[string]string{
		"empty":           "",
		"whitespace":      "H4sI\nAAAA",
		"non-canonical":   "AB==",
		"oversized-b64":   strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxHelmChartBytes)+4),
		"not-gzip":        base64.StdEncoding.EncodeToString([]byte("not a gzip archive")),
		"truncated-gzip":  base64.StdEncoding.EncodeToString([]byte{0x1f, 0x8b, 0x08, 0x00}),
		"zero-after-gzip": "",
	} {
		if name == "zero-after-gzip" {
			raw := buildTestChartTGZ(t, validChartEntries())
			b64 = base64.StdEncoding.EncodeToString(append(raw, 0x00))
		}
		if _, err := DecodeAndValidateHelmChart(b64); err == nil {
			t.Fatalf("%s: expected rejection", name)
		}
	}

	// Oversized decoded (> 1 MiB).
	big := make([]byte, MaxHelmChartBytes+1)
	copy(big, helmGzipMagic)
	if _, err := DecodeAndValidateHelmChart(base64.StdEncoding.EncodeToString(big)); err == nil {
		t.Fatal("expected rejection for >1 MiB decoded chart")
	}

	// Multistream gzip.
	one := buildTestChartTGZ(t, validChartEntries())
	multi := append(append([]byte{}, one...), one...)
	if _, err := DecodeAndValidateHelmChart(base64.StdEncoding.EncodeToString(multi)); err == nil {
		t.Fatal("expected rejection for multistream gzip")
	}

	// Gzip decompression bomb (> 8 MiB uncompressed from tiny payload).
	var bombBuf bytes.Buffer
	gz := gzip.NewWriter(&bombBuf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "demo/Chart.yaml", Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len("apiVersion: v2\nname: demo\nversion: 1.0.0\n"))})
	_, _ = tw.Write([]byte("apiVersion: v2\nname: demo\nversion: 1.0.0\n"))
	_ = tw.Close()
	for range 9 {
		_, _ = gz.Write(make([]byte, 1<<20))
	}
	_ = gz.Close()
	if _, err := DecodeAndValidateHelmChart(base64.StdEncoding.EncodeToString(bombBuf.Bytes())); err == nil {
		t.Fatal("expected rejection for decompression bomb")
	}

	// Too many entries (> 256).
	many := []chartEntry{{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\nversion: 1.0.0\n"}}
	for i := range maxHelmChartEntries {
		many = append(many, chartEntry{name: fmt.Sprintf("demo/templates/f%d.yaml", i), body: "a: 1\n"})
	}
	if _, err := DecodeAndValidateHelmChart(base64.StdEncoding.EncodeToString(buildTestChartTGZ(t, many))); err == nil {
		t.Fatal("expected rejection for too many tar entries")
	}

	// Single file > 2 MiB (compresses well under 1 MiB).
	hugeFile := buildTestChartTGZ(t, []chartEntry{
		{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\nversion: 1.0.0\n"},
		{name: "demo/templates/big.yaml", body: strings.Repeat("a", maxHelmChartFileBytes+1)},
	})
	if _, err := DecodeAndValidateHelmChart(base64.StdEncoding.EncodeToString(hugeFile)); err == nil {
		t.Fatal("expected rejection for oversized member file")
	}

	baseChart := chartEntry{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\nversion: 1.0.0\n"}
	cases := map[string][]chartEntry{
		"symlink":            {baseChart, {name: "demo/templates/link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}},
		"hardlink":           {baseChart, {name: "demo/templates/hard", typeflag: tar.TypeLink, linkname: "demo/Chart.yaml"}},
		"fifo":               {baseChart, {name: "demo/templates/pipe", typeflag: tar.TypeFifo}},
		"char-device":        {baseChart, {name: "demo/templates/dev", typeflag: tar.TypeChar}},
		"abs-path":           {baseChart, {name: "/etc/passwd", body: "x"}},
		"traversal":          {baseChart, {name: "demo/../../etc/passwd", body: "x"}},
		"dot-prefix":         {{name: "./demo/Chart.yaml", body: baseChart.body}},
		"backslash":          {baseChart, {name: `demo\templates\x.yaml`, body: "x"}},
		"colon-path":         {baseChart, {name: "demo/C:evil.yaml", body: "x"}},
		"control-char-path":  {baseChart, {name: "demo/bad\nname.yaml", body: "x"}},
		"deep-path":          {baseChart, {name: "demo/" + strings.Repeat("a/", 16) + "x.yaml", body: "x"}},
		"long-path":          {baseChart, {name: "demo/" + strings.Repeat("a", 260) + ".yaml", body: "x"}},
		"two-roots":          {baseChart, {name: "other/Chart.yaml", body: baseChart.body}},
		"dup-case-path":      {baseChart, {name: "demo/templates/A.yaml", body: "x"}, {name: "demo/templates/a.yaml", body: "y"}},
		"file-dir-conflict":  {baseChart, {name: "demo/foo", body: "x"}, {name: "demo/foo/bar", body: "y"}},
		"missing-chart-yaml": {{name: "demo/values.yaml", body: "a: 1\n"}},
		"bad-api-version":    {{name: "demo/Chart.yaml", body: "apiVersion: v3\nname: demo\nversion: 1.0.0\n"}},
		"bad-chart-name":     {{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: ../evil\nversion: 1.0.0\n"}},
		"missing-version":    {{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\n"}},
		"library-chart":      {{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\nversion: 1.0.0\ntype: library\n"}},
		"chart-deps":         {{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\nversion: 1.0.0\ndependencies:\n  - name: dep\n    version: 1.0.0\n    repository: https://example.com\n"}},
		"chart-dep-anchor":   {{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: &n demo\nversion: 1.0.0\n"}},
		"chart-multi-doc":    {{name: "demo/Chart.yaml", body: "apiVersion: v2\nname: demo\nversion: 1.0.0\n---\nfoo: bar\n"}},
		"nested-tgz":         {baseChart, {name: "demo/charts/dep-1.0.0.tgz", body: "fake"}},
		"nested-tar":         {baseChart, {name: "demo/charts/dep.tar", body: "fake"}},
		"subchart-deps":      {baseChart, {name: "demo/charts/sub/Chart.yaml", body: "apiVersion: v2\nname: sub\nversion: 1.0.0\ndependencies:\n  - name: x\n    version: 1.0.0\n"}},
		"requirements-yaml":  {baseChart, {name: "demo/requirements.yaml", body: "dependencies:\n  - name: dep\n    version: 1.0.0\n    repository: https://example.com\n"}},
		"chart-lock-deps":    {baseChart, {name: "demo/Chart.lock", body: "dependencies:\n  - name: dep\n    version: 1.0.0\n    repository: https://example.com\n"}},
		"schema-http-ref":    {baseChart, {name: "demo/values.schema.json", body: `{"$ref":"https://evil.example/schema.json"}`}},
		"schema-file-ref":    {baseChart, {name: "demo/values.schema.json", body: `{"$ref":"file:///etc/passwd"}`}},
		"schema-rel-ref":     {baseChart, {name: "demo/values.schema.json", body: `{"$ref":"./other.json"}`}},
		"schema-dyn-ref":     {baseChart, {name: "demo/values.schema.json", body: `{"$dynamicRef":"https://evil.example/d.json"}`}},
		"schema-rec-ref":     {baseChart, {name: "demo/values.schema.json", body: `{"$recursiveRef":"other.json"}`}},
		"schema-ext-id":      {baseChart, {name: "demo/values.schema.json", body: `{"$id":"https://evil.example/id.json"}`}},
		"schema-rel-id":      {baseChart, {name: "demo/values.schema.json", body: `{"$id":"../other.json"}`}},
		"schema-bad-uri":     {baseChart, {name: "demo/values.schema.json", body: `{"$schema":"https://evil.example/draft"}`}},
		"schema-dup-key":     {baseChart, {name: "demo/values.schema.json", body: `{"$ref":"#/a","$ref":"#/b"}`}},
		"schema-invalid":     {baseChart, {name: "demo/values.schema.json", body: `{not json}`}},
		"schema-empty":       {baseChart, {name: "demo/values.schema.json", body: ``}},
		"schema-trailing":    {baseChart, {name: "demo/values.schema.json", body: `{}{}`}},
		"schema-deep":        {baseChart, {name: "demo/values.schema.json", body: strings.Repeat(`{"a":`, 40) + `1` + strings.Repeat(`}`, 40)}},
		"schema-subchart":    {baseChart, {name: "demo/charts/sub/values.schema.json", body: `{"$ref":"https://evil.example/s.json"}`}},
	}
	if _, _, err := validateChartEntryPath("demo/templates/f/", false); err == nil {
		t.Fatal("expected rejection for regular file with trailing slash")
	}
	for name, entries := range cases {
		raw := buildTestChartTGZ(t, entries)
		if _, err := DecodeAndValidateHelmChart(base64.StdEncoding.EncodeToString(raw)); err == nil {
			t.Fatalf("case %s: expected chart rejection", name)
		}
	}
}

func TestValidateHelmValuesYAML(t *testing.T) {
	for _, ok := range []struct {
		input string
		want  bool
	}{
		{"", false},
		{"   \n\t", false},
		{"# comment only\n", false},
		{"{}\n", true},
		{"replicaCount: 2\nimage:\n  tag: v1\n", true},
	} {
		has, err := ValidateHelmValuesYAML(ok.input)
		if err != nil || has != ok.want {
			t.Fatalf("input %q: got (%v, %v), want (%v, nil)", ok.input, has, err, ok.want)
		}
	}

	for name, bad := range map[string]string{
		"oversized":    "k: " + strings.Repeat("a", MaxHelmValuesBytes),
		"invalid-utf8": "k: \xff\xfe",
		"nul-byte":     "k: a\x00b",
		"list":         "- a\n- b\n",
		"scalar":       "hello\n",
		"null":         "null\n",
		"multi-doc":    "a: 1\n---\nb: 2\n",
		"anchor-alias": "a: &x 1\nb: *x\n",
		"explicit-tag": "a: !!str 123\n",
		"merge-key":    "a: 1\n<<: {}\n",
		"dup-key":      "a: 1\na: 2\n",
		"many-nodes":   strings.Repeat("a: 1\n", 1),
	} {
		if name == "many-nodes" {
			var b strings.Builder
			for i := range 2200 {
				fmt.Fprintf(&b, "k%d: %d\n", i, i)
			}
			bad = b.String()
		}
		if _, err := ValidateHelmValuesYAML(bad); err == nil {
			t.Fatalf("values case %s: expected rejection", name)
		}
	}
}

func TestPrepareHelmIntentAndBindingHash(t *testing.T) {
	chart1 := base64.StdEncoding.EncodeToString(buildTestChartTGZ(t, validChartEntries()))
	entries2 := validChartEntries()
	entries2[1].body = "apiVersion: v2\nname: demo\nversion: 1.0.1\nappVersion: \"1.1\"\n"
	chart2 := base64.StdEncoding.EncodeToString(buildTestChartTGZ(t, entries2))

	installID := HelmIdentity{Namespace: "apps", Name: "demo"}
	upgradeID := HelmIdentity{Namespace: "apps", Name: "demo", Revision: 2, UID: "u1", ResourceVersion: "10"}
	targetID := HelmIdentity{Namespace: "apps", Name: "demo", Revision: 1, UID: "u0", ResourceVersion: "9"}

	p1, err := PrepareHelmIntent(HelmIntent{Action: "install", Current: installID, ChartBase64: chart1, ValuesYAML: "replicaCount: 1\n"})
	if err != nil {
		t.Fatalf("install prepare failed: %v", err)
	}
	p2, err := PrepareHelmIntent(HelmIntent{Action: "install", Current: installID, ChartBase64: chart2, ValuesYAML: "replicaCount: 1\n"})
	if err != nil {
		t.Fatalf("install prepare 2 failed: %v", err)
	}
	p3, err := PrepareHelmIntent(HelmIntent{Action: "install", Current: installID, ChartBase64: chart1, ValuesYAML: "replicaCount: 2\n"})
	if err != nil {
		t.Fatalf("install prepare 3 failed: %v", err)
	}
	if p1.BindingHash() == p2.BindingHash() {
		t.Fatal("chart swap must change BindingHash")
	}
	if p1.BindingHash() == p3.BindingHash() {
		t.Fatal("values swap must change BindingHash")
	}

	for name, bad := range map[string]HelmIntent{
		"install-rev":          {Action: "install", Current: HelmIdentity{Namespace: "apps", Name: "demo", Revision: 1}, ChartBase64: chart1},
		"install-uid":          {Action: "install", Current: HelmIdentity{Namespace: "apps", Name: "demo", UID: "x"}, ChartBase64: chart1},
		"install-rv":           {Action: "install", Current: HelmIdentity{Namespace: "apps", Name: "demo", ResourceVersion: "1"}, ChartBase64: chart1},
		"install-target":       {Action: "install", Current: installID, Target: &targetID, ChartBase64: chart1},
		"install-no-chart":     {Action: "install", Current: installID},
		"upgrade-no-uid":       {Action: "upgrade", Current: HelmIdentity{Namespace: "apps", Name: "demo", Revision: 1, ResourceVersion: "1"}, ChartBase64: chart1},
		"upgrade-target":       {Action: "upgrade", Current: upgradeID, Target: &targetID, ChartBase64: chart1},
		"rollback-with-chart":  {Action: "rollback", Current: upgradeID, Target: &targetID, ChartBase64: chart1},
		"rollback-with-values": {Action: "rollback", Current: upgradeID, Target: &targetID, ValuesYAML: "a: 1\n"},
		"uninstall-with-chart": {Action: "uninstall", Current: upgradeID, ChartBase64: chart1},
		"uninstall-with-vals":  {Action: "uninstall", Current: upgradeID, ValuesYAML: "a: 1\n"},
		"unknown-action":       {Action: "template", Current: installID, ChartBase64: chart1},
	} {
		if _, err := PrepareHelmIntent(bad); err == nil {
			t.Fatalf("intent case %s: expected rejection", name)
		}
	}
}

func newSyntheticK8sClient(t *testing.T, handler http.HandlerFunc) *K8sClient {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	cfg := api.NewConfig()
	cfg.CurrentContext = "test"
	cfg.Contexts["test"] = &api.Context{Cluster: "test", AuthInfo: "test"}
	cfg.Clusters["test"] = &api.Cluster{Server: srv.URL, InsecureSkipTLSVerify: true}
	cfg.AuthInfos["test"] = &api.AuthInfo{Token: "synthetic-token"}
	raw, err := clientcmd.Write(*cfg)
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewK8sClient(raw)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func validHelmSecretJSON(ns, name string, rev int, status string) corev1.Secret {
	rec := fmt.Sprintf(`{"name":%q,"namespace":%q,"version":%d,"chart":{"metadata":{"name":"demo","version":"1.0.0","appVersion":"1.0"}},"info":{"status":%q},"manifest":"kind: ConfigMap","config":{"a":1}}`, name, ns, rev, status)
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	_, _ = gz.Write([]byte(rec))
	_ = gz.Close()
	sName := fmt.Sprintf("sh.helm.release.v1.%s.v%d", name, rev)
	return corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: sName, UID: "u1", ResourceVersion: "1", Labels: map[string]string{"owner": "helm", "name": name, "version": fmt.Sprintf("%d", rev), "status": status}},
		Type:       "helm.sh/release.v1",
		Data:       map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(b.Bytes()))},
	}
}

func TestHelmHistoryFailClosed(t *testing.T) {
	rem := int64(1)
	s1 := validHelmSecretJSON("apps", "demo", 1, "deployed")
	corrupt := s1.DeepCopy()
	corrupt.Data["release"] = []byte("corrupt")
	tamperedLabel := s1.DeepCopy()
	tamperedLabel.Labels["owner"] = "manual"

	cases := map[string]func(http.ResponseWriter, *http.Request){
		"corrupt-record": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(corev1.SecretList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"}, Items: []corev1.Secret{*corrupt}})
		},
		"tampered-label": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(corev1.SecretList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"}, Items: []corev1.Secret{*tamperedLabel}})
		},
		"duplicate-revision": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(corev1.SecretList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"}, Items: []corev1.Secret{s1, s1}})
		},
		"incomplete-list": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(corev1.SecretList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"}, ListMeta: metav1.ListMeta{RemainingItemCount: &rem}, Items: []corev1.Secret{s1}})
		},
		"upstream-403": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Failure", Reason: metav1.StatusReasonForbidden, Code: 403})
		},
		"upstream-404": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Failure", Reason: metav1.StatusReasonNotFound, Code: 404})
		},
	}

	chart := base64.StdEncoding.EncodeToString(buildTestChartTGZ(t, validChartEntries()))
	for name, fn := range cases {
		client := newSyntheticK8sClient(t, fn)
		if _, err := client.helmHistory(t.Context(), "apps", "demo"); err == nil {
			t.Fatalf("helmHistory %s: expected error", name)
		}
		if err := client.RunHelm(t.Context(), "/nonexistent/helm", HelmIntent{Action: "install", Current: HelmIdentity{Namespace: "apps", Name: "demo"}, ChartBase64: chart}, true); err == nil {
			t.Fatalf("install %s: expected fail-closed error", name)
		}
	}
}

func TestRunPreparedHelmIsolationPermissionsAndNoLeak(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX stub executable")
	}
	dir := t.TempDir()
	runner := filepath.Join(dir, "helm")
	record := filepath.Join(dir, "record")
	statCmd := `stat -c '%a'`
	if runtime.GOOS == "darwin" || runtime.GOOS == "freebsd" || runtime.GOOS == "openbsd" || runtime.GOOS == "netbsd" {
		statCmd = `stat -f '%Lp'`
	}
	script := `#!/bin/sh
set -eu
echo "ARGS=$*" >> "` + record + `"
echo "ENV=$(env | sort | tr '\n' ' ')" >> "` + record + `"
echo "DIRMODE=$(` + statCmd + ` "$PWD")" >> "` + record + `"
echo "KCMODE=$(` + statCmd + ` "$KUBECONFIG")" >> "` + record + `"
echo "PWD=$PWD" >> "` + record + `"
for a in "$@"; do
  case "$a" in
    */chart.tgz|*/values.yaml)
      echo "FMODE=$(basename "$a")=$(` + statCmd + ` "$a")" >> "` + record + `"
      ;;
  esac
done
if [ "${NODUS_FAKE_FAIL:-}" = "1" ]; then
  echo "super-secret-helm-stderr" >&2
  exit 1
fi
`
	if err := os.WriteFile(runner, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUPER_SECRET_HOST_ENV", "should-not-leak")
	client := newSyntheticK8sClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(corev1.SecretList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"}})
	})
	chart := base64.StdEncoding.EncodeToString(buildTestChartTGZ(t, validChartEntries()))
	intent := HelmIntent{Action: "install", Current: HelmIdentity{Namespace: "apps", Name: "demo"}, ChartBase64: chart, ValuesYAML: "token: secret-override-value\n"}
	if err := client.RunHelm(t.Context(), runner, intent, true); err != nil {
		t.Fatalf("install preview failed: %v", err)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"install demo ", "--skip-crds", "--dry-run=server", "--values ", "--no-hooks", "--timeout=15s", "--namespace apps", "HELM_NO_PLUGINS=1", "HELM_DRIVER=secret", "DIRMODE=700", "KCMODE=600", "FMODE=chart.tgz=600", "FMODE=values.yaml=600"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text, "should-not-leak") || strings.Contains(text, "synthetic-token") || strings.Contains(text, "secret-override-value") {
		t.Fatal("sensitive env/token/values leaked into stub record")
	}
	for _, line := range strings.Split(text, "\n") {
		if pwd, ok := strings.CutPrefix(line, "PWD="); ok {
			if _, err := os.Stat(pwd); !os.IsNotExist(err) {
				t.Fatalf("temp dir %s was not cleaned up", pwd)
			}
		}
	}

	// Failing stub must not leak stderr/values/chart.
	failRunner := filepath.Join(dir, "helm-fail")
	failScript := "#!/bin/sh\necho 'top-secret-output' >&2\necho 'top-secret-stdout'\nexit 1\n"
	if err := os.WriteFile(failRunner, []byte(failScript), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		preview bool
		status  int
		code    security.ErrorCode
	}{{true, 422, "HELM_PREVIEW_FAILED"}, {false, 502, "HELM_RESULT_UNKNOWN"}} {
		err := client.RunHelm(t.Context(), failRunner, intent, tc.preview)
		apiErr, ok := err.(*security.APIError)
		if !ok || apiErr.Status != tc.status || apiErr.Code != tc.code {
			t.Fatalf("preview=%v: unexpected error %#v", tc.preview, err)
		}
		if strings.Contains(apiErr.Message, "top-secret") || strings.Contains(apiErr.Message, "secret-override-value") {
			t.Fatalf("sensitive output leaked in error message: %q", apiErr.Message)
		}
	}
}
