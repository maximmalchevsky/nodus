package fixture

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// EnableDiagnosticScenarios adds fictional evidence only in explicitly enabled test servers.
// It leaves the default seed unchanged and is idempotent.
func (f *FakeK8sServer) EnableDiagnosticScenarios() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pods {
		if p.Name == "diag-healthy" {
			return
		}
	}
	now := metav1.Now()
	names := []string{"healthy", "unschedulable", "notready", "crashloop", "imagepull", "exit137", "oomkilled", "probe", "init-failed", "init-running", "completed"}
	for i, scenario := range names {
		name := "diag-" + scenario
		p := corev1.Pod{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", UID: types.UID(name + "-uid"), ResourceVersion: fmt.Sprint(900 + i), CreationTimestamp: now},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "api", Image: "example.invalid/diagnostic:v1"}}},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "api", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: now}}}}, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue, LastTransitionTime: now}}},
		}
		cs := &p.Status.ContainerStatuses[0]
		switch scenario {
		case "unschedulable":
			p.Status.Phase = corev1.PodPending
			p.Status.ContainerStatuses = nil
			p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/2 nodes are available: insufficient CPU.", LastTransitionTime: now}}
		case "notready":
			cs.Ready = false
			p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionUnknown, LastTransitionTime: now}}
		case "crashloop":
			cs.Ready = false
			cs.RestartCount = 3
			cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "Back-off restarting failed container api"}}
			cs.LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error", FinishedAt: now}}
			p.Status.Conditions[0].Status = corev1.ConditionFalse
		case "imagepull":
			p.Status.Phase = corev1.PodPending
			cs.Ready = false
			cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "Back-off pulling image example.invalid/diagnostic:v1"}}
			p.Status.Conditions[0].Status = corev1.ConditionFalse
		case "exit137", "oomkilled":
			p.Status.Phase = corev1.PodFailed
			cs.Ready = false
			reason := "Error"
			if scenario == "oomkilled" {
				reason = "OOMKilled"
			}
			cs.State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: reason, FinishedAt: now}}
			p.Status.Conditions[0].Status = corev1.ConditionFalse
		case "probe":
			cs.Ready = false
			p.Spec.Containers[0].ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"/test-ready"}}}}
			p.Status.Conditions[0].Status = corev1.ConditionFalse
			p.Status.Conditions[0].Reason = "ContainersNotReady"
			p.Status.Conditions[0].Message = "containers with unready status: [api]"
		case "init-failed", "init-running":
			p.Status.Phase = corev1.PodPending
			cs.Ready = false
			cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}
			p.Spec.InitContainers = []corev1.Container{{Name: "setup", Image: "example.invalid/setup:v1"}}
			state := corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: now}}
			if scenario == "init-failed" {
				state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 2, Reason: "Error", FinishedAt: now}}
			}
			p.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "setup", State: state}}
			p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodInitialized, Status: corev1.ConditionFalse, Reason: "ContainersNotInitialized", Message: "containers with incomplete status: [setup]", LastTransitionTime: now}}
		case "completed":
			p.Status.Phase = corev1.PodSucceeded
			cs.Ready = false
			cs.State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed", FinishedAt: now}}
			p.Status.Conditions[0].Status = corev1.ConditionFalse
		}
		f.pods = append(f.pods, p)
		if scenario == "probe" {
			for _, variant := range []string{"explicit", "old-uid", "unbound"} {
				ref := corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Name: name, Namespace: "apps", UID: p.UID, FieldPath: "spec.containers{api}"}
				if variant == "old-uid" {
					ref.UID = "replaced-pod-uid"
				}
				if variant == "unbound" {
					ref.FieldPath = ""
				}
				f.events = append(f.events, corev1.Event{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Event"}, ObjectMeta: metav1.ObjectMeta{Name: name + "-" + variant, Namespace: "apps", UID: types.UID(name + "-event-" + variant), ResourceVersion: "950", CreationTimestamp: now}, InvolvedObject: ref, Type: "Warning", Reason: "Unhealthy", Message: "Readiness probe failed: command exited with code 1", Source: corev1.EventSource{Component: "kubelet"}, FirstTimestamp: now, LastTimestamp: now, Count: 1})
			}
		}
	}
}
