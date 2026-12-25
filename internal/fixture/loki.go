package fixture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	lokiSSARPath  = "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews"
	lokiProxyPath = "/api/v1/namespaces/monitoring/services/loki:3100/proxy/loki/api/v1/query_range"
)

// EnableLokiScenarios enables synthetic nonpersistent SelfSubjectAccessReview
// checks and GET-only Loki query_range proxy responses under monitoring/loki:3100.
// Additive with other scenarios and off by default.
func (f *FakeK8sServer) EnableLokiScenarios() {
	f.lokiScenarios.Store(true)
}

// LokiProxyRequests returns the count of requests received on the synthetic Loki proxy path.
func (f *FakeK8sServer) LokiProxyRequests() int64 {
	return f.lokiProxyRequests.Load()
}

func (f *FakeK8sServer) isNonPersistentLokiSSAR(r *http.Request) bool {
	return f.lokiScenarios.Load() && r.Method == http.MethodPost && r.URL.Path == lokiSSARPath
}

func (f *FakeK8sServer) handleLokiFixture(w http.ResponseWriter, r *http.Request) bool {
	if !f.lokiScenarios.Load() {
		return false
	}
	if r.URL.Path == lokiSSARPath {
		f.handleLokiSSAR(w, r)
		return true
	}
	if r.URL.Path == lokiProxyPath {
		f.handleLokiQueryRange(w, r)
		return true
	}
	return false
}

type ssarPayload struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		ResourceAttributes *struct {
			Namespace   string `json:"namespace"`
			Verb        string `json:"verb"`
			Group       string `json:"group"`
			Resource    string `json:"resource"`
			Subresource string `json:"subresource"`
			Name        string `json:"name"`
		} `json:"resourceAttributes"`
	} `json:"spec"`
}

func (f *FakeK8sServer) handleLokiSSAR(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return
	}
	var req ssarPayload
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}
	attrs := req.Spec.ResourceAttributes
	if req.APIVersion != "authorization.k8s.io/v1" || req.Kind != "SelfSubjectAccessReview" || attrs == nil || attrs.Namespace == "" {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}

	allowed := false
	reason := "denied by synthetic RBAC"
	if attrs.Group == "" &&
		attrs.Verb == "get" &&
		attrs.Resource == "pods" &&
		attrs.Subresource == "log" &&
		attrs.Name == "" &&
		(attrs.Namespace == "apps" || attrs.Namespace == "default") {
		allowed = true
		reason = "allowed by synthetic RBAC"
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "authorization.k8s.io/v1",
		"kind":       "SelfSubjectAccessReview",
		"spec":       req.Spec,
		"status": map[string]any{
			"allowed": allowed,
			"reason":  reason,
		},
	})
}

type parsedLogQL struct {
	namespace string
	pod       string
	container string
	text      string
}

func parseQuotedPrefix(s string) (value, rest string, err error) {
	if len(s) < 2 || s[0] != '"' {
		return "", "", errors.New("expected quoted string")
	}
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			val, uerr := strconv.Unquote(s[:i+1])
			if uerr != nil {
				return "", "", uerr
			}
			return val, s[i+1:], nil
		}
	}
	return "", "", errors.New("unterminated quoted string")
}

func parseFixtureLogQL(raw string) (parsedLogQL, error) {
	var out parsedLogQL
	if !strings.HasPrefix(raw, "{") {
		return out, errors.New("missing opening brace")
	}
	closeIdx := strings.IndexByte(raw, '}')
	if closeIdx <= 1 {
		return out, errors.New("missing closing brace")
	}
	// Walk selector list strictly with no spaces between selectors.
	cur := raw[1:]
	seen := map[string]bool{}
	for {
		eqIdx := strings.IndexByte(cur, '=')
		if eqIdx <= 0 {
			return out, errors.New("invalid selector")
		}
		key := cur[:eqIdx]
		if key != "namespace" && key != "pod" && key != "container" {
			return out, errors.New("unsupported label selector")
		}
		if seen[key] {
			return out, errors.New("duplicate label selector")
		}
		seen[key] = true
		val, rest, err := parseQuotedPrefix(cur[eqIdx+1:])
		if err != nil || val == "" {
			return out, errors.New("invalid selector value")
		}
		switch key {
		case "namespace":
			out.namespace = val
		case "pod":
			out.pod = val
		case "container":
			out.container = val
		}
		if strings.HasPrefix(rest, ",") {
			cur = rest[1:]
			continue
		}
		if strings.HasPrefix(rest, "}") {
			cur = rest[1:]
			break
		}
		return out, errors.New("unexpected token after selector")
	}
	if out.namespace == "" {
		return out, errors.New("namespace selector required")
	}
	if cur == "" {
		return out, nil
	}
	if !strings.HasPrefix(cur, " |= ") {
		return out, errors.New("unsupported LogQL pipeline")
	}
	text, rest, err := parseQuotedPrefix(cur[len(" |= "):])
	if err != nil || rest != "" {
		return out, errors.New("invalid literal text filter")
	}
	out.text = text
	return out, nil
}

type fixtureLogEntry struct {
	tsNs      int64
	namespace string
	pod       string
	container string
	line      string
}

