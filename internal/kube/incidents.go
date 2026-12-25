package kube

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type IncidentSource string

const (
	IncidentSourceOK          IncidentSource = "ok"
	IncidentSourceForbidden   IncidentSource = "forbidden"
	IncidentSourceUnavailable IncidentSource = "unavailable"
	IncidentSourceLimit       IncidentSource = "limit"
)

const (
	incidentMaxPages          = 100
	incidentMaxEventsPerMem   = 5
	incidentMaxImagesPerMem   = 32
	incidentMaxFactsPerField  = 32
	incidentMaxAffinityFacts  = 16
	incidentMaxNodeTaints     = 500
	incidentMaxMessageRunes   = 240
	incidentMaxReasonLen      = 64
	incidentMaxTokenLen       = 128
	incidentMaxOutputBytes    = 4 << 20 // 4 MiB hard cap on projected output
	incidentNotReadyGrace     = 2 * time.Minute
	incidentAnnotationDefault = "storageclass.kubernetes.io/is-default-class"
	incidentAnnotationBetaSC  = "volume.beta.kubernetes.io/storage-class"
	incidentAnnotationBetaDef = "storageclass.beta.kubernetes.io/is-default-class"
)

var (
	incidentPageLimit         int64 = 500
	incidentMaxPods                 = 5000
	incidentMaxReplicaSets          = 5000
	incidentMaxDeployments          = 2000
	incidentMaxJobs                 = 2000
	incidentMaxPVCs                 = 5000
	incidentMaxEvents               = 5000
	incidentMaxNodes                = 2000
	incidentMaxStorageClasses       = 500
	incidentNow                     = time.Now
	errIncidentLimit                = errors.New("incident source limit exceeded")
)

type IncidentSources struct {
	Pods           IncidentSource `json:"pods"`
	ReplicaSets    IncidentSource `json:"replicaSets"`
	Deployments    IncidentSource `json:"deployments"`
	Jobs           IncidentSource `json:"jobs"`
	PVCs           IncidentSource `json:"pvcs"`
	Events         IncidentSource `json:"events"`
	Nodes          IncidentSource `json:"nodes"`
	StorageClasses IncidentSource `json:"storageClasses"`
}

type IncidentEvidence struct {
	Reason string `json:"reason"`
	Type   string `json:"type"`
	Count  int32  `json:"count"`
	At     int64  `json:"at"`
}

type IncidentScheduling struct {
	Message      string   `json:"message"`
	Requests     []string `json:"requests"`
	NodeSelector []string `json:"nodeSelector"`
	Tolerations  []string `json:"tolerations"`
	Affinity     []string `json:"affinity"`
	Claims       []string `json:"claims"`
}

type IncidentMember struct {
	Kind       string              `json:"kind"`
	Name       string              `json:"name"`
	Status     string              `json:"status"`
	Reason     string              `json:"reason"`
	Images     []string            `json:"images"`
	Events     []IncidentEvidence  `json:"events"`
	Scheduling *IncidentScheduling `json:"scheduling,omitempty"`
}

type IncidentGroup struct {
	ID            string           `json:"id"`
	Namespace     string           `json:"namespace"`
	OwnerKind     string           `json:"ownerKind"`
	OwnerName     string           `json:"ownerName"`
	OwnerResolved bool             `json:"ownerResolved"`
	Severity      string           `json:"severity"`
	Members       []IncidentMember `json:"members"`
}

type IncidentSnapshot struct {
	AsOf       int64           `json:"asOf"`
	Namespace  string          `json:"namespace"`
	Sources    IncidentSources `json:"sources"`
	Groups     []IncidentGroup `json:"groups"`
	NodeTaints []string        `json:"nodeTaints"`
}

type incidentSourceAdapter[T any] struct {
	maxItems int
	fetch    func(ctx context.Context, opts metav1.ListOptions) ([]T, string, error)
	key      func(item *T) (string, bool)
}

func classifyIncidentSourceErr(err error) (IncidentSource, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || apierrors.IsUnauthorized(err) {
		return "", err
	}
	if errors.Is(err, errIncidentLimit) {
		return IncidentSourceLimit, nil
	}
	if apierrors.IsForbidden(err) {
		return IncidentSourceForbidden, nil
	}
	return IncidentSourceUnavailable, nil
}

func listIncidentSource[T any](ctx context.Context, adapter incidentSourceAdapter[T]) ([]T, IncidentSource, error) {
	out := make([]T, 0)
	seen := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	cont := ""
	for page := 0; page < incidentMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		raw, nextContinue, err := adapter.fetch(ctx, metav1.ListOptions{
			Limit:    incidentPageLimit,
			Continue: cont,
		})
		if err != nil {
			src, propErr := classifyIncidentSourceErr(err)
			return nil, src, propErr
		}
		if len(out)+len(raw) > adapter.maxItems {
			return nil, IncidentSourceLimit, nil
		}
		for i := range raw {
			k, ok := adapter.key(&raw[i])
			if !ok {
				return nil, IncidentSourceUnavailable, nil
			}
			if _, dup := seen[k]; dup {
				return nil, IncidentSourceUnavailable, nil
			}
			seen[k] = struct{}{}
			out = append(out, raw[i])
		}
		if nextContinue == "" {
			return out, IncidentSourceOK, nil
		}
		if _, dup := seenContinue[nextContinue]; dup {
			return nil, IncidentSourceUnavailable, nil
		}
		seenContinue[nextContinue] = struct{}{}
		cont = nextContinue
	}
	return nil, IncidentSourceLimit, nil
}

func incidentNamespacedKey(meta *metav1.ObjectMeta, filterNS string) (string, bool) {
	if meta.Namespace == "" || meta.Name == "" {
		return "", false
	}
	if filterNS != "*" && meta.Namespace != filterNS {
		return "", false
	}
	return meta.Namespace + "/" + meta.Name, true
}

func isSafeReasonRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == ':' || r == '-'
}

func sanitizeReasonToken(raw string) string {
	if raw == "" || len(raw) > incidentMaxReasonLen {
		return ""
	}
	for i := 0; i < len(raw); i++ {
		if !isSafeReasonRune(rune(raw[i])) {
			return ""
		}
	}
	return raw
}

