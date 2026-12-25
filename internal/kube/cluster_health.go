package kube

import (
	"context"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type HealthResource string

const (
	HealthResourceNodes        HealthResource = "nodes"
	HealthResourcePods         HealthResource = "pods"
	HealthResourceDeployments  HealthResource = "deployments"
	HealthResourceStatefulSets HealthResource = "statefulsets"
	HealthResourceJobs         HealthResource = "jobs"
	HealthResourcePVCs         HealthResource = "persistentvolumeclaims"
)

const (
	healthPendingGrace   = 2 * time.Minute
	healthNotReadyGrace  = 2 * time.Minute
	healthMaxOutputBytes = 4 << 20 // 4 MiB hard cap on projected output
)

var (
	healthMaxNodes        = 2000
	healthMaxPods         = 5000
	healthMaxDeployments  = 2000
	healthMaxStatefulSets = 2000
	healthMaxJobs         = 2000
	healthMaxPVCs         = 5000
	healthMaxIssues       = 1000
	healthMaxRestarts     = 5000
	healthNow             = time.Now
)

type HealthSources struct {
	Nodes                  IncidentSource `json:"nodes"`
	Pods                   IncidentSource `json:"pods"`
	Deployments            IncidentSource `json:"deployments"`
	StatefulSets           IncidentSource `json:"statefulsets"`
	Jobs                   IncidentSource `json:"jobs"`
	PersistentVolumeClaims IncidentSource `json:"persistentvolumeclaims"`
}

type HealthIssue struct {
	Resource  HealthResource `json:"resource"`
	Namespace string         `json:"namespace"`
	Name      string         `json:"name"`
	UID       string         `json:"uid"`
	Reason    string         `json:"reason"`
	Severity  string         `json:"severity"` // "critical" | "warning"
}

type HealthRestart struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
	Count     int64  `json:"count"`
}

type HealthSummary struct {
	AsOf     int64           `json:"asOf"`
	Sources  HealthSources   `json:"sources"`
	Issues   []HealthIssue   `json:"issues"`
	Restarts []HealthRestart `json:"restarts"`
}

func (s *HealthSources) setSource(res HealthResource, status IncidentSource) {
	switch res {
	case HealthResourceNodes:
		s.Nodes = status
	case HealthResourcePods:
		s.Pods = status
	case HealthResourceDeployments:
		s.Deployments = status
	case HealthResourceStatefulSets:
		s.StatefulSets = status
	case HealthResourceJobs:
		s.Jobs = status
	case HealthResourcePVCs:
		s.PersistentVolumeClaims = status
	}
}

func healthSeverityRank(sev string) int {
	if sev == "critical" {
		return 0
	}
	return 1
}

func healthResourceRank(res HealthResource) int {
	switch res {
	case HealthResourceNodes:
		return 0
	case HealthResourceDeployments:
		return 1
	case HealthResourceStatefulSets:
		return 2
	case HealthResourceJobs:
		return 3
	case HealthResourcePods:
		return 4
	case HealthResourcePVCs:
		return 5
	default:
		return 6
	}
}

func isWithinGrace(now time.Time, ts metav1.Time, grace time.Duration) bool {
	if ts.IsZero() {
		return false
	}
	return now.Sub(ts.Time) < grace
}

func isPodRecentlyCreatedOrTransitioned(now time.Time, created metav1.Time, transitioned metav1.Time, grace time.Duration) bool {
	if !transitioned.IsZero() {
		return now.Sub(transitioned.Time) < grace
	}
	return isWithinGrace(now, created, grace)
}

func safeHealthWaitingReason(raw string) (string, string) {
	token := sanitizeReasonToken(raw)
	switch token {
	case "CrashLoopBackOff",
		"ImagePullBackOff",
		"ErrImagePull",
		"InvalidImageName",
		"ErrImageNeverPull",
		"CreateContainerConfigError",
		"CreateContainerError",
		"RunContainerError",
		"ImageInspectError",
		"RegistryUnavailable",
		"OOMKilled",
		"StartError",
		"CreateContainerTimeout":
		return token, "critical"
	case "PreStartHookError",
		"PostStartHookError",
		"ContainerStatusUnknown":
		return token, "warning"
	default:
		if token != "" && !hasSensitiveMarker(token) && waitingReasonSeverity(token) == "error" {
			return "ContainerError", "critical"
		}
		return "ContainerWaiting", "warning"
	}
}

