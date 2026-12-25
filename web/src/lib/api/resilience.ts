import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type ReliabilitySource = 'ok' | 'forbidden' | 'unavailable' | 'limit';

export interface ResilienceSources {
	deployments: ReliabilitySource;
	statefulsets: ReliabilitySource;
	replicasets: ReliabilitySource;
	pods: ReliabilitySource;
}

export interface ResiliencePod {
	name: string;
	nodeName: string;
	ready: boolean;
}

export interface ResilienceItem {
	kind: 'Deployment' | 'StatefulSet';
	name: string;
	desired: number;
	ready: number;
	missingReadiness: string[];
	pods: ResiliencePod[];
}

export interface ResilienceSnapshot {
	namespace: string;
	asOf: number;
	sources: ResilienceSources;
	items: ResilienceItem[];
}

export const RESILIENCE_SOURCE_KEYS: readonly (keyof ResilienceSources)[] = [
	'deployments',
	'statefulsets',
	'replicasets',
	'pods'
];

const SOURCES: readonly ReliabilitySource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function isValidReliabilityNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

function invalidResilience(msg = 'Invalid resilience snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_RESILIENCE', msg);
}

function isObj(v: unknown): v is Record<string, unknown> {
	return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function asStr(v: unknown, field: string): string {
	if (typeof v !== 'string') throw invalidResilience(`${field} must be a string`);
	return v;
}

function asNonNegInt(v: unknown, field: string): number {
	if (typeof v !== 'number' || !Number.isSafeInteger(v) || v < 0) {
		throw invalidResilience(`${field} must be a non-negative safe integer`);
	}
	return v;
}

function asSource(v: unknown, field: string): ReliabilitySource {
	if (typeof v !== 'string' || !SOURCES.includes(v as ReliabilitySource)) {
		throw invalidResilience(`invalid source status for ${field}`);
	}
	return v as ReliabilitySource;
}

export function validateResilienceSnapshot(
	raw: unknown,
	expectedNamespace: string
): ResilienceSnapshot {
	if (!isObj(raw)) throw invalidResilience('snapshot must be an object');
	if (asStr(raw.namespace, 'namespace') !== expectedNamespace) {
		throw invalidResilience('snapshot namespace mismatch');
	}
	const asOf = asNonNegInt(raw.asOf, 'asOf');
	if (!isObj(raw.sources)) throw invalidResilience('sources must be an object');
	const sources: ResilienceSources = {
		deployments: asSource(raw.sources.deployments, 'deployments'),
		statefulsets: asSource(raw.sources.statefulsets, 'statefulsets'),
		replicasets: asSource(raw.sources.replicasets, 'replicasets'),
		pods: asSource(raw.sources.pods, 'pods')
	};

	if (!Array.isArray(raw.items)) throw invalidResilience('items must be an array');
	const items: ResilienceItem[] = raw.items.map((entry) => {
		if (!isObj(entry)) throw invalidResilience('item must be an object');
		const kind = asStr(entry.kind, 'item.kind');
		if (kind !== 'Deployment' && kind !== 'StatefulSet') {
			throw invalidResilience('invalid item.kind');
		}
		const name = asStr(entry.name, 'item.name');
		if (!name.trim()) throw invalidResilience('item.name must be non-empty');
		if (!Array.isArray(entry.missingReadiness)) {
			throw invalidResilience('item.missingReadiness must be an array');
		}
		const missingReadiness = entry.missingReadiness.map((m) => asStr(m, 'missingReadiness[]'));
		if (!Array.isArray(entry.pods)) throw invalidResilience('item.pods must be an array');
		const pods: ResiliencePod[] = entry.pods.map((p) => {
			if (!isObj(p)) throw invalidResilience('pod must be an object');
			if (typeof p.ready !== 'boolean') throw invalidResilience('pod.ready must be a boolean');
			const pName = asStr(p.name, 'pod.name');
			if (!pName.trim()) throw invalidResilience('pod.name must be non-empty');
			return {
				name: pName,
				nodeName: asStr(p.nodeName, 'pod.nodeName'),
				ready: p.ready
			};
		});
		return {
			kind,
			name,
			desired: asNonNegInt(entry.desired, 'item.desired'),
			ready: asNonNegInt(entry.ready, 'item.ready'),
			missingReadiness,
			pods
		};
	});

	return { namespace: expectedNamespace, asOf, sources, items };
}

export async function getResilience(
	clusterId: string,
	namespace: string,
	signal: AbortSignal
): Promise<ResilienceSnapshot> {
	if (!clusterId.trim()) throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	const ns = namespace.trim();
	if (!isValidReliabilityNamespace(ns)) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Specify a single valid namespace');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/resilience?${new URLSearchParams({ namespace: ns })}`,
		{ signal }
	);
	return validateResilienceSnapshot(raw, ns);
}

export function reliabilityErrorMessage(
	error: unknown,
	kindLabel: { ru: string; en: string },
	loc: AppLocale = get(localeStore)
): string {
	if (error instanceof ApiClientError) {
		if (error.status === 401 || error.code === 'UNAUTHORIZED') {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.status === 403 || error.code === 'FORBIDDEN') {
			return tr(
				loc,
				`Недостаточно прав Kubernetes (${kindLabel.ru}).`,
				`Insufficient Kubernetes permissions (${kindLabel.en}).`
			);
		}
		if (error.status === 400 || error.code === 'INVALID_REQUEST') {
			return tr(loc, 'Проверьте обязательные параметры запроса.', 'Check required query parameters.');
		}
		if (error.status === 404 || error.code === 'NOT_FOUND') {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(loc, 'Превышен лимит запросов или размера снимка.', 'Request or snapshot limit exceeded.');
		}
		if (error.code.startsWith('INVALID_')) {
			return tr(loc, 'Сервер вернул некорректный снимок.', 'Server returned an invalid snapshot.');
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, `${kindLabel.ru} сейчас недоступно.`, `${kindLabel.en} is currently unavailable.`);
		}
	}
	return tr(loc, `Не удалось загрузить: ${kindLabel.ru}.`, `Failed to load ${kindLabel.en}.`);
}
