import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync, tick } from 'svelte';
import ResourceWorkbench from '../lib/components/resources/ResourceWorkbench.svelte';
import ResourceTable, { type ResourceTableView } from '../lib/components/resources/ResourceTable.svelte';
import { api, ApiClientError } from '../lib/api/client';
import * as resourceActions from '../lib/api/resourceActions';
import type { RawResource } from '../lib/api/types';

const transport = vi.hoisted(() => ({
	subscribeResources: vi.fn(() => 'workbench-test-sub'),
	unsubscribe: vi.fn(),
	updateResourceVersion: vi.fn()
}));
vi.mock('../lib/api/websocket', () => ({ getSharedWebSocket: () => transport }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(false),
	forwardPage: () => '/unused'
}));

describe('ResourceWorkbench: Selected Resource Identity & RBAC 403 Preservation', () => {
	let container: HTMLElement;
	const unexpectedFetch = vi.fn<typeof fetch>(() =>
		Promise.reject(new Error('Workbench unit tests must not use real HTTP'))
	);

	beforeEach(() => {
		container = document.createElement('div');
		document.body.appendChild(container);
		vi.restoreAllMocks();
		unexpectedFetch.mockClear();
		vi.stubGlobal('fetch', unexpectedFetch);
		transport.subscribeResources.mockClear();
		transport.unsubscribe.mockClear();
		transport.updateResourceVersion.mockClear();
	});

	afterEach(() => {
		try {
			expect(unexpectedFetch).not.toHaveBeenCalled();
		} finally {
			container.remove();
			vi.restoreAllMocks();
			vi.unstubAllGlobals();
		}
	});

	it('restores table filters, sorting, columns and row focus from the view captured when opening a Pod', async () => {
		const pod: RawResource = {
			apiVersion: 'v1', kind: 'Pod',
			metadata: { name: 'app-crash', namespace: 'apps', uid: 'crash-uid' }
		};
		const otherPod: RawResource = {
			...pod, metadata: { name: 'aux-running', namespace: 'apps', uid: 'running-uid' }
		};
		const onSelect = vi.fn<(resource: RawResource, view: ResourceTableView) => void>();
		const props = { kind: 'pods' as const, items: [pod, otherPod], onSelect };
		const table = mount(ResourceTable, { target: container, props });
		flushSync();

		const filter = container.querySelector<HTMLInputElement>('input[type="search"]')!;
		filter.value = 'app-crash';
		filter.dispatchEvent(new Event('input', { bubbles: true }));
		const restarts = Array.from(container.querySelectorAll<HTMLButtonElement>('th button'))
			.find(button => button.textContent === 'Рестарты')!;
		restarts.click();
		restarts.click();
		container.querySelector<HTMLButtonElement>('#btn-col-settings')!.click();
		flushSync();

		const age = Array.from(container.querySelectorAll<HTMLLabelElement>('.pop-col-item'))
			.find(label => label.textContent?.trim() === 'Возраст')!;
		age.querySelector('input')!.click();
		flushSync();
		container.querySelector<HTMLElement>('.table-container')!.scrollTop = 72;
		const row = container.querySelector<HTMLElement>('[data-resource-row="crash-uid"]')!;
		row.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
		const savedView = onSelect.mock.calls[0]?.[1];
		expect(savedView?.scrollTop).toBe(72);
		await unmount(table);

		const restored = mount(ResourceTable, { target: container, props: { ...props, initialView: savedView } });
		await tick();
		await tick();
		expect(container.querySelector<HTMLInputElement>('input[type="search"]')?.value).toBe('app-crash');
		expect(container.querySelector('th[aria-sort="descending"]')?.textContent?.trim()).toBe('Рестарты');
		expect(Array.from(container.querySelectorAll('th')).some(th => th.textContent?.trim() === 'Возраст')).toBe(false);
		expect(container.querySelector('[data-resource-row="running-uid"]')).toBeNull();
		expect(document.activeElement?.getAttribute('data-resource-row')).toBe('crash-uid');
		await unmount(restored);
	});

	it('should NOT overwrite new selected resource with stale response from previous slower GET', async () => {
		// Mock getAllResources for list
		vi.spyOn(api, 'getAllResources').mockResolvedValue({
			items: [],
			resourceVersion: '10'
		});

		let resolveFirstGet: (val: any) => void = () => {};
		const firstGetPromise = new Promise((resolve) => {
			resolveFirstGet = resolve;
		});

		const firstPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'slow-old-pod', namespace: 'default', uid: 'uid-old' }
		};

		const secondPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'fast-new-pod', namespace: 'default', uid: 'uid-new' }
		};

		// Empty-list completion can legitimately re-evaluate selection before unmount.
		// Match the requested object instead of exhausting one-shot mock responses.
		const getResourceSpy = vi.spyOn(api, 'getResource').mockImplementation(
			(_clusterId, _kind, _namespace, name) =>
				name === firstPod.metadata.name
					? firstGetPromise as Promise<RawResource>
					: Promise.resolve(secondPod)
		);

		// Mount with slow-old-pod
		const app = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'pods',
				selectedItemNamespace: 'default',
				selectedItemName: 'slow-old-pod'
			}
		});

		flushSync();
		expect(getResourceSpy).toHaveBeenCalledTimes(1);

		// Now unmount or switch selected resource to fast-new-pod
		await unmount(app);

		const app2 = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'pods',
				selectedItemNamespace: 'default',
				selectedItemName: 'fast-new-pod'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 60));
		flushSync();

		// fast-new-pod has rendered
		expect(container.textContent).toContain('fast-new-pod');

		// Now resolve the first stale request
		resolveFirstGet(firstPod);
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		// MUST NOT show slow-old-pod!
		expect(container.textContent).toContain('fast-new-pod');
		expect(container.textContent).not.toContain('slow-old-pod');

		await unmount(app2);
	});

	it('should NOT overwrite cached item of same kind/ns when slower in-flight GET resolves later', async () => {
		const cachedPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'cached-pod', namespace: 'default', uid: 'uid-cached' }
		};

		// List returns cachedPod already in items
		vi.spyOn(api, 'getAllResources').mockResolvedValue({
			items: [cachedPod],
			resourceVersion: '20'
		});

		let resolvePendingGet: (val: any) => void = () => {};
		const pendingPromise = new Promise((resolve) => {
			resolvePendingGet = resolve;
		});

		const slowPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'slow-remote-pod', namespace: 'default', uid: 'uid-slow' }
		};

		vi.spyOn(api, 'getResource').mockImplementation(() => pendingPromise as Promise<RawResource>);

		// 1. Mount with slow-remote-pod (triggers pending in-flight GET)
		const app = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'pods',
				selectedItemNamespace: 'default',
				selectedItemName: 'slow-remote-pod'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		// 2. User switches to cached-pod (same kind, same namespace, present in items list)
		await unmount(app);

		const app2 = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'pods',
				selectedItemNamespace: 'default',
				selectedItemName: 'cached-pod'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		expect(container.textContent).toContain('cached-pod');

		// 3. Late resolution of slow-remote-pod promise
		resolvePendingGet(slowPod);
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		// Must remain on cached-pod, never overwritten by late promise
		expect(container.textContent).toContain('cached-pod');
		expect(container.textContent).not.toContain('slow-remote-pod');

		await unmount(app2);
	});

	it('should NOT overwrite deselect (return to table list) when slower in-flight GET resolves later', async () => {
		vi.spyOn(api, 'getAllResources').mockResolvedValue({
			items: [{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'table-pod-1' } }],
			resourceVersion: '30'
		});

		let resolvePendingGet: (val: any) => void = () => {};
		const pendingPromise = new Promise((resolve) => {
			resolvePendingGet = resolve;
		});

		const slowPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'slow-pod-to-cancel', namespace: 'default', uid: 'uid-cancel' }
		};

		vi.spyOn(api, 'getResource').mockImplementation(() => pendingPromise as Promise<RawResource>);

		const app = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'pods',
				selectedItemNamespace: 'default',
				selectedItemName: 'slow-pod-to-cancel'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 20));

		// Deselect: return to list view (selectedItemName is undefined)
		await unmount(app);

		const app2 = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'pods'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		// Table view rendered
		expect(container.textContent).toContain('table-pod-1');

		// Now late resolution
		resolvePendingGet(slowPod);
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		// Table view must remain active, no detail view resurrecting
		expect(container.textContent).toContain('table-pod-1');
		expect(container.querySelector('#detail-view')).toBeNull();

		await unmount(app2);
	});

	it('should preserve 403 Forbidden in detail UI and NOT convert it to 404 Not Found', async () => {
		vi.spyOn(api, 'getAllResources').mockResolvedValue({
			items: [],
			resourceVersion: '10'
		});

		vi.spyOn(api, 'getResource').mockRejectedValue(
			new ApiClientError(403, 'FORBIDDEN', 'Недостаточно прав для чтения Pod secure-pod')
		);

		const app = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'pods',
				selectedItemNamespace: 'kube-system',
				selectedItemName: 'secure-pod'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		// Must show 403 error, NOT 'Объект не найден'
		expect(container.textContent).toContain('403 · Доступ запрещён');
		expect(container.textContent).toContain('get pods в namespace «kube-system»');
		expect(container.textContent).not.toContain('Недостаточно прав для чтения Pod secure-pod');
		expect(container.textContent).not.toContain('Объект не найден');

		await unmount(app);
	});

	it('opens direct detail/rollout URL when cluster-wide LIST returns 403 but namespaced GET succeeds, and preserves list 403 on back', async () => {
		const deployment: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: {
				name: 'app',
				namespace: 'nodus-acceptance',
				uid: 'dep-acceptance-uid',
				generation: 1,
				resourceVersion: '10',
				annotations: { 'deployment.kubernetes.io/revision': '1' }
			},
			spec: {
				replicas: 1,
				template: {
					metadata: { labels: { app: 'app' } },
					spec: { containers: [{ name: 'web', image: 'nginx:1.27' }] }
				}
			},
			status: { observedGeneration: 1, replicas: 1, readyReplicas: 1, availableReplicas: 1 }
		};

		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);
		vi.spyOn(api, 'getAllResources').mockRejectedValue(
			new ApiClientError(403, 'FORBIDDEN', '403: cluster-wide list forbidden')
		);
		vi.spyOn(api, 'getResource').mockResolvedValue(deployment);
		vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [], resourceVersion: '10' });

		const app = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'deployments',
				selectedItemNamespace: 'nodus-acceptance',
				selectedItemName: 'app'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		expect(container.querySelector('#detail-view')).not.toBeNull();
		expect(container.textContent).toContain('app');
		expect(container.textContent).not.toContain('list deployments');
		expect(container.textContent).not.toContain('403: cluster-wide list forbidden');
		expect(transport.subscribeResources).toHaveBeenCalledTimes(1);
		expect(transport.subscribeResources).toHaveBeenCalledWith(
			expect.objectContaining({
				clusterId: 'c1',
				resource: 'deployments',
				namespace: 'nodus-acceptance'
			})
		);

		// Two consecutive MODIFIED events on the same UID must update selectedResource without resubscribing
		const subArgs = (transport.subscribeResources.mock.calls as any[][])[0]?.[0];
		subArgs.onEvent({
			eventType: 'MODIFIED',
			object: {
				...deployment,
				metadata: { ...deployment.metadata, resourceVersion: '11' },
				status: { observedGeneration: 1, replicas: 2, readyReplicas: 1, availableReplicas: 1 }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 10));
		flushSync();
		subArgs.onEvent({
			eventType: 'MODIFIED',
			object: {
				...deployment,
				metadata: { ...deployment.metadata, resourceVersion: '12' },
				status: { observedGeneration: 1, replicas: 3, readyReplicas: 2, availableReplicas: 2 }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 10));
		flushSync();

		expect(transport.subscribeResources).toHaveBeenCalledTimes(1);
		expect(container.textContent).toContain('12');

		await unmount(app);

		// Returning to list view (selectedItemName omitted) still shows the real list 403
		const listApp = mount(ResourceWorkbench, {
			target: container,
			props: {
				clusterId: 'c1',
				resource: 'deployments'
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		expect(container.querySelector('#detail-view')).toBeNull();
		expect(container.textContent).toContain('403 · Доступ запрещён');
		expect(container.textContent).toContain('list deployments во всех namespace (*)');
		expect(container.textContent).not.toContain('403: cluster-wide list forbidden');

		await unmount(listApp);
	});
});

// Telemetry lifecycle is covered separately; this suite makes no network calls.
vi.mock(import('../lib/api/telemetry'), async original => ({
	...await original(),
	getMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', usage: {}, partial: true }),
	getNodesMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', items: [] }),
	getPodsMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', items: [] })
}));
