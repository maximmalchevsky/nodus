package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/security"
)

const (
	lokiMaxSSARBody      int64 = 256 * 1024
	lokiMaxBody          int64 = 2 * 1024 * 1024
	lokiMaxTextBytes           = 256
	lokiMaxParsedEntries       = 2000
	lokiSSARPath               = "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews"
)

var lokiNow = time.Now

// ParseLokiService validates an optional namespace/service:port locator.
// Empty input disables centralized Loki log search. URLs and extra path/query parts are rejected.
func ParseLokiService(raw string) (LokiService, error) {
	return parseServiceLocator("--loki-service", raw)
}

func (s LokiService) lokiProxyPath() string {
	return s.serviceProxyPrefix() + "/loki/api/v1/query_range"
}

type LogSearchRequest struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod,omitempty"`
	Container string `json:"container,omitempty"`
	Text      string `json:"text,omitempty"`
	Range     string `json:"range"`
	Limit     int    `json:"limit"`
}

type LogEntry struct {
	Time      int64  `json:"time"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Line      string `json:"line"`
}

type LogSearchResult struct {
	Source    string     `json:"source"`
	Start     int64      `json:"start"`
	End       int64      `json:"end"`
	Truncated bool       `json:"truncated"`
	Entries   []LogEntry `json:"entries"`
}

func lookupLokiRangeMS(raw string) (int64, bool) {
	switch raw {
	case "15m":
		return 15 * 60 * 1000, true
	case "1h":
		return 60 * 60 * 1000, true
	case "6h":
		return 6 * 60 * 60 * 1000, true
	case "24h":
		return 24 * 60 * 60 * 1000, true
	default:
		return 0, false
	}
}

func (r LogSearchRequest) Validate() (int64, error) {
	if len(validation.IsDNS1123Label(r.Namespace)) != 0 {
		return 0, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace is required")
	}
	if r.Pod != "" && len(validation.IsDNS1123Subdomain(r.Pod)) != 0 {
		return 0, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Invalid pod name")
	}
	if r.Container != "" && len(validation.IsDNS1123Label(r.Container)) != 0 {
		return 0, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Invalid container name")
	}
	if r.Text != "" {
		if len(r.Text) > lokiMaxTextBytes || !utf8.ValidString(r.Text) {
			return 0, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Search text must be valid UTF-8 up to 256 bytes")
		}
		for _, ch := range r.Text {
			if unicode.IsControl(ch) {
				return 0, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Search text must not contain control characters")
			}
		}
	}
	if r.Limit != 100 && r.Limit != 200 && r.Limit != 500 {
		return 0, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Expected limit 100, 200 or 500")
	}
	durMS, ok := lookupLokiRangeMS(r.Range)
	if !ok {
		return 0, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Expected range 15m, 1h, 6h or 24h")
	}
	return durMS, nil
}

func buildLogQL(req LogSearchRequest) string {
	var b strings.Builder
	b.WriteString("{namespace=")
	b.WriteString(strconv.Quote(req.Namespace))
	if req.Pod != "" {
		b.WriteString(",pod=")
		b.WriteString(strconv.Quote(req.Pod))
	}
	if req.Container != "" {
		b.WriteString(",container=")
		b.WriteString(strconv.Quote(req.Container))
	}
	b.WriteByte('}')
	if req.Text != "" {
		b.WriteString(" |= ")
		b.WriteString(strconv.Quote(req.Text))
	}
	return b.String()
}

func lokiInvalidLogs() error {
	return telemetryError(http.StatusBadGateway, "INVALID_LOGS", "Loki returned an invalid log response")
}

func lokiUnavailable() error {
	return telemetryError(http.StatusBadGateway, "LOKI_UNAVAILABLE", "Loki did not return a usable response")
}

func lokiTransportError(err error) error {
	var safe *security.APIError
	if errors.As(err, &safe) {
		return safe
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return telemetryError(http.StatusBadGateway, "LOKI_UNAVAILABLE", "Loki query is unreachable")
}

func lokiHTTPError(status int) error {
	switch status {
	case http.StatusUnauthorized:
		return telemetryError(http.StatusUnauthorized, "UNAUTHORIZED", "Kubernetes authentication failed")
	case http.StatusForbidden:
		return telemetryError(http.StatusForbidden, "FORBIDDEN", "Insufficient permission to query Loki")
	case http.StatusTooManyRequests:
		return telemetryError(http.StatusTooManyRequests, "LIMIT_EXCEEDED", "Loki proxy is rate limiting requests")
	default:
		return lokiUnavailable()
	}
}

func (c *K8sClient) checkPodLogsAccess(ctx context.Context, hc *http.Client, namespace string) error {
	u, err := url.Parse(c.restConfig.Host)
	if err != nil {
		return err
	}
	u.Path = strings.TrimRight(u.Path, "/") + lokiSSARPath
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""

	ssarReq := struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Spec       struct {
			ResourceAttributes struct {
				Namespace   string `json:"namespace"`
				Verb        string `json:"verb"`
				Resource    string `json:"resource"`
				Subresource string `json:"subresource"`
			} `json:"resourceAttributes"`
		} `json:"spec"`
	}{
		APIVersion: "authorization.k8s.io/v1",
		Kind:       "SelfSubjectAccessReview",
	}
	ssarReq.Spec.ResourceAttributes.Namespace = namespace
	ssarReq.Spec.ResourceAttributes.Verb = "get"
	ssarReq.Spec.ResourceAttributes.Resource = "pods"
	ssarReq.Spec.ResourceAttributes.Subresource = "log"

	payload, err := json.Marshal(ssarReq)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	res, err := hc.Do(req)
	if err != nil {
		return lokiTransportError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		switch res.StatusCode {
		case http.StatusUnauthorized:
			return telemetryError(http.StatusUnauthorized, "UNAUTHORIZED", "Kubernetes authentication failed")
		case http.StatusForbidden:
			return telemetryError(http.StatusForbidden, "FORBIDDEN", "Insufficient permission to verify log access")
		case http.StatusTooManyRequests:
			return telemetryError(http.StatusTooManyRequests, "LIMIT_EXCEEDED", "Kubernetes API is rate limiting requests")
		default:
			return telemetryError(http.StatusBadGateway, "LOKI_UNAVAILABLE", "Log access review failed")
		}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, lokiMaxSSARBody+1))
	if err != nil {
		return lokiTransportError(err)
	}
	if int64(len(body)) > lokiMaxSSARBody {
		return telemetryError(http.StatusBadGateway, "LOKI_UNAVAILABLE", "Log access review failed")
	}
	var ssarResp struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Status     *struct {
			Allowed         *bool  `json:"allowed"`
			Denied          bool   `json:"denied"`
			EvaluationError string `json:"evaluationError"`
		} `json:"status"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&ssarResp); err != nil || decoder.Decode(new(any)) != io.EOF ||
		ssarResp.APIVersion != "authorization.k8s.io/v1" ||
		ssarResp.Kind != "SelfSubjectAccessReview" ||
		ssarResp.Status == nil ||
		ssarResp.Status.Allowed == nil {
		return telemetryError(http.StatusBadGateway, "LOKI_UNAVAILABLE", "Log access review failed")
	}
	if ssarResp.Status.EvaluationError != "" {
		return telemetryError(http.StatusForbidden, "FORBIDDEN", "Log access could not be verified")
	}
	if ssarResp.Status.Denied || !*ssarResp.Status.Allowed {
		return telemetryError(http.StatusForbidden, "FORBIDDEN", "Insufficient permission to read pod logs")
	}
	return nil
}

