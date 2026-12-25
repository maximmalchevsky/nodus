import { writable } from 'svelte/store';
import type { ResourceKind } from '../api/types';

export interface NavItemEntry {
	id: string;
	kind: 'section' | 'resource' | 'utility';
	clusterId: string;
	label: string;
	sublabel?: string;
	resourceKind?: ResourceKind;
	iconKey?: string;
	href: string;
	updatedAt: number;
}

interface ClusterNavState {
	favorites: NavItemEntry[];
	recent: NavItemEntry[];
}

const STORAGE_SIDEBAR_COLLAPSED = 'nodus_sidebar_collapsed';
const STORAGE_SIDEBAR_WIDTH = 'nodus_sidebar_width_v1';
const STORAGE_INSPECTOR_WIDTH = 'nodus_inspector_width';
const STORAGE_CLUSTER_NAV = 'nodus_cluster_nav_v1';
const MAX_FAVORITES = 15;
const MAX_RECENT = 8;

export const SIDEBAR_DEFAULT_WIDTH = 240;
export const SIDEBAR_MIN_WIDTH = 190;
export const SIDEBAR_MAX_WIDTH = 420;
export const INSPECTOR_DEFAULT_WIDTH = 540;
export const INSPECTOR_MIN_WIDTH = 340;
export const INSPECTOR_MAX_WIDTH = 920;
// Space for the resource list plus the draggable divider.
export const LIST_AND_DIVIDER_WIDTH = 280 + 5;

function canUseStorage(): boolean {
	return (
		typeof window !== 'undefined' &&
		typeof localStorage !== 'undefined' &&
		typeof localStorage.getItem === 'function' &&
		typeof localStorage.setItem === 'function'
	);
}

function readSidebarCollapsed(): boolean {
	if (!canUseStorage()) return false;
	try {
		return localStorage.getItem(STORAGE_SIDEBAR_COLLAPSED) === 'true';
	} catch {
		return false;
	}
}

export function clampSidebarWidth(width: number, viewportWidth?: number): number {
	if (!Number.isFinite(width)) return SIDEBAR_DEFAULT_WIDTH;
	const maxByViewport =
		typeof viewportWidth === 'number' && Number.isFinite(viewportWidth) && viewportWidth > 0
			? Math.max(SIDEBAR_MIN_WIDTH, Math.min(SIDEBAR_MAX_WIDTH, Math.floor(viewportWidth * 0.4)))
			: SIDEBAR_MAX_WIDTH;
	return Math.max(SIDEBAR_MIN_WIDTH, Math.min(maxByViewport, Math.round(width)));
}

function readSidebarWidth(): number {
	if (!canUseStorage()) return SIDEBAR_DEFAULT_WIDTH;
	try {
		const raw = localStorage.getItem(STORAGE_SIDEBAR_WIDTH);
		if (!raw) return SIDEBAR_DEFAULT_WIDTH;
		const parsed = Number(raw);
		if (!Number.isFinite(parsed) || parsed < SIDEBAR_MIN_WIDTH || parsed > SIDEBAR_MAX_WIDTH) {
			return SIDEBAR_DEFAULT_WIDTH;
		}
		const vp = typeof window !== 'undefined' && window.innerWidth > 960 ? window.innerWidth : undefined;
		return clampSidebarWidth(parsed, vp);
	} catch {
		return SIDEBAR_DEFAULT_WIDTH;
	}
}

export function clampInspectorWidth(width: number, containerWidth?: number): number {
	if (!Number.isFinite(width)) return INSPECTOR_DEFAULT_WIDTH;
	const maxByContainer =
		typeof containerWidth === 'number' && Number.isFinite(containerWidth) && containerWidth > 0
			? Math.min(INSPECTOR_MAX_WIDTH, containerWidth - LIST_AND_DIVIDER_WIDTH, Math.floor(containerWidth * 0.72))
			: INSPECTOR_MAX_WIDTH;
	return Math.max(INSPECTOR_MIN_WIDTH, Math.min(maxByContainer, Math.round(width)));
}

export function readInspectorWidth(): number {
	if (!canUseStorage()) return INSPECTOR_DEFAULT_WIDTH;
	try {
		const raw = localStorage.getItem(STORAGE_INSPECTOR_WIDTH);
		if (!raw) return INSPECTOR_DEFAULT_WIDTH;
		const parsed = Number(raw);
		if (!Number.isFinite(parsed)) return INSPECTOR_DEFAULT_WIDTH;
		return clampInspectorWidth(parsed);
	} catch {
		return INSPECTOR_DEFAULT_WIDTH;
	}
}

export function saveInspectorWidthPref(width: number): void {
	if (!canUseStorage()) return;
	try {
		localStorage.setItem(STORAGE_INSPECTOR_WIDTH, String(clampInspectorWidth(width)));
	} catch {
		// Ignore storage restriction
	}
}

function isValidEntry(value: unknown, clusterId: string): value is NavItemEntry {
	if (!value || typeof value !== 'object') return false;
	const item = value as Record<string, unknown>;
	return (
		typeof item.id === 'string' &&
		item.id.length > 0 &&
		(item.kind === 'section' || item.kind === 'resource' || item.kind === 'utility') &&
		item.clusterId === clusterId &&
		typeof item.label === 'string' &&
		item.label.length > 0 &&
		typeof item.href === 'string' &&
		item.href.startsWith('/') &&
		typeof item.updatedAt === 'number'
	);
}

