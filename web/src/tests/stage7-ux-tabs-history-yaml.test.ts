import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ComponentHarness from './ComponentHarness.svelte';
import Sidebar from '../lib/components/shell/Sidebar.svelte';
import Header from '../lib/components/shell/Header.svelte';
import ResourceTabsBar from '../lib/components/shell/ResourceTabsBar.svelte';
import ResourceWorkbench from '../lib/components/resources/ResourceWorkbench.svelte';
import ResourceTable from '../lib/components/resources/ResourceTable.svelte';
import CommandPalette from '../lib/components/shell/CommandPalette.svelte';
import YamlTab from '../lib/components/inspector/YamlTab.svelte';
import { api } from '../lib/api/client';
import * as resourceActions from '../lib/api/resourceActions';
import type { RawResource } from '../lib/api/types';
import { activeClusterId, clustersStore, deleteCluster } from '../lib/stores/clusters';
import {
	SIDEBAR_DEFAULT_WIDTH,
	SIDEBAR_MIN_WIDTH,
	resetSidebarWidth,
	setSidebarCollapsed,
	setSidebarWidth,
	sidebarWidth
} from '../lib/stores/navigation';
import {
	activeClusterResourceTabs,
	closeResourceTab,
	openPinnedResourceTab,
	openPreviewResourceTab,
	resetResourceTabsForTests,
	resourceTabHref,
	resourceTabsBuckets,
	togglePinResourceTab
} from '../lib/stores/resourceTabs';
import {
	navHistoryStore,
	recordHistoryNavigation,
	resetNavHistoryForTests,
	saveSessionTableView
} from '../lib/stores/navHistory';
import { openCommandPalette, closeCommandPalette } from '../lib/stores/commandPalette';
import { resetLocaleForTests, setLocale } from '../lib/i18n';
import { get } from 'svelte/store';

const mocks = vi.hoisted(() => ({
	goto: vi.fn().mockResolvedValue(undefined),
	subscribeResources: vi.fn((_cfg: any) => 'sub-stage7'),
	unsubscribe: vi.fn(),
	updateResourceVersion: vi.fn(),
	page: {
		params: {
			id: 'c1',
			resource: 'pods' as string | undefined,
			namespace: undefined as string | undefined,
			name: undefined as string | undefined
		},
		url: new URL('http://localhost/c/c1/resources/pods'),
		state: {} as Record<string, any>
	}
}));

vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('$app/state', () => ({ page: mocks.page }));
vi.mock('../lib/api/websocket', () => ({ getSharedWebSocket: () => mocks }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(false),
	forwardPage: (id: string) => `/c/${id}/port-forward`
}));
vi.mock(import('../lib/api/telemetry'), async (original) => ({
	...(await original()),
	getNodesMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-12-13T10:00:00Z', window: '30s', items: [] }),
	getPodsMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-12-13T10:00:00Z', window: '30s', items: [] }),
	getPreviousLogs: vi.fn().mockResolvedValue({ text: '', truncated: false })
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
		clear: () => data.clear(),
		keys: () => Array.from(data.keys()),
		values: () => Array.from(data.values())
	};
}

function makePod(name: string, namespace = 'apps', uid = `uid-${name}`): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: { name, namespace, uid, resourceVersion: '10' },
		spec: { containers: [{ name: 'app', image: 'nginx:alpine' }] },
		status: { phase: 'Running', containerStatuses: [{ name: 'app', ready: true, state: { running: {} } }] }
	};
}

