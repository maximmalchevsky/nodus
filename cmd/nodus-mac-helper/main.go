package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
	"nodus/internal/security"
)

const (
	// maxInputBytes bounds stdin JSON payload size (2 MiB kubeconfig base64-encoded is ~2.67 MiB).
	maxInputBytes      = 4 * 1024 * 1024
	maxNamespaces      = 2000
	namespacePageSize  = 500
	maxNamespacePages  = 16
	maxNodes           = 2000
	nodePageSize       = 500
	maxNodePages       = 16
	maxDeployments     = 2000
	deploymentPageSize = 500
	maxDeploymentPages = 16
	maxPods            = 2000
	podPageSize        = 500
	maxLogBytes        = 1 * 1024 * 1024
	logTailLines       = int64(200)
	requestTimeout     = 20 * time.Second
)

const (
	errInvalidConfig       = "invalidConfig"
	errUnsupported         = "unsupported"
	errForbidden           = "forbidden"
	errUnauthorized        = "unauthorized"
	errTLSExpired          = "tlsExpired"
	errTLSHostname         = "tlsHostname"
	errTLSUntrusted        = "tlsUntrusted"
	errTLSFailure          = "tlsFailure"
	errDNS                 = "dns"
	errRefused             = "refused"
	errNoRoute             = "noRoute"
	errNetwork             = "network"
	errUnreachable         = "unreachable"
	errChanged             = "changed"
	errNotFound            = "notFound"
	errTimeout             = "timeout"
	errTooLarge            = "tooLarge"
	errPreviousLogsMissing = "previousLogsMissing"
	errInvalidRequest      = "invalidRequest"
)

