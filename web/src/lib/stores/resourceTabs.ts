import { derived, get, writable } from 'svelte/store';
import type { ResourceKind } from '../api/types';
import { activeClusterId } from './activeCluster';
import { isValidResourceKind } from '../resources/schemaRegistry';

export type InspectorTabName = 'overview' | 'events' | 'timeline' | 'yaml' | 'rollout' | 'logs';

export interface ResourceTab {
	id: string;
	clusterId: string;
	resourceKind: ResourceKind;
	namespace: string;
	name: string;
	tab: InspectorTabName;
	container?: string;
	logMode?: 'current' | 'previous';
	// Ephemeral per-tab list filter scope (in-memory only, never persisted to localStorage)
	filterNs?: string;
	pinned: boolean;
}

export interface ResourceTabOpenInput {
	resourceKind: ResourceKind;
	namespace?: string;
	name: string;
	tab?: InspectorTabName;
	container?: string;
	logMode?: 'current' | 'previous';
	filterNs?: string;
}

interface ClusterTabBucket {
	tabs: ResourceTab[];
	activeTabId: string | null;
}

const STORAGE_PINNED_TABS = 'nodus_resource_tabs_v1';
const MAX_PINNED_TABS_PER_CLUSTER = 12;
const VALID_TABS = new Set<InspectorTabName>(['overview', 'events', 'timeline', 'yaml', 'rollout', 'logs']);

function canUseStorage(): boolean {
	return (
		typeof window !== 'undefined' &&
		typeof localStorage !== 'undefined' &&
		typeof localStorage.getItem === 'function' &&
		typeof localStorage.setItem === 'function'
	);
}

export function makeResourceTabId(
	resourceKind: ResourceKind,
	namespace: string | undefined,
	name: string
): string {
	return `${resourceKind}:${namespace || '_cluster'}:${name}`;
}

export function normalizeInspectorTab(
	resourceKind: ResourceKind,
	tab?: string | null
): InspectorTabName {
	if (!tab || !VALID_TABS.has(tab as InspectorTabName)) return 'overview';
	if (tab === 'logs' && resourceKind !== 'pods' && resourceKind !== 'deployments') return 'overview';
	if (tab === 'rollout' && resourceKind !== 'deployments') return 'overview';
	if (tab === 'timeline' && resourceKind !== 'pods' && resourceKind !== 'deployments' && resourceKind !== 'statefulsets') return 'overview';
	return tab as InspectorTabName;
}

export function resourceTabHref(tab: ResourceTab, filterNs?: string | null): string {
	const base = `/c/${encodeURIComponent(tab.clusterId)}/resources/${encodeURIComponent(tab.resourceKind)}/${encodeURIComponent(tab.namespace || '_cluster')}/${encodeURIComponent(tab.name)}`;
	const params = new URLSearchParams();
	const effectiveNs = filterNs !== undefined ? filterNs : tab.filterNs;
	if (effectiveNs && effectiveNs !== '*' && effectiveNs !== '_cluster') {
		params.set('ns', effectiveNs);
	}
	if (tab.tab && tab.tab !== 'overview') {
		params.set('tab', tab.tab);
	}
	if (tab.tab === 'logs' && tab.container) {
		params.set('container', tab.container);
	}
	if (tab.tab === 'logs' && tab.logMode === 'previous') {
		params.set('logMode', 'previous');
	}
	const qs = params.toString();
	return qs ? `${base}?${qs}` : base;
}

function sanitizePersistedTab(raw: unknown, clusterId: string): ResourceTab | null {
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
	const rec = raw as Record<string, unknown>;
	if (
		rec.clusterId !== clusterId ||
		rec.pinned !== true ||
		typeof rec.resourceKind !== 'string' ||
		!isValidResourceKind(rec.resourceKind) ||
		typeof rec.name !== 'string' ||
		rec.name.length === 0 ||
		rec.name.length > 256 ||
		typeof rec.namespace !== 'string' ||
		rec.namespace.length === 0 ||
		rec.namespace.length > 256
	) {
		return null;
	}
	const kind = rec.resourceKind as ResourceKind;
	const tab = normalizeInspectorTab(kind, typeof rec.tab === 'string' ? rec.tab : undefined);
	const container =
		typeof rec.container === 'string' && rec.container.length > 0 && rec.container.length <= 128
			? rec.container
			: undefined;
	const logMode = rec.logMode === 'previous' ? 'previous' : undefined;
	// Never persist live stream mode/actions/secrets/queries/YAML across reloads
	return {
		id: makeResourceTabId(kind, rec.namespace, rec.name),
		clusterId,
		resourceKind: kind,
		namespace: rec.namespace,
		name: rec.name,
		tab: tab === 'logs' ? 'overview' : tab,
		container: undefined,
		logMode: undefined,
		pinned: true
	};
}

