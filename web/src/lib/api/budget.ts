import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type BudgetSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';

export interface BudgetSources {
	quotas: BudgetSource;
	limits: BudgetSource;
	pods: BudgetSource;
	replicaSets: BudgetSource;
}

export interface BudgetQuotaResource {
	name: string;
	used: string;
	hard: string;
	remaining: string;
}

export interface BudgetQuota {
	name: string;
	scopes: string[];
	resources: BudgetQuotaResource[];
}

export interface BudgetLimit {
	name: string;
	type: string;
	resource: string;
	min: string;
	max: string;
	defaultRequest: string;
	defaultLimit: string;
	maxRatio: string;
}

export interface BudgetWorkload {
	kind: string;
	name: string;
	pods: number;
	cpuMilli: number;
	memoryBytes: number;
	missingCPU: number;
	missingMemory: number;
}

export interface BudgetSnapshot {
	namespace: string;
	asOf: number;
	sources: BudgetSources;
	quotas: BudgetQuota[];
	limits: BudgetLimit[];
	workloads: BudgetWorkload[];
}

export const BUDGET_SOURCE_KEYS: readonly (keyof BudgetSources)[] = [
	'quotas',
	'limits',
	'pods',
	'replicaSets'
];

const SOURCE_STATUSES: readonly BudgetSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function isValidBudgetNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

function invalidBudget(message = 'Invalid budget snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_BUDGET', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asString(value: unknown, field: string): string {
	if (typeof value !== 'string') throw invalidBudget(`${field} must be a string`);
	return value;
}

function asStringArray(value: unknown, field: string): string[] {
	if (!Array.isArray(value)) throw invalidBudget(`${field} must be an array`);
	const out: string[] = [];
	for (const item of value) {
		if (typeof item !== 'string') throw invalidBudget(`${field} entries must be strings`);
		out.push(item);
	}
	return out;
}

function asNonNegSafeInt(value: unknown, field: string): number {
	if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) {
		throw invalidBudget(`${field} must be a non-negative safe integer`);
	}
	return value;
}

function asSource(value: unknown, field: string): BudgetSource {
	if (typeof value !== 'string' || !SOURCE_STATUSES.includes(value as BudgetSource)) {
		throw invalidBudget(`Invalid source status for ${field}`);
	}
	return value as BudgetSource;
}

export function validateBudgetSnapshot(raw: unknown, expectedNamespace: string): BudgetSnapshot {
	if (!isPlainObject(raw)) throw invalidBudget('snapshot must be an object');
	if (asString(raw.namespace, 'namespace') !== expectedNamespace) {
		throw invalidBudget('snapshot namespace mismatch');
	}
	const asOf = asNonNegSafeInt(raw.asOf, 'asOf');
	if (!isPlainObject(raw.sources)) throw invalidBudget('sources must be an object');

	const sources: BudgetSources = {
		quotas: asSource(raw.sources.quotas, 'quotas'),
		limits: asSource(raw.sources.limits, 'limits'),
		pods: asSource(raw.sources.pods, 'pods'),
		replicaSets: asSource(raw.sources.replicaSets, 'replicaSets')
	};

	if (!Array.isArray(raw.quotas)) throw invalidBudget('quotas must be an array');
	const quotas: BudgetQuota[] = raw.quotas.map((entry) => {
		if (!isPlainObject(entry)) throw invalidBudget('quota must be an object');
		const name = asString(entry.name, 'quota.name');
		if (!name.trim()) throw invalidBudget('quota.name must be non-empty');
		if (!Array.isArray(entry.resources)) throw invalidBudget('quota.resources must be an array');
		const resources: BudgetQuotaResource[] = entry.resources.map((r) => {
			if (!isPlainObject(r)) throw invalidBudget('quota resource must be an object');
			const rName = asString(r.name, 'quota.resource.name');
			if (!rName.trim()) throw invalidBudget('quota.resource.name must be non-empty');
			return {
				name: rName,
				used: asString(r.used, 'quota.resource.used'),
				hard: asString(r.hard, 'quota.resource.hard'),
				remaining: asString(r.remaining, 'quota.resource.remaining')
			};
		});
		return {
			name,
			scopes: asStringArray(entry.scopes, 'quota.scopes'),
			resources
		};
	});

	if (!Array.isArray(raw.limits)) throw invalidBudget('limits must be an array');
	const limits: BudgetLimit[] = raw.limits.map((entry) => {
		if (!isPlainObject(entry)) throw invalidBudget('limit must be an object');
		const name = asString(entry.name, 'limit.name');
		if (!name.trim()) throw invalidBudget('limit.name must be non-empty');
		return {
			name,
			type: asString(entry.type, 'limit.type'),
			resource: asString(entry.resource, 'limit.resource'),
			min: asString(entry.min, 'limit.min'),
			max: asString(entry.max, 'limit.max'),
			defaultRequest: asString(entry.defaultRequest, 'limit.defaultRequest'),
			defaultLimit: asString(entry.defaultLimit, 'limit.defaultLimit'),
			maxRatio: asString(entry.maxRatio, 'limit.maxRatio')
		};
	});

	if (!Array.isArray(raw.workloads)) throw invalidBudget('workloads must be an array');
	const workloads: BudgetWorkload[] = raw.workloads.map((entry) => {
		if (!isPlainObject(entry)) throw invalidBudget('workload must be an object');
		const kind = asString(entry.kind, 'workload.kind');
		const name = asString(entry.name, 'workload.name');
		if (!kind.trim() || !name.trim()) throw invalidBudget('workload kind and name must be non-empty');
		return {
			kind,
			name,
			pods: asNonNegSafeInt(entry.pods, 'workload.pods'),
			cpuMilli: asNonNegSafeInt(entry.cpuMilli, 'workload.cpuMilli'),
			memoryBytes: asNonNegSafeInt(entry.memoryBytes, 'workload.memoryBytes'),
			missingCPU: asNonNegSafeInt(entry.missingCPU, 'workload.missingCPU'),
			missingMemory: asNonNegSafeInt(entry.missingMemory, 'workload.missingMemory')
		};
	});

	return { namespace: expectedNamespace, asOf, sources, quotas, limits, workloads };
}

export async function getBudget(
	clusterId: string,
	namespace: string,
	signal: AbortSignal
): Promise<BudgetSnapshot> {
	if (typeof clusterId !== 'string' || !clusterId.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const ns = namespace.trim();
	if (!isValidBudgetNamespace(ns)) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Specify a single valid namespace');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/budget?${new URLSearchParams({ namespace: ns })}`,
		{ signal }
	);
	return validateBudgetSnapshot(raw, ns);
}

export function budgetErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения квот и запросов.',
				'Insufficient Kubernetes permissions to read quotas and requests.'
			);
		}
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(
				loc,
				'Укажите один корректный namespace (DNS-1123).',
				'Specify a single valid namespace (DNS-1123).'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Превышен лимит запросов или размера снимка бюджета.',
				'Budget request or snapshot limit exceeded.'
			);
		}
		if (error.code === 'INVALID_BUDGET') {
			return tr(
				loc,
				'Сервер вернул некорректный снимок квот и лимитов.',
				'Server returned an invalid budget snapshot.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Данные о квотах сейчас недоступны.', 'Budget data is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить квоты и лимиты.', 'Failed to load budget data.');
}