func (c *K8sClient) lokiGET(ctx context.Context, hc *http.Client, svc LokiService, reqParams LogSearchRequest, startNS, endNS int64) ([]byte, int, error) {
	u, err := url.Parse(c.restConfig.Host)
	if err != nil {
		return nil, 0, err
	}
	u.Path = strings.TrimRight(u.Path, "/") + svc.lokiProxyPath()
	u.RawPath = ""
	params := url.Values{}
	params.Set("query", buildLogQL(reqParams))
	params.Set("direction", "backward")
	params.Set("limit", strconv.Itoa(reqParams.Limit+1))
	params.Set("start", strconv.FormatInt(startNS, 10))
	params.Set("end", strconv.FormatInt(endNS, 10))
	u.RawQuery = params.Encode()
	u.Fragment = ""

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, res.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, lokiMaxBody+1))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if int64(len(body)) > lokiMaxBody {
		return nil, res.StatusCode, lokiInvalidLogs()
	}
	return body, res.StatusCode, nil
}

type parsedLogEntry struct {
	tsNS      int64
	pod       string
	container string
	line      string
}

func decodeJSONStringField(labels map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := labels[key]
	if !ok {
		return "", false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return "", false
	}
	var out string
	if json.Unmarshal(trimmed, &out) != nil {
		return "", false
	}
	return out, true
}

func decodeLokiTimestampNS(raw json.RawMessage, startNS, endNS int64) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return 0, lokiInvalidLogs()
	}
	var s string
	if json.Unmarshal(trimmed, &s) != nil || s == "" {
		return 0, lokiInvalidLogs()
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, lokiInvalidLogs()
		}
	}
	tsNS, err := strconv.ParseInt(s, 10, 64)
	if err != nil || strconv.FormatInt(tsNS, 10) != s || tsNS < startNS || tsNS >= endNS {
		return 0, lokiInvalidLogs()
	}
	return tsNS, nil
}

func decodeLokiStringValue(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return "", lokiInvalidLogs()
	}
	var s string
	if json.Unmarshal(trimmed, &s) != nil {
		return "", lokiInvalidLogs()
	}
	return s, nil
}

