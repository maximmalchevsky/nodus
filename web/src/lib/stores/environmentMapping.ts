import { get, writable } from 'svelte/store';

export interface EnvironmentMapping {
	sourceClusterId: string;
	sourceNamespace: string;
	targetClusterId: string;
	targetNamespace: string;
}

const STORAGE_KEY = 'nodus.envMappings.v1';
const MAX_MAPPINGS = 100;
const MAX_ID_LEN = 128;
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

function sanitizeId(raw: unknown): string {
	if (typeof raw !== 'string') return '';
	return raw.replace(/[\u0000-\u001f\u007f-\u009f]/g, '').trim().slice(0, MAX_ID_LEN);
}

export function isValidEnvNamespace(raw: unknown): boolean {
	if (typeof raw !== 'string') return false;
	const value = raw.trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

function validateMapping(raw: unknown): EnvironmentMapping | null {
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
	const obj = raw as Record<string, unknown>;
	const sourceClusterId = sanitizeId(obj.sourceClusterId);
	const targetClusterId = sanitizeId(obj.targetClusterId);
	const sourceNamespace = typeof obj.sourceNamespace === 'string' ? obj.sourceNamespace.trim() : '';
	const targetNamespace = typeof obj.targetNamespace === 'string' ? obj.targetNamespace.trim() : '';
	if (
		!sourceClusterId ||
		!targetClusterId ||
		!isValidEnvNamespace(sourceNamespace) ||
		!isValidEnvNamespace(targetNamespace)
	) {
		return null;
	}
	if (sourceClusterId === targetClusterId && sourceNamespace === targetNamespace) {
		return null;
	}
	// Strict allowlist: persist only cluster id and namespace pairs.
	return { sourceClusterId, sourceNamespace, targetClusterId, targetNamespace };
}

function mappingKey(sourceClusterId: string, sourceNamespace: string): string {
	return JSON.stringify([sourceClusterId.trim(), sourceNamespace.trim()]);
}

function readFromStorage(): EnvironmentMapping[] {
	if (typeof localStorage === 'undefined') return [];
	try {
		const raw = localStorage.getItem(STORAGE_KEY);
		if (!raw) return [];
		const parsed = JSON.parse(raw);
		if (!Array.isArray(parsed)) return [];
		const seen = new Set<string>();
		const out: EnvironmentMapping[] = [];
		for (const entry of parsed) {
			const clean = validateMapping(entry);
			if (!clean) continue;
			const key = mappingKey(clean.sourceClusterId, clean.sourceNamespace);
			if (seen.has(key)) continue;
			seen.add(key);
			out.push(clean);
			if (out.length >= MAX_MAPPINGS) break;
		}
		return out;
	} catch {
		return [];
	}
}

function writeToStorage(items: EnvironmentMapping[]): boolean {
	if (typeof localStorage === 'undefined') return false;
	try {
		localStorage.setItem(STORAGE_KEY, JSON.stringify(items.slice(0, MAX_MAPPINGS)));
		return true;
	} catch {
		return false;
	}
}

export const environmentMappingsStore = writable<EnvironmentMapping[]>(readFromStorage());

export function getEnvironmentMapping(
	sourceClusterId: string,
	sourceNamespace: string,
	list: EnvironmentMapping[] = get(environmentMappingsStore)
): EnvironmentMapping | null {
	const cid = sanitizeId(sourceClusterId);
	const ns = sourceNamespace.trim();
	if (!cid || !isValidEnvNamespace(ns)) return null;
	return (
		list.find((m) => m.sourceClusterId === cid && m.sourceNamespace === ns) ?? null
	);
}

export function setEnvironmentMapping(
	input: EnvironmentMapping
):
	| { ok: true; mapping: EnvironmentMapping }
	| { ok: false; reason: 'invalid' | 'same_target' | 'storage' } {
	const sourceClusterId = sanitizeId(input.sourceClusterId);
	const targetClusterId = sanitizeId(input.targetClusterId);
	const sourceNamespace = input.sourceNamespace.trim();
	const targetNamespace = input.targetNamespace.trim();
	if (
		!sourceClusterId ||
		!targetClusterId ||
		!isValidEnvNamespace(sourceNamespace) ||
		!isValidEnvNamespace(targetNamespace)
	) {
		return { ok: false, reason: 'invalid' };
	}
	if (sourceClusterId === targetClusterId && sourceNamespace === targetNamespace) {
		return { ok: false, reason: 'same_target' };
	}
	const mapping: EnvironmentMapping = {
		sourceClusterId,
		sourceNamespace,
		targetClusterId,
		targetNamespace
	};
	const current = get(environmentMappingsStore);
	const filtered = current.filter(
		(m) => !(m.sourceClusterId === sourceClusterId && m.sourceNamespace === sourceNamespace)
	);
	const next = [mapping, ...filtered].slice(0, MAX_MAPPINGS);
	if (!writeToStorage(next)) {
		return { ok: false, reason: 'storage' };
	}
	environmentMappingsStore.set(next);
	return { ok: true, mapping };
}

export function clearEnvironmentMapping(
	sourceClusterId: string,
	sourceNamespace: string
): { ok: true } | { ok: false; reason: 'storage' } {
	const cid = sanitizeId(sourceClusterId);
	const ns = sourceNamespace.trim();
	if (!cid || !ns) return { ok: true };
	const current = get(environmentMappingsStore);
	const next = current.filter(
		(m) => !(m.sourceClusterId === cid && m.sourceNamespace === ns)
	);
	if (!writeToStorage(next)) {
		return { ok: false, reason: 'storage' };
	}
	environmentMappingsStore.set(next);
	return { ok: true };
}

export function resetEnvironmentMappingsForTests(): void {
	environmentMappingsStore.set([]);
	if (typeof localStorage !== 'undefined') {
		try {
			localStorage.removeItem(STORAGE_KEY);
		} catch {
			// Ignore storage restrictions.
		}
	}
}
