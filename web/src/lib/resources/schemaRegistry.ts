import { get } from 'svelte/store';
import type { RawResource, ResourceKind } from '../api/types';
import { localeStore, pluralizeLocale, pluralizeRu, tr, type AppLocale } from '../i18n';

export { pluralizeRu };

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
		title: 'Кластер',
		kinds: ['nodes', 'namespaces', 'events']
	},
	{
		id: 'workloads',
		title: 'Нагрузки',
		kinds: ['pods', 'deployments', 'replicasets', 'statefulsets', 'daemonsets', 'jobs', 'cronjobs']
	},
	{
		id: 'network',
		title: 'Сеть',
		kinds: ['services', 'ingresses', 'networkpolicies']
	},
	{
		id: 'configuration',
		title: 'Конфигурация',
		kinds: ['configmaps', 'secrets']
	},
	{
		id: 'storage',
		title: 'Хранилище',
		kinds: ['persistentvolumeclaims', 'persistentvolumes']
	}
];

export function getSchemaSummary(kind: ResourceKind, items: RawResource[], loc: AppLocale = 'ru'): ResourceSummary {
	if (items.length === 0) return { text: '' };
	if (kind === 'pods') {
		let running = 0;
		let errors = 0;
		let totalRestarts = 0;
		for (const it of items) {
			const res = calculatePodStatus(it);
			if (res.statusClass === 'status-running') running++;
			if (res.statusClass === 'status-error') errors++;
			totalRestarts += calculatePodRestarts(it);
		}
		const runWord = pluralizeLocale(loc, running, ['работает', 'работают', 'работают'], ['running', 'running']);
		const restartWord = pluralizeLocale(loc, totalRestarts, ['рестарт', 'рестарта', 'рестартов'], ['restart', 'restarts']);
		const errWord = pluralizeLocale(loc, errors, ['с ошибкой', 'с ошибками', 'с ошибками'], ['with error', 'with errors']);
		return {
			text: `${running} ${runWord} · ${totalRestarts} ${restartWord}`,
			attention: errors > 0 ? `${errors} ${errWord}` : undefined
		};
	}
	if (kind === 'deployments' || kind === 'statefulsets') {
		let ready = 0;
		for (const it of items) {
			const status = (it.status as any) || {};
			const spec = (it.spec as any) || {};
			if ((status.readyReplicas || 0) >= (spec.replicas ?? 1)) ready++;
		}
		const notReady = items.length - ready;
		const notReadyWord = pluralizeLocale(loc, notReady, ['не готов', 'не готовы', 'не готовы'], ['not ready', 'not ready']);
		return {
			text: `${ready} Ready`,
			attention: notReady > 0 ? `${notReady} ${notReadyWord}` : undefined,
			attentionTone: 'warn'
		};
	}
	if (kind === 'namespaces') {
		let active = 0;
		for (const it of items) {
			if ((it.status as any)?.phase === 'Active') active++;
		}
		const inactive = items.length - active;
		const activeWord = pluralizeLocale(loc, active, ['активен', 'активны', 'активны'], ['active', 'active']);
		const inactiveWord = pluralizeLocale(loc, inactive, ['неактивен', 'неактивны', 'неактивны'], ['inactive', 'inactive']);
		return {
			text: `${active} ${activeWord}`,
			attention: inactive > 0 ? `${inactive} ${inactiveWord}` : undefined,
			attentionTone: 'warn'
		};
	}
	if (kind === 'persistentvolumeclaims') {
		let bound = 0;
		for (const it of items) {
			if ((it.status as any)?.phase === 'Bound') bound++;
		}
		const unbound = items.length - bound;
		const unboundWord = pluralizeLocale(loc, unbound, ['не привязан', 'не привязаны', 'не привязаны'], ['unbound', 'unbound']);
		return {
			text: `${bound} Bound`,
			attention: unbound > 0 ? `${unbound} ${unboundWord}` : undefined,
			attentionTone: 'warn'
		};
	}
	return SCHEMAS[kind]?.getSummary(items) ?? { text: '' };
}

