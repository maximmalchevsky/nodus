import type {
	CapacityNamespaceRow,
	CapacityNodeRow,
	CapacitySnapshot
} from '../api/capacity';
import { formatCpu, formatMemory, formatPercent } from '../api/telemetry';

export type CapacityMetric = 'cpu' | 'memory';
export type CapacityNodeFilter = 'all' | 'eligible' | 'attention';
export type CapacityNodeSortKey =
	| 'name'
	| 'pods'
	| 'allocatable'
	| 'requests'
	| 'headroom'
	| 'requestPct'
	| 'limits'
	| 'usage'
	| 'usagePct';
export type CapacityNamespaceSortKey =
	| 'name'
	| 'pods'
	| 'requests'
	| 'limits'
	| 'missingRequests'
	| 'missingLimits';
export type SortDir = 'asc' | 'desc';

export interface CapacitySummary {
	totalNodes: number;
	eligibleNodes: number;
	notReadyNodes: number;
	cordonedNodes: number;
	assignedPods: number;
	eligiblePods: number;
	eligibleAllocatable?: number;
	eligibleAllocatableMissing: number;
	eligibleRequests?: number;
	eligibleLimits?: number;
	eligibleMissingRequests: number;
	eligibleMissingLimits: number;
	eligibleHeadroom?: number;
	eligibleRequestPercent?: number;
	eligibleUsage?: number;
	eligibleUsageReporting: number;
	eligibleUsagePercent?: number;
	totalUsageReporting: number;
	otherMetricUsageReporting: number;
	unassignedPods: number;
	unassignedRequests: number;
	unassignedLimits: number;
	unassignedMissingRequests: number;
	unassignedMissingLimits: number;
}

const FLOAT_ZERO_EPS = 1e-9;

function snapZero(value: number): number {
	return Math.abs(value) < FLOAT_ZERO_EPS ? 0 : value;
}

export function isEligibleNode(node: CapacityNodeRow): boolean {
	return node.ready && !node.unschedulable;
}

export function rowHeadroom(node: CapacityNodeRow, metric: CapacityMetric): number | undefined {
	const b = node[metric];
	return b.allocatable !== undefined ? snapZero(b.allocatable - b.requests) : undefined;
}

export function rowRequestPercent(node: CapacityNodeRow, metric: CapacityMetric): number | undefined {
	const b = node[metric];
	return b.allocatable !== undefined && b.allocatable > 0
		? (b.requests / b.allocatable) * 100
		: undefined;
}

export function rowUsagePercent(node: CapacityNodeRow, metric: CapacityMetric): number | undefined {
	const b = node[metric];
	return b.usage !== undefined && b.allocatable !== undefined && b.allocatable > 0
		? (b.usage / b.allocatable) * 100
		: undefined;
}

export function computeCapacitySummary(
	snapshot: CapacitySnapshot,
	metric: CapacityMetric
): CapacitySummary {
	let eligibleNodes = 0;
	let notReadyNodes = 0;
	let cordonedNodes = 0;
	let assignedPods = 0;
	let eligiblePods = 0;
	let eligibleAllocSum = 0;
	let eligibleAllocMissing = 0;
	let eligibleRequests = 0;
	let eligibleLimits = 0;
	let eligibleMissingRequests = 0;
	let eligibleMissingLimits = 0;
	let eligibleUsageSum = 0;
	let eligibleUsageReporting = 0;
	let totalUsageReporting = 0;
	let otherMetricUsageReporting = 0;
	const otherMetric: CapacityMetric = metric === 'cpu' ? 'memory' : 'cpu';

	for (const node of snapshot.nodes) {
		assignedPods += node.pods;
		if (!node.ready) notReadyNodes++;
		if (node.unschedulable) cordonedNodes++;
		if (node[metric].usage !== undefined) totalUsageReporting++;
		if (node[otherMetric].usage !== undefined) otherMetricUsageReporting++;
		if (!isEligibleNode(node)) continue;

		eligibleNodes++;
		eligiblePods += node.pods;
		const b = node[metric];
		eligibleRequests += b.requests;
		eligibleLimits += b.limits;
		eligibleMissingRequests += b.missingRequests;
		eligibleMissingLimits += b.missingLimits;
		if (b.allocatable !== undefined) {
			eligibleAllocSum += b.allocatable;
		} else {
			eligibleAllocMissing++;
		}
		if (b.usage !== undefined) {
			eligibleUsageSum += b.usage;
			eligibleUsageReporting++;
		}
	}

	const eligibleAllocatable =
		eligibleNodes > 0 && eligibleAllocMissing === 0 ? snapZero(eligibleAllocSum) : undefined;
	const eligibleRequestsOut = eligibleNodes > 0 ? snapZero(eligibleRequests) : undefined;
	const eligibleLimitsOut = eligibleNodes > 0 ? snapZero(eligibleLimits) : undefined;
	const eligibleHeadroom =
		eligibleAllocatable !== undefined && eligibleRequestsOut !== undefined
			? snapZero(eligibleAllocatable - eligibleRequestsOut)
			: undefined;
	const eligibleRequestPercent =
		eligibleAllocatable !== undefined && eligibleRequestsOut !== undefined && eligibleAllocatable > 0
			? (eligibleRequestsOut / eligibleAllocatable) * 100
			: undefined;
	const eligibleUsage =
		eligibleNodes > 0 && eligibleUsageReporting === eligibleNodes ? snapZero(eligibleUsageSum) : undefined;
	const eligibleUsagePercent =
		eligibleUsage !== undefined && eligibleAllocatable !== undefined && eligibleAllocatable > 0
			? (eligibleUsage / eligibleAllocatable) * 100
			: undefined;

	const un = snapshot.unassigned;
	return {
		totalNodes: snapshot.nodes.length,
		eligibleNodes,
		notReadyNodes,
		cordonedNodes,
		assignedPods,
		eligiblePods,
		eligibleAllocatable,
		eligibleAllocatableMissing: eligibleAllocMissing,
		eligibleRequests: eligibleRequestsOut,
		eligibleLimits: eligibleLimitsOut,
		eligibleMissingRequests,
		eligibleMissingLimits,
		eligibleHeadroom,
		eligibleRequestPercent,
		eligibleUsage,
		eligibleUsageReporting,
		eligibleUsagePercent,
		totalUsageReporting,
		otherMetricUsageReporting,
		unassignedPods: un.pods,
		unassignedRequests: snapZero(un[metric].requests),
		unassignedLimits: snapZero(un[metric].limits),
		unassignedMissingRequests: un[metric].missingRequests,
		unassignedMissingLimits: un[metric].missingLimits
	};
}