function readAllPinnedTabs(): Record<string, ClusterTabBucket> {
	if (!canUseStorage()) return {};
	try {
		const raw = localStorage.getItem(STORAGE_PINNED_TABS);
		if (!raw) return {};
		const parsed = JSON.parse(raw) as Record<string, unknown>;
		if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
		const out: Record<string, ClusterTabBucket> = {};
		for (const [clusterId, val] of Object.entries(parsed)) {
			if (!clusterId || !val || typeof val !== 'object' || Array.isArray(val)) continue;
			const rawList = Array.isArray((val as Record<string, unknown>).tabs)
				? ((val as Record<string, unknown>).tabs as unknown[])
				: [];
			const seen = new Set<string>();
			const tabs: ResourceTab[] = [];
			for (const entry of rawList) {
				const clean = sanitizePersistedTab(entry, clusterId);
				if (clean && !seen.has(clean.id)) {
					seen.add(clean.id);
					tabs.push(clean);
				}
				if (tabs.length >= MAX_PINNED_TABS_PER_CLUSTER) break;
			}
			if (tabs.length > 0) {
				out[clusterId] = { tabs, activeTabId: null };
			}
		}
		return out;
	} catch {
		return {};
	}
}

function writeAllPinnedTabs(state: Record<string, ClusterTabBucket>): void {
	if (!canUseStorage()) return;
	try {
		const serialized: Record<string, { tabs: ResourceTab[] }> = {};
		for (const [clusterId, bucket] of Object.entries(state)) {
			const pinned = bucket.tabs
				.filter((t) => t.pinned)
				.slice(0, MAX_PINNED_TABS_PER_CLUSTER)
				.map((t) => ({
					id: t.id,
					clusterId: t.clusterId,
					resourceKind: t.resourceKind,
					namespace: t.namespace,
					name: t.name,
					tab: t.tab === 'logs' ? ('overview' as InspectorTabName) : t.tab,
					pinned: true
				}));
			if (pinned.length > 0) {
				serialized[clusterId] = { tabs: pinned };
			}
		}
		localStorage.setItem(STORAGE_PINNED_TABS, JSON.stringify(serialized));
	} catch {
		// Ignore quota or storage restriction
	}
}

export const resourceTabsBuckets = writable<Record<string, ClusterTabBucket>>(readAllPinnedTabs());

export const activeClusterResourceTabs = derived(
	[resourceTabsBuckets, activeClusterId],
	([$buckets, $clusterId]): ClusterTabBucket => {
		if (!$clusterId) return { tabs: [], activeTabId: null };
		return $buckets[$clusterId] || { tabs: [], activeTabId: null };
	}
);

function buildTab(clusterId: string, input: ResourceTabOpenInput, pinned: boolean): ResourceTab {
	const ns = input.namespace || '_cluster';
	const tab = normalizeInspectorTab(input.resourceKind, input.tab);
	return {
		id: makeResourceTabId(input.resourceKind, ns, input.name),
		clusterId,
		resourceKind: input.resourceKind,
		namespace: ns,
		name: input.name,
		tab,
		container: tab === 'logs' ? input.container : undefined,
		logMode: tab === 'logs' ? input.logMode : undefined,
		filterNs: input.filterNs,
		pinned
	};
}

function trimPinnedOverflow(
	pinnedList: ResourceTab[],
	activeId: string | null,
	protectedId: string
): ResourceTab[] {
	const list = [...pinnedList];
	while (list.length > MAX_PINNED_TABS_PER_CLUSTER) {
		const evictIdx = list.findIndex((t) => t.id !== activeId && t.id !== protectedId);
		if (evictIdx >= 0) {
			list.splice(evictIdx, 1);
		} else {
			list.shift();
		}
	}
	return list;
}

