import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type StorageSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';
export type StorageBinding =
	| 'verified'
	| 'unverified'
	| 'mismatch'
	| 'missing'
	| 'unbound'
	| 'unknown';

export interface StorageSources {
	pvcs: StorageSource;
	pvs: StorageSource;
	storageClasses: StorageSource;
	pods: StorageSource;
	events: StorageSource;
}

export interface StorageEvidence {
	reason: string;
	type: string;
	count: number;
	at: number;
}

export interface StorageClassInfo {
	name: string;
	provisioner: string;
	bindingMode: string;
	reclaimPolicy: string;
}

export interface StorageVolume {
	name: string;
	phase: string;
	capacity: string;
	accessModes: string[];
	reclaimPolicy: string;
	storageClassName: string;
	events: StorageEvidence[];
}

export interface StorageConsumer {
	name: string;
	phase: string;
	nodeName: string;
	readOnly: boolean;
	events: StorageEvidence[];
}

export interface StorageClaim {
	namespace: string;
	name: string;
	phase: string;
	requested: string;
	capacity: string;
	accessModes: string[];
	storageClassName: string;
	storageClass?: StorageClassInfo;
	volumeName: string;
	volume?: StorageVolume;
	binding: StorageBinding;
	waitingForConsumer: boolean;
	consumers: StorageConsumer[];
	events: StorageEvidence[];
}

export interface StorageSnapshot {
	asOf: number;
	namespace: string;
	sources: StorageSources;
	claims: StorageClaim[];
}

export const STORAGE_SOURCE_KEYS: readonly (keyof StorageSources)[] = [
	'pvcs',
	'pvs',
	'storageClasses',
	'pods',
	'events'
];

const SOURCE_STATUSES: readonly StorageSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const BINDING_STATES: readonly StorageBinding[] = [
	'verified',
	'unverified',
	'mismatch',
	'missing',
	'unbound',
	'unknown'
];
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function isValidStorageNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	if (value === '' || value === '*') return true;
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

export function isConcreteStorageNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

export function normalizeStorageNamespace(raw: string | null | undefined): string {
	const value = (raw ?? '').trim();
	return value === '' ? '*' : value;
}

