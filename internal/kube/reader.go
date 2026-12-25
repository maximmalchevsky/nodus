package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"

	"nodus/internal/security"
)

// K8sClient wraps typed client-go clientset for read-only operations.
// It maintains separate clientsets for unary requests (with timeout) and streaming (without timeout).
type K8sClient struct {
	restConfig         *rest.Config
	unaryClientset     *kubernetes.Clientset
	streamingClientset *kubernetes.Clientset
	discovery          discoveryCache
}

func NewK8sClient(kubeconfigData []byte) (*K8sClient, error) {
	if len(kubeconfigData) == 0 {
		return nil, errors.New("empty kubeconfig data")
	}

	restConfig, err := clientcmd.RESTConfigFromKubeConfig(kubeconfigData)
	if err != nil {
		return nil, fmt.Errorf("build rest config: %w", err)
	}

	// Security assertion: forbid exec/auth-provider/tokenFile before creating transport
	if restConfig.ExecProvider != nil {
		return nil, errors.New("exec credential provider is forbidden")
	}
	if restConfig.AuthProvider != nil {
		return nil, errors.New("legacy auth-provider is forbidden")
	}
	if restConfig.BearerTokenFile != "" {
		return nil, errors.New("bearerTokenFile is forbidden")
	}

	// Unary config has 20s timeout
	unaryConfig := rest.CopyConfig(restConfig)
	unaryConfig.Timeout = 20 * time.Second
	unaryClientset, err := kubernetes.NewForConfig(unaryConfig)
	if err != nil {
		return nil, fmt.Errorf("create unary kubernetes clientset: %w", err)
	}

	// Streaming config has NO client-side timeout so healthy long-lived watch and follow logs don't disconnect every 20s.
	// Lifetime is governed exclusively by context.Context.
	streamingConfig := rest.CopyConfig(restConfig)
	streamingConfig.Timeout = 0
	streamingClientset, err := kubernetes.NewForConfig(streamingConfig)
	if err != nil {
		return nil, fmt.Errorf("create streaming kubernetes clientset: %w", err)
	}

	return &K8sClient{
		restConfig:         restConfig,
		unaryClientset:     unaryClientset,
		streamingClientset: streamingClientset,
	}, nil
}

// RESTConfig returns the underlying *rest.Config.
func (c *K8sClient) RESTConfig() *rest.Config {
	return c.restConfig
}

// Clientset returns the unary typed Kubernetes Clientset.
func (c *K8sClient) Clientset() *kubernetes.Clientset {
	return c.unaryClientset
}

// CheckStatus verifies cluster reachability and returns status string: connected, unreachable, tls-error, unauthorized.
func (c *K8sClient) CheckStatus(ctx context.Context) (string, string) {
	checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	// Try reading /version with timeout context
	raw, err := c.unaryClientset.Discovery().RESTClient().Get().AbsPath("/version").Do(checkCtx).Raw()
	if err == nil {
		var version struct {
			GitVersion string `json:"gitVersion"`
		}
		if json.Unmarshal(raw, &version) == nil && len(version.GitVersion) <= 96 {
			return "connected", version.GitVersion
		}
		return "connected", ""
	}

	msg := err.Error()
	if strings.Contains(msg, "x509") || strings.Contains(msg, "certificate") || strings.Contains(msg, "tls") {
		return "tls-error", ""
	}
	if strings.Contains(msg, "Unauthorized") || strings.Contains(msg, "401") {
		return "unauthorized", ""
	}
	if strings.Contains(msg, "Forbidden") || strings.Contains(msg, "403") {
		// Cluster is connected and responding, but version endpoint might be restricted
		return "connected", ""
	}
	return "unreachable", ""
}

