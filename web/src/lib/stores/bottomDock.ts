import { derived, get, writable } from 'svelte/store';
import type { RawResource, ResourceKind } from '../api/types';
import { activeClusterId } from './activeCluster';
import {
	clearClusterLogStreams,
	clearOtherClusterLogStreams,
	deletePersistedDeploymentSession
} from './logStreams';

export const MAX_BOTTOM_DOCK_TABS = 6;
const DOCK_UI_STORAGE_KEY = 'nodus_bottom_dock_v1';
const MIN_DOCK_HEIGHT = 160;
const DEFAULT_DOCK_HEIGHT = 280;
const MAX_DOCK_HEIGHT = 640;

export type BottomDockTab =
	| {
			id: string;
			clusterId: string;
			kind: 'pod-logs';
			title: string;
			subtitle?: string;
			pod: RawResource;
			container?: string;
			logMode: 'current' | 'previous';
	  }
	| {
			id: string;
			clusterId: string;
			kind: 'deployment-logs';
			title: string;
			subtitle?: string;
			deployment: RawResource;
	  }
	| {
			id: string;
			clusterId: string;
			kind: 'events';
			title: string;
			subtitle?: string;
			resourceKind: ResourceKind;
			resource: RawResource;
	  };

interface ClusterDockBucket {
	tabs: BottomDockTab[];
	activeTabId: string | null;
}

interface BottomDockUiState {
	height: number;
	collapsed: boolean;
	expanded: boolean;
}

function clampDockHeight(val: number): number {
	if (!Number.isFinite(val)) return DEFAULT_DOCK_HEIGHT;
	return Math.max(MIN_DOCK_HEIGHT, Math.min(MAX_DOCK_HEIGHT, Math.round(val)));
}

function hasDockStorage(): boolean {
	return (
		typeof localStorage !== 'undefined' &&
		typeof localStorage.getItem === 'function' &&
		typeof localStorage.setItem === 'function'
	);
}

function loadUiState(): BottomDockUiState {
	if (!hasDockStorage()) {
		return { height: DEFAULT_DOCK_HEIGHT, collapsed: false, expanded: false };
	}
	try {
		const raw = localStorage.getItem(DOCK_UI_STORAGE_KEY);
		if (!raw) return { height: DEFAULT_DOCK_HEIGHT, collapsed: false, expanded: false };
		const parsed = JSON.parse(raw) as Partial<BottomDockUiState>;
		return {
			height: clampDockHeight(parsed.height ?? DEFAULT_DOCK_HEIGHT),
			collapsed: Boolean(parsed.collapsed),
			expanded: Boolean(parsed.expanded)
		};
	} catch {
		return { height: DEFAULT_DOCK_HEIGHT, collapsed: false, expanded: false };
	}
}

function saveUiState(state: BottomDockUiState) {
	if (!hasDockStorage()) return;
	try {
		localStorage.setItem(DOCK_UI_STORAGE_KEY, JSON.stringify(state));
	} catch {
		// Ignore quota errors
	}
}

export const bottomDockBuckets = writable<Record<string, ClusterDockBucket>>({});
export const bottomDockUi = writable<BottomDockUiState>(loadUiState());

export const activeBottomDock = derived(
	[bottomDockBuckets, activeClusterId],
	([$buckets, $clusterId]): ClusterDockBucket => {
		if (!$clusterId) return { tabs: [], activeTabId: null };
		return $buckets[$clusterId] || { tabs: [], activeTabId: null };
	}
);

function makeTabId(
	kind: BottomDockTab['kind'],
	clusterId: string,
	resource: RawResource,
	resourceKind?: ResourceKind
): string {
	const ns = resource.metadata.namespace || '_cluster';
	const uid = resource.metadata.uid || resource.metadata.name;
	if (kind === 'events') {
		return `events:${clusterId}:${resourceKind || 'resource'}:${ns}:${uid}`;
	}
	return `${kind}:${clusterId}:${ns}:${uid}`;
}

function upsertTab(clusterId: string, tab: BottomDockTab) {
	if (!clusterId) return;
	clearOtherClusterLogStreams(clusterId);

	bottomDockBuckets.update((all) => {
		const current = all[clusterId] || { tabs: [], activeTabId: null };
		const existingIdx = current.tabs.findIndex((t) => t.id === tab.id);
		let nextTabs: BottomDockTab[];
		if (existingIdx >= 0) {
			nextTabs = [...current.tabs];
			nextTabs[existingIdx] = tab;
		} else {
			nextTabs = [...current.tabs, tab];
			while (nextTabs.length > MAX_BOTTOM_DOCK_TABS) {
				const dropIdx = nextTabs.findIndex((t) => t.id !== tab.id);
				if (dropIdx >= 0) nextTabs.splice(dropIdx, 1);
				else break;
			}
		}
		return {
			...all,
			[clusterId]: {
				tabs: nextTabs,
				activeTabId: tab.id
			}
		};
	});

	bottomDockUi.update((ui) => {
		const next = { ...ui, collapsed: false };
		saveUiState(next);
		return next;
	});
}

