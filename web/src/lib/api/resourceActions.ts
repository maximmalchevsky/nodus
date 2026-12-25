import { get } from 'svelte/store';
import { ensureSession, request } from './client';
import type { ResourceKind } from './types';
import { localeStore, tr, type AppLocale } from '../i18n';

export type ActionKind = 'create' | 'edit' | 'delete' | 'scale' | 'restart';
export type ActionResource = 'deployments' | 'statefulsets' | 'services' | 'configmaps';
export interface ResourceActionIntent {
	action: ActionKind;
	resource: ActionResource;
	namespace: string;
	name: string;
	yaml?: string;
	replicas?: number;
	expectedUid?: string;
	expectedResourceVersion?: string;
}
export interface ResourceActionPreview {
	previewId: string;
	expiresAt: string;
	target: {clusterId: string; resource: ActionResource; kind: string; namespace: string; name: string};
	effect: string;
	before?: unknown;
	after?: unknown;
}

export function isActionResource(resource: ResourceKind): resource is ActionResource {
	return resource === 'deployments' || resource === 'statefulsets' || resource === 'services' || resource === 'configmaps';
}

export function actionsFor(resource: ActionResource): ActionKind[] {
	return resource === 'deployments' || resource === 'statefulsets'
		? ['edit', 'scale', 'restart', 'delete']
		: ['edit', 'delete'];
}

export const actionLabels: Record<ActionKind, string> = {
	create: 'Создать из YAML', edit: 'Редактировать YAML', delete: 'Удалить',
	scale: 'Масштабировать', restart: 'Перезапустить'
};

const actionLabelsEn: Record<ActionKind, string> = {
	create: 'Create from YAML', edit: 'Edit YAML', delete: 'Delete',
	scale: 'Scale', restart: 'Restart'
};

export function getActionLabel(action: ActionKind, loc: AppLocale = get(localeStore)): string {
	return loc === 'en' ? actionLabelsEn[action] : actionLabels[action];
}

export async function resourceActionsEnabled(signal?: AbortSignal): Promise<boolean> {
	return (await request<{resourceActions: boolean}>('/api/v1/capabilities', {signal})).resourceActions === true;
}

function actionRequest<T>(clusterId: string, operation: 'preview' | 'commit', body: unknown, signal?: AbortSignal): Promise<T> {
	return request<T>(`/api/v1/clusters/${encodeURIComponent(clusterId)}/resource-actions/${operation}`, {
		method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body), signal
	}, true, true); // Requires CSRF; bypass the client's generic automatic retry.
}

export async function previewResourceAction(clusterId: string, intent: ResourceActionIntent, signal?: AbortSignal): Promise<ResourceActionPreview> {
	// A new preview can bootstrap an expired session. A commit must never retry.
	await ensureSession(true);
	signal?.throwIfAborted();
	return actionRequest(clusterId, 'preview', intent, signal);
}

export function commitResourceAction(clusterId: string, previewId: string, intent: ResourceActionIntent, typedName?: string): Promise<{accepted: boolean}> {
	return actionRequest(clusterId, 'commit', {previewId, intent, confirmed: true, typedName});
}
