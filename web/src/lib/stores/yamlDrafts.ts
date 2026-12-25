import { get, writable } from 'svelte/store';
import { DRAFT_MAX_BYTES, isDraftAllowedResource, utf8ByteLength } from '../api/draftCheck';
import type { ActionResource } from '../api/resourceActions';

export const MAX_YAML_DRAFTS = 20;

export interface YamlDraft {
	key: string;
	clusterId: string;
	resource: ActionResource;
	namespace: string;
	name: string;
	uid: string;
	resourceVersion: string;
	yaml: string;
	savedAt: number;
}

export type SaveYamlDraftResult =
	| { ok: true; draft: YamlDraft }
	| { ok: false; reason: 'forbidden_kind' | 'invalid_target' | 'empty' | 'too_large' };

// Volatile tab-memory store only: never persist to localStorage/sessionStorage and never log contents.
export const yamlDraftsStore = writable<Record<string, YamlDraft>>({});

export function yamlDraftKey(
	clusterId: string,
	resource: ActionResource,
	namespace: string,
	name: string
): string {
	return JSON.stringify([clusterId, resource, namespace, name]);
}

export function getYamlDraft(
	clusterId: string,
	resource: string,
	namespace: string,
	name: string,
	snapshot?: Record<string, YamlDraft>
): YamlDraft | null {
	if (!isDraftAllowedResource(resource)) return null;
	if (!clusterId || !namespace || namespace === '*' || namespace === '_cluster' || !name) return null;
	const map = snapshot ?? get(yamlDraftsStore);
	const key = yamlDraftKey(clusterId, resource, namespace, name);
	return Object.prototype.hasOwnProperty.call(map, key) ? map[key] : null;
}

export function saveYamlDraft(input: {
	clusterId: string;
	resource: string;
	namespace: string;
	name: string;
	uid: string;
	resourceVersion: string;
	yaml: string;
}): SaveYamlDraftResult {
	if (!isDraftAllowedResource(input.resource)) {
		return { ok: false, reason: 'forbidden_kind' };
	}
	const clusterId = input.clusterId.trim();
	const namespace = input.namespace.trim();
	const name = input.name.trim();
	const uid = input.uid.trim();
	const resourceVersion = input.resourceVersion.trim();
	if (
		!clusterId ||
		!namespace ||
		namespace === '*' ||
		namespace === '_cluster' ||
		!name ||
		!uid ||
		!resourceVersion
	) {
		return { ok: false, reason: 'invalid_target' };
	}
	if (!input.yaml.trim()) {
		return { ok: false, reason: 'empty' };
	}
	if (utf8ByteLength(input.yaml) > DRAFT_MAX_BYTES) {
		return { ok: false, reason: 'too_large' };
	}

	const key = yamlDraftKey(clusterId, input.resource, namespace, name);
	const draft: YamlDraft = {
		key,
		clusterId,
		resource: input.resource,
		namespace,
		name,
		uid,
		resourceVersion,
		yaml: input.yaml,
		savedAt: Date.now()
	};

	yamlDraftsStore.update((curr) => {
		const next: Record<string, YamlDraft> = { ...curr };
		delete next[key];
		const entries = Object.entries(next).sort((a, b) => a[1].savedAt - b[1].savedAt);
		while (entries.length >= MAX_YAML_DRAFTS) {
			const [oldestKey] = entries.shift()!;
			delete next[oldestKey];
		}
		next[key] = draft;
		return next;
	});

	return { ok: true, draft };
}

export function deleteYamlDraft(
	clusterId: string,
	resource: string,
	namespace: string,
	name: string
): boolean {
	if (!isDraftAllowedResource(resource)) return false;
	const key = yamlDraftKey(clusterId, resource, namespace, name);
	let deleted = false;
	yamlDraftsStore.update((curr) => {
		if (!Object.prototype.hasOwnProperty.call(curr, key)) return curr;
		deleted = true;
		const next = { ...curr };
		delete next[key];
		return next;
	});
	return deleted;
}

export function clearYamlDraftsForTests(): void {
	yamlDraftsStore.set({});
}