func sanitizeCompactToken(raw string, maxLen int) string {
	if raw == "" || !utf8.ValidString(raw) || strings.Contains(raw, "://") {
		return "<redacted>"
	}
	var b strings.Builder
	b.Grow(min(len(raw), maxLen))
	count := 0
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || r == '\n' || r == '\r' || r == '\t' {
			return "<redacted>"
		}
		if count >= maxLen {
			return "<redacted>"
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func hasSensitiveMarker(s string) bool {
	lower := strings.ToLower(s)
	for _, marker := range []string{
		"://",
		"bearer ",
		"authorization:",
		"cookie:",
		"token=",
		"password=",
		"secret=",
		"apikey=",
		"api_key=",
		"-----begin",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func sanitizeSchedulingMessage(raw string) string {
	if raw == "" || !utf8.ValidString(raw) {
		return ""
	}
	// Collapse control characters and whitespace into single spaces.
	var b strings.Builder
	b.Grow(min(len(raw), incidentMaxMessageRunes+4))
	lastSpace := true
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return ""
	}
	if hasSensitiveMarker(cleaned) {
		return "Scheduler reported unschedulable (details redacted)"
	}
	if utf8.RuneCountInString(cleaned) <= incidentMaxMessageRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return strings.TrimSpace(string(runes[:incidentMaxMessageRunes-3])) + "..."
}

func incidentEventTimestamp(ev *corev1.Event) int64 {
	candidates := []time.Time{}
	if ev.Series != nil && !ev.Series.LastObservedTime.IsZero() {
		candidates = append(candidates, ev.Series.LastObservedTime.Time)
	}
	if !ev.LastTimestamp.IsZero() {
		candidates = append(candidates, ev.LastTimestamp.Time)
	}
	if !ev.EventTime.IsZero() {
		candidates = append(candidates, ev.EventTime.Time)
	}
	if !ev.FirstTimestamp.IsZero() {
		candidates = append(candidates, ev.FirstTimestamp.Time)
	}
	if !ev.ObjectMeta.CreationTimestamp.IsZero() {
		candidates = append(candidates, ev.ObjectMeta.CreationTimestamp.Time)
	}
	for _, ts := range candidates {
		ms := ts.UTC().UnixMilli()
		if ms > 0 {
			return ms
		}
	}
	return 0
}

func incidentEventCount(ev *corev1.Event) int32 {
	if ev.Series != nil && ev.Series.Count > 0 {
		return ev.Series.Count
	}
	if ev.Count > 0 {
		return ev.Count
	}
	return 1
}

type incidentEventKey struct {
	namespace string
	kind      string
	uid       string
}

type incidentRawEvent struct {
	evidence IncidentEvidence
	message  string
}

func indexIncidentEvents(events []corev1.Event) map[incidentEventKey][]incidentRawEvent {
	index := make(map[incidentEventKey][]incidentRawEvent)
	for i := range events {
		ev := &events[i]
		ref := ev.InvolvedObject
		if ref.Namespace == "" || ref.UID == "" || ref.Kind == "" {
			continue
		}
		if ev.Namespace != "" && ev.Namespace != ref.Namespace {
			continue
		}
		evType := "Unknown"
		if ev.Type == corev1.EventTypeNormal || ev.Type == corev1.EventTypeWarning {
			evType = ev.Type
		}
		reason := sanitizeReasonToken(ev.Reason)
		if reason == "" {
			reason = "Unknown"
		}
		key := incidentEventKey{
			namespace: ref.Namespace,
			kind:      ref.Kind,
			uid:       string(ref.UID),
		}
		index[key] = append(index[key], incidentRawEvent{
			evidence: IncidentEvidence{
				Reason: reason,
				Type:   evType,
				Count:  incidentEventCount(ev),
				At:     incidentEventTimestamp(ev),
			},
			message: ev.Message,
		})
	}
	for k := range index {
		list := index[k]
		slices.SortFunc(list, func(a, b incidentRawEvent) int {
			if a.evidence.At != b.evidence.At {
				if a.evidence.At > b.evidence.At {
					return -1
				}
				return 1
			}
			if cmp := strings.Compare(a.evidence.Reason, b.evidence.Reason); cmp != 0 {
				return cmp
			}
			if cmp := strings.Compare(a.evidence.Type, b.evidence.Type); cmp != 0 {
				return cmp
			}
			if a.evidence.Count > b.evidence.Count {
				return -1
			}
			if a.evidence.Count < b.evidence.Count {
				return 1
			}
			return 0
		})
		index[k] = list
	}
	return index
}

func projectIncidentEvidence(raw []incidentRawEvent) []IncidentEvidence {
	if len(raw) == 0 {
		return make([]IncidentEvidence, 0)
	}
	limit := min(len(raw), incidentMaxEventsPerMem)
	out := make([]IncidentEvidence, limit)
	for i := 0; i < limit; i++ {
		out[i] = raw[i].evidence
	}
	return out
}

func collectSpecImages(spec *corev1.PodSpec) []string {
	if spec == nil {
		return make([]string, 0)
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, len(spec.InitContainers)+len(spec.Containers))
	add := func(containers []corev1.Container) {
		for i := range containers {
			img := sanitizeFleetImage(containers[i].Image)
			if _, ok := seen[img]; ok {
				continue
			}
			if len(out) >= incidentMaxImagesPerMem {
				return
			}
			seen[img] = struct{}{}
			out = append(out, img)
		}
	}
	add(spec.InitContainers)
	add(spec.Containers)
	slices.Sort(out)
	return out
}

func incidentControllerRef(refs []metav1.OwnerReference) *metav1.OwnerReference {
	for i := range refs {
		ref := &refs[i]
		if ref.Controller != nil && *ref.Controller && ref.UID != "" && ref.Kind != "" && ref.Name != "" {
			return ref
		}
	}
	return nil
}

func sanitizeOwnerKind(raw string) string {
	return sanitizeReasonToken(raw)
}

func sanitizeOwnerName(raw string) string {
	if raw == "" || len(raw) > validation.DNS1123SubdomainMaxLength || !utf8.ValidString(raw) {
		return ""
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ""
		}
	}
	return raw
}

type incidentGroupKey struct {
	namespace string
	ownerKind string
	ownerName string
	ownerKey  string
}

func incidentGroupID(key incidentGroupKey) string {
	h := sha256.New()
	write := func(s string) {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(s)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(s))
	}
	write(key.namespace)
	write(key.ownerKind)
	write(key.ownerName)
	write(key.ownerKey)
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return hex.EncodeToString(sum[:16])
}

func isJobComplete(job *batchv1.Job) bool {
	comp := findJobCondition(job, batchv1.JobComplete)
	return comp != nil && comp.Status == corev1.ConditionTrue
}

func hasWarningEvent(raw []incidentRawEvent) bool {
	for i := range raw {
		if raw[i].evidence.Type == corev1.EventTypeWarning {
			return true
		}
	}
	return false
}

func hasStartupWaitingContainer(pod *corev1.Pod) bool {
	for i := range pod.Status.InitContainerStatuses {
		if st := pod.Status.InitContainerStatuses[i].State.Waiting; st != nil && isRoutineWaitingReason(sanitizeReasonToken(st.Reason)) {
			return true
		}
	}
	for i := range pod.Status.ContainerStatuses {
		if st := pod.Status.ContainerStatuses[i].State.Waiting; st != nil && isRoutineWaitingReason(sanitizeReasonToken(st.Reason)) {
			return true
		}
	}
	return false
}

func selfGroupKey(namespace, kind, name, uid string) incidentGroupKey {
	ownerKey := "uid:" + uid
	if uid == "" {
		ownerKey = "self:" + kind + ":" + namespace + "/" + name
	}
	return incidentGroupKey{
		namespace: namespace,
		ownerKind: kind,
		ownerName: name,
		ownerKey:  ownerKey,
	}
}

func ownerGroupKey(namespace string, ref *metav1.OwnerReference) (incidentGroupKey, bool) {
	if ref == nil || ref.UID == "" {
		return incidentGroupKey{}, false
	}
	kind := sanitizeOwnerKind(ref.Kind)
	name := sanitizeOwnerName(ref.Name)
	if kind == "" || name == "" {
		return incidentGroupKey{}, false
	}
	return incidentGroupKey{
		namespace: namespace,
		ownerKind: kind,
		ownerName: name,
		ownerKey:  "uid:" + string(ref.UID),
	}, true
}

func severityRank(sev string) int {
	switch sev {
	case "error":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func memberKindRank(kind string) int {
	switch kind {
	case "Deployment":
		return 0
	case "Job":
		return 1
	case "Pod":
		return 2
	case "PersistentVolumeClaim":
		return 3
	default:
		return 4
	}
}

func findPodCondition(pod *corev1.Pod, condType corev1.PodConditionType) *corev1.PodCondition {
	for i := range pod.Status.Conditions {
		if pod.Status.Conditions[i].Type == condType {
			return &pod.Status.Conditions[i]
		}
	}
	return nil
}

func findDeploymentCondition(dep *appsv1.Deployment, condType appsv1.DeploymentConditionType) *appsv1.DeploymentCondition {
	for i := range dep.Status.Conditions {
		if dep.Status.Conditions[i].Type == condType {
			return &dep.Status.Conditions[i]
		}
	}
	return nil
}

func findJobCondition(job *batchv1.Job, condType batchv1.JobConditionType) *batchv1.JobCondition {
	for i := range job.Status.Conditions {
		if job.Status.Conditions[i].Type == condType {
			return &job.Status.Conditions[i]
		}
	}
	return nil
}

func isRoutineWaitingReason(reason string) bool {
	switch reason {
	case "", "ContainerCreating", "PodInitializing":
		return true
	default:
		return false
	}
}

func waitingReasonSeverity(reason string) string {
	lower := strings.ToLower(reason)
	if strings.Contains(lower, "crash") ||
		strings.Contains(lower, "err") ||
		strings.Contains(lower, "fail") ||
		strings.Contains(lower, "invalid") ||
		strings.Contains(lower, "backoff") ||
		strings.Contains(lower, "blocked") ||
		strings.Contains(lower, "unavailable") {
		return "error"
	}
	return "warning"
}

func latestEventMessageForReason(raw []incidentRawEvent, reason string) string {
	for i := range raw {
		if raw[i].evidence.Type == corev1.EventTypeWarning && raw[i].evidence.Reason == reason && raw[i].message != "" {
			return raw[i].message
		}
	}
	return ""
}

func formatPodSchedulingRequests(spec *corev1.PodSpec) []string {
	out := make([]string, 0)
	appendGroup := func(prefix string, containers []corev1.Container) {
		for i := range containers {
			if len(out) >= incidentMaxFactsPerField {
				return
			}
			ctr := &containers[i]
			if len(ctr.Resources.Requests) == 0 {
				continue
			}
			name := ctr.Name
			if len(validation.IsDNS1123Label(name)) != 0 {
				name = "<invalid>"
			}
			keys := make([]string, 0, len(ctr.Resources.Requests))
			for k := range ctr.Resources.Requests {
				ks := string(k)
				if len(validation.IsQualifiedName(ks)) == 0 {
					keys = append(keys, ks)
				}
			}
			if len(keys) == 0 {
				continue
			}
			slices.Sort(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				q := ctr.Resources.Requests[corev1.ResourceName(k)]
				parts = append(parts, k+"="+q.String())
			}
			out = append(out, prefix+name+": "+strings.Join(parts, ", "))
		}
	}
	appendGroup("init:", spec.InitContainers)
	appendGroup("", spec.Containers)
	return out
}

func formatPodNodeSelector(selector map[string]string) []string {
	out := make([]string, 0, len(selector))
	if len(selector) == 0 {
		return out
	}
	keys := make([]string, 0, len(selector))
	for k := range selector {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if len(out) >= incidentMaxFactsPerField {
			break
		}
		out = append(out, sanitizeCompactToken(k, incidentMaxTokenLen)+"="+sanitizeCompactToken(selector[k], incidentMaxTokenLen))
	}
	return out
}

func formatPodTolerations(tolerations []corev1.Toleration) []string {
	out := make([]string, 0, len(tolerations))
	for _, tol := range tolerations {
		if len(out) >= incidentMaxFactsPerField {
			break
		}
		key := "*"
		if tol.Key != "" {
			key = sanitizeCompactToken(tol.Key, incidentMaxTokenLen)
		}
		var entry string
		if tol.Operator == corev1.TolerationOpExists {
			entry = key + " Exists"
		} else {
			entry = key + "=" + sanitizeCompactToken(tol.Value, incidentMaxTokenLen)
		}
		if tol.Effect != "" {
			entry += ":" + sanitizeCompactToken(string(tol.Effect), 32)
		}
		if tol.TolerationSeconds != nil {
			entry += " (" + strconv.FormatInt(*tol.TolerationSeconds, 10) + "s)"
		}
		out = append(out, entry)
	}
	return out
}

func formatNodeSelectorRequirement(req *corev1.NodeSelectorRequirement) string {
	key := sanitizeCompactToken(req.Key, incidentMaxTokenLen)
	op := sanitizeCompactToken(string(req.Operator), 32)
	if len(req.Values) == 0 {
		return key + " " + op
	}
	vals := make([]string, 0, min(len(req.Values), 4))
	for i := 0; i < len(req.Values) && i < 4; i++ {
		vals = append(vals, sanitizeCompactToken(req.Values[i], 64))
	}
	suffix := ""
	if len(req.Values) > 4 {
		suffix = ",..."
	}
	return key + " " + op + " [" + strings.Join(vals, ",") + suffix + "]"
}

func formatPodAffinity(affinity *corev1.Affinity) []string {
	out := make([]string, 0)
	if affinity == nil {
		return out
	}
	appendFact := func(s string) {
		if len(out) < incidentMaxAffinityFacts {
			out = append(out, s)
		}
	}
	if na := affinity.NodeAffinity; na != nil {
		if req := na.RequiredDuringSchedulingIgnoredDuringExecution; req != nil {
			for _, term := range req.NodeSelectorTerms {
				parts := make([]string, 0, len(term.MatchExpressions)+len(term.MatchFields))
				for i := range term.MatchExpressions {
					if len(parts) >= 4 {
						parts = append(parts, "...")
						break
					}
					parts = append(parts, formatNodeSelectorRequirement(&term.MatchExpressions[i]))
				}
				for i := range term.MatchFields {
					if len(parts) >= 4 {
						parts = append(parts, "...")
						break
					}
					parts = append(parts, formatNodeSelectorRequirement(&term.MatchFields[i]))
				}
				if len(parts) > 0 {
					appendFact("nodeAffinity required: " + strings.Join(parts, " AND "))
				} else {
					appendFact("nodeAffinity required: 1 term")
				}
			}
		}
		if n := len(na.PreferredDuringSchedulingIgnoredDuringExecution); n > 0 {
			appendFact(fmt.Sprintf("nodeAffinity preferred: %d term(s)", n))
		}
	}
	if pa := affinity.PodAffinity; pa != nil {
		for _, term := range pa.RequiredDuringSchedulingIgnoredDuringExecution {
			appendFact("podAffinity required: topology=" + sanitizeCompactToken(term.TopologyKey, incidentMaxTokenLen))
		}
		if n := len(pa.PreferredDuringSchedulingIgnoredDuringExecution); n > 0 {
			appendFact(fmt.Sprintf("podAffinity preferred: %d term(s)", n))
		}
	}
	if paa := affinity.PodAntiAffinity; paa != nil {
		for _, term := range paa.RequiredDuringSchedulingIgnoredDuringExecution {
			appendFact("podAntiAffinity required: topology=" + sanitizeCompactToken(term.TopologyKey, incidentMaxTokenLen))
		}
		if n := len(paa.PreferredDuringSchedulingIgnoredDuringExecution); n > 0 {
			appendFact(fmt.Sprintf("podAntiAffinity preferred: %d term(s)", n))
		}
	}
	return out
}

func formatPodClaims(pod *corev1.Pod, pvcsOK bool, pvcByKey map[string]*corev1.PersistentVolumeClaim) []string {
	seen := make(map[string]struct{})
	names := make([]string, 0)
	for i := range pod.Spec.Volumes {
		pvcRef := pod.Spec.Volumes[i].PersistentVolumeClaim
		if pvcRef == nil || pvcRef.ClaimName == "" {
			continue
		}
		if _, dup := seen[pvcRef.ClaimName]; dup {
			continue
		}
		seen[pvcRef.ClaimName] = struct{}{}
		names = append(names, pvcRef.ClaimName)
	}
	slices.Sort(names)
	out := make([]string, 0, min(len(names), incidentMaxFactsPerField))
	for _, name := range names {
		if len(out) >= incidentMaxFactsPerField {
			break
		}
		status := "Unknown"
		if pvcsOK {
			if pvc, ok := pvcByKey[pod.Namespace+"/"+name]; ok {
				if pvc.Status.Phase != "" {
					status = string(pvc.Status.Phase)
				}
			} else {
				status = "Missing"
			}
		}
		out = append(out, sanitizeCompactToken(name, incidentMaxTokenLen)+": "+status)
	}
	return out
}

func buildPodScheduling(pod *corev1.Pod, rawEvents []incidentRawEvent, pvcsOK bool, pvcByKey map[string]*corev1.PersistentVolumeClaim) *IncidentScheduling {
	msg := ""
	if cond := findPodCondition(pod, corev1.PodScheduled); cond != nil && cond.Status == corev1.ConditionFalse {
		msg = cond.Message
	}
	if msg == "" {
		msg = latestEventMessageForReason(rawEvents, "FailedScheduling")
	}
	return &IncidentScheduling{
		Message:      sanitizeSchedulingMessage(msg),
		Requests:     formatPodSchedulingRequests(&pod.Spec),
		NodeSelector: formatPodNodeSelector(pod.Spec.NodeSelector),
		Tolerations:  formatPodTolerations(pod.Spec.Tolerations),
		Affinity:     formatPodAffinity(pod.Spec.Affinity),
		Claims:       formatPodClaims(pod, pvcsOK, pvcByKey),
	}
}

func inspectPodIncident(pod *corev1.Pod, rawEvents []incidentRawEvent, pvcsOK bool, pvcByKey map[string]*corev1.PersistentVolumeClaim) (status, reason, severity string, sched *IncidentScheduling, unhealthy bool) {
	if pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded {
		return "", "", "", nil, false
	}

	phaseStr := string(pod.Status.Phase)
	if phaseStr == "" {
		phaseStr = "Unknown"
	}

	// Unscheduled Pod.
	schedCond := findPodCondition(pod, corev1.PodScheduled)
	if pod.Spec.NodeName == "" && schedCond != nil && schedCond.Status == corev1.ConditionFalse {
		r := sanitizeReasonToken(schedCond.Reason)
		if r == "" {
			r = "Unschedulable"
		}
		return phaseStr, r, "warning", buildPodScheduling(pod, rawEvents, pvcsOK, pvcByKey), true
	}
	if pod.Spec.NodeName == "" && pod.Status.Phase == corev1.PodPending && latestEventMessageForReason(rawEvents, "FailedScheduling") != "" {
		return phaseStr, "FailedScheduling", "warning", buildPodScheduling(pod, rawEvents, pvcsOK, pvcByKey), true
	}

	// Failed terminal Pod.
	if pod.Status.Phase == corev1.PodFailed {
		r := sanitizeReasonToken(pod.Status.Reason)
		if r == "" {
			for _, st := range append(slices.Clone(pod.Status.InitContainerStatuses), pod.Status.ContainerStatuses...) {
				if st.State.Terminated != nil && st.State.Terminated.ExitCode != 0 {
					if tr := sanitizeReasonToken(st.State.Terminated.Reason); tr != "" {
						r = tr
						break
					}
				}
			}
		}
		if r == "" {
			r = "Failed"
		}
		return "Failed", r, "error", nil, true
	}

	// Current failing init or regular container states (never LastTerminationState).
	checkStatuses := func(statuses []corev1.ContainerStatus) (string, string, string, bool) {
		var warnStatus, warnReason string
		for i := range statuses {
			st := &statuses[i]
			if st.State.Waiting != nil && st.State.Waiting.Reason != "" {
				wr := sanitizeReasonToken(st.State.Waiting.Reason)
				if wr == "" {
					if warnReason == "" {
						warnStatus = "Waiting"
						warnReason = "Unknown"
					}
				} else if !isRoutineWaitingReason(wr) {
					sev := waitingReasonSeverity(wr)
					if sev == "error" {
						return wr, wr, "error", true
					}
					if warnReason == "" {
						warnStatus = wr
						warnReason = wr
					}
				}
			}
			if st.State.Terminated != nil && st.State.Terminated.ExitCode != 0 {
				tr := sanitizeReasonToken(st.State.Terminated.Reason)
				if tr == "" {
					tr = "ContainerTerminated"
				}
				return tr, tr, "error", true
			}
		}
		if warnReason != "" {
			return warnStatus, warnReason, "warning", true
		}
		return "", "", "", false
	}

	if st, r, sev, ok := checkStatuses(pod.Status.InitContainerStatuses); ok {
		return st, r, sev, nil, true
	}
	if st, r, sev, ok := checkStatuses(pod.Status.ContainerStatuses); ok {
		return st, r, sev, nil, true
	}

	if pod.Status.Phase == corev1.PodRunning {
		if readyCond := findPodCondition(pod, corev1.PodReady); readyCond != nil {
			switch readyCond.Status {
			case corev1.ConditionUnknown:
				return "NotReady", "NotReady", "warning", nil, true
			case corev1.ConditionFalse:
				if readyCond.Reason != "PodCompleted" && !hasStartupWaitingContainer(pod) {
					sustained := !readyCond.LastTransitionTime.IsZero() && incidentNow().Sub(readyCond.LastTransitionTime.Time) >= incidentNotReadyGrace
					if hasWarningEvent(rawEvents) || sustained {
						return "NotReady", "NotReady", "warning", nil, true
					}
				}
			}
		}
	}

	if pod.Status.Phase == corev1.PodUnknown {
		r := sanitizeReasonToken(pod.Status.Reason)
		if r == "" {
			r = "Unknown"
		}
		return "Unknown", r, "warning", nil, true
	}

	return "", "", "", nil, false
}

func isPVCFailureEventReason(reason string) bool {
	if reason == "" || reason == "WaitForFirstConsumer" || reason == "ExternalProvisioning" {
		return false
	}
	lower := strings.ToLower(reason)
	return strings.Contains(lower, "fail") || strings.Contains(lower, "error")
}

func effectivePVCStorageClass(pvc *corev1.PersistentVolumeClaim, defaultSC string) (string, bool) {
	if pvc.Spec.StorageClassName != nil {
		if *pvc.Spec.StorageClassName == "" {
			return "", false
		}
		return *pvc.Spec.StorageClassName, true
	}
	if beta := pvc.Annotations[incidentAnnotationBetaSC]; beta != "" {
		return beta, true
	}
	if defaultSC != "" {
		return defaultSC, true
	}
	return "", false
}

func findDefaultStorageClass(classes []storagev1.StorageClass) string {
	names := make([]string, 0)
	for i := range classes {
		sc := &classes[i]
		if sc.Annotations[incidentAnnotationDefault] == "true" || sc.Annotations[incidentAnnotationBetaDef] == "true" {
			names = append(names, sc.Name)
		}
	}
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

func collectNodeTaints(nodes []corev1.Node) []string {
	taints := make([]string, 0)
	sorted := make([]*corev1.Node, len(nodes))
	for i := range nodes {
		sorted[i] = &nodes[i]
	}
	slices.SortFunc(sorted, func(a, b *corev1.Node) int {
		return strings.Compare(a.Name, b.Name)
	})
	for _, node := range sorted {
		for _, t := range node.Spec.Taints {
			if len(taints) >= incidentMaxNodeTaints {
				return taints
			}
			key := sanitizeCompactToken(t.Key, incidentMaxTokenLen)
			effect := sanitizeCompactToken(string(t.Effect), 32)
			nodeName := sanitizeCompactToken(node.Name, incidentMaxTokenLen)
			entry := nodeName + ": " + key + ":" + effect
			if t.Value != "" {
				entry = nodeName + ": " + key + "=" + sanitizeCompactToken(t.Value, incidentMaxTokenLen) + ":" + effect
			}
			taints = append(taints, entry)
		}
	}
	return taints
}

func addIncidentOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > incidentMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Incident diagnostics output exceeds the size limit")
	}
	*total += delta
	return nil
}

func estimateIncidentGroupBaseBytes(key incidentGroupKey) int {
	// {"id":"<32hex>","namespace":...,"ownerKind":...,"ownerName":...,"ownerResolved":false,"severity":"warning","members":[]},
	return 128 + 34 +
		estimateJSONStringBytes(key.namespace) +
		estimateJSONStringBytes(key.ownerKind) +
		estimateJSONStringBytes(key.ownerName)
}

func estimateIncidentMemberBytes(m *IncidentMember) int {
	n := 128 +
		estimateJSONStringBytes(m.Kind) +
		estimateJSONStringBytes(m.Name) +
		estimateJSONStringBytes(m.Status) +
		estimateJSONStringBytes(m.Reason) +
		estimateStringSliceBytes(m.Images)
	for _, ev := range m.Events {
		n += 80 + estimateJSONStringBytes(ev.Reason) + estimateJSONStringBytes(ev.Type)
	}
	if m.Scheduling != nil {
		n += 128 +
			estimateJSONStringBytes(m.Scheduling.Message) +
			estimateStringSliceBytes(m.Scheduling.Requests) +
			estimateStringSliceBytes(m.Scheduling.NodeSelector) +
			estimateStringSliceBytes(m.Scheduling.Tolerations) +
			estimateStringSliceBytes(m.Scheduling.Affinity) +
			estimateStringSliceBytes(m.Scheduling.Claims)
	}
	return n
}

// GetIncidentSnapshot collects bounded read-only incident diagnostics across
// Pods, ReplicaSets, Deployments, Jobs, PVCs, Events, Nodes, and StorageClasses.
func (c *K8sClient) GetIncidentSnapshot(ctx context.Context, namespace string) (IncidentSnapshot, error) {
	if namespace == "" {
		namespace = "*"
	}
	if namespace != "*" && len(validation.IsDNS1123Label(namespace)) != 0 {
		return IncidentSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace or '*' is required")
	}
	listNS := namespace
	if namespace == "*" {
		listNS = corev1.NamespaceAll
	}

	var sources IncidentSources

	pods, podSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: incidentMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.unaryClientset.CoreV1().Pods(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Pod) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.Pods = podSrc

	replicaSets, rsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.ReplicaSet]{
		maxItems: incidentMaxReplicaSets,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
			list, err := c.unaryClientset.AppsV1().ReplicaSets(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.ReplicaSet) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.ReplicaSets = rsSrc

	deployments, depSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.Deployment]{
		maxItems: incidentMaxDeployments,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			list, err := c.unaryClientset.AppsV1().Deployments(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.Deployment) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.Deployments = depSrc

	jobs, jobSrc, err := listIncidentSource(ctx, incidentSourceAdapter[batchv1.Job]{
		maxItems: incidentMaxJobs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.Job, string, error) {
			list, err := c.unaryClientset.BatchV1().Jobs(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *batchv1.Job) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.Jobs = jobSrc

	pvcs, pvcSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.PersistentVolumeClaim]{
		maxItems: incidentMaxPVCs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.PersistentVolumeClaim, string, error) {
			list, err := c.unaryClientset.CoreV1().PersistentVolumeClaims(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.PersistentVolumeClaim) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.PVCs = pvcSrc

	events, evSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Event]{
		maxItems: incidentMaxEvents,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Event, string, error) {
			list, err := c.unaryClientset.CoreV1().Events(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Event) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.Events = evSrc

	nodes, nodeSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Node]{
		maxItems: incidentMaxNodes,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Node, string, error) {
			list, err := c.unaryClientset.CoreV1().Nodes().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Node) (string, bool) {
			if item.Name == "" {
				return "", false
			}
			return item.Name, true
		},
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.Nodes = nodeSrc

	storageClasses, scSrc, err := listIncidentSource(ctx, incidentSourceAdapter[storagev1.StorageClass]{
		maxItems: incidentMaxStorageClasses,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]storagev1.StorageClass, string, error) {
			list, err := c.unaryClientset.StorageV1().StorageClasses().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *storagev1.StorageClass) (string, bool) {
			if item.Name == "" {
				return "", false
			}
			return item.Name, true
		},
	})
	if err != nil {
		return IncidentSnapshot{}, err
	}
	sources.StorageClasses = scSrc

	// Build UID-keyed lookup indices from ok sources only.
	rsByUID := make(map[string]*appsv1.ReplicaSet)
	if rsSrc == IncidentSourceOK {
		for i := range replicaSets {
			rs := &replicaSets[i]
			if rs.UID != "" {
				rsByUID[rs.Namespace+"/"+string(rs.UID)] = rs
			}
		}
	}

	depByUID := make(map[string]*appsv1.Deployment)
	if depSrc == IncidentSourceOK {
		for i := range deployments {
			dep := &deployments[i]
			if dep.UID != "" {
				depByUID[dep.Namespace+"/"+string(dep.UID)] = dep
			}
		}
	}

	jobByUID := make(map[string]*batchv1.Job)
	if jobSrc == IncidentSourceOK {
		for i := range jobs {
			job := &jobs[i]
			if job.UID != "" {
				jobByUID[job.Namespace+"/"+string(job.UID)] = job
			}
		}
	}

	pvcByKey := make(map[string]*corev1.PersistentVolumeClaim)
	if pvcSrc == IncidentSourceOK {
		for i := range pvcs {
			pvc := &pvcs[i]
			pvcByKey[pvc.Namespace+"/"+pvc.Name] = pvc
		}
	}

	scByName := make(map[string]*storagev1.StorageClass)
	defaultSC := ""
	if scSrc == IncidentSourceOK {
		for i := range storageClasses {
			sc := &storageClasses[i]
			scByName[sc.Name] = sc
		}
		defaultSC = findDefaultStorageClass(storageClasses)
	}

	var eventIndex map[incidentEventKey][]incidentRawEvent
	if evSrc == IncidentSourceOK {
		eventIndex = indexIncidentEvents(events)
	}

	nodeTaints := make([]string, 0)
	if nodeSrc == IncidentSourceOK {
		nodeTaints = collectNodeTaints(nodes)
	}

	type groupAccum struct {
		key           incidentGroupKey
		ownerResolved bool
		severity      string
		members       []struct {
			member   IncidentMember
			severity string
		}
	}
	groupMap := make(map[incidentGroupKey]*groupAccum)
	totalBytes := 0
	if err := addIncidentOutputBytes(&totalBytes, 320+estimateJSONStringBytes(namespace)+estimateStringSliceBytes(nodeTaints)); err != nil {
		return IncidentSnapshot{}, err
	}

	addMember := func(key incidentGroupKey, ownerResolved bool, sev string, member IncidentMember) error {
		cost := estimateIncidentMemberBytes(&member)
		g, exists := groupMap[key]
		if !exists {
			cost += estimateIncidentGroupBaseBytes(key)
		}
		if err := addIncidentOutputBytes(&totalBytes, cost); err != nil {
			return err
		}
		if !exists {
			g = &groupAccum{key: key, ownerResolved: ownerResolved, severity: sev}
			groupMap[key] = g
		} else {
			if ownerResolved {
				g.ownerResolved = true
			}
			if severityRank(sev) < severityRank(g.severity) {
				g.severity = sev
			}
		}
		g.members = append(g.members, struct {
			member   IncidentMember
			severity string
		}{member: member, severity: sev})
		return nil
	}

	lookupEvents := func(ns, kind string, uid string) []incidentRawEvent {
		if eventIndex == nil || uid == "" {
			return nil
		}
		return eventIndex[incidentEventKey{namespace: ns, kind: kind, uid: uid}]
	}

	// 1. Deployments (unavailable or ProgressDeadlineExceeded; ignore desired == 0 or terminating).
	if depSrc == IncidentSourceOK {
		for i := range deployments {
			dep := &deployments[i]
			if dep.DeletionTimestamp != nil {
				continue
			}
			desired := int32(1)
			if dep.Spec.Replicas != nil {
				desired = *dep.Spec.Replicas
			}
			if desired <= 0 {
				continue
			}
			progCond := findDeploymentCondition(dep, appsv1.DeploymentProgressing)
			availCond := findDeploymentCondition(dep, appsv1.DeploymentAvailable)
			var sev, reason string
			switch {
			case progCond != nil && progCond.Status == corev1.ConditionFalse:
				sev = "error"
				reason = sanitizeReasonToken(progCond.Reason)
				if reason == "" {
					reason = "ProgressDeadlineExceeded"
				}
			case availCond != nil && availCond.Status == corev1.ConditionFalse:
				if dep.Status.AvailableReplicas == 0 {
					sev = "error"
				} else {
					sev = "warning"
				}
				reason = sanitizeReasonToken(availCond.Reason)
				if reason == "" {
					reason = "MinimumReplicasUnavailable"
				}
			case dep.Status.AvailableReplicas < desired:
				if dep.Status.AvailableReplicas == 0 {
					sev = "error"
				} else {
					sev = "warning"
				}
				reason = "Unavailable"
			default:
				continue
			}
			rawEvs := lookupEvents(dep.Namespace, "Deployment", string(dep.UID))
			member := IncidentMember{
				Kind:   "Deployment",
				Name:   dep.Name,
				Status: fmt.Sprintf("%d/%d", dep.Status.AvailableReplicas, desired),
				Reason: reason,
				Images: collectSpecImages(&dep.Spec.Template.Spec),
				Events: projectIncidentEvidence(rawEvs),
			}
			key := selfGroupKey(dep.Namespace, "Deployment", dep.Name, string(dep.UID))
			if err := addMember(key, true, sev, member); err != nil {
				return IncidentSnapshot{}, err
			}
		}
	}

	// 2. Jobs (true terminal Failed only; never retried successes or active retries).
	if jobSrc == IncidentSourceOK {
		for i := range jobs {
			job := &jobs[i]
			if job.DeletionTimestamp != nil {
				continue
			}
			if isJobComplete(job) {
				continue
			}
			if susp := findJobCondition(job, batchv1.JobSuspended); susp != nil && susp.Status == corev1.ConditionTrue {
				continue
			}
			failCond := findJobCondition(job, batchv1.JobFailed)
			if failCond == nil || failCond.Status != corev1.ConditionTrue {
				continue
			}
			reason := sanitizeReasonToken(failCond.Reason)
			if reason == "" {
				reason = "Failed"
			}
			rawEvs := lookupEvents(job.Namespace, "Job", string(job.UID))
			member := IncidentMember{
				Kind:   "Job",
				Name:   job.Name,
				Status: "Failed",
				Reason: reason,
				Images: collectSpecImages(&job.Spec.Template.Spec),
				Events: projectIncidentEvidence(rawEvs),
			}
			key := selfGroupKey(job.Namespace, "Job", job.Name, string(job.UID))
			if err := addMember(key, true, "error", member); err != nil {
				return IncidentSnapshot{}, err
			}
		}
	}

	// 3. Pods (current unhealthy or unscheduled; resolve Pod->RS->Deployment, Pod->Job, direct owner, fallback self).
	if podSrc == IncidentSourceOK {
		for i := range pods {
			pod := &pods[i]
			if jobSrc == IncidentSourceOK {
				if ctrl := incidentControllerRef(pod.OwnerReferences); ctrl != nil && ctrl.Kind == "Job" {
					if job, ok := jobByUID[pod.Namespace+"/"+string(ctrl.UID)]; ok && job.Name == ctrl.Name && isJobComplete(job) {
						continue
					}
				}
			}
			rawEvs := lookupEvents(pod.Namespace, "Pod", string(pod.UID))
			status, reason, sev, sched, unhealthy := inspectPodIncident(pod, rawEvs, pvcSrc == IncidentSourceOK, pvcByKey)
			if !unhealthy {
				continue
			}
			member := IncidentMember{
				Kind:       "Pod",
				Name:       pod.Name,
				Status:     status,
				Reason:     reason,
				Images:     collectSpecImages(&pod.Spec),
				Events:     projectIncidentEvidence(rawEvs),
				Scheduling: sched,
			}
			key, resolved := resolvePodGroupKey(pod, rsByUID, depByUID, jobByUID)
			if err := addMember(key, resolved, sev, member); err != nil {
				return IncidentSnapshot{}, err
			}
		}
	}

	// 4. PVCs (Lost -> error; Pending with explicit failure event -> error; WFFC without failure -> excluded; unknown/Immediate Pending -> info).
	if pvcSrc == IncidentSourceOK {
		for i := range pvcs {
			pvc := &pvcs[i]
			if pvc.DeletionTimestamp != nil || pvc.Status.Phase == corev1.ClaimBound {
				continue
			}
			rawEvs := lookupEvents(pvc.Namespace, "PersistentVolumeClaim", string(pvc.UID))
			var sev, status, reason string
			switch pvc.Status.Phase {
			case corev1.ClaimLost:
				sev = "error"
				status = "Lost"
				reason = "VolumeLost"
			case corev1.ClaimPending:
				failReason := ""
				for _, ev := range rawEvs {
					if ev.evidence.Type == corev1.EventTypeWarning && isPVCFailureEventReason(ev.evidence.Reason) {
						failReason = ev.evidence.Reason
						break
					}
				}
				if failReason != "" {
					sev = "error"
					status = "Pending"
					reason = failReason
				} else {
					if scSrc == IncidentSourceOK {
						if scName, hasSC := effectivePVCStorageClass(pvc, defaultSC); hasSC {
							if sc, ok := scByName[scName]; ok && sc.VolumeBindingMode != nil && *sc.VolumeBindingMode == storagev1.VolumeBindingWaitForFirstConsumer {
								continue
							}
						}
					}
					sev = "info"
					status = "Pending"
					reason = "Pending"
				}
			default:
				continue
			}
			member := IncidentMember{
				Kind:   "PersistentVolumeClaim",
				Name:   pvc.Name,
				Status: status,
				Reason: reason,
				Images: make([]string, 0),
				Events: projectIncidentEvidence(rawEvs),
			}
			key, resolved := resolvePVCGroupKey(pvc, rsByUID, depByUID, jobByUID)
			if err := addMember(key, resolved, sev, member); err != nil {
				return IncidentSnapshot{}, err
			}
		}
	}

	accums := make([]*groupAccum, 0, len(groupMap))
	for _, g := range groupMap {
		accums = append(accums, g)
	}
	slices.SortFunc(accums, func(a, b *groupAccum) int {
		if ra, rb := severityRank(a.severity), severityRank(b.severity); ra != rb {
			return ra - rb
		}
		if cmp := strings.Compare(a.key.namespace, b.key.namespace); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.key.ownerKind, b.key.ownerKind); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.key.ownerName, b.key.ownerName); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.key.ownerKey, b.key.ownerKey)
	})

	groups := make([]IncidentGroup, 0, len(accums))
	for _, g := range accums {
		slices.SortFunc(g.members, func(a, b struct {
			member   IncidentMember
			severity string
		}) int {
			if ra, rb := severityRank(a.severity), severityRank(b.severity); ra != rb {
				return ra - rb
			}
			if ra, rb := memberKindRank(a.member.Kind), memberKindRank(b.member.Kind); ra != rb {
				return ra - rb
			}
			return strings.Compare(a.member.Name, b.member.Name)
		})
		members := make([]IncidentMember, len(g.members))
		for i := range g.members {
			members[i] = g.members[i].member
		}
		groups = append(groups, IncidentGroup{
			ID:            incidentGroupID(g.key),
			Namespace:     g.key.namespace,
			OwnerKind:     g.key.ownerKind,
			OwnerName:     g.key.ownerName,
			OwnerResolved: g.ownerResolved,
			Severity:      g.severity,
			Members:       members,
		})
	}

	return IncidentSnapshot{
		AsOf:       incidentNow().UTC().UnixMilli(),
		Namespace:  namespace,
		Sources:    sources,
		Groups:     groups,
		NodeTaints: nodeTaints,
	}, nil
}