export function openBottomPodLogsTab(
	clusterId: string,
	pod: RawResource,
	container?: string,
	logMode: 'current' | 'previous' = 'current'
) {
	const id = makeTabId('pod-logs', clusterId, pod);
	upsertTab(clusterId, {
		id,
		clusterId,
		kind: 'pod-logs',
		title: pod.metadata.name,
		subtitle: pod.metadata.namespace || 'default',
		pod,
		container,
		logMode
	});
}

export function updateBottomPodTabOptions(
	clusterId: string,
	tabId: string,
	updates: { container?: string; logMode?: 'current' | 'previous' }
) {
	bottomDockBuckets.update((all) => {
		const bucket = all[clusterId];
		if (!bucket) return all;
		const nextTabs = bucket.tabs.map((tab) => {
			if (tab.id !== tabId || tab.kind !== 'pod-logs') return tab;
			return {
				...tab,
				container: updates.container !== undefined ? updates.container : tab.container,
				logMode: updates.logMode !== undefined ? updates.logMode : tab.logMode
			};
		});
		return {
			...all,
			[clusterId]: {
				...bucket,
				tabs: nextTabs
			}
		};
	});
}

export function openBottomDeploymentLogsTab(clusterId: string, deployment: RawResource) {
	const id = makeTabId('deployment-logs', clusterId, deployment);
	upsertTab(clusterId, {
		id,
		clusterId,
		kind: 'deployment-logs',
		title: deployment.metadata.name,
		subtitle: deployment.metadata.namespace || 'default',
		deployment
	});
}

export function openBottomEventsTab(
	clusterId: string,
	resourceKind: ResourceKind,
	resource: RawResource
) {
	const id = makeTabId('events', clusterId, resource, resourceKind);
	upsertTab(clusterId, {
		id,
		clusterId,
		kind: 'events',
		title: `${resource.metadata.name} · Events`,
		subtitle: resource.metadata.namespace || undefined,
		resourceKind,
		resource
	});
}

export function selectBottomTab(clusterId: string, tabId: string) {
	bottomDockBuckets.update((all) => {
		const bucket = all[clusterId];
		if (!bucket || !bucket.tabs.some((t) => t.id === tabId)) return all;
		return {
			...all,
			[clusterId]: { ...bucket, activeTabId: tabId }
		};
	});
	bottomDockUi.update((ui) => {
		if (!ui.collapsed) return ui;
		const next = { ...ui, collapsed: false };
		saveUiState(next);
		return next;
	});
}

export function closeBottomTab(clusterId: string, tabId: string) {
	deletePersistedDeploymentSession(tabId);
	bottomDockBuckets.update((all) => {
		const bucket = all[clusterId];
		if (!bucket) return all;
		const idx = bucket.tabs.findIndex((t) => t.id === tabId);
		if (idx < 0) return all;
		const nextTabs = bucket.tabs.filter((t) => t.id !== tabId);
		let nextActive = bucket.activeTabId;
		if (nextActive === tabId) {
			nextActive = nextTabs[Math.min(idx, nextTabs.length - 1)]?.id || null;
		}
		return {
			...all,
			[clusterId]: { tabs: nextTabs, activeTabId: nextActive }
		};
	});
}

export function closeAllBottomTabs(clusterId: string) {
	const existing = get(bottomDockBuckets)[clusterId];
	if (existing) {
		for (const t of existing.tabs) {
			deletePersistedDeploymentSession(t.id);
		}
	}
	bottomDockBuckets.update((all) => {
		if (!all[clusterId]) return all;
		const next = { ...all };
		delete next[clusterId];
		return next;
	});
	bottomDockUi.update((ui) => {
		const next = { ...ui, expanded: false, collapsed: false };
		saveUiState(next);
		return next;
	});
}

export function clearClusterBottomDock(clusterId: string) {
	clearClusterLogStreams(clusterId);
	bottomDockBuckets.update((all) => {
		if (!(clusterId in all)) return all;
		const next = { ...all };
		delete next[clusterId];
		return next;
	});
}

export function setBottomHeight(px: number) {
	bottomDockUi.update((ui) => {
		const next = { ...ui, height: clampDockHeight(px), expanded: false, collapsed: false };
		saveUiState(next);
		return next;
	});
}

export function toggleBottomCollapsed() {
	bottomDockUi.update((ui) => {
		const next = { ...ui, collapsed: !ui.collapsed, expanded: false };
		saveUiState(next);
		return next;
	});
}

export function toggleBottomExpanded() {
	bottomDockUi.update((ui) => {
		const next = { ...ui, expanded: !ui.expanded, collapsed: false };
		saveUiState(next);
		return next;
	});
}

export function resetBottomDockForTests() {
	for (const clusterId of Object.keys(get(bottomDockBuckets))) {
		clearClusterLogStreams(clusterId);
	}
	bottomDockBuckets.set({});
	bottomDockUi.set({ height: DEFAULT_DOCK_HEIGHT, collapsed: false, expanded: false });
}