export interface StatusBucket {
	id: string;
	label: string;
	tone: 'running' | 'warn' | 'error' | 'muted';
	count: number;
}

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

export function podStatusLabel({ status, statusClass }: ReturnType<typeof calculatePodStatus>): string {
	return status === 'Running' && statusClass === 'status-warn' ? 'Not ready' : status;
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

function isPlainRecord(value: unknown): value is Record<string, unknown> {
	if (typeof value !== 'object' || value === null || Array.isArray(value)) return false;
	const proto = Object.getPrototypeOf(value);
	return proto === Object.prototype || proto === null;
}

function compareText(a: string, b: string): number {
	return a < b ? -1 : a > b ? 1 : 0;
}

export function formatNetworkPolicyPodSelector(selector: unknown): string {
	if (selector === undefined || selector === null) return '—';
	if (!isPlainRecord(selector)) return '<invalid>';

	for (const key of Object.keys(selector)) {
		if (key !== 'matchLabels' && key !== 'matchExpressions') return '<invalid>';
	}

	const parts: string[] = [];

	const rawLabels = selector.matchLabels;
	if (rawLabels !== undefined && rawLabels !== null) {
		if (!isPlainRecord(rawLabels)) return '<invalid>';
		const labelKeys = Object.keys(rawLabels).sort(compareText);
		for (const key of labelKeys) {
			const val = rawLabels[key];
			if (!key || typeof val !== 'string') return '<invalid>';
			parts.push(`${key}=${val}`);
		}
	}

	const rawExpressions = selector.matchExpressions;
	if (rawExpressions !== undefined && rawExpressions !== null) {
		if (!Array.isArray(rawExpressions)) return '<invalid>';
		const exprParts: string[] = [];
		for (const entry of rawExpressions) {
			if (!isPlainRecord(entry)) return '<invalid>';
			for (const field of Object.keys(entry)) {
				if (field !== 'key' && field !== 'operator' && field !== 'values') return '<invalid>';
			}
			const { key, operator, values } = entry;
			if (typeof key !== 'string' || !key || typeof operator !== 'string') return '<invalid>';
			if (operator === 'In' || operator === 'NotIn') {
				if (!Array.isArray(values) || values.length === 0 || !values.every((v) => typeof v === 'string')) {
					return '<invalid>';
				}
				const sortedValues = [...values].sort(compareText);
				exprParts.push(`${key} ${operator} (${sortedValues.join(',')})`);
			} else if (operator === 'Exists' || operator === 'DoesNotExist') {
				if (values !== undefined && (!Array.isArray(values) || values.length > 0)) {
					return '<invalid>';
				}
				exprParts.push(`${key} ${operator}`);
			} else {
				return '<invalid>';
			}
		}
		exprParts.sort(compareText);
		parts.push(...exprParts);
	}

	return parts.length > 0 ? parts.join(', ') : '<all>';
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'status',
				header: 'Статус',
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
				header: 'Роли',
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
				header: 'Версия',
				accessor: (item) => (item.status as any)?.nodeInfo?.kubeletVersion || '—'
			},
			{
				id: 'age',
				header: 'Возраст',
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
				text: `${readyCount} Ready`,
				attention: notReady > 0 ? `${notReady} NotReady` : undefined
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'status',
				header: 'Статус',
				accessor: (item) => (item.status as any)?.phase || 'Active',
				renderClass: (item) =>
					(item.status as any)?.phase === 'Active' ? 'status-running' : 'status-warn'
			},
			{
				id: 'age',
				header: 'Возраст',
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
				text: `${active} активны`,
				attention: inactive > 0 ? `${inactive} неактивны` : undefined,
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
				header: 'Посл. событие',
				accessor: (item) =>
					formatAge((item as any).series?.lastObservedTime || (item as any).lastTimestamp || (item as any).eventTime || item.metadata.creationTimestamp)
			},
			{
				id: 'type',
				header: 'Тип',
				accessor: (item) => (item as any).type || 'Normal',
				renderClass: (item) =>
					(item as any).type === 'Warning' ? 'status-warn' : 'status-muted'
			},
			{
				id: 'reason',
				header: 'Причина',
				accessor: (item) => (item as any).reason || '—'
			},
			{
				id: 'object',
				header: 'Объект',
				accessor: (item) => {
					const inv = (item as any).involvedObject;
					if (!inv) return '—';
					return `${inv.kind || ''}/${inv.name || ''}`;
				}
			},
			{
				id: 'count',
				header: 'Кол-во',
				accessor: (item) => (item.series as { count?: number } | undefined)?.count || Number(item.count) || 1
			},
			{
				id: 'message',
				header: 'Сообщение',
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
				text: normal > 0 ? `${normal} Normal` : '',
				attention: warnings > 0 ? `${warnings} Warning` : undefined,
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'status',
				header: 'Статус',
				accessor: (item) => podStatusLabel(calculatePodStatus(item)),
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
				header: 'Рестарты',
				align: 'right',
				accessor: (item) => calculatePodRestarts(item)
			},
			{
				id: 'lastRestart',
				header: 'Посл. рестарт',
				align: 'right',
				defaultVisible: false,
				accessor: (item) => calculatePodLastRestart(item)
			},
			{
				id: 'reason',
				header: 'Причина',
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
				header: 'Возраст',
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
				text: `${running} работают · ${totalRestarts} ${pluralizeRu(totalRestarts, 'рестарт', 'рестарта', 'рестартов')}`,
				attention: errors > 0 ? `${errors} с ошибками` : undefined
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
				header: 'Имя',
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
				header: 'Актуальные',
				align: 'right',
				accessor: (item) => (item.status as any)?.updatedReplicas ?? 0
			},
			{
				id: 'available',
				header: 'Доступны',
				align: 'right',
				accessor: (item) => (item.status as any)?.availableReplicas ?? 0
			},
			{
				id: 'age',
				header: 'Возраст',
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
				text: `${ready} Ready`,
				attention: notReady > 0 ? `${notReady} не готовы` : undefined,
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'desired',
				header: 'Желаемые',
				align: 'right',
				accessor: (item) => (item.spec as any)?.replicas ?? 0
			},
			{
				id: 'current',
				header: 'Текущие',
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
				header: 'Возраст',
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
				header: 'Имя',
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
				header: 'Возраст',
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
				text: `${ready} Ready`,
				attention: notReady > 0 ? `${notReady} не готовы` : undefined,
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'desired',
				header: 'Желаемые',
				align: 'right',
				accessor: (item) => (item.status as any)?.desiredNumberScheduled ?? 0
			},
			{
				id: 'current',
				header: 'Текущие',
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
				header: 'Актуальные',
				align: 'right',
				accessor: (item) => (item.status as any)?.updatedNumberScheduled ?? 0
			},
			{
				id: 'available',
				header: 'Доступны',
				align: 'right',
				accessor: (item) => (item.status as any)?.numberAvailable ?? 0
			},
			{
				id: 'age',
				header: 'Возраст',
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'completions',
				header: 'Завершения',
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
				header: 'Длительность',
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
				header: 'Возраст',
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'schedule',
				header: 'Расписание',
				accessor: (item) => (item.spec as any)?.schedule || '—'
			},
			{
				id: 'suspend',
				header: 'Пауза',
				accessor: (item) => ((item.spec as any)?.suspend ? tr(get(localeStore), 'Да', 'Yes') : tr(get(localeStore), 'Нет', 'No'))
			},
			{
				id: 'active',
				header: 'Активные',
				align: 'right',
				accessor: (item) => ((item.status as any)?.active || []).length
			},
			{
				id: 'lastSchedule',
				header: 'Посл. запуск',
				align: 'right',
				accessor: (item) => formatAge((item.status as any)?.lastScheduleTime)
			},
			{
				id: 'age',
				header: 'Возраст',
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'type',
				header: 'Тип',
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
				header: 'Порты',
				accessor: (item) => formatPorts(item.spec as any)
			},
			{
				id: 'age',
				header: 'Возраст',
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'class',
				header: 'Класс',
				accessor: (item) =>
					(item.spec as any)?.ingressClassName ||
					item.metadata.annotations?.['kubernetes.io/ingress.class'] ||
					'<none>'
			},
			{
				id: 'hosts',
				header: 'Хосты',
				accessor: (item) => formatIngressHosts(item.spec as any)
			},
			{
				id: 'address',
				header: 'Адрес',
				accessor: (item) => formatIngressEndpoints(item.status as any)
			},
			{
				id: 'age',
				header: 'Возраст',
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
				header: 'Имя',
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
				accessor: (item) => formatNetworkPolicyPodSelector((item.spec as Record<string, unknown> | undefined)?.podSelector)
			},
			{
				id: 'age',
				header: 'Возраст',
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'data',
				header: 'Данные',
				align: 'right',
				accessor: (item) => {
					const data = (item as any).data || {};
					const binaryData = (item as any).binaryData || {};
					return Object.keys(data).length + Object.keys(binaryData).length;
				}
			},
			{
				id: 'age',
				header: 'Возраст',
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'type',
				header: 'Тип',
				accessor: (item) => (item as any).type || 'Opaque'
			},
			{
				id: 'data',
				header: 'Данные',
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
				header: 'Возраст',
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'namespace',
				header: 'Namespace',
				accessor: (item) => item.metadata.namespace || '—'
			},
			{
				id: 'status',
				header: 'Статус',
				accessor: (item) => (item.status as any)?.phase || 'Pending',
				renderClass: (item) =>
					(item.status as any)?.phase === 'Bound' ? 'status-running' : 'status-warn'
			},
			{
				id: 'volume',
				header: 'Том',
				accessor: (item) => (item.spec as any)?.volumeName || '—'
			},
			{
				id: 'capacity',
				header: 'Ёмкость',
				accessor: (item) =>
					(item.status as any)?.capacity?.storage ||
					(item.spec as any)?.resources?.requests?.storage ||
					'—'
			},
			{
				id: 'accessModes',
				header: 'Режимы доступа',
				accessor: (item) => ((item.spec as any)?.accessModes || []).join(', ') || '—'
			},
			{
				id: 'storageClass',
				header: 'StorageClass',
				accessor: (item) => (item.spec as any)?.storageClassName || '—'
			},
			{
				id: 'age',
				header: 'Возраст',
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
				text: `${bound} Bound`,
				attention: unbound > 0 ? `${unbound} не привязаны` : undefined,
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
				header: 'Имя',
				accessor: (item) => item.metadata.name || '—'
			},
			{
				id: 'capacity',
				header: 'Ёмкость',
				accessor: (item) => (item.spec as any)?.capacity?.storage || '—'
			},
			{
				id: 'accessModes',
				header: 'Режимы доступа',
				accessor: (item) => ((item.spec as any)?.accessModes || []).join(', ') || '—'
			},
			{
				id: 'reclaimPolicy',
				header: 'Политика возврата',
				accessor: (item) => (item.spec as any)?.persistentVolumeReclaimPolicy || '—'
			},
			{
				id: 'status',
				header: 'Статус',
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
				header: 'Возраст',
				align: 'right',
				accessor: (item) => formatAge(item.metadata.creationTimestamp)
			}
		],
		getSummary: () => ({ text: '' })
	}
};

