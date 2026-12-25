import { ApiClientError } from '../api/client';
import type { RawResource, ResourceKind } from '../api/types';
import { tr, type AppLocale } from '../i18n';
import {
	computeYamlDiff,
	DEFAULT_MAX_DIFF_CHARS,
	type YamlDiffOptions,
	type YamlDiffResult
} from './yamlDiff';

export const ENV_COMPARE_SUPPORTED_KINDS: ReadonlySet<ResourceKind> = new Set<ResourceKind>([
	'deployments',
	'statefulsets',
	'daemonsets',
	'jobs',
	'cronjobs',
	'services',
	'ingresses',
	'networkpolicies',
	'configmaps',
	'persistentvolumeclaims'
]);

export const IGNORED_METADATA_FIELDS: readonly string[] = [
	'uid',
	'resourceVersion',
	'managedFields',
	'namespace',
	'creationTimestamp',
	'deletionTimestamp',
	'deletionGracePeriodSeconds',
	'generation',
	'selfLink'
];

export const LAST_APPLIED_ANNOTATION = 'kubectl.kubernetes.io/last-applied-configuration';
export const DEPLOYMENT_REVISION_ANNOTATION = 'deployment.kubernetes.io/revision';

export const IGNORED_ANNOTATIONS: ReadonlySet<string> = new Set<string>([
	LAST_APPLIED_ANNOTATION,
	DEPLOYMENT_REVISION_ANNOTATION
]);

export const IGNORED_RUNTIME_SUMMARY_LABELS: readonly string[] = [
	'status',
	'metadata.uid',
	'metadata.resourceVersion',
	'metadata.managedFields',
	'metadata.namespace',
	'metadata.creationTimestamp',
	'metadata.deletionTimestamp',
	'metadata.generation',
	'metadata.ownerReferences[].uid',
	`metadata.annotations[${LAST_APPLIED_ANNOTATION}]`,
	`metadata.annotations[${DEPLOYMENT_REVISION_ANNOTATION}]`
];

const IGNORED_METADATA_SET = new Set<string>(IGNORED_METADATA_FIELDS);

export const DEFAULT_COMPARE_MAX_CHARS = DEFAULT_MAX_DIFF_CHARS;
export const DEFAULT_MAX_RENDERED_COMPARE_LINES = 500;

export function isEnvCompareSupported(kind: ResourceKind): boolean {
	if (kind === 'secrets') return false;
	return ENV_COMPARE_SUPPORTED_KINDS.has(kind);
}

export function isAbortError(err: unknown): boolean {
	return (
		(err instanceof DOMException && err.name === 'AbortError') ||
		(err instanceof Error && err.name === 'AbortError')
	);
}

export function verifyExactResourceIdentity(
	item: unknown,
	expectedKind: string,
	expectedNamespace: string,
	expectedName: string
): { ok: true; resource: RawResource } | { ok: false; reason: 'secret' | 'mismatch' } {
	if (!item || typeof item !== 'object' || Array.isArray(item)) {
		return { ok: false, reason: 'mismatch' };
	}
	const rec = item as RawResource;
	const gotKind = typeof rec.kind === 'string' ? rec.kind : '';
	if (gotKind === 'Secret' || expectedKind === 'Secret') {
		return { ok: false, reason: 'secret' };
	}
	const meta = rec.metadata;
	if (!meta || typeof meta !== 'object' || Array.isArray(meta)) {
		return { ok: false, reason: 'mismatch' };
	}
	const gotName = typeof meta.name === 'string' ? meta.name : '';
	const gotNs = typeof meta.namespace === 'string' ? meta.namespace : '';
	if (gotKind !== expectedKind || gotName !== expectedName || gotNs !== expectedNamespace) {
		return { ok: false, reason: 'mismatch' };
	}
	return { ok: true, resource: rec };
}

function createDict(): Record<string, unknown> {
	return Object.create(null) as Record<string, unknown>;
}

function normalizeValue(val: unknown, seen: WeakSet<object>): unknown {
	if (val === undefined) return undefined;
	if (val === null || typeof val !== 'object') return val;
	if (seen.has(val as object)) return '[Circular]';
	seen.add(val as object);
	try {
		if (Array.isArray(val)) {
			return val.map((entry) => {
				const norm = normalizeValue(entry, seen);
				return norm === undefined ? null : norm;
			});
		}
		const obj = val as Record<string, unknown>;
		const out = createDict();
		for (const key of Object.keys(obj).sort()) {
			const norm = normalizeValue(obj[key], seen);
			if (norm !== undefined) {
				out[key] = norm;
			}
		}
		return out;
	} finally {
		seen.delete(val as object);
	}
}

function normalizeOwnerReferences(rawRefs: unknown, seen: WeakSet<object>): unknown {
	if (!Array.isArray(rawRefs)) return normalizeValue(rawRefs, seen);
	return rawRefs.map((entry) => {
		if (!entry || typeof entry !== 'object' || Array.isArray(entry)) {
			const norm = normalizeValue(entry, seen);
			return norm === undefined ? null : norm;
		}
		const refObj = entry as Record<string, unknown>;
		const out = createDict();
		for (const rk of Object.keys(refObj).sort()) {
			if (rk === 'uid') continue;
			const norm = normalizeValue(refObj[rk], seen);
			if (norm !== undefined) {
				out[rk] = norm;
			}
		}
		return out;
	});
}