type Request struct {
	Action     string `json:"action"`
	Kubeconfig []byte `json:"kubeconfig"`
	Context    string `json:"context,omitempty"`
	Resource   string `json:"resource,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name,omitempty"`
	UID        string `json:"uid,omitempty"`
	Container  string `json:"container,omitempty"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

type ContextInfo struct {
	Name        string `json:"name"`
	Server      string `json:"server"`
	Supported   bool   `json:"supported"`
	InsecureTLS bool   `json:"insecureTLS"`
}

type ContextsResponse struct {
	Contexts       []ContextInfo `json:"contexts"`
	CurrentContext string        `json:"currentContext"`
}

type NamespacesResponse struct {
	Namespaces []string `json:"namespaces"`
	Truncated  bool     `json:"truncated"`
}

type NodeInfo struct {
	UID            string   `json:"uid"`
	Name           string   `json:"name"`
	Status         string   `json:"status"`
	Roles          []string `json:"roles"`
	Unschedulable  bool     `json:"unschedulable"`
	InternalIP     string   `json:"internalIP"`
	KubeletVersion string   `json:"kubeletVersion"`
	OSImage        string   `json:"osImage"`
	Architecture   string   `json:"architecture"`
	CPU            string   `json:"cpu"`
	Memory         string   `json:"memory"`
	CreatedAt      int64    `json:"createdAt"`
}

type NodesResponse struct {
	Nodes     []NodeInfo `json:"nodes"`
	Truncated bool       `json:"truncated"`
}

type DeploymentInfo struct {
	UID       string   `json:"uid"`
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Status    string   `json:"status"`
	Images    []string `json:"images"`
	Desired   int      `json:"desired"`
	Ready     int      `json:"ready"`
	Updated   int      `json:"updated"`
	Available int      `json:"available"`
	Paused    bool     `json:"paused"`
	CreatedAt int64    `json:"createdAt"`
}

type DeploymentsResponse struct {
	Deployments []DeploymentInfo `json:"deployments"`
	Truncated   bool             `json:"truncated"`
}

type PodInfo struct {
	UID        string   `json:"uid"`
	Name       string   `json:"name"`
	Namespace  string   `json:"namespace"`
	Node       string   `json:"node"`
	IP         string   `json:"ip"`
	Status     string   `json:"status"`
	Ready      int      `json:"ready"`
	Total      int      `json:"total"`
	Restarts   int      `json:"restarts"`
	CreatedAt  int64    `json:"createdAt"`
	Containers []string `json:"containers"`
}

type PodsResponse struct {
	Pods      []PodInfo `json:"pods"`
	Truncated bool      `json:"truncated"`
}

type LogsResponse struct {
	Logs      string `json:"logs"`
	Truncated bool   `json:"truncated"`
}

func main() {
	os.Exit(run(context.Background(), os.Stdin, os.Stdout, requestTimeout))
}

func run(parent context.Context, stdin io.Reader, stdout io.Writer, timeout time.Duration) int {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	resp := handleIO(ctx, stdin)
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(resp)
	return 0
}

func handleIO(ctx context.Context, stdin io.Reader) any {
	raw, err := io.ReadAll(io.LimitReader(stdin, maxInputBytes+1))
	if err != nil {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if len(raw) == 0 || len(raw) > maxInputBytes {
		return ErrorResponse{Error: errInvalidRequest}
	}
	return handleRequest(ctx, raw)
}

func handleRequest(ctx context.Context, raw []byte) any {
	req, errCode := decodeRequest(raw)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	parsed, err := kube.ParseAndValidate(req.Kubeconfig, kube.SourceUpload, nil)
	if err != nil {
		return ErrorResponse{Error: errInvalidConfig}
	}

	switch req.Action {
	case "contexts":
		return runContexts(parsed)
	case "namespaces":
		return runNamespaces(ctx, parsed, req)
	case "nodes":
		return runNodes(ctx, parsed, req)
	case "deployments":
		return runDeployments(ctx, parsed, req)
	case "services":
		return runServices(ctx, parsed, req)
	case "ingresses":
		return runIngresses(ctx, parsed, req)
	case "events":
		return runEvents(ctx, parsed, req)
	case "resourceYAML":
		return runResourceYAML(ctx, parsed, req)
	case "resourceEvents":
		return runResourceEvents(ctx, parsed, req)
	case "pods":
		return runPods(ctx, parsed, req)
	case "logs":
		return runLogs(ctx, parsed, req)
	case "previousLogs":
		return runPreviousLogs(ctx, parsed, req)
	case "podDiagnostics":
		return runPodDiagnostics(ctx, parsed, req)
	case "helm":
		return runHelm(ctx, parsed, req)
	case "helmHistory":
		return runHelmHistory(ctx, parsed, req)
	case "gitOps":
		return runGitOps(ctx, parsed, req)
	case "health":
		return runHealth(ctx, parsed, req)
	case "incidents":
		return runIncidents(ctx, parsed, req)
	case "certificates":
		return runCertificates(ctx, parsed, req)
	case "metrics":
		return runMetrics(ctx, parsed, req)
	case "topology":
		return runTopology(ctx, parsed, req)
	case "discovery", "customResources", "customSchema":
		return handleDiscovery(ctx, parsed, req)
	default:
		if resp, ok := handleCatalog(ctx, parsed, req); ok {
			return resp
		}
		return ErrorResponse{Error: errInvalidRequest}
	}
}

func decodeRequest(raw []byte) (Request, string) {
	var req Request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return Request{}, errInvalidRequest
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return Request{}, errInvalidRequest
	}
	switch req.Action {
	case "contexts", "namespaces", "nodes", "deployments", "services", "ingresses", "events",
		"resourceYAML", "resourceEvents", "pods", "logs", "previousLogs", "podDiagnostics",
		"helm", "helmHistory", "gitOps", "health", "incidents", "certificates", "metrics", "topology":
		return req, ""
	case "discovery", "customResources", "customSchema":
		if !validDiscoveryRequest(req) {
			return Request{}, errInvalidRequest
		}
		return req, ""
	default:
		if isCatalogAction(req.Action) {
			return req, ""
		}
		return Request{}, errInvalidRequest
	}
}

func runContexts(parsed *kube.ParsedConfig) ContextsResponse {
	contexts := make([]ContextInfo, 0, len(parsed.Contexts))
	for _, s := range parsed.Contexts {
		contexts = append(contexts, ContextInfo{
			Name:        s.Name,
			Server:      s.Server,
			Supported:   s.Supported,
			InsecureTLS: s.InsecureTLS,
		})
	}
	sort.Slice(contexts, func(i, j int) bool {
		return contexts[i].Name < contexts[j].Name
	})
	return ContextsResponse{
		Contexts:       contexts,
		CurrentContext: parsed.Config.CurrentContext,
	}
}

func newClientForContext(parsed *kube.ParsedConfig, requestedContext string) (*kube.K8sClient, string) {
	ctxName := requestedContext
	if ctxName == "" {
		ctxName = parsed.Config.CurrentContext
	}
	if ctxName == "" {
		return nil, errInvalidConfig
	}

	snapshot, err := kube.BuildSnapshot(parsed.Config, ctxName, kube.SourceUpload, nil, false)
	if err != nil {
		return nil, classifySnapshotError(err)
	}

	client, err := kube.NewK8sClient(snapshot)
	if err != nil {
		return nil, classifyClientError(err)
	}

	return client, ""
}

func runNamespaces(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	namespaces := make([]string, 0)
	seen := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	continueToken := ""
	truncated := false
	pages := 0

	for len(namespaces) < maxNamespaces {
		if err := ctx.Err(); err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}
		if pages >= maxNamespacePages {
			truncated = true
			break
		}
		pages++

		limit := int64(namespacePageSize)
		if remaining := int64(maxNamespaces - len(namespaces)); remaining < limit {
			limit = remaining
		}

		list, err := client.Clientset().CoreV1().Namespaces().List(ctx, metav1.ListOptions{
			Limit:    limit,
			Continue: continueToken,
		})
		if err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}

		for i := range list.Items {
			name := list.Items[i].Name
			if len(validation.IsDNS1123Label(name)) > 0 {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			if len(namespaces) >= maxNamespaces {
				truncated = true
				break
			}
			seen[name] = struct{}{}
			namespaces = append(namespaces, name)
		}

		if truncated || list.Continue == "" {
			break
		}
		if len(namespaces) >= maxNamespaces {
			truncated = true
			break
		}
		if _, dup := seenContinue[list.Continue]; dup || list.Continue == continueToken {
			truncated = true
			break
		}
		seenContinue[list.Continue] = struct{}{}
		continueToken = list.Continue
	}

	sort.Strings(namespaces)
	return NamespacesResponse{
		Namespaces: namespaces,
		Truncated:  truncated,
	}
}

func runNodes(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Namespace != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	nodes := make([]NodeInfo, 0)
	seenContinue := make(map[string]struct{})
	continueToken := ""
	truncated := false
	pages := 0

	for len(nodes) < maxNodes {
		if err := ctx.Err(); err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}
		if pages >= maxNodePages {
			truncated = true
			break
		}
		pages++

		limit := int64(nodePageSize)
		if remaining := int64(maxNodes - len(nodes)); remaining < limit {
			limit = remaining
		}

		list, err := client.Clientset().CoreV1().Nodes().List(ctx, metav1.ListOptions{
			Limit:    limit,
			Continue: continueToken,
		})
		if err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}

		for i := range list.Items {
			if len(nodes) >= maxNodes {
				truncated = true
				break
			}
			nodes = append(nodes, mapNode(&list.Items[i]))
		}

		if truncated || list.Continue == "" {
			break
		}
		if len(nodes) >= maxNodes {
			truncated = true
			break
		}
		if _, dup := seenContinue[list.Continue]; dup || list.Continue == continueToken {
			truncated = true
			break
		}
		seenContinue[list.Continue] = struct{}{}
		continueToken = list.Continue
	}

	return NodesResponse{
		Nodes:     nodes,
		Truncated: truncated,
	}
}

func runDeployments(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Namespace != "" && len(validation.IsDNS1123Label(req.Namespace)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	deployments := make([]DeploymentInfo, 0)
	seenContinue := make(map[string]struct{})
	continueToken := ""
	truncated := false
	pages := 0

	for len(deployments) < maxDeployments {
		if err := ctx.Err(); err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}
		if pages >= maxDeploymentPages {
			truncated = true
			break
		}
		pages++

		limit := int64(deploymentPageSize)
		if remaining := int64(maxDeployments - len(deployments)); remaining < limit {
			limit = remaining
		}

		list, err := client.Clientset().AppsV1().Deployments(req.Namespace).List(ctx, metav1.ListOptions{
			Limit:    limit,
			Continue: continueToken,
		})
		if err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}

		for i := range list.Items {
			if len(deployments) >= maxDeployments {
				truncated = true
				break
			}
			deployments = append(deployments, mapDeployment(&list.Items[i]))
		}

		if truncated || list.Continue == "" {
			break
		}
		if len(deployments) >= maxDeployments {
			truncated = true
			break
		}
		if _, dup := seenContinue[list.Continue]; dup || list.Continue == continueToken {
			truncated = true
			break
		}
		seenContinue[list.Continue] = struct{}{}
		continueToken = list.Continue
	}

	return DeploymentsResponse{
		Deployments: deployments,
		Truncated:   truncated,
	}
}

func mapNode(node *corev1.Node) NodeInfo {
	internalIP := ""
	for i := range node.Status.Addresses {
		if node.Status.Addresses[i].Type == corev1.NodeInternalIP && node.Status.Addresses[i].Address != "" {
			internalIP = node.Status.Addresses[i].Address
			break
		}
	}

	var createdAt int64
	if !node.CreationTimestamp.IsZero() {
		createdAt = node.CreationTimestamp.Unix()
	}

	return NodeInfo{
		UID:            string(node.UID),
		Name:           node.Name,
		Status:         nodeStatus(node),
		Roles:          nodeRoles(node),
		Unschedulable:  node.Spec.Unschedulable,
		InternalIP:     internalIP,
		KubeletVersion: node.Status.NodeInfo.KubeletVersion,
		OSImage:        node.Status.NodeInfo.OSImage,
		Architecture:   node.Status.NodeInfo.Architecture,
		CPU:            formatCPU(node.Status.Allocatable.Cpu()),
		Memory:         formatMemory(node.Status.Allocatable.Memory()),
		CreatedAt:      createdAt,
	}
}

func nodeStatus(node *corev1.Node) string {
	for i := range node.Status.Conditions {
		if node.Status.Conditions[i].Type == corev1.NodeReady {
			switch node.Status.Conditions[i].Status {
			case corev1.ConditionTrue:
				return "Ready"
			case corev1.ConditionFalse:
				return "NotReady"
			default:
				return "Unknown"
			}
		}
	}
	return "Unknown"
}

func nodeRoles(node *corev1.Node) []string {
	seen := make(map[string]struct{})
	for k, v := range node.Labels {
		if role, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && role != "" {
			seen[role] = struct{}{}
		} else if k == "kubernetes.io/role" && v != "" {
			seen[v] = struct{}{}
		}
	}
	roles := make([]string, 0, len(seen))
	for role := range seen {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	return roles
}

func formatCPU(q *resource.Quantity) string {
	if q == nil || q.IsZero() {
		return ""
	}
	milli := q.MilliValue()
	if milli <= 0 {
		return ""
	}
	if milli < 1000 {
		return fmt.Sprintf("%dm", milli)
	}
	if milli%1000 == 0 {
		return strconv.FormatInt(milli/1000, 10)
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", float64(milli)/1000), "0"), ".")
}

func formatMemory(q *resource.Quantity) string {
	if q == nil || q.IsZero() {
		return ""
	}
	b := q.Value()
	if b <= 0 {
		return ""
	}
	const (
		kib = int64(1) << 10
		mib = int64(1) << 20
		gib = int64(1) << 30
		tib = int64(1) << 40
	)
	formatUnit := func(unit int64, suffix string) string {
		if b%unit == 0 {
			return fmt.Sprintf("%d %s", b/unit, suffix)
		}
		return fmt.Sprintf("%.1f %s", float64(b)/float64(unit), suffix)
	}
	switch {
	case b >= tib:
		return formatUnit(tib, "TiB")
	case b >= gib:
		return formatUnit(gib, "GiB")
	case b >= mib:
		return formatUnit(mib, "MiB")
	case b >= kib:
		return formatUnit(kib, "KiB")
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func mapDeployment(dep *appsv1.Deployment) DeploymentInfo {
	desired := 1
	if dep.Spec.Replicas != nil {
		desired = int(*dep.Spec.Replicas)
	}

	seen := make(map[string]struct{})
	images := make([]string, 0, len(dep.Spec.Template.Spec.Containers))
	for i := range dep.Spec.Template.Spec.Containers {
		img := dep.Spec.Template.Spec.Containers[i].Image
		if img == "" {
			continue
		}
		if _, dup := seen[img]; dup {
			continue
		}
		seen[img] = struct{}{}
		images = append(images, img)
	}

	var createdAt int64
	if !dep.CreationTimestamp.IsZero() {
		createdAt = dep.CreationTimestamp.Unix()
	}

	return DeploymentInfo{
		UID:       string(dep.UID),
		Name:      dep.Name,
		Namespace: dep.Namespace,
		Status:    deploymentStatus(dep, desired),
		Images:    images,
		Desired:   desired,
		Ready:     int(dep.Status.ReadyReplicas),
		Updated:   int(dep.Status.UpdatedReplicas),
		Available: int(dep.Status.AvailableReplicas),
		Paused:    dep.Spec.Paused,
		CreatedAt: createdAt,
	}
}

func findDeploymentCondition(dep *appsv1.Deployment, condType appsv1.DeploymentConditionType) *appsv1.DeploymentCondition {
	for i := range dep.Status.Conditions {
		if dep.Status.Conditions[i].Type == condType {
			return &dep.Status.Conditions[i]
		}
	}
	return nil
}

func deploymentStatus(dep *appsv1.Deployment, desired int) string {
	if dep.Spec.Paused {
		return "Paused"
	}
	if desired == 0 {
		if dep.Status.Replicas == 0 && dep.Status.ReadyReplicas == 0 && dep.Status.AvailableReplicas == 0 {
			return "ScaledToZero"
		}
		return "Progressing"
	}

	available := findDeploymentCondition(dep, appsv1.DeploymentAvailable)
	progressing := findDeploymentCondition(dep, appsv1.DeploymentProgressing)
	replicaFailure := findDeploymentCondition(dep, appsv1.DeploymentReplicaFailure)

	if replicaFailure != nil && replicaFailure.Status == corev1.ConditionTrue {
		return "Degraded"
	}
	if progressing != nil && progressing.Status == corev1.ConditionFalse {
		return "Degraded"
	}
	if dep.Status.ObservedGeneration < dep.Generation {
		return "Progressing"
	}
	if dep.Status.UpdatedReplicas < int32(desired) {
		return "Progressing"
	}
	if dep.Status.Replicas > dep.Status.UpdatedReplicas {
		return "Progressing"
	}
	if dep.Status.AvailableReplicas < int32(desired) || dep.Status.ReadyReplicas < int32(desired) {
		if progressing != nil && progressing.Status == corev1.ConditionTrue && progressing.Reason != "NewReplicaSetAvailable" {
			return "Progressing"
		}
		if available != nil && available.Status == corev1.ConditionFalse {
			return "Degraded"
		}
		return "Progressing"
	}
	if available != nil && available.Status == corev1.ConditionFalse {
		return "Degraded"
	}
	return "Available"
}

func runPods(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Namespace != "" && len(validation.IsDNS1123Label(req.Namespace)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	pods := make([]PodInfo, 0)
	truncated := false
	continueToken := ""
	seenContinue := make(map[string]struct{})

	for len(pods) < maxPods {
		if err := ctx.Err(); err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}

		limit := int64(podPageSize)
		if remaining := int64(maxPods - len(pods)); remaining < limit {
			limit = remaining
		}

		list, err := client.Clientset().CoreV1().Pods(req.Namespace).List(ctx, metav1.ListOptions{
			Limit:    limit,
			Continue: continueToken,
		})
		if err != nil {
			return ErrorResponse{Error: classifyError(err)}
		}

		for i := range list.Items {
			if len(pods) >= maxPods {
				truncated = true
				break
			}
			pods = append(pods, mapPod(&list.Items[i]))
		}

		if truncated || list.Continue == "" {
			break
		}
		if len(pods) >= maxPods {
			truncated = true
			break
		}
		if _, dup := seenContinue[list.Continue]; dup || list.Continue == continueToken {
			truncated = true
			break
		}
		seenContinue[list.Continue] = struct{}{}
		continueToken = list.Continue
	}

	return PodsResponse{
		Pods:      pods,
		Truncated: truncated,
	}
}

func runLogs(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Namespace == "" || req.Name == "" || req.UID == "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if len(validation.IsDNS1123Label(req.Namespace)) > 0 || len(validation.IsDNS1123Subdomain(req.Name)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if req.Container != "" && len(validation.IsDNS1123Label(req.Container)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	pod, err := client.GetPod(ctx, req.Namespace, req.Name)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	if string(pod.UID) != req.UID {
		return ErrorResponse{Error: errChanged}
	}

	container, errCode := resolveContainer(pod, req.Container)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	stream, err := client.GetPodLogsStream(ctx, req.Namespace, req.Name, container, false, logTailLines, true)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	defer stream.Close()

	// Re-verify Pod UID after opening the stream to avoid returning logs from a recreated Pod.
	afterPod, err := client.GetPod(ctx, req.Namespace, req.Name)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	if string(afterPod.UID) != req.UID {
		return ErrorResponse{Error: errChanged}
	}

	data, err := io.ReadAll(io.LimitReader(stream, maxLogBytes+1))
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}

	truncated := false
	if len(data) > maxLogBytes {
		truncated = true
		data = trimIncompleteUTF8(data[:maxLogBytes])
	}

	return LogsResponse{
		Logs:      string(data),
		Truncated: truncated,
	}
}

func resolveContainer(pod *corev1.Pod, requested string) (string, string) {
	if requested == "" {
		if len(pod.Spec.Containers) == 1 {
			return pod.Spec.Containers[0].Name, ""
		}
		return "", errInvalidRequest
	}
	for _, ct := range pod.Spec.Containers {
		if ct.Name == requested {
			return requested, ""
		}
	}
	for _, ct := range pod.Spec.InitContainers {
		if ct.Name == requested {
			return requested, ""
		}
	}
	return "", errNotFound
}

func mapPod(pod *corev1.Pod) PodInfo {
	// Keep the default log selection on the application container. Init
	// containers also have logs, but don't count towards regular readiness.
	containers := make([]string, 0, len(pod.Spec.Containers)+len(pod.Spec.InitContainers))
	for _, ct := range pod.Spec.Containers {
		containers = append(containers, ct.Name)
	}
	for _, ct := range pod.Spec.InitContainers {
		containers = append(containers, ct.Name)
	}

	ready := 0
	for i := range pod.Status.ContainerStatuses {
		if pod.Status.ContainerStatuses[i].Ready {
			ready++
		}
	}

	var createdAt int64
	if !pod.CreationTimestamp.IsZero() {
		createdAt = pod.CreationTimestamp.Unix()
	}

	return PodInfo{
		UID:        string(pod.UID),
		Name:       pod.Name,
		Namespace:  pod.Namespace,
		Node:       pod.Spec.NodeName,
		IP:         pod.Status.PodIP,
		Status:     podStatus(pod),
		Ready:      ready,
		Total:      len(pod.Spec.Containers),
		Restarts:   podRestarts(pod),
		CreatedAt:  createdAt,
		Containers: containers,
	}
}

func podRestarts(pod *corev1.Pod) int {
	total := 0
	for i := range pod.Status.InitContainerStatuses {
		if c := pod.Status.InitContainerStatuses[i].RestartCount; c > 0 {
			total += int(c)
		}
	}
	for i := range pod.Status.ContainerStatuses {
		if c := pod.Status.ContainerStatuses[i].RestartCount; c > 0 {
			total += int(c)
		}
	}
	return total
}

func podStatus(pod *corev1.Pod) string {
	reason := string(pod.Status.Phase)
	if pod.Status.Reason != "" {
		reason = pod.Status.Reason
	}

	initializing := false
	for i := range pod.Status.InitContainerStatuses {
		cs := &pod.Status.InitContainerStatuses[i]
		switch {
		case cs.State.Terminated != nil && cs.State.Terminated.ExitCode == 0:
			continue
		case cs.State.Terminated != nil:
			if cs.State.Terminated.Reason != "" {
				reason = "Init:" + cs.State.Terminated.Reason
			} else if cs.State.Terminated.Signal != 0 {
				reason = fmt.Sprintf("Init:Signal:%d", cs.State.Terminated.Signal)
			} else {
				reason = fmt.Sprintf("Init:ExitCode:%d", cs.State.Terminated.ExitCode)
			}
			initializing = true
		case cs.State.Waiting != nil && cs.State.Waiting.Reason != "" && cs.State.Waiting.Reason != "PodInitializing":
			reason = "Init:" + cs.State.Waiting.Reason
			initializing = true
		default:
			reason = fmt.Sprintf("Init:%d/%d", i, len(pod.Spec.InitContainers))
			initializing = true
		}
		break
	}

	if !initializing {
		hasRunning := false
		for i := len(pod.Status.ContainerStatuses) - 1; i >= 0; i-- {
			cs := &pod.Status.ContainerStatuses[i]
			if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
				reason = cs.State.Waiting.Reason
			} else if cs.State.Terminated != nil && cs.State.Terminated.Reason != "" {
				reason = cs.State.Terminated.Reason
			} else if cs.State.Terminated != nil {
				if cs.State.Terminated.Signal != 0 {
					reason = fmt.Sprintf("Signal:%d", cs.State.Terminated.Signal)
				} else {
					reason = fmt.Sprintf("ExitCode:%d", cs.State.Terminated.ExitCode)
				}
			} else if cs.Ready && cs.State.Running != nil {
				hasRunning = true
			}
		}
		if reason == "Completed" && hasRunning {
			reason = "Running"
		}
	}

	if pod.DeletionTimestamp != nil && !pod.DeletionTimestamp.IsZero() {
		if pod.Status.Reason == "NodeLost" {
			reason = "Unknown"
		} else {
			reason = "Terminating"
		}
	}

	return reason
}

func trimIncompleteUTF8(b []byte) []byte {
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
		r, size := utf8.DecodeLastRune(b)
		if r != utf8.RuneError || size != 1 {
			break
		}
		last := b[len(b)-1]
		if last&0x80 == 0 {
			break
		}
		isLead := last&0xC0 == 0xC0
		b = b[:len(b)-1]
		if isLead {
			break
		}
	}
	return b
}

func classifySnapshotError(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "INSECURE_TLS_CONFIRMATION_REQUIRED") || strings.Contains(msg, "selected context is unsupported") {
		return errUnsupported
	}
	return errInvalidConfig
}

func classifyClientError(err error) string {
	if strings.Contains(strings.ToLower(err.Error()), "forbidden") {
		return errUnsupported
	}
	return errInvalidConfig
}

func classifyError(err error) string {
	if err == nil {
		return errUnreachable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errTimeout
	}

	var apiErr *security.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case security.ErrCodeInvalidRequest:
			return errInvalidRequest
		case security.ErrCodeNotFound,
			security.ErrorCode("CERTIFICATE_API_UNAVAILABLE"),
			security.ErrorCode("METRICS_API_MISSING"),
			security.ErrorCode("METRICS_SAMPLE_MISSING"):
			return errNotFound
		case security.ErrCodeUnauthorized:
			return errUnauthorized
		case security.ErrCodeForbidden:
			return errForbidden
		case security.ErrCodeResourceChanged:
			return errChanged
		case security.ErrCodeLimitExceeded:
			return errTooLarge
		case security.ErrCodeInvalidKubeconfig:
			return errInvalidConfig
		case security.ErrCodeUnsupportedAuth, security.ErrCodeInsecureTLSConfirmationReq, security.ErrCodePathNotAllowed:
			return errUnsupported
		case security.ErrCodeTLSError:
			if apiErr.RawErr != nil {
				if code := classifyError(apiErr.RawErr); code != errUnreachable {
					return code
				}
			}
			return errTLSFailure
		case security.ErrorCode("PREVIOUS_LOGS_MISSING"):
			return errPreviousLogsMissing
		case security.ErrCodeUnreachable:
			return errUnreachable
		}
	}

	var statusErr *apierrors.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Status().Code {
		case http.StatusUnauthorized:
			return errUnauthorized
		case http.StatusForbidden:
			return errForbidden
		case http.StatusNotFound:
			return errNotFound
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			return errTimeout
		case http.StatusConflict, http.StatusGone:
			return errChanged
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return errInvalidRequest
		}
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return errTimeout
	}

	if code := classifyTLSError(err); code != "" {
		return code
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return errDNS
	}

	if errors.Is(err, syscall.ECONNREFUSED) {
		return errRefused
	}
	if errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return errNoRoute
	}

	if hasNetworkError(err) {
		return errNetwork
	}

	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "deadline exceeded"), strings.Contains(msg, "timed out"), strings.Contains(msg, "timeout"):
		return errTimeout
	case strings.Contains(msg, "unauthorized"), strings.Contains(msg, "401"):
		return errUnauthorized
	case strings.Contains(msg, "forbidden"), strings.Contains(msg, "403"):
		return errForbidden
	case strings.Contains(msg, "not found"), strings.Contains(msg, "notfound"):
		return errNotFound
	default:
		return errUnreachable
	}
}

func classifyTLSError(err error) string {
	var certInvalidErr x509.CertificateInvalidError
	if errors.As(err, &certInvalidErr) {
		// Go's crypto/x509 reports both expired and not-yet-valid certificates as x509.Expired.
		if certInvalidErr.Reason == x509.Expired {
			return errTLSExpired
		}
		return errTLSFailure
	}

	var hostnameErr x509.HostnameError
	if errors.As(err, &hostnameErr) {
		return errTLSHostname
	}

	var unknownAuthErr x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthErr) {
		return errTLSUntrusted
	}

	var certVerifErr *tls.CertificateVerificationError
	var recordHeaderErr tls.RecordHeaderError
	var alertErr tls.AlertError
	var echErr *tls.ECHRejectionError
	var sysRootsErr x509.SystemRootsError
	var insecureAlgErr x509.InsecureAlgorithmError
	var constraintViolationErr x509.ConstraintViolationError
	var unhandledCritExtErr x509.UnhandledCriticalExtension
	if errors.As(err, &certVerifErr) ||
		errors.As(err, &recordHeaderErr) ||
		errors.As(err, &alertErr) ||
		errors.As(err, &echErr) ||
		errors.As(err, &sysRootsErr) ||
		errors.As(err, &insecureAlgErr) ||
		errors.As(err, &constraintViolationErr) ||
		errors.As(err, &unhandledCritExtErr) {
		return errTLSFailure
	}

	if errors.Is(err, http.ErrSchemeMismatch) {
		return errTLSFailure
	}

	return ""
}

func hasNetworkError(err error) bool {
	var opErr *net.OpError
	var addrErr *net.AddrError
	var unknownNetErr net.UnknownNetworkError
	var invalidAddrErr net.InvalidAddrError
	if errors.As(err, &opErr) ||
		errors.As(err, &addrErr) ||
		errors.As(err, &unknownNetErr) ||
		errors.As(err, &invalidAddrErr) {
		return true
	}
	if errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	// *url.Error implements net.Error even when wrapping non-network errors, so unwrap it first.
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil && urlErr.Err != err {
		return hasNetworkError(urlErr.Err)
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}
