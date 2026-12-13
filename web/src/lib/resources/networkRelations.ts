import { get } from 'svelte/store';
import { ApiClientError, request } from '../api/client';
import type { RawResource } from '../api/types';
import { fetchBoundedNamespaceResources, formatRelationError } from './deploymentRelations';
import { fields } from './podDiagnostics';
import { resourceReferencePath } from './resourceLinks';
import { localeStore, tr, type AppLocale } from '../i18n';

type EndpointState = 'ready' | 'not-ready' | 'terminating' | 'unknown';

interface EndpointEvidence {
	pods: Record<string, EndpointState>;
	truncated: boolean;
	publishNotReadyAddresses: boolean;
}

export function serviceSelector(service: RawResource): [string, string][] {
	const entries = Object.entries(fields(service.spec?.selector));
	if (service.spec?.type === 'ExternalName' ||
		entries.some(([key, value]) => !key || typeof value !== 'string')) return [];
	return entries as [string, string][];
}

export function selectedServicePods(service: RawResource, pods: RawResource[]) {
	const selector = serviceSelector(service);
	const namespace = service.metadata.namespace;
	if (!selector.length || !namespace) return [];
	return pods.filter((pod) =>
		pod.metadata.namespace === namespace &&
		selector.every(([key, value]) =>
			Object.hasOwn(pod.metadata.labels ?? {}, key) && pod.metadata.labels?.[key] === value
		)
	);
}

export function serviceEndpointLabel(
	evidence: EndpointEvidence | undefined,
	uid?: string,
	loc: AppLocale = get(localeStore)
) {
	if (!evidence || evidence.truncated || !uid) {
		return { text: tr(loc, 'Неизвестно', 'Unknown'), tone: 'status-muted' };
	}
	const state = Object.hasOwn(evidence.pods, uid) ? evidence.pods[uid] : undefined;
	switch (state) {
		case 'ready': return evidence.publishNotReadyAddresses
			? { text: tr(loc, 'Опубликован', 'Published'), tone: 'status-muted' }
			: { text: tr(loc, 'Готов', 'Ready'), tone: 'status-running' };
		case 'not-ready': return { text: tr(loc, 'Не готов', 'Not ready'), tone: 'status-warn' };
		case 'terminating': return { text: tr(loc, 'Завершается', 'Terminating'), tone: 'status-warn' };
		case 'unknown': return { text: tr(loc, 'Неизвестно', 'Unknown'), tone: 'status-muted' };
		default: return { text: tr(loc, 'Нет endpoint', 'No endpoint'), tone: 'status-muted' };
	}
}

function endpointError(error: unknown, loc: AppLocale = get(localeStore)) {
	if (error instanceof ApiClientError && error.code === 'ENDPOINT_SLICES_UNAVAILABLE') {
		return tr(loc, 'API EndpointSlice недоступен в этом кластере.', 'EndpointSlice API is unavailable in this cluster.');
	}
	if (error instanceof ApiClientError && error.status === 409) {
		return tr(loc, 'Service был заменён. Откройте его карточку заново.', 'Service was replaced. Re-open its inspector.');
	}
	return formatRelationError(error, 'EndpointSlice', loc).message;
}

export async function loadServiceRelations(
	clusterId: string,
	service: RawResource,
	signal: AbortSignal,
	loc: AppLocale = get(localeStore)
) {
	const { name, namespace, uid } = service.metadata;
	if (!namespace || !uid) throw new Error('Missing Service identity');
	const path = [clusterId, namespace, name].map(encodeURIComponent);
	const [pods, endpoints] = await Promise.allSettled([
		fetchBoundedNamespaceResources(clusterId, 'pods', namespace, signal),
		request<EndpointEvidence>(
			`/api/v1/clusters/${path[0]}/service-endpoints/${path[1]}/${path[2]}?${new URLSearchParams({ uid })}`,
			{ signal }
		)
	]);
	const selected = pods.status === 'fulfilled' ? selectedServicePods(service, pods.value.items) : [];
	return {
		pods: selected.sort((a, b) => a.metadata.name.localeCompare(b.metadata.name)),
		podsIncomplete: pods.status === 'fulfilled' && pods.value.truncated,
		podsError: pods.status === 'rejected' ? formatRelationError(pods.reason, 'Pods').message : '',
		endpoints: endpoints.status === 'fulfilled' ? endpoints.value : undefined,
		endpointError: endpoints.status === 'rejected' ? endpointError(endpoints.reason, loc) : ''
	};
}

const asText = (value: unknown) => typeof value === 'string' ? value : '';

function ingressBackend(clusterId: string, namespace: string | undefined, backend: unknown) {
	const entry = fields(backend);
	const service = fields(entry.service);
	const name = asText(service.name);
	const port = fields(service.port);
	if (name) {
		return {
			backend: name,
			href: resourceReferencePath(clusterId, { apiVersion: 'v1', kind: 'Service', name }, namespace),
			port: asText(port.name) || (typeof port.number === 'number' && port.number > 0 ? String(port.number) : '')
		};
	}
	const resource = fields(entry.resource);
	const backendName = [asText(resource.kind), asText(resource.name)].filter(Boolean).join(' / ');
	return { backend: backendName, href: null, port: '' };
}

export function ingressRelations(clusterId: string, ingress: RawResource) {
	const { namespace } = ingress.metadata;
	const rows = [];
	const rules = ingress.spec?.rules;
	if (Array.isArray(rules)) {
		for (const rule of rules) {
			const { host, http } = fields(rule);
			const paths = fields(http).paths;
			if (!Array.isArray(paths)) continue;
			for (const path of paths) {
				const entry = fields(path);
				rows.push({
					host: asText(host),
					path: asText(entry.path),
					pathType: asText(entry.pathType),
					defaultBackend: false,
					...ingressBackend(clusterId, namespace, entry.backend)
				});
			}
		}
	}
	if (ingress.spec?.defaultBackend) {
		rows.push({
			host: '', path: '', pathType: '', defaultBackend: true,
			...ingressBackend(clusterId, namespace, ingress.spec.defaultBackend)
		});
	}
	return rows;
}
