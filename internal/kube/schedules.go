package kube

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	schedulesMaxOutputBytes = 4 << 20 // 4 MiB hard cap on escaped JSON estimate
)

var (
	schedulesMaxCronJobs = 2000
	schedulesMaxJobs     = 5000
	schedulesMaxPods     = 5000
	schedulesNow         = time.Now
)

type SchedulesSources struct {
	CronJobs IncidentSource `json:"cronjobs"`
	Jobs     IncidentSource `json:"jobs"`
	Pods     IncidentSource `json:"pods"`
}

type ScheduleJobEntry struct {
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	StartedAt  int64    `json:"startedAt"`
	FinishedAt int64    `json:"finishedAt"`
	Pods       []string `json:"pods"`
}

type ScheduleCronJobEntry struct {
	Name              string             `json:"name"`
	Schedule          string             `json:"schedule"`
	TimeZone          string             `json:"timeZone"`
	Suspended         bool               `json:"suspended"`
	LastScheduleAt    int64              `json:"lastScheduleAt"`
	LastSuccessfulAt  int64              `json:"lastSuccessfulAt"`
	ConcurrencyPolicy string             `json:"concurrencyPolicy"`
	Jobs              []ScheduleJobEntry `json:"jobs"`
}

type SchedulesSnapshot struct {
	Namespace string                 `json:"namespace"`
	AsOf      int64                  `json:"asOf"`
	Sources   SchedulesSources       `json:"sources"`
	CronJobs  []ScheduleCronJobEntry `json:"cronJobs"`
}

func addSchedulesOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > schedulesMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Schedules output exceeds the size limit")
	}
	*total += delta
	return nil
}

func metaTimeUnixMilli(t *metav1.Time) int64 {
	if t == nil || t.IsZero() {
		return 0
	}
	ms := t.Time.UTC().UnixMilli()
	if ms < 0 {
		return 0
	}
	return ms
}

func scheduleJobStatus(job *batchv1.Job) (status string, finishedAt int64) {
	if comp := findJobCondition(job, batchv1.JobComplete); comp != nil && comp.Status == corev1.ConditionTrue {
		fin := metaTimeUnixMilli(job.Status.CompletionTime)
		if fin == 0 {
			fin = metaTimeUnixMilli(&comp.LastTransitionTime)
		}
		return "Complete", fin
	}
	if fail := findJobCondition(job, batchv1.JobFailed); fail != nil && fail.Status == corev1.ConditionTrue {
		return "Failed", metaTimeUnixMilli(&fail.LastTransitionTime)
	}
	if susp := findJobCondition(job, batchv1.JobSuspended); susp != nil && susp.Status == corev1.ConditionTrue {
		return "Suspended", 0
	}
	if job.Spec.Suspend != nil && *job.Spec.Suspend && job.Status.Active == 0 {
		return "Suspended", 0
	}
	if job.Status.Active > 0 {
		return "Running", 0
	}
	return "Unknown", 0
}

type scheduleOwnerKey struct {
	uid  string
	name string
}