/**
 * Produces a deterministic null-prototype clone of a Kubernetes resource with runtime noise stripped:
 * status, metadata.{uid, resourceVersion, managedFields, namespace, timestamps, generation, selfLink},
 * metadata.ownerReferences[].uid (preserving name, kind, controller, etc.),
 * and runtime annotations (kubectl last-applied-configuration, deployment.kubernetes.io/revision).
 * Never mutates the input object.
 */
export function normalizeResourceForCompare(resource: RawResource): Record<string, unknown> {
	const seen = new WeakSet<object>();
	const out = createDict();

	for (const key of Object.keys(resource).sort()) {
		if (key === 'status') continue;
		const rawVal = resource[key];
		if (rawVal === undefined) continue;

		if (key === 'metadata' && rawVal && typeof rawVal === 'object' && !Array.isArray(rawVal)) {
			const rawMeta = rawVal as Record<string, unknown>;
			const cleanMeta = createDict();
			for (const mk of Object.keys(rawMeta).sort()) {
				if (IGNORED_METADATA_SET.has(mk)) continue;
				const mv = rawMeta[mk];
				if (mv === undefined) continue;
				if (mk === 'ownerReferences') {
					const normRefs = normalizeOwnerReferences(mv, seen);
					if (normRefs !== undefined) {
						cleanMeta.ownerReferences = normRefs;
					}
					continue;
				}
				if (mk === 'annotations' && mv && typeof mv === 'object' && !Array.isArray(mv)) {
					const rawAnn = mv as Record<string, unknown>;
					const cleanAnn = createDict();
					for (const ak of Object.keys(rawAnn).sort()) {
						if (IGNORED_ANNOTATIONS.has(ak)) continue;
						const av = normalizeValue(rawAnn[ak], seen);
						if (av !== undefined) cleanAnn[ak] = av;
					}
					if (Object.keys(cleanAnn).length > 0) {
						cleanMeta.annotations = cleanAnn;
					}
					continue;
				}
				const norm = normalizeValue(mv, seen);
				if (norm !== undefined) {
					cleanMeta[mk] = norm;
				}
			}
			if (Object.keys(cleanMeta).length > 0) {
				out.metadata = cleanMeta;
			}
			continue;
		}

		const norm = normalizeValue(rawVal, seen);
		if (norm !== undefined) {
			out[key] = norm;
		}
	}

	return out;
}

const SAFE_KEY_RE = /^[A-Za-z0-9_.-]+$/;
const PLAIN_STRING_RE = /^[A-Za-z0-9_./:@+-]+$/;
const YAML_RESERVED_RE = /^(?:true|false|null|yes|no|on|off|~)$/i;
const NUMERIC_LIKE_RE = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/;

function formatYamlKey(key: string): string {
	return SAFE_KEY_RE.test(key) && !YAML_RESERVED_RE.test(key) ? key : JSON.stringify(key);
}

function formatYamlScalar(value: unknown): string {
	if (value === null || value === undefined) return 'null';
	if (typeof value === 'boolean') return value ? 'true' : 'false';
	if (typeof value === 'number') return Number.isFinite(value) ? String(value) : 'null';
	if (typeof value === 'string') {
		if (
			value.length === 0 ||
			value.includes('\n') ||
			value.includes('\r') ||
			YAML_RESERVED_RE.test(value) ||
			NUMERIC_LIKE_RE.test(value) ||
			!PLAIN_STRING_RE.test(value)
		) {
			return JSON.stringify(value);
		}
		return value;
	}
	return JSON.stringify(String(value));
}

class LimitExceededError {
	actual: number;
	constructor(actual: number) {
		this.actual = actual;
	}
}

/**
 * Formats a normalized JSON-like value into deterministic indented YAML text.
 * Stops early if output exceeds maxChars to avoid blocking the UI on huge resources.
 */
