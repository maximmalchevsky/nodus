package kube

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type StorageSource = IncidentSource

const (
	StorageSourceOK          StorageSource = IncidentSourceOK
	StorageSourceForbidden   StorageSource = IncidentSourceForbidden
	StorageSourceUnavailable StorageSource = IncidentSourceUnavailable
	StorageSourceLimit       StorageSource = IncidentSourceLimit
)

const (
	StorageBindingVerified   = "verified"
	StorageBindingUnverified = "unverified"
	StorageBindingMismatch   = "mismatch"
	StorageBindingMissing    = "missing"
	StorageBindingUnbound    = "unbound"
	StorageBindingUnknown    = "unknown"
)

const (
	storageMaxEventsPerObj        = 5
	storageMaxOutputBytes         = 4 << 20 // 4 MiB hard cap on serialized output estimate
	storageAnnotationSelectedNode = "volume.kubernetes.io/selected-node"
)

var (
	storageMaxPVCs           = 5000
	storageMaxPVs            = 5000
	storageMaxStorageClasses = 500
	storageMaxPods           = 5000
	storageMaxEvents         = 5000
	storageNow               = time.Now
)

type StorageSources struct {
	PVCs           StorageSource `json:"pvcs"`
	PVs            StorageSource `json:"pvs"`
	StorageClasses StorageSource `json:"storageClasses"`
	Pods           StorageSource `json:"pods"`
	Events         StorageSource `json:"events"`
}

type StorageEvidence struct {
	Reason string `json:"reason"`
	Type   string `json:"type"`
	Count  int32  `json:"count"`
	At     int64  `json:"at"`
}

type StorageClassInfo struct {
	Name          string `json:"name"`
	Provisioner   string `json:"provisioner"`
	BindingMode   string `json:"bindingMode"`
	ReclaimPolicy string `json:"reclaimPolicy"`
}

type StorageVolume struct {
	Name             string            `json:"name"`
	Phase            string            `json:"phase"`
	Capacity         string            `json:"capacity"`
	AccessModes      []string          `json:"accessModes"`
	ReclaimPolicy    string            `json:"reclaimPolicy"`
	StorageClassName string            `json:"storageClassName"`
	Events           []StorageEvidence `json:"events"`
}

type StorageConsumer struct {
	Name     string            `json:"name"`
	Phase    string            `json:"phase"`
	NodeName string            `json:"nodeName"`
	ReadOnly bool              `json:"readOnly"`
	Events   []StorageEvidence `json:"events"`
}

type StorageClaim struct {
	Namespace          string            `json:"namespace"`
	Name               string            `json:"name"`
	Phase              string            `json:"phase"`
	Requested          string            `json:"requested"`
	Capacity           string            `json:"capacity"`
	AccessModes        []string          `json:"accessModes"`
	StorageClassName   string            `json:"storageClassName"`
	StorageClass       *StorageClassInfo `json:"storageClass,omitempty"`
	VolumeName         string            `json:"volumeName"`
	Volume             *StorageVolume    `json:"volume,omitempty"`
	Binding            string            `json:"binding"`
	WaitingForConsumer bool              `json:"waitingForConsumer"`
	Consumers          []StorageConsumer `json:"consumers"`
	Events             []StorageEvidence `json:"events"`
}

type StorageSnapshot struct {
	AsOf      int64          `json:"asOf"`
	Namespace string         `json:"namespace"`
	Sources   StorageSources `json:"sources"`
	Claims    []StorageClaim `json:"claims"`
}

type storageEventKey struct {
	namespace string
	kind      string
	uid       string
}

type storagePodRef struct {
	pod      *corev1.Pod
	readOnly bool
}

func storageEventListKey(ev *corev1.Event, filterNS string) (string, bool) {
	if ev.Name == "" {
		return "", false
	}
	if filterNS != "*" {
		if ev.Namespace != filterNS {
			return "", false
		}
		return ev.Namespace + "/" + ev.Name, true
	}
	// In all-namespace mode, allow empty event namespace for cluster-scoped PV events.
	return ev.Namespace + "/" + ev.Name, true
}

