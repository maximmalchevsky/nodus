import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type UsageSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';
export type UsageTargetKind = 'configmaps' | 'secrets' | 'persistentvolumeclaims';

export interface UsageSources {
	pods: UsageSource;
	deployments: UsageSource;
	replicasets: UsageSource;
	statefulsets: UsageSource;
	daemonsets: UsageSource;
	jobs: UsageSource;
	cronjobs: UsageSource;
}

export interface UsageEntry {
	kind: string;
	name: string;
	locations: string[];
}

export interface UsageSnapshot {
	namespace: string;
	asOf: number;
	kind: UsageTargetKind;
	name: string;
	sources: UsageSources;
	usages: UsageEntry[];
}

export const USAGE_SOURCE_KEYS: readonly (keyof UsageSources)[] = [
	'pods',
	'deployments',
	'replicasets',
	'statefulsets',
	'daemonsets',
	'jobs',
	'cronjobs'
];

export const USAGE_TARGET_KINDS: readonly UsageTargetKind[] = [
	'configmaps',
	'secrets',
	'persistentvolumeclaims'
];

const SOURCE_STATUSES: readonly UsageSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function isValidUsageNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

export function isValidUsageKind(raw: string | null | undefined): raw is UsageTargetKind {
	return USAGE_TARGET_KINDS.includes((raw ?? '').trim() as UsageTargetKind);
}

function invalidUsage(message = 'Invalid usage snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_USAGE', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asString(value: unknown, field: string): string {
	if (typeof value !== 'string') throw invalidUsage(`${field} must be a string`);
	return value;
}

function asStringArray(value: unknown, field: string): string[] {
	if (!Array.isArray(value)) throw invalidUsage(`${field} must be an array`);
	const out: string[] = [];
	for (const item of value) {
		if (typeof item !== 'string') throw invalidUsage(`${field} entries must be strings`);
		out.push(item);
	}
	return out;
}

function asSource(value: unknown, field: string): UsageSource {
	if (typeof value !== 'string' || !SOURCE_STATUSES.includes(value as UsageSource)) {
		throw invalidUsage(`Invalid source status for ${field}`);
	}
	return value as UsageSource;
}

export function validateUsageSnapshot(
	raw: unknown,
	expectedNamespace: string,
	expectedKind: UsageTargetKind,
	expectedName: string
): UsageSnapshot {
	if (!isPlainObject(raw)) throw invalidUsage('snapshot must be an object');
	if (asString(raw.namespace, 'namespace') !== expectedNamespace) {
		throw invalidUsage('snapshot namespace mismatch');
	}
	if (asString(raw.kind, 'kind') !== expectedKind) {
		throw invalidUsage('snapshot kind mismatch');
	}
	if (asString(raw.name, 'name') !== expectedName) {
		throw invalidUsage('snapshot name mismatch');
	}
	if (typeof raw.asOf !== 'number' || !Number.isSafeInteger(raw.asOf) || raw.asOf < 0) {
		throw invalidUsage('invalid snapshot timestamp');
	}
	if (!isPlainObject(raw.sources)) throw invalidUsage('sources must be an object');

	const sources: UsageSources = {
		pods: asSource(raw.sources.pods, 'pods'),
		deployments: asSource(raw.sources.deployments, 'deployments'),
		replicasets: asSource(raw.sources.replicasets, 'replicasets'),
		statefulsets: asSource(raw.sources.statefulsets, 'statefulsets'),
		daemonsets: asSource(raw.sources.daemonsets, 'daemonsets'),
		jobs: asSource(raw.sources.jobs, 'jobs'),
		cronjobs: asSource(raw.sources.cronjobs, 'cronjobs')
	};

	if (!Array.isArray(raw.usages)) throw invalidUsage('usages must be an array');
	const seen = new Set<string>();
	const usages: UsageEntry[] = raw.usages.map((entry) => {
		if (!isPlainObject(entry)) throw invalidUsage('usage entry must be an object');
		const kind = asString(entry.kind, 'usage.kind');
		const name = asString(entry.name, 'usage.name');
		if (!kind.trim() || !name.trim()) throw invalidUsage('usage kind and name must be non-empty');
		const key = `${kind}\0${name}`;
		if (seen.has(key)) throw invalidUsage('duplicate usage entry');
		seen.add(key);
		return {
			kind,
			name,
			locations: asStringArray(entry.locations, 'usage.locations')
		};
	});

	return {
		namespace: expectedNamespace,
		asOf: raw.asOf,
		kind: expectedKind,
		name: expectedName,
		sources,
		usages
	};
}

export async function getUsage(
	clusterId: string,
	namespace: string,
	kind: string,
	name: string,
	signal: AbortSignal
): Promise<UsageSnapshot> {
	if (typeof clusterId !== 'string' || !clusterId.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const ns = namespace.trim();
	const trimmedName = name.trim();
	if (!isValidUsageNamespace(ns) || !isValidUsageKind(kind) || !trimmedName) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Valid namespace, kind, and name are required');
	}
	const params = new URLSearchParams({ namespace: ns, kind, name: trimmedName });
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/usage?${params.toString()}`,
		{ signal }
	);
	return validateUsageSnapshot(raw, ns, kind, trimmedName);
}

export function usageErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для проверки использований.',
				'Insufficient Kubernetes permissions to inspect resource usage.'
			);
		}
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(
				loc,
				'Укажите корректный namespace, тип (ConfigMap/Secret/PVC) и имя.',
				'Specify a valid namespace, kind (ConfigMap/Secret/PVC), and name.'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Превышен лимит запросов или размера снимка использований.',
				'Usage request or snapshot limit exceeded.'
			);
		}
		if (error.code === 'INVALID_USAGE') {
			return tr(
				loc,
				'Сервер вернул некорректный снимок использований.',
				'Server returned an invalid usage snapshot.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Анализ использований сейчас недоступен.', 'Usage analysis is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось проверить использования ресурса.', 'Failed to inspect resource usage.');
}
