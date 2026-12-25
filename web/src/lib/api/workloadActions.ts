import { postAction } from './actionRequest';
import type { RawResource } from './types';
import { tr, type AppLocale } from '../i18n';

export type WorkloadActionKind = 'runJob' | 'rollback';

export interface WorkloadTargetIdentity {
	namespace: string;
	name: string;
	uid: string;
	resourceVersion: string;
}

export interface WorkloadReplicaSetRef {
	name: string;
	uid: string;
	resourceVersion: string;
	revision: string;
}

export interface WorkloadRunJobIntent extends WorkloadTargetIdentity {
	action: 'runJob';
	jobName: string;
}

export interface WorkloadRollbackIntent extends WorkloadTargetIdentity {
	action: 'rollback';
	replicaSet: WorkloadReplicaSetRef;
}

export type WorkloadActionIntent = WorkloadRunJobIntent | WorkloadRollbackIntent;

export interface WorkloadActionPreview {
	previewId: string;
	expiresAt: string;
	before: string;
	after: string;
}

export const JOB_NAME_PREFIX = 'manual-';
export const JOB_NAME_MAX_LENGTH = 63;

const MANUAL_JOB_NAME_RE = /^manual-[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const POSITIVE_REVISION_RE = /^[1-9][0-9]*$/;
const MAX_INT64_DIGITS = 19;
const MAX_INT64 = 9_223_372_036_854_775_807n;
const SUFFIX_ALPHABET = 'abcdefghijklmnopqrstuvwxyz0123456789';

function nonEmpty(value: unknown): string | null {
	if (typeof value !== 'string') return null;
	const trimmed = value.trim();
	return trimmed.length > 0 ? trimmed : null;
}

export function isValidRevision(value: unknown): value is string {
	if (typeof value !== 'string') return false;
	if (value.length === 0 || value.length > MAX_INT64_DIGITS) return false;
	if (!POSITIVE_REVISION_RE.test(value)) return false;
	return BigInt(value) <= MAX_INT64;
}

export function validateManualJobName(value: string): boolean {
	if (typeof value !== 'string') return false;
	if (value.length === 0 || value.length > JOB_NAME_MAX_LENGTH) return false;
	return MANUAL_JOB_NAME_RE.test(value);
}

function generateSuffix(length = 8): string {
	let out = '';
	if (typeof globalThis.crypto?.getRandomValues === 'function') {
		const bytes = new Uint8Array(length);
		globalThis.crypto.getRandomValues(bytes);
		for (let i = 0; i < length; i++) {
			out += SUFFIX_ALPHABET[bytes[i] % SUFFIX_ALPHABET.length];
		}
		return out;
	}
	for (let i = 0; i < length; i++) {
		out += SUFFIX_ALPHABET[Math.floor(Math.random() * SUFFIX_ALPHABET.length)];
	}
	return out;
}

export function suggestManualJobName(cronJobName: string, randomSuffix?: string): string {
	const rawSuffix = (randomSuffix ?? generateSuffix(8))
		.toLowerCase()
		.replace(/[^a-z0-9]/g, '');
	const suffix = (rawSuffix || generateSuffix(8)).slice(0, 16);
	const maxShortLen = Math.max(1, JOB_NAME_MAX_LENGTH - JOB_NAME_PREFIX.length - 1 - suffix.length);

	let short = (cronJobName || '')
		.toLowerCase()
		.replace(/[^a-z0-9-]+/g, '-')
		.replace(/-+/g, '-')
		.replace(/^-+|-+$/g, '');

	if (short.length > maxShortLen) {
		short = short.slice(0, maxShortLen).replace(/-+$/g, '');
	}
	if (!short) {
		short = 'job'.slice(0, maxShortLen);
	}
	return `${JOB_NAME_PREFIX}${short}-${suffix}`;
}

export function extractWorkloadIdentity(resource: RawResource | null | undefined): WorkloadTargetIdentity | null {
	const meta = resource?.metadata;
	if (!meta || meta.deletionTimestamp) return null;
	const namespace = nonEmpty(meta.namespace);
	const name = nonEmpty(meta.name);
	const uid = nonEmpty(meta.uid);
	const resourceVersion = nonEmpty(meta.resourceVersion);
	if (!namespace || namespace === '*' || namespace === '_cluster' || !name || !uid || !resourceVersion) {
		return null;
	}
	return { namespace, name, uid, resourceVersion };
}

export function buildRunJobIntent(
	source: RawResource | null | undefined,
	jobName: string
): WorkloadRunJobIntent | null {
	const identity = extractWorkloadIdentity(source);
	if (!identity || !validateManualJobName(jobName)) return null;
	return {
		action: 'runJob',
		namespace: identity.namespace,
		name: identity.name,
		uid: identity.uid,
		resourceVersion: identity.resourceVersion,
		jobName
	};
}

export function buildRollbackIntent(
	deployment: RawResource | null | undefined,
	replicaSet: WorkloadReplicaSetRef | null | undefined
): WorkloadRollbackIntent | null {
	const identity = extractWorkloadIdentity(deployment);
	if (!identity || !replicaSet) return null;
	const spec = deployment?.spec as Record<string, unknown> | undefined;
	if (spec && spec.paused !== undefined && spec.paused !== false) {
		return null;
	}
	const rsName = nonEmpty(replicaSet.name);
	const rsUid = nonEmpty(replicaSet.uid);
	const rsRv = nonEmpty(replicaSet.resourceVersion);
	const rsRev = replicaSet.revision;
	if (!rsName || !rsUid || !rsRv || !isValidRevision(rsRev)) {
		return null;
	}
	return {
		action: 'rollback',
		namespace: identity.namespace,
		name: identity.name,
		uid: identity.uid,
		resourceVersion: identity.resourceVersion,
		replicaSet: {
			name: rsName,
			uid: rsUid,
			resourceVersion: rsRv,
			revision: rsRev
		}
	};
}

export function workloadActionLabel(action: WorkloadActionKind, loc: AppLocale): string {
	return action === 'runJob'
		? tr(loc, 'Запустить Job сейчас', 'Run Job now')
		: tr(loc, 'Откатить к ревизии', 'Roll back to revision');
}

const endpoint = (clusterId: string) =>
	`/api/v1/clusters/${encodeURIComponent(clusterId)}/resource-actions/workload`;

export function previewWorkloadAction(
	clusterId: string,
	intent: WorkloadActionIntent,
	signal: AbortSignal
): Promise<WorkloadActionPreview> {
	return postAction<WorkloadActionPreview>(`${endpoint(clusterId)}/preview`, intent, signal);
}

export function commitWorkloadAction(
	clusterId: string,
	intent: WorkloadActionIntent,
	previewId: string,
	typedName: string,
	signal: AbortSignal
): Promise<{ accepted: boolean }> {
	return postAction<{ accepted: boolean }>(
		`${endpoint(clusterId)}/commit`,
		{ intent, previewId, confirmed: true, typedName },
		signal,
		false
	);
}
