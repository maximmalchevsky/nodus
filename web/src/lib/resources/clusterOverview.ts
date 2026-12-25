import { get } from 'svelte/store';
import type { RawResource, ResourceKind } from '../api/types';
import { localeStore, tr, type AppLocale } from '../i18n';
import {
	getSchema,
	itemStatusBucket,
	calculatePodRestarts,
	calculatePodStatus,
	calculatePodReady,
	podStatusLabel,
	formatAge
} from './schemaRegistry';
import type { ResourceMetricsList } from '../api/telemetry';
import { formatCpu, formatMemory, formatPercent } from '../api/telemetry';
import {
	hasMissingRegularContainerMetrics,
	isMetricsSampleValidForResource,
	parseK8sCpuCores,
	parseK8sMemoryMiB
} from './tableMetrics';
import {
	expiryState,
	orderCertificates,
	type CalendarCertificate
} from '../api/certificates';
import { resourceReferencePath } from './resourceLinks';

export type SourceState = 'ok' | 'forbidden' | 'unavailable' | 'error' | 'namespace-required';

export interface OverviewSourceStatus {
	status: SourceState;
	count?: number;
	message?: string;
}

export interface CapacitySummary {
	available: boolean;
	usedFormatted: string;
	allocatableFormatted: string;
	percentFormatted: string;
	percentValue: number | null;
	reportingNodes: number;
	comparableNodes: number;
	totalNodes: number;
}

export interface OverviewPodIssue {
	name: string;
	namespace: string;
	status: string;
	statusClass: string;
	readyLabel: string;
	restarts: number;
	href: string;
}

export interface OverviewWorkloadIssue {
	kind: string;
	resourceKind: ResourceKind;
	name: string;
	namespace: string;
	readyLabel: string;
	href: string;
}

export interface OverviewWarningEvent {
	id: string;
	namespace: string;
	reason: string;
	message: string;
	involvedLabel: string;
	involvedHref: string | null;
	age: string;
	timestampMs: number;
}

export interface OverviewCertRow {
	name: string;
	namespace: string;
	notAfter?: string;
	state: 'expired' | 'soon' | 'valid' | 'unknown';
	readyStatus: string;
	ingresses: string[];
	href: string;
}

export interface OverviewMetricConsumer {
	name: string;
	namespace: string;
	cpuText: string;
	memoryText: string;
	cpuCores: number;
	memoryMiB: number;
	partial?: boolean;
	href: string;
}

export interface ClusterOverviewModel {
	clusterId: string;
	namespace: string;
	sources: {
		nodes: OverviewSourceStatus;
		pods: OverviewSourceStatus;
		workloads: OverviewSourceStatus;
		events: OverviewSourceStatus;
		nodeMetrics: OverviewSourceStatus;
		podMetrics: OverviewSourceStatus;
		certificates: OverviewSourceStatus & { scopeNote: string };
	};
	cpu: CapacitySummary;
	memory: CapacitySummary;
	nodeSummary: {
		available: boolean;
		total: number;
		ready: number;
		notReady: number;
		unreadyNodes: { name: string; reason: string; href: string }[];
	};
	podSummary: {
		available: boolean;
		total: number;
		running: number;
		warn: number;
		error: number;
		completed: number;
		unknown: number;
		totalRestarts: number;
		problemPods: OverviewPodIssue[];
		topRestarts: OverviewPodIssue[];
	};
	problemWorkloads: OverviewWorkloadIssue[];
	warnings: {
		available: boolean;
		total: number;
		items: OverviewWarningEvent[];
	};
	certificates: OverviewCertRow[];
	topPodConsumers: OverviewMetricConsumer[];
}

export interface BuildOverviewInput {
	clusterId: string;
	namespace: string;
	nodes: RawResource[];
	nodesStatus: OverviewSourceStatus;
	pods: RawResource[];
	podsStatus: OverviewSourceStatus;
	deployments: RawResource[];
	statefulsets: RawResource[];
	daemonsets: RawResource[];
	workloadsStatus: OverviewSourceStatus;
	events: RawResource[];
	eventsStatus: OverviewSourceStatus;
	nodeMetrics: ResourceMetricsList | null;
	nodeMetricsStatus: OverviewSourceStatus;
	podMetrics: ResourceMetricsList | null;
	podMetricsStatus: OverviewSourceStatus;
	certificates: CalendarCertificate[];
	certificatesStatus: OverviewSourceStatus & { scopeNote: string };
	nowMs?: number;
	locale?: AppLocale;
}