function ensureValidActiveTabId(tabs: ResourceTab[], activeId: string | null): string | null {
	if (!activeId) return null;
	if (tabs.some((t) => t.id === activeId)) return activeId;
	return tabs[0]?.id ?? null;
}

function upsertTab(clusterId: string, input: ResourceTabOpenInput, pin: boolean): ResourceTab {
	const targetId = makeResourceTabId(input.resourceKind, input.namespace || '_cluster', input.name);
	let resultTab = buildTab(clusterId, input, pin);

	resourceTabsBuckets.update((all) => {
		const current = all[clusterId] || { tabs: [], activeTabId: null };
		const existingIdx = current.tabs.findIndex((t) => t.id === targetId);
		let nextTabs: ResourceTab[];

		if (existingIdx >= 0) {
			const prev = current.tabs[existingIdx];
			resultTab = {
				...buildTab(clusterId, input, prev.pinned || pin),
				tab: input.tab !== undefined ? normalizeInspectorTab(input.resourceKind, input.tab) : prev.tab,
				container: input.container !== undefined ? input.container : prev.container,
				logMode: input.logMode !== undefined ? input.logMode : prev.logMode,
				filterNs: input.filterNs !== undefined ? input.filterNs : prev.filterNs
			};
			nextTabs = [...current.tabs];
			nextTabs[existingIdx] = resultTab;
		} else if (pin) {
			resultTab = buildTab(clusterId, input, true);
			const pinnedTabs = trimPinnedOverflow(
				[...current.tabs.filter((t) => t.pinned), resultTab],
				resultTab.id,
				resultTab.id
			);
			const previewTabs = current.tabs.filter((t) => !t.pinned);
			nextTabs = [...pinnedTabs, ...previewTabs];
		} else {
			resultTab = buildTab(clusterId, input, false);
			const pinnedTabs = current.tabs.filter((t) => t.pinned);
			// Replace previous unpinned preview tabs cleanly so single-click opens at most one preview slot
			nextTabs = [...pinnedTabs, resultTab];
		}

		const nextAll = {
			...all,
			[clusterId]: {
				tabs: nextTabs,
				activeTabId: ensureValidActiveTabId(nextTabs, resultTab.id)
			}
		};
		writeAllPinnedTabs(nextAll);
		return nextAll;
	});

	return resultTab;
}

export function openPreviewResourceTab(clusterId: string, input: ResourceTabOpenInput): ResourceTab {
	return upsertTab(clusterId, input, false);
}

export function openPinnedResourceTab(clusterId: string, input: ResourceTabOpenInput): ResourceTab {
	return upsertTab(clusterId, input, true);
}

export function setActiveResourceTabId(clusterId: string, tabId: string | null): void {
	if (!clusterId) return;
	resourceTabsBuckets.update((all) => {
		const bucket = all[clusterId];
		if (!bucket || bucket.activeTabId === tabId) return all;
		return {
			...all,
			[clusterId]: {
				...bucket,
				activeTabId: tabId
			}
		};
	});
}

export function syncActiveResourceTabRoute(
	clusterId: string,
	input: ResourceTabOpenInput
): void {
	if (!clusterId || !input.name) return;
	const targetId = makeResourceTabId(input.resourceKind, input.namespace || '_cluster', input.name);
	resourceTabsBuckets.update((all) => {
		const bucket = all[clusterId];
		const idx = bucket ? bucket.tabs.findIndex((t) => t.id === targetId) : -1;
		if (idx < 0 || !bucket) {
			const next = buildTab(clusterId, input, false);
			const previewIdx = bucket ? bucket.tabs.findIndex((t) => !t.pinned) : -1;
			let nextTabs: ResourceTab[];
			if (bucket && previewIdx >= 0) {
				nextTabs = [...bucket.tabs];
				nextTabs[previewIdx] = next;
			} else {
				nextTabs = [...(bucket?.tabs || []), next];
			}
			return {
				...all,
				[clusterId]: {
					tabs: nextTabs,
					activeTabId: next.id
				}
			};
		}
		const prev = bucket.tabs[idx];
		const nextTabName = normalizeInspectorTab(input.resourceKind, input.tab);
		const updated: ResourceTab = {
			...prev,
			tab: nextTabName,
			container: nextTabName === 'logs' ? input.container : undefined,
			logMode: nextTabName === 'logs' ? input.logMode : undefined,
			filterNs: input.filterNs !== undefined ? input.filterNs : prev.filterNs
		};
		if (
			bucket.activeTabId === targetId &&
			prev.tab === updated.tab &&
			prev.container === updated.container &&
			prev.logMode === updated.logMode &&
			prev.filterNs === updated.filterNs
		) {
			return all;
		}
		const nextTabs = [...bucket.tabs];
		nextTabs[idx] = updated;
		const nextAll = {
			...all,
			[clusterId]: {
				tabs: nextTabs,
				activeTabId: targetId
			}
		};
		if (updated.pinned) writeAllPinnedTabs(nextAll);
		return nextAll;
	});
}

