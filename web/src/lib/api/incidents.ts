import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type IncidentSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';
export type IncidentSeverity = 'error' | 'warning' | 'info';
export type IncidentMemberKind = 'Pod' | 'Deployment' | 'Job' | 'PersistentVolumeClaim';

export interface IncidentSources {
	pods: IncidentSource;
	replicaSets: IncidentSource;
	deployments: IncidentSource;
	jobs: IncidentSource;
	pvcs: IncidentSource;
	events: IncidentSource;
	nodes: IncidentSource;
	storageClasses: IncidentSource;
}

export interface IncidentEvidence {
	reason: string;
	type: string;
	count: number;
	at: number;
}

export interface IncidentScheduling {
	message: string;
	requests: string[];
	nodeSelector: string[];
	tolerations: string[];
	affinity: string[];
	claims: string[];
}

export interface IncidentMember {
	kind: IncidentMemberKind;
	name: string;
	status: string;
	reason: string;
	images: string[];
	events: IncidentEvidence[];
	scheduling?: IncidentScheduling;
}

export interface IncidentGroup {
	id: string;
	ownerResolved: boolean;
	namespace: string;
	ownerKind: string;
	ownerName: string;
	severity: IncidentSeverity;
	members: IncidentMember[];
}

export interface IncidentSnapshot {
	asOf: number;
	namespace: string;
	sources: IncidentSources;
	groups: IncidentGroup[];
	nodeTaints: string[];
}

export const INCIDENT_SOURCE_KEYS: readonly (keyof IncidentSources)[] = [
	'pods',
	'replicaSets',
	'deployments',
	'jobs',
	'pvcs',
	'events',
	'nodes',
	'storageClasses'
];

const SOURCE_STATUSES: readonly IncidentSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const SEVERITIES: readonly IncidentSeverity[] = ['error', 'warning', 'info'];
const MEMBER_KINDS: readonly IncidentMemberKind[] = [
	'Pod',
	'Deployment',
	'Job',
	'PersistentVolumeClaim'
];
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const GROUP_ID_RE = /^[0-9a-f]{32}$/;

export function isValidIncidentNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	if (value === '' || value === '*') return true;
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

export function normalizeIncidentNamespace(raw: string | null | undefined): string {
	const value = (raw ?? '').trim();
	return value === '' ? '*' : value;
}

