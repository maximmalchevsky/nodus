import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import Inspector from '../lib/components/inspector/Inspector.svelte';
import LogsTab from '../lib/components/inspector/LogsTab.svelte';
import YamlTab from '../lib/components/inspector/YamlTab.svelte';
import SecretViewer from '../lib/components/inspector/SecretViewer.svelte';
import { getSharedWebSocket } from '../lib/api/websocket';
import { api, ApiClientError } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';
import ComponentHarness from './ComponentHarness.svelte';

describe('Full-page Detail View & Railway Log Explorer', () => {
	let container: HTMLElement;

	beforeEach(() => {
		container = document.createElement('div');
		document.body.appendChild(container);
		vi.restoreAllMocks();
	});

	afterEach(() => {
		container.remove();
		vi.restoreAllMocks();
	});

	const samplePod: RawResource = {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: {
			name: 'test-api-pod',
			namespace: 'default',
			uid: 'pod-uid-12345',
			resourceVersion: '100',
			creationTimestamp: '2026-11-13T10:00:00Z'
		},
		spec: {
			containers: [{ name: 'main-app' }, { name: 'sidecar' }]
		},
		status: {
			phase: 'Running',
			containerStatuses: [
				{ name: 'main-app', state: { running: { startedAt: '2026-11-13T10:00:00Z' } }, ready: true, restartCount: 0 },
				{ name: 'sidecar', state: { running: { startedAt: '2026-11-13T10:00:00Z' } }, ready: true, restartCount: 0 }
			]
		}
	};

	it('should render full-page detail view with breadcrumb bar, back button and tabs', () => {
		const onClose = vi.fn();

		const app = mount(Inspector, {
			target: container,
			props: {
				clusterId: 'cluster-1',
				kind: 'pods',
				resource: samplePod,
				activeTab: 'overview',
				onClose
			}
		});

		flushSync();

		// Full-width detail container
		const detailView = container.querySelector('#detail-view');
		expect(detailView).not.toBeNull();

		// Breadcrumb title
		const title = container.querySelector('.breadcrumb-title');
		expect(title?.textContent?.trim()).toBe('test-api-pod');

		// Back button
		const backBtn = container.querySelector('.btn-back');
		expect(backBtn).not.toBeNull();
		backBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		expect(onClose).toHaveBeenCalledTimes(1);

		// Tab list (Overview, Events, Timeline, YAML, Logs)
		const tabItems = container.querySelectorAll('.tab-item');
		expect(tabItems.length).toBe(5);
		expect(tabItems[0].textContent?.trim()).toBe('Обзор');
		expect(tabItems[1].textContent?.trim()).toBe('Events');
		expect(tabItems[2].textContent?.trim()).toBe('Таймлайн');
		expect(tabItems[3].textContent?.trim()).toBe('YAML');
		expect(tabItems[4].textContent?.trim()).toBe('Логи');

		expect(tabItems[0].getAttribute('aria-selected')).toBe('true');
		expect(tabItems[1].getAttribute('aria-selected')).toBe('false');

		unmount(app);
	});

	it('should navigate tabs with ArrowRight and ArrowLeft keyboard keys and keep focus', async () => {
		const onTabChange = vi.fn();

		const app = mount(Inspector, {
			target: container,
			props: {
				clusterId: 'cluster-1',
				kind: 'pods',
				resource: samplePod,
				activeTab: 'overview',
				onTabChange
			}
		});

		flushSync();

		const overviewTab = container.querySelector('#tab-overview') as HTMLElement;
		expect(overviewTab).not.toBeNull();
		overviewTab.focus();

		// ArrowRight from overview -> events
		overviewTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		flushSync();
		expect(onTabChange).toHaveBeenCalledWith('events');

		await new Promise((r) => setTimeout(r, 10));
		expect(document.activeElement?.id).toBe('tab-events');

		// End key -> logs (last tab)
		const eventsTab = container.querySelector('#tab-events') as HTMLElement;
		eventsTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
		flushSync();
		expect(onTabChange).toHaveBeenCalledWith('logs');

		await new Promise((r) => setTimeout(r, 10));
		expect(document.activeElement?.id).toBe('tab-logs');

		unmount(app);
	});

	it('should render Railway Log Explorer with search, pause, container select, and expand inline row', async () => {
		const ws = getSharedWebSocket();
		const subscribeSpy = vi.spyOn(ws, 'subscribeLogs').mockReturnValue('sub-123');
		const onContainerChange = vi.fn();

		const app = mount(LogsTab, {
			target: container,
			props: {
				clusterId: 'cluster-1',
				pod: samplePod,
				initialContainer: 'main-app',
				onContainerChange
			}
		});

		flushSync();

		// Toolbar container select
		const select = container.querySelector('.log-container-picker') as HTMLSelectElement;
		expect(select).not.toBeNull();
		expect(select.value).toBe('main-app');

		// Initial subscription occurred once for main-app container
		expect(subscribeSpy).toHaveBeenCalledTimes(1);

		// Search input
		const searchInput = container.querySelector('.filter-logs-input-wrap input') as HTMLInputElement;
		expect(searchInput).not.toBeNull();
		searchInput.value = 'error';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();

		// Search input MUST NOT trigger new subscription!
		expect(subscribeSpy).toHaveBeenCalledTimes(1);

		// Pause button
		const pauseBtn = container.querySelector('.tool-icon-btn') as HTMLButtonElement;
		expect(pauseBtn).not.toBeNull();
		pauseBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		// Paused pill visible
		expect(container.querySelector('.pause-pill')).not.toBeNull();
		// Pause MUST NOT trigger new subscription!
		expect(subscribeSpy).toHaveBeenCalledTimes(1);

		// Container switch to 'sidecar' -> exactly ONE new subscription (total: 2)
		select.value = 'sidecar';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		flushSync();

		expect(onContainerChange).toHaveBeenCalledWith('sidecar');
		expect(subscribeSpy).toHaveBeenCalledTimes(2);

		unmount(app);
	});

	it('should NOT resubscribe logs when pod metadata refreshes for the SAME pod UID and container', async () => {
		const ws = getSharedWebSocket();
		const subscribeSpy = vi.spyOn(ws, 'subscribeLogs').mockReturnValue('sub-123');

		let currentPod = { ...samplePod };

		const app = mount(ComponentHarness, {
			target: container,
			props: {
				component: LogsTab,
				initial: { clusterId: 'cluster-1', pod: currentPod, initialContainer: 'main-app' }
			}
		});

		flushSync();
		expect(subscribeSpy).toHaveBeenCalledTimes(1);

		// Simulate pod metadata update from WebSocket watcher (e.g. resourceVersion incremented or labels changed)
		currentPod = {
			...samplePod,
			metadata: {
				...samplePod.metadata,
				resourceVersion: '101',
				labels: { updated: 'true' }
			}
		};

		// Update props on the same mounted instance, not an unrelated local variable.
		app.update({ pod: currentPod });
		flushSync();

		// Crucial verification: NO new subscription was made
		expect(subscribeSpy).toHaveBeenCalledTimes(1);

		unmount(app);
	});

	it('should not force auto-scroll down when user has expanded inline rows', async () => {
		let onLinesCb: (p: { lines: string[] }) => void = () => {};
		const ws = getSharedWebSocket();
		vi.spyOn(ws, 'subscribeLogs').mockImplementation((cfg) => {
			onLinesCb = cfg.onLines;
			return 'sub-456';
		});

		const scrollPod: RawResource = {
			...samplePod,
			metadata: {
				...samplePod.metadata,
				name: 'scroll-pod',
				uid: 'pod-scroll-unique-uid'
			}
		};

		const app = mount(LogsTab, {
			target: container,
			props: {
				clusterId: 'cluster-1',
				pod: scrollPod,
				initialContainer: 'main-app'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		// Feed initial lines
		onLinesCb({ lines: ['2026-11-13T10:00:00Z line 1', '2026-11-13T10:00:01Z line 2'] });
		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		const rows = container.querySelectorAll('.log-row-main');
		expect(rows.length).toBe(2);

		// Click to expand first row
		rows[0].dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		expect(container.querySelector('.log-inline-details')).not.toBeNull();

		const viewport = container.querySelector('.logs-viewport') as HTMLDivElement;
		expect(viewport).not.toBeNull();
		// Set custom scroll position
		viewport.scrollTop = 50;

		// Feed more lines
		onLinesCb({ lines: ['2026-11-13T10:00:02Z line 3', '2026-11-13T10:00:03Z line 4'] });
		flushSync();

		// Expanded details remain present
		expect(container.querySelector('.log-inline-details')).not.toBeNull();
		// Scroll must not be forced to bottom
		expect(viewport.scrollTop).toBe(50);

		unmount(app);
	});

	it('should preserve expandedIDs across search filter cycles and only evict on actual buffer trim', async () => {
		let onLinesCb: (p: { lines: string[] }) => void = () => {};
		const ws = getSharedWebSocket();
		vi.spyOn(ws, 'subscribeLogs').mockImplementation((cfg) => {
			onLinesCb = cfg.onLines;
			return 'sub-filter-expand';
		});

		const filterPod: RawResource = {
			...samplePod,
			metadata: {
				...samplePod.metadata,
				name: 'filter-pod',
				uid: 'pod-filter-unique-uid'
			}
		};

		const app = mount(LogsTab, {
			target: container,
			props: {
				clusterId: 'cluster-1',
				pod: filterPod,
				initialContainer: 'main-app'
			}
		});

		flushSync();
		await new Promise((r) => setTimeout(r, 20));

		// Feed lines: one normal line, one error line
		onLinesCb({ lines: ['2026-11-13T10:00:00Z normal message', '2026-11-13T10:00:01Z ERROR: <error> occurred'] });
		flushSync();

		const rows = container.querySelectorAll('.log-row-main');
		expect(rows.length).toBe(2);

		// Expand the FIRST row (normal message)
		rows[0].dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();
		expect(container.querySelector('.log-inline-details')).not.toBeNull();

		// Apply search filter that only matches the SECOND row ('error')
		const searchInput = container.querySelector('.filter-logs-input-wrap input') as HTMLInputElement;
		searchInput.value = 'error';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();

		// Only 1 row visible (the error line)
		const visibleRows = container.querySelectorAll('.log-row-main');
		expect(visibleRows.length).toBe(1);
		expect(visibleRows[0].parentElement?.dataset.severity).toBe('error');
		const message = visibleRows[0].querySelector('.col-msg')!;
		expect(message.textContent?.trim()).toBe('ERROR: <error> occurred');
		expect([...message.querySelectorAll('mark')].map(mark => mark.textContent)).toEqual(['ERROR', 'error']);

		// Clear search filter: the first row reappears and MUST STILL BE EXPANDED!
		searchInput.value = '';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();

		const restoredRows = container.querySelectorAll('.log-row-main');
		expect(restoredRows.length).toBe(2);
		expect(container.querySelector('.log-inline-details')).not.toBeNull();
		expect(container.textContent).toContain('Длина строки:');

		unmount(app);
	});

	it('should render SecretViewer with masked keys and explicit confirm before reveal', async () => {
		const secretResource: RawResource = {
			apiVersion: 'v1',
			kind: 'Secret',
			metadata: {
				name: 'db-credentials',
				namespace: 'default',
				uid: 'secret-uid-456',
				resourceVersion: '200'
			},
			// @ts-ignore
			dataKeys: ['DB_PASSWORD', 'DB_USER'],
			redacted: true
		};

		const revealSpy = vi.spyOn(api, 'revealSecret').mockResolvedValue({
			key: 'DB_PASSWORD',
			uid: 'secret-uid-456',
			resourceVersion: '200',
			encoding: 'base64',
			value: btoa('super-secret-password-123')
		});

		const app = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'cluster-1',
				secret: secretResource
			}
		});

		flushSync();

		// Keys rendered
		const rows = container.querySelectorAll('.secret-key-row');
		expect(rows.length).toBe(2);

		// Masked preview initially
		const masked = container.querySelectorAll('.secret-masked-preview');
		expect(masked.length).toBe(2);

		// Click reveal button for first key
		const revealBtns = container.querySelectorAll('.btn-sm');
		revealBtns[0].dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		// Confirmation prompt appears
		expect(container.textContent).toContain('Раскрыть?');
		expect(revealSpy).not.toHaveBeenCalled();

		// Click 'Да' to confirm
		const confirmBtn = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Да');
		expect(confirmBtn).toBeDefined();
		confirmBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		expect(revealSpy).toHaveBeenCalledTimes(1);
		expect(revealSpy).toHaveBeenCalledWith(
			'cluster-1',
			'default',
			'db-credentials',
			{
				key: 'DB_PASSWORD',
				uid: 'secret-uid-456',
				resourceVersion: '200',
				confirm: true
			},
			expect.anything()
		);

		// Value is decoded strictly to UTF-8
		expect(container.textContent).toContain('super-secret-password-123');

		unmount(app);
	});

	it('should handle 409 RESOURCE_CHANGED conflict on secret reveal cleanly', async () => {
		const secretResource: RawResource = {
			apiVersion: 'v1',
			kind: 'Secret',
			metadata: {
				name: 'db-credentials',
				namespace: 'default',
				uid: 'secret-uid-456',
				resourceVersion: '200'
			},
			// @ts-ignore
			dataKeys: ['DB_PASSWORD'],
			redacted: true
		};

		vi.spyOn(api, 'revealSecret').mockRejectedValue(
			new ApiClientError(409, 'RESOURCE_CHANGED', 'Объект изменился в кластере')
		);

		const onRefresh = vi.fn();

		const app = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'cluster-1',
				secret: secretResource,
				onRefreshNeeded: onRefresh
			}
		});

		flushSync();

		// Trigger reveal and confirm
		const revealBtn = container.querySelector('button') as HTMLButtonElement;
		revealBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		const confirmBtn = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Да');
		confirmBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		// 409 Conflict error shown cleanly and refresh callback called
		expect(container.textContent).toContain('409 Conflict');
		expect(onRefresh).toHaveBeenCalledTimes(1);

		unmount(app);
	});

	it('omits duplicate UID from Pod header, forwards logMode, and focuses active tab on diagnostic transitions without hijacking watch updates', async () => {
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [], resourceVersion: '1' });
		const ws = getSharedWebSocket();
		const subscribeSpy = vi.spyOn(ws, 'subscribeLogs').mockReturnValue('sub-log');
		const onLogModeChange = vi.fn();

		let view!: ReturnType<typeof mount>;
		view = mount(ComponentHarness, {
			target: container,
			props: {
				component: Inspector,
				initial: {
					clusterId: 'cluster-1',
					kind: 'pods',
					resource: samplePod,
					activeTab: 'overview',
					logMode: 'previous',
					onTabChange: (tab: any) => view.update({ activeTab: tab }),
					onOpenLogs: (c: string, mode?: 'current' | 'previous') => {
						view.update({ activeTab: 'logs', currentContainer: c, logMode: mode ?? 'current' });
					},
					onLogModeChange
				}
			}
		});

		flushSync();
		// Pod header omits duplicate UID while Overview metadata retains it
		const headerText = container.querySelector('.detail-sub-meta')?.textContent || '';
		expect(headerText).not.toContain('pod-uid-12345');
		expect(container.querySelector('#panel-overview')?.textContent).toContain('pod-uid-12345');
		expect(container.querySelector('#detail-view')?.classList.contains('detail-console')).toBe(true);
		// Initial mount must not steal focus to tab
		expect(document.activeElement?.id).not.toBe('tab-overview');

		// Watch MODIFIED update on same Pod must not hijack focus
		const outside = document.createElement('button');
		document.body.appendChild(outside);
		outside.focus();
		view.update({
			resource: {
				...samplePod,
				metadata: { ...samplePod.metadata, resourceVersion: '101' }
			}
		});
		flushSync();
		await new Promise((r) => setTimeout(r, 10));
		expect(document.activeElement).toBe(outside);
		outside.remove();

		// Transition from Overview Diagnostics -> Events focuses #tab-events
		const eventsBtn = Array.from(container.querySelectorAll('#panel-overview button')).find(
			(b) => b.textContent?.trim() === 'Связанные Events'
		) as HTMLButtonElement;
		eventsBtn.click();
		flushSync();
		await new Promise((r) => setTimeout(r, 10));
		expect(document.activeElement?.id).toBe('tab-events');

		// Transition from Overview -> Logs with previous mode focuses #tab-logs and forwards logMode
		view.update({ activeTab: 'overview' });
		flushSync();
		const logBtn = Array.from(container.querySelectorAll('#panel-overview button')).find(
			(b) => b.textContent?.trim() === 'Логи'
		) as HTMLButtonElement;
		logBtn.click();
		flushSync();
		await new Promise((r) => setTimeout(r, 10));
		expect(document.activeElement?.id).toBe('tab-logs');
		expect(subscribeSpy).toHaveBeenCalledTimes(1);

		// Switching to previous via controlled logMode does not start WS and forwards onLogModeChange
		subscribeSpy.mockClear();
		const prevModeBtn = Array.from(container.querySelectorAll('.log-modes button')).find(
			(b) => b.textContent?.trim() === 'Предыдущие'
		) as HTMLButtonElement;
		prevModeBtn.click();
		flushSync();
		expect(onLogModeChange).toHaveBeenCalledWith('previous');
		expect(subscribeSpy).not.toHaveBeenCalled();

		unmount(view);
	});

	it('omits duplicate UID from Node header while retaining it in Metadata and scopes detail-console to Pod/Node', () => {
		const node: RawResource = {
			apiVersion: 'v1',
			kind: 'Node',
			metadata: { name: 'node-worker-2', uid: 'node-uid-999', creationTimestamp: '2026-11-13T10:00:00Z' }
		};
		const nodeApp = mount(Inspector, {
			target: container,
			props: { clusterId: 'cluster-1', kind: 'nodes', resource: node }
		});
		flushSync();
		expect(container.querySelector('#detail-view')?.classList.contains('detail-console')).toBe(true);
		expect(container.querySelector('.detail-sub-meta')?.textContent).not.toContain('node-uid-999');
		expect(container.querySelector('#panel-overview')?.textContent).toContain('node-uid-999');
		unmount(nodeApp);

		const service: RawResource = {
			apiVersion: 'v1',
			kind: 'Service',
			metadata: { name: 'svc-1', namespace: 'default', uid: 'svc-uid-1' },
			spec: { type: 'ClusterIP', clusterIP: '10.0.0.1' }
		};
		const svcApp = mount(Inspector, {
			target: container,
			props: { clusterId: 'cluster-1', kind: 'services', resource: service }
		});
		flushSync();
		expect(container.querySelector('#detail-view')?.classList.contains('detail-console')).toBe(false);
		expect(container.querySelector('.detail-sub-meta')?.textContent).toContain('svc-uid-1');
		unmount(svcApp);
	});
});

// Telemetry lifecycle is covered separately; this suite makes no network calls.
vi.mock(import('../lib/api/telemetry'), async original => ({
	...await original(),
	getMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', usage: {}, partial: true }),
	getPreviousLogs: vi.fn().mockResolvedValue({ text: 'prev-line', truncated: false })
}));
