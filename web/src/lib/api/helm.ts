import { request } from './client';
import { postAction } from './actionRequest';

export type HelmAction = 'rollback' | 'uninstall';
export type HelmChartAction = 'install' | 'upgrade';
export type HelmAnyAction = HelmAction | HelmChartAction;

export const HELM_MAX_CHART_BYTES = 1024 * 1024;
export const HELM_MAX_VALUES_BYTES = 64 * 1024;

export interface HelmIdentity {
	namespace: string;
	name: string;
	revision: number;
	uid: string;
	resourceVersion: string;
}

export interface HelmChartPayload {
	chartBase64: string;
	valuesYaml: string;
}

export interface HelmRelease extends HelmIdentity {
	chart: string;
	chartVersion: string;
	appVersion: string;
	status: string;
	updated: string;
}

export function helmPath(clusterId: string, namespace?: string, name?: string) {
	const list = '/c/' + encodeURIComponent(clusterId) + '/helm';
	return namespace && name ? list + '/' + encodeURIComponent(namespace) + '/' + encodeURIComponent(name) : list;
}

const endpoint = (id: string) => '/api/v1/clusters/' + encodeURIComponent(id);
const identity = ({namespace, name, revision, uid, resourceVersion}: HelmIdentity): HelmIdentity =>
	({namespace, name, revision, uid, resourceVersion});

export function installIdentity(namespace: string, name: string): HelmIdentity {
	return {namespace, name, revision: 0, uid: '', resourceVersion: ''};
}

export function listHelm(clusterId: string, namespace: string, signal: AbortSignal) {
	return request<{items: HelmRelease[]; skipped: number; actions: boolean}>(
		endpoint(clusterId) + '/helm?namespace=' + encodeURIComponent(namespace), {signal}
	);
}

export function getHelmHistory(clusterId: string, namespace: string, name: string, signal: AbortSignal) {
	return request<{items: HelmRelease[]; actions: boolean}>(
		endpoint(clusterId) + '/helm/' + encodeURIComponent(namespace) + '/' + encodeURIComponent(name), {signal}
	);
}

export function revealHelm(clusterId: string, release: HelmRelease, section: 'values' | 'manifest', signal: AbortSignal) {
	return postAction<{yaml: string}>(endpoint(clusterId) + '/helm/reveal',
		{release: identity(release), section, confirm: true}, signal);
}

function intent(action: HelmAction, current: HelmRelease, target: HelmRelease | null) {
	return {action, current: identity(current), target: target ? identity(target) : null};
}

function chartIntent(action: HelmChartAction, current: HelmIdentity, payload: HelmChartPayload) {
	return {
		action,
		current: identity(current),
		target: null,
		chartBase64: payload.chartBase64,
		valuesYaml: payload.valuesYaml
	};
}

export function previewHelm(clusterId: string, action: HelmAction, current: HelmRelease, target: HelmRelease | null, signal: AbortSignal) {
	return postAction<{previewId: string; expiresAt: string}>(endpoint(clusterId) + '/resource-actions/helm/preview',
		intent(action, current, target), signal);
}

export function commitHelm(clusterId: string, action: HelmAction, current: HelmRelease, target: HelmRelease | null, previewId: string, typedName: string, signal: AbortSignal) {
	return postAction<void>(endpoint(clusterId) + '/resource-actions/helm/commit',
		{intent: intent(action,current,target), previewId, typedName, confirmed: true}, signal, false);
}

export function previewHelmChart(clusterId: string, action: HelmChartAction, current: HelmIdentity, payload: HelmChartPayload, signal: AbortSignal) {
	return postAction<{previewId: string; expiresAt: string}>(endpoint(clusterId) + '/resource-actions/helm/preview',
		chartIntent(action, current, payload), signal);
}

export function commitHelmChart(clusterId: string, action: HelmChartAction, current: HelmIdentity, payload: HelmChartPayload, previewId: string, typedName: string, signal: AbortSignal) {
	return postAction<void>(endpoint(clusterId) + '/resource-actions/helm/commit',
		{intent: chartIntent(action, current, payload), previewId, typedName, confirmed: true}, signal, false);
}