export function itemStatusBucket(
	kind: ResourceKind,
	item: RawResource,
	loc: AppLocale = 'ru'
): { id: string; label: string; tone: StatusBucket['tone'] } | null {
	switch (kind) {
		case 'pods': {
			const res = calculatePodStatus(item);
			if (res.statusClass === 'status-running') return { id: 'running', label: loc === 'en' ? 'Running' : 'Работают', tone: 'running' };
			if (res.statusClass === 'status-error') return { id: 'error', label: loc === 'en' ? 'Errors' : 'Ошибки', tone: 'error' };
			if (res.statusClass === 'status-warn') return { id: 'warn', label: loc === 'en' ? 'Not ready' : 'Не готовы', tone: 'warn' };
			if (res.status === 'Completed' || (item.status as any)?.phase === 'Succeeded') {
				return { id: 'completed', label: loc === 'en' ? 'Completed' : 'Завершены', tone: 'muted' };
			}
			return { id: 'unknown', label: loc === 'en' ? 'Unknown' : 'Неизвестно', tone: 'muted' };
		}
		case 'nodes': {
			const conds = (item.status as any)?.conditions;
			const ready = Array.isArray(conds) && conds.some((c: any) => c.type === 'Ready' && c.status === 'True');
			return ready
				? { id: 'ready', label: 'Ready', tone: 'running' }
				: { id: 'notready', label: 'NotReady', tone: 'error' };
		}
		case 'namespaces': {
			const active = (item.status as any)?.phase === 'Active';
			return active
				? { id: 'active', label: loc === 'en' ? 'Active' : 'Активны', tone: 'running' }
				: { id: 'inactive', label: loc === 'en' ? 'Inactive' : 'Неактивны', tone: 'warn' };
		}
		case 'events': {
			const isWarn = (item as any).type === 'Warning';
			return isWarn
				? { id: 'warning', label: 'Warning', tone: 'warn' }
				: { id: 'normal', label: 'Normal', tone: 'muted' };
		}
		case 'deployments':
		case 'statefulsets': {
			const status = (item.status as any) || {};
			const spec = (item.spec as any) || {};
			const ready = (status.readyReplicas || 0) >= (spec.replicas ?? 1);
			return ready
				? { id: 'ready', label: 'Ready', tone: 'running' }
				: { id: 'notready', label: loc === 'en' ? 'Not ready' : 'Не готовы', tone: 'warn' };
		}
		case 'jobs': {
			const status = (item.status as any) || {};
			const spec = (item.spec as any) || {};
			const conds = Array.isArray(status.conditions) ? status.conditions : [];
			const isComplete =
				conds.some((c: any) => c.type === 'Complete' && c.status === 'True') ||
				(status.succeeded || 0) >= (spec.completions ?? 1);
			if (isComplete) {
				return { id: 'complete', label: loc === 'en' ? 'Completed' : 'Завершены', tone: 'running' };
			}
			const isFailed =
				conds.some((c: any) => c.type === 'Failed' && c.status === 'True') ||
				((status.failed || 0) > 0 && !(status.active > 0));
			if (isFailed) {
				return { id: 'failed', label: loc === 'en' ? 'Failed' : 'Ошибки', tone: 'error' };
			}
			return { id: 'active', label: loc === 'en' ? 'Active' : 'В работе', tone: 'warn' };
		}
		case 'persistentvolumeclaims': {
			const phase = (item.status as any)?.phase;
			if (phase === 'Bound') return { id: 'bound', label: 'Bound', tone: 'running' };
			if (phase === 'Lost') return { id: 'lost', label: 'Lost', tone: 'error' };
			return { id: 'other', label: loc === 'en' ? 'Unbound' : 'Не привязаны', tone: 'warn' };
		}
		case 'persistentvolumes': {
			const phase = (item.status as any)?.phase;
			if (phase === 'Bound') return { id: 'bound', label: 'Bound', tone: 'running' };
			if (phase === 'Available') return { id: 'available', label: 'Available', tone: 'muted' };
			if (phase === 'Failed') return { id: 'failed', label: 'Failed', tone: 'error' };
			return { id: 'other', label: phase || (loc === 'en' ? 'Released' : 'Освобождены'), tone: 'warn' };
		}
		default:
			return null;
	}
}

export function getStatusBuckets(kind: ResourceKind, items: RawResource[], loc: AppLocale = 'ru'): StatusBucket[] {
	if (items.length === 0) return [];
	const order: string[] = [];
	const map = new Map<string, StatusBucket>();
	for (const item of items) {
		const info = itemStatusBucket(kind, item, loc);
		if (!info) return [];
		const existing = map.get(info.id);
		if (existing) {
			existing.count += 1;
		} else {
			order.push(info.id);
			map.set(info.id, { ...info, count: 1 });
		}
	}
	return order.map((id) => map.get(id)!);
}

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
