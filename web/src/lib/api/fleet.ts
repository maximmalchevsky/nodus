import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type FleetSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';
export type FleetKind = 'nodes' | 'pods' | 'deployments' | 'services';

export interface FleetItem {
	kind: FleetKind;
	namespace: string;
	name: string;
	status: string;
}

export interface FleetSources {
	nodes: FleetSource;
	pods: FleetSource;
	deployments: FleetSource;
	services: FleetSource;
}

export interface FleetSnapshot {
	asOf: number;
	sources: FleetSources;
	items: FleetItem[];
}

export interface FleetDeployment {
	namespace: string;
	name: string;
	fields: Record<string, string>;
}

const FLEET_SOURCES: readonly FleetSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const FLEET_KINDS: readonly FleetKind[] = ['nodes', 'pods', 'deployments', 'services'];
const UNSAFE_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

function invalidFleet(message = 'Invalid fleet response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_FLEET', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asFleetSource(value: unknown): FleetSource {
	if (typeof value !== 'string' || !FLEET_SOURCES.includes(value as FleetSource)) {
		throw invalidFleet('Invalid fleet source status');
	}
	return value as FleetSource;
}

function asFleetKind(value: unknown): FleetKind {
	if (typeof value !== 'string' || !FLEET_KINDS.includes(value as FleetKind)) {
		throw invalidFleet('Invalid fleet item kind');
	}
	return value as FleetKind;
}

export function validateFleetSnapshot(raw: unknown): FleetSnapshot {
	if (!isPlainObject(raw)) {
		throw invalidFleet('Fleet snapshot must be an object');
	}
	if (typeof raw.asOf !== 'number' || !Number.isSafeInteger(raw.asOf) || raw.asOf < 0) {
		throw invalidFleet('Invalid fleet snapshot timestamp');
	}
	if (!isPlainObject(raw.sources)) {
		throw invalidFleet('Invalid fleet sources map');
	}
	const sources: FleetSources = {
		nodes: asFleetSource(raw.sources.nodes),
		pods: asFleetSource(raw.sources.pods),
		deployments: asFleetSource(raw.sources.deployments),
		services: asFleetSource(raw.sources.services)
	};

	if (!Array.isArray(raw.items)) {
		throw invalidFleet('Fleet items must be an array');
	}

	const items: FleetItem[] = raw.items.map((entry) => {
		if (!isPlainObject(entry)) {
			throw invalidFleet('Fleet item must be an object');
		}
		const kind = asFleetKind(entry.kind);
		if (typeof entry.name !== 'string' || entry.name.trim().length === 0) {
			throw invalidFleet('Invalid fleet item name');
		}
		if (typeof entry.namespace !== 'string') {
			throw invalidFleet('Invalid fleet item namespace');
		}
		if (kind === 'nodes') {
			if (entry.namespace !== '') {
				throw invalidFleet('Node fleet item must have an empty namespace');
			}
		} else if (entry.namespace.trim().length === 0) {
			throw invalidFleet('Namespaced fleet item must include a namespace');
		}
		if (typeof entry.status !== 'string') {
			throw invalidFleet('Invalid fleet item status');
		}
		return {
			kind,
			namespace: entry.namespace,
			name: entry.name,
			status: entry.status
		};
	});

	return {
		asOf: raw.asOf,
		sources,
		items
	};
}

export function validateFleetDeployment(
	raw: unknown,
	expectedNamespace: string,
	expectedName: string
): FleetDeployment {
	if (!isPlainObject(raw)) {
		throw invalidFleet('Fleet deployment payload must be an object');
	}
	if (typeof raw.namespace !== 'string' || raw.namespace !== expectedNamespace) {
		throw invalidFleet('Fleet deployment namespace mismatch');
	}
	if (typeof raw.name !== 'string' || raw.name !== expectedName) {
		throw invalidFleet('Fleet deployment name mismatch');
	}
	if (!isPlainObject(raw.fields)) {
		throw invalidFleet('Fleet deployment fields must be an object');
	}

	const fields: Record<string, string> = {};
	for (const [key, value] of Object.entries(raw.fields)) {
		if (!key.trim() || UNSAFE_KEYS.has(key)) {
			throw invalidFleet('Invalid fleet deployment field path');
		}
		if (typeof value !== 'string') {
			throw invalidFleet('Fleet deployment field value must be a string');
		}
		fields[key] = value;
	}

	return {
		namespace: raw.namespace,
		name: raw.name,
		fields
	};
}

export async function getFleet(clusterId: string, signal: AbortSignal): Promise<FleetSnapshot> {
	if (typeof clusterId !== 'string' || clusterId.trim().length === 0) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/fleet`,
		{ signal }
	);
	return validateFleetSnapshot(raw);
}

export async function getFleetDeployment(
	clusterId: string,
	namespace: string,
	name: string,
	signal: AbortSignal
): Promise<FleetDeployment> {
	if (
		typeof clusterId !== 'string' ||
		clusterId.trim().length === 0 ||
		typeof namespace !== 'string' ||
		namespace.trim().length === 0 ||
		typeof name !== 'string' ||
		name.trim().length === 0
	) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID, namespace, and name are required');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/fleet/deployments/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`,
		{ signal }
	);
	return validateFleetDeployment(raw, namespace, name);
}

export function fleetErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(loc, 'Недостаточно прав для чтения обзора кластера.', 'Insufficient permissions to read cluster overview.');
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(loc, 'Превышен лимит запросов к кластеру.', 'Cluster request limit exceeded.');
		}
		if (error.code === 'INVALID_FLEET') {
			return tr(loc, 'Сервер вернул некорректный снимок флота.', 'Server returned an invalid fleet snapshot.');
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Кластер временно недоступен.', 'Cluster is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить данные кластера.', 'Failed to load cluster overview.');
}
