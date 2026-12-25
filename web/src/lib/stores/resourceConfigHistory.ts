import { get, writable } from 'svelte/store';
import type { RawResource, ResourceKind } from '../api/types';
import { tr, type AppLocale } from '../i18n';
import {
	formatCompareSideError,
	formatNormalizedResourceYaml,
	IGNORED_RUNTIME_SUMMARY_LABELS,
	isEnvCompareSupported,
	normalizeResourceForCompare,
	verifyExactResourceIdentity,
	type EnvironmentConfigDiff
} from '../resources/environmentCompare';
import { getSchema } from '../resources/schemaRegistry';
import { computeYamlDiff, type YamlDiffOptions } from '../resources/yamlDiff';

export const MAX_HISTORY_PER_OBJECT = 10;
export const MAX_HISTORY_TOTAL = 50;
export const MAX_SNAPSHOT_BYTES = 256 * 1024;
export const MAX_HISTORY_TOTAL_BYTES = 4 * 1024 * 1024;
export const MAX_SNAPSHOT_LABEL_LENGTH = 80;
export const MAX_RENDERED_HISTORY_DIFF_LINES = 500;

export interface ConfigHistoryTarget {
	clusterId: string;
	kind: ResourceKind;
	apiVersion?: string;
	kindName?: string;
	namespace: string;
	name: string;
	uid: string;
	resourceVersion?: string;
}

export interface ConfigSnapshot {
	id: string;
	key: string;
	clusterId: string;
	kind: ResourceKind;
	namespace: string;
	name: string;
	uid: string;
	resourceVersion: string;
	label: string;
	savedAt: number;
	seq: number;
	byteSize: number;
	configYaml: string;
}

export type VerifyConfigHistoryErrorReason =
	| 'forbidden_kind'
	| 'invalid_target'
	| 'secret'
	| 'mismatch'
	| 'uid_mismatch'
	| 'version_mismatch';

export type VerifyConfigHistoryResult =
	| {
			ok: true;
			resource: RawResource;
			uid: string;
			resourceVersion: string;
	  }
	| {
			ok: false;
			reason: VerifyConfigHistoryErrorReason;
			actualUid?: string;
			actualResourceVersion?: string;
	  };

export type ProjectConfigSnapshotResult =
	| { ok: true; configYaml: string; byteSize: number }
	| { ok: false; reason: 'empty' | 'too_large'; limit: number; actual: number };

export type SaveConfigSnapshotResult =
	| {
			ok: true;
			snapshot: ConfigSnapshot;
			unchangedFromLatest: boolean;
			evictedCount: number;
	  }
	| {
			ok: false;
			reason: 'forbidden_kind' | 'invalid_target' | 'empty' | 'too_large';
			limit?: number;
			actual?: number;
	  };

export interface ConfigHistoryStats {
	objectCount: number;
	totalCount: number;
	totalBytes: number;
}

// Volatile tab-memory store only: never persist to storage and never log snapshot contents.
export const resourceConfigHistoryStore = writable<Record<string, ConfigSnapshot[]>>({});

let nextSnapshotSeq = 0;

function utf8ByteLength(text: string): number {
	return new TextEncoder().encode(text).byteLength;
}

export function isConfigHistorySupported(kind?: ResourceKind | null): kind is ResourceKind {
	if (!kind || kind === 'secrets' || kind === 'pods') return false;
	return isEnvCompareSupported(kind);
}

export function isValidConfigHistoryNamespace(namespace?: string | null): boolean {
	const ns = (namespace ?? '').trim();
	return Boolean(ns && ns !== '*' && ns !== '_cluster');
}

export function isValidConfigHistoryTarget(input: {
	clusterId?: string | null;
	kind?: ResourceKind | null;
	namespace?: string | null;
	name?: string | null;
	uid?: string | null;
}): boolean {
	if (!isConfigHistorySupported(input.kind)) return false;
	if (!isValidConfigHistoryNamespace(input.namespace)) return false;
	return Boolean(input.clusterId?.trim() && input.name?.trim() && input.uid?.trim());
}

export function configHistoryKey(
	clusterId: string,
	kind: ResourceKind,
	namespace: string,
	name: string,
	uid: string
): string {
	return JSON.stringify([clusterId.trim(), kind, namespace.trim(), name.trim(), uid.trim()]);
}

export function normalizeSnapshotLabel(raw?: string | null): string {
	if (!raw) return '';
	// Strip ASCII control characters and collapse whitespace.
	const cleaned = raw.replace(/[\u0000-\u001f\u007f]+/g, ' ').replace(/\s+/g, ' ').trim();
	if (cleaned.length <= MAX_SNAPSHOT_LABEL_LENGTH) return cleaned;
	return cleaned.slice(0, MAX_SNAPSHOT_LABEL_LENGTH).trim();
}

