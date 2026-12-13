import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ComponentHarness from './ComponentHarness.svelte';
import ResourceWorkbench from '../lib/components/resources/ResourceWorkbench.svelte';
import RowContextMenu from '../lib/components/common/RowContextMenu.svelte';
import { api, ApiClientError } from '../lib/api/client';
import * as resourceActions from '../lib/api/resourceActions';
import type { RawResource } from '../lib/api/types';

const unexpectedFetch = vi.fn<typeof fetch>((input) =>
	Promise.reject(new Error(`stage2 tests must not hit real HTTP: ${String(input)}`))
);

const mocks = vi.hoisted(() => ({
	goto: vi.fn().mockResolvedValue(undefined),
	subscribeResources: vi.fn((_cfg: any) => 'wb-sub-1'),
	unsubscribe: vi.fn((_id: string) => {}),
	updateResourceVersion: vi.fn(),
	page: {
		params: { id: 'c1', resource: 'pods', namespace: undefined as string | undefined, name: undefined as string | undefined },
		url: new URL('http://localhost/c/c1/resources/pods'),
		state: {} as Record<string, any>
	}
}));

vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('$app/state', () => ({ page: mocks.page }));
vi.mock('../lib/api/websocket', () => ({ getSharedWebSocket: () => mocks }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(true),
	forwardPage: () => '/pf'
}));
vi.mock(import('../lib/api/telemetry'), async (original) => ({
	...(await original()),
	getMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-12-13T10:00:00Z', window: '30s', usage: {}, partial: true }),
	getNodesMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-12-13T10:00:00Z', window: '30s', items: [] }),
	getPodsMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-12-13T10:00:00Z', window: '30s', items: [] }),
	getPreviousLogs: vi.fn().mockResolvedValue({ text: 'prev log line', truncated: false })
}));

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => (data.has(key) ? data.get(key)! : null),
		setItem: (key: string, value: string) => {
			data.set(key, String(value));
		},
		removeItem: (key: string) => {
			data.delete(key);
		},
		clear: () => data.clear()
	};
}