func resolveListedOwnerKey(
	namespace string,
	ref *metav1.OwnerReference,
	rsByUID map[string]*appsv1.ReplicaSet,
	depByUID map[string]*appsv1.Deployment,
	jobByUID map[string]*batchv1.Job,
) (incidentGroupKey, bool, bool) {
	key, ok := ownerGroupKey(namespace, ref)
	if !ok {
		return incidentGroupKey{}, false, false
	}
	lookup := namespace + "/" + string(ref.UID)
	switch ref.Kind {
	case "Deployment":
		if dep, exists := depByUID[lookup]; exists && dep.Name == ref.Name {
			return key, true, true
		}
		return key, false, true
	case "ReplicaSet":
		if rs, exists := rsByUID[lookup]; exists && rs.Name == ref.Name {
			return key, true, true
		}
		return key, false, true
	case "Job":
		if job, exists := jobByUID[lookup]; exists && job.Name == ref.Name {
			return key, true, true
		}
		return key, false, true
	default:
		return key, false, true
	}
}

func resolvePVCGroupKey(
	pvc *corev1.PersistentVolumeClaim,
	rsByUID map[string]*appsv1.ReplicaSet,
	depByUID map[string]*appsv1.Deployment,
	jobByUID map[string]*batchv1.Job,
) (incidentGroupKey, bool) {
	ctrl := incidentControllerRef(pvc.OwnerReferences)
	if ctrl == nil {
		return selfGroupKey(pvc.Namespace, "PersistentVolumeClaim", pvc.Name, string(pvc.UID)), true
	}
	if key, resolved, ok := resolveListedOwnerKey(pvc.Namespace, ctrl, rsByUID, depByUID, jobByUID); ok {
		return key, resolved
	}
	return selfGroupKey(pvc.Namespace, "PersistentVolumeClaim", pvc.Name, string(pvc.UID)), true
}

