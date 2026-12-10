import type { RawResource, ResourceKind } from '../api/types';

export type ResourceScope = 'Cluster' | 'Namespaced';
export type ResourceGroupId = 'cluster' | 'workloads' | 'network' | 'configuration' | 'storage';

export interface ColumnDefinition {
	id: string;
	header: string;
	align?: 'left' | 'right' | 'center';
	defaultVisible?: boolean;
	minWidth?: string;
	accessor: (item: RawResource) => string | number;
	renderClass?: (item: RawResource) => string;
}

export interface ResourceSummary {
	text: string;
	alert?: boolean;
	attention?: string;
	attentionTone?: 'error' | 'warn';
}

export interface ResourceSchema {
	key: ResourceKind;
	kind: string;
	apiVersion: string;
	scope: ResourceScope;
	group: ResourceGroupId;
	displayName: string;
	singularName: string;
	columns: ColumnDefinition[];
	getSummary: (items: RawResource[]) => ResourceSummary;
}

export const ALL_RESOURCE_KINDS: ResourceKind[] = [
	'nodes',
	'namespaces',
	'persistentvolumes',
	'pods',
	'events',
	'services',
	'configmaps',
	'secrets',
	'persistentvolumeclaims',
	'deployments',
	'replicasets',
	'statefulsets',
	'daemonsets',
	'jobs',
	'cronjobs',
	'ingresses',
	'networkpolicies'
];

export const RESOURCE_GROUPS: { id: ResourceGroupId; title: string; kinds: ResourceKind[] }[] = [
	{
		id: 'cluster',
		title: 'Cluster',
		kinds: ['nodes', 'namespaces', 'events']
	},
	{
		id: 'workloads',
		title: 'Workloads',
		kinds: ['pods', 'deployments', 'replicasets', 'statefulsets', 'daemonsets', 'jobs', 'cronjobs']
	},
	{
		id: 'network',
		title: 'Network',
		kinds: ['services', 'ingresses', 'networkpolicies']
	},
	{
		id: 'configuration',
		title: 'Configuration',
		kinds: ['configmaps', 'secrets']
	},
	{
		id: 'storage',
		title: 'Storage',
		kinds: ['persistentvolumeclaims', 'persistentvolumes']
	}
];

export function formatAge(timestamp?: string): string {
	if (!timestamp) return '—';
	const created = new Date(timestamp).getTime();
	if (isNaN(created)) return '—';
	const now = Date.now();
	const diff = Math.max(0, now - created);
	const seconds = Math.floor(diff / 1000);
	if (seconds < 60) return `${seconds}s`;
	const minutes = Math.floor(seconds / 60);
	if (minutes < 60) return `${minutes}m`;
	const hours = Math.floor(minutes / 60);
	if (hours < 24) return `${hours}h`;
	const days = Math.floor(hours / 24);
	if (days < 365) return `${days}d`;
	const years = Math.floor(days / 365);
	return `${years}y`;
}

export function calculatePodRestarts(pod: RawResource): number {
	const status = pod.status as Record<string, any> | undefined;
	if (!status) return 0;
	let restarts = 0;
	if (Array.isArray(status.containerStatuses)) {
		for (const cs of status.containerStatuses) {
			if (typeof cs.restartCount === 'number') {
				restarts += cs.restartCount;
			}
		}
	}
	if (Array.isArray(status.initContainerStatuses)) {
		for (const cs of status.initContainerStatuses) {
			if (typeof cs.restartCount === 'number') {
				restarts += cs.restartCount;
			}
		}
	}
	return restarts;
}

export function calculatePodReady(pod: RawResource): string {
	const spec = pod.spec as Record<string, any> | undefined;
	const status = pod.status as Record<string, any> | undefined;
	const total = Array.isArray(spec?.containers) ? spec.containers.length : 0;
	let ready = 0;
	if (Array.isArray(status?.containerStatuses)) {
		for (const cs of status.containerStatuses) {
			if (cs.ready) ready++;
		}
	}
	return `${ready}/${total}`;
}

