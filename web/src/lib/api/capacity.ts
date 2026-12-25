import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type CapacityMetricsStatus = 'available' | 'partial' | 'unavailable' | 'forbidden';

export interface CapacityBudget {
	requests: number;
	limits: number;
	missingRequests: number;
	missingLimits: number;
}

export interface CapacityGroup {
	pods: number;
	cpu: CapacityBudget;
	memory: CapacityBudget;
}

export interface CapacityNodeBudget extends CapacityBudget {
	allocatable?: number;
	usage?: number;
}

export interface CapacityNodeRow {
	name: string;
	ready: boolean;
	unschedulable: boolean;
	pods: number;
	cpu: CapacityNodeBudget;
	memory: CapacityNodeBudget;
}

export interface CapacityNamespaceRow {
	name: string;
	pods: number;
	cpu: CapacityBudget;
	memory: CapacityBudget;
}

export interface CapacitySnapshot {
	asOf: number;
	metrics: CapacityMetricsStatus;
	nodes: CapacityNodeRow[];
	namespaces: CapacityNamespaceRow[];
	unassigned: CapacityGroup;
}

const METRICS_STATUSES: readonly CapacityMetricsStatus[] = ['available', 'partial', 'unavailable', 'forbidden'];

function invalidCapacity(): ApiClientError {
	return new ApiClientError(502, 'INVALID_CAPACITY', 'Invalid capacity snapshot response');
}

function isNonNegFinite(v: unknown): v is number {
	return typeof v === 'number' && Number.isFinite(v) && v >= 0;
}

function isNonNegSafeInt(v: unknown): v is number {
	return typeof v === 'number' && Number.isSafeInteger(v) && v >= 0;
}

function parseBudget(raw: unknown): CapacityBudget {
	if (!raw || typeof raw !== 'object') throw invalidCapacity();
	const b = raw as Record<string, unknown>;
	if (
		!isNonNegFinite(b.requests) ||
		!isNonNegFinite(b.limits) ||
		!isNonNegSafeInt(b.missingRequests) ||
		!isNonNegSafeInt(b.missingLimits)
	) {
		throw invalidCapacity();
	}
	return {
		requests: b.requests,
		limits: b.limits,
		missingRequests: b.missingRequests,
		missingLimits: b.missingLimits
	};
}

function parseNodeBudget(raw: unknown): CapacityNodeBudget {
	const base = parseBudget(raw);
	const b = raw as Record<string, unknown>;
	const out: CapacityNodeBudget = { ...base };
	if (b.allocatable !== undefined) {
		if (!isNonNegFinite(b.allocatable)) throw invalidCapacity();
		out.allocatable = b.allocatable;
	}
	if (b.usage !== undefined) {
		if (!isNonNegFinite(b.usage)) throw invalidCapacity();
		out.usage = b.usage;
	}
	return out;
}

function parseGroup(raw: unknown): CapacityGroup {
	if (!raw || typeof raw !== 'object') throw invalidCapacity();
	const g = raw as Record<string, unknown>;
	if (!isNonNegSafeInt(g.pods)) throw invalidCapacity();
	return {
		pods: g.pods,
		cpu: parseBudget(g.cpu),
		memory: parseBudget(g.memory)
	};
}

export function validateCapacitySnapshot(raw: unknown): CapacitySnapshot {
	if (!raw || typeof raw !== 'object') throw invalidCapacity();
	const data = raw as Record<string, unknown>;
	if (!isNonNegSafeInt(data.asOf)) throw invalidCapacity();
	if (typeof data.metrics !== 'string' || !METRICS_STATUSES.includes(data.metrics as CapacityMetricsStatus)) {
		throw invalidCapacity();
	}
	if (!Array.isArray(data.nodes) || !Array.isArray(data.namespaces)) throw invalidCapacity();

	const nodes: CapacityNodeRow[] = data.nodes.map((item) => {
		if (!item || typeof item !== 'object') throw invalidCapacity();
		const n = item as Record<string, unknown>;
		if (
			typeof n.name !== 'string' ||
			n.name.length === 0 ||
			typeof n.ready !== 'boolean' ||
			typeof n.unschedulable !== 'boolean' ||
			!isNonNegSafeInt(n.pods)
		) {
			throw invalidCapacity();
		}
		return {
			name: n.name,
			ready: n.ready,
			unschedulable: n.unschedulable,
			pods: n.pods,
			cpu: parseNodeBudget(n.cpu),
			memory: parseNodeBudget(n.memory)
		};
	});

	const namespaces: CapacityNamespaceRow[] = data.namespaces.map((item) => {
		if (!item || typeof item !== 'object') throw invalidCapacity();
		const ns = item as Record<string, unknown>;
		if (typeof ns.name !== 'string' || ns.name.length === 0) throw invalidCapacity();
		const g = parseGroup(ns);
		return { name: ns.name, ...g };
	});

	return {
		asOf: data.asOf,
		metrics: data.metrics as CapacityMetricsStatus,
		nodes,
		namespaces,
		unassigned: parseGroup(data.unassigned)
	};
}

export async function getCapacity(clusterId: string, signal: AbortSignal): Promise<CapacitySnapshot> {
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/capacity`,
		{ signal }
	);
	return validateCapacitySnapshot(raw);
}

export function capacityErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения узлов или подов.',
				'Insufficient Kubernetes permissions to read nodes or pods.'
			);
		}
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(
				loc,
				'Kubernetes не подтвердил подключение.',
				'Kubernetes did not authenticate the connection.'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Кластер не найден.', 'Cluster not found.');
		}
		if (error.code === 'LIMIT_EXCEEDED' || error.status === 429) {
			return tr(loc, 'Kubernetes ограничил частоту запросов.', 'Kubernetes rate-limited the request.');
		}
		if (error.code === 'INVALID_CAPACITY') {
			return tr(
				loc,
				'Сервер вернул некорректный снимок ёмкости.',
				'Server returned an invalid capacity snapshot.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Данные ёмкости сейчас недоступны.', 'Capacity data is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить данные ёмкости.', 'Failed to load capacity data.');
}