func indexStorageEvents(events []corev1.Event, filterNS string) (map[storageEventKey][]StorageEvidence, map[storageEventKey]bool) {
	index := make(map[storageEventKey][]StorageEvidence)
	hasFailure := make(map[storageEventKey]bool)
	for i := range events {
		ev := &events[i]
		ref := ev.InvolvedObject
		if ref.UID == "" || ref.Kind == "" {
			continue
		}
		switch ref.Kind {
		case "PersistentVolume":
			// Only attach cluster-scoped PV events when querying all namespaces.
			if filterNS != "*" || ref.Namespace != "" {
				continue
			}
		case "PersistentVolumeClaim", "Pod":
			if ref.Namespace == "" || ev.Namespace != ref.Namespace {
				continue
			}
			if filterNS != "*" && ref.Namespace != filterNS {
				continue
			}
		default:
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
		k := storageEventKey{
			namespace: ref.Namespace,
			kind:      ref.Kind,
			uid:       string(ref.UID),
		}
		if ref.Kind == "PersistentVolumeClaim" && evType == corev1.EventTypeWarning && isPVCFailureEventReason(reason) {
			hasFailure[k] = true
		}
		index[k] = append(index[k], StorageEvidence{
			Reason: reason,
			Type:   evType,
			Count:  incidentEventCount(ev),
			At:     incidentEventTimestamp(ev),
		})
	}
	for k := range index {
		list := index[k]
		slices.SortFunc(list, func(a, b StorageEvidence) int {
			if a.At != b.At {
				if a.At > b.At {
					return -1
				}
				return 1
			}
			if cmp := strings.Compare(a.Reason, b.Reason); cmp != 0 {
				return cmp
			}
			if cmp := strings.Compare(a.Type, b.Type); cmp != 0 {
				return cmp
			}
			if a.Count > b.Count {
				return -1
			}
			if a.Count < b.Count {
				return 1
			}
			return 0
		})
		if len(list) > storageMaxEventsPerObj {
			list = list[:storageMaxEventsPerObj]
		}
		index[k] = list
	}
	return index, hasFailure
}

func cloneStorageEvidence(list []StorageEvidence) []StorageEvidence {
	if len(list) == 0 {
		return make([]StorageEvidence, 0)
	}
	out := make([]StorageEvidence, len(list))
	copy(out, list)
	return out
}

func formatStorageAccessModes(modes []corev1.PersistentVolumeAccessMode) []string {
	if len(modes) == 0 {
		return make([]string, 0)
	}
	seen := make(map[string]struct{}, len(modes))
	out := make([]string, 0, len(modes))
	for _, m := range modes {
		s := sanitizeReasonToken(string(m))
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func storageQuantityString(list corev1.ResourceList) string {
	if q, ok := list[corev1.ResourceStorage]; ok {
		return sanitizeCompactToken(q.String(), 64)
	}
	return ""
}

func effectiveStorageClaimClass(pvc *corev1.PersistentVolumeClaim, defaultSC string, scOK bool) string {
	if pvc.Spec.StorageClassName != nil {
		return *pvc.Spec.StorageClassName
	}
	if beta := pvc.Annotations[incidentAnnotationBetaSC]; beta != "" {
		return beta
	}
	if pvc.Status.Phase == corev1.ClaimPending && scOK && defaultSC != "" {
		return defaultSC
	}
	return ""
}

func projectStorageClass(sc *storagev1.StorageClass) *StorageClassInfo {
	bindingMode := string(storagev1.VolumeBindingImmediate)
	if sc.VolumeBindingMode != nil {
		bindingMode = sanitizeReasonToken(string(*sc.VolumeBindingMode))
	}
	reclaim := string(corev1.PersistentVolumeReclaimDelete)
	if sc.ReclaimPolicy != nil {
		reclaim = sanitizeReasonToken(string(*sc.ReclaimPolicy))
	}
	return &StorageClassInfo{
		Name:          sanitizeCompactToken(sc.Name, validation.DNS1123SubdomainMaxLength),
		Provisioner:   sanitizeCompactToken(sc.Provisioner, incidentMaxTokenLen),
		BindingMode:   bindingMode,
		ReclaimPolicy: reclaim,
	}
}

func projectStorageVolume(pv *corev1.PersistentVolume, events []StorageEvidence) *StorageVolume {
	scName := ""
	if pv.Spec.StorageClassName != "" {
		scName = sanitizeCompactToken(pv.Spec.StorageClassName, validation.DNS1123SubdomainMaxLength)
	}
	return &StorageVolume{
		Name:             sanitizeCompactToken(pv.Name, validation.DNS1123SubdomainMaxLength),
		Phase:            sanitizeReasonToken(string(pv.Status.Phase)),
		Capacity:         storageQuantityString(pv.Spec.Capacity),
		AccessModes:      formatStorageAccessModes(pv.Spec.AccessModes),
		ReclaimPolicy:    sanitizeReasonToken(string(pv.Spec.PersistentVolumeReclaimPolicy)),
		StorageClassName: scName,
		Events:           cloneStorageEvidence(events),
	}
}

func evaluateStorageBinding(pvc *corev1.PersistentVolumeClaim, pvSrc StorageSource, pvByName map[string]*corev1.PersistentVolume) (string, *corev1.PersistentVolume) {
	if pvc.Spec.VolumeName == "" {
		if pvc.Status.Phase == corev1.ClaimBound {
			return StorageBindingUnverified, nil
		}
		return StorageBindingUnbound, nil
	}
	if pvSrc != StorageSourceOK {
		return StorageBindingUnknown, nil
	}
	pv, exists := pvByName[pvc.Spec.VolumeName]
	if !exists {
		return StorageBindingMissing, nil
	}
	ref := pv.Spec.ClaimRef
	if ref == nil {
		return StorageBindingUnverified, nil
	}
	if (ref.Kind != "" && ref.Kind != "PersistentVolumeClaim") ||
		ref.Namespace != pvc.Namespace ||
		ref.Name != pvc.Name ||
		(ref.UID != "" && pvc.UID != "" && ref.UID != pvc.UID) {
		// Withhold unrelated PV details on mismatch.
		return StorageBindingMismatch, nil
	}
	if ref.UID != "" && pvc.UID != "" && ref.UID == pvc.UID {
		return StorageBindingVerified, pv
	}
	return StorageBindingUnverified, pv
}

func buildStorageConsumersByClaim(pods []corev1.Pod) map[string][]storagePodRef {
	out := make(map[string][]storagePodRef)
	for i := range pods {
		pod := &pods[i]
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		// Track all volume entries per PVC name in this pod.
		claimVols := make(map[string]map[string]bool) // claimName -> volName -> sourceReadOnly
		for j := range pod.Spec.Volumes {
			vol := &pod.Spec.Volumes[j]
			if vol.PersistentVolumeClaim == nil || vol.PersistentVolumeClaim.ClaimName == "" {
				continue
			}
			cName := vol.PersistentVolumeClaim.ClaimName
			if claimVols[cName] == nil {
				claimVols[cName] = make(map[string]bool)
			}
			claimVols[cName][vol.Name] = vol.PersistentVolumeClaim.ReadOnly
		}
		if len(claimVols) == 0 {
			continue
		}

		// Record mount readOnly stats across init, regular, and ephemeral containers.
		mountCount := make(map[string]int)
		mountWritable := make(map[string]bool)
		recordMounts := func(mounts []corev1.VolumeMount) {
			for k := range mounts {
				m := &mounts[k]
				mountCount[m.Name]++
				if !m.ReadOnly {
					mountWritable[m.Name] = true
				}
			}
		}
		for j := range pod.Spec.InitContainers {
			recordMounts(pod.Spec.InitContainers[j].VolumeMounts)
		}
		for j := range pod.Spec.Containers {
			recordMounts(pod.Spec.Containers[j].VolumeMounts)
		}
		for j := range pod.Spec.EphemeralContainers {
			recordMounts(pod.Spec.EphemeralContainers[j].VolumeMounts)
		}

		for claimName, vols := range claimVols {
			allRO := true
			for volName, sourceRO := range vols {
				if sourceRO {
					continue
				}
				if mountCount[volName] == 0 || mountWritable[volName] {
					allRO = false
					break
				}
			}
			key := pod.Namespace + "/" + claimName
			out[key] = append(out[key], storagePodRef{pod: pod, readOnly: allRO})
		}
	}
	return out
}

func addStorageOutputBytes(total *int, delta int) error {
	if delta < 0 || delta > storageMaxOutputBytes-*total {
		return telemetryError(http.StatusBadGateway, "LIMIT_EXCEEDED", "Storage relationships output exceeds the size limit")
	}
	*total += delta
	return nil
}

func estimateStorageEventsBytes(events []StorageEvidence) int {
	n := 2
	for _, ev := range events {
		n += 80 + estimateJSONStringBytes(ev.Reason) + estimateJSONStringBytes(ev.Type)
	}
	return n
}

func estimateStorageClaimBytes(c *StorageClaim) int {
	n := 240 +
		estimateJSONStringBytes(c.Namespace) +
		estimateJSONStringBytes(c.Name) +
		estimateJSONStringBytes(c.Phase) +
		estimateJSONStringBytes(c.Requested) +
		estimateJSONStringBytes(c.Capacity) +
		estimateStringSliceBytes(c.AccessModes) +
		estimateJSONStringBytes(c.StorageClassName) +
		estimateJSONStringBytes(c.VolumeName) +
		estimateJSONStringBytes(c.Binding) +
		estimateStorageEventsBytes(c.Events)
	if c.StorageClass != nil {
		n += 96 +
			estimateJSONStringBytes(c.StorageClass.Name) +
			estimateJSONStringBytes(c.StorageClass.Provisioner) +
			estimateJSONStringBytes(c.StorageClass.BindingMode) +
			estimateJSONStringBytes(c.StorageClass.ReclaimPolicy)
	}
	if c.Volume != nil {
		n += 144 +
			estimateJSONStringBytes(c.Volume.Name) +
			estimateJSONStringBytes(c.Volume.Phase) +
			estimateJSONStringBytes(c.Volume.Capacity) +
			estimateStringSliceBytes(c.Volume.AccessModes) +
			estimateJSONStringBytes(c.Volume.ReclaimPolicy) +
			estimateJSONStringBytes(c.Volume.StorageClassName) +
			estimateStorageEventsBytes(c.Volume.Events)
	}
	for _, cons := range c.Consumers {
		n += 96 +
			estimateJSONStringBytes(cons.Name) +
			estimateJSONStringBytes(cons.Phase) +
			estimateJSONStringBytes(cons.NodeName) +
			estimateStorageEventsBytes(cons.Events)
	}
	return n
}

// GetStorageSnapshot collects bounded read-only PVC, PV, StorageClass, Pod
// consumer, and UID-matched Event relationships for one namespace or "*".
func (c *K8sClient) GetStorageSnapshot(ctx context.Context, namespace string) (StorageSnapshot, error) {
	if namespace == "" {
		namespace = "*"
	}
	if namespace != "*" && len(validation.IsDNS1123Label(namespace)) != 0 {
		return StorageSnapshot{}, telemetryError(http.StatusBadRequest, "INVALID_REQUEST", "A single valid namespace or '*' is required")
	}
	listNS := namespace
	if namespace == "*" {
		listNS = corev1.NamespaceAll
	}

	var sources StorageSources

	pvcs, pvcSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.PersistentVolumeClaim]{
		maxItems: storageMaxPVCs,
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
		return StorageSnapshot{}, err
	}
	sources.PVCs = pvcSrc

	pvs, pvSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.PersistentVolume]{
		maxItems: storageMaxPVs,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.PersistentVolume, string, error) {
			list, err := c.unaryClientset.CoreV1().PersistentVolumes().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.PersistentVolume) (string, bool) {
			if item.Name == "" {
				return "", false
			}
			return item.Name, true
		},
	})
	if err != nil {
		return StorageSnapshot{}, err
	}
	sources.PVs = pvSrc

	storageClasses, scSrc, err := listIncidentSource(ctx, incidentSourceAdapter[storagev1.StorageClass]{
		maxItems: storageMaxStorageClasses,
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
		return StorageSnapshot{}, err
	}
	sources.StorageClasses = scSrc

	pods, podSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Pod]{
		maxItems: storageMaxPods,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.unaryClientset.CoreV1().Pods(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Pod) (string, bool) {
			return incidentNamespacedKey(&item.ObjectMeta, namespace)
		},
	})
	if err != nil {
		return StorageSnapshot{}, err
	}
	sources.Pods = podSrc

	events, evSrc, err := listIncidentSource(ctx, incidentSourceAdapter[corev1.Event]{
		maxItems: storageMaxEvents,
		fetch: func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Event, string, error) {
			list, err := c.unaryClientset.CoreV1().Events(listNS).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		},
		key: func(item *corev1.Event) (string, bool) {
			return storageEventListKey(item, namespace)
		},
	})
	if err != nil {
		return StorageSnapshot{}, err
	}
	sources.Events = evSrc

	claims := make([]StorageClaim, 0)
	if pvcSrc != StorageSourceOK {
		return StorageSnapshot{
			AsOf:      storageNow().UTC().UnixMilli(),
			Namespace: namespace,
			Sources:   sources,
			Claims:    claims,
		}, nil
	}

	pvByName := make(map[string]*corev1.PersistentVolume)
	if pvSrc == StorageSourceOK {
		for i := range pvs {
			pvByName[pvs[i].Name] = &pvs[i]
		}
	}

	scByName := make(map[string]*storagev1.StorageClass)
	defaultSC := ""
	if scSrc == StorageSourceOK {
		for i := range storageClasses {
			scByName[storageClasses[i].Name] = &storageClasses[i]
		}
		defaultSC = findDefaultStorageClass(storageClasses)
	}

	var consumersByClaim map[string][]storagePodRef
	if podSrc == StorageSourceOK {
		consumersByClaim = buildStorageConsumersByClaim(pods)
	}

	var eventIndex map[storageEventKey][]StorageEvidence
	var pvcFailure map[storageEventKey]bool
	if evSrc == StorageSourceOK {
		eventIndex, pvcFailure = indexStorageEvents(events, namespace)
	}

	lookupEvents := func(ns, kind, uid string) []StorageEvidence {
		if eventIndex == nil || uid == "" {
			return make([]StorageEvidence, 0)
		}
		return cloneStorageEvidence(eventIndex[storageEventKey{namespace: ns, kind: kind, uid: uid}])
	}

	// Sort PVCs deterministically before building output and checking budget.
	sortedPVCs := make([]*corev1.PersistentVolumeClaim, len(pvcs))
	for i := range pvcs {
		sortedPVCs[i] = &pvcs[i]
	}
	slices.SortFunc(sortedPVCs, func(a, b *corev1.PersistentVolumeClaim) int {
		if cmp := strings.Compare(a.Namespace, b.Namespace); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	totalBytes := 0
	if err := addStorageOutputBytes(&totalBytes, 256+estimateJSONStringBytes(namespace)); err != nil {
		return StorageSnapshot{}, err
	}

	for _, pvc := range sortedPVCs {
		accessModes := formatStorageAccessModes(pvc.Status.AccessModes)
		if len(accessModes) == 0 {
			accessModes = formatStorageAccessModes(pvc.Spec.AccessModes)
		}
		rawSCName := effectiveStorageClaimClass(pvc, defaultSC, scSrc == StorageSourceOK)
		scDisplayName := ""
		var scInfo *StorageClassInfo
		if rawSCName != "" {
			if scSrc == StorageSourceOK {
				if sc, ok := scByName[rawSCName]; ok {
					scInfo = projectStorageClass(sc)
					scDisplayName = scInfo.Name
				}
			}
			if scDisplayName == "" {
				scDisplayName = sanitizeCompactToken(rawSCName, validation.DNS1123SubdomainMaxLength)
			}
		}

		binding, pv := evaluateStorageBinding(pvc, pvSrc, pvByName)
		var volInfo *StorageVolume
		if pv != nil {
			var pvEvents []StorageEvidence
			if namespace == "*" && evSrc == StorageSourceOK && pv.UID != "" {
				pvEvents = lookupEvents("", "PersistentVolume", string(pv.UID))
			} else {
				pvEvents = make([]StorageEvidence, 0)
			}
			volInfo = projectStorageVolume(pv, pvEvents)
		}

		pvcEvents := lookupEvents(pvc.Namespace, "PersistentVolumeClaim", string(pvc.UID))
		waitingForConsumer := pvc.Status.Phase == corev1.ClaimPending &&
			pvc.Spec.VolumeName == "" &&
			pvc.Annotations[storageAnnotationSelectedNode] == "" &&
			scInfo != nil &&
			scInfo.BindingMode == string(storagev1.VolumeBindingWaitForFirstConsumer) &&
			evSrc == StorageSourceOK &&
			!pvcFailure[storageEventKey{namespace: pvc.Namespace, kind: "PersistentVolumeClaim", uid: string(pvc.UID)}]

		consumers := make([]StorageConsumer, 0)
		if consumersByClaim != nil {
			refs := consumersByClaim[pvc.Namespace+"/"+pvc.Name]
			if len(refs) > 0 {
				slices.SortFunc(refs, func(a, b storagePodRef) int {
					return strings.Compare(a.pod.Name, b.pod.Name)
				})
				consumers = make([]StorageConsumer, len(refs))
				for i, ref := range refs {
					nodeName := ""
					if ref.pod.Spec.NodeName != "" {
						nodeName = sanitizeCompactToken(ref.pod.Spec.NodeName, validation.DNS1123SubdomainMaxLength)
					}
					consumers[i] = StorageConsumer{
						Name:     sanitizeCompactToken(ref.pod.Name, validation.DNS1123SubdomainMaxLength),
						Phase:    sanitizeReasonToken(string(ref.pod.Status.Phase)),
						NodeName: nodeName,
						ReadOnly: ref.readOnly,
						Events:   lookupEvents(ref.pod.Namespace, "Pod", string(ref.pod.UID)),
					}
				}
			}
		}

		volumeName := ""
		if pvc.Spec.VolumeName != "" {
			volumeName = sanitizeCompactToken(pvc.Spec.VolumeName, validation.DNS1123SubdomainMaxLength)
		}
		claim := StorageClaim{
			Namespace:          pvc.Namespace,
			Name:               pvc.Name,
			Phase:              sanitizeReasonToken(string(pvc.Status.Phase)),
			Requested:          storageQuantityString(pvc.Spec.Resources.Requests),
			Capacity:           storageQuantityString(pvc.Status.Capacity),
			AccessModes:        accessModes,
			StorageClassName:   scDisplayName,
			StorageClass:       scInfo,
			VolumeName:         volumeName,
			Volume:             volInfo,
			Binding:            binding,
			WaitingForConsumer: waitingForConsumer,
			Consumers:          consumers,
			Events:             pvcEvents,
		}
		if err := addStorageOutputBytes(&totalBytes, estimateStorageClaimBytes(&claim)); err != nil {
			return StorageSnapshot{}, err
		}
		claims = append(claims, claim)
	}

	return StorageSnapshot{
		AsOf:      storageNow().UTC().UnixMilli(),
		Namespace: namespace,
		Sources:   sources,
		Claims:    claims,
	}, nil
}