export function togglePinResourceTab(clusterId: string, tabId: string): boolean {
	if (!clusterId || !tabId) return false;
	let pinnedAfter = false;
	resourceTabsBuckets.update((all) => {
		const bucket = all[clusterId];
		if (!bucket) return all;
		const idx = bucket.tabs.findIndex((t) => t.id === tabId);
		if (idx < 0) return all;
		const target = bucket.tabs[idx];
		pinnedAfter = !target.pinned;
		const updated: ResourceTab = { ...target, pinned: pinnedAfter };
		let nextTabs: ResourceTab[];
		if (pinnedAfter) {
			const pinned = trimPinnedOverflow(
				[...bucket.tabs.filter((t, i) => i !== idx && t.pinned), updated],
				bucket.activeTabId,
				updated.id
			);
			const preview = bucket.tabs.filter((t, i) => i !== idx && !t.pinned);
			nextTabs = [...pinned, ...preview];
		} else {
			// Preserve every other active/preview tab and keep activeTabId intact when unpinning a tab
			const pinned = bucket.tabs.filter((t, i) => i !== idx && t.pinned);
			const otherUnpinned = bucket.tabs.filter((t, i) => i !== idx && !t.pinned);
			nextTabs = [...pinned, updated, ...otherUnpinned];
		}
		const nextAll = {
			...all,
			[clusterId]: {
				...bucket,
				tabs: nextTabs,
				activeTabId: ensureValidActiveTabId(nextTabs, bucket.activeTabId)
			}
		};
		writeAllPinnedTabs(nextAll);
		return nextAll;
	});
	return pinnedAfter;
}

export function closeResourceTab(
	clusterId: string,
	tabId: string
): { closedActive: boolean; nextTab: ResourceTab | null } {
	if (!clusterId || !tabId) return { closedActive: false, nextTab: null };
	let closedActive = false;
	let nextTab: ResourceTab | null = null;
	resourceTabsBuckets.update((all) => {
		const bucket = all[clusterId];
		if (!bucket) return all;
		const idx = bucket.tabs.findIndex((t) => t.id === tabId);
		if (idx < 0) return all;
		closedActive = bucket.activeTabId === tabId;
		const nextTabs = bucket.tabs.filter((t) => t.id !== tabId);
		let nextActiveId = bucket.activeTabId;
		if (closedActive) {
			nextTab = nextTabs[idx] ?? nextTabs[idx - 1] ?? null;
			nextActiveId = nextTab?.id ?? null;
		}
		const nextAll = {
			...all,
			[clusterId]: {
				tabs: nextTabs,
				activeTabId: nextActiveId
			}
		};
		writeAllPinnedTabs(nextAll);
		return nextAll;
	});
	return { closedActive, nextTab };
}

export function clearClusterResourceTabs(clusterId: string): void {
	if (!clusterId) return;
	resourceTabsBuckets.update((all) => {
		if (!all[clusterId]) return all;
		const next = { ...all };
		delete next[clusterId];
		writeAllPinnedTabs(next);
		return next;
	});
}

export function resetResourceTabsForTests(): void {
	resourceTabsBuckets.set({});
	if (canUseStorage()) {
		try {
			localStorage.removeItem(STORAGE_PINNED_TABS);
		} catch {
			// Ignore
		}
	}
}