func decodeLokiStreams(raw []byte, req LogSearchRequest, startNS, endNS int64) ([]LogEntry, bool, error) {
	var resp struct {
		Status string `json:"status"`
		Data   *struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Stream map[string]json.RawMessage `json:"stream"`
				Values []json.RawMessage          `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&resp); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, false, lokiInvalidLogs()
	}
	if resp.Status != "success" {
		return nil, false, lokiUnavailable()
	}
	if resp.Data == nil || resp.Data.ResultType != "streams" || resp.Data.Result == nil {
		return nil, false, lokiInvalidLogs()
	}
	parsed := make([]parsedLogEntry, 0)
	for _, stream := range resp.Data.Result {
		if stream.Stream == nil || stream.Values == nil {
			return nil, false, lokiInvalidLogs()
		}
		ns, ok := decodeJSONStringField(stream.Stream, "namespace")
		if !ok || ns != req.Namespace {
			return nil, false, lokiInvalidLogs()
		}
		pod, ok := decodeJSONStringField(stream.Stream, "pod")
		if !ok || len(validation.IsDNS1123Subdomain(pod)) != 0 || (req.Pod != "" && pod != req.Pod) {
			return nil, false, lokiInvalidLogs()
		}
		container, ok := decodeJSONStringField(stream.Stream, "container")
		if !ok || len(validation.IsDNS1123Label(container)) != 0 || (req.Container != "" && container != req.Container) {
			return nil, false, lokiInvalidLogs()
		}
		if len(parsed)+len(stream.Values) > lokiMaxParsedEntries {
			return nil, false, lokiInvalidLogs()
		}
		for _, entryRaw := range stream.Values {
			var tuple []json.RawMessage
			if json.Unmarshal(entryRaw, &tuple) != nil || (len(tuple) != 2 && len(tuple) != 3) {
				return nil, false, lokiInvalidLogs()
			}
			if len(tuple) == 3 {
				metaRaw := bytes.TrimSpace(tuple[2])
				if len(metaRaw) < 2 || metaRaw[0] != '{' {
					return nil, false, lokiInvalidLogs()
				}
				var discard map[string]any
				if json.Unmarshal(metaRaw, &discard) != nil {
					return nil, false, lokiInvalidLogs()
				}
			}
			tsNS, err := decodeLokiTimestampNS(tuple[0], startNS, endNS)
			if err != nil {
				return nil, false, err
			}
			line, err := decodeLokiStringValue(tuple[1])
			if err != nil {
				return nil, false, err
			}
			parsed = append(parsed, parsedLogEntry{tsNS: tsNS, pod: pod, container: container, line: line})
		}
	}
	slices.SortStableFunc(parsed, func(a, b parsedLogEntry) int {
		switch {
		case a.tsNS > b.tsNS:
			return -1
		case a.tsNS < b.tsNS:
			return 1
		default:
			return 0
		}
	})
	truncated := len(parsed) > req.Limit
	if truncated {
		parsed = parsed[:req.Limit]
	}
	entries := make([]LogEntry, 0, len(parsed))
	for _, p := range parsed {
		entries = append(entries, LogEntry{
			Time:      p.tsNS / 1_000_000,
			Pod:       p.pod,
			Container: p.container,
			Line:      p.line,
		})
	}
	return entries, truncated, nil
}

// SearchLokiLogs checks namespace-wide get pods/log permission via SelfSubjectAccessReview
// before querying the cluster-local Loki service through the Kubernetes API server proxy.
func (c *K8sClient) SearchLokiLogs(ctx context.Context, svc LokiService, req LogSearchRequest) (LogSearchResult, error) {
	var out LogSearchResult
	if !svc.Valid() {
		return out, telemetryError(http.StatusForbidden, "FORBIDDEN", "Loki log search is disabled")
	}
	durMS, err := req.Validate()
	if err != nil {
		return out, err
	}
	hc, err := c.telemetryHTTP()
	if err != nil {
		return out, err
	}
	if err := c.checkPodLogsAccess(ctx, hc, req.Namespace); err != nil {
		return out, err
	}
	endMS := lokiNow().UTC().UnixMilli()
	startMS := endMS - durMS
	startNS := startMS * 1_000_000
	endNS := endMS * 1_000_000

	body, status, err := c.lokiGET(ctx, hc, svc, req, startNS, endNS)
	if err != nil {
		return out, lokiTransportError(err)
	}
	if status != http.StatusOK {
		return out, lokiHTTPError(status)
	}
	entries, truncated, err := decodeLokiStreams(body, req, startNS, endNS)
	if err != nil {
		return out, err
	}
	return LogSearchResult{
		Source:    "loki",
		Start:     startMS,
		End:       endMS,
		Truncated: truncated,
		Entries:   entries,
	}, nil
}
