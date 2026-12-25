import { get, writable } from 'svelte/store';
import type { ResourceKind } from '../api/types';
import { isValidResourceKind } from '../resources/schemaRegistry';

export interface SavedResourceView {
	id: string;
	name: string;
	clusterId: string;
	resource: ResourceKind;
	namespace: string;
	searchQuery: string;
	sortColumn: string;
	sortDirection: 'asc' | 'desc';
	statusFilter: string;
}

const STORAGE_KEY = 'nodus.savedViews.v1';
const MAX_SAVED_VIEWS = 50;
const MAX_NAME_LEN = 64;
const MAX_QUERY_LEN = 200;
const MAX_FIELD_LEN = 64;

function sanitizeText(raw: unknown, maxLen: number): string {
	if (typeof raw !== 'string') return '';
	return raw.replace(/[\u0000-\u001f\u007f-\u009f]/g, '').trim().slice(0, maxLen);
}

function sanitizeNamespace(raw: unknown): string {
	const value = sanitizeText(raw, 63);
	if (!value || value === '*') return '*';
	if (value === '_cluster') return '_cluster';
	return /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(value) ? value : '*';
}

function validateSavedView(raw: unknown): SavedResourceView | null {
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
	const item = raw as Record<string, unknown>;
	const id = sanitizeText(item.id, 64);
	const name = sanitizeText(item.name, MAX_NAME_LEN);
	const clusterId = sanitizeText(item.clusterId, 128);
	const resource = typeof item.resource === 'string' ? item.resource : '';
	if (!id || !name || !clusterId || !isValidResourceKind(resource)) return null;
	const sortDirection = item.sortDirection === 'desc' ? 'desc' : 'asc';
	// Strict allowlist: never store resource contents, secrets, credentials, or arbitrary fields.
	return {
		id,
		name,
		clusterId,
		resource,
		namespace: sanitizeNamespace(item.namespace),
		searchQuery: sanitizeText(item.searchQuery, MAX_QUERY_LEN),
		sortColumn: sanitizeText(item.sortColumn, MAX_FIELD_LEN),
		sortDirection,
		statusFilter: sanitizeText(item.statusFilter, MAX_FIELD_LEN)
	};
}

function readFromStorage(): SavedResourceView[] {
	if (typeof localStorage === 'undefined') return [];
	try {
		const raw = localStorage.getItem(STORAGE_KEY);
		if (!raw) return [];
		const parsed = JSON.parse(raw);
		if (!Array.isArray(parsed)) return [];
		const out: SavedResourceView[] = [];
		const seen = new Set<string>();
		for (const entry of parsed) {
			const v = validateSavedView(entry);
			if (!v || seen.has(v.id)) continue;
			seen.add(v.id);
			out.push(v);
			if (out.length >= MAX_SAVED_VIEWS) break;
		}
		return out;
	} catch {
		return [];
	}
}

function writeToStorage(list: SavedResourceView[]): boolean {
	if (typeof localStorage === 'undefined' || typeof localStorage.setItem !== 'function') {
		return false;
	}
	try {
		localStorage.setItem(STORAGE_KEY, JSON.stringify(list));
		return true;
	} catch {
		return false;
	}
}

export const savedViewsStore = writable<SavedResourceView[]>(readFromStorage());
export const savedViewApplySeq = writable<number>(0);

export function bumpSavedViewApplySeq(): number {
	let next = 0;
	savedViewApplySeq.update((n) => {
		next = n + 1;
		return next;
	});
	return next;
}

export function reloadSavedViews(): void {
	savedViewsStore.set(readFromStorage());
}

export function buildSavedViewHref(view: SavedResourceView): string {
	const params = new URLSearchParams();
	params.set('sv', '1');
	if (view.namespace && view.namespace !== '*' && view.namespace !== '_cluster') {
		params.set('ns', view.namespace);
	}
	if (view.searchQuery) params.set('svq', view.searchQuery);
	if (view.sortColumn) params.set('svs', view.sortColumn);
	if (view.sortColumn && view.sortDirection) params.set('svd', view.sortDirection);
	if (view.statusFilter) params.set('svf', view.statusFilter);
	const qs = params.toString();
	return `/c/${encodeURIComponent(view.clusterId)}/resources/${encodeURIComponent(view.resource)}?${qs}`;
}

export function parseSavedViewFromSearch(
	searchParams: Pick<URLSearchParams, 'get' | 'has'>
): {
	searchQuery: string;
	sortColumn: string;
	sortDirection: 'asc' | 'desc';
	statusFilter: string;
} | null {
	const hasAny =
		searchParams.has('sv') ||
		searchParams.has('svq') ||
		searchParams.has('svs') ||
		searchParams.has('svd') ||
		searchParams.has('svf');
	if (!hasAny) return null;
	// Always emit all fields explicitly so omitted params reset previous in-memory filters.
	return {
		searchQuery: searchParams.has('svq') ? sanitizeText(searchParams.get('svq'), MAX_QUERY_LEN) : '',
		sortColumn: searchParams.has('svs') ? sanitizeText(searchParams.get('svs'), MAX_FIELD_LEN) : '',
		sortDirection: searchParams.get('svd') === 'desc' ? 'desc' : 'asc',
		statusFilter: searchParams.has('svf') ? sanitizeText(searchParams.get('svf'), MAX_FIELD_LEN) : ''
	};
}

export function saveResourceView(input: Omit<SavedResourceView, 'id'>): SavedResourceView | null {
	const id = `sv_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`;
	const clean = validateSavedView({ ...input, id });
	if (!clean) return null;
	const next = [clean, ...get(savedViewsStore)].slice(0, MAX_SAVED_VIEWS);
	if (!writeToStorage(next)) return null;
	savedViewsStore.set(next);
	return clean;
}

export function deleteResourceView(id: string): boolean {
	const next = get(savedViewsStore).filter((v) => v.id !== id);
	if (!writeToStorage(next)) return false;
	savedViewsStore.set(next);
	return true;
}

export function clearSavedViewsForTests(): void {
	savedViewsStore.set([]);
	if (typeof localStorage !== 'undefined') {
		try {
			localStorage.removeItem(STORAGE_KEY);
		} catch {
			// ignore
		}
	}
}
