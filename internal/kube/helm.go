package kube

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"nodus/internal/security"
)

const helmMaxRelease = 16 << 20

type HelmIdentity struct {
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	Revision        int    `json:"revision"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
}

// Only these fields may leave the server during list and history requests.
// Release descriptions, notes, rendered templates and config may contain credentials.
type HelmRelease struct {
	HelmIdentity
	Chart        string `json:"chart"`
	ChartVersion string `json:"chartVersion"`
	AppVersion   string `json:"appVersion"`
	Updated      string `json:"updated"`
	Status       string `json:"status"`
}

type helmRecord struct {
	Namespace, Name string
	Version         int
	Chart           struct {
		Metadata struct{ Name, Version, AppVersion string }
	}
	Info struct {
		Status  string
		Updated string `json:"last_deployed"`
	}
	Config   json.RawMessage
	Manifest string
}

func validHelmName(name string) bool {
	return len(name) <= 53 && len(validation.IsDNS1123Subdomain(name)) == 0
}
func (id HelmIdentity) valid() bool {
	return validHelmName(id.Name) && len(validation.IsDNS1123Label(id.Namespace)) == 0 && id.Revision > 0 &&
		id.UID != "" && len(id.UID) <= 128 && id.ResourceVersion != "" && len(id.ResourceVersion) <= 1024
}
func (id HelmIdentity) validInstall() bool {
	return validHelmName(id.Name) && len(validation.IsDNS1123Label(id.Namespace)) == 0 &&
		id.Revision == 0 && id.UID == "" && id.ResourceVersion == ""
}
func isReleaseSecretName(secretName, releaseName string) bool {
	suffix, ok := strings.CutPrefix(secretName, "sh.helm.release.v1."+releaseName+".v")
	if !ok || suffix == "" {
		return false
	}
	for i := range len(suffix) {
		if suffix[i] < '0' || suffix[i] > '9' {
			return false
		}
	}
	return true
}
func (id HelmIdentity) secretName() string {
	return "sh.helm.release.v1." + id.Name + ".v" + strconv.Itoa(id.Revision)
}
func helmConflict() error {
	return security.NewAPIError(409, security.ErrCodeResourceChanged, "Helm release changed. Refresh the history and try again.")
}

func decodeHelm(s *corev1.Secret, budget *int) (HelmRelease, *helmRecord, error) {
	var out HelmRelease
	labels := s.Labels
	rev, err := strconv.Atoi(labels["version"])
	id := HelmIdentity{s.Namespace, labels["name"], rev, string(s.UID), s.ResourceVersion}
	if err != nil || !id.valid() || s.Name != id.secretName() || labels["owner"] != "helm" || s.Type != "helm.sh/release.v1" || s.DeletionTimestamp != nil {
		return out, nil, badPayload()
	}
	encoded := s.Data["release"]
	if len(encoded) == 0 || len(encoded) > 1<<20 {
		return out, nil, badPayload()
	}
	data, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil {
		return out, nil, badPayload()
	}
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b, 8}) {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return out, nil, badPayload()
		}
		defer gz.Close()
		data, err = io.ReadAll(io.LimitReader(gz, helmMaxRelease+1))
		*budget -= len(data)
		if err != nil || len(data) > helmMaxRelease {
			return out, nil, badPayload()
		}
	} else {
		*budget -= len(data)
	}
	var record helmRecord
	if json.Unmarshal(data, &record) != nil || record.Name != id.Name || record.Namespace != id.Namespace || record.Version != rev ||
		record.Info.Status != labels["status"] || record.Info.Status == "" || len(record.Info.Status) > 40 {
		return out, nil, badPayload()
	}
	m := record.Chart.Metadata
	if len(m.Name) > 256 || len(m.Version) > 256 || len(m.AppVersion) > 256 || len(record.Info.Updated) > 80 {
		return out, nil, badPayload()
	}
	return HelmRelease{id, m.Name, m.Version, m.AppVersion, record.Info.Updated, record.Info.Status}, &record, nil
}

// HelmReleases returns the latest revision per namespace/name, or the complete
// history for one release. Never silently substitute an older revision for a
// broken current record when preparing a change.
func (c *K8sClient) HelmReleases(ctx context.Context, ns, name string) ([]HelmRelease, int, error) {
	return c.helmReleases(ctx, ns, name, false)
}

func (c *K8sClient) helmHistory(ctx context.Context, ns, name string) ([]HelmRelease, error) {
	if len(validation.IsDNS1123Label(ns)) != 0 || !validHelmName(name) {
		return nil, workloadInvalid("Invalid Helm namespace or release")
	}
	items, _, err := c.helmReleases(ctx, ns, name, true)
	return items, err
}

func (c *K8sClient) helmReleases(ctx context.Context, ns, name string, allowEmpty bool) ([]HelmRelease, int, error) {
	if (ns != "*" && len(validation.IsDNS1123Label(ns)) != 0) || (name != "" && (ns == "*" || !validHelmName(name))) {
		return nil, 0, workloadInvalid("Invalid Helm namespace or release")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	selector := "owner=helm"
	if name != "" {
		selector += ",name=" + name
	}
	query := url.Values{"labelSelector": {selector}, "limit": {"6"}}
	out := []HelmRelease{}
	seen := map[string]bool{}
	seenRevs := map[int]bool{}
	latest := map[string]HelmRelease{}
	invalid := map[string]bool{}
	skipped, budget := 0, 192<<20
	path := genericPath(ResourceTarget{Version: "v1", Resource: "secrets"}, ns, "")
	for page := 0; ; page++ {
		if page >= 1000 {
			return nil, 0, tooLarge()
		}
		raw, _, err := c.genericReadPath(ctx, path, "application/json", query)
		if err != nil {
			return nil, 0, err
		}
		var list corev1.SecretList
		if json.Unmarshal(raw, &list) != nil || list.Kind != "SecretList" || list.APIVersion != "v1" {
			return nil, 0, badPayload()
		}
		for i := range list.Items {
			s := &list.Items[i]
			if ns != "*" && s.Namespace != ns {
				continue
			}
			if name != "" {
				if s.Labels["name"] != name && !isReleaseSecretName(s.Name, name) {
					continue
				}
			} else if s.Labels["owner"] != "helm" {
				continue
			}
			r, _, err := decodeHelm(s, &budget)
			if budget < 0 {
				return nil, 0, tooLarge()
			}
			if err != nil {
				if name != "" {
					return nil, 0, badPayload()
				}
				skipped++
				invalid[s.Namespace+"/"+s.Labels["name"]] = true
				continue
			}
			if name != "" {
				if seenRevs[r.Revision] {
					return nil, 0, badPayload()
				}
				seenRevs[r.Revision] = true
				out = append(out, r)
				continue
			}
			key := r.Namespace + "/" + r.Name
			if r.Revision > latest[key].Revision {
				latest[key] = r
			}
		}
		if list.Continue == "" {
			if list.RemainingItemCount != nil && *list.RemainingItemCount > 0 {
				return nil, 0, badPayload()
			}
			break
		}
		if seen[list.Continue] || len(list.Continue) > 16384 {
			return nil, 0, badPayload()
		}
		seen[list.Continue] = true
		query.Set("continue", list.Continue)
	}
	for key, r := range latest {
		if !invalid[key] {
			out = append(out, r)
		}
	}
	if name != "" && len(out) == 0 && !allowEmpty {
		return nil, 0, security.NewAPIError(404, security.ErrCodeNotFound, "Helm release not found")
	}
	slices.SortFunc(out, func(a, b HelmRelease) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name), cmp.Compare(b.Revision, a.Revision))
	})
	return out, skipped, nil
}

func (c *K8sClient) RevealHelm(ctx context.Context, id HelmIdentity, section string) (string, error) {
	if !id.valid() || (section != "manifest" && section != "values") {
		return "", workloadInvalid("Invalid Helm revision or section")
	}
	raw, _, err := c.genericGET(ctx, ResourceTarget{Version: "v1", Resource: "secrets"}, id.Namespace, id.secretName(), "application/json", nil)
	if err != nil {
		return "", err
	}
	var secret corev1.Secret
	if json.Unmarshal(raw, &secret) != nil {
		return "", badPayload()
	}
	budget := helmMaxRelease
	r, record, err := decodeHelm(&secret, &budget)
	if err != nil {
		return "", err
	}
	if r.HelmIdentity != id {
		return "", helmConflict()
	}
	text := record.Manifest
	if section == "values" {
		if len(record.Config) == 0 || string(record.Config) == "null" {
			return "{}\n", nil
		}
		data, err := yaml.JSONToYAML(record.Config)
		if err != nil {
			return "", badPayload()
		}
		text = string(data)
	}
	if len(text) > genericYAMLLimit {
		return "", tooLarge()
	}
	return text, nil
}
