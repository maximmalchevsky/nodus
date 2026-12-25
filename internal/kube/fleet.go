package kube

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
)

type FleetSource string

const (
	FleetSourceOK          FleetSource = "ok"
	FleetSourceForbidden   FleetSource = "forbidden"
	FleetSourceUnavailable FleetSource = "unavailable"
	FleetSourceLimit       FleetSource = "limit"
)

const (
	fleetMaxPages            = 100
	fleetMaxDeploymentFields = 512
	fleetMaxImageLen         = 512
)

var (
	fleetPageLimit      int64 = 500
	fleetMaxNodes             = 2000
	fleetMaxPods              = 5000
	fleetMaxDeployments       = 2000
	fleetMaxServices          = 2000
	fleetNow                  = time.Now
	errFleetLimit             = errors.New("fleet source limit exceeded")
)

type FleetSources struct {
	Nodes       FleetSource `json:"nodes"`
	Pods        FleetSource `json:"pods"`
	Deployments FleetSource `json:"deployments"`
	Services    FleetSource `json:"services"`
}

type FleetItem struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Status    string `json:"status"`
}

type FleetSnapshot struct {
	AsOf    int64        `json:"asOf"`
	Sources FleetSources `json:"sources"`
	Items   []FleetItem  `json:"items"`
}

type FleetDeployment struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Fields    map[string]string `json:"fields"`
}

func classifyFleetSourceErr(err error) (FleetSource, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || apierrors.IsUnauthorized(err) {
		return "", err
	}
	if errors.Is(err, errFleetLimit) {
		return FleetSourceLimit, nil
	}
	if apierrors.IsForbidden(err) {
		return FleetSourceForbidden, nil
	}
	return FleetSourceUnavailable, nil
}