func buildFixtureLokiEntries(now time.Time) []fixtureLogEntry {
	anchor := now.UTC().Truncate(time.Minute)
	entries := make([]fixtureLogEntry, 0, 140)

	addBatch := func(count int, startOffset, step time.Duration, idPrefix string) {
		for i := 0; i < count; i++ {
			ts := anchor.Add(-(startOffset + time.Duration(i)*step)).Truncate(time.Millisecond)
			pod := "web-frontend-7f98d"
			container := "frontend"
			if i%2 == 1 {
				pod = "backend-api-54a8b"
				container = "api"
			}
			var msg string
			switch i % 6 {
			case 0:
				msg = fmt.Sprintf("%s %s upstream timeout after 5s req=%s-%d", ts.Format(time.RFC3339), container, idPrefix, i)
			case 1:
				msg = fmt.Sprintf("%s %s Timeout warning handled on retry req=%s-%d", ts.Format(time.RFC3339), container, idPrefix, i)
			case 2:
				msg = fmt.Sprintf("%s %s route match failed for /api/[v1]+.(json) req=%s-%d", ts.Format(time.RFC3339), container, idPrefix, i)
			case 3:
				msg = fmt.Sprintf("%s %s completed request status=200 latency=%dms req=%s-%d", ts.Format(time.RFC3339), container, 18+i%45, idPrefix, i)
			case 4:
				msg = fmt.Sprintf("%s %s retrying downstream socket timeout req=%s-%d", ts.Format(time.RFC3339), container, idPrefix, i)
			default:
				msg = fmt.Sprintf("%s %s cache hit key=session-%s-%d", ts.Format(time.RFC3339), container, idPrefix, i)
			}
			entries = append(entries, fixtureLogEntry{
				tsNs:      ts.UnixNano(),
				namespace: "apps",
				pod:       pod,
				container: container,
				line:      msg,
			})
		}
	}

	// 24 inside last 15m, +24 inside 1h (48), +32 inside 6h (80), +60 inside 24h (140).
	addBatch(24, 30*time.Second, 30*time.Second, "15m")
	addBatch(24, 18*time.Minute, 90*time.Second, "1h")
	addBatch(32, 70*time.Minute, 8*time.Minute, "6h")
	addBatch(60, 375*time.Minute, 17*time.Minute, "24h")
	return entries
}

func (f *FakeK8sServer) handleLokiQueryRange(w http.ResponseWriter, r *http.Request) {
	f.lokiProxyRequests.Add(1)
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		apiFixtureStatus(w, http.StatusMethodNotAllowed)
		return
	}

	q := r.URL.Query()
	parsed, err := parseFixtureLogQL(q.Get("query"))
	if err != nil {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}
	direction := q.Get("direction")
	if direction != "backward" && direction != "forward" {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit < 1 || limit > 1001 {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}
	startNs, errStart := strconv.ParseInt(q.Get("start"), 10, 64)
	endNs, errEnd := strconv.ParseInt(q.Get("end"), 10, 64)
	if errStart != nil || errEnd != nil || startNs <= 0 || endNs <= startNs {
		apiFixtureStatus(w, http.StatusBadRequest)
		return
	}

	all := buildFixtureLokiEntries(time.Now())
	matched := make([]fixtureLogEntry, 0, len(all))
	for _, entry := range all {
		if entry.tsNs < startNs || entry.tsNs >= endNs {
			continue
		}
		if entry.namespace != parsed.namespace {
			continue
		}
		if parsed.pod != "" && entry.pod != parsed.pod {
			continue
		}
		if parsed.container != "" && entry.container != parsed.container {
			continue
		}
		if parsed.text != "" && !strings.Contains(entry.line, parsed.text) {
			continue
		}
		matched = append(matched, entry)
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].tsNs != matched[j].tsNs {
			if direction == "backward" {
				return matched[i].tsNs > matched[j].tsNs
			}
			return matched[i].tsNs < matched[j].tsNs
		}
		if matched[i].pod != matched[j].pod {
			return matched[i].pod < matched[j].pod
		}
		if matched[i].container != matched[j].container {
			return matched[i].container < matched[j].container
		}
		return matched[i].line < matched[j].line
	})

	if len(matched) > limit {
		matched = matched[:limit]
	}

	type streamKey struct {
		namespace string
		pod       string
		container string
	}
	type streamGroup struct {
		key    streamKey
		values [][2]string
	}
	groupsByKey := make(map[streamKey]*streamGroup)
	order := make([]streamKey, 0)
	for _, entry := range matched {
		key := streamKey{namespace: entry.namespace, pod: entry.pod, container: entry.container}
		g, ok := groupsByKey[key]
		if !ok {
			g = &streamGroup{key: key, values: make([][2]string, 0)}
			groupsByKey[key] = g
			order = append(order, key)
		}
		g.values = append(g.values, [2]string{strconv.FormatInt(entry.tsNs, 10), entry.line})
	}

	result := make([]map[string]any, 0, len(order))
	for _, key := range order {
		g := groupsByKey[key]
		result = append(result, map[string]any{
			"stream": map[string]string{
				"namespace": g.key.namespace,
				"pod":       g.key.pod,
				"container": g.key.container,
			},
			"values": g.values,
		})
	}

	apiFixtureJSON(w, map[string]any{
		"status": "success",
		"data": map[string]any{
			"resultType": "streams",
			"result":     result,
		},
	})
}