export function formatCapacityValue(value: number | undefined, metric: CapacityMetric): string {
	if (value === undefined) return '—';
	return metric === 'cpu' ? formatCpu({ value: snapZero(value) }) : formatMemory({ value: snapZero(value) });
}

export function formatSignedCapacity(value: number | undefined, metric: CapacityMetric): string {
	if (value === undefined) return '—';
	const snapped = snapZero(value);
	if (snapped === 0) return formatCapacityValue(0, metric);
	const sign = snapped > 0 ? '+' : '−';
	return `${sign}${formatCapacityValue(Math.abs(snapped), metric)}`;
}

export function formatPercentUnclamped(value: number | undefined): string {
	return value === undefined ? '—' : formatPercent(value);
}

function compareOptionalNumber(
	a: number | undefined,
	b: number | undefined,
	dir: SortDir,
	nameA: string,
	nameB: string
): number {
	const aMiss = a === undefined;
	const bMiss = b === undefined;
	if (aMiss && bMiss) return nameA.localeCompare(nameB);
	if (aMiss) return 1;
	if (bMiss) return -1;
	if (a === b) return nameA.localeCompare(nameB);
	return dir === 'asc' ? a - b : b - a;
}

export function filterAndSortNodes(
	nodes: readonly CapacityNodeRow[],
	metric: CapacityMetric,
	query: string,
	filter: CapacityNodeFilter,
	sortKey: CapacityNodeSortKey,
	sortDir: SortDir
): CapacityNodeRow[] {
	const q = query.trim().toLowerCase();
	const filtered = nodes.filter((node) => {
		if (q && !node.name.toLowerCase().includes(q)) return false;
		if (filter === 'eligible') return isEligibleNode(node);
		if (filter === 'attention') {
			const h = rowHeadroom(node, metric);
			const b = node[metric];
			return (
				!node.ready ||
				node.unschedulable ||
				(h !== undefined && h < 0) ||
				b.missingRequests > 0 ||
				b.missingLimits > 0
			);
		}
		return true;
	});

	return filtered.slice().sort((a, b) => {
		if (sortKey === 'name') {
			const cmp = a.name.localeCompare(b.name);
			return sortDir === 'asc' ? cmp : -cmp;
		}
		if (sortKey === 'pods') {
			return compareOptionalNumber(a.pods, b.pods, sortDir, a.name, b.name);
		}
		const val = (n: CapacityNodeRow): number | undefined => {
			switch (sortKey) {
				case 'allocatable':
					return n[metric].allocatable;
				case 'requests':
					return n[metric].requests;
				case 'headroom':
					return rowHeadroom(n, metric);
				case 'requestPct':
					return rowRequestPercent(n, metric);
				case 'limits':
					return n[metric].limits;
				case 'usage':
					return n[metric].usage;
				case 'usagePct':
					return rowUsagePercent(n, metric);
			}
		};
		return compareOptionalNumber(val(a), val(b), sortDir, a.name, b.name);
	});
}

export function filterAndSortNamespaces(
	namespaces: readonly CapacityNamespaceRow[],
	metric: CapacityMetric,
	query: string,
	sortKey: CapacityNamespaceSortKey,
	sortDir: SortDir
): CapacityNamespaceRow[] {
	const q = query.trim().toLowerCase();
	const filtered = namespaces.filter((ns) => !q || ns.name.toLowerCase().includes(q));
	return filtered.slice().sort((a, b) => {
		if (sortKey === 'name') {
			const cmp = a.name.localeCompare(b.name);
			return sortDir === 'asc' ? cmp : -cmp;
		}
		const val = (n: CapacityNamespaceRow): number => {
			switch (sortKey) {
				case 'pods':
					return n.pods;
				case 'requests':
					return n[metric].requests;
				case 'limits':
					return n[metric].limits;
				case 'missingRequests':
					return n[metric].missingRequests;
				case 'missingLimits':
					return n[metric].missingLimits;
			}
		};
		return compareOptionalNumber(val(a), val(b), sortDir, a.name, b.name);
	});
}