func fleetNodeStatus(node *corev1.Node) string {
	for _, cond := range node.Status.Conditions {
		if cond.Type == corev1.NodeReady {
			switch cond.Status {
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

func fleetPodStatus(pod *corev1.Pod) string {
	if pod.Status.Phase == "" {
		return "Unknown"
	}
	return string(pod.Status.Phase)
}

func fleetDeploymentReplicas(d *appsv1.Deployment) int32 {
	if d.Spec.Replicas == nil {
		return 1
	}
	return *d.Spec.Replicas
}

func fleetDeploymentStatus(d *appsv1.Deployment) string {
	return fmt.Sprintf("%d/%d", d.Status.AvailableReplicas, fleetDeploymentReplicas(d))
}

func fleetServiceStatus(s *corev1.Service) string {
	if s.Spec.Type == "" {
		return string(corev1.ServiceTypeClusterIP)
	}
	return string(s.Spec.Type)
}

type fleetSourceAdapter[T any] struct {
	maxItems int
	fetch    func(ctx context.Context, opts metav1.ListOptions) ([]T, string, error)
	project  func(item *T) (string, FleetItem, bool)
}

func listFleetSource[T any](ctx context.Context, adapter fleetSourceAdapter[T]) ([]FleetItem, FleetSource, error) {
	items := make([]FleetItem, 0)
	seen := make(map[string]struct{})
	seenContinue := make(map[string]struct{})
	cont := ""
	for page := 0; page < fleetMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		raw, nextContinue, err := adapter.fetch(ctx, metav1.ListOptions{
			Limit:    fleetPageLimit,
			Continue: cont,
		})
		if err != nil {
			src, propErr := classifyFleetSourceErr(err)
			return nil, src, propErr
		}
		if len(items)+len(raw) > adapter.maxItems {
			return nil, FleetSourceLimit, nil
		}
		for i := range raw {
			key, item, ok := adapter.project(&raw[i])
			if !ok {
				return nil, FleetSourceUnavailable, nil
			}
			if _, dup := seen[key]; dup {
				return nil, FleetSourceUnavailable, nil
			}
			seen[key] = struct{}{}
			items = append(items, item)
		}
		if nextContinue == "" {
			return items, FleetSourceOK, nil
		}
		if _, dup := seenContinue[nextContinue]; dup {
			return nil, FleetSourceUnavailable, nil
		}
		seenContinue[nextContinue] = struct{}{}
		cont = nextContinue
	}
	return nil, FleetSourceLimit, nil
}

func (c *K8sClient) listFleetNodes(ctx context.Context) ([]FleetItem, FleetSource, error) {
	return listFleetSource(ctx, fleetSourceAdapter[corev1.Node]{
		maxItems: fleetMaxNodes,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Node, string, error) {
			list, err := c.unaryClientset.CoreV1().Nodes().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		project: func(node *corev1.Node) (string, FleetItem, bool) {
			if node.Name == "" {
				return "", FleetItem{}, false
			}
			return node.Name, FleetItem{
				Kind:      "nodes",
				Namespace: "",
				Name:      node.Name,
				Status:    fleetNodeStatus(node),
			}, true
		},
	})
}

func (c *K8sClient) listFleetPods(ctx context.Context) ([]FleetItem, FleetSource, error) {
	return listFleetSource(ctx, fleetSourceAdapter[corev1.Pod]{
		maxItems: fleetMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.unaryClientset.CoreV1().Pods(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		project: func(pod *corev1.Pod) (string, FleetItem, bool) {
			if pod.Namespace == "" || pod.Name == "" {
				return "", FleetItem{}, false
			}
			return pod.Namespace + "/" + pod.Name, FleetItem{
				Kind:      "pods",
				Namespace: pod.Namespace,
				Name:      pod.Name,
				Status:    fleetPodStatus(pod),
			}, true
		},
	})
}

func (c *K8sClient) listFleetDeployments(ctx context.Context) ([]FleetItem, FleetSource, error) {
	return listFleetSource(ctx, fleetSourceAdapter[appsv1.Deployment]{
		maxItems: fleetMaxDeployments,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			list, err := c.unaryClientset.AppsV1().Deployments(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		project: func(dep *appsv1.Deployment) (string, FleetItem, bool) {
			if dep.Namespace == "" || dep.Name == "" {
				return "", FleetItem{}, false
			}
			return dep.Namespace + "/" + dep.Name, FleetItem{
				Kind:      "deployments",
				Namespace: dep.Namespace,
				Name:      dep.Name,
				Status:    fleetDeploymentStatus(dep),
			}, true
		},
	})
}

func (c *K8sClient) listFleetServices(ctx context.Context) ([]FleetItem, FleetSource, error) {
	return listFleetSource(ctx, fleetSourceAdapter[corev1.Service]{
		maxItems: fleetMaxServices,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Service, string, error) {
			list, err := c.unaryClientset.CoreV1().Services(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		project: func(svc *corev1.Service) (string, FleetItem, bool) {
			if svc.Namespace == "" || svc.Name == "" {
				return "", FleetItem{}, false
			}
			return svc.Namespace + "/" + svc.Name, FleetItem{
				Kind:      "services",
				Namespace: svc.Namespace,
				Name:      svc.Name,
				Status:    fleetServiceStatus(svc),
			}, true
		},
	})
}

// GetFleetSnapshot lists Nodes, Pods, Deployments, and Services for one cluster
// using bounded typed pagination and minimal non-sensitive status summaries only.
func (c *K8sClient) GetFleetSnapshot(ctx context.Context) (FleetSnapshot, error) {
	var sources FleetSources
	items := make([]FleetItem, 0)

	nodes, nSrc, err := c.listFleetNodes(ctx)
	if err != nil {
		return FleetSnapshot{}, err
	}
	sources.Nodes = nSrc
	if nSrc == FleetSourceOK {
		items = append(items, nodes...)
	}

	pods, pSrc, err := c.listFleetPods(ctx)
	if err != nil {
		return FleetSnapshot{}, err
	}
	sources.Pods = pSrc
	if pSrc == FleetSourceOK {
		items = append(items, pods...)
	}

	deps, dSrc, err := c.listFleetDeployments(ctx)
	if err != nil {
		return FleetSnapshot{}, err
	}
	sources.Deployments = dSrc
	if dSrc == FleetSourceOK {
		items = append(items, deps...)
	}

	svcs, sSrc, err := c.listFleetServices(ctx)
	if err != nil {
		return FleetSnapshot{}, err
	}
	sources.Services = sSrc
	if sSrc == FleetSourceOK {
		items = append(items, svcs...)
	}

	slices.SortFunc(items, func(a, b FleetItem) int {
		if cmp := strings.Compare(a.Kind, b.Kind); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Namespace, b.Namespace); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	return FleetSnapshot{
		AsOf:    fleetNow().UTC().UnixMilli(),
		Sources: sources,
		Items:   items,
	}, nil
}

func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

func sanitizeFleetImage(raw string) string {
	if raw == "" || len(raw) > fleetMaxImageLen || !utf8.ValidString(raw) || strings.Contains(raw, "://") || strings.ContainsAny(raw, "?#\\") {
		return "<redacted>"
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f {
			return "<redacted>"
		}
	}
	if _, after, hasAt := strings.Cut(raw, "@"); hasAt {
		switch {
		case strings.HasPrefix(after, "sha256:") && isLowerHex(strings.TrimPrefix(after, "sha256:")):
			return raw
		case strings.HasPrefix(after, "sha512:") && isLowerHex(strings.TrimPrefix(after, "sha512:")):
			return raw
		default:
			return "<redacted>"
		}
	}
	return raw
}

func setFleetField(fields map[string]string, key, value string) error {
	if _, exists := fields[key]; !exists && len(fields) >= fleetMaxDeploymentFields {
		return errFleetLimit
	}
	fields[key] = value
	return nil
}

func formatFleetPorts(ports []corev1.ContainerPort) string {
	if len(ports) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		if p.ContainerPort < 1 || p.ContainerPort > 65535 {
			continue
		}
		proto := string(corev1.ProtocolTCP)
		if p.Protocol == corev1.ProtocolUDP || p.Protocol == corev1.ProtocolSCTP || p.Protocol == corev1.ProtocolTCP {
			proto = string(p.Protocol)
		}
		entry := strconv.Itoa(int(p.ContainerPort)) + "/" + proto
		if p.Name != "" && len(validation.IsValidPortName(p.Name)) == 0 {
			entry = p.Name + ":" + entry
		}
		parts = append(parts, entry)
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}

func addFleetResourceList(fields map[string]string, prefix string, list corev1.ResourceList) error {
	if len(list) == 0 {
		return nil
	}
	keys := make([]string, 0, len(list))
	for k := range list {
		name := string(k)
		if len(validation.IsQualifiedName(name)) == 0 {
			keys = append(keys, name)
		}
	}
	slices.Sort(keys)
	for _, name := range keys {
		q := list[corev1.ResourceName(name)]
		if err := setFleetField(fields, prefix+"."+name, q.String()); err != nil {
			return err
		}
	}
	return nil
}

func formatProbePort(port intstr.IntOrString) string {
	if port.Type == intstr.Int {
		if port.IntVal >= 1 && port.IntVal <= 65535 {
			return strconv.Itoa(int(port.IntVal))
		}
		return ""
	}
	if port.StrVal != "" && len(validation.IsValidPortName(port.StrVal)) == 0 {
		return port.StrVal
	}
	return ""
}

func addFleetProbe(fields map[string]string, prefix string, probe *corev1.Probe) error {
	if probe == nil {
		return nil
	}
	handler := "unknown"
	port := ""
	switch {
	case probe.HTTPGet != nil:
		handler = "httpGet"
		port = formatProbePort(probe.HTTPGet.Port)
	case probe.TCPSocket != nil:
		handler = "tcpSocket"
		port = formatProbePort(probe.TCPSocket.Port)
	case probe.GRPC != nil:
		handler = "grpc"
		if probe.GRPC.Port >= 1 && probe.GRPC.Port <= 65535 {
			port = strconv.Itoa(int(probe.GRPC.Port))
		}
	case probe.Exec != nil:
		handler = "exec"
	}
	if err := setFleetField(fields, prefix+".handler", handler); err != nil {
		return err
	}
	if port != "" {
		if err := setFleetField(fields, prefix+".port", port); err != nil {
			return err
		}
	}
	if probe.InitialDelaySeconds > 0 {
		if err := setFleetField(fields, prefix+".initialDelaySeconds", strconv.Itoa(int(probe.InitialDelaySeconds))); err != nil {
			return err
		}
	}
	if probe.TimeoutSeconds > 0 {
		if err := setFleetField(fields, prefix+".timeoutSeconds", strconv.Itoa(int(probe.TimeoutSeconds))); err != nil {
			return err
		}
	}
	if probe.PeriodSeconds > 0 {
		if err := setFleetField(fields, prefix+".periodSeconds", strconv.Itoa(int(probe.PeriodSeconds))); err != nil {
			return err
		}
	}
	if probe.SuccessThreshold > 0 {
		if err := setFleetField(fields, prefix+".successThreshold", strconv.Itoa(int(probe.SuccessThreshold))); err != nil {
			return err
		}
	}
	if probe.FailureThreshold > 0 {
		if err := setFleetField(fields, prefix+".failureThreshold", strconv.Itoa(int(probe.FailureThreshold))); err != nil {
			return err
		}
	}
	if probe.TerminationGracePeriodSeconds != nil && *probe.TerminationGracePeriodSeconds >= 0 {
		if err := setFleetField(fields, prefix+".terminationGracePeriodSeconds", strconv.FormatInt(*probe.TerminationGracePeriodSeconds, 10)); err != nil {
			return err
		}
	}
	return nil
}

func addFleetContainers(fields map[string]string, group string, containers []corev1.Container) error {
	seen := make(map[string]struct{}, len(containers))
	for i := range containers {
		ctr := &containers[i]
		if len(validation.IsDNS1123Label(ctr.Name)) != 0 {
			return telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Deployment contains an invalid container name")
		}
		if _, dup := seen[ctr.Name]; dup {
			return telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Deployment contains duplicate container names")
		}
		seen[ctr.Name] = struct{}{}
		prefix := group + "." + ctr.Name
		if err := setFleetField(fields, prefix+".image", sanitizeFleetImage(ctr.Image)); err != nil {
			return err
		}
		if ports := formatFleetPorts(ctr.Ports); ports != "" {
			if err := setFleetField(fields, prefix+".ports", ports); err != nil {
				return err
			}
		}
		if err := addFleetResourceList(fields, prefix+".requests", ctr.Resources.Requests); err != nil {
			return err
		}
		if err := addFleetResourceList(fields, prefix+".limits", ctr.Resources.Limits); err != nil {
			return err
		}
		if err := addFleetProbe(fields, prefix+".probes.liveness", ctr.LivenessProbe); err != nil {
			return err
		}
		if err := addFleetProbe(fields, prefix+".probes.readiness", ctr.ReadinessProbe); err != nil {
			return err
		}
		if err := addFleetProbe(fields, prefix+".probes.startup", ctr.StartupProbe); err != nil {
			return err
		}
	}
	return nil
}

func projectFleetDeployment(dep *appsv1.Deployment) (FleetDeployment, error) {
	fields := make(map[string]string)
	if err := setFleetField(fields, "replicas", strconv.Itoa(int(fleetDeploymentReplicas(dep)))); err != nil {
		return FleetDeployment{}, err
	}
	strategy := string(appsv1.RollingUpdateDeploymentStrategyType)
	if dep.Spec.Strategy.Type != "" {
		strategy = string(dep.Spec.Strategy.Type)
	}
	if err := setFleetField(fields, "strategy", strategy); err != nil {
		return FleetDeployment{}, err
	}
	if ru := dep.Spec.Strategy.RollingUpdate; ru != nil {
		if ru.MaxUnavailable != nil {
			if err := setFleetField(fields, "strategy.maxUnavailable", ru.MaxUnavailable.String()); err != nil {
				return FleetDeployment{}, err
			}
		}
		if ru.MaxSurge != nil {
			if err := setFleetField(fields, "strategy.maxSurge", ru.MaxSurge.String()); err != nil {
				return FleetDeployment{}, err
			}
		}
	}
	if err := addFleetContainers(fields, "containers", dep.Spec.Template.Spec.Containers); err != nil {
		return FleetDeployment{}, err
	}
	if err := addFleetContainers(fields, "initContainers", dep.Spec.Template.Spec.InitContainers); err != nil {
		return FleetDeployment{}, err
	}
	return FleetDeployment{
		Namespace: dep.Namespace,
		Name:      dep.Name,
		Fields:    fields,
	}, nil
}

// GetFleetDeployment fetches a single Deployment by validated namespace/name and
// projects only an allowlist of non-sensitive configuration fields for comparison.
func (c *K8sClient) GetFleetDeployment(ctx context.Context, namespace, name string) (FleetDeployment, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return FleetDeployment{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "Invalid deployment namespace or name")
	}
	dep, err := c.unaryClientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return FleetDeployment{}, err
	}
	if dep.Name != name || (dep.Namespace != "" && dep.Namespace != namespace) {
		return FleetDeployment{}, telemetryError(http.StatusBadGateway, "INVALID_UPSTREAM_RESPONSE", "Deployment identity does not match request")
	}
	dep.Namespace = namespace
	out, err := projectFleetDeployment(dep)
	if errors.Is(err, errFleetLimit) {
		return FleetDeployment{}, telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Deployment projection exceeds the field limit")
	}
	return out, err
}