func safeHealthTerminatedReason(raw string, fallback string) string {
	token := sanitizeReasonToken(raw)
	switch token {
	case "OOMKilled",
		"Error",
		"Evicted",
		"DeadlineExceeded",
		"NodeLost",
		"Preempting",
		"ContainerCannotRun",
		"StartError",
		"Shutdown":
		return token
	default:
		return fallback
	}
}

func safeHealthSchedulingReason(raw string) string {
	token := sanitizeReasonToken(raw)
	switch token {
	case "Unschedulable", "SchedulingGated", "SchedulerError":
		return token
	default:
		return "Unschedulable"
	}
}

func safeHealthDeploymentProgressReason(raw string) string {
	token := sanitizeReasonToken(raw)
	switch token {
	case "ProgressDeadlineExceeded", "ReplicaSetCreateError":
		return token
	default:
		return "RolloutNotProgressing"
	}
}

func safeHealthDeploymentAvailReason(raw string) string {
	token := sanitizeReasonToken(raw)
	switch token {
	case "MinimumReplicasUnavailable":
		return token
	default:
		return "ReplicasUnavailable"
	}
}

func safeHealthJobReason(raw string) string {
	token := sanitizeReasonToken(raw)
	switch token {
	case "BackoffLimitExceeded", "DeadlineExceeded", "FailureTarget", "PodFailurePolicy":
		return token
	default:
		return "JobFailed"
	}
}

func findNodeCondition(node *corev1.Node, condType corev1.NodeConditionType) *corev1.NodeCondition {
	for i := range node.Status.Conditions {
		if node.Status.Conditions[i].Type == condType {
			return &node.Status.Conditions[i]
		}
	}
	return nil
}

func inspectHealthNode(node *corev1.Node) []HealthIssue {
	if node.DeletionTimestamp != nil {
		return nil
	}
	var out []HealthIssue
	add := func(reason, severity string) {
		out = append(out, HealthIssue{
			Resource:  HealthResourceNodes,
			Namespace: "",
			Name:      node.Name,
			UID:       string(node.UID),
			Reason:    reason,
			Severity:  severity,
		})
	}
	if ready := findNodeCondition(node, corev1.NodeReady); ready == nil {
		add("NodeStatusUnknown", "critical")
	} else {
		switch ready.Status {
		case corev1.ConditionTrue:
			// Healthy Ready condition.
		case corev1.ConditionFalse:
			add("NotReady", "critical")
		case corev1.ConditionUnknown:
			add("NodeStatusUnknown", "critical")
		default:
			add("NodeStatusUnknown", "critical")
		}
	}
	for _, ct := range []corev1.NodeConditionType{
		corev1.NodeMemoryPressure,
		corev1.NodeDiskPressure,
		corev1.NodePIDPressure,
		corev1.NodeNetworkUnavailable,
	} {
		if cond := findNodeCondition(node, ct); cond != nil && cond.Status == corev1.ConditionTrue {
			add(string(ct), "warning")
		}
	}
	return out
}

func podTotalRestarts(pod *corev1.Pod) int64 {
	var total int64
	for i := range pod.Status.InitContainerStatuses {
		if c := pod.Status.InitContainerStatuses[i].RestartCount; c > 0 {
			total += int64(c)
		}
	}
	for i := range pod.Status.ContainerStatuses {
		if c := pod.Status.ContainerStatuses[i].RestartCount; c > 0 {
			total += int64(c)
		}
	}
	return total
}