function invalidIncidents(message = 'Invalid incidents snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_INCIDENTS', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asStringArray(value: unknown, field: string): string[] {
	if (!Array.isArray(value)) throw invalidIncidents(`${field} must be an array`);
	const out: string[] = [];
	for (const item of value) {
		if (typeof item !== 'string') throw invalidIncidents(`${field} entries must be strings`);
		out.push(item);
	}
	return out;
}

function asSource(value: unknown, field: string): IncidentSource {
	if (typeof value !== 'string' || !SOURCE_STATUSES.includes(value as IncidentSource)) {
		throw invalidIncidents(`Invalid source status for ${field}`);
	}
	return value as IncidentSource;
}

function asEvidenceArray(value: unknown): IncidentEvidence[] {
	if (!Array.isArray(value)) throw invalidIncidents('events must be an array');
	return value.map((entry) => {
		if (!isPlainObject(entry)) throw invalidIncidents('event evidence must be an object');
		if (typeof entry.reason !== 'string' || typeof entry.type !== 'string') {
			throw invalidIncidents('invalid event evidence text field');
		}
		if (typeof entry.count !== 'number' || !Number.isSafeInteger(entry.count) || entry.count < 0) {
			throw invalidIncidents('invalid event evidence count');
		}
		if (typeof entry.at !== 'number' || !Number.isSafeInteger(entry.at) || entry.at < 0) {
			throw invalidIncidents('invalid event evidence timestamp');
		}
		return {
			reason: entry.reason,
			type: entry.type,
			count: entry.count,
			at: entry.at
		};
	});
}

function asScheduling(value: unknown, memberKind: IncidentMemberKind): IncidentScheduling | undefined {
	if (value === undefined) return undefined;
	if (memberKind !== 'Pod') {
		throw invalidIncidents('scheduling is only valid for Pod members');
	}
	if (!isPlainObject(value)) throw invalidIncidents('scheduling must be an object');
	if (typeof value.message !== 'string') {
		throw invalidIncidents('scheduling.message must be a string');
	}
	return {
		message: value.message,
		requests: asStringArray(value.requests, 'scheduling.requests'),
		nodeSelector: asStringArray(value.nodeSelector, 'scheduling.nodeSelector'),
		tolerations: asStringArray(value.tolerations, 'scheduling.tolerations'),
		affinity: asStringArray(value.affinity, 'scheduling.affinity'),
		claims: asStringArray(value.claims, 'scheduling.claims')
	};
}

export function validateIncidentSnapshot(
	raw: unknown,
	expectedNamespace: string
): IncidentSnapshot {
	if (!isPlainObject(raw)) throw invalidIncidents('snapshot must be an object');
	if (typeof raw.asOf !== 'number' || !Number.isSafeInteger(raw.asOf) || raw.asOf < 0) {
		throw invalidIncidents('invalid snapshot timestamp');
	}
	const expected = normalizeIncidentNamespace(expectedNamespace);
	if (typeof raw.namespace !== 'string' || raw.namespace !== expected) {
		throw invalidIncidents('snapshot namespace mismatch');
	}
	if (!isPlainObject(raw.sources)) throw invalidIncidents('sources must be an object');

	const sources: IncidentSources = {
		pods: asSource(raw.sources.pods, 'pods'),
		replicaSets: asSource(raw.sources.replicaSets, 'replicaSets'),
		deployments: asSource(raw.sources.deployments, 'deployments'),
		jobs: asSource(raw.sources.jobs, 'jobs'),
		pvcs: asSource(raw.sources.pvcs, 'pvcs'),
		events: asSource(raw.sources.events, 'events'),
		nodes: asSource(raw.sources.nodes, 'nodes'),
		storageClasses: asSource(raw.sources.storageClasses, 'storageClasses')
	};

	const nodeTaints = asStringArray(raw.nodeTaints, 'nodeTaints');

	if (!Array.isArray(raw.groups)) throw invalidIncidents('groups must be an array');
	const seenGroupIds = new Set<string>();
	const groups: IncidentGroup[] = raw.groups.map((rawGroup) => {
		if (!isPlainObject(rawGroup)) throw invalidIncidents('group must be an object');
		if (typeof rawGroup.id !== 'string' || !GROUP_ID_RE.test(rawGroup.id)) {
			throw invalidIncidents('group id must be 32 lowercase hex chars');
		}
		if (seenGroupIds.has(rawGroup.id)) {
			throw invalidIncidents('duplicate group id');
		}
		seenGroupIds.add(rawGroup.id);
		if (typeof rawGroup.ownerResolved !== 'boolean') {
			throw invalidIncidents('group ownerResolved must be a boolean');
		}
		if (
			typeof rawGroup.namespace !== 'string' ||
			rawGroup.namespace.trim().length === 0 ||
			typeof rawGroup.ownerKind !== 'string' ||
			rawGroup.ownerKind.trim().length === 0 ||
			typeof rawGroup.ownerName !== 'string' ||
			rawGroup.ownerName.trim().length === 0
		) {
			throw invalidIncidents('group identity fields must be non-empty strings');
		}
		if (expected !== '*' && rawGroup.namespace !== expected) {
			throw invalidIncidents('group namespace does not match requested scope');
		}
		if (
			typeof rawGroup.severity !== 'string' ||
			!SEVERITIES.includes(rawGroup.severity as IncidentSeverity)
		) {
			throw invalidIncidents('invalid group severity');
		}
		if (!Array.isArray(rawGroup.members) || rawGroup.members.length === 0) {
			throw invalidIncidents('group members must be a non-empty array');
		}
		const seenMembers = new Set<string>();
		const members: IncidentMember[] = rawGroup.members.map((rawMember) => {
			if (!isPlainObject(rawMember)) throw invalidIncidents('member must be an object');
			if (
				typeof rawMember.kind !== 'string' ||
				!MEMBER_KINDS.includes(rawMember.kind as IncidentMemberKind)
			) {
				throw invalidIncidents('invalid member kind');
			}
			const kind = rawMember.kind as IncidentMemberKind;
			if (typeof rawMember.name !== 'string' || rawMember.name.trim().length === 0) {
				throw invalidIncidents('member name must be a non-empty string');
			}
			const mKey = `${kind}\0${rawMember.name}`;
			if (seenMembers.has(mKey)) {
				throw invalidIncidents('duplicate member in group');
			}
			seenMembers.add(mKey);
			if (typeof rawMember.status !== 'string' || typeof rawMember.reason !== 'string') {
				throw invalidIncidents('member status and reason must be strings');
			}
			const member: IncidentMember = {
				kind,
				name: rawMember.name,
				status: rawMember.status,
				reason: rawMember.reason,
				images: asStringArray(rawMember.images, 'member.images'),
				events: asEvidenceArray(rawMember.events)
			};
			const scheduling = asScheduling(rawMember.scheduling, kind);
			if (scheduling) {
				member.scheduling = scheduling;
			}
			return member;
		});

		return {
			id: rawGroup.id,
			ownerResolved: rawGroup.ownerResolved,
			namespace: rawGroup.namespace,
			ownerKind: rawGroup.ownerKind,
			ownerName: rawGroup.ownerName,
			severity: rawGroup.severity as IncidentSeverity,
			members
		};
	});

	return {
		asOf: raw.asOf,
		namespace: expected,
		sources,
		groups,
		nodeTaints
	};
}

export async function getIncidents(
	clusterId: string,
	namespace: string,
	signal: AbortSignal
): Promise<IncidentSnapshot> {
	if (typeof clusterId !== 'string' || clusterId.trim().length === 0) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const normalized = normalizeIncidentNamespace(namespace);
	if (!isValidIncidentNamespace(normalized)) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Invalid namespace');
	}
	const query = normalized === '*' ? '' : `?${new URLSearchParams({ namespace: normalized })}`;
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/incidents${query}`,
		{ signal }
	);
	return validateIncidentSnapshot(raw, normalized);
}

export function incidentsErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения диагностики.',
				'Insufficient Kubernetes permissions to read diagnostics.'
			);
		}
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(
				loc,
				'Укажите корректный namespace (DNS-1123) или все namespace (*).',
				'Specify a valid namespace (DNS-1123) or all namespaces (*).'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Превышен лимит запросов или размера снимка диагностики.',
				'Diagnostics request or snapshot limit exceeded.'
			);
		}
		if (error.code === 'INVALID_INCIDENTS') {
			return tr(
				loc,
				'Сервер вернул некорректный снимок диагностики.',
				'Server returned an invalid diagnostics snapshot.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(
				loc,
				'Диагностика проблем сейчас недоступна.',
				'Incident diagnostics are currently unavailable.'
			);
		}
	}
	return tr(loc, 'Не удалось загрузить диагностику проблем.', 'Failed to load incident diagnostics.');
}
