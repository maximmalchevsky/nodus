import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type HpaSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';
export type HpaUnit = 'Utilization' | 'AverageValue' | 'Value' | '';

export interface HpaSources {
	hpas: HpaSource;
}

export interface HpaMetric {
	type: string;
	name: string;
	container: string;
	unit: HpaUnit;
	current: string;
	target: string;
}

export interface HpaCondition {
	type: string;
	status: string;
	reason: string;
}

export interface HpaItem {
	name: string;
	targetKind: string;
	targetName: string;
	min: number;
	max: number;
	current: number;
	desired: number;
	lastScaleAt: number;
	metrics: HpaMetric[];
	conditions: HpaCondition[];
}

export interface HpaSnapshot {
	namespace: string;
	asOf: number;
	sources: HpaSources;
	items: HpaItem[];
}

const SOURCE_STATUSES: readonly HpaSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const HPA_UNITS: readonly HpaUnit[] = ['Utilization', 'AverageValue', 'Value', ''];
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function isValidHpaNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

function invalidHpa(message = 'Invalid HPA snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_HPA', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asString(value: unknown, field: string): string {
	if (typeof value !== 'string') throw invalidHpa(`${field} must be a string`);
	return value;
}

function asNonNegSafeInt(value: unknown, field: string): number {
	if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) {
		throw invalidHpa(`${field} must be a non-negative safe integer`);
	}
	return value;
}

function asSource(value: unknown): HpaSource {
	if (typeof value !== 'string' || !SOURCE_STATUSES.includes(value as HpaSource)) {
		throw invalidHpa('Invalid hpas source status');
	}
	return value as HpaSource;
}

export function validateHpaSnapshot(raw: unknown, expectedNamespace: string): HpaSnapshot {
	if (!isPlainObject(raw)) throw invalidHpa('snapshot must be an object');
	if (asString(raw.namespace, 'namespace') !== expectedNamespace) {
		throw invalidHpa('snapshot namespace mismatch');
	}
	const asOf = asNonNegSafeInt(raw.asOf, 'asOf');
	if (!isPlainObject(raw.sources)) throw invalidHpa('sources must be an object');
	const sources: HpaSources = { hpas: asSource(raw.sources.hpas) };

	if (!Array.isArray(raw.items)) throw invalidHpa('items must be an array');
	const seen = new Set<string>();
	const items: HpaItem[] = raw.items.map((entry) => {
		if (!isPlainObject(entry)) throw invalidHpa('HPA item must be an object');
		const name = asString(entry.name, 'item.name');
		if (!name.trim()) throw invalidHpa('item.name must be non-empty');
		if (seen.has(name)) throw invalidHpa('duplicate HPA item');
		seen.add(name);

		if (!Array.isArray(entry.metrics)) throw invalidHpa('item.metrics must be an array');
		const metrics: HpaMetric[] = entry.metrics.map((m) => {
			if (!isPlainObject(m)) throw invalidHpa('metric must be an object');
			const unit = asString(m.unit, 'metric.unit');
			if (!HPA_UNITS.includes(unit as HpaUnit)) throw invalidHpa('invalid metric unit');
			return {
				type: asString(m.type, 'metric.type'),
				name: asString(m.name, 'metric.name'),
				container: asString(m.container, 'metric.container'),
				unit: unit as HpaUnit,
				current: asString(m.current, 'metric.current'),
				target: asString(m.target, 'metric.target')
			};
		});

		if (!Array.isArray(entry.conditions)) throw invalidHpa('item.conditions must be an array');
		const conditions: HpaCondition[] = entry.conditions.map((c) => {
			if (!isPlainObject(c)) throw invalidHpa('condition must be an object');
			return {
				type: asString(c.type, 'condition.type'),
				status: asString(c.status, 'condition.status'),
				reason: asString(c.reason, 'condition.reason')
			};
		});

		return {
			name,
			targetKind: asString(entry.targetKind, 'item.targetKind'),
			targetName: asString(entry.targetName, 'item.targetName'),
			min: asNonNegSafeInt(entry.min, 'item.min'),
			max: asNonNegSafeInt(entry.max, 'item.max'),
			current: asNonNegSafeInt(entry.current, 'item.current'),
			desired: asNonNegSafeInt(entry.desired, 'item.desired'),
			lastScaleAt: asNonNegSafeInt(entry.lastScaleAt, 'item.lastScaleAt'),
			metrics,
			conditions
		};
	});

	return { namespace: expectedNamespace, asOf, sources, items };
}

export async function getHpa(
	clusterId: string,
	namespace: string,
	signal: AbortSignal
): Promise<HpaSnapshot> {
	if (typeof clusterId !== 'string' || !clusterId.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const ns = namespace.trim();
	if (!isValidHpaNamespace(ns)) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Specify a single valid namespace');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/hpa?${new URLSearchParams({ namespace: ns })}`,
		{ signal }
	);
	return validateHpaSnapshot(raw, ns);
}

export function hpaErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(loc, 'Недостаточно прав Kubernetes для чтения HPA.', 'Insufficient Kubernetes permissions to read HPAs.');
		}
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(loc, 'Укажите один корректный namespace (DNS-1123).', 'Specify a single valid namespace (DNS-1123).');
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(loc, 'Превышен лимит запросов или размера снимка HPA.', 'HPA request or snapshot limit exceeded.');
		}
		if (error.code === 'INVALID_HPA') {
			return tr(loc, 'Сервер вернул некорректный снимок HPA.', 'Server returned an invalid HPA snapshot.');
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Данные HPA сейчас недоступны.', 'HPA data is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить данные HPA.', 'Failed to load HPA data.');
}