func inspectHealthPod(pod *corev1.Pod, now time.Time) (HealthIssue, bool) {
	makeIssue := func(reason, severity string) (HealthIssue, bool) {
		return HealthIssue{
			Resource:  HealthResourcePods,
			Namespace: pod.Namespace,
			Name:      pod.Name,
			UID:       string(pod.UID),
			Reason:    reason,
			Severity:  severity,
		}, true
	}

	if pod.Status.Phase == corev1.PodFailed {
		reason := safeHealthTerminatedReason(pod.Status.Reason, "")
		if reason == "" {
			for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
				for i := range statuses {
					if term := statuses[i].State.Terminated; term != nil && term.ExitCode != 0 {
						reason = safeHealthTerminatedReason(term.Reason, "")
						if reason != "" {
							break
						}
					}
				}
				if reason != "" {
					break
				}
			}
		}
		if reason == "" {
			reason = "PodFailed"
		}
		return makeIssue(reason, "critical")
	}

	// Current failing init or regular container states (never LastTerminationState).
	var warnReason string
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for i := range statuses {
			st := &statuses[i]
			if st.State.Waiting != nil && st.State.Waiting.Reason != "" {
				rawToken := sanitizeReasonToken(st.State.Waiting.Reason)
				if !isRoutineWaitingReason(rawToken) {
					code, sev := safeHealthWaitingReason(st.State.Waiting.Reason)
					if sev == "critical" {
						return makeIssue(code, "critical")
					}
					if warnReason == "" {
						warnReason = code
					}
				}
			}
			if st.State.Terminated != nil && st.State.Terminated.ExitCode != 0 {
				return makeIssue(safeHealthTerminatedReason(st.State.Terminated.Reason, "ContainerTerminated"), "critical")
			}
		}
	}
	if warnReason != "" {
		return makeIssue(warnReason, "warning")
	}

	// Unscheduled or stuck pending Pod (suppress just-created pending pods).
	if schedCond := findPodCondition(pod, corev1.PodScheduled); pod.Spec.NodeName == "" && schedCond != nil && schedCond.Status == corev1.ConditionFalse {
		if !isPodRecentlyCreatedOrTransitioned(now, pod.CreationTimestamp, schedCond.LastTransitionTime, healthPendingGrace) {
			return makeIssue(safeHealthSchedulingReason(schedCond.Reason), "warning")
		}
		return HealthIssue{}, false
	}

	if pod.Status.Phase == corev1.PodPending {
		if !hasStartupWaitingContainer(pod) && !pod.CreationTimestamp.IsZero() && now.Sub(pod.CreationTimestamp.Time) >= healthPendingGrace {
			return makeIssue("PendingStuck", "warning")
		}
		return HealthIssue{}, false
	}

	// Running Pod persistently NotReady or Unknown readiness.
	if pod.Status.Phase == corev1.PodRunning {
		if readyCond := findPodCondition(pod, corev1.PodReady); readyCond != nil {
			switch readyCond.Status {
			case corev1.ConditionUnknown:
				return makeIssue("NotReady", "warning")
			case corev1.ConditionFalse:
				if readyCond.Reason != "PodCompleted" && !hasStartupWaitingContainer(pod) {
					if !isPodRecentlyCreatedOrTransitioned(now, pod.CreationTimestamp, readyCond.LastTransitionTime, healthNotReadyGrace) {
						return makeIssue("NotReady", "warning")
					}
				}
			}
		}
	}

	if pod.Status.Phase == corev1.PodUnknown {
		return makeIssue("PodUnknown", "warning")
	}

	return HealthIssue{}, false
}

func inspectHealthDeployment(dep *appsv1.Deployment, now time.Time) []HealthIssue {
	if dep.DeletionTimestamp != nil {
		return nil
	}
	desired := int32(1)
	if dep.Spec.Replicas != nil {
		desired = *dep.Spec.Replicas
	}
	if desired <= 0 {
		return nil
	}
	var out []HealthIssue
	add := func(reason, severity string) {
		out = append(out, HealthIssue{
			Resource:  HealthResourceDeployments,
			Namespace: dep.Namespace,
			Name:      dep.Name,
			UID:       string(dep.UID),
			Reason:    reason,
			Severity:  severity,
		})
	}
	progCond := findDeploymentCondition(dep, appsv1.DeploymentProgressing)
	if progCond != nil && progCond.Status == corev1.ConditionFalse && dep.Status.ObservedGeneration >= dep.Generation {
		add(safeHealthDeploymentProgressReason(progCond.Reason), "critical")
	}
	availCond := findDeploymentCondition(dep, appsv1.DeploymentAvailable)
	unmet := (availCond != nil && availCond.Status == corev1.ConditionFalse) || dep.Status.AvailableReplicas < desired
	if unmet {
		var transitioned metav1.Time
		if availCond != nil && availCond.Status == corev1.ConditionFalse {
			transitioned = availCond.LastTransitionTime
		}
		if !isPodRecentlyCreatedOrTransitioned(now, dep.CreationTimestamp, transitioned, healthPendingGrace) {
			sev := "warning"
			if dep.Status.AvailableReplicas == 0 {
				sev = "critical"
			}
			reason := "ReplicasUnavailable"
			if availCond != nil && availCond.Status == corev1.ConditionFalse {
				reason = safeHealthDeploymentAvailReason(availCond.Reason)
			}
			add(reason, sev)
		}
	}
	return out
}