function readAllClusterNav(): Record<string, ClusterNavState> {
	if (!canUseStorage()) return {};
	try {
		const raw = localStorage.getItem(STORAGE_CLUSTER_NAV);
		if (!raw) return {};
		const parsed = JSON.parse(raw) as Record<string, unknown>;
		if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
		const result: Record<string, ClusterNavState> = {};
		for (const [clusterId, state] of Object.entries(parsed)) {
			if (!clusterId || !state || typeof state !== 'object') continue;
			const record = state as Record<string, unknown>;
			const favorites = Array.isArray(record.favorites)
				? record.favorites.filter((item): item is NavItemEntry => isValidEntry(item, clusterId)).slice(0, MAX_FAVORITES)
				: [];
			const recent = Array.isArray(record.recent)
				? record.recent.filter((item): item is NavItemEntry => isValidEntry(item, clusterId)).slice(0, MAX_RECENT)
				: [];
			result[clusterId] = { favorites, recent };
		}
		return result;
	} catch {
		return {};
	}
}

function writeAllClusterNav(data: Record<string, ClusterNavState>): void {
	if (!canUseStorage()) return;
	try {
		localStorage.setItem(STORAGE_CLUSTER_NAV, JSON.stringify(data));
	} catch {
		// Ignore quota or storage restriction errors
	}
}

export const sidebarCollapsed = writable<boolean>(readSidebarCollapsed());
export const sidebarWidth = writable<number>(readSidebarWidth());
export const clusterNavStore = writable<Record<string, ClusterNavState>>(readAllClusterNav());

export function setSidebarWidth(width: number, viewportWidth?: number): number {
	const clamped = clampSidebarWidth(width, viewportWidth);
	sidebarWidth.set(clamped);
	if (canUseStorage()) {
		try {
			localStorage.setItem(STORAGE_SIDEBAR_WIDTH, String(clamped));
		} catch {
			// Ignore storage restriction
		}
	}
	return clamped;
}

export function resetSidebarWidth(): number {
	return setSidebarWidth(SIDEBAR_DEFAULT_WIDTH, typeof window !== 'undefined' ? window.innerWidth : undefined);
}

export function setSidebarCollapsed(collapsed: boolean): void {
	sidebarCollapsed.set(collapsed);
	if (!canUseStorage()) return;
	try {
		localStorage.setItem(STORAGE_SIDEBAR_COLLAPSED, collapsed ? 'true' : 'false');
	} catch {
		// Ignore storage restriction
	}
}

export function toggleSidebarCollapsed(): void {
	sidebarCollapsed.update((prev) => {
		const next = !prev;
		if (canUseStorage()) {
			try {
				localStorage.setItem(STORAGE_SIDEBAR_COLLAPSED, next ? 'true' : 'false');
			} catch {
				// Ignore storage restriction
			}
		}
		return next;
	});
}

export function recordRecentItem(clusterId: string, entry: Omit<NavItemEntry, 'clusterId' | 'updatedAt'>): void {
	if (!clusterId || !entry.id || !entry.href) return;
	clusterNavStore.update((state) => {
		const current = state[clusterId] ?? { favorites: [], recent: [] };
		const nextEntry: NavItemEntry = {
			...entry,
			clusterId,
			updatedAt: Date.now()
		};
		const filtered = current.recent.filter((item) => item.id !== entry.id);
		const nextState: Record<string, ClusterNavState> = {
			...state,
			[clusterId]: {
				...current,
				recent: [nextEntry, ...filtered].slice(0, MAX_RECENT)
			}
		};
		writeAllClusterNav(nextState);
		return nextState;
	});
}

export function toggleFavoriteItem(clusterId: string, entry: Omit<NavItemEntry, 'clusterId' | 'updatedAt'>): boolean {
	if (!clusterId || !entry.id || !entry.href) return false;
	let added = false;
	clusterNavStore.update((state) => {
		const current = state[clusterId] ?? { favorites: [], recent: [] };
		const exists = current.favorites.some((item) => item.id === entry.id);
		let nextFavorites: NavItemEntry[];
		if (exists) {
			nextFavorites = current.favorites.filter((item) => item.id !== entry.id);
			added = false;
		} else {
			nextFavorites = [
				{
					...entry,
					clusterId,
					updatedAt: Date.now()
				},
				...current.favorites
			].slice(0, MAX_FAVORITES);
			added = true;
		}
		const nextState: Record<string, ClusterNavState> = {
			...state,
			[clusterId]: {
				...current,
				favorites: nextFavorites
			}
		};
		writeAllClusterNav(nextState);
		return nextState;
	});
	return added;
}

export function removeFavoriteItem(clusterId: string, id: string): void {
	if (!clusterId || !id) return;
	clusterNavStore.update((state) => {
		const current = state[clusterId];
		if (!current) return state;
		const nextState: Record<string, ClusterNavState> = {
			...state,
			[clusterId]: {
				...current,
				favorites: current.favorites.filter((item) => item.id !== id)
			}
		};
		writeAllClusterNav(nextState);
		return nextState;
	});
}

export function clearRecentForCluster(clusterId: string): void {
	if (!clusterId) return;
	clusterNavStore.update((state) => {
		const current = state[clusterId];
		if (!current || current.recent.length === 0) return state;
		const nextState: Record<string, ClusterNavState> = {
			...state,
			[clusterId]: {
				...current,
				recent: []
			}
		};
		writeAllClusterNav(nextState);
		return nextState;
	});
}

export function clearClusterNav(clusterId: string): void {
	if (!clusterId) return;
	clusterNavStore.update((state) => {
		if (!state[clusterId]) return state;
		const next = { ...state };
		delete next[clusterId];
		writeAllClusterNav(next);
		return next;
	});
}

export function favoriteIdForSection(kind: ResourceKind): string {
	return `section:${kind}`;
}

export function favoriteIdForResource(kind: string, namespace: string | undefined, name: string): string {
	return `resource:${kind}:${namespace || '_cluster'}:${name}`;
}
