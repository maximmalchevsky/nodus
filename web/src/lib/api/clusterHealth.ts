import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type HealthSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';

export type HealthResource =
	| 'nodes'
	| 'pods'
	| 'deployments'
	| 'statefulsets'
	| 'jobs'
	| 'persistentvolumeclaims';

export type HealthSeverity = 'critical' | 'warning';

export interface HealthIssue {
	resource: HealthResource;
	namespace: string;
	name: string;
	uid: string;
	reason: string;
	severity: HealthSeverity;
}

export interface HealthRestart {
	namespace: string;
	name: string;
	uid: string;
	count: number;
}

export interface HealthSnapshot {
	asOf: number;
	sources: Record<HealthResource, HealthSource>;
	issues: HealthIssue[];
	restarts: HealthRestart[];
}

export const HEALTH_SOURCE_KEYS: readonly HealthResource[] = [
	'nodes',
	'pods',
	'deployments',
	'statefulsets',
	'jobs',
	'persistentvolumeclaims'
];

const SOURCE_STATUSES: readonly HealthSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const SEVERITIES: readonly HealthSeverity[] = ['critical', 'warning'];

function invalidHealthSnapshot(message = 'Invalid cluster health snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_HEALTH_SUMMARY', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asSource(value: unknown, field: string): HealthSource {
	if (typeof value !== 'string' || !SOURCE_STATUSES.includes(value as HealthSource)) {
		throw invalidHealthSnapshot(`Invalid source status for ${field}`);
	}
	return value as HealthSource;
}

function validateHealthSnapshot(raw: unknown): HealthSnapshot {
	if (!isPlainObject(raw)) {
		throw invalidHealthSnapshot();
	}
	if (typeof raw.asOf !== 'number' || !Number.isFinite(raw.asOf) || raw.asOf < 0) {
		throw invalidHealthSnapshot('asOf must be a non-negative number');
	}
	if (!isPlainObject(raw.sources)) {
		throw invalidHealthSnapshot('sources must be an object');
	}
	const sources = {} as Record<HealthResource, HealthSource>;
	for (const key of HEALTH_SOURCE_KEYS) {
		sources[key] = asSource(raw.sources[key], key);
	}

	if (!Array.isArray(raw.issues)) {
		throw invalidHealthSnapshot('issues must be an array');
	}
	const issues: HealthIssue[] = raw.issues.map((entry, idx) => {
		if (!isPlainObject(entry)) {
			throw invalidHealthSnapshot(`issues[${idx}] must be an object`);
		}
		if (
			typeof entry.resource !== 'string' ||
			!HEALTH_SOURCE_KEYS.includes(entry.resource as HealthResource)
		) {
			throw invalidHealthSnapshot(`issues[${idx}].resource is invalid`);
		}
		const resource = entry.resource as HealthResource;
		if (typeof entry.namespace !== 'string') {
			throw invalidHealthSnapshot(`issues[${idx}].namespace must be a string`);
		}
		if (resource === 'nodes' && entry.namespace !== '') {
			throw invalidHealthSnapshot(`issues[${idx}].namespace must be empty for nodes`);
		}
		if (resource !== 'nodes' && entry.namespace.trim() === '') {
			throw invalidHealthSnapshot(`issues[${idx}].namespace is required`);
		}
		if (typeof entry.name !== 'string' || entry.name.trim() === '') {
			throw invalidHealthSnapshot(`issues[${idx}].name is required`);
		}
		if (typeof entry.uid !== 'string') {
			throw invalidHealthSnapshot(`issues[${idx}].uid must be a string`);
		}
		if (typeof entry.reason !== 'string' || entry.reason.trim() === '') {
			throw invalidHealthSnapshot(`issues[${idx}].reason is required`);
		}
		if (
			typeof entry.severity !== 'string' ||
			!SEVERITIES.includes(entry.severity as HealthSeverity)
		) {
			throw invalidHealthSnapshot(`issues[${idx}].severity is invalid`);
		}
		return {
			resource,
			namespace: entry.namespace,
			name: entry.name,
			uid: entry.uid,
			reason: entry.reason,
			severity: entry.severity as HealthSeverity
		};
	});

	if (!Array.isArray(raw.restarts)) {
		throw invalidHealthSnapshot('restarts must be an array');
	}
	const restarts: HealthRestart[] = raw.restarts.map((entry, idx) => {
		if (!isPlainObject(entry)) {
			throw invalidHealthSnapshot(`restarts[${idx}] must be an object`);
		}
		if (typeof entry.namespace !== 'string' || entry.namespace.trim() === '') {
			throw invalidHealthSnapshot(`restarts[${idx}].namespace is required`);
		}
		if (typeof entry.name !== 'string' || entry.name.trim() === '') {
			throw invalidHealthSnapshot(`restarts[${idx}].name is required`);
		}
		if (typeof entry.uid !== 'string') {
			throw invalidHealthSnapshot(`restarts[${idx}].uid must be a string`);
		}
		if (
			typeof entry.count !== 'number' ||
			!Number.isSafeInteger(entry.count) ||
			entry.count <= 0
		) {
			throw invalidHealthSnapshot(`restarts[${idx}].count must be a positive integer`);
		}
		return {
			namespace: entry.namespace,
			name: entry.name,
			uid: entry.uid,
			count: entry.count
		};
	});

	return {
		asOf: raw.asOf,
		sources,
		issues,
		restarts
	};
}

export async function getClusterHealth(
	clusterId: string,
	signal: AbortSignal
): Promise<HealthSnapshot> {
	if (typeof clusterId !== 'string' || clusterId.trim().length === 0) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/health-summary`,
		{ signal }
	);
	return validateHealthSnapshot(raw);
}

export function healthErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения сводки состояния.',
				'Insufficient Kubernetes permissions to read health summary.'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Превышен лимит запросов или размера снимка состояния.',
				'Health summary request or snapshot limit exceeded.'
			);
		}
		if (error.code === 'INVALID_HEALTH_SUMMARY') {
			return tr(
				loc,
				'Сервер вернул некорректный снимок состояния.',
				'Server returned an invalid health summary.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(
				loc,
				'Сводка состояния кластера сейчас недоступна.',
				'Cluster health summary is currently unavailable.'
			);
		}
	}
	return tr(
		loc,
		'Не удалось загрузить сводку состояния кластера.',
		'Failed to load cluster health summary.'
	);
}