// GetSchedulesSnapshot collects CronJobs, their UID-matched Jobs (newest first),
// and each Job's UID-matched Pod names for one namespace.
func (c *K8sClient) GetSchedulesSnapshot(ctx context.Context, namespace string) (SchedulesSnapshot, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 {
		return SchedulesSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace is required")
	}

	var sources SchedulesSources

	cronJobsRaw, cjSrc, err := listIncidentSource(ctx, incidentSourceAdapter[batchv1.CronJob]{
		maxItems: schedulesMaxCronJobs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.CronJob, string, error) {
			list, err := c.unaryClientset.BatchV1().CronJobs(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *batchv1.CronJob) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return SchedulesSnapshot{}, err
	}
	sources.CronJobs = cjSrc

	jobsRaw, jobSrc, err := listIncidentSource(ctx, incidentSourceAdapter[batchv1.Job]{
		maxItems: schedulesMaxJobs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.Job, string, error) {
			list, err := c.unaryClientset.BatchV1().Jobs(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *batchv1.Job) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return SchedulesSnapshot{}, err
	}
	sources.Jobs = jobSrc

	podsRaw, podSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: schedulesMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.unaryClientset.CoreV1().Pods(namespace).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Pod) (string, bool) { return incidentNamespacedKey(&item.ObjectMeta, namespace) },
	})
	if err != nil {
		return SchedulesSnapshot{}, err
	}
	sources.Pods = podSrc

	outCronJobs := make([]ScheduleCronJobEntry, 0)
	if cjSrc != IncidentSourceOK {
		return SchedulesSnapshot{
			Namespace: namespace,
			AsOf:      schedulesNow().UTC().UnixMilli(),
			Sources:   sources,
			CronJobs:  outCronJobs,
		}, nil
	}

	podsByJob := make(map[scheduleOwnerKey][]string)
	if podSrc == IncidentSourceOK {
		for i := range podsRaw {
			pod := &podsRaw[i]
			ctrl := incidentControllerRef(pod.OwnerReferences)
			if ctrl == nil || ctrl.Kind != "Job" {
				continue
			}
			k := scheduleOwnerKey{uid: string(ctrl.UID), name: ctrl.Name}
			podsByJob[k] = append(podsByJob[k], sanitizeCompactToken(pod.Name, validation.DNS1123SubdomainMaxLength))
		}
		for k := range podsByJob {
			slices.Sort(podsByJob[k])
		}
	}

	type jobWithSort struct {
		entry     ScheduleJobEntry
		createdAt int64
	}
	jobsByCJ := make(map[scheduleOwnerKey][]jobWithSort)
	if jobSrc == IncidentSourceOK {
		for i := range jobsRaw {
			job := &jobsRaw[i]
			ctrl := incidentControllerRef(job.OwnerReferences)
			if ctrl == nil || ctrl.Kind != "CronJob" {
				continue
			}
			status, finishedAt := scheduleJobStatus(job)
			podNames := make([]string, 0)
			if podSrc == IncidentSourceOK && job.UID != "" {
				if matched := podsByJob[scheduleOwnerKey{uid: string(job.UID), name: job.Name}]; len(matched) > 0 {
					podNames = slices.Clone(matched)
				}
			}
			k := scheduleOwnerKey{uid: string(ctrl.UID), name: ctrl.Name}
			jobsByCJ[k] = append(jobsByCJ[k], jobWithSort{
				entry: ScheduleJobEntry{
					Name:       sanitizeCompactToken(job.Name, validation.DNS1123SubdomainMaxLength),
					Status:     status,
					StartedAt:  metaTimeUnixMilli(job.Status.StartTime),
					FinishedAt: finishedAt,
					Pods:       podNames,
				},
				createdAt: metaTimeUnixMilli(&job.CreationTimestamp),
			})
		}
	}

	sortedCJs := make([]*batchv1.CronJob, len(cronJobsRaw))
	for i := range cronJobsRaw {
		sortedCJs[i] = &cronJobsRaw[i]
	}
	slices.SortFunc(sortedCJs, func(a, b *batchv1.CronJob) int {
		return strings.Compare(a.Name, b.Name)
	})

	totalBytes := 0
	if err := addSchedulesOutputBytes(&totalBytes, 256+estimateJSONStringBytes(namespace)); err != nil {
		return SchedulesSnapshot{}, err
	}

	for _, cj := range sortedCJs {
		tz := ""
		if cj.Spec.TimeZone != nil && *cj.Spec.TimeZone != "" {
			tz = sanitizeCompactToken(*cj.Spec.TimeZone, 64)
		}
		sched := ""
		if cj.Spec.Schedule != "" {
			sched = sanitizeCompactToken(cj.Spec.Schedule, 128)
		}
		var jobsOut []ScheduleJobEntry
		if cj.UID != "" && jobSrc == IncidentSourceOK {
			matched := jobsByCJ[scheduleOwnerKey{uid: string(cj.UID), name: cj.Name}]
			slices.SortFunc(matched, func(a, b jobWithSort) int {
				if a.entry.StartedAt != b.entry.StartedAt {
					if a.entry.StartedAt > b.entry.StartedAt {
						return -1
					}
					return 1
				}
				if a.createdAt != b.createdAt {
					if a.createdAt > b.createdAt {
						return -1
					}
					return 1
				}
				return strings.Compare(a.entry.Name, b.entry.Name)
			})
			jobsOut = make([]ScheduleJobEntry, len(matched))
			for i := range matched {
				jobsOut[i] = matched[i].entry
			}
		} else {
			jobsOut = make([]ScheduleJobEntry, 0)
		}

		entry := ScheduleCronJobEntry{
			Name:              sanitizeCompactToken(cj.Name, validation.DNS1123SubdomainMaxLength),
			Schedule:          sched,
			TimeZone:          tz,
			Suspended:         cj.Spec.Suspend != nil && *cj.Spec.Suspend,
			LastScheduleAt:    metaTimeUnixMilli(cj.Status.LastScheduleTime),
			LastSuccessfulAt:  metaTimeUnixMilli(cj.Status.LastSuccessfulTime),
			ConcurrencyPolicy: sanitizeReasonToken(string(cj.Spec.ConcurrencyPolicy)),
			Jobs:              jobsOut,
		}
		cost := 192 +
			estimateJSONStringBytes(entry.Name) +
			estimateJSONStringBytes(entry.Schedule) +
			estimateJSONStringBytes(entry.TimeZone) +
			estimateJSONStringBytes(entry.ConcurrencyPolicy)
		for i := range entry.Jobs {
			j := &entry.Jobs[i]
			cost += 112 + estimateJSONStringBytes(j.Name) + estimateJSONStringBytes(j.Status) + estimateStringSliceBytes(j.Pods)
		}
		if err := addSchedulesOutputBytes(&totalBytes, cost); err != nil {
			return SchedulesSnapshot{}, err
		}
		outCronJobs = append(outCronJobs, entry)
	}

	return SchedulesSnapshot{
		Namespace: namespace,
		AsOf:      schedulesNow().UTC().UnixMilli(),
		Sources:   sources,
		CronJobs:  outCronJobs,
	}, nil
}