export function verifyConfigHistoryResource(
	item: unknown,
	expected: {
		kind: ResourceKind;
		apiVersion?: string;
		kindName?: string;
		namespace: string;
		name: string;
		expectedUid: string;
		expectedResourceVersion?: string;
		requireResourceVersionMatch: boolean;
	}
): VerifyConfigHistoryResult {
	if (!isConfigHistorySupported(expected.kind)) {
		return { ok: false, reason: 'forbidden_kind' };
	}
	const namespace = expected.namespace.trim();
	const name = expected.name.trim();
	const expectedUid = expected.expectedUid.trim();
	const expectedRv = (expected.expectedResourceVersion ?? '').trim();
	if (
		!isValidConfigHistoryNamespace(namespace) ||
		!name ||
		!expectedUid ||
		(expected.requireResourceVersionMatch && !expectedRv)
	) {
		return { ok: false, reason: 'invalid_target' };
	}

	const schema = getSchema(expected.kind);
	if (expected.kindName?.trim() && expected.kindName.trim() !== schema.kind) {
		return { ok: false, reason: 'mismatch' };
	}
	if (expected.apiVersion?.trim() && expected.apiVersion.trim() !== schema.apiVersion) {
		return { ok: false, reason: 'mismatch' };
	}

	const identity = verifyExactResourceIdentity(item, schema.kind, namespace, name);
	if (!identity.ok) {
		return { ok: false, reason: identity.reason };
	}

	const resource = identity.resource;
	const gotApiVersion = typeof resource.apiVersion === 'string' ? resource.apiVersion.trim() : '';
	if (gotApiVersion !== schema.apiVersion) {
		return { ok: false, reason: 'mismatch' };
	}

	const gotUid = typeof resource.metadata?.uid === 'string' ? resource.metadata.uid.trim() : '';
	const gotRv =
		typeof resource.metadata?.resourceVersion === 'string'
			? resource.metadata.resourceVersion.trim()
			: '';
	if (!gotUid || !gotRv) {
		return { ok: false, reason: 'mismatch', actualUid: gotUid, actualResourceVersion: gotRv };
	}
	if (gotUid !== expectedUid) {
		return { ok: false, reason: 'uid_mismatch', actualUid: gotUid, actualResourceVersion: gotRv };
	}
	if (expected.requireResourceVersionMatch && gotRv !== expectedRv) {
		return {
			ok: false,
			reason: 'version_mismatch',
			actualUid: gotUid,
			actualResourceVersion: gotRv
		};
	}

	return { ok: true, resource, uid: gotUid, resourceVersion: gotRv };
}

export function projectResourceConfigYaml(
	resource: RawResource,
	maxBytes = MAX_SNAPSHOT_BYTES
): ProjectConfigSnapshotResult {
	const limit = Math.max(0, Math.floor(maxBytes));
	const normalized = normalizeResourceForCompare(resource);
	const formatted = formatNormalizedResourceYaml(normalized, limit);
	if (!formatted.ok) {
		return { ok: false, reason: 'too_large', limit: formatted.limit, actual: formatted.actual };
	}
	if (!formatted.text.trim()) {
		return { ok: false, reason: 'empty', limit, actual: 0 };
	}
	const byteSize = utf8ByteLength(formatted.text);
	if (byteSize > limit) {
		return { ok: false, reason: 'too_large', limit, actual: byteSize };
	}
	return { ok: true, configYaml: formatted.text, byteSize };
}

export function getSnapshotsForTarget(
	clusterId: string,
	kind: ResourceKind,
	namespace: string,
	name: string,
	uid: string,
	map?: Record<string, ConfigSnapshot[]>
): ConfigSnapshot[] {
	if (!isValidConfigHistoryTarget({ clusterId, kind, namespace, name, uid })) return [];
	const source = map ?? get(resourceConfigHistoryStore);
	const key = configHistoryKey(clusterId, kind, namespace, name, uid);
	const list = Object.prototype.hasOwnProperty.call(source, key) ? source[key] : undefined;
	if (!list || list.length === 0) return [];
	// Return newest first without mutating stored array.
	return [...list].sort((a, b) => b.savedAt - a.savedAt || b.seq - a.seq);
}

