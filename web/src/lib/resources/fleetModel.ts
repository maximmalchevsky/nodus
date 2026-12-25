import type { ClusterSummary } from '../api/types';
import type { FleetItem, FleetKind, FleetSnapshot, FleetSource } from '../api/fleet';
import { tr, type AppLocale } from '../i18n';

export const FLEET_CONCURRENCY = 3;
export const MAX_FLEET_MATCHES = 100;
export const FLEET_KINDS: readonly FleetKind[] = ['nodes', 'pods', 'deployments', 'services'];

export interface NodeSummary {
	source: FleetSource;
	total: number | null;
	ready: number | null;
	notReady: number | null;
	unknown: number | null;
}

export interface PodSummary {
	source: FleetSource;
	total: number | null;
	running: number | null;
	pending: number | null;
	failed: number | null;
	succeeded: number | null;
	other: number | null;
}

export interface DeploymentSummary {
	source: FleetSource;
	total: number | null;
	ready: number | null;
	degraded: number | null;
	zero: number | null;
}

export interface ServiceSummary {
	source: FleetSource;
	total: number | null;
}

export interface ClusterFleetSummary {
	nodes: NodeSummary;
	pods: PodSummary;
	deployments: DeploymentSummary;
	services: ServiceSummary;
	degradedKinds: FleetKind[];
}

export interface FleetSearchMatch {
	key: string;
	clusterId: string;
	clusterLabel: string;
	clusterDisambiguator: string;
	item: FleetItem;
	href: string;
}

export interface FleetSearchResult {
	matches: FleetSearchMatch[];
	totalMatches: number;
	truncated: boolean;
	totalIndexed: number;
}

export type FleetStatusTone = 'running' | 'warn' | 'error' | 'muted';

const DEPLOY_STATUS_RE = /^(\d+)\/(\d+)$/;

export function clusterDisplayLabel(cluster: ClusterSummary): string {
	return cluster.displayName || cluster.context || cluster.id;
}

export function clusterDisambiguatorMap(clusters: readonly ClusterSummary[]): Map<string, string> {
	const counts = new Map<string, number>();
	for (const cluster of clusters) {
		const key = clusterDisplayLabel(cluster).trim().toLowerCase();
		counts.set(key, (counts.get(key) ?? 0) + 1);
	}
	const result = new Map<string, string>();
	for (const cluster of clusters) {
		const label = clusterDisplayLabel(cluster);
		const dup = (counts.get(label.trim().toLowerCase()) ?? 0) > 1;
		if (!dup) {
			result.set(cluster.id, '');
		} else if (cluster.context && cluster.context !== label) {
			result.set(cluster.id, `${cluster.context} · ${cluster.id}`);
		} else {
			result.set(cluster.id, cluster.id);
		}
	}
	return result;
}

export function fleetItemHref(clusterId: string, item: FleetItem): string {
	const cSeg = encodeURIComponent(clusterId);
	const nSeg = encodeURIComponent(item.name);
	if (item.kind === 'nodes') {
		return `/c/${cSeg}/resources/nodes/_cluster/${nSeg}`;
	}
	return `/c/${cSeg}/resources/${encodeURIComponent(item.kind)}/${encodeURIComponent(item.namespace)}/${nSeg}`;
}

export function fleetKindLabel(kind: FleetKind, loc: AppLocale): string {
	switch (kind) {
		case 'nodes':
			return tr(loc, 'Узлы', 'Nodes');
		case 'pods':
			return 'Pods';
		case 'deployments':
			return 'Deployments';
		case 'services':
			return 'Services';
	}
}

export function fleetKindSingular(kind: FleetKind, loc: AppLocale): string {
	switch (kind) {
		case 'nodes':
			return tr(loc, 'Узел', 'Node');
		case 'pods':
			return 'Pod';
		case 'deployments':
			return 'Deployment';
		case 'services':
			return 'Service';
	}
}

export function fleetSourceLabel(source: FleetSource, loc: AppLocale): string {
	switch (source) {
		case 'forbidden':
			return tr(loc, 'Нет прав', 'Forbidden');
		case 'unavailable':
			return tr(loc, 'Недоступно', 'Unavailable');
		case 'limit':
			return tr(loc, 'Лимит', 'Limit');
		case 'ok':
			return tr(loc, 'ОК', 'OK');
	}
}

export function fleetSourceTone(source: FleetSource): FleetStatusTone {
	switch (source) {
		case 'forbidden':
			return 'warn';
		case 'limit':
			return 'warn';
		case 'unavailable':
			return 'error';
		case 'ok':
			return 'running';
	}
}

export function fleetItemStatusTone(item: FleetItem): FleetStatusTone {
	if (item.kind === 'nodes') {
		if (item.status === 'Ready') return 'running';
		if (item.status === 'NotReady') return 'error';
		return 'muted';
	}
	if (item.kind === 'pods') {
		if (item.status === 'Running') return 'running';
		if (item.status === 'Pending') return 'warn';
		if (item.status === 'Failed') return 'error';
		return 'muted';
	}
	if (item.kind === 'deployments') {
		const m = DEPLOY_STATUS_RE.exec(item.status.trim());
		if (!m) return 'muted';
		const avail = Number(m[1]);
		const desired = Number(m[2]);
		if (desired === 0) return 'muted';
		if (avail >= desired) return 'running';
		if (avail === 0) return 'error';
		return 'warn';
	}
	return 'muted';
}