export function formatNormalizedResourceYaml(
	value: unknown,
	maxChars = DEFAULT_COMPARE_MAX_CHARS
): { ok: true; text: string } | { ok: false; limit: number; actual: number } {
	const limit = Math.max(0, Math.floor(maxChars));
	const parts: string[] = [];
	let length = 0;

	function push(chunk: string) {
		length += chunk.length;
		if (length > limit) {
			throw new LimitExceededError(length);
		}
		parts.push(chunk);
	}

	function writeNode(node: unknown, indent: number) {
		const pad = '  '.repeat(indent);
		if (node === null || typeof node !== 'object') {
			push(formatYamlScalar(node));
			return;
		}
		if (Array.isArray(node)) {
			if (node.length === 0) {
				push('[]');
				return;
			}
			for (let i = 0; i < node.length; i++) {
				if (i > 0) push('\n');
				const item = node[i];
				if (item !== null && typeof item === 'object' && !Array.isArray(item)) {
					const keys = Object.keys(item as Record<string, unknown>);
					if (keys.length === 0) {
						push(`${pad}- {}`);
					} else {
						push(`${pad}- `);
						writeMap(item as Record<string, unknown>, indent + 1, true);
					}
				} else if (Array.isArray(item) && item.length > 0) {
					push(`${pad}-\n`);
					writeNode(item, indent + 1);
				} else {
					push(`${pad}- `);
					writeNode(item, indent + 1);
				}
			}
			return;
		}
		const obj = node as Record<string, unknown>;
		const keys = Object.keys(obj);
		if (keys.length === 0) {
			push('{}');
			return;
		}
		writeMap(obj, indent, false);
	}

	function writeMap(obj: Record<string, unknown>, indent: number, firstInline: boolean) {
		const pad = '  '.repeat(indent);
		const keys = Object.keys(obj);
		for (let i = 0; i < keys.length; i++) {
			const k = keys[i];
			const v = obj[k];
			if (i > 0) push('\n');
			push(`${i === 0 && firstInline ? '' : pad}${formatYamlKey(k)}:`);
			if (v !== null && typeof v === 'object') {
				const emptyArr = Array.isArray(v) && v.length === 0;
				const emptyObj = !Array.isArray(v) && Object.keys(v as Record<string, unknown>).length === 0;
				if (emptyArr) {
					push(' []');
				} else if (emptyObj) {
					push(' {}');
				} else {
					push('\n');
					writeNode(v, indent + 1);
				}
			} else {
				push(' ');
				writeNode(v, indent + 1);
			}
		}
	}

	try {
		writeNode(value, 0);
		return { ok: true, text: parts.join('') };
	} catch (err) {
		if (err instanceof LimitExceededError) {
			return { ok: false, limit, actual: err.actual };
		}
		throw err;
	}
}

export interface EnvironmentConfigDiff {
	diff: YamlDiffResult;
	ignoredFields: readonly string[];
}

export function computeEnvironmentConfigDiff(
	leftResource: RawResource,
	rightResource: RawResource,
	options: YamlDiffOptions = {}
): EnvironmentConfigDiff {
	const maxChars = Math.max(0, Math.floor(options.maxChars ?? DEFAULT_COMPARE_MAX_CHARS));
	const leftNorm = normalizeResourceForCompare(leftResource);
	const rightNorm = normalizeResourceForCompare(rightResource);

	const leftFmt = formatNormalizedResourceYaml(leftNorm, maxChars);
	if (!leftFmt.ok) {
		return {
			ignoredFields: IGNORED_RUNTIME_SUMMARY_LABELS,
			diff: {
				status: 'too-large',
				reason: 'char-limit',
				limit: leftFmt.limit,
				actual: leftFmt.actual,
				leftLineCount: null,
				rightLineCount: null,
				hunks: [],
				addedCount: 0,
				removedCount: 0,
				contextCount: 0
			}
		};
	}

	const rightFmt = formatNormalizedResourceYaml(rightNorm, maxChars);
	if (!rightFmt.ok) {
		return {
			ignoredFields: IGNORED_RUNTIME_SUMMARY_LABELS,
			diff: {
				status: 'too-large',
				reason: 'char-limit',
				limit: rightFmt.limit,
				actual: rightFmt.actual,
				leftLineCount: null,
				rightLineCount: null,
				hunks: [],
				addedCount: 0,
				removedCount: 0,
				contextCount: 0
			}
		};
	}

	return {
		ignoredFields: IGNORED_RUNTIME_SUMMARY_LABELS,
		diff: computeYamlDiff(leftFmt.text, rightFmt.text, { ...options, maxChars })
	};
}

/**
 * Formats live GET errors safely without echoing raw server responses or resource payloads.
 */
export function formatCompareSideError(
	err: unknown,
	sideLabel: string,
	expectedKind: string,
	expectedNamespace: string,
	expectedName: string,
	loc: AppLocale
): string {
	const target = `${expectedKind} ${expectedNamespace}/${expectedName}`;
	if (err instanceof ApiClientError) {
		if (err.status === 404) {
			return tr(
				loc,
				`${sideLabel}: объект ${target} не найден (404).`,
				`${sideLabel}: ${target} was not found (404).`
			);
		}
		if (err.status === 403) {
			return tr(
				loc,
				`${sideLabel}: недостаточно прав для чтения ${target} (403).`,
				`${sideLabel}: forbidden to read ${target} (403).`
			);
		}
		if (err.status === 401) {
			return tr(
				loc,
				`${sideLabel}: требуется авторизация для чтения ${target} (401).`,
				`${sideLabel}: authentication required to read ${target} (401).`
			);
		}
		if (err.status === 429) {
			return tr(
				loc,
				`${sideLabel}: превышен лимит запросов (429).`,
				`${sideLabel}: request rate limit exceeded (429).`
			);
		}
		return tr(
			loc,
			`${sideLabel}: не удалось загрузить ${target} (HTTP ${err.status}).`,
			`${sideLabel}: failed to load ${target} (HTTP ${err.status}).`
		);
	}
	return tr(
		loc,
		`${sideLabel}: не удалось загрузить ${target}.`,
		`${sideLabel}: failed to load ${target}.`
	);
}