export function getConfigHistoryStats(
	map?: Record<string, ConfigSnapshot[]>
): ConfigHistoryStats {
	const source = map ?? get(resourceConfigHistoryStore);
	let objectCount = 0;
	let totalCount = 0;
	let totalBytes = 0;
	for (const key of Object.keys(source)) {
		const list = source[key];
		if (!list || list.length === 0) continue;
		objectCount += 1;
		totalCount += list.length;
		for (const snap of list) {
			totalBytes += snap.byteSize;
		}
	}
	return { objectCount, totalCount, totalBytes };
}

function compareOldestFirst(a: ConfigSnapshot, b: ConfigSnapshot): number {
	return a.savedAt - b.savedAt || a.seq - b.seq;
}

export function saveConfigSnapshot(input: {
	clusterId: string;
	kind: ResourceKind;
	namespace: string;
	name: string;
	uid: string;
	resourceVersion: string;
	configYaml: string;
	label?: string;
	savedAt?: number;
}): SaveConfigSnapshotResult {
	if (!isConfigHistorySupported(input.kind)) {
		return { ok: false, reason: 'forbidden_kind' };
	}
	const clusterId = input.clusterId.trim();
	const namespace = input.namespace.trim();
	const name = input.name.trim();
	const uid = input.uid.trim();
	const resourceVersion = input.resourceVersion.trim();
	if (!clusterId || !isValidConfigHistoryNamespace(namespace) || !name || !uid || !resourceVersion) {
		return { ok: false, reason: 'invalid_target' };
	}
	if (!input.configYaml.trim()) {
		return { ok: false, reason: 'empty', limit: MAX_SNAPSHOT_BYTES, actual: 0 };
	}
	const byteSize = utf8ByteLength(input.configYaml);
	if (byteSize > MAX_SNAPSHOT_BYTES) {
		return {
			ok: false,
			reason: 'too_large',
			limit: MAX_SNAPSHOT_BYTES,
			actual: byteSize
		};
	}

	const key = configHistoryKey(clusterId, input.kind, namespace, name, uid);
	const seq = ++nextSnapshotSeq;
	const savedAt = typeof input.savedAt === 'number' && Number.isFinite(input.savedAt)
		? input.savedAt
		: Date.now();
	const snapshot: ConfigSnapshot = {
		id: `snap-${seq}`,
		key,
		clusterId,
		kind: input.kind,
		namespace,
		name,
		uid,
		resourceVersion,
		label: normalizeSnapshotLabel(input.label),
		savedAt,
		seq,
		byteSize,
		configYaml: input.configYaml
	};

	let unchangedFromLatest = false;
	let evictedCount = 0;

	resourceConfigHistoryStore.update((curr) => {
		const next: Record<string, ConfigSnapshot[]> = {};
		for (const k of Object.keys(curr)) {
			next[k] = curr[k].slice();
		}

		const targetList = next[key] ? next[key].slice() : [];
		if (targetList.length > 0) {
			const latest = [...targetList].sort((a, b) => b.savedAt - a.savedAt || b.seq - a.seq)[0];
			if (latest && latest.configYaml === snapshot.configYaml) {
				unchangedFromLatest = true;
			}
		}

		// Per-object bound: evict oldest snapshots for this exact target+UID.
		while (targetList.length >= MAX_HISTORY_PER_OBJECT) {
			targetList.sort(compareOldestFirst);
			targetList.shift();
			evictedCount += 1;
		}
		if (targetList.length > 0) {
			next[key] = targetList;
		} else {
			delete next[key];
		}

		const countAndBytes = () => {
			let count = 0;
			let bytes = 0;
			for (const k of Object.keys(next)) {
				for (const entry of next[k]) {
					count += 1;
					bytes += entry.byteSize;
				}
			}
			return { count, bytes };
		};

		const removeOldestGlobal = (): boolean => {
			let oldestKey = '';
			let oldestIdx = -1;
			let oldestSnap: ConfigSnapshot | null = null;
			for (const k of Object.keys(next)) {
				const list = next[k];
				for (let i = 0; i < list.length; i++) {
					const candidate = list[i];
					if (!oldestSnap || compareOldestFirst(candidate, oldestSnap) < 0) {
						oldestSnap = candidate;
						oldestKey = k;
						oldestIdx = i;
					}
				}
			}
			if (!oldestSnap || oldestIdx < 0) return false;
			next[oldestKey].splice(oldestIdx, 1);
			if (next[oldestKey].length === 0) {
				delete next[oldestKey];
			}
			evictedCount += 1;
			return true;
		};

		// Global count and total byte bounds.
		let totals = countAndBytes();
		while (
			totals.count >= MAX_HISTORY_TOTAL ||
			totals.bytes + snapshot.byteSize > MAX_HISTORY_TOTAL_BYTES
		) {
			if (!removeOldestGlobal()) break;
			totals = countAndBytes();
		}

		const updatedTarget = next[key] ? next[key].slice() : [];
		updatedTarget.push(snapshot);
		updatedTarget.sort(compareOldestFirst);
		next[key] = updatedTarget;

		return next;
	});

	return { ok: true, snapshot, unchangedFromLatest, evictedCount };
}

