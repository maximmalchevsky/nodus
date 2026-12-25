import type { ResourceTarget } from './types';
import { request } from './client';
import { postAction } from './actionRequest';
import { tr, type AppLocale } from '../i18n';

export type GitOpsAction = 'refresh' | 'sync' | 'reconcile' | 'suspend' | 'resume';

export interface GitOpsItem extends ResourceTarget {
	kind: string;
	provider: 'Argo CD' | 'Flux';
	namespace: string;
	name: string;
	uid: string;
	resourceVersion: string;
	sync: string;
	health: string;
	ready: string;
	revision: string;
	source: string;
	path: string;
	destination: string;
	project: string;
	updated: string;
	suspended: boolean;
	stale: boolean;
	conditions: {type: string; status: string; reason: string; updated: string}[];
	actions: GitOpsAction[];
}

export interface GitOpsResult {
	items: GitOpsItem[];
	installed: string[];
	issues: {kind: string; code: string}[];
}

export function gitOpsActionLabel(action: GitOpsAction, loc: AppLocale) {
	return {
		refresh: tr(loc, 'Запросить обновление', 'Request refresh'),
		sync: tr(loc, 'Синхронизировать', 'Sync'),
		reconcile: tr(loc, 'Запустить сверку', 'Reconcile'),
		suspend: tr(loc, 'Приостановить', 'Suspend'),
		resume: tr(loc, 'Возобновить', 'Resume')
	}[action];
}

const endpoint = (id: string) => '/api/v1/clusters/' + encodeURIComponent(id);

export function listGitOps(clusterId: string, namespace: string, signal: AbortSignal, refresh = false) {
	const params = new URLSearchParams({namespace});
	if (refresh) params.set('refresh', '1');
	return request<GitOpsResult>(endpoint(clusterId) + '/gitops?' + params, {signal});
}

function intent({group, version, resource, namespace, name, uid, resourceVersion}: GitOpsItem, action: GitOpsAction) {
	return {group, version, resource, namespace, name, uid, resourceVersion, action};
}

export function previewGitOps(clusterId: string, item: GitOpsItem, action: GitOpsAction, signal: AbortSignal) {
	return postAction<{previewId: string; expiresAt: string; before: string; after: string}>(
		endpoint(clusterId) + '/resource-actions/gitops/preview', intent(item, action), signal
	);
}

export function commitGitOps(clusterId: string, item: GitOpsItem, action: GitOpsAction, previewId: string, typedName: string, signal: AbortSignal) {
	return postAction<void>(endpoint(clusterId) + '/resource-actions/gitops/commit',
		{intent: intent(item, action), previewId, typedName, confirmed: true}, signal, false);
}
