package kube

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/security"
)

// Only the preferred discovery version of these namespaced controllers can
// appear in GitOps. Ignore unrelated CRDs that happen to use the same kind.
type gitOpsType struct {
	group, resource, kind string
	versions              []string
}

var gitOpsTypes = []gitOpsType{
	{"argoproj.io", "applications", "Application", []string{"v1alpha1"}},
	{"kustomize.toolkit.fluxcd.io", "kustomizations", "Kustomization", []string{"v1", "v1beta2"}},
	{"helm.toolkit.fluxcd.io", "helmreleases", "HelmRelease", []string{"v2", "v2beta2", "v2beta1"}},
	{"source.toolkit.fluxcd.io", "gitrepositories", "GitRepository", []string{"v1", "v1beta2"}},
}

func (g gitOpsType) matches(d DiscoveredResource) bool {
	return d.Group == g.group && d.Resource == g.resource && d.Kind == g.kind && d.Namespaced && slices.Contains(g.versions, d.Version)
}

type GitOpsCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Updated string `json:"updated"`
}
type GitOpsItem struct {
	ResourceTarget
	Kind            string            `json:"kind"`
	Provider        string            `json:"provider"`
	Namespace       string            `json:"namespace"`
	Name            string            `json:"name"`
	UID             string            `json:"uid"`
	ResourceVersion string            `json:"resourceVersion"`
	Sync            string            `json:"sync"`
	Health          string            `json:"health"`
	Ready           string            `json:"ready"`
	Revision        string            `json:"revision"`
	Source          string            `json:"source"`
	Path            string            `json:"path"`
	Destination     string            `json:"destination"`
	Project         string            `json:"project"`
	Updated         string            `json:"updated"`
	Suspended       bool              `json:"suspended"`
	Stale           bool              `json:"stale"`
	Conditions      []GitOpsCondition `json:"conditions"`
	Actions         []string          `json:"actions"`
	lastRequest     string
}
type GitOpsIssue struct {
	Kind string `json:"kind"`
	Code string `json:"code"`
}
type GitOpsResult struct {
	Items     []GitOpsItem  `json:"items"`
	Installed []string      `json:"installed"`
	Issues    []GitOpsIssue `json:"issues"`
}

// Do not carry Helm values, credentials, annotations or arbitrary controller
// messages from the Kubernetes response into the overview.
type gitOpsRef struct{ Kind, Namespace, Name string }
type argoSource struct{ RepoURL, Path, Chart, TargetRevision string }
type argoDestination struct{ Name, Server, Namespace string }
type gitOpsObject struct {
	APIVersion, Kind string
	Metadata         struct {
		Namespace, Name, UID, ResourceVersion, DeletionTimestamp string
		Generation                                               int64
		Annotations                                              map[string]string
	}
	Spec struct {
		Project, Path, TargetNamespace, URL string
		Suspend                             bool
		Source                              argoSource
		Sources                             []argoSource
		Destination                         argoDestination
		SourceRef, ChartRef                 gitOpsRef
		Chart                               struct {
			Spec struct {
				Chart     string
				SourceRef gitOpsRef
			}
		}
	}
	Status struct {
		Sync struct {
			Status, Revision string
			ComparedTo       struct {
				Source      *argoSource
				Sources     []argoSource
				Destination *argoDestination
			}
		}
		Health                                                   struct{ Status string }
		ReconciledAt, LastAppliedRevision, LastAttemptedRevision string
		Artifact                                                 struct{ Revision, LastUpdateTime string }
		History                                                  []struct{ ChartVersion, LastDeployed string }
		OperationState                                           struct{ Phase string }
		ObservedGeneration                                       *int64
		Conditions                                               []struct {
			Type, Status, Reason, LastTransitionTime string
			ObservedGeneration                       *int64
		}
	}
	Operation *struct {
		Sync struct {
			Revision string
			Prune    bool
		}
	}
}