describe('Stage 2: Side Inspector, Fullscreen Toggle, Esc & RowContextMenu', () => {
	let container: HTMLDivElement;
	let app: Record<string, any> | undefined;
	let watchSubs: Array<{ id: string; cfg: any; active: boolean }>;

	const pods: RawResource[] = [
		{
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'api-1', namespace: 'apps', uid: 'uid-1', resourceVersion: '10' },
			spec: { containers: [{ name: 'api', image: 'ghcr.io/nodus/api:v1' }] },
			status: { phase: 'Running', containerStatuses: [{ name: 'api', ready: true, state: { running: {} } }] }
		},
		{
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'api-2', namespace: 'apps', uid: 'uid-2', resourceVersion: '11' },
			spec: { containers: [{ name: 'api', image: 'ghcr.io/nodus/api:v1' }] },
			status: { phase: 'Running', containerStatuses: [{ name: 'api', ready: true, state: { running: {} } }] }
		}
	];

	beforeEach(() => {
		container = document.createElement('div');
		document.body.append(container);
		unexpectedFetch.mockClear();
		vi.stubGlobal('fetch', unexpectedFetch);
		vi.stubGlobal('localStorage', memoryStorage());
		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockImplementation((q: string) => ({
				matches: q.includes('min-width: 961px'),
				media: q,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			}))
		);
		mocks.goto.mockClear();
		watchSubs = [];
		mocks.subscribeResources.mockReset().mockImplementation((cfg: any) => {
			const id = `wb-sub-${watchSubs.length + 1}`;
			watchSubs.push({ id, cfg, active: true });
			return id;
		});
		mocks.unsubscribe.mockReset().mockImplementation((id: string) => {
			const sub = watchSubs.find((s) => s.id === id);
			if (sub) sub.active = false;
		});
		vi.spyOn(api, 'getAllResources').mockImplementation(async (_c, kind) => ({
			items: kind === 'namespaces' ? [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } }] : pods,
			resourceVersion: '20'
		}));
		vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [], resourceVersion: '1' });
		vi.spyOn(api, 'getResource').mockResolvedValue(pods[0]);
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);
	});

	afterEach(async () => {
		try {
			expect(unexpectedFetch).not.toHaveBeenCalled();
		} finally {
			if (app) await unmount(app);
			app = undefined;
			container.remove();
			vi.restoreAllMocks();
			vi.unstubAllGlobals();
		}
	});

	it('renders wide split inspector, supports resize & fullscreen toggle, arrow row nav, and Esc focus restore', async () => {
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: 'apps', name: 'api-1' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods/apps/api-1');
		vi.spyOn(api, 'getResource').mockImplementation(async (_c, _k, _ns, n) =>
			n === 'api-2' ? pods[1] : pods[0]
		);

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'pods', selectedItemNamespace: 'apps', selectedItemName: 'api-1' }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		const listPane = container.querySelector<HTMLElement>('.workbench-list-pane')!;
		const resizer = container.querySelector<HTMLButtonElement>('.workbench-resizer')!;
		const inspectorPane = container.querySelector<HTMLElement>('.workbench-inspector-pane')!;
		expect(listPane.style.display).not.toBe('none');
		expect(resizer).not.toBeNull();
		expect(inspectorPane.classList.contains('fullscreen')).toBe(false);
		expect(container.querySelector('[data-resource-row="uid-1"]')?.classList.contains('selected')).toBe(true);
		expect(container.querySelector('#detail-view h1')?.textContent?.trim()).toBe('api-1');

		// Keyboard arrow move across table rows selects next row sequentially and updates URL + focus
		const row1 = container.querySelector<HTMLTableRowElement>('[data-resource-row="uid-1"]')!;
		const row2 = container.querySelector<HTMLTableRowElement>('[data-resource-row="uid-2"]')!;
		row1.focus();
		row1.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
		flushSync();
		await tick();
		expect(document.activeElement).toBe(row2);
		expect(String(mocks.goto.mock.calls.at(-1)?.[0])).toContain('/c/c1/resources/pods/apps/api-2');
		// Sync parent route props and confirm Inspector updates cleanly while focus stays on row2
		(app as any).update({ selectedItemNamespace: 'apps', selectedItemName: 'api-2' });
		flushSync();
		await tick();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();
		expect(container.querySelector('#detail-view h1')?.textContent?.trim()).toBe('api-2');
		const liveRow2 = container.querySelector<HTMLTableRowElement>('[data-resource-row="uid-2"]')!;
		expect(liveRow2.getAttribute('aria-selected')).toBe('true');
		expect(liveRow2).toBe(row2);
		expect(document.activeElement).toBe(row2);
		// Ensure table list did NOT reload/remount when only selection changed
		expect(vi.mocked(api.getAllResources).mock.calls.filter((c) => c[1] === 'pods')).toHaveLength(1);

		// Keyboard width adjustment on resizer persists
		resizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
		flushSync();
		expect(Number(localStorage.getItem('nodus_inspector_width'))).toBeGreaterThan(540);

		// Toggle fullscreen hides list pane cleanly while keeping DOM intact
		const fullBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Развернуть на весь экран"]')!;
		fullBtn.click();
		flushSync();
		expect(inspectorPane.classList.contains('fullscreen')).toBe(true);
		expect(listPane.style.display).toBe('none');

		// Restore side split pane
		container.querySelector<HTMLButtonElement>('button[aria-label="Вернуть боковую панель"]')!.click();
		flushSync();
		expect(listPane.style.display).not.toBe('none');

		// Pressing Escape invokes handleInspectorClose -> goto back to list
		window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
		await tick();
		expect(mocks.goto).toHaveBeenCalled();
		const targetUrl = String(mocks.goto.mock.calls.at(-1)?.[0]);
		expect(targetUrl).toContain('/c/c1/resources/pods');
		expect(targetUrl).not.toContain('api-1');
		expect(targetUrl).not.toContain('api-2');
	});

	it('avoids inheriting previous logs or unsupported port-forward in RowContextMenu', async () => {
		const podB: RawResource = {
			...pods[1],
			spec: { containers: [{ name: 'worker', ports: [{ containerPort: 9090, protocol: 'TCP' }] }] }
		};
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [pods[0], podB], resourceVersion: '30' });
		vi.spyOn(api, 'getResource').mockImplementation(async (_c, _k, _ns, n) => (n === 'api-2' ? podB : pods[0]));
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(true);

		mocks.page.params = { id: 'c1', resource: 'pods', namespace: 'apps', name: 'api-1' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods/apps/api-1?tab=logs&container=api&logMode=previous');

		const mounted = (await import('svelte')).mount;
		const Harness = (await import('./ComponentHarness.svelte')).default;
		app = mounted(Harness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'pods', selectedItemNamespace: 'apps', selectedItemName: 'api-1' }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		expect(container.querySelector('#detail-view h1')?.textContent?.trim()).toBe('api-1');

		// Update route props to api-2 -> Inspector reflects api-2 cleanly
		(app as any).update({ selectedItemNamespace: 'apps', selectedItemName: 'api-2' });
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();
		expect(container.querySelector('#detail-view h1')?.textContent?.trim()).toBe('api-2');

		// Pod view has read-only discovery (no write Create button)
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);

		// Open RowContextMenu on Pod A (no ports) -> Port-forward must NOT be shown
		const menuBtnA = container.querySelector<HTMLButtonElement>('[data-resource-row="uid-1"] .row-menu-btn')!;
		menuBtnA.click();
		flushSync();
		expect(container.textContent).not.toContain('Port-forward');
		window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		flushSync();

		// Open RowContextMenu on Pod B (has TCP port) -> Port-forward shown; Bottom logs uses default container + current mode!
		const menuBtnB = container.querySelector<HTMLButtonElement>('[data-resource-row="uid-2"] .row-menu-btn')!;
		menuBtnB.click();
		flushSync();
		const menuText = container.querySelector('[role="menu"]')?.textContent || '';
		expect(menuText).toContain('Port-forward');
		const bottomLogsBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find(
			(b) => b.textContent?.includes('Логи в нижней панели')
		)!;
		bottomLogsBtn.click();
		flushSync();

		const { activeBottomDock } = await import('../lib/stores/bottomDock');
		let dockState: any;
		activeBottomDock.subscribe((v) => (dockState = v))();
		const bTab = dockState?.tabs?.find((t: any) => t.title === 'api-2');
		expect(bTab).toBeDefined();
		expect(bTab.logMode).toBe('current');
		expect(bTab.container).toBeUndefined();
	});

	it.each(['refresh', 'resync'])('rechecks a missing selection once after %s without a DELETED event', async (trigger) => {
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: 'apps', name: 'api-1' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods/apps/api-1');
		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'pods', selectedItemNamespace: 'apps', selectedItemName: 'api-1' }
			}
		});
		await vi.waitFor(() => {
			expect(container.querySelector('[data-resource-row="uid-1"]')).not.toBeNull();
			expect(container.querySelector('#detail-view h1')?.textContent).toContain('api-1');
		});

		vi.mocked(api.getAllResources).mockResolvedValue({ items: [pods[1]], resourceVersion: '21' });
		const get = vi.mocked(api.getResource).mockClear()
			.mockRejectedValue(new ApiClientError(404, 'NOT_FOUND', 'Pod no longer exists'));
		if (trigger === 'refresh') {
			container.querySelector<HTMLButtonElement>('button[aria-label="Обновить список"]')!.click();
		} else {
			watchSubs.find((s) => s.active && s.cfg.resource === 'pods')!.cfg.onResync();
		}
		await vi.waitFor(() => expect(container.querySelector('[data-resource-row="uid-1"]')).toBeNull());
		await tick();
		expect(container.querySelector('#detail-view')).toBeNull();
		expect(container.textContent).toContain('Объект не найден');
		expect(get).toHaveBeenCalledTimes(1);

		const watch = watchSubs.find((s) => s.active && s.cfg.resource === 'pods')!.cfg;
		watch.onEvent({ eventType: 'MODIFIED', object: pods[1] });
		await tick();
		expect(get).toHaveBeenCalledTimes(1);
		const recreated = { ...pods[0], metadata: { ...pods[0].metadata, uid: 'uid-new', resourceVersion: '22' } };
		watch.onEvent({ eventType: 'ADDED', object: recreated });
		await tick();
		expect(container.querySelector('[data-resource-row="uid-new"]')?.getAttribute('aria-selected')).toBe('true');
		expect(container.querySelector('#detail-view h1')?.textContent).toContain('api-1');
	});

	it('enables Create in split view for writable resources and closes stale write dialog on UID change', async () => {
		const dep1: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'dep-1', namespace: 'apps', uid: 'dep-uid-1', resourceVersion: '10' },
			spec: { replicas: 2, selector: { matchLabels: { app: 'dep-1' } }, template: { spec: { containers: [{ name: 'web', image: 'nginx' }] } } },
			status: { replicas: 2, readyReplicas: 2 }
		};
		const dep1Recreated: RawResource = {
			...dep1,
			metadata: { ...dep1.metadata, uid: 'dep-uid-new', resourceVersion: '20' }
		};
		let phase = 1;
		vi.spyOn(api, 'getAllResources').mockImplementation(async (_c, kind) => {
			if (kind === 'namespaces') {
				return { items: [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } }], resourceVersion: '1' };
			}
			return { items: [phase === 1 ? dep1 : dep1Recreated], resourceVersion: phase === 1 ? '10' : '20' };
		});
		vi.spyOn(api, 'getResource').mockImplementation(async () => (phase === 1 ? dep1 : dep1Recreated));
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(true);

		if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
			HTMLDialogElement.prototype.showModal = function () {
				this.setAttribute('open', '');
			};
			HTMLDialogElement.prototype.close = function () {
				this.removeAttribute('open');
			};
		}

		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: 'apps', name: 'dep-1' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments/apps/dep-1');

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'deployments', selectedItemNamespace: 'apps', selectedItemName: 'dep-1' }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		const createBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find((b) =>
			b.textContent?.includes('Создать из YAML')
		)!;
		expect(createBtn).toBeDefined();
		createBtn.click();
		flushSync();
		expect(container.querySelector('dialog')).not.toBeNull();
		container.querySelector<HTMLButtonElement>('dialog button')?.click();
		flushSync();

		const delBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('#detail-view button')).find((b) =>
			b.textContent?.includes('Удалить')
		)!;
		expect(delBtn).toBeDefined();
		delBtn.click();
		flushSync();
		expect(container.querySelector('dialog')).not.toBeNull();

		phase = 2;
		container.querySelector<HTMLButtonElement>('button[aria-label="Обновить список"]')!.click();
		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();
		expect(container.querySelector('dialog')).toBeNull();
	});

	it('renders RowContextMenu filtered by resource capabilities with full keyboard menu nav and confirmations', async () => {
		const triggerBtn = document.createElement('button');
		document.body.append(triggerBtn);
		triggerBtn.focus();

		const onOpenTab = vi.fn();
		const onWriteAction = vi.fn();
		const onClose = vi.fn();

		const menuHost = document.createElement('div');
		document.body.append(menuHost);

		// ConfigMap must NOT include Pod/Deployment logs items
		const cm: RawResource = {
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: { name: 'cfg-1', namespace: 'apps', uid: 'cm-uid' }
		};
		app = mount(RowContextMenu, {
			target: menuHost,
			props: {
				item: cm,
				kind: 'configmaps',
				anchor: { x: 100, y: 120, triggerEl: triggerBtn },
				canPortForward: false,
				writeActions: ['delete'],
				onOpenTab,
				onWriteAction,
				onClose
			}
		});
		flushSync();
		await tick();

		expect(menuHost.textContent).not.toContain('Логи');
		expect(menuHost.textContent).not.toContain('Port-forward');
		expect(menuHost.textContent).toContain('Удалить');

		const items = Array.from(menuHost.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'));
		expect(document.activeElement).toBe(items[0]);
		menuHost.querySelector<HTMLElement>('[role="menu"]')!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'End', bubbles: true })
		);
		expect(document.activeElement).toBe(items.at(-1));

		// Clicking Delete invokes write confirmation callback
		items.at(-1)!.click();
		expect(onWriteAction).toHaveBeenCalledWith('delete');
		expect(onClose).toHaveBeenCalled();

		await unmount(app);
		app = undefined;
		menuHost.remove();
		triggerBtn.remove();
	});

	it('invalidates write dialog and aborted preview on fallback watch DELETED when cluster LIST returns 403', async () => {
		const dep1: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'dep-1', namespace: 'apps', uid: 'dep-uid-1', resourceVersion: '10' },
			spec: { replicas: 1, selector: { matchLabels: { app: 'dep-1' } }, template: { spec: { containers: [{ name: 'web', image: 'nginx' }] } } },
			status: { replicas: 1, readyReplicas: 1 }
		};

		let pendingPreviewSignal: AbortSignal | undefined;
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(true);
		vi.spyOn(resourceActions, 'previewResourceAction').mockImplementation(async (_c, _i, signal) => {
			pendingPreviewSignal = signal;
			return await new Promise(() => {});
		});

		vi.spyOn(api, 'getAllResources').mockImplementation(async (_c, kind) => {
			if (kind === 'namespaces') {
				return { items: [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } }], resourceVersion: '1' };
			}
			throw new ApiClientError(403, 'FORBIDDEN', 'cluster-wide deployments list forbidden');
		});
		let getResolve!: (v: RawResource) => void;
		let holdNextGet = false;
		let getCallCount = 0;
		vi.spyOn(api, 'getResource').mockImplementation(() => {
			getCallCount++;
			if (!holdNextGet) return Promise.resolve(dep1);
			return new Promise((r) => {
				getResolve = r;
			});
		});

		if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
			HTMLDialogElement.prototype.showModal = function () {
				this.setAttribute('open', '');
			};
			HTMLDialogElement.prototype.close = function () {
				this.removeAttribute('open');
			};
		}

		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: 'apps', name: 'dep-1' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments/apps/dep-1');

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'deployments', selectedItemNamespace: 'apps', selectedItemName: 'dep-1' }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		const fallbackSub = watchSubs.find((s) => s.active && s.cfg.namespace === 'apps')!;
		expect(fallbackSub).toBeDefined();

		// Open Delete dialog and start preview request
		const delBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('#detail-view button')).find((b) =>
			b.textContent?.includes('Удалить')
		)!;
		delBtn.click();
		flushSync();
		expect(container.querySelector('dialog')).not.toBeNull();
		const form = container.querySelector<HTMLFormElement>('dialog form')!;
		form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		flushSync();
		expect(pendingPreviewSignal?.aborted).toBe(false);

		// Trigger real fallback resync -> pending GET starts while dialog is open & preview is in flight
		holdNextGet = true;
		const callsBeforeResync = getCallCount;
		fallbackSub.cfg.onResync();
		flushSync();
		await tick();
		expect(getCallCount).toBe(callsBeforeResync + 1);

		// Emit fallback watch DELETED for dep-uid-1 while GET is still pending -> dialog closes AND preview aborts immediately
		fallbackSub.cfg.onEvent({ eventType: 'DELETED', object: dep1 });
		flushSync();
		await tick();
		expect(container.querySelector('dialog')).toBeNull();
		expect(pendingPreviewSignal?.aborted).toBe(true);
		expect(container.querySelector('#detail-view h1')).toBeNull();

		// Delayed stale GET returning same deleted UID cannot resurrect deleted resource
		getResolve(dep1);
		flushSync();
		await tick();
		expect(container.querySelector('#detail-view h1')).toBeNull();
		expect(container.querySelector('dialog')).toBeNull();
	});

	it('handles normal watch DELETED during pending GET, preserves other row ContextMenu, handles new UID recreation with expectedUid, and ignores delayed old-UID DELETED', async () => {
		const dep1: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'dep-1', namespace: 'apps', uid: 'dep-uid-1', resourceVersion: '10' },
			spec: { replicas: 1, selector: { matchLabels: { app: 'dep-1' } }, template: { spec: { containers: [{ name: 'web', image: 'nginx' }] } } },
			status: { replicas: 1, readyReplicas: 1 }
		};
		const dep2: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'dep-2', namespace: 'apps', uid: 'dep-uid-2', resourceVersion: '11' },
			spec: { replicas: 1, selector: { matchLabels: { app: 'dep-2' } }, template: { spec: { containers: [{ name: 'web', image: 'nginx' }] } } },
			status: { replicas: 1, readyReplicas: 1 }
		};
		const dep1v2: RawResource = {
			...dep1,
			metadata: { ...dep1.metadata, uid: 'dep-uid-1b', resourceVersion: '21' }
		};
		const dep1v3: RawResource = {
			...dep1,
			metadata: { ...dep1.metadata, uid: 'dep-uid-1c', resourceVersion: '22' }
		};
		const dep1Recreated: RawResource = {
			...dep1,
			metadata: { ...dep1.metadata, uid: 'dep-uid-3', resourceVersion: '30' }
		};

		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(true);
		const previewSpy = vi.spyOn(resourceActions, 'previewResourceAction').mockResolvedValue({
			previewId: 'prev-1',
			expiresAt: '2099-01-01T00:00:00Z',
			target: { clusterId: 'c1', resource: 'deployments', kind: 'Deployment', namespace: 'apps', name: 'dep-1' },
			effect: 'delete'
		});
		vi.spyOn(api, 'getAllResources').mockImplementation(async (_c, kind) => {
			if (kind === 'namespaces') {
				return { items: [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } }], resourceVersion: '1' };
			}
			return { items: [dep1, dep2], resourceVersion: '15' };
		});

		let resolvePendingGet!: (v: RawResource) => void;
		let getCalls = 0;
		vi.spyOn(api, 'getResource').mockImplementation(async (_c, _k, _ns, n) => {
			getCalls++;
			if (n === 'dep-1' && getCalls === 1) {
				return await new Promise<RawResource>((r) => {
					resolvePendingGet = r;
				});
			}
			return dep2;
		});

		if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
			HTMLDialogElement.prototype.showModal = function () {
				this.setAttribute('open', '');
			};
			HTMLDialogElement.prototype.close = function () {
				this.removeAttribute('open');
			};
		}

		// Start with dep-1 loaded (selectedItemName initially unset -> dep-1 already in items -> open dialog on dep-1, then test pending GET via dep-3 or list watch)
		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments');

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'deployments', selectedItemNamespace: undefined, selectedItemName: undefined }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		const mainSub = watchSubs.find((s) => s.active && s.cfg.namespace === '*')!;
		expect(mainSub).toBeDefined();

		// 1. Open RowContextMenu on dep-2, then dep-1 gets DELETED -> dep-2's ContextMenu MUST stay open!
		const menuBtn2 = container.querySelector<HTMLButtonElement>('[data-resource-row="dep-uid-2"] .row-menu-btn')!;
		menuBtn2.click();
		flushSync();
		expect(container.querySelector('[role="menu"]')?.textContent).toContain('dep-2');

		// 2. Also simulate opening action dialog via dep-2's context menu, verify expectedUid, then close and test pending GET + DELETED(dep-uid-1)
		const delMenuItem2 = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find((b) =>
			b.textContent?.includes('Удалить')
		)!;
		delMenuItem2.click();
		flushSync();
		expect(container.querySelector('dialog')).not.toBeNull();
		// DELETED dep-1 must NOT close dep-2's dialog
		mainSub.cfg.onEvent({ eventType: 'DELETED', object: dep1 });
		flushSync();
		expect(container.querySelector('dialog')).not.toBeNull();
		container.querySelector<HTMLButtonElement>('dialog button')?.click();
		flushSync();

		// Re-open menu on dep-2, add recreated dep-1b via ADDED, delete dep-1 -> dep-2's menu stays open
		mainSub.cfg.onEvent({ eventType: 'ADDED', object: dep1v2 });
		flushSync();
		menuBtn2.click();
		flushSync();
		mainSub.cfg.onEvent({ eventType: 'DELETED', object: dep1v2 });
		flushSync();
		expect(container.querySelector('[role="menu"]')?.textContent).toContain('dep-2');
		window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		flushSync();

		// 3. Add dep-1c, open Delete dialog for dep-1c, emit DELETED(dep-uid-1c) -> dialog closes immediately; then pending GET returning deleted dep-1c MUST NOT revive it!
		mainSub.cfg.onEvent({ eventType: 'ADDED', object: dep1v3 });
		flushSync();
		const menuBtn1c = container.querySelector<HTMLButtonElement>('[data-resource-row="dep-uid-1c"] .row-menu-btn')!;
		menuBtn1c.click();
		flushSync();
		Array.from(container.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
			.find((b) => b.textContent?.includes('Удалить'))!
			.click();
		flushSync();
		expect(container.querySelector('dialog')).not.toBeNull();

		mainSub.cfg.onEvent({ eventType: 'DELETED', object: dep1v3 });
		flushSync();
		expect(container.querySelector('dialog')).toBeNull();

		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: 'apps', name: 'dep-1' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments/apps/dep-1');
		(app as any).update({ selectedItemNamespace: 'apps', selectedItemName: 'dep-1' });
		flushSync();
		await tick();

		// Emulate resolving stale GET returning previously deleted dep-uid-1c
		resolvePendingGet(dep1v3);
		await Promise.resolve();
		await Promise.resolve();
		flushSync();
		await tick();
		expect(container.querySelector('#detail-view h1')).toBeNull();

		// 4. Recreate dep-1 with NEW UID dep-uid-3 -> open Delete dialog -> verify expectedUid & confirm delayed DELETED(dep-uid-1c) NEVER closes dep-uid-3!
		mainSub.cfg.onEvent({ eventType: 'ADDED', object: dep1Recreated });
		flushSync();
		await tick();
		expect(container.querySelector('[data-resource-row="dep-uid-3"]')).not.toBeNull();
		expect(container.querySelector('#detail-view h1')?.textContent?.trim()).toBe('dep-1');

		const delNewBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('#detail-view button')).find((b) =>
			b.textContent?.includes('Удалить')
		)!;
		delNewBtn.click();
		flushSync();
		expect(container.querySelector('dialog')).not.toBeNull();

		// Delayed DELETED of OLD uid dep-uid-1c arrives -> recreated dep-uid-3 row & dialog MUST remain!
		mainSub.cfg.onEvent({ eventType: 'DELETED', object: dep1v3 });
		flushSync();
		expect(container.querySelector('[data-resource-row="dep-uid-3"]')).not.toBeNull();
		expect(container.querySelector('dialog')).not.toBeNull();

		// Submit preview -> expectedUid MUST equal dep-uid-3
		container.querySelector<HTMLFormElement>('dialog form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		flushSync();
		await tick();
		expect(previewSpy).toHaveBeenCalledWith(
			'c1',
			expect.objectContaining({
				action: 'delete',
				resource: 'deployments',
				namespace: 'apps',
				name: 'dep-1',
				expectedUid: 'dep-uid-3'
			}),
			expect.any(AbortSignal)
		);
	});
});
