import { ApiClientError, request } from './client';
import type { ReliabilitySource } from './resilience';

export interface MaintenanceSources {
	pods: ReliabilitySource;
	pdbs: ReliabilitySource;
	pvcs: ReliabilitySource;
	pvs: ReliabilitySource;
	replicasets: ReliabilitySource;
	deployments: ReliabilitySource;
	statefulsets: ReliabilitySource;
}

export interface MaintenancePdb {
	name: string;
	disruptionsAllowed: number | null;
}

export interface MaintenancePod {
	namespace: string;
	name: string;
	ownerKind: string;
	ownerName: string;
	replicas: number | null;
	pdbs: MaintenancePdb[];
	localVolumes: string[];
	storageUnknown: boolean;
}

export interface MaintenanceSnapshot {
	node: string;
	asOf: number;
	sources: MaintenanceSources;
	pods: MaintenancePod[];
}

export const MAINTENANCE_SOURCE_KEYS: readonly (keyof MaintenanceSources)[] = [
	'pods',
	'pdbs',
	'pvcs',
	'pvs',
	'replicasets',
	'deployments',
	'statefulsets'
];

const SOURCES: readonly ReliabilitySource[] = ['ok', 'forbidden', 'unavailable', 'limit'];

export function isValidNodeName(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	if (!value || value.length > 253) return false;
	return /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/i.test(value) && !value.includes('..');
}

function invalidMaintenance(msg = 'Invalid maintenance snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_MAINTENANCE', msg);
}

function isObj(v: unknown): v is Record<string, unknown> {
	return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function asStr(v: unknown, field: string): string {
	if (typeof v !== 'string') throw invalidMaintenance(`${field} must be a string`);
	return v;
}

function asSource(v: unknown, field: string): ReliabilitySource {
	if (typeof v !== 'string' || !SOURCES.includes(v as ReliabilitySource)) {
		throw invalidMaintenance(`invalid source status for ${field}`);
	}
	return v as ReliabilitySource;
}

function asNullableInt(v: unknown, field: string, nonNeg = false): number | null {
	if (v === null) return null;
	if (typeof v !== 'number' || !Number.isSafeInteger(v) || (nonNeg && v < 0)) {
		throw invalidMaintenance(`${field} must be an integer or null`);
	}
	return v;
}

export function validateMaintenanceSnapshot(
	raw: unknown,
	expectedNode: string
): MaintenanceSnapshot {
	if (!isObj(raw)) throw invalidMaintenance('snapshot must be an object');
	if (asStr(raw.node, 'node') !== expectedNode) throw invalidMaintenance('node mismatch');
	const asOf = raw.asOf;
	if (typeof asOf !== 'number' || !Number.isSafeInteger(asOf) || asOf < 0) {
		throw invalidMaintenance('asOf must be a non-negative safe integer');
	}
	if (!isObj(raw.sources)) throw invalidMaintenance('sources must be an object');
	const sources: MaintenanceSources = {
		pods: asSource(raw.sources.pods, 'pods'),
		pdbs: asSource(raw.sources.pdbs, 'pdbs'),
		pvcs: asSource(raw.sources.pvcs, 'pvcs'),
		pvs: asSource(raw.sources.pvs, 'pvs'),
		replicasets: asSource(raw.sources.replicasets, 'replicasets'),
		deployments: asSource(raw.sources.deployments, 'deployments'),
		statefulsets: asSource(raw.sources.statefulsets, 'statefulsets')
	};

	if (!Array.isArray(raw.pods)) throw invalidMaintenance('pods must be an array');
	const pods: MaintenancePod[] = raw.pods.map((entry) => {
		if (!isObj(entry)) throw invalidMaintenance('pod entry must be an object');
		const ns = asStr(entry.namespace, 'pod.namespace');
		const name = asStr(entry.name, 'pod.name');
		if (!ns.trim() || !name.trim()) throw invalidMaintenance('pod identity required');
		if (typeof entry.storageUnknown !== 'boolean') {
			throw invalidMaintenance('storageUnknown must be a boolean');
		}
		if (!Array.isArray(entry.pdbs)) throw invalidMaintenance('pod.pdbs must be an array');
		const pdbs: MaintenancePdb[] = entry.pdbs.map((p) => {
			if (!isObj(p)) throw invalidMaintenance('pdb must be an object');
			return {
				name: asStr(p.name, 'pdb.name'),
				disruptionsAllowed: asNullableInt(p.disruptionsAllowed, 'pdb.disruptionsAllowed')
			};
		});
		if (!Array.isArray(entry.localVolumes)) {
			throw invalidMaintenance('pod.localVolumes must be an array');
		}
		const localVolumes = entry.localVolumes.map((lv) => asStr(lv, 'localVolumes[]'));
		return {
			namespace: ns,
			name,
			ownerKind: asStr(entry.ownerKind, 'pod.ownerKind'),
			ownerName: asStr(entry.ownerName, 'pod.ownerName'),
			replicas: asNullableInt(entry.replicas, 'pod.replicas', true),
			pdbs,
			localVolumes,
			storageUnknown: entry.storageUnknown
		};
	});

	return { node: expectedNode, asOf, sources, pods };
}

export async function getMaintenance(
	clusterId: string,
	node: string,
	signal: AbortSignal
): Promise<MaintenanceSnapshot> {
	if (!clusterId.trim()) throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	const n = node.trim();
	if (!isValidNodeName(n)) throw new ApiClientError(400, 'INVALID_REQUEST', 'Invalid node name');
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/maintenance?${new URLSearchParams({ node: n })}`,
		{ signal }
	);
	return validateMaintenanceSnapshot(raw, n);
}
