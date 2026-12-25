import { ApiClientError, request } from './client';
import { isValidReliabilityNamespace, type ReliabilitySource } from './resilience';

export type PolicyTraceStatus = 'unisolated' | 'matched' | 'no-match' | 'unknown';

export interface PolicyTraceSources {
	pods: ReliabilitySource;
	namespaces: ReliabilitySource;
	policies: ReliabilitySource;
}

export interface PolicyTracePolicy {
	name: string;
	matchedRules: number[];
	unknownRules: number[];
}

export interface PolicyTraceDirection {
	status: PolicyTraceStatus;
	policies: PolicyTracePolicy[];
}

export interface PolicyTraceSnapshot {
	asOf: number;
	fromNamespace: string;
	fromPod: string;
	toNamespace: string;
	toPod: string;
	port: number;
	sources: PolicyTraceSources;
	ingress: PolicyTraceDirection;
	egress: PolicyTraceDirection;
}

export const POLICY_TRACE_SOURCE_KEYS: readonly (keyof PolicyTraceSources)[] = [
	'pods',
	'namespaces',
	'policies'
];

const SOURCES: readonly ReliabilitySource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const STATUSES: readonly PolicyTraceStatus[] = ['unisolated', 'matched', 'no-match', 'unknown'];

export function isValidTracePort(raw: number | string | null | undefined): number | null {
	const text = typeof raw === 'number' ? String(raw) : (raw ?? '').trim();
	if (!/^\d+$/.test(text)) return null;
	const value = Number(text);
	if (!Number.isInteger(value) || value < 1 || value > 65535) return null;
	return value;
}

export function isValidTracePodName(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	return value.length >= 1 && value.length <= 253 && /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/i.test(value);
}

function invalidPolicyTrace(msg = 'Invalid policy trace response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_POLICY_TRACE', msg);
}

function isObj(v: unknown): v is Record<string, unknown> {
	return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function asStr(v: unknown, field: string): string {
	if (typeof v !== 'string') throw invalidPolicyTrace(`${field} must be a string`);
	return v;
}

function asSource(v: unknown, field: string): ReliabilitySource {
	if (typeof v !== 'string' || !SOURCES.includes(v as ReliabilitySource)) {
		throw invalidPolicyTrace(`invalid source status for ${field}`);
	}
	return v as ReliabilitySource;
}

function asRuleIndices(v: unknown, field: string): number[] {
	if (!Array.isArray(v)) throw invalidPolicyTrace(`${field} must be an array`);
	return v.map((n) => {
		if (typeof n !== 'number' || !Number.isSafeInteger(n) || n < 1) {
			throw invalidPolicyTrace(`${field} entries must be 1-based integers`);
		}
		return n;
	});
}

function asDirection(v: unknown, field: string): PolicyTraceDirection {
	if (!isObj(v)) throw invalidPolicyTrace(`${field} must be an object`);
	const status = asStr(v.status, `${field}.status`);
	if (!STATUSES.includes(status as PolicyTraceStatus)) {
		throw invalidPolicyTrace(`invalid ${field}.status`);
	}
	if (!Array.isArray(v.policies)) throw invalidPolicyTrace(`${field}.policies must be an array`);
	const policies: PolicyTracePolicy[] = v.policies.map((p) => {
		if (!isObj(p)) throw invalidPolicyTrace(`${field}.policy must be an object`);
		const name = asStr(p.name, `${field}.policy.name`);
		if (!name.trim()) throw invalidPolicyTrace(`${field}.policy.name must be non-empty`);
		return {
			name,
			matchedRules: asRuleIndices(p.matchedRules, `${field}.policy.matchedRules`),
			unknownRules: asRuleIndices(p.unknownRules, `${field}.policy.unknownRules`)
		};
	});
	return { status: status as PolicyTraceStatus, policies };
}

export interface PolicyTraceQuery {
	fromNamespace: string;
	fromPod: string;
	toNamespace: string;
	toPod: string;
	port: number;
}

export function validatePolicyTraceSnapshot(
	raw: unknown,
	expected: PolicyTraceQuery
): PolicyTraceSnapshot {
	if (!isObj(raw)) throw invalidPolicyTrace('snapshot must be an object');
	const asOf = raw.asOf;
	if (typeof asOf !== 'number' || !Number.isSafeInteger(asOf) || asOf < 0) {
		throw invalidPolicyTrace('invalid asOf');
	}
	if (
		asStr(raw.fromNamespace, 'fromNamespace') !== expected.fromNamespace ||
		asStr(raw.fromPod, 'fromPod') !== expected.fromPod ||
		asStr(raw.toNamespace, 'toNamespace') !== expected.toNamespace ||
		asStr(raw.toPod, 'toPod') !== expected.toPod ||
		raw.port !== expected.port
	) {
		throw invalidPolicyTrace('policy trace parameters mismatch');
	}
	if (!isObj(raw.sources)) throw invalidPolicyTrace('sources must be an object');
	const sources: PolicyTraceSources = {
		pods: asSource(raw.sources.pods, 'pods'),
		namespaces: asSource(raw.sources.namespaces, 'namespaces'),
		policies: asSource(raw.sources.policies, 'policies')
	};
	return {
		asOf,
		fromNamespace: expected.fromNamespace,
		fromPod: expected.fromPod,
		toNamespace: expected.toNamespace,
		toPod: expected.toPod,
		port: expected.port,
		sources,
		ingress: asDirection(raw.ingress, 'ingress'),
		egress: asDirection(raw.egress, 'egress')
	};
}

export async function getPolicyTrace(
	clusterId: string,
	query: PolicyTraceQuery,
	signal: AbortSignal
): Promise<PolicyTraceSnapshot> {
	if (!clusterId.trim()) throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	if (
		!isValidReliabilityNamespace(query.fromNamespace) ||
		!isValidReliabilityNamespace(query.toNamespace) ||
		!isValidTracePodName(query.fromPod) ||
		!isValidTracePodName(query.toPod) ||
		isValidTracePort(query.port) === null
	) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Invalid policy trace parameters');
	}
	const params = new URLSearchParams({
		fromNamespace: query.fromNamespace.trim(),
		fromPod: query.fromPod.trim(),
		toNamespace: query.toNamespace.trim(),
		toPod: query.toPod.trim(),
		port: String(query.port)
	});
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/policy-trace?${params.toString()}`,
		{ signal }
	);
	return validatePolicyTraceSnapshot(raw, {
		fromNamespace: query.fromNamespace.trim(),
		fromPod: query.fromPod.trim(),
		toNamespace: query.toNamespace.trim(),
		toPod: query.toPod.trim(),
		port: query.port
	});
}