// ListResources fetches standard Kubernetes resources across the 17 canonical types.
func (c *K8sClient) ListResources(ctx context.Context, resource, namespace, continueToken string, limit int64) (items []any, resourceVersion, nextContinue string, err error) {
	desc, ok := LookupDescriptor(resource)
	if !ok {
		return nil, "", "", fmt.Errorf("unsupported resource type %q", resource)
	}

	if err := ValidateScope(desc, namespace, false); err != nil {
		return nil, "", "", err
	}

	opts := metav1.ListOptions{
		Continue: continueToken,
		Limit:    limit,
	}

	// For namespaced resources, clean ns: * or _all or empty means all namespaces
	ns := namespace
	if desc.Namespaced {
		if ns == "*" || ns == "_all" || ns == "" {
			ns = ""
		}
	}

	switch desc.Key {
	// Core v1 - Cluster scoped
	case "nodes":
		list, err := c.unaryClientset.CoreV1().Nodes().List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "namespaces":
		list, err := c.unaryClientset.CoreV1().Namespaces().List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "persistentvolumes":
		list, err := c.unaryClientset.CoreV1().PersistentVolumes().List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	// Core v1 - Namespaced
	case "pods":
		list, err := c.unaryClientset.CoreV1().Pods(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "events":
		list, err := c.unaryClientset.CoreV1().Events(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "services":
		list, err := c.unaryClientset.CoreV1().Services(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "configmaps":
		list, err := c.unaryClientset.CoreV1().ConfigMaps(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "secrets":
		list, err := c.unaryClientset.CoreV1().Secrets(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			// ProjectSecret removes data/stringData, annotations, and managedFields
			items[i] = ProjectSecret(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "persistentvolumeclaims":
		list, err := c.unaryClientset.CoreV1().PersistentVolumeClaims(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	// Apps v1 - Namespaced
	case "deployments":
		list, err := c.unaryClientset.AppsV1().Deployments(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "replicasets":
		list, err := c.unaryClientset.AppsV1().ReplicaSets(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "statefulsets":
		list, err := c.unaryClientset.AppsV1().StatefulSets(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "daemonsets":
		list, err := c.unaryClientset.AppsV1().DaemonSets(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	// Batch v1 - Namespaced
	case "jobs":
		list, err := c.unaryClientset.BatchV1().Jobs(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "cronjobs":
		list, err := c.unaryClientset.BatchV1().CronJobs(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	// Networking v1 - Namespaced
	case "ingresses":
		list, err := c.unaryClientset.NetworkingV1().Ingresses(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	case "networkpolicies":
		list, err := c.unaryClientset.NetworkingV1().NetworkPolicies(ns).List(ctx, opts)
		if err != nil {
			return nil, "", "", err
		}
		items = make([]any, len(list.Items))
		for i := range list.Items {
			items[i] = NormalizeObject(&list.Items[i])
		}
		return items, list.ResourceVersion, list.Continue, nil

	default:
		return nil, "", "", fmt.Errorf("unsupported resource type %q", resource)
	}
}

// GetRawResource returns the raw typed runtime.Object without projection.
// Useful internally (e.g. GetPod for log UID check or RawSecret for reveal).
func (c *K8sClient) GetRawResource(ctx context.Context, resource, namespace, name string) (any, error) {
	desc, ok := LookupDescriptor(resource)
	if !ok {
		return nil, fmt.Errorf("unsupported resource type %q", resource)
	}

	if err := ValidateScope(desc, namespace, true); err != nil {
		return nil, err
	}

	opts := metav1.GetOptions{}

	switch desc.Key {
	// Core v1 - Cluster scoped
	case "nodes":
		n, err := c.unaryClientset.CoreV1().Nodes().Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		n.APIVersion = "v1"
		n.Kind = "Node"
		return n, nil

	case "namespaces":
		ns, err := c.unaryClientset.CoreV1().Namespaces().Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		ns.APIVersion = "v1"
		ns.Kind = "Namespace"
		return ns, nil

	case "persistentvolumes":
		pv, err := c.unaryClientset.CoreV1().PersistentVolumes().Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		pv.APIVersion = "v1"
		pv.Kind = "PersistentVolume"
		return pv, nil

	// Core v1 - Namespaced
	case "pods":
		p, err := c.unaryClientset.CoreV1().Pods(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		p.APIVersion = "v1"
		p.Kind = "Pod"
		return p, nil

	case "events":
		ev, err := c.unaryClientset.CoreV1().Events(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		ev.APIVersion = "v1"
		ev.Kind = "Event"
		return ev, nil

	case "services":
		svc, err := c.unaryClientset.CoreV1().Services(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		svc.APIVersion = "v1"
		svc.Kind = "Service"
		return svc, nil

	case "configmaps":
		cm, err := c.unaryClientset.CoreV1().ConfigMaps(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		cm.APIVersion = "v1"
		cm.Kind = "ConfigMap"
		return cm, nil

	case "secrets":
		sec, err := c.unaryClientset.CoreV1().Secrets(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		sec.APIVersion = "v1"
		sec.Kind = "Secret"
		return sec, nil

	case "persistentvolumeclaims":
		pvc, err := c.unaryClientset.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		pvc.APIVersion = "v1"
		pvc.Kind = "PersistentVolumeClaim"
		return pvc, nil

	// Apps v1 - Namespaced
	case "deployments":
		deploy, err := c.unaryClientset.AppsV1().Deployments(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		deploy.APIVersion = "apps/v1"
		deploy.Kind = "Deployment"
		return deploy, nil

	case "replicasets":
		rs, err := c.unaryClientset.AppsV1().ReplicaSets(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		rs.APIVersion = "apps/v1"
		rs.Kind = "ReplicaSet"
		return rs, nil

	case "statefulsets":
		ss, err := c.unaryClientset.AppsV1().StatefulSets(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		ss.APIVersion = "apps/v1"
		ss.Kind = "StatefulSet"
		return ss, nil

	case "daemonsets":
		ds, err := c.unaryClientset.AppsV1().DaemonSets(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		ds.APIVersion = "apps/v1"
		ds.Kind = "DaemonSet"
		return ds, nil

	// Batch v1 - Namespaced
	case "jobs":
		job, err := c.unaryClientset.BatchV1().Jobs(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		job.APIVersion = "batch/v1"
		job.Kind = "Job"
		return job, nil

	case "cronjobs":
		cj, err := c.unaryClientset.BatchV1().CronJobs(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		cj.APIVersion = "batch/v1"
		cj.Kind = "CronJob"
		return cj, nil

	// Networking v1 - Namespaced
	case "ingresses":
		ing, err := c.unaryClientset.NetworkingV1().Ingresses(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		ing.APIVersion = "networking.k8s.io/v1"
		ing.Kind = "Ingress"
		return ing, nil

	case "networkpolicies":
		np, err := c.unaryClientset.NetworkingV1().NetworkPolicies(namespace).Get(ctx, name, opts)
		if err != nil {
			return nil, err
		}
		np.APIVersion = "networking.k8s.io/v1"
		np.Kind = "NetworkPolicy"
		return np, nil

	default:
		return nil, fmt.Errorf("unsupported resource type %q", resource)
	}
}

// GetResource fetches a single public resource by name and namespace.
// For Secret, it returns the safe SecretPublicView projection.
func (c *K8sClient) GetResource(ctx context.Context, resource, namespace, name string) (any, error) {
	raw, err := c.GetRawResource(ctx, resource, namespace, name)
	if err != nil {
		return nil, err
	}

	switch o := raw.(type) {
	case *corev1.Secret:
		return ProjectSecret(o), nil
	case runtime.Object:
		return NormalizeObject(o), nil
	default:
		return raw, nil
	}
}

// GetPod returns the typed *corev1.Pod for callers that require pod properties (like UID for logs).
func (c *K8sClient) GetPod(ctx context.Context, namespace, name string) (*corev1.Pod, error) {
	raw, err := c.GetRawResource(ctx, "pods", namespace, name)
	if err != nil {
		return nil, err
	}
	pod, ok := raw.(*corev1.Pod)
	if !ok {
		return nil, fmt.Errorf("expected *corev1.Pod, got %T", raw)
	}
	return pod, nil
}

// GetRawSecret returns unredacted *corev1.Secret for the private reveal endpoint ONLY.
func (c *K8sClient) GetRawSecret(ctx context.Context, namespace, name string) (*corev1.Secret, error) {
	raw, err := c.GetRawResource(ctx, "secrets", namespace, name)
	if err != nil {
		return nil, err
	}
	sec, ok := raw.(*corev1.Secret)
	if !ok {
		return nil, fmt.Errorf("expected *corev1.Secret, got %T", raw)
	}
	return sec, nil
}

// GetResourceYAML returns the clean YAML representation of the resource.
// For Secret, it generates a sanitized, safe YAML manifest with comments.
func (c *K8sClient) GetResourceYAML(ctx context.Context, resource, namespace, name string) ([]byte, error) {
	desc, ok := LookupDescriptor(resource)
	if !ok {
		return nil, fmt.Errorf("unsupported resource type %q", resource)
	}

	if desc.Key == "secrets" {
		// Strict contract for Secret YAML:
		// Comments about redacted/incomplete, standard safe fields, no data/stringData,
		// keys only in comments. No dataKeys or redacted fields serialized.
		rawSec, err := c.GetRawSecret(ctx, namespace, name)
		if err != nil {
			return nil, err
		}

		view := ProjectSecret(rawSec)

		// Create standard minimal Secret object for YAML serialization
		yamlSafeSec := &corev1.Secret{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "v1",
				Kind:       "Secret",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:              view.Metadata.Name,
				Namespace:         view.Metadata.Namespace,
				UID:               rawSec.UID,
				ResourceVersion:   view.Metadata.ResourceVersion,
				CreationTimestamp: rawSec.CreationTimestamp,
				DeletionTimestamp: rawSec.DeletionTimestamp,
				Generation:        view.Metadata.Generation,
				Labels:            view.Metadata.Labels,
				OwnerReferences:   view.Metadata.OwnerReferences,
			},
			Type:      view.Type,
			Immutable: view.Immutable,
		}

		yamlBytes, err := yaml.Marshal(yamlSafeSec)
		if err != nil {
			return nil, err
		}

		// Prepend cautionary header and key comments
		var sb strings.Builder
		sb.WriteString("# Sanitized Secret manifest (read-only view)\n")
		sb.WriteString("# Secret data and stringData are redacted by Nodus for security.\n")
		if len(view.DataKeys) > 0 {
			sb.WriteString("# Keys present in secret:\n")
			for _, k := range view.DataKeys {
				sb.WriteString(fmt.Sprintf("#   - %s\n", k))
			}
		} else {
			sb.WriteString("# No data keys present in secret.\n")
		}
		sb.WriteString("---\n")
		sb.Write(yamlBytes)

		return []byte(sb.String()), nil
	}

	item, err := c.GetResource(ctx, resource, namespace, name)
	if err != nil {
		return nil, err
	}
	return yaml.Marshal(item)
}

// WatchResources initiates a Kubernetes watch stream using streamingClientset (no body timeout).
func (c *K8sClient) WatchResources(ctx context.Context, resource, namespace, resourceVersion string) (watch.Interface, error) {
	desc, ok := LookupDescriptor(resource)
	if !ok {
		return nil, fmt.Errorf("unsupported watch resource %q", resource)
	}

	if err := ValidateScope(desc, namespace, false); err != nil {
		return nil, err
	}

	opts := metav1.ListOptions{
		ResourceVersion: resourceVersion,
	}

	ns := namespace
	if desc.Namespaced {
		if ns == "*" || ns == "_all" || ns == "" {
			ns = ""
		}
	}

	switch desc.Key {
	// Core v1 - Cluster scoped
	case "nodes":
		return c.streamingClientset.CoreV1().Nodes().Watch(ctx, opts)
	case "namespaces":
		return c.streamingClientset.CoreV1().Namespaces().Watch(ctx, opts)
	case "persistentvolumes":
		return c.streamingClientset.CoreV1().PersistentVolumes().Watch(ctx, opts)

	// Core v1 - Namespaced
	case "pods":
		return c.streamingClientset.CoreV1().Pods(ns).Watch(ctx, opts)
	case "events":
		return c.streamingClientset.CoreV1().Events(ns).Watch(ctx, opts)
	case "services":
		return c.streamingClientset.CoreV1().Services(ns).Watch(ctx, opts)
	case "configmaps":
		return c.streamingClientset.CoreV1().ConfigMaps(ns).Watch(ctx, opts)
	case "secrets":
		return c.streamingClientset.CoreV1().Secrets(ns).Watch(ctx, opts)
	case "persistentvolumeclaims":
		return c.streamingClientset.CoreV1().PersistentVolumeClaims(ns).Watch(ctx, opts)

	// Apps v1 - Namespaced
	case "deployments":
		return c.streamingClientset.AppsV1().Deployments(ns).Watch(ctx, opts)
	case "replicasets":
		return c.streamingClientset.AppsV1().ReplicaSets(ns).Watch(ctx, opts)
	case "statefulsets":
		return c.streamingClientset.AppsV1().StatefulSets(ns).Watch(ctx, opts)
	case "daemonsets":
		return c.streamingClientset.AppsV1().DaemonSets(ns).Watch(ctx, opts)

	// Batch v1 - Namespaced
	case "jobs":
		return c.streamingClientset.BatchV1().Jobs(ns).Watch(ctx, opts)
	case "cronjobs":
		return c.streamingClientset.BatchV1().CronJobs(ns).Watch(ctx, opts)

	// Networking v1 - Namespaced
	case "ingresses":
		return c.streamingClientset.NetworkingV1().Ingresses(ns).Watch(ctx, opts)
	case "networkpolicies":
		return c.streamingClientset.NetworkingV1().NetworkPolicies(ns).Watch(ctx, opts)

	default:
		return nil, fmt.Errorf("unsupported watch resource %q", resource)
	}
}

// GetPodLogsStream opens a log stream using streamingClientset.
// When tailLines == 0, a pointer to 0 is explicitly passed so all history is NOT returned.
func (c *K8sClient) GetPodLogsStream(ctx context.Context, namespace, podName, container string, follow bool, tailLines int64, timestamps bool) (io.ReadCloser, error) {
	// First verify Pod and container exist using unary clientset
	pod, err := c.GetPod(ctx, namespace, podName)
	if err != nil {
		return nil, fmt.Errorf("get pod %s/%s: %w", namespace, podName, err)
	}

	// Verify container is in pod spec or init containers
	foundContainer := false
	for _, ct := range pod.Spec.Containers {
		if ct.Name == container {
			foundContainer = true
			break
		}
	}
	if !foundContainer {
		for _, ct := range pod.Spec.InitContainers {
			if ct.Name == container {
				foundContainer = true
				break
			}
		}
	}
	if !foundContainer && container != "" {
		return nil, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, fmt.Sprintf("container %q not found in pod %s/%s", container, namespace, podName))
	}

	// Check the selected regular/init container, not the Pod phase alone.
	// An init container can already be running or terminated while the Pod is Pending.
	selectedName := container
	if selectedName == "" && len(pod.Spec.Containers) == 1 {
		selectedName = pod.Spec.Containers[0].Name
	}
	started := false
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses} {
		for _, cs := range statuses {
			if cs.Name != selectedName {
				continue
			}
			if cs.State.Waiting != nil {
				return nil, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, fmt.Sprintf("container %q is waiting and not currently running", selectedName))
			}
			started = cs.State.Running != nil || cs.State.Terminated != nil
		}
	}
	if pod.Status.Phase == corev1.PodPending && !started {
		return nil, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, fmt.Sprintf("container %q is in Pending state and not yet running", container))
	}

	var tail *int64
	if tailLines >= 0 {
		tVal := tailLines
		if tVal > 2000 {
			tVal = 2000 // bounded tail
		}
		tail = &tVal
	}

	req := c.streamingClientset.CoreV1().Pods(namespace).GetLogs(podName, &corev1.PodLogOptions{
		Container:  container,
		Follow:     follow,
		TailLines:  tail,
		Timestamps: timestamps,
	})

	return req.Stream(ctx)
}
