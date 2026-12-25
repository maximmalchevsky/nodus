import { ensureSession, request } from './client';
import { targetPath } from './discovery';
import type { ResourceTarget } from './types';

export interface CustomDefinition {
	group: string;
	resource: string;
	kind: string;
	namespaced: boolean;
	versions: { name: string; served: boolean; storage: boolean; schema?: Record<string, unknown> }[];
}

export interface CustomIntent {
	action: 'create' | 'edit' | 'delete';
	name: string;
	namespace: string;
	yaml: string;
	uid: string;
	resourceVersion: string;
}

export const definitionsTarget = {
	group: 'apiextensions.k8s.io', version: 'v1', resource: 'customresourcedefinitions'
};

export function getCustomDefinition(clusterId: string, name: string, signal?: AbortSignal) {
	return request<CustomDefinition>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/custom-definitions/${encodeURIComponent(name)}`, { signal }
	);
}

function action<T>(clusterId: string, target: ResourceTarget, op: 'preview' | 'commit', body: unknown, signal: AbortSignal) {
	const url = `/api/v1/clusters/${encodeURIComponent(clusterId)}/resource-actions/custom/${targetPath(target)}/${op}`;
	return request<T>(url, {
		method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal
	}, true, true); // Never replay a mutation on an expired session.
}

export async function previewCustomResource(clusterId: string, target: ResourceTarget, body: CustomIntent, signal: AbortSignal) {
	await ensureSession(true);
	signal.throwIfAborted();
	return action<{ previewId: string; before: string; after: string }>(clusterId, target, 'preview', body, signal);
}

export function commitCustomResource(clusterId: string, target: ResourceTarget, intent: CustomIntent, previewId: string, signal: AbortSignal, typedName?: string) {
	return action<void>(clusterId, target, 'commit', { intent, previewId, confirmed: true, typedName }, signal);
}
