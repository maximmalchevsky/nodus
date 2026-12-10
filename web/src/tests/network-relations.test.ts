import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import * as client from '../lib/api/client';
import type { RawResource, ResourceListResponse } from '../lib/api/types';
import OverviewTab from '../lib/components/inspector/OverviewTab.svelte';
import Harness from './ComponentHarness.svelte';
import { ingressRelations, selectedServicePods, serviceEndpointLabel } from '../lib/resources/networkRelations';

function service(uid = 'svc-1'): RawResource {
	return {
		apiVersion: 'v1', kind: 'Service', metadata: { name: 'web', namespace: 'apps', uid },
		spec: { selector: { app: 'web', version: 'v1' } }
	};
}

function pod(uid: string, version = 'v1', namespace = 'apps'): RawResource {
	return {
		apiVersion: 'v1', kind: 'Pod',
		metadata: { name: uid, uid, namespace, labels: { app: 'web', version } }
	};
}

let target: HTMLElement | undefined;
let view: ReturnType<typeof Harness> | undefined;

afterEach(async () => {
	if (view) await unmount(view);
	view = undefined;
	target?.remove();
	vi.restoreAllMocks();
});

it('matches the complete selector in the Service namespace and never selects all Pods', () => {
	const selected = pod('current');
	const list = [selected, pod('wrong-label', 'v2'), pod('wrong-namespace', 'v1', 'other')];
	expect(selectedServicePods(service(), list)).toEqual([selected]);
	expect(selectedServicePods({ ...service(), spec: {} }, list)).toEqual([]);
	expect(selectedServicePods({ ...service(), spec: { ...service().spec, type: 'ExternalName' } }, list)).toEqual([]);
});

it('labels observations without borrowing endpoint evidence from a replaced Pod', () => {
	const evidence = { pods: { 'old-uid': 'ready', waiting: 'not-ready', deleting: 'terminating', absent: 'unknown' } as const, truncated: false, publishNotReadyAddresses: false };
	expect(serviceEndpointLabel(evidence, 'old-uid').text).toBe('Готов');
	expect(serviceEndpointLabel(evidence, 'new-uid').text).toBe('Нет endpoint');
	expect(serviceEndpointLabel(evidence, 'waiting').text).toBe('Не готов');
	expect(serviceEndpointLabel(evidence, 'deleting').text).toBe('Завершается');
	expect(serviceEndpointLabel(evidence, 'absent').text).toBe('Неизвестно');
	expect(serviceEndpointLabel({ ...evidence, publishNotReadyAddresses: true }, 'old-uid').text).toBe('Опубликован');
	expect(serviceEndpointLabel({ ...evidence, truncated: true }, 'old-uid').text).toBe('Неизвестно');
	expect(serviceEndpointLabel(undefined, 'old-uid').text).toBe('Неизвестно');
});

it('keeps individual Ingress paths, named and numbered ports, and the default backend', () => {
	const ingress: RawResource = {
		apiVersion: 'networking.k8s.io/v1', kind: 'Ingress', metadata: { name: 'front', namespace: 'apps' },
		spec: {
			rules: [
				{ host: 'web.example.test', http: { paths: [
					{ path: '/api', pathType: 'Prefix', backend: { service: { name: 'web', port: { name: 'https' } } } },
					{ path: '/assets', pathType: 'Exact', backend: { resource: { apiGroup: 'example.test', kind: 'Storage', name: 'assets' } } }
				] } },
				{ http: { paths: [{ path: '/', backend: { service: { name: 'fallback', port: { number: 8080 } } } }] } }
			],
			defaultBackend: { service: { name: 'default-backend', port: { number: 80 } } }
		}
	};
	expect(ingressRelations('c1', ingress)).toEqual([
		{ host: 'web.example.test', path: '/api', pathType: 'Prefix', defaultBackend: false, backend: 'web', port: 'https', href: '/c/c1/resources/services/apps/web' },
		{ host: 'web.example.test', path: '/assets', pathType: 'Exact', defaultBackend: false, backend: 'Storage / assets', port: '', href: null },
		{ host: '', path: '/', pathType: '', defaultBackend: false, backend: 'fallback', port: '8080', href: '/c/c1/resources/services/apps/fallback' },
		{ host: '', path: '', pathType: '', defaultBackend: true, backend: 'default-backend', port: '80', href: '/c/c1/resources/services/apps/default-backend' }
	]);
	expect(ingressRelations('c1', { ...ingress, spec: {} })).toEqual([]);
});

it('keeps selector results on a 403 and discards results from a replaced Service', async () => {
	let resolveOld!: (page: ResourceListResponse) => void;
	const old = new Promise<ResourceListResponse>((resolve) => { resolveOld = resolve; });
	const list = vi.spyOn(client.api, 'getResourcesPage')
		.mockImplementationOnce(() => old)
		.mockResolvedValue({ items: [pod('visible-pod')], resourceVersion: '2' });
	vi.spyOn(client, 'request').mockRejectedValue(new client.ApiClientError(403, 'FORBIDDEN', 'raw upstream message'));
	target = document.createElement('div');
	document.body.append(target);
	view = mount(Harness, { target, props: { component: OverviewTab, initial: { clusterId: 'c1', kind: 'services', resource: service() } } });
	flushSync();
	const firstSignal = list.mock.calls[0]?.[4];
	expect(firstSignal?.aborted).toBe(false);
	view.update({ resource: service('replaced') });
	flushSync();
	await vi.waitFor(() => {
		expect(firstSignal?.aborted).toBe(true);
		expect(target?.textContent).toContain('403 Forbidden');
		expect(target?.textContent).toContain('Неизвестно');
		expect(target?.querySelector('a[href="/c/c1/resources/pods/apps/visible-pod"]')).not.toBeNull();
	});
	resolveOld({ items: [pod('stale-pod')], resourceVersion: '1' });
	await old;
	flushSync();
	expect(target.textContent).not.toContain('stale-pod');
	expect(target.textContent).not.toContain('raw upstream message');
});