var (
	gitCommit            = regexp.MustCompile(`^(?:[a-fA-F0-9]{40}|[a-fA-F0-9]{64})$`)
	gitOpsNamePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,252}$`)
	gitOpsCondType       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,62}(?:/[A-Za-z][A-Za-z0-9_.-]{0,62})?$`)
	gitOpsReasonPattern  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,127}$`)
	gitOpsRevisionRegexp = regexp.MustCompile(`^(?:(?:sha1|sha256|sha512):[a-fA-F0-9]{7,128}|[A-Za-z0-9][A-Za-z0-9._+/-]{0,199}(?:@(?:sha1|sha256|sha512):[a-fA-F0-9]{7,128})?)$`)
)

func hasControlOrSpace(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || r == '\\' {
			return true
		}
	}
	return false
}

func gitOpsLocation(raw string) string {
	// Only display the host and repository path, never userinfo, query or fragment.
	if raw == "" || hasControlOrSpace(raw) {
		return ""
	}
	if !strings.Contains(raw, "://") {
		if _, hostPath, ok := strings.Cut(raw, "@"); ok {
			if host, path, ok := strings.Cut(hostPath, ":"); ok {
				if last := strings.LastIndexByte(host, '@'); last >= 0 {
					host = host[last+1:]
				}
				if host == "" || strings.ContainsAny(host, "/?#") {
					return ""
				}
				raw = "ssh://" + host + "/" + strings.TrimLeft(path, "/")
			}
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !slices.Contains([]string{"https", "http", "ssh", "git", "oci"}, u.Scheme) {
		return ""
	}
	return u.Host + strings.TrimSuffix(strings.TrimRight(u.EscapedPath(), "/"), ".git")
}

func (r gitOpsRef) display(ns string, kinds ...string) string {
	if r.Name == "" || !slices.Contains(kinds, r.Kind) {
		return ""
	}
	if r.Namespace == "" {
		r.Namespace = ns
	}
	if len(validation.IsDNS1123Label(r.Namespace)) > 0 || len(validation.IsDNS1123Subdomain(r.Name)) > 0 {
		return ""
	}
	return r.Kind + "/" + r.Namespace + "/" + r.Name
}

func gitOpsConditionStatus(raw string, required bool) string {
	switch raw {
	case "True", "False", "Unknown":
		return raw
	case "":
		if !required {
			return ""
		}
		return "Unknown"
	default:
		return "Unknown"
	}
}

func gitOpsTimestamp(raw string) string {
	if raw == "" {
		return ""
	}
	stamp, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return ""
	}
	return stamp.UTC().Format(time.RFC3339Nano)
}

func gitOpsRevision(raw string) string {
	if raw == "" || strings.Contains(raw, "://") || strings.Contains(raw, "..") || !gitOpsRevisionRegexp.MatchString(raw) {
		return ""
	}
	return raw
}

func gitOpsReason(raw string) string {
	if !gitOpsReasonPattern.MatchString(raw) {
		return ""
	}
	return raw
}

func gitOpsPath(raw string) string {
	if raw == "" || len(raw) > 512 || hasControlOrSpace(raw) || strings.ContainsAny(raw, "?#@:;=") {
		return ""
	}
	return raw
}

func gitOpsName(raw string) string {
	if !gitOpsNamePattern.MatchString(raw) {
		return ""
	}
	return raw
}

func gitOpsNamespace(raw string) string {
	if raw == "" || len(validation.IsDNS1123Label(raw)) > 0 {
		return ""
	}
	return raw
}

func gitOpsProject(raw string) string {
	if raw == "" || len(validation.IsDNS1123Subdomain(raw)) > 0 {
		return ""
	}
	return raw
}

func gitOpsArgoSync(raw string) string {
	switch raw {
	case "", "Synced", "OutOfSync", "Unknown":
		return raw
	default:
		return "Unknown"
	}
}

func gitOpsArgoHealth(raw string) string {
	switch raw {
	case "", "Healthy", "Progressing", "Degraded", "Suspended", "Missing", "Unknown":
		return raw
	default:
		return "Unknown"
	}
}

func gitOpsOperationDone(phase string) bool {
	return phase == "" || phase == "Succeeded" || phase == "Failed" || phase == "Error"
}

func (o *gitOpsObject) project(d DiscoveredResource, ns string, enabled bool) (GitOpsItem, error) {
	m, s, st := o.Metadata, o.Spec, o.Status
	if o.Kind != d.Kind || o.APIVersion != apiVersion(d.ResourceTarget) || (ns != "*" && m.Namespace != ns) ||
		len(validation.IsDNS1123Label(m.Namespace)) > 0 || len(validation.IsDNS1123Subdomain(m.Name)) > 0 || m.UID == "" || m.ResourceVersion == "" || m.Generation < 0 {
		return GitOpsItem{}, badPayload()
	}
	item := GitOpsItem{ResourceTarget: d.ResourceTarget, Kind: d.Kind, Provider: "Flux", Namespace: m.Namespace, Name: m.Name, UID: m.UID, ResourceVersion: m.ResourceVersion, Conditions: []GitOpsCondition{}, Actions: []string{}}
	writable := enabled && m.DeletionTimestamp == "" && hasVerb(d, "get") && hasVerb(d, "patch")
	isArgo := d.Kind == "Application"
	if st.ObservedGeneration != nil && *st.ObservedGeneration != m.Generation {
		item.Stale = true
	}
	readyObserved := false
	for _, cond := range st.Conditions {
		if !gitOpsCondType.MatchString(cond.Type) {
			continue
		}
		status := gitOpsConditionStatus(cond.Status, !isArgo)
		updated := gitOpsTimestamp(cond.LastTransitionTime)
		item.Conditions = append(item.Conditions, GitOpsCondition{cond.Type, status, gitOpsReason(cond.Reason), updated})
		if !isArgo && cond.Type == "Ready" {
			item.Ready = status
			item.Updated = updated
			if cond.ObservedGeneration != nil {
				if *cond.ObservedGeneration != m.Generation {
					item.Stale = true
				} else {
					readyObserved = true
				}
			}
		}
	}
	if isArgo {
		item.Provider = "Argo CD"
		compared := st.Sync.ComparedTo
		if (compared.Source != nil && *compared.Source != s.Source) ||
			(compared.Sources != nil && !slices.Equal(compared.Sources, s.Sources)) ||
			(compared.Destination != nil && *compared.Destination != s.Destination) {
			item.Stale = true
		}
		item.Project = gitOpsProject(s.Project)
		item.Source = gitOpsLocation(s.Source.RepoURL)
		if s.Source.Chart != "" {
			item.Path = gitOpsPath(s.Source.Chart)
		} else {
			item.Path = gitOpsPath(s.Source.Path)
		}
		if s.Destination.Name != "" {
			item.Destination = gitOpsName(s.Destination.Name)
		} else {
			item.Destination = gitOpsLocation(s.Destination.Server)
		}
		if destNS := gitOpsNamespace(s.Destination.Namespace); destNS != "" {
			item.Destination = strings.Trim(item.Destination+"/"+destNS, "/")
		}
		item.Sync = gitOpsArgoSync(st.Sync.Status)
		item.Health = gitOpsArgoHealth(st.Health.Status)
		item.Revision = gitOpsRevision(st.Sync.Revision)
		item.Updated = gitOpsTimestamp(st.ReconciledAt)
		if writable {
			if m.Annotations[argoRefresh] == "" {
				item.Actions = append(item.Actions, "refresh")
			}
			if item.Sync == "OutOfSync" && !item.Stale && o.Operation == nil && gitOpsOperationDone(st.OperationState.Phase) &&
				len(s.Sources) == 0 && item.Source != "" && s.Source.Chart == "" && gitCommit.MatchString(item.Revision) {
				item.Actions = append(item.Actions, "sync")
			}
		}
		return item, nil
	}
	if m.Generation > 0 && st.ObservedGeneration == nil && !readyObserved {
		item.Stale = true
	}
	if item.Ready == "" {
		item.Ready = "Unknown"
	}
	item.Suspended = s.Suspend
	if prior := m.Annotations[fluxRequest]; prior != "" {
		item.lastRequest = "…"
		if stamp, err := time.Parse(time.RFC3339Nano, prior); err == nil {
			item.lastRequest = stamp.UTC().Format(time.RFC3339Nano)
		}
	}
	switch d.Kind {
	case "Kustomization":
		item.Source = s.SourceRef.display(m.Namespace, "GitRepository", "OCIRepository", "Bucket", "ExternalArtifact")
		item.Path = gitOpsPath(s.Path)
		item.Destination = gitOpsNamespace(s.TargetNamespace)
		item.Revision = gitOpsRevision(st.LastAppliedRevision)
		if item.Revision == "" && st.LastAppliedRevision == "" {
			item.Revision = gitOpsRevision(st.LastAttemptedRevision)
		}
	case "GitRepository":
		item.Source = gitOpsLocation(s.URL)
		item.Revision = gitOpsRevision(st.Artifact.Revision)
		if updated := gitOpsTimestamp(st.Artifact.LastUpdateTime); updated != "" {
			item.Updated = updated
		}
	case "HelmRelease":
		item.Destination = gitOpsNamespace(s.TargetNamespace)
		if s.ChartRef != (gitOpsRef{}) {
			item.Source = s.ChartRef.display(m.Namespace, "OCIRepository", "HelmChart", "ExternalArtifact")
		} else {
			item.Source = s.Chart.Spec.SourceRef.display(m.Namespace, "HelmRepository", "GitRepository", "Bucket")
			item.Path = gitOpsPath(s.Chart.Spec.Chart)
		}
		if len(st.History) > 0 {
			item.Revision = gitOpsRevision(st.History[0].ChartVersion)
			if updated := gitOpsTimestamp(st.History[0].LastDeployed); updated != "" {
				item.Updated = updated
			}
		}
		if item.Revision == "" && (len(st.History) == 0 || st.History[0].ChartVersion == "") {
			item.Revision = gitOpsRevision(st.LastAttemptedRevision)
		}
	}
	if writable {
		if item.Suspended {
			item.Actions = []string{"resume"}
		} else {
			item.Actions = []string{"reconcile", "suspend"}
		}
	}
	return item, nil
}

func (c *K8sClient) GitOps(ctx context.Context, ns string, refresh, enabled bool) (GitOpsResult, error) {
	result := GitOpsResult{Items: []GitOpsItem{}, Installed: []string{}, Issues: []GitOpsIssue{}}
	if ns != "*" && len(validation.IsDNS1123Label(ns)) != 0 {
		return result, workloadInvalid("Invalid namespace")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	discovery, err := c.Discover(ctx, refresh)
	if err != nil {
		return result, err
	}
	for _, g := range gitOpsTypes {
		ix := slices.IndexFunc(discovery.Resources, g.matches)
		if ix < 0 {
			if slices.ContainsFunc(discovery.Failures, func(f DiscoveryFailure) bool { return f.Group == g.group }) ||
				slices.ContainsFunc(discovery.Resources, func(d DiscoveredResource) bool { return d.Group == g.group && d.Resource == g.resource }) {
				result.Issues = append(result.Issues, GitOpsIssue{g.kind, "DISCOVERY_FAILED"})
			}
			continue
		}
		result.Installed = append(result.Installed, g.kind)
		items, err := c.listGitOps(ctx, discovery.Resources[ix], ns, enabled)
		if err != nil {
			code := "UNAVAILABLE"
			if security.SanitizeK8sError(err).Status == 403 {
				code = "FORBIDDEN"
			}
			result.Issues = append(result.Issues, GitOpsIssue{g.kind, code})
			continue
		}
		result.Items = append(result.Items, items...)
	}
	return result, nil
}

func (c *K8sClient) listGitOps(ctx context.Context, d DiscoveredResource, ns string, enabled bool) ([]GitOpsItem, error) {
	var items []GitOpsItem
	q := url.Values{"limit": {"100"}}
	seen := map[string]bool{}
	snapshot := ""
	for page := 0; page < 50; page++ {
		body, _, err := c.genericGET(ctx, d.ResourceTarget, ns, "", "application/json", q)
		if err != nil {
			return nil, err
		}
		var list struct {
			Kind, APIVersion string
			Metadata         struct{ Continue, ResourceVersion string }
			Items            []gitOpsObject
		}
		if json.Unmarshal(body, &list) != nil || list.Kind != d.Kind+"List" || list.APIVersion != apiVersion(d.ResourceTarget) ||
			(page > 0 && list.Metadata.ResourceVersion != snapshot) {
			return nil, badPayload()
		}
		snapshot = list.Metadata.ResourceVersion
		if len(items)+len(list.Items) > 5000 {
			return nil, tooLarge()
		}
		for j := range list.Items {
			item, err := list.Items[j].project(d, ns, enabled)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		token := list.Metadata.Continue
		if token == "" {
			return items, nil
		}
		if len(token) > 16384 || seen[token] {
			return nil, badPayload()
		}
		seen[token] = true
		q.Set("continue", token)
	}
	return nil, tooLarge()
}