func resolvePodGroupKey(
	pod *corev1.Pod,
	rsByUID map[string]*appsv1.ReplicaSet,
	depByUID map[string]*appsv1.Deployment,
	jobByUID map[string]*batchv1.Job,
) (incidentGroupKey, bool) {
	ctrl := incidentControllerRef(pod.OwnerReferences)
	if ctrl == nil {
		return selfGroupKey(pod.Namespace, "Pod", pod.Name, string(pod.UID)), true
	}
	if ctrl.Kind == "ReplicaSet" {
		if rs, exists := rsByUID[pod.Namespace+"/"+string(ctrl.UID)]; exists && rs.Name == ctrl.Name {
			if rsCtrl := incidentControllerRef(rs.OwnerReferences); rsCtrl != nil {
				if key, resolved, ok := resolveListedOwnerKey(pod.Namespace, rsCtrl, rsByUID, depByUID, jobByUID); ok {
					return key, resolved
				}
			}
			return selfGroupKey(pod.Namespace, "ReplicaSet", rs.Name, string(rs.UID)), true
		}
		if key, ok := ownerGroupKey(pod.Namespace, ctrl); ok {
			return key, false
		}
		return selfGroupKey(pod.Namespace, "Pod", pod.Name, string(pod.UID)), true
	}
	if key, resolved, ok := resolveListedOwnerKey(pod.Namespace, ctrl, rsByUID, depByUID, jobByUID); ok {
		return key, resolved
	}
	return selfGroupKey(pod.Namespace, "Pod", pod.Name, string(pod.UID)), true
}