func inspectHealthStatefulSet(sts *appsv1.StatefulSet, now time.Time) []HealthIssue {
	if sts.DeletionTimestamp != nil {
		return nil
	}
	desired := int32(1)
	if sts.Spec.Replicas != nil {
		desired = *sts.Spec.Replicas
	}
	if desired <= 0 {
		return nil
	}
	if isWithinGrace(now, sts.CreationTimestamp, healthPendingGrace) {
		return nil
	}
	var out []HealthIssue
	add := func(reason, severity string) {
		out = append(out, HealthIssue{
			Resource:  HealthResourceStatefulSets,
			Namespace: sts.Namespace,
			Name:      sts.Name,
			UID:       string(sts.UID),
			Reason:    reason,
			Severity:  severity,
		})
	}
	if sts.Status.ReadyReplicas < desired {
		sev := "warning"
		if sts.Status.ReadyReplicas == 0 {
			sev = "critical"
		}
		add("ReplicasUnavailable", sev)
	}
	if sts.Spec.UpdateStrategy.Type != appsv1.OnDeleteStatefulSetStrategyType &&
		sts.Status.ObservedGeneration >= sts.Generation &&
		sts.Status.UpdateRevision != "" &&
		sts.Status.CurrentRevision != "" &&
		sts.Status.UpdateRevision != sts.Status.CurrentRevision {
		expectedUpdated := desired
		if sts.Spec.UpdateStrategy.RollingUpdate != nil && sts.Spec.UpdateStrategy.RollingUpdate.Partition != nil {
			partition := *sts.Spec.UpdateStrategy.RollingUpdate.Partition
			if partition > 0 {
				expectedUpdated = max(int32(0), desired-partition)
			}
		}
		if sts.Status.UpdatedReplicas < expectedUpdated {
			add("RolloutIncomplete", "warning")
		}
	}
	return out
}

func inspectHealthJob(job *batchv1.Job) (HealthIssue, bool) {
	if job.DeletionTimestamp != nil || isJobComplete(job) {
		return HealthIssue{}, false
	}
	if susp := findJobCondition(job, batchv1.JobSuspended); susp != nil && susp.Status == corev1.ConditionTrue {
		return HealthIssue{}, false
	}
	failCond := findJobCondition(job, batchv1.JobFailed)
	if failCond == nil || failCond.Status != corev1.ConditionTrue {
		return HealthIssue{}, false
	}
	return HealthIssue{
		Resource:  HealthResourceJobs,
		Namespace: job.Namespace,
		Name:      job.Name,
		UID:       string(job.UID),
		Reason:    safeHealthJobReason(failCond.Reason),
		Severity:  "critical",
	}, true
}

func recordPodPVCRefs(pod *corev1.Pod, refs map[string]struct{}) {
	for i := range pod.Spec.Volumes {
		if pvcSrc := pod.Spec.Volumes[i].PersistentVolumeClaim; pvcSrc != nil && pvcSrc.ClaimName != "" {
			refs[pod.Namespace+"/"+pvcSrc.ClaimName] = struct{}{}
		}
	}
}

func inspectHealthPVC(
	pvc *corev1.PersistentVolumeClaim,
	now time.Time,
	podsOK bool,
	referencedPVCs map[string]struct{},
) (issue HealthIssue, hasIssue bool, missingPodCoverage bool) {
	if pvc.DeletionTimestamp != nil || pvc.Status.Phase == corev1.ClaimBound {
		return HealthIssue{}, false, false
	}
	switch pvc.Status.Phase {
	case corev1.ClaimLost:
		return HealthIssue{
			Resource:  HealthResourcePVCs,
			Namespace: pvc.Namespace,
			Name:      pvc.Name,
			UID:       string(pvc.UID),
			Reason:    "VolumeLost",
			Severity:  "critical",
		}, true, false
	case corev1.ClaimPending:
		if isWithinGrace(now, pvc.CreationTimestamp, healthPendingGrace) {
			return HealthIssue{}, false, false
		}
		if !podsOK {
			// Cannot confirm whether an active Pod references this aged Pending PVC;
			// avoid guessing and signal incomplete coverage so callers do not fake recovery.
			return HealthIssue{}, false, true
		}
		if _, referenced := referencedPVCs[pvc.Namespace+"/"+pvc.Name]; !referenced {
			return HealthIssue{}, false, false
		}
		return HealthIssue{
			Resource:  HealthResourcePVCs,
			Namespace: pvc.Namespace,
			Name:      pvc.Name,
			UID:       string(pvc.UID),
			Reason:    "PendingStuck",
			Severity:  "warning",
		}, true, false
	default:
		return HealthIssue{}, false, false
	}
}