export function calculatePodLastRestart(pod: RawResource): string {
	const status = pod.status as Record<string, any> | undefined;
	if (!status) return '—';

	let latestTime: number | null = null;
	const checkStatus = (cs: any) => {
		const finishedAt = cs?.lastState?.terminated?.finishedAt || cs?.state?.terminated?.finishedAt;
		if (finishedAt) {
			const t = new Date(finishedAt).getTime();
			if (!isNaN(t) && (latestTime === null || t > latestTime)) {
				latestTime = t;
			}
		}
	};

	if (Array.isArray(status.containerStatuses)) {
		status.containerStatuses.forEach(checkStatus);
	}
	if (Array.isArray(status.initContainerStatuses)) {
		status.initContainerStatuses.forEach(checkStatus);
	}

	return latestTime !== null ? formatAge(new Date(latestTime).toISOString()) : '—';
}

export function calculatePodReason(pod: RawResource): string {
	const status = pod.status as Record<string, any> | undefined;
	if (!status) return '—';

	if (Array.isArray(status.initContainerStatuses)) {
		for (const cs of status.initContainerStatuses) {
			if (cs?.state?.waiting?.reason) return cs.state.waiting.reason;
			if (cs?.state?.terminated?.reason && cs.state.terminated.exitCode !== 0) {
				return cs.state.terminated.reason;
			}
		}
	}
	if (Array.isArray(status.containerStatuses)) {
		for (const cs of status.containerStatuses) {
			if (cs?.state?.waiting?.reason) return cs.state.waiting.reason;
			if (cs?.state?.terminated?.reason) return cs.state.terminated.reason;
		}
	}

	const condition = Array.isArray(status.conditions)
		? status.conditions.find(c => c?.status === 'False' && c.type === 'PodScheduled' && c.reason)
		: undefined;
	return status.reason || condition?.reason || '—';
}

export function calculatePodStatus(pod: RawResource): { status: string; statusClass: string } {
	if (pod.metadata.deletionTimestamp) {
		return { status: 'Terminating', statusClass: 'status-warn' };
	}
	const status = pod.status as Record<string, any> | undefined;
	const phase = status?.phase || 'Unknown';

	if (Array.isArray(status?.initContainerStatuses)) {
		for (const cs of status.initContainerStatuses) {
			if (cs.state?.waiting && cs.state.waiting.reason) {
				const r = cs.state.waiting.reason;
				if (r === 'CrashLoopBackOff' || r === 'ImagePullBackOff' || r === 'ErrImagePull') {
					return { status: `Init:${r}`, statusClass: 'status-error' };
				}
				return { status: `Init:${r}`, statusClass: 'status-warn' };
			}
			if (cs.state?.terminated && cs.state.terminated.exitCode !== 0) {
				return { status: `Init:ExitCode(${cs.state.terminated.exitCode})`, statusClass: 'status-error' };
			}
		}
	}

	if (Array.isArray(status?.containerStatuses)) {
		for (const cs of status.containerStatuses) {
			if (cs.state?.waiting && cs.state.waiting.reason) {
				const r = cs.state.waiting.reason;
				if (r === 'CrashLoopBackOff' || r === 'ImagePullBackOff' || r === 'ErrImagePull') {
					return { status: r, statusClass: 'status-error' };
				}
				return { status: r, statusClass: 'status-warn' };
			}
			if (cs.state?.terminated && cs.state.terminated.exitCode !== 0) {
				return { status: `Error(${cs.state.terminated.exitCode})`, statusClass: 'status-error' };
			}
		}
	}

	if (phase === 'Running') {
		let allReady = true;
		if (Array.isArray(status?.containerStatuses)) {
			for (const cs of status.containerStatuses) {
				if (!cs.ready) allReady = false;
			}
		}
		if (allReady) {
			return { status: 'Running', statusClass: 'status-running' };
		}
		return { status: 'Running', statusClass: 'status-warn' };
	}

	if (phase === 'Succeeded') {
		return { status: 'Completed', statusClass: 'status-muted' };
	}
	if (phase === 'Failed') {
		return { status: 'Failed', statusClass: 'status-error' };
	}
	if (phase === 'Pending') {
		return { status: 'Pending', statusClass: 'status-warn' };
	}

	return { status: phase, statusClass: 'status-muted' };
}