export function deleteConfigSnapshot(key: string, snapshotId: string): boolean {
	let deleted = false;
	resourceConfigHistoryStore.update((curr) => {
		if (!Object.prototype.hasOwnProperty.call(curr, key)) return curr;
		const list = curr[key];
		const filtered = list.filter((entry) => entry.id !== snapshotId);
		if (filtered.length === list.length) return curr;
		deleted = true;
		const next = { ...curr };
		if (filtered.length > 0) {
			next[key] = filtered;
		} else {
			delete next[key];
		}
		return next;
	});
	return deleted;
}

export function clearConfigHistoryForTarget(key: string): number {
	let removed = 0;
	resourceConfigHistoryStore.update((curr) => {
		if (!Object.prototype.hasOwnProperty.call(curr, key)) return curr;
		removed = curr[key].length;
		const next = { ...curr };
		delete next[key];
		return next;
	});
	return removed;
}

export function clearConfigHistoryForTests(): void {
	nextSnapshotSeq = 0;
	resourceConfigHistoryStore.set({});
}

export function computeConfigSnapshotDiff(
	leftConfigYaml: string,
	rightConfigYaml: string,
	options: YamlDiffOptions = {}
): EnvironmentConfigDiff {
	return {
		ignoredFields: IGNORED_RUNTIME_SUMMARY_LABELS,
		diff: computeYamlDiff(leftConfigYaml, rightConfigYaml, {
			...options,
			maxChars: Math.max(0, Math.floor(options.maxChars ?? MAX_SNAPSHOT_BYTES))
		})
	};
}

export function formatSnapshotSize(bytes: number, loc: AppLocale): string {
	const safe = Math.max(0, Math.round(bytes));
	if (safe < 1024) {
		return `${safe} ${loc === 'en' ? 'B' : 'Б'}`;
	}
	const kib = safe / 1024;
	const num = kib >= 10 ? kib.toFixed(0) : kib.toFixed(1);
	return `${num} ${loc === 'en' ? 'KiB' : 'КиБ'}`;
}

export function formatSnapshotTimestamp(timestamp: number, loc: AppLocale): string {
	try {
		return new Intl.DateTimeFormat(loc === 'en' ? 'en-US' : 'ru-RU', {
			year: 'numeric',
			month: '2-digit',
			day: '2-digit',
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit'
		}).format(new Date(timestamp));
	} catch {
		return new Date(timestamp).toISOString();
	}
}

export function formatConfigHistoryVerifyError(
	result: Extract<VerifyConfigHistoryResult, { ok: false }>,
	kind: ResourceKind,
	namespace: string,
	name: string,
	loc: AppLocale
): string {
	const schema = getSchema(kind);
	const target = `${schema.kind} ${namespace}/${name}`;
	switch (result.reason) {
		case 'forbidden_kind':
		case 'secret':
			return tr(
				loc,
				'Локальная история снимков недоступна для этого типа ресурса.',
				'Local config history is disabled for this resource kind.'
			);
		case 'invalid_target':
			return tr(
				loc,
				'Отсутствуют обязательные данные объекта (namespace, имя, UID или resourceVersion).',
				'Required resource identity fields are missing (namespace, name, UID, or resourceVersion).'
			);
		case 'uid_mismatch':
			return tr(
				loc,
				`UID объекта ${target} изменился — снимок отменён, чтобы не смешать разные объекты.`,
				`The UID of ${target} changed — aborted to avoid mixing distinct objects.`
			);
		case 'version_mismatch':
			return tr(
				loc,
				`Версия объекта изменилась (сервер: rv=${result.actualResourceVersion || '—'}). Обновите инспектор и повторите сохранение.`,
				`Resource version changed (server: rv=${result.actualResourceVersion || '—'}). Refresh the inspector and retry saving.`
			);
		case 'mismatch':
		default:
			return tr(
				loc,
				`Ответ сервера не соответствует ожидаемому объекту ${target}.`,
				`The server response did not match expected object ${target}.`
			);
	}
}

export function formatConfigHistoryFetchError(
	err: unknown,
	kind: ResourceKind,
	namespace: string,
	name: string,
	loc: AppLocale
): string {
	const schema = getSchema(kind);
	return formatCompareSideError(
		err,
		tr(loc, 'История', 'History'),
		schema.kind,
		namespace,
		name,
		loc
	);
}