export function summarizeClusterFleet(snapshot: FleetSnapshot): ClusterFleetSummary {
	const nodeItems: FleetItem[] = [];
	const podItems: FleetItem[] = [];
	const deployItems: FleetItem[] = [];
	const serviceItems: FleetItem[] = [];

	for (const item of snapshot.items) {
		if (item.kind === 'nodes') nodeItems.push(item);
		else if (item.kind === 'pods') podItems.push(item);
		else if (item.kind === 'deployments') deployItems.push(item);
		else if (item.kind === 'services') serviceItems.push(item);
	}

	const nodeSource = snapshot.sources.nodes;
	const nodes: NodeSummary =
		nodeSource === 'ok'
			? (() => {
					let ready = 0;
					let notReady = 0;
					let unknown = 0;
					for (const item of nodeItems) {
						if (item.status === 'Ready') ready += 1;
						else if (item.status === 'NotReady') notReady += 1;
						else unknown += 1;
					}
					return {
						source: nodeSource,
						total: nodeItems.length,
						ready,
						notReady,
						unknown
					};
				})()
			: {
					source: nodeSource,
					total: null,
					ready: null,
					notReady: null,
					unknown: null
				};

	const podSource = snapshot.sources.pods;
	const pods: PodSummary =
		podSource === 'ok'
			? (() => {
					let running = 0;
					let pending = 0;
					let failed = 0;
					let succeeded = 0;
					let other = 0;
					for (const item of podItems) {
						if (item.status === 'Running') running += 1;
						else if (item.status === 'Pending') pending += 1;
						else if (item.status === 'Failed') failed += 1;
						else if (item.status === 'Succeeded') succeeded += 1;
						else other += 1;
					}
					return {
						source: podSource,
						total: podItems.length,
						running,
						pending,
						failed,
						succeeded,
						other
					};
				})()
			: {
					source: podSource,
					total: null,
					running: null,
					pending: null,
					failed: null,
					succeeded: null,
					other: null
				};

	const deploySource = snapshot.sources.deployments;
	const deployments: DeploymentSummary =
		deploySource === 'ok'
			? (() => {
					let ready = 0;
					let degraded = 0;
					let zero = 0;
					for (const item of deployItems) {
						const m = DEPLOY_STATUS_RE.exec(item.status.trim());
						if (!m) {
							degraded += 1;
							continue;
						}
						const avail = Number(m[1]);
						const desired = Number(m[2]);
						if (desired === 0) zero += 1;
						else if (avail >= desired) ready += 1;
						else degraded += 1;
					}
					return {
						source: deploySource,
						total: deployItems.length,
						ready,
						degraded,
						zero
					};
				})()
			: {
					source: deploySource,
					total: null,
					ready: null,
					degraded: null,
					zero: null
				};

	const serviceSource = snapshot.sources.services;
	const services: ServiceSummary =
		serviceSource === 'ok'
			? {
					source: serviceSource,
					total: serviceItems.length
				}
			: {
					source: serviceSource,
					total: null
				};

	const degradedKinds = FLEET_KINDS.filter((kind) => snapshot.sources[kind] !== 'ok');

	return {
		nodes,
		pods,
		deployments,
		services,
		degradedKinds
	};
}

export function searchFleetItems(
	clusters: readonly ClusterSummary[],
	inventories: Record<string, FleetSnapshot>,
	query: string,
	kindFilter: 'all' | FleetKind,
	limit = MAX_FLEET_MATCHES
): FleetSearchResult {
	const safeLimit = Math.max(1, limit);
	const disambig = clusterDisambiguatorMap(clusters);
	const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);

	const matches: FleetSearchMatch[] = [];
	let totalMatches = 0;
	let totalIndexed = 0;

	for (const cluster of clusters) {
		const snapshot = inventories[cluster.id];
		if (!snapshot) continue;

		const label = clusterDisplayLabel(cluster);
		const extra = disambig.get(cluster.id) ?? '';

		for (const item of snapshot.items) {
			if (snapshot.sources[item.kind] !== 'ok') continue;
			totalIndexed += 1;

			if (kindFilter !== 'all' && item.kind !== kindFilter) continue;

			if (tokens.length > 0) {
				const haystack = [
					item.kind,
					item.namespace,
					item.name,
					item.status,
					label,
					cluster.context,
					cluster.id
				]
					.filter(Boolean)
					.join(' ')
					.toLowerCase();
				if (!tokens.every((tok) => haystack.includes(tok))) continue;
			}

			totalMatches += 1;
			if (matches.length < safeLimit) {
				matches.push({
					key: `${cluster.id}\0${item.kind}\0${item.namespace}\0${item.name}`,
					clusterId: cluster.id,
					clusterLabel: label,
					clusterDisambiguator: extra,
					item,
					href: fleetItemHref(cluster.id, item)
				});
			}
		}
	}

	return {
		matches,
		totalMatches,
		truncated: totalMatches > safeLimit,
		totalIndexed
	};
}

export async function runWithConcurrency<T>(
	items: readonly T[],
	limit: number,
	signal: AbortSignal,
	worker: (item: T, signal: AbortSignal) => Promise<void>
): Promise<void> {
	if (items.length === 0 || signal.aborted) return;
	const width = Math.max(1, Math.min(Math.floor(limit) || 1, items.length));
	let nextIndex = 0;

	async function runner(): Promise<void> {
		while (!signal.aborted) {
			const idx = nextIndex;
			if (idx >= items.length) return;
			nextIndex = idx + 1;
			await worker(items[idx], signal);
		}
	}

	const workers: Promise<void>[] = [];
	for (let i = 0; i < width; i += 1) {
		workers.push(runner());
	}
	await Promise.all(workers);
}

export function formatFleetTime(asOfMs: number, loc: AppLocale): string {
	if (!Number.isFinite(asOfMs) || asOfMs < 0) return '—';
	try {
		return new Date(asOfMs).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit',
			hour12: false
		});
	} catch {
		return '—';
	}
}