function invalidStorage(message = 'Invalid storage snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_STORAGE', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asString(value: unknown, field: string): string {
	if (typeof value !== 'string') throw invalidStorage(`${field} must be a string`);
	return value;
}

function asStringArray(value: unknown, field: string): string[] {
	if (!Array.isArray(value)) throw invalidStorage(`${field} must be an array`);
	const out: string[] = [];
	for (const item of value) {
		if (typeof item !== 'string') throw invalidStorage(`${field} entries must be strings`);
		out.push(item);
	}
	return out;
}

function asSource(value: unknown, field: string): StorageSource {
	if (typeof value !== 'string' || !SOURCE_STATUSES.includes(value as StorageSource)) {
		throw invalidStorage(`Invalid source status for ${field}`);
	}
	return value as StorageSource;
}

function asBinding(value: unknown): StorageBinding {
	if (typeof value !== 'string' || !BINDING_STATES.includes(value as StorageBinding)) {
		throw invalidStorage('Invalid claim binding state');
	}
	return value as StorageBinding;
}

function asEvidenceArray(value: unknown): StorageEvidence[] {
	if (!Array.isArray(value)) throw invalidStorage('events must be an array');
	return value.map((entry) => {
		if (!isPlainObject(entry)) throw invalidStorage('event evidence must be an object');
		if (typeof entry.count !== 'number' || !Number.isSafeInteger(entry.count) || entry.count < 0) {
			throw invalidStorage('invalid event count');
		}
		if (typeof entry.at !== 'number' || !Number.isSafeInteger(entry.at) || entry.at < 0) {
			throw invalidStorage('invalid event timestamp');
		}
		return {
			reason: asString(entry.reason, 'event.reason'),
			type: asString(entry.type, 'event.type'),
			count: entry.count,
			at: entry.at
		};
	});
}

function asStorageClass(value: unknown): StorageClassInfo | undefined {
	if (value === undefined) return undefined;
	if (!isPlainObject(value)) throw invalidStorage('storageClass must be an object');
	return {
		name: asString(value.name, 'storageClass.name'),
		provisioner: asString(value.provisioner, 'storageClass.provisioner'),
		bindingMode: asString(value.bindingMode, 'storageClass.bindingMode'),
		reclaimPolicy: asString(value.reclaimPolicy, 'storageClass.reclaimPolicy')
	};
}

function asVolume(value: unknown): StorageVolume | undefined {
	if (value === undefined) return undefined;
	if (!isPlainObject(value)) throw invalidStorage('volume must be an object');
	return {
		name: asString(value.name, 'volume.name'),
		phase: asString(value.phase, 'volume.phase'),
		capacity: asString(value.capacity, 'volume.capacity'),
		accessModes: asStringArray(value.accessModes, 'volume.accessModes'),
		reclaimPolicy: asString(value.reclaimPolicy, 'volume.reclaimPolicy'),
		storageClassName: asString(value.storageClassName, 'volume.storageClassName'),
		events: asEvidenceArray(value.events)
	};
}

export function validateStorageSnapshot(
	raw: unknown,
	expectedNamespace: string
): StorageSnapshot {
	if (!isPlainObject(raw)) throw invalidStorage('snapshot must be an object');
	if (typeof raw.asOf !== 'number' || !Number.isSafeInteger(raw.asOf) || raw.asOf < 0) {
		throw invalidStorage('invalid snapshot timestamp');
	}
	const expected = normalizeStorageNamespace(expectedNamespace);
	if (typeof raw.namespace !== 'string' || raw.namespace !== expected) {
		throw invalidStorage('snapshot namespace mismatch');
	}
	if (!isPlainObject(raw.sources)) throw invalidStorage('sources must be an object');

	const sources: StorageSources = {
		pvcs: asSource(raw.sources.pvcs, 'pvcs'),
		pvs: asSource(raw.sources.pvs, 'pvs'),
		storageClasses: asSource(raw.sources.storageClasses, 'storageClasses'),
		pods: asSource(raw.sources.pods, 'pods'),
		events: asSource(raw.sources.events, 'events')
	};

	if (!Array.isArray(raw.claims)) throw invalidStorage('claims must be an array');
	const seenClaims = new Set<string>();
	const claims: StorageClaim[] = raw.claims.map((rawClaim) => {
		if (!isPlainObject(rawClaim)) throw invalidStorage('claim must be an object');
		const namespace = asString(rawClaim.namespace, 'claim.namespace');
		const name = asString(rawClaim.name, 'claim.name');
		if (!namespace.trim() || !name.trim()) {
			throw invalidStorage('claim namespace and name must be non-empty');
		}
		if (expected !== '*' && namespace !== expected) {
			throw invalidStorage('claim namespace does not match requested scope');
		}
		const cKey = `${namespace}\0${name}`;
		if (seenClaims.has(cKey)) throw invalidStorage('duplicate claim in snapshot');
		seenClaims.add(cKey);

		if (typeof rawClaim.waitingForConsumer !== 'boolean') {
			throw invalidStorage('claim.waitingForConsumer must be a boolean');
		}
		if (!Array.isArray(rawClaim.consumers)) {
			throw invalidStorage('claim.consumers must be an array');
		}
		const seenConsumers = new Set<string>();
		const consumers: StorageConsumer[] = rawClaim.consumers.map((rawConsumer) => {
			if (!isPlainObject(rawConsumer)) throw invalidStorage('consumer must be an object');
			const cName = asString(rawConsumer.name, 'consumer.name');
			if (!cName.trim()) throw invalidStorage('consumer name must be non-empty');
			if (seenConsumers.has(cName)) throw invalidStorage('duplicate consumer in claim');
			seenConsumers.add(cName);
			if (typeof rawConsumer.readOnly !== 'boolean') {
				throw invalidStorage('consumer.readOnly must be a boolean');
			}
			return {
				name: cName,
				phase: asString(rawConsumer.phase, 'consumer.phase'),
				nodeName: asString(rawConsumer.nodeName, 'consumer.nodeName'),
				readOnly: rawConsumer.readOnly,
				events: asEvidenceArray(rawConsumer.events)
			};
		});

		const claim: StorageClaim = {
			namespace,
			name,
			phase: asString(rawClaim.phase, 'claim.phase'),
			requested: asString(rawClaim.requested, 'claim.requested'),
			capacity: asString(rawClaim.capacity, 'claim.capacity'),
			accessModes: asStringArray(rawClaim.accessModes, 'claim.accessModes'),
			storageClassName: asString(rawClaim.storageClassName, 'claim.storageClassName'),
			volumeName: asString(rawClaim.volumeName, 'claim.volumeName'),
			binding: asBinding(rawClaim.binding),
			waitingForConsumer: rawClaim.waitingForConsumer,
			consumers,
			events: asEvidenceArray(rawClaim.events)
		};

		const storageClass = asStorageClass(rawClaim.storageClass);
		if (storageClass) claim.storageClass = storageClass;
		const volume = asVolume(rawClaim.volume);
		if (volume) claim.volume = volume;
		return claim;
	});

	return {
		asOf: raw.asOf,
		namespace: expected,
		sources,
		claims
	};
}

export async function getStorage(
	clusterId: string,
	namespace: string,
	signal: AbortSignal
): Promise<StorageSnapshot> {
	if (typeof clusterId !== 'string' || clusterId.trim().length === 0) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const normalized = normalizeStorageNamespace(namespace);
	if (!isValidStorageNamespace(normalized)) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Invalid namespace');
	}
	const query = normalized === '*' ? '' : `?${new URLSearchParams({ namespace: normalized })}`;
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/storage${query}`,
		{ signal }
	);
	return validateStorageSnapshot(raw, normalized);
}

export function storageErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения связей томов.',
				'Insufficient Kubernetes permissions to read storage relationships.'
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
				'Превышен лимит запросов или размера снимка хранилища.',
				'Storage request or snapshot limit exceeded.'
			);
		}
		if (error.code === 'INVALID_STORAGE') {
			return tr(
				loc,
				'Сервер вернул некорректный снимок связей томов.',
				'Server returned an invalid storage snapshot.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(
				loc,
				'Связи томов сейчас недоступны.',
				'Storage relationships are currently unavailable.'
			);
		}
	}
	return tr(loc, 'Не удалось загрузить связи томов.', 'Failed to load storage relationships.');
}