export function formatPorts(spec?: Record<string, any>): string {
	if (!spec || !Array.isArray(spec.ports) || spec.ports.length === 0) return '—';
	return spec.ports
		.map((p: any) => {
			const port = p.port ?? '';
			const proto = p.protocol ? `/${p.protocol}` : '';
			const nodePort = p.nodePort ? `:${p.nodePort}` : '';
			return `${port}${nodePort}${proto}`;
		})
		.join(', ');
}

export function formatIngressHosts(spec?: Record<string, any>): string {
	if (!spec || !Array.isArray(spec.rules) || spec.rules.length === 0) return '—';
	const hosts = spec.rules.map((r: any) => r.host || '*').filter(Boolean);
	return hosts.length > 0 ? hosts.join(', ') : '—';
}

export function formatIngressEndpoints(status?: Record<string, any>): string {
	const ing = status?.loadBalancer?.ingress;
	if (!Array.isArray(ing) || ing.length === 0) return '—';
	return ing.map((i: any) => i.ip || i.hostname).filter(Boolean).join(', ') || '—';
}

const SCHEMAS: Record<ResourceKind, ResourceSchema> = {
	nodes: {
		key: 'nodes',
		kind: 'Node',
		apiVersion: 'v1',
		scope: 'Cluster',
		group: 'cluster',
		displayName: 'Nodes',
		singularName: 'Node',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'status',
				header: 'Status',
				accessor: (item) => {
					const conds = (item.status as any)?.conditions;
					if (Array.isArray(conds)) {
						const readyCond = conds.find((c: any) => c.type === 'Ready');
						return readyCond?.status === 'True' ? 'Ready' : 'NotReady';
					}
					return 'Unknown';
				},
				renderClass: (item) => {
					const conds = (item.status as any)?.conditions;
					if (Array.isArray(conds)) {
						const readyCond = conds.find((c: any) => c.type === 'Ready');
						return readyCond?.status === 'True' ? 'status-running' : 'status-error';
					}
					return 'status-muted';
				}
			},
			{
				id: 'roles',
				header: 'Roles',
				accessor: (item) => {
					const labels = item.metadata.labels || {};
					const roles: string[] = [];
					for (const k of Object.keys(labels)) {
						if (k.startsWith('node-role.kubernetes.io/')) {
							roles.push(k.replace('node-role.kubernetes.io/', ''));
						}
					}
					return roles.length > 0 ? roles.join(', ') : '<none>';
				}
			},
			{
				id: 'version',
				header: 'Version',
				accessor: (item) => (item.status as any)?.nodeInfo?.kubeletVersion || '—'
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: (items) => {
			if (items.length === 0) return { text: '' };
			let readyCount = 0;
			for (const it of items) {
				const conds = (it.status as any)?.conditions;
				if (Array.isArray(conds) && conds.find((c: any) => c.type === 'Ready' && c.status === 'True')) {
					readyCount++;
				}
			}
			const notReady = items.length - readyCount;
			return {
				text: `${readyCount} ready`,
				attention: notReady > 0 ? `${notReady} not ready` : undefined
			};
		}
	},

	namespaces: {
		key: 'namespaces',
		kind: 'Namespace',
		apiVersion: 'v1',
		scope: 'Cluster',
		group: 'cluster',
		displayName: 'Namespaces',
		singularName: 'Namespace',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'status',
				header: 'Status',
				accessor: (item) => (item.status as any)?.phase || 'Active',
				renderClass: (item) =>
					(item.status as any)?.phase === 'Active' ? 'status-running' : 'status-warn'
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: (items) => {
			if (items.length === 0) return { text: '' };
			let active = 0;
			for (const it of items) {
				if ((it.status as any)?.phase === 'Active') active++;
			}
			const inactive = items.length - active;
			return {
				text: `${active} active`,
				attention: inactive > 0 ? `${inactive} inactive` : undefined,
				attentionTone: 'warn'
			};
		}
	},

	events: {
		key: 'events',
		kind: 'Event',
		apiVersion: 'v1',
		scope: 'Namespaced',
		group: 'cluster',
		displayName: 'Events',
		singularName: 'Event',
		columns: [
			{
				id: 'lastSeen',
				header: 'Last Seen',
				accessor: (item) =>
					formatAge((item as any).lastTimestamp || (item as any).eventTime || item.metadata.creationTimestamp)
			},
			{
				id: 'type',
				header: 'Type',
				accessor: (item) => (item as any).type || 'Normal',
				renderClass: (item) =>
					(item as any).type === 'Warning' ? 'status-warn' : 'status-muted'
			},
			{
				id: 'reason',
				header: 'Reason',
				accessor: (item) => (item as any).reason || '—'
			},
			{
				id: 'object',
				header: 'Object',
				accessor: (item) => {
					const inv = (item as any).involvedObject;
					if (!inv) return '—';
					return `${inv.kind || ''}/${inv.name || ''}`;
				}
			},
			{
				id: 'message',
				header: 'Message',
				accessor: (item) => (item as any).message || '—'
			}
		],
		getSummary: (items) => {
			if (items.length === 0) return { text: '' };
			let normal = 0;
			let warnings = 0;
			for (const it of items) {
				const eventType = (it as any).type;
				if (eventType === 'Warning') warnings++;
				else if (eventType === 'Normal') normal++;
			}
			return {
				text: normal > 0 ? `${normal} normal` : '',
				attention: warnings > 0 ? `${warnings} warnings` : undefined,
				attentionTone: 'warn'
			};
		}
	},

	pods: {
		key: 'pods',
		kind: 'Pod',
		apiVersion: 'v1',
		scope: 'Namespaced',
		group: 'workloads',
		displayName: 'Pods',
		singularName: 'Pod',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'status',
				header: 'Status',
				accessor: (item) => {
					const { status, statusClass } = calculatePodStatus(item);
					return status === 'Running' && statusClass === 'status-warn' ? 'Not ready' : status;
				},
				renderClass: (item) => calculatePodStatus(item).statusClass
			},
			{
				id: 'ready',
				header: 'Ready',
				align: 'right',
				accessor: (item) => calculatePodReady(item)
			},
			{
				id: 'restarts',
				header: 'Restarts',
				align: 'right',
				accessor: (item) => calculatePodRestarts(item)
			},
			{
				id: 'lastRestart',
				header: 'Last Restart',
				align: 'right',
				defaultVisible: false,
				accessor: (item) => calculatePodLastRestart(item)
			},
			{
				id: 'reason',
				header: 'Reason',
				defaultVisible: false,
				accessor: (item) => calculatePodReason(item)
			},
			{
				id: 'node',
				header: 'Node',
				defaultVisible: false,
				accessor: (item) => (item.spec as any)?.nodeName || '—'
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: (items) => {
			if (items.length === 0) return { text: '' };
			let running = 0;
			let errors = 0;
			let totalRestarts = 0;
			for (const it of items) {
				const res = calculatePodStatus(it);
				if (res.statusClass === 'status-running') running++;
				if (res.statusClass === 'status-error') errors++;
				totalRestarts += calculatePodRestarts(it);
			}
			return {
				text: `${running} running · ${totalRestarts} restarts`,
				attention: errors > 0 ? `${errors} with errors` : undefined
			};
		}
	},

	deployments: {
		key: 'deployments',
		kind: 'Deployment',
		apiVersion: 'apps/v1',
		scope: 'Namespaced',
		group: 'workloads',
		displayName: 'Deployments',
		singularName: 'Deployment',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'ready',
				header: 'Ready',
				align: 'right',
				accessor: (item) => {
					const status = (item.status as any) || {};
					const spec = (item.spec as any) || {};
					return `${status.readyReplicas || 0}/${spec.replicas ?? 1}`;
				},
				renderClass: (item) => {
					const status = (item.status as any) || {};
					const spec = (item.spec as any) || {};
					const desired = spec.replicas ?? 1;
					return (status.readyReplicas || 0) >= desired ? 'status-running' : 'status-warn';
				}
			},
			{
				id: 'upToDate',
				header: 'Up-to-date',
				align: 'right',
				accessor: (item) => (item.status as any)?.updatedReplicas ?? 0
			},
			{
				id: 'available',
				header: 'Available',
				align: 'right',
				accessor: (item) => (item.status as any)?.availableReplicas ?? 0
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: (items) => {
			if (items.length === 0) return { text: '' };
			let ready = 0;
			for (const it of items) {
				const status = (it.status as any) || {};
				const spec = (it.spec as any) || {};
				if ((status.readyReplicas || 0) >= (spec.replicas ?? 1)) ready++;
			}
			const notReady = items.length - ready;
			return {
				text: `${ready} ready`,
				attention: notReady > 0 ? `${notReady} not ready` : undefined,
				attentionTone: 'warn'
			};
		}
	},

	replicasets: {
		key: 'replicasets',
		kind: 'ReplicaSet',
		apiVersion: 'apps/v1',
		scope: 'Namespaced',
		group: 'workloads',
		displayName: 'ReplicaSets',
		singularName: 'ReplicaSet',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'desired',
				header: 'Desired',
				align: 'right',
				accessor: (item) => (item.spec as any)?.replicas ?? 0
			},
			{
				id: 'current',
				header: 'Current',
				align: 'right',
				accessor: (item) => (item.status as any)?.replicas ?? 0
			},
			{
				id: 'ready',
				header: 'Ready',
				align: 'right',
				accessor: (item) => (item.status as any)?.readyReplicas ?? 0
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	statefulsets: {
		key: 'statefulsets',
		kind: 'StatefulSet',
		apiVersion: 'apps/v1',
		scope: 'Namespaced',
		group: 'workloads',
		displayName: 'StatefulSets',
		singularName: 'StatefulSet',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'ready',
				header: 'Ready',
				align: 'right',
				accessor: (item) => {
					const status = (item.status as any) || {};
					const spec = (item.spec as any) || {};
					return `${status.readyReplicas || 0}/${spec.replicas ?? 1}`;
				},
				renderClass: (item) => {
					const status = (item.status as any) || {};
					const spec = (item.spec as any) || {};
					return (status.readyReplicas || 0) >= (spec.replicas ?? 1) ? 'status-running' : 'status-warn';
				}
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: (items) => {
			if (items.length === 0) return { text: '' };
			let ready = 0;
			for (const it of items) {
				const status = (it.status as any) || {};
				const spec = (it.spec as any) || {};
				if ((status.readyReplicas || 0) >= (spec.replicas ?? 1)) ready++;
			}
			const notReady = items.length - ready;
			return {
				text: `${ready} ready`,
				attention: notReady > 0 ? `${notReady} not ready` : undefined,
				attentionTone: 'warn'
			};
		}
	},

	daemonsets: {
		key: 'daemonsets',
		kind: 'DaemonSet',
		apiVersion: 'apps/v1',
		scope: 'Namespaced',
		group: 'workloads',
		displayName: 'DaemonSets',
		singularName: 'DaemonSet',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'desired',
				header: 'Desired',
				align: 'right',
				accessor: (item) => (item.status as any)?.desiredNumberScheduled ?? 0
			},
			{
				id: 'current',
				header: 'Current',
				align: 'right',
				accessor: (item) => (item.status as any)?.currentNumberScheduled ?? 0
			},
			{
				id: 'ready',
				header: 'Ready',
				align: 'right',
				accessor: (item) => (item.status as any)?.numberReady ?? 0
			},
			{
				id: 'upToDate',
				header: 'Up-to-date',
				align: 'right',
				accessor: (item) => (item.status as any)?.updatedNumberScheduled ?? 0
			},
			{
				id: 'available',
				header: 'Available',
				align: 'right',
				accessor: (item) => (item.status as any)?.numberAvailable ?? 0
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	jobs: {
		key: 'jobs',
		kind: 'Job',
		apiVersion: 'batch/v1',
		scope: 'Namespaced',
		group: 'workloads',
		displayName: 'Jobs',
		singularName: 'Job',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'completions',
				header: 'Completions',
				align: 'right',
				accessor: (item) => {
					const status = (item.status as any) || {};
					const spec = (item.spec as any) || {};
					return `${status.succeeded || 0}/${spec.completions ?? 1}`;
				},
				renderClass: (item) => {
					const status = (item.status as any) || {};
					const spec = (item.spec as any) || {};
					return (status.succeeded || 0) >= (spec.completions ?? 1) ? 'status-running' : 'status-warn';
				}
			},
			{
				id: 'duration',
				header: 'Duration',
				align: 'right',
				accessor: (item) => {
					const status = (item.status as any) || {};
					if (status.startTime && status.completionTime) {
						const start = new Date(status.startTime).getTime();
						const end = new Date(status.completionTime).getTime();
						const sec = Math.floor((end - start) / 1000);
						return `${sec}s`;
					}
					return '—';
				}
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	cronjobs: {
		key: 'cronjobs',
		kind: 'CronJob',
		apiVersion: 'batch/v1',
		scope: 'Namespaced',
		group: 'workloads',
		displayName: 'CronJobs',
		singularName: 'CronJob',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'schedule',
				header: 'Schedule',
				accessor: (item) => (item.spec as any)?.schedule || '—'
			},
			{
				id: 'suspend',
				header: 'Suspend',
				accessor: (item) => ((item.spec as any)?.suspend ? 'True' : 'False')
			},
			{
				id: 'active',
				header: 'Active',
				align: 'right',
				accessor: (item) => ((item.status as any)?.active || []).length
			},
			{
				id: 'lastSchedule',
				header: 'Last Schedule',
				align: 'right',
				accessor: (item) => formatAge((item.status as any)?.lastScheduleTime)
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	services: {
		key: 'services',
		kind: 'Service',
		apiVersion: 'v1',
		scope: 'Namespaced',
		group: 'network',
		displayName: 'Services',
		singularName: 'Service',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'type',
				header: 'Type',
				accessor: (item) => (item.spec as any)?.type || 'ClusterIP'
			},
			{
				id: 'clusterIP',
				header: 'Cluster IP',
				accessor: (item) => (item.spec as any)?.clusterIP || 'None'
			},
			{
				id: 'externalIP',
				header: 'External IP',
				accessor: (item) => {
					const ing = (item.status as any)?.loadBalancer?.ingress;
					if (Array.isArray(ing) && ing.length > 0) {
						return ing.map((i: any) => i.ip || i.hostname).join(', ');
					}
					const ext = (item.spec as any)?.externalIPs;
					if (Array.isArray(ext) && ext.length > 0) {
						return ext.join(', ');
					}
					return '<none>';
				}
			},
			{
				id: 'ports',
				header: 'Ports',
				accessor: (item) => formatPorts(item.spec as any)
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	ingresses: {
		key: 'ingresses',
		kind: 'Ingress',
		apiVersion: 'networking.k8s.io/v1',
		scope: 'Namespaced',
		group: 'network',
		displayName: 'Ingresses',
		singularName: 'Ingress',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'class',
				header: 'Class',
				accessor: (item) =>
					(item.spec as any)?.ingressClassName ||
					item.metadata.annotations?.['kubernetes.io/ingress.class'] ||
					'<none>'
			},
			{
				id: 'hosts',
				header: 'Hosts',
				accessor: (item) => formatIngressHosts(item.spec as any)
			},
			{
				id: 'address',
				header: 'Address',
				accessor: (item) => formatIngressEndpoints(item.status as any)
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	networkpolicies: {
		key: 'networkpolicies',
		kind: 'NetworkPolicy',
		apiVersion: 'networking.k8s.io/v1',
		scope: 'Namespaced',
		group: 'network',
		displayName: 'NetworkPolicies',
		singularName: 'NetworkPolicy',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'podSelector',
				header: 'Pod Selector',
				accessor: (item) => {
					const match = (item.spec as any)?.podSelector?.matchLabels;
					if (match && Object.keys(match).length > 0) {
						return Object.entries(match)
							.map(([k, v]) => `${k}=${v}`)
							.join(', ');
					}
					return '<all>';
				}
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	configmaps: {
		key: 'configmaps',
		kind: 'ConfigMap',
		apiVersion: 'v1',
		scope: 'Namespaced',
		group: 'configuration',
		displayName: 'ConfigMaps',
		singularName: 'ConfigMap',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'data',
				header: 'Data',
				align: 'right',
				accessor: (item) => {
					const data = (item as any).data || {};
					const binaryData = (item as any).binaryData || {};
					return Object.keys(data).length + Object.keys(binaryData).length;
				}
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	secrets: {
		key: 'secrets',
		kind: 'Secret',
		apiVersion: 'v1',
		scope: 'Namespaced',
		group: 'configuration',
		displayName: 'Secrets',
		singularName: 'Secret',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'type',
				header: 'Type',
				accessor: (item) => (item as any).type || 'Opaque'
			},
			{
				id: 'data',
				header: 'Data',
				align: 'right',
				accessor: (item) => {
					const dataKeys = (item as any).dataKeys;
					if (Array.isArray(dataKeys)) {
						return dataKeys.length;
					}
					const data = (item as any).data;
					if (data && typeof data === 'object') {
						return Object.keys(data).length;
					}
					return 0;
				}
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	},

	persistentvolumeclaims: {
		key: 'persistentvolumeclaims',
		kind: 'PersistentVolumeClaim',
		apiVersion: 'v1',
		scope: 'Namespaced',
		group: 'storage',
		displayName: 'PersistentVolumeClaims',
		singularName: 'PersistentVolumeClaim',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'status',
				header: 'Status',
				accessor: (item) => (item.status as any)?.phase || 'Pending',
				renderClass: (item) =>
					(item.status as any)?.phase === 'Bound' ? 'status-running' : 'status-warn'
			},
			{
				id: 'volume',
				header: 'Volume',
				accessor: (item) => (item.spec as any)?.volumeName || '—'
			},
			{
				id: 'capacity',
				header: 'Capacity',
				accessor: (item) =>
					(item.status as any)?.capacity?.storage ||
					(item.spec as any)?.resources?.requests?.storage ||
					'—'
			},
			{
				id: 'accessModes',
				header: 'Access Modes',
				accessor: (item) => ((item.spec as any)?.accessModes || []).join(', ') || '—'
			},
			{
				id: 'storageClass',
				header: 'StorageClass',
				accessor: (item) => (item.spec as any)?.storageClassName || '—'
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: (items) => {
			if (items.length === 0) return { text: '' };
			let bound = 0;
			for (const it of items) {
				if ((it.status as any)?.phase === 'Bound') bound++;
			}
			const unbound = items.length - bound;
			return {
				text: `${bound} bound`,
				attention: unbound > 0 ? `${unbound} unbound` : undefined,
				attentionTone: 'warn'
			};
		}
	},

	persistentvolumes: {
		key: 'persistentvolumes',
		kind: 'PersistentVolume',
		apiVersion: 'v1',
		scope: 'Cluster',
		group: 'storage',
		displayName: 'PersistentVolumes',
		singularName: 'PersistentVolume',
		columns: [
			{
				id: 'name',
				header: 'Name',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'capacity',
				header: 'Capacity',
				accessor: (item) => (item.spec as any)?.capacity?.storage || '—'
			},
			{
				id: 'accessModes',
				header: 'Access Modes',
				accessor: (item) => ((item.spec as any)?.accessModes || []).join(', ') || '—'
			},
			{
				id: 'reclaimPolicy',
				header: 'Reclaim Policy',
				accessor: (item) => (item.spec as any)?.persistentVolumeReclaimPolicy || '—'
			},
			{
				id: 'status',
				header: 'Status',
				accessor: (item) => (item.status as any)?.phase || 'Available',
				renderClass: (item) =>
					(item.status as any)?.phase === 'Bound' ? 'status-running' : 'status-muted'
			},
			{
				id: 'claim',
				header: 'Claim',
				accessor: (item) => {
					const c = (item.spec as any)?.claimRef;
					return c ? `${c.namespace}/${c.name}` : '—';
				}
			},
			{
				id: 'storageClass',
				header: 'StorageClass',
				accessor: (item) => (item.spec as any)?.storageClassName || '—'
			},
			{
				id: 'age',
				header: 'Age',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	}
};

export function getSchema(kind: ResourceKind): ResourceSchema {
	const schema = SCHEMAS[kind];
	if (!schema) {
		throw new Error(`Unknown resource kind: ${kind}`);
	}
	return schema;
}

export function isValidResourceKind(value: string): value is ResourceKind {
	return ALL_RESOURCE_KINDS.includes(value as ResourceKind);
}