function itemHref(clusterId: string, kind: ResourceKind, ns: string | undefined, name: string): string {
	const nsSeg = ns ? encodeURIComponent(ns) : '_cluster';
	return `/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(kind)}/${nsSeg}/${encodeURIComponent(name)}`;
}

export function buildClusterOverview(input: BuildOverviewInput): ClusterOverviewModel {
	const { clusterId, namespace } = input;
	const nowMs = input.nowMs ?? Date.now();

	// Nodes summary & CPU/RAM coverage
	const unreadyNodes: { name: string; reason: string; href: string }[] = [];
	let readyNodes = 0;
	const nodeByName = new Map<string, RawResource>();

	for (const node of input.nodes) {
		nodeByName.set(node.metadata.name, node);
		const conds = Array.isArray((node.status as any)?.conditions) ? (node.status as any).conditions : [];
		const readyCond = conds.find((c: any) => c.type === 'Ready');
		if (readyCond?.status === 'True') {
			readyNodes++;
		} else {
			const pressure = conds
				.filter((c: any) => c.type !== 'Ready' && c.status === 'True')
				.map((c: any) => c.type);
			unreadyNodes.push({
				name: node.metadata.name,
				reason: readyCond?.reason || pressure.join(', ') || 'NotReady',
				href: itemHref(clusterId, 'nodes', undefined, node.metadata.name)
			});
		}
	}

	let cpuUsed = 0;
	let cpuAllocTotal = 0;
	let cpuComparable = 0;
	let cpuReporting = 0;
	let memUsed = 0;
	let memAllocTotal = 0;
	let memComparable = 0;
	let memReporting = 0;

	if (input.nodesStatus.status === 'ok' && input.nodeMetricsStatus.status === 'ok' && input.nodeMetrics) {
		for (const sample of input.nodeMetrics.items) {
			const nodeObj = nodeByName.get(sample.name);
			if (!nodeObj || !isMetricsSampleValidForResource(nodeObj, sample)) {
				continue;
			}
			const alloc = (nodeObj.status as Record<string, any> | undefined)?.allocatable;
			if (sample.usage.cpu) {
				const allocCpu = parseK8sCpuCores(alloc?.cpu);
				cpuUsed += sample.usage.cpu.value;
				cpuReporting++;
				if (allocCpu && allocCpu > 0) {
					cpuAllocTotal += allocCpu;
					cpuComparable++;
				}
			}
			if (sample.usage.memory) {
				const allocMem = parseK8sMemoryMiB(alloc?.memory);
				memUsed += sample.usage.memory.value;
				memReporting++;
				if (allocMem && allocMem > 0) {
					memAllocTotal += allocMem;
					memComparable++;
				}
			}
		}
	} else if (input.nodeMetricsStatus.status === 'ok' && input.nodeMetrics) {
		for (const sample of input.nodeMetrics.items) {
			if (sample.usage.cpu) {
				cpuUsed += sample.usage.cpu.value;
				cpuReporting++;
			}
			if (sample.usage.memory) {
				memUsed += sample.usage.memory.value;
				memReporting++;
			}
		}
	}

	const cpuComparableComplete =
		input.nodesStatus.status === 'ok' &&
		input.nodes.length > 0 &&
		cpuComparable === input.nodes.length &&
		cpuReporting === input.nodes.length &&
		cpuAllocTotal > 0;
	const memComparableComplete =
		input.nodesStatus.status === 'ok' &&
		input.nodes.length > 0 &&
		memComparable === input.nodes.length &&
		memReporting === input.nodes.length &&
		memAllocTotal > 0;

	const cpuPct = cpuComparableComplete ? (cpuUsed / cpuAllocTotal) * 100 : null;
	const memPct = memComparableComplete ? (memUsed / memAllocTotal) * 100 : null;

	// Pods summary classified identically to the Pods table (all states preserved)
	let running = 0;
	let warn = 0;
	let error = 0;
	let completed = 0;
	let unknown = 0;
	let totalRestarts = 0;
	const problemPods: OverviewPodIssue[] = [];
	const allRestartPods: OverviewPodIssue[] = [];

	for (const pod of input.pods) {
		const st = calculatePodStatus(pod);
		const bucket = itemStatusBucket('pods', pod);
		const restarts = calculatePodRestarts(pod);
		totalRestarts += restarts;
		const ns = pod.metadata.namespace || 'default';
		const issue: OverviewPodIssue = {
			name: pod.metadata.name,
			namespace: ns,
			status: podStatusLabel(st),
			readyLabel: calculatePodReady(pod),
			statusClass: st.statusClass,
			restarts,
			href: itemHref(clusterId, 'pods', ns, pod.metadata.name)
		};

		switch (bucket?.id) {
			case 'running':
				running++;
				break;
			case 'warn':
				warn++;
				break;
			case 'error':
				error++;
				break;
			case 'completed':
				completed++;
				break;
			default:
				unknown++;
				break;
		}

		if (st.statusClass === 'status-error' || st.statusClass === 'status-warn' || pod.metadata.deletionTimestamp) {
			problemPods.push(issue);
		}
		if (restarts > 0) {
			allRestartPods.push(issue);
		}
	}

	problemPods.sort((a, b) => {
		const scoreA = a.statusClass === 'status-error' ? 2 : 1;
		const scoreB = b.statusClass === 'status-error' ? 2 : 1;
		return scoreB - scoreA || b.restarts - a.restarts || a.name.localeCompare(b.name);
	});
	allRestartPods.sort((a, b) => b.restarts - a.restarts || a.name.localeCompare(b.name));

	// Problem workloads
	const problemWorkloads: OverviewWorkloadIssue[] = [];
	for (const dep of input.deployments) {
		const specReplicas = (dep.spec as any)?.replicas ?? 1;
		const readyReplicas = (dep.status as any)?.readyReplicas ?? 0;
		if (readyReplicas < specReplicas) {
			const ns = dep.metadata.namespace || 'default';
			problemWorkloads.push({
				kind: 'Deployment',
				resourceKind: 'deployments',
				name: dep.metadata.name,
				namespace: ns,
				readyLabel: `${readyReplicas}/${specReplicas}`,
				href: itemHref(clusterId, 'deployments', ns, dep.metadata.name)
			});
		}
	}
	for (const sts of input.statefulsets) {
		const specReplicas = (sts.spec as any)?.replicas ?? 1;
		const readyReplicas = (sts.status as any)?.readyReplicas ?? 0;
		if (readyReplicas < specReplicas) {
			const ns = sts.metadata.namespace || 'default';
			problemWorkloads.push({
				kind: 'StatefulSet',
				resourceKind: 'statefulsets',
				name: sts.metadata.name,
				namespace: ns,
				readyLabel: `${readyReplicas}/${specReplicas}`,
				href: itemHref(clusterId, 'statefulsets', ns, sts.metadata.name)
			});
		}
	}
	for (const ds of input.daemonsets) {
		const desired = (ds.status as any)?.desiredNumberScheduled ?? 0;
		const ready = (ds.status as any)?.numberReady ?? 0;
		if (ready < desired) {
			const ns = ds.metadata.namespace || 'default';
			problemWorkloads.push({
				kind: 'DaemonSet',
				resourceKind: 'daemonsets',
				name: ds.metadata.name,
				namespace: ns,
				readyLabel: `${ready}/${desired}`,
				href: itemHref(clusterId, 'daemonsets', ns, ds.metadata.name)
			});
		}
	}

	// Warning events sorted newest first
	const warningItems: OverviewWarningEvent[] = [];
	for (const ev of input.events) {
		if ((ev as any).type !== 'Warning') continue;
		const tsStr = (ev as any).lastTimestamp || (ev as any).eventTime || ev.metadata.creationTimestamp;
		const tsMs = tsStr ? new Date(tsStr).getTime() : 0;
		const inv = (ev as any).involvedObject as { apiVersion?: string; kind?: string; name?: string; namespace?: string } | undefined;
		const involvedLabel = inv?.kind && inv?.name ? `${inv.kind}/${inv.name}` : inv?.name || '—';
		const ns = ev.metadata.namespace || inv?.namespace || 'default';
		const involvedHref = inv ? resourceReferencePath(clusterId, inv, ns) : null;
		warningItems.push({
			id: ev.metadata.uid || `${ns}:${ev.metadata.name}`,
			namespace: ns,
			reason: (ev as any).reason || 'Warning',
			message: (ev as any).message || '—',
			involvedLabel,
			involvedHref,
			age: formatAge(tsStr),
			timestampMs: Number.isFinite(tsMs) ? tsMs : 0
		});
	}
	warningItems.sort((a, b) => b.timestampMs - a.timestampMs);

	// Top Pod metrics consumers (reject stale metrics for missing/recreated Pods)
	const podByKey = new Map<string, RawResource>();
	for (const pod of input.pods) {
		podByKey.set(`${pod.metadata.namespace || 'default'}/${pod.metadata.name}`, pod);
	}
	const topPodConsumers: OverviewMetricConsumer[] = [];
	if (input.podMetricsStatus.status === 'ok' && input.podMetrics) {
		for (const item of input.podMetrics.items) {
			const ns = item.namespace || 'default';
			let matchedPod: RawResource | undefined;
			if (input.podsStatus.status === 'ok') {
				matchedPod = podByKey.get(`${ns}/${item.name}`);
				if (!matchedPod || !isMetricsSampleValidForResource(matchedPod, item)) {
					continue;
				}
			}
			const missingContainer = matchedPod ? hasMissingRegularContainerMetrics(matchedPod, item) : false;
			const effectiveCpu = missingContainer ? undefined : item.usage.cpu;
			const effectiveMem = missingContainer ? undefined : item.usage.memory;
			const incompleteLabel = item.partial || missingContainer
				? tr(input.locale ?? get(localeStore), '— (неполн.)', '— (incomplete)')
				: '—';
			topPodConsumers.push({
				name: item.name,
				namespace: ns,
				cpuText: effectiveCpu ? formatCpu(effectiveCpu) : incompleteLabel,
				memoryText: effectiveMem ? formatMemory(effectiveMem) : incompleteLabel,
				cpuCores: effectiveCpu?.value ?? -1,
				memoryMiB: effectiveMem?.value ?? -1,
				partial: Boolean(item.partial || missingContainer),
				href: itemHref(clusterId, 'pods', ns, item.name)
			});
		}
		topPodConsumers.sort((a, b) => b.cpuCores - a.cpuCores || b.memoryMiB - a.memoryMiB);
	}

	// Expiring / ordered certificates
	const orderedCerts = orderCertificates(input.certificates).map((cert) => ({
		name: cert.name,
		namespace: cert.namespace,
		notAfter: cert.notAfter,
		state: expiryState(cert.notAfter, nowMs),
		readyStatus: cert.ready?.status || 'Unknown',
		ingresses: cert.ingresses || [],
		href: `/c/${encodeURIComponent(clusterId)}/certificates?ns=${encodeURIComponent(cert.namespace)}`
	}));

	return {
		clusterId,
		namespace,
		sources: {
			nodes: input.nodesStatus,
			pods: input.podsStatus,
			workloads: input.workloadsStatus,
			events: input.eventsStatus,
			nodeMetrics: input.nodeMetricsStatus,
			podMetrics: input.podMetricsStatus,
			certificates: input.certificatesStatus
		},
		cpu: {
			available: input.nodeMetricsStatus.status === 'ok' && cpuReporting > 0,
			usedFormatted: cpuReporting > 0 ? formatCpu({ value: cpuUsed }) : '—',
			allocatableFormatted: cpuComparableComplete ? formatCpu({ value: cpuAllocTotal }) : '—',
			percentFormatted: cpuPct !== null ? formatPercent(cpuPct) : '—',
			percentValue: cpuPct,
			reportingNodes: cpuReporting,
			comparableNodes: cpuComparable,
			totalNodes: input.nodes.length
		},
		memory: {
			available: input.nodeMetricsStatus.status === 'ok' && memReporting > 0,
			usedFormatted: memReporting > 0 ? formatMemory({ value: memUsed }) : '—',
			allocatableFormatted: memComparableComplete ? formatMemory({ value: memAllocTotal }) : '—',
			percentFormatted: memPct !== null ? formatPercent(memPct) : '—',
			percentValue: memPct,
			reportingNodes: memReporting,
			comparableNodes: memComparable,
			totalNodes: input.nodes.length
		},
		nodeSummary: {
			available: input.nodesStatus.status === 'ok',
			total: input.nodes.length,
			ready: readyNodes,
			notReady: Math.max(0, input.nodes.length - readyNodes),
			unreadyNodes: unreadyNodes.slice(0, 10)
		},
		podSummary: {
			available: input.podsStatus.status === 'ok',
			total: input.pods.length,
			running,
			warn,
			error,
			completed,
			unknown,
			totalRestarts,
			problemPods: problemPods.slice(0, 15),
			topRestarts: allRestartPods.slice(0, 10)
		},
		problemWorkloads: problemWorkloads.slice(0, 12),
		warnings: {
			available: input.eventsStatus.status === 'ok',
			total: warningItems.length,
			items: warningItems.slice(0, 15)
		},
		certificates: orderedCerts.slice(0, 10),
		topPodConsumers: topPodConsumers.slice(0, 8)
	};
}

export function formatOverviewSectionUrl(clusterId: string, kind: ResourceKind, ns: string): string {
	const schema = getSchema(kind);
	const base = `/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(kind)}`;
	if (schema.scope !== 'Cluster' && ns && ns !== '*') {
		return `${base}?ns=${encodeURIComponent(ns)}`;
	}
	return base;
}
