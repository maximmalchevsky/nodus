import { derived, get, writable } from 'svelte/store';
import type { ResourceTableView } from '../components/resources/ResourceTable.svelte';
import { localeStore, tr, type AppLocale } from '../i18n';

export interface NavHistoryEntry {
	url: string;
	clusterId?: string;
	label: string;
}

export interface NavHistoryState {
	entries: NavHistoryEntry[];
	cursor: number;
}

const MAX_HISTORY_ENTRIES = 60;

// Strictly in-memory session cache (never persisted to localStorage because searchQuery may exist)
const sessionTableViews = new Map<string, ResourceTableView>();

export const navHistoryStore = writable<NavHistoryState>({ entries: [], cursor: -1 });

export const canGoBack = derived(navHistoryStore, ($h) => $h.cursor > 0);
export const canGoForward = derived(navHistoryStore, ($h) => $h.cursor >= 0 && $h.cursor < $h.entries.length - 1);
export const backHistoryTarget = derived(navHistoryStore, ($h) =>
	$h.cursor > 0 ? $h.entries[$h.cursor - 1] : null
);
export const forwardHistoryTarget = derived(navHistoryStore, ($h) =>
	$h.cursor >= 0 && $h.cursor < $h.entries.length - 1 ? $h.entries[$h.cursor + 1] : null
);

function parseClusterIdFromUrl(url: string): string | undefined {
	try {
		const parsed = new URL(url, 'http://localhost');
		const m = parsed.pathname.match(/^\/c\/([^/]+)/);
		return m ? decodeURIComponent(m[1]) : undefined;
	} catch {
		return undefined;
	}
}

export function describeHistoryUrl(url: string, loc: AppLocale = get(localeStore)): string {
	try {
		const parsed = new URL(url, 'http://localhost');
		const parts = parsed.pathname.split('/').filter(Boolean).map(decodeURIComponent);
		if (parts[0] === 'c' && parts[2] === 'resources' && parts[3]) {
			if (parts[5]) {
				const ns = parts[4] && parts[4] !== '_cluster' ? `${parts[4]}/` : '';
				const tab = parsed.searchParams.get('tab');
				return `${parts[3]}: ${ns}${parts[5]}${tab ? ` (${tab})` : ''}`;
			}
			const nsFilter = parsed.searchParams.get('ns');
			return nsFilter ? `${parts[3]} (${nsFilter})` : parts[3];
		}
		if (parts[0] === 'c' && parts[2]) {
			return parts.slice(2).join('/');
		}
		if (parts[0] === 'c' && parts[1]) {
			return tr(loc, 'Обзор кластера', 'Cluster overview');
		}
		return parts.join('/') || tr(loc, 'Подключения', 'Connections');
	} catch {
		return url;
	}
}

export function normalizeAppUrl(url: string | URL): string {
	try {
		const u = url instanceof URL ? url : new URL(url, 'http://localhost');
		return `${u.pathname}${u.search}`;
	} catch {
		return String(url);
	}
}

let programDeltaTarget = 0;
let routerDriverAttached = false;

export function setHistoryRouterActive(active = true): void {
	routerDriverAttached = active;
}

export function isHistoryRouterActive(): boolean {
	return routerDriverAttached;
}

export function recordHistoryNavigation(
	rawUrl: string | URL,
	mode: 'push' | 'replace' | 'popstate' = 'push',
	popDelta?: number
): void {
	const url = normalizeAppUrl(rawUrl);
	if (!url.startsWith('/')) return;

	navHistoryStore.update((state) => {
		const clusterId = parseClusterIdFromUrl(url);
		const entry: NavHistoryEntry = {
			url,
			clusterId,
			label: describeHistoryUrl(url)
		};

		if (state.cursor < 0 || state.entries.length === 0) {
			return { entries: [entry], cursor: 0 };
		}

		if (mode === 'popstate') {
			const effectiveDelta = typeof popDelta === 'number' && Number.isFinite(popDelta) ? popDelta : programDeltaTarget;
			programDeltaTarget = 0;
			if (effectiveDelta !== 0) {
				const targetIdx = state.cursor + effectiveDelta;
				if (targetIdx >= 0 && targetIdx < state.entries.length) {
					const updated = [...state.entries];
					updated[targetIdx] = entry;
					return { entries: updated, cursor: targetIdx };
				}
			}
			const matchingIdx = state.entries.findIndex((e, i) => i !== state.cursor && e.url === url);
			if (matchingIdx >= 0) {
				return { entries: state.entries, cursor: matchingIdx };
			}
			const next = [...state.entries.slice(0, state.cursor + 1), entry].slice(-MAX_HISTORY_ENTRIES);
			return { entries: next, cursor: next.length - 1 };
		}

		if (mode === 'replace') {
			const next = [...state.entries];
			next[state.cursor] = entry;
			return { entries: next, cursor: state.cursor };
		}

		// Push mode
		const current = state.entries[state.cursor];
		if (current && current.url === url) {
			return state;
		}
		const trimmed = state.entries.slice(0, state.cursor + 1);
		const next = [...trimmed, entry];
		if (next.length > MAX_HISTORY_ENTRIES) {
			const overflow = next.length - MAX_HISTORY_ENTRIES;
			return { entries: next.slice(overflow), cursor: MAX_HISTORY_ENTRIES - 1 };
		}
		return { entries: next, cursor: next.length - 1 };
	});
}

export function stepHistory(
	direction: -1 | 1,
	fallbackGoto?: (url: string) => unknown
): boolean {
	const state = get(navHistoryStore);
	const targetIdx = state.cursor + direction;
	if (targetIdx < 0 || targetIdx >= state.entries.length) {
		return false;
	}
	const target = state.entries[targetIdx];
	if (routerDriverAttached && typeof window !== 'undefined' && typeof window.history?.go === 'function') {
		programDeltaTarget = direction;
		window.history.go(direction);
		return true;
	}
	if (fallbackGoto) {
		navHistoryStore.set({ ...state, cursor: targetIdx });
		void fallbackGoto(target.url);
		return true;
	}
	return false;
}

export function clearClusterHistory(clusterId: string): void {
	if (!clusterId) return;
	for (const key of sessionTableViews.keys()) {
		try {
			const parsed = JSON.parse(key);
			if (Array.isArray(parsed) && parsed[0] === clusterId) {
				sessionTableViews.delete(key);
			}
		} catch {
			// Ignore malformed key
		}
	}
	navHistoryStore.update((state) => {
		const filtered = state.entries.filter((e) => e.clusterId !== clusterId);
		if (filtered.length === state.entries.length) return state;
		const nextCursor = Math.min(state.cursor, filtered.length - 1);
		return { entries: filtered, cursor: nextCursor };
	});
}

export function saveSessionTableView(scope: string, view: ResourceTableView): void {
	if (!scope) return;
	sessionTableViews.set(scope, view);
}

export function getSessionTableView(scope: string): ResourceTableView | undefined {
	if (!scope) return undefined;
	return sessionTableViews.get(scope);
}

export function resetNavHistoryForTests(): void {
	navHistoryStore.set({ entries: [], cursor: -1 });
	sessionTableViews.clear();
	programDeltaTarget = 0;
	routerDriverAttached = false;
}