func estimateHealthIssueBytes(issue *HealthIssue) int {
	return 96 + len(issue.Resource) + len(issue.Namespace) + len(issue.Name) + len(issue.UID) + len(issue.Reason) + len(issue.Severity)
}

func estimateHealthRestartBytes(r *HealthRestart) int {
	return 64 + len(r.Namespace) + len(r.Name) + len(r.UID)
}

// GetHealthSummary builds a bounded, read-only all-namespace health snapshot
// across nodes, pods, deployments, statefulsets, jobs, and persistentvolumeclaims.
// Each raw Kubernetes list is projected and released immediately to limit peak memory.
func (c *K8sClient) GetHealthSummary(ctx context.Context) (HealthSummary, error) {
	now := healthNow().UTC()
	var sources HealthSources
	issues := make([]HealthIssue, 0)
	restarts := make([]HealthRestart, 0)

	// 1. Nodes.
	nodes, nodeSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Node]{
		maxItems: healthMaxNodes,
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
		return HealthSummary{}, err
	}
	sources.Nodes = nodeSrc
	if nodeSrc == IncidentSourceOK {
		for i := range nodes {
			issues = append(issues, inspectHealthNode(&nodes[i])...)
		}
	}
	nodes = nil

	// 2. Deployments.
	deployments, depSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.Deployment]{
		maxItems: healthMaxDeployments,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			list, err := c.unaryClientset.AppsV1().Deployments(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.Deployment) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return HealthSummary{}, err
	}
	sources.Deployments = depSrc
	if depSrc == IncidentSourceOK {
		for i := range deployments {
			issues = append(issues, inspectHealthDeployment(&deployments[i], now)...)
		}
	}
	deployments = nil

	// 3. StatefulSets.
	statefulSets, stsSrc, err := listIncidentSource(ctx, incidentSourceAdapter[appsv1.StatefulSet]{
		maxItems: healthMaxStatefulSets,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
			list, err := c.unaryClientset.AppsV1().StatefulSets(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *appsv1.StatefulSet) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return HealthSummary{}, err
	}
	sources.StatefulSets = stsSrc
	if stsSrc == IncidentSourceOK {
		for i := range statefulSets {
			issues = append(issues, inspectHealthStatefulSet(&statefulSets[i], now)...)
		}
	}
	statefulSets = nil

	// 4. Jobs (project failed Jobs and build compact completed-Job UID index).
	jobs, jobSrc, err := listIncidentSource(ctx, incidentSourceAdapter[batchv1.Job]{
		maxItems: healthMaxJobs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.Job, string, error) {
			list, err := c.unaryClientset.BatchV1().Jobs(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *batchv1.Job) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return HealthSummary{}, err
	}
	sources.Jobs = jobSrc
	completedJobByUID := make(map[string]string)
	if jobSrc == IncidentSourceOK {
		for i := range jobs {
			job := &jobs[i]
			if job.UID != "" && isJobComplete(job) {
				completedJobByUID[job.Namespace+"/"+string(job.UID)] = job.Name
			}
			if issue, ok := inspectHealthJob(job); ok {
				issues = append(issues, issue)
			}
		}
	}
	jobs = nil

	// 5. Pods (project restarts, issues, and compact active PVC reference index).
	pods, podSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: healthMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.unaryClientset.CoreV1().Pods(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Pod) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, "*") },
	})
	if err != nil {
		return HealthSummary{}, err
	}
	sources.Pods = podSrc
	referencedPVCs := make(map[string]struct{})
	if podSrc == IncidentSourceOK {
		for i := range pods {
			pod := &pods[i]
			if pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded {
				continue
			}
			if jobSrc == IncidentSourceOK {
				if ctrl := incidentControllerRef(pod.OwnerReferences); ctrl != nil && ctrl.Kind == "Job" {
					if name, done := completedJobByUID[pod.Namespace+"/"+string(ctrl.UID)]; done && name == ctrl.Name {
						continue
					}
				}
			}
			if pod.Status.Phase != corev1.PodFailed {
				recordPodPVCRefs(pod, referencedPVCs)
				if count := podTotalRestarts(pod); count > 0 {
					restarts = append(restarts, HealthRestart{
						Namespace: pod.Namespace,
						Name:      pod.Name,
						UID:       string(pod.UID),
						Count:     count,
					})
				}
			}
			if issue, ok := inspectHealthPod(pod, now); ok {
				issues = append(issues, issue)
			}
		}
	}
	pods = nil
	completedJobByUID = nil

	// 6. PVCs (only flag aged Pending when referenced by an active non-terminating Pod;
	// if pod inventory is missing, downgrade PVC coverage to avoid false recovery).
	pvcs, pvcSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.PersistentVolumeClaim]{
		maxItems: healthMaxPVCs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.PersistentVolumeClaim, string, error) {
			list, err := c.unaryClientset.CoreV1().PersistentVolumeClaims(corev1.NamespaceAll).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.PersistentVolumeClaim) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, "*")
		},
	})
	if err != nil {
		return HealthSummary{}, err
	}
	sources.PersistentVolumeClaims = pvcSrc
	pendingPVCCoverageIncomplete := false
	if pvcSrc == IncidentSourceOK {
		for i := range pvcs {
			issue, ok, missingCoverage := inspectHealthPVC(&pvcs[i], now, podSrc == IncidentSourceOK, referencedPVCs)
			if missingCoverage {
				pendingPVCCoverageIncomplete = true
			}
			if ok {
				issues = append(issues, issue)
			}
		}
		if pendingPVCCoverageIncomplete {
			sources.PersistentVolumeClaims = podSrc
		}
	}
	pvcs = nil
	referencedPVCs = nil

	slices.SortFunc(issues, func(a, b HealthIssue) int {
		if ra, rb := healthSeverityRank(a.Severity), healthSeverityRank(b.Severity); ra != rb {
			return ra - rb
		}
		if ra, rb := healthResourceRank(a.Resource), healthResourceRank(b.Resource); ra != rb {
			return ra - rb
		}
		if cmp := strings.Compare(a.Namespace, b.Namespace); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Name, b.Name); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.UID, b.UID); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Reason, b.Reason)
	})

	slices.SortFunc(restarts, func(a, b HealthRestart) int {
		if cmp := strings.Compare(a.Namespace, b.Namespace); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Name, b.Name); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.UID, b.UID)
	})

	// Enforce hard output caps; any resource with truncated issues or restarts is marked "limit".
	totalBytes := 320
	restartsTruncated := false
	if sources.Pods == IncidentSourceOK {
		if len(restarts) > healthMaxRestarts {
			restartsTruncated = true
		} else {
			for i := range restarts {
				totalBytes += estimateHealthRestartBytes(&restarts[i])
				if totalBytes > healthMaxOutputBytes {
					restartsTruncated = true
					break
				}
			}
		}
	}
	if restartsTruncated {
		sources.Pods = IncidentSourceLimit
		restarts = make([]HealthRestart, 0)
		totalBytes = 320
	}

	keptIssues := make([]HealthIssue, 0, min(len(issues), healthMaxIssues))
	truncatedResources := make(map[HealthResource]bool)
	for i := range issues {
		if len(keptIssues) >= healthMaxIssues {
			truncatedResources[issues[i].Resource] = true
			continue
		}
		cost := estimateHealthIssueBytes(&issues[i])
		if totalBytes+cost > healthMaxOutputBytes {
			truncatedResources[issues[i].Resource] = true
			continue
		}
		totalBytes += cost
		keptIssues = append(keptIssues, issues[i])
	}
	for res := range truncatedResources {
		sources.setSource(res, IncidentSourceLimit)
	}
	// Contract: missing from restarts means zero ONLY when pods source is ok.
	if sources.Pods != IncidentSourceOK {
		restarts = make([]HealthRestart, 0)
	}

	return HealthSummary{
		AsOf:     now.UnixMilli(),
		Sources:  sources,
		Issues:   keptIssues,
		Restarts: restarts,
	}, nil
}