describe('Stage 7 Batch 1: Resizable Sidebar, IDE Resource Tabs, Nav History, Safe Persistence & YAML Search', () => {
	let container: HTMLDivElement;
	let mounted: Record<string, any>[] = [];
	let storage: ReturnType<typeof memoryStorage>;

	beforeEach(() => {
		container = document.createElement('div');
		document.body.append(container);
		storage = memoryStorage();
		vi.stubGlobal('localStorage', storage);
		vi.stubGlobal('navigator', { platform: 'Linux x86_64', userAgentData: { platform: 'Linux' } });
		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockImplementation((q: string) => ({
				matches: q.includes('min-width: 961px'),
				media: q,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			}))
		);
		Object.defineProperty(window, 'innerWidth', { value: 1440, writable: true, configurable: true });
		resetSidebarWidth();
		setSidebarCollapsed(false);
		resetResourceTabsForTests();
		resetNavHistoryForTests();
		closeCommandPalette();
		resetLocaleForTests();
		mocks.goto.mockClear();
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods');
		mocks.page.state = {};
		clustersStore.set([
			{ id: 'c1', displayName: 'prod', context: 'prod', server: 'https://prod.invalid', source: 'upload', status: 'connected', insecureTLS: false },
			{ id: 'c2', displayName: 'stage', context: 'stage', server: 'https://stage.invalid', source: 'upload', status: 'connected', insecureTLS: false }
		]);
		activeClusterId.set('c1');
	});

	afterEach(async () => {
		for (const app of mounted.splice(0)) {
			await unmount(app);
		}
		closeCommandPalette();
		resetLocaleForTests();
		container.remove();
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it('resizes desktop sidebar via drag/keyboard/dblclick reset, clamps narrow viewports, and hides resizer on collapse/mobile', async () => {
		mounted.push(mount(Sidebar, { target: container }));
		flushSync();
		await tick();

		const aside = container.querySelector<HTMLElement>('#sidebar')!;
		const resizer = container.querySelector<HTMLButtonElement>('.sidebar-resizer')!;
		expect(resizer).not.toBeNull();
		expect(aside.style.getPropertyValue('--sidebar-width')).toBe('240px');

		// Keyboard Right / Left / Home / End + persistence
		resizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		flushSync();
		expect(get(sidebarWidth)).toBe(256);
		expect(storage.getItem('nodus_sidebar_width_v1')).toBe('256');
		expect(aside.style.getPropertyValue('--sidebar-width')).toBe('256px');

		resizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
		flushSync();
		expect(get(sidebarWidth)).toBe(420);

		// Narrow desktop window clamps rendered sidebar width without erasing saved preference
		Object.defineProperty(window, 'innerWidth', { value: 980, writable: true, configurable: true });
		window.dispatchEvent(new Event('resize'));
		flushSync();
		expect(aside.style.getPropertyValue('--sidebar-width')).toBe('392px');

		// Restore desktop viewport and verify Home/drag/dblclick
		Object.defineProperty(window, 'innerWidth', { value: 1440, writable: true, configurable: true });
		window.dispatchEvent(new Event('resize'));
		flushSync();
		expect(aside.style.getPropertyValue('--sidebar-width')).toBe('420px');

		resizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }));
		flushSync();
		expect(get(sidebarWidth)).toBe(SIDEBAR_MIN_WIDTH);

		// Pointer drag increments width and resets transition afterwards
		resizer.dispatchEvent(new PointerEvent('pointerdown', { clientX: 200, bubbles: true }));
		flushSync();
		expect(aside.classList.contains('resizing')).toBe(true);
		window.dispatchEvent(new PointerEvent('pointermove', { clientX: 290, bubbles: true }));
		window.dispatchEvent(new PointerEvent('pointerup', { clientX: 290, bubbles: true }));
		flushSync();
		expect(aside.classList.contains('resizing')).toBe(false);
		expect(get(sidebarWidth)).toBe(280);

		// Double-click resets cleanly to 240px
		resizer.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
		flushSync();
		expect(get(sidebarWidth)).toBe(SIDEBAR_DEFAULT_WIDTH);

		// Collapsed mode hides resizer & omits inline desktop width
		setSidebarCollapsed(true);
		flushSync();
		expect(container.querySelector('.sidebar-resizer')).toBeNull();
		expect(aside.classList.contains('collapsed')).toBe(true);

		// Mobile viewport <= 960px hides resizer and preserves mobile drawer
		setSidebarCollapsed(false);
		for (const app of mounted.splice(0)) await unmount(app);
		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockImplementation((q: string) => ({
				matches: q.includes('max-width: 960px'),
				media: q,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			}))
		);
		mounted.push(mount(Sidebar, { target: container, props: { mobileOpen: true } }));
		flushSync();
		await tick();
		expect(container.querySelector('.sidebar-resizer')).toBeNull();
		expect(container.querySelector('#sidebar')?.classList.contains('mobile-open')).toBe(true);
		expect((container.querySelector('#sidebar') as HTMLElement).style.getPropertyValue('--sidebar-width')).toBe('');
	});

	it('manages IDE preview vs pinned resource tabs per cluster, supports double-click/command/context pin, keyboard nav, and safe persistence', async () => {
		const podA = makePod('api', 'default', 'uid-a');
		const podProd = makePod('api', 'prod', 'uid-b');
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [podA, podProd], resourceVersion: '10' });
		vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [podA, podProd], resourceVersion: '10', continue: '' });
		vi.spyOn(api, 'getResource').mockImplementation(async (_c, _k, ns) => (ns === 'prod' ? podProd : podA));
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline test')));

		const scrollSpy = vi.fn();
		Element.prototype.scrollIntoView = scrollSpy;

		mounted.push(mount(ResourceTabsBar, { target: container }));
		mounted.push(
			mount(ComponentHarness, {
				target: container,
				props: {
					component: ResourceWorkbench,
					initial: { clusterId: 'c1', resource: 'pods' }
				}
			})
		);
		mounted.push(mount(CommandPalette, { target: container }));
		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		// Single-click opens preview tab (italic)
		container.querySelector<HTMLElement>('[data-resource-row="uid-a"]')?.click();
		flushSync();
		await tick();
		await tick();
		let tabItems = Array.from(container.querySelectorAll<HTMLElement>('.resource-tab-item'));
		expect(tabItems).toHaveLength(1);
		expect(tabItems[0].classList.contains('preview')).toBe(true);
		expect(tabItems[0].textContent).toContain('default/');
		expect(tabItems[0].textContent).toContain('api');
		expect(scrollSpy).toHaveBeenCalled();

		// Clicking second Pod (same name, different namespace) replaces preview tab without duplicating
		container.querySelector<HTMLElement>('[data-resource-row="uid-b"]')?.click();
		flushSync();
		await tick();
		await tick();
		tabItems = Array.from(container.querySelectorAll<HTMLElement>('.resource-tab-item'));
		expect(tabItems).toHaveLength(1);
		expect(tabItems[0].dataset.namespace).toBe('prod');

		// Double-click pins prod/api, then single-click default/api opens separate preview beside it (comparing 2 pods)
		container.querySelector<HTMLElement>('[data-resource-row="uid-b"]')?.dispatchEvent(
			new MouseEvent('dblclick', { bubbles: true })
		);
		flushSync();
		await tick();
		container.querySelector<HTMLElement>('[data-resource-row="uid-a"]')?.click();
		flushSync();
		await tick();
		await tick();
		tabItems = Array.from(container.querySelectorAll<HTMLElement>('.resource-tab-item'));
		expect(tabItems).toHaveLength(2);
		expect(tabItems[0].classList.contains('pinned')).toBe(true);
		expect(tabItems[0].dataset.namespace).toBe('prod');
		expect(tabItems[1].classList.contains('preview')).toBe(true);
		expect(tabItems[1].dataset.namespace).toBe('default');

		// Row context menu "Открыть в новой вкладке" opens pinned tab cleanly
		container.querySelector<HTMLElement>('[data-resource-row="uid-a"]')?.dispatchEvent(
			new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 50, clientY: 50 })
		);
		flushSync();
		await tick();
		const newTabMenuBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find((b) =>
			b.textContent?.includes('Открыть в новой вкладке')
		);
		expect(newTabMenuBtn).toBeDefined();
		newTabMenuBtn!.click();
		flushSync();
		await tick();
		expect(get(activeClusterResourceTabs).tabs.every((t) => t.pinned)).toBe(true);
		// Unpin default/api once to verify Command Palette pin command on active preview tab
		container.querySelectorAll<HTMLButtonElement>('.resource-tab-pin')[1].click();
		flushSync();
		expect(get(activeClusterResourceTabs).tabs[1].pinned).toBe(false);

		// Command Palette explicit "Закрепить вкладку" command pins active preview tab
		openCommandPalette('Закрепить вкладку');
		flushSync();
		await tick();
		const pinCmd = Array.from(container.querySelectorAll<HTMLElement>('[role="option"]')).find((b) =>
			b.textContent?.includes('Закрепить вкладку')
		);
		expect(pinCmd).toBeDefined();
		pinCmd!.click();
		flushSync();
		await tick();
		expect(get(activeClusterResourceTabs).tabs.every((t) => t.pinned)).toBe(true);

		// Verify only ONE live Inspector renders even when multiple tabs exist
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: 'default', name: 'api' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods/default/api');
		expect(container.querySelectorAll('#detail-view').length).toBeLessThanOrEqual(1);

		// Distinguish resourceKind even with identical namespace/name
		openPinnedResourceTab('c1', { resourceKind: 'deployments', namespace: 'default', name: 'api', tab: 'yaml' });
		flushSync();
		tabItems = Array.from(container.querySelectorAll<HTMLElement>('.resource-tab-item'));
		expect(tabItems).toHaveLength(3);
		expect(tabItems.map((el) => `${el.dataset.kind}:${el.dataset.namespace}`)).toEqual([
			'pods:prod',
			'pods:default',
			'deployments:default'
		]);

		// Keyboard tablist navigation + closing active & background tabs
		const tab0 = container.querySelector<HTMLButtonElement>('#resource-tab-btn-0')!;
		tab0.focus();
		tab0.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		flushSync();
		await tick();
		expect(document.activeElement?.id).toBe('resource-tab-btn-1');

		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: 'default', name: 'api' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments/default/api?tab=yaml');

		// Closing background tab does NOT navigate away
		const gotoBeforeBgClose = mocks.goto.mock.calls.length;
		const closeProdBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Закрыть вкладку api"]')!;
		closeProdBtn.click();
		flushSync();
		expect(mocks.goto.mock.calls.length).toBe(gotoBeforeBgClose);
		expect(get(activeClusterResourceTabs).tabs).toHaveLength(2);

		// Closing active tab navigates to neighbor
		const closeActiveBtn = container.querySelectorAll<HTMLButtonElement>('.resource-tab-close')[1];
		closeActiveBtn.click();
		flushSync();
		expect(String(mocks.goto.mock.calls.at(-1)?.[0])).toContain('/c/c1/resources/pods/default/api');

		// Cluster isolation & deleteCluster cleanup
		openPinnedResourceTab('c2', { resourceKind: 'pods', namespace: 'stage', name: 'worker' });
		flushSync();
		activeClusterId.set('c2');
		flushSync();
		expect(get(activeClusterResourceTabs).tabs.map((t) => t.clusterId)).toEqual(['c2']);

		// Pinned persistence strips logs auto-resume & unsafe fields
		const persistedRaw = JSON.parse(storage.getItem('nodus_resource_tabs_v1') || '{}');
		expect(persistedRaw.c1.tabs[0]).toMatchObject({ resourceKind: 'pods', namespace: 'default', name: 'api', pinned: true });
		expect(JSON.stringify(persistedRaw)).not.toContain('metadata');

		vi.spyOn(api, 'deleteCluster').mockResolvedValue(undefined);
		await deleteCluster('c1');
		expect(get(resourceTabsBuckets).c1).toBeUndefined();
		expect(storage.getItem('nodus_resource_tabs_v1')).not.toContain('"c1"');
	});

	it('preserves full navigation history Back/Forward with deep links & table view without writing searchQuery to localStorage', async () => {
		const pods = [makePod('web-1', 'apps', 'uid-w1'), makePod('db-1', 'apps', 'uid-d1')];
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: pods, resourceVersion: '20' });
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline test')));

		mocks.page.url = new URL('http://localhost/c/c1/resources/pods?ns=apps');
		mounted.push(mount(Header, { target: container }));
		const wb = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'pods' }
			}
		});
		mounted.push(wb);
		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		// Seed history steps cleanly
		recordHistoryNavigation('/c/c1/resources/pods?ns=apps', 'push');
		recordHistoryNavigation('/c/c1/resources/pods/apps/web-1?ns=apps&tab=logs&container=app&logMode=previous', 'push');
		flushSync();

		// Apply table filter & scroll inside ResourceTable
		const searchInput = container.querySelector<HTMLInputElement>('#res-search-input')!;
		searchInput.value = 'web-1';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		const tableContainer = container.querySelector<HTMLElement>('.table-container')!;
		tableContainer.scrollTop = 96;
		tableContainer.dispatchEvent(new Event('scroll'));
		flushSync();

		// Verify searchQuery NEVER leaks into localStorage
		for (const val of storage.values()) {
			expect(val).not.toContain('web-1');
		}

		// Navigate via Header Back button -> goto restores list URL with ns query
		const backBtn = container.querySelector<HTMLButtonElement>('#btn-history-back')!;
		const fwdBtn = container.querySelector<HTMLButtonElement>('#btn-history-forward')!;
		expect(backBtn.disabled).toBe(false);
		expect(fwdBtn.disabled).toBe(true);
		backBtn.click();
		flushSync();
		expect(String(mocks.goto.mock.calls.at(-1)?.[0])).toBe('/c/c1/resources/pods?ns=apps');
		expect(fwdBtn.disabled).toBe(false);

		// Forward button restores full deep-link query params (tab, container, logMode)
		fwdBtn.click();
		flushSync();
		expect(String(mocks.goto.mock.calls.at(-1)?.[0])).toBe(
			'/c/c1/resources/pods/apps/web-1?ns=apps&tab=logs&container=app&logMode=previous'
		);

		// Remounting Workbench with same scope restores searchQuery + scroll from in-memory sessionTableViews
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods?ns=apps');
		await unmount(wb);
		mounted.pop();
		const restoredWb = mount(ResourceWorkbench, {
			target: container,
			props: { clusterId: 'c1', resource: 'pods' }
		});
		mounted.push(restoredWb);
		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();
		expect(container.querySelector<HTMLInputElement>('#res-search-input')?.value).toBe('web-1');

		// deleteCluster clears per-cluster history too
		vi.spyOn(api, 'deleteCluster').mockResolvedValue(undefined);
		await deleteCluster('c1');
		expect(get(navHistoryStore).entries.some((e) => e.clusterId === 'c1')).toBe(false);
	});

	it('opens contextual YAML search via Ctrl/Cmd+F, counts/steps matches safely without @html, Esc closes only search, and scales smoothly', async () => {
		const xssYaml = [
			'apiVersion: v1',
			'kind: ConfigMap',
			'metadata:',
			'  name: demo-cm',
			'data:',
			'  payload: "<img src=x onerror=alert(1)> hello HELLO"',
			...Array.from({ length: 240 }, (_, i) => `  key_${i}: repeat_token value_${i}`)
		].join('\n');

		const writeText = vi.fn().mockResolvedValue(undefined);
		vi.stubGlobal('navigator', {
			platform: 'Win32',
			userAgentData: { platform: 'Windows' },
			clipboard: { writeText }
		});
		const scrollIntoView = vi.fn();
		Element.prototype.scrollIntoView = scrollIntoView;

		const parentEscSpy = vi.fn();
		const parentKeyListener = (e: KeyboardEvent) => {
			if (e.key === 'Escape' && !e.defaultPrevented) parentEscSpy(e);
		};
		window.addEventListener('keydown', parentKeyListener);

		try {
			const yamlApp = mount(YamlTab, {
				target: container,
				props: {
					clusterId: 'c1',
					kind: 'secrets',
					namespace: 'default',
					name: 'demo-cm',
					loader: async () => xssYaml
				}
			});
			mounted.push(yamlApp);
			flushSync();
			await tick();
			await tick();

			// Secret warning remains intact
			expect(container.textContent).toContain('Безопасная проекция');
			expect(container.querySelector('img')).toBeNull();

			// Ctrl+F (even Russian layout KeyF / а) opens search bar & focuses input
			const findEvt = new KeyboardEvent('keydown', {
				key: 'а',
				code: 'KeyF',
				ctrlKey: true,
				bubbles: true,
				cancelable: true
			});
			window.dispatchEvent(findEvt);
			flushSync();
			await tick();
			expect(findEvt.defaultPrevented).toBe(true);

			const searchInput = container.querySelector<HTMLInputElement>('#yaml-search-input')!;
			expect(searchInput).not.toBeNull();
			expect(document.activeElement).toBe(searchInput);

			// Search matches case-insensitively and preserves raw text without HTML injection
			searchInput.value = 'repeat_token';
			searchInput.dispatchEvent(new Event('input', { bubbles: true }));
			flushSync();
			await tick();
			expect(container.querySelector('[data-testid="yaml-search-count"]')?.textContent?.trim()).toBe('1 / 240');
			// Windowed mark cap keeps DOM lightweight (<= 200 <mark> elements)
			expect(container.querySelectorAll('mark.yaml-match').length).toBeLessThanOrEqual(200);
			expect(container.querySelectorAll('mark.yaml-match.active')).toHaveLength(1);
			expect(container.querySelector('img')).toBeNull();
			expect(scrollIntoView).toHaveBeenCalled();

			// Enter & Shift+Enter navigate Next / Prev
			searchInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
			flushSync();
			expect(container.querySelector('[data-testid="yaml-search-count"]')?.textContent?.trim()).toBe('2 / 240');

			searchInput.dispatchEvent(
				new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true, cancelable: true })
			);
			flushSync();
			expect(container.querySelector('[data-testid="yaml-search-count"]')?.textContent?.trim()).toBe('1 / 240');

			// Copy copies exact raw yamlContent (not mark markup) and Wrap keeps whiteSpace toggle functional
			const copyBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find((b) =>
				b.textContent?.includes('Копировать')
			)!;
			copyBtn.click();
			await tick();
			expect(writeText).toHaveBeenCalledWith(xssYaml);

			const pre = container.querySelector<HTMLElement>('.yaml-pre')!;
			expect(pre.style.whiteSpace).toBe('pre-wrap');
			container.querySelector<HTMLButtonElement>('[data-testid="yaml-wrap-toggle"]')?.click();
			flushSync();
			expect(pre.style.whiteSpace).toBe('pre');

			// Escape closes search WITHOUT bubbling to parent Inspector listener
			const escEvt = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
			searchInput.dispatchEvent(escEvt);
			flushSync();
			expect(container.querySelector('#yaml-search-input')).toBeNull();
			expect(parentEscSpy).not.toHaveBeenCalled();
		} finally {
			window.removeEventListener('keydown', parentKeyListener);
		}
	});

	it('sanitizes persisted pinned tabs and table layout prefs cleanly from corrupted storage', async () => {
		storage.setItem(
			'nodus_table_layout_v1_kind:pods',
			JSON.stringify({
				columnOrder: ['name', 123, 'status'],
				columnWidths: { name: 9999, status: 12, namespace: 180 },
				pinName: 'bad-bool'
			})
		);
		storage.setItem(
			'nodus_resource_tabs_v1',
			JSON.stringify({
				c1: {
					tabs: [
						{
							clusterId: 'c1',
							resourceKind: 'pods',
							namespace: 'apps',
							name: 'pod-safe',
							tab: 'logs',
							container: 'app',
							logMode: 'previous',
							pinned: true
						},
						{
							clusterId: 'c1',
							resourceKind: 'not-a-kind',
							namespace: 'apps',
							name: 'bad-kind',
							pinned: true
						},
						{
							clusterId: 'c1',
							resourceKind: 'secrets',
							namespace: 'apps',
							name: 'unpinned-ignored',
							pinned: false
						}
					]
				}
			})
		);

		vi.resetModules();
		const freshTabsMod = await import('../lib/stores/resourceTabs');
		const hydrated = get(freshTabsMod.resourceTabsBuckets).c1?.tabs || [];
		expect(hydrated).toHaveLength(1);
		expect(hydrated[0]).toMatchObject({
			resourceKind: 'pods',
			name: 'pod-safe',
			tab: 'overview',
			container: undefined,
			logMode: undefined,
			pinned: true
		});

		const tableApp = mount(ResourceTable, {
			target: container,
			props: { kind: 'pods', items: [makePod('web-x', 'apps', 'uid-wx')], onSelect: vi.fn() }
		});
		mounted.push(tableApp);
		flushSync();
		const captured = (tableApp as any).captureView();
		expect(captured.columnWidths.name).toBe(680);
		expect(captured.columnWidths.status).toBe(64);
		expect(captured.columnWidths.namespace).toBe(180);
		expect(captured.pinName).toBe(true);
	});

	it('covers browser-review regressions: unpin keeps active preview tab, overflow keeps active tab, double-click avoids duplicate goto/history, status filter survives empty reload & stale state, per-tab ns filter preserved across resources, and YAML Esc clears highlights', async () => {
		// 1. Regression: pin diag-crashloop -> single-click diag-exit137 -> unpin background diag-crashloop must keep diag-exit137 & activeTabId!
		openPinnedResourceTab('c1', { resourceKind: 'pods', namespace: 'apps', name: 'diag-crashloop', filterNs: 'apps' });
		openPreviewResourceTab('c1', { resourceKind: 'pods', namespace: 'apps', name: 'diag-exit137', filterNs: 'apps' });
		expect(get(activeClusterResourceTabs).tabs.map((t) => t.name)).toEqual(['diag-crashloop', 'diag-exit137']);
		expect(get(activeClusterResourceTabs).activeTabId).toBe('pods:apps:diag-exit137');

		togglePinResourceTab('c1', 'pods:apps:diag-crashloop');
		const afterUnpin = get(activeClusterResourceTabs);
		expect(afterUnpin.tabs.some((t) => t.name === 'diag-exit137')).toBe(true);
		expect(afterUnpin.activeTabId).toBe('pods:apps:diag-exit137');

		// Overflow limit (12 pinned) must NEVER evict the active pinned tab
		resetResourceTabsForTests();
		openPinnedResourceTab('c1', { resourceKind: 'pods', namespace: 'apps', name: 'pinned-0' });
		for (let i = 1; i <= 14; i++) {
			openPinnedResourceTab('c1', { resourceKind: 'pods', namespace: 'apps', name: `pinned-${i}` });
		}
		// Reactivate oldest surviving pinned tab then pin one more
		const firstSurviving = get(activeClusterResourceTabs).tabs[0];
		openPinnedResourceTab('c1', { resourceKind: 'pods', namespace: 'apps', name: firstSurviving.name });
		openPinnedResourceTab('c1', { resourceKind: 'pods', namespace: 'apps', name: 'overflow-new' });
		const bucketAfterOverflow = get(activeClusterResourceTabs);
		expect(bucketAfterOverflow.tabs.some((t) => t.id === bucketAfterOverflow.activeTabId)).toBe(true);

		// 4. Regression: per-tab filterNs preserved across resources without inheriting from Deployments
		resetResourceTabsForTests();
		openPinnedResourceTab('c1', {
			resourceKind: 'pods',
			namespace: 'apps',
			name: 'diag-pod',
			tab: 'yaml',
			filterNs: 'apps'
		});
		openPreviewResourceTab('c1', {
			resourceKind: 'deployments',
			namespace: 'default',
			name: 'web',
			filterNs: '*'
		});
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments');
		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: undefined, name: undefined };
		const barApp = mount(ResourceTabsBar, { target: container });
		mounted.push(barApp);
		flushSync();
		const podTabBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find((b) =>
			b.textContent?.includes('diag-pod')
		)!;
		expect(resourceTabHref(get(activeClusterResourceTabs).tabs[0])).toBe(
			'/c/c1/resources/pods/apps/diag-pod?ns=apps&tab=yaml'
		);
		podTabBtn.click();
		flushSync();
		expect(String(mocks.goto.mock.calls.at(-1)?.[0])).toBe('/c/c1/resources/pods/apps/diag-pod?ns=apps&tab=yaml');

		// Explicitly all-namespaces Pod tab must NOT inherit another resource's ?ns=kube-system
		openPinnedResourceTab('c1', {
			resourceKind: 'pods',
			namespace: 'apps',
			name: 'all-ns-pod',
			tab: 'overview',
			filterNs: '*'
		});
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments?ns=kube-system');
		const allNsHref = resourceTabHref(get(activeClusterResourceTabs).tabs.find((t) => t.name === 'all-ns-pod')!);
		expect(allNsHref).toBe('/c/c1/resources/pods/apps/all-ns-pod');

		await unmount(barApp);
		mounted.pop();

		// 2. Regression: double-click (click -> click -> dblclick) triggers ONLY ONE navigation + history step
		resetResourceTabsForTests();
		resetNavHistoryForTests();
		const dblPod = makePod('dbl-pod', 'apps', 'uid-dbl');
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [dblPod], resourceVersion: '1' });
		vi.spyOn(api, 'getResource').mockResolvedValue(dblPod);
		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline test')));

		let ignoreMockPush = false;
		mocks.goto.mockReset().mockImplementation(async (to: any, opts?: any) => {
			if (!opts?.shallow && !ignoreMockPush) {
				mocks.page.url = new URL(String(to), 'http://localhost');
				mocks.page.params = { id: 'c1', resource: 'pods', namespace: 'apps', name: 'dbl-pod' };
				recordHistoryNavigation(mocks.page.url.href, 'push');
			}
			return undefined;
		});
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods');
		recordHistoryNavigation('/c/c1/resources/pods', 'push');

		mounted.push(mount(Header, { target: container }));
		const wbApp = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'pods' }
			}
		});
		mounted.push(wbApp);
		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		const row = container.querySelector<HTMLElement>('[data-resource-row="uid-dbl"]')!;
		row.click();
		row.click();
		row.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
		flushSync();
		await tick();
		await tick();

		const pushGotoCount = mocks.goto.mock.calls.filter((c) => !c[1]?.shallow).length;
		expect(pushGotoCount).toBe(1);
		expect(get(activeClusterResourceTabs).tabs.find((t) => t.name === 'dbl-pod')?.pinned).toBe(true);
		expect(get(navHistoryStore).entries.map((e) => e.url)).toEqual([
			'/c/c1/resources/pods',
			'/c/c1/resources/pods/apps/dbl-pod'
		]);
		// Single Back returns cleanly to list, single Forward restores object
		ignoreMockPush = true;
		container.querySelector<HTMLButtonElement>('#btn-history-back')!.click();
		flushSync();
		expect(get(navHistoryStore).cursor).toBe(0);
		container.querySelector<HTMLButtonElement>('#btn-history-forward')!.click();
		flushSync();
		expect(get(navHistoryStore).cursor).toBe(1);

		await unmount(wbApp);
		mounted.pop();

		// 3. Regression: statusFilter + searchQuery survive empty loading AND stale page.state on Back
		const errPod: RawResource = {
			...makePod('diag-err', 'apps', 'uid-err'),
			status: { phase: 'Pending', containerStatuses: [{ name: 'app', ready: false, state: { waiting: { reason: 'CrashLoopBackOff' } } }] }
		};
		const okPod = makePod('diag-ok', 'apps', 'uid-ok');
		const staleScope = JSON.stringify(['c1', 'pods', '*']);
		saveSessionTableView(staleScope, {
			searchQuery: 'diag',
			statusFilter: 'error',
			sortColumn: 'name',
			sortDirection: 'asc',
			hiddenColumns: {},
			scrollTop: 48,
			scrollLeft: 0,
			focusedRow: 'uid-err',
			capturedSeq: 9999
		});
		mocks.page.state = {
			resourceTable: {
				scope: staleScope,
				view: {
					searchQuery: '',
					statusFilter: '',
					sortColumn: 'name',
					sortDirection: 'asc',
					hiddenColumns: {},
					scrollTop: 0,
					scrollLeft: 0,
					focusedRow: '',
					capturedSeq: 1
				}
			}
		};
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods');

		let resolveFetch!: (val: any) => void;
		vi.spyOn(api, 'getAllResources').mockImplementation(
			() => new Promise((res) => { resolveFetch = res; })
		);
		const wbStale = mount(ResourceWorkbench, {
			target: container,
			props: { clusterId: 'c1', resource: 'pods' }
		});
		mounted.push(wbStale);
		flushSync();
		// Even while loading=true and items=[], statusFilter MUST NOT reset
		await tick();
		resolveFetch({ items: [errPod, okPod], resourceVersion: '2' });
		await new Promise((r) => setTimeout(r, 20));
		flushSync();
		expect(container.querySelector<HTMLInputElement>('#res-search-input')?.value).toBe('diag');
		expect(container.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(1);
		expect(container.querySelector('[data-resource-row="uid-ok"]')).toBeNull();
		await unmount(wbStale);
		mounted.pop();

		// 5. Regression: Escape from YAML search buttons closes bar AND removes <mark> highlights
		const yamlApp = mount(YamlTab, {
			target: container,
			props: {
				clusterId: 'c1',
				kind: 'pods',
				namespace: 'apps',
				name: 'diag-err',
				loader: async () => 'kind: Pod\nmetadata:\n  name: diag-err\n  label: diag-err'
			}
		});
		mounted.push(yamlApp);
		flushSync();
		await tick();
		await tick();
		container.querySelector<HTMLButtonElement>('[data-testid="yaml-search-toggle"]')!.click();
		flushSync();
		const yamlSearch = container.querySelector<HTMLInputElement>('#yaml-search-input')!;
		yamlSearch.value = 'diag';
		yamlSearch.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(container.querySelectorAll('mark.yaml-match').length).toBeGreaterThan(0);

		const nextBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Следующее совпадение"]')!;
		nextBtn.focus();
		nextBtn.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
		flushSync();
		expect(container.querySelector('#yaml-search-input')).toBeNull();
		expect(container.querySelectorAll('mark.yaml-match')).toHaveLength(0);
	});

	it('preserves statusFilter and searchQuery across persistent ResourceWorkbench scope transitions (pods -> deployments -> Back, list and Inspector, RU/EN) and keeps 0-match status pill visible', async () => {
		const errPods = Array.from({ length: 5 }, (_, i) => ({
			...makePod(`diag-err-${i}`, 'apps', `uid-err-${i}`),
			status: { phase: 'Pending', containerStatuses: [{ name: 'app', ready: false, state: { waiting: { reason: 'CrashLoopBackOff' } } }] }
		}));
		const okDiagPods = Array.from({ length: 6 }, (_, i) => makePod(`diag-ok-${i}`, 'apps', `uid-diag-ok-${i}`));
		const otherPods = Array.from({ length: 4 }, (_, i) => makePod(`api-${i}`, 'apps', `uid-api-${i}`));
		const all15Pods: RawResource[] = [...errPods, ...okDiagPods, ...otherPods];
		const deployments: RawResource[] = [
			{
				apiVersion: 'apps/v1',
				kind: 'Deployment',
				metadata: { name: 'web-0', namespace: 'apps', uid: 'dep-0', resourceVersion: '1' },
				spec: { replicas: 1 },
				status: { readyReplicas: 1, updatedReplicas: 1, availableReplicas: 1 }
			},
			{
				apiVersion: 'apps/v1',
				kind: 'Deployment',
				metadata: { name: 'web-1', namespace: 'apps', uid: 'dep-1', resourceVersion: '1' },
				spec: { replicas: 1 },
				status: { readyReplicas: 1, updatedReplicas: 1, availableReplicas: 1 }
			}
		];

		vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline test')));
		vi.spyOn(api, 'getResource').mockImplementation(async (_c, k, ns, name) => {
			if (k === 'pods') return all15Pods.find((p) => p.metadata.name === name && p.metadata.namespace === ns) || all15Pods[0];
			return deployments[0];
		});
		let podFetchResolve: ((val: any) => void) | null = null;
		let holdNextPodFetch = false;
		vi.spyOn(api, 'getAllResources').mockImplementation((_c, kind) => {
			if (kind === 'namespaces') return Promise.resolve({ items: [], resourceVersion: '1' });
			if (kind === 'deployments') return Promise.resolve({ items: deployments, resourceVersion: '2' });
			if (holdNextPodFetch) {
				holdNextPodFetch = false;
				return new Promise((res) => {
					podFetchResolve = res;
				});
			}
			return Promise.resolve({ items: all15Pods, resourceVersion: '1' });
		});

		const harness = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'pods' }
			}
		});
		mounted.push(harness);
		mounted.push(mount(Header, { target: container }));
		flushSync();
		await new Promise((r) => setTimeout(r, 25));
		flushSync();

		expect(container.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(15);

		// Filter to 'diag' (11 rows) + 'Ошибки' status bucket (5 rows)
		const searchInput = container.querySelector<HTMLInputElement>('#res-search-input')!;
		searchInput.value = 'diag';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(container.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(11);

		const errBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.status-filter-btn')).find(
			(b) => b.textContent?.includes('Ошибки')
		)!;
		errBtn.click();
		flushSync();
		expect(container.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(5);
		expect(container.querySelector('.page-count-badge')?.textContent?.trim()).toBe('5/15');

		recordHistoryNavigation('/c/c1/resources/pods', 'push');

		// Transition single mounted ResourceWorkbench -> deployments -> pods (simulating async loading window!)
		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments');
		harness.update({ clusterId: 'c1', resource: 'deployments', selectedItemNamespace: undefined, selectedItemName: undefined });
		flushSync();
		await new Promise((r) => setTimeout(r, 25));
		flushSync();
		recordHistoryNavigation('/c/c1/resources/deployments', 'push');
		expect(container.querySelector('h1')?.textContent).toBe('Deployments');
		expect(container.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(2);

		// Now navigate Back to pods while pods fetch is initially pending (loading=true before items arrive)
		holdNextPodFetch = true;
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods');
		harness.update({ clusterId: 'c1', resource: 'pods', selectedItemNamespace: undefined, selectedItemName: undefined });
		flushSync();
		await tick();

		podFetchResolve!({ items: all15Pods, resourceVersion: '3' });
		await new Promise((r) => setTimeout(r, 25));
		flushSync();

		expect(container.querySelector<HTMLInputElement>('#res-search-input')?.value).toBe('diag');
		expect(container.querySelector('.page-count-badge')?.textContent?.trim()).toBe('5/15');
		const activeStatusAfterBack = container.querySelector<HTMLButtonElement>('.status-filter-btn[aria-pressed="true"]');
		expect(activeStatusAfterBack?.getAttribute('aria-pressed')).toBe('true');
		expect(activeStatusAfterBack?.textContent).toContain('Ошибки');
		expect(container.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(5);

		// Repeat transition starting from an open Inspector in EN locale
		setLocale('en');
		flushSync();
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: 'apps', name: 'diag-err-0' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods/apps/diag-err-0');
		harness.update({ selectedItemNamespace: 'apps', selectedItemName: 'diag-err-0' });
		flushSync();
		await tick();

		mocks.page.params = { id: 'c1', resource: 'deployments', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/deployments');
		harness.update({ clusterId: 'c1', resource: 'deployments', selectedItemNamespace: undefined, selectedItemName: undefined });
		flushSync();
		await new Promise((r) => setTimeout(r, 25));
		flushSync();

		mocks.page.params = { id: 'c1', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1/resources/pods');
		harness.update({ clusterId: 'c1', resource: 'pods', selectedItemNamespace: undefined, selectedItemName: undefined });
		flushSync();
		await new Promise((r) => setTimeout(r, 25));
		flushSync();

		expect(container.querySelector<HTMLInputElement>('#res-search-input')?.value).toBe('diag');
		expect(container.querySelector('.page-count-badge')?.textContent?.trim()).toBe('5/15');
		expect(container.querySelector('.status-filter-btn[aria-pressed="true"]')?.textContent).toContain('Errors');
		expect(container.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(5);

		// Verify 0-match status filter pill remains visible & resettable when live data leaves 0 matches
		const standaloneHost = document.createElement('div');
		container.appendChild(standaloneHost);
		const standalone = mount(ResourceTable, {
			target: standaloneHost,
			props: {
				kind: 'pods',
				scope: 'zero-match-check',
				items: okDiagPods,
				initialView: {
					searchQuery: '',
					statusFilter: 'error',
					sortColumn: 'name',
					sortDirection: 'asc',
					hiddenColumns: {},
					scrollTop: 0,
					scrollLeft: 0,
					focusedRow: ''
				},
				onSelect: vi.fn()
			}
		});
		mounted.push(standalone);
		flushSync();
		const zeroErrPill = Array.from(standaloneHost.querySelectorAll<HTMLButtonElement>('.status-filter-btn')).find(
			(b) => b.textContent?.includes('Errors') && b.getAttribute('aria-pressed') === 'true'
		);
		expect(zeroErrPill).toBeDefined();
		expect(zeroErrPill?.textContent).toContain('0');
		const resetBtn = standaloneHost.querySelector<HTMLButtonElement>('.res-table-no-match .res-state-reset');
		expect(resetBtn).not.toBeNull();
		resetBtn!.click();
		flushSync();
		expect(zeroErrPill?.isConnected).toBe(false);
		expect(standaloneHost.querySelector('.status-filter-btn[aria-pressed="true"]')?.textContent).toContain('All');
		expect(standaloneHost.querySelectorAll('tbody tr[data-resource-row]')).toHaveLength(6);
	});
});
