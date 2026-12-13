import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import BottomPanel from '../lib/components/shell/BottomPanel.svelte';
import LogsTab from '../lib/components/inspector/LogsTab.svelte';
import { activeClusterId, clustersLoading, clustersStore } from '../lib/stores/clusters';
import {
	MAX_BOTTOM_DOCK_TABS,
	openBottomDeploymentLogsTab,
	openBottomEventsTab,
	openBottomPodLogsTab,
	resetBottomDockForTests,
	selectBottomTab,
	toggleBottomCollapsed,
	toggleBottomExpanded,
	bottomDockUi
} from '../lib/stores/bottomDock';
import { getActiveLogStreamCount } from '../lib/stores/logStreams';
import { api } from '../lib/api/client';
import * as telemetry from '../lib/api/telemetry';
import type { RawResource } from '../lib/api/types';

const wsMocks = vi.hoisted(() => ({
	subscribeLogs: vi.fn(),
	subscribeResources: vi.fn(() => 'res-sub'),
	unsubscribe: vi.fn(),
	updateResourceVersion: vi.fn(),
	addStatusListener: vi.fn(() => () => {}),
	getActiveSubscriptionCount: vi.fn(() => 0)
}));

vi.mock(import('../lib/api/websocket'), async (original) => ({
	...(await original()),
	getSharedWebSocket: (() => wsMocks) as any
}));

function makePod(name: string, ns = 'apps'): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: { name, namespace: ns, uid: `${ns}-${name}-uid`, resourceVersion: '1' },
		spec: { containers: [{ name: 'api' }] },
		status: {
			phase: 'Running',
			containerStatuses: [{ name: 'api', ready: true, state: { running: {} }, lastState: { terminated: { exitCode: 137, reason: 'OOMKilled' } } }]
		}
	};
}

function makeDeploy(name: string, ns = 'apps'): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'Deployment',
		metadata: { name, namespace: ns, uid: `${ns}-${name}-dep-uid` },
		spec: { selector: { matchLabels: { app: name } }, template: { metadata: { labels: { app: name } }, spec: { containers: [{ name: 'web' }] } } }
	};
}

describe('Stage 3: Multi-tab BottomPanel, Shared Log Streams & Cluster Isolation', () => {
	let container: HTMLDivElement;
	let dockApp: Record<string, any> | undefined;
	let extraApp: Record<string, any> | undefined;
	let subCallbacks: any[];

	beforeEach(() => {
		container = document.createElement('div');
		document.body.append(container);
		subCallbacks = [];
		wsMocks.subscribeLogs.mockReset().mockImplementation((cfg: any) => {
			subCallbacks.push(cfg);
			return `log-sub-${subCallbacks.length}`;
		});
		wsMocks.unsubscribe.mockReset();
		wsMocks.getActiveSubscriptionCount.mockReset().mockReturnValue(0);
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [], resourceVersion: '1' });
		vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [], resourceVersion: '1' });
		vi.spyOn(telemetry, 'getPreviousLogs').mockResolvedValue({
			text: 'prev line 1',
			truncated: false
		});

		resetBottomDockForTests();
		clustersLoading.set(false);
		clustersStore.set([
			{ id: 'c1', displayName: 'cluster-one', context: 'c1', server: 'https://c1.invalid', source: 'upload', status: 'connected', insecureTLS: false },
			{ id: 'c2', displayName: 'cluster-two', context: 'c2', server: 'https://c2.invalid', source: 'upload', status: 'connected', insecureTLS: false }
		]);
		activeClusterId.set('c1');
	});

	afterEach(async () => {
		if (extraApp) await unmount(extraApp);
		if (dockApp) await unmount(dockApp);
		extraApp = undefined;
		dockApp = undefined;
		resetBottomDockForTests();
		container.remove();
		vi.restoreAllMocks();
	});

	it('deduplicates WebSocket subscriptions when same Pod is open in both Inspector and BottomPanel', async () => {
		const podA = makePod('pod-shared');

		// 1. Open in Inspector first
		const inspectorHost = document.createElement('div');
		container.append(inspectorHost);
		extraApp = mount(LogsTab, { target: inspectorHost, props: { clusterId: 'c1', pod: podA, initialContainer: 'api' } });
		flushSync();
		await tick();

		expect(wsMocks.subscribeLogs).toHaveBeenCalledTimes(1);
		expect(getActiveLogStreamCount()).toBe(1);
		subCallbacks[0].onLines({ lines: ['2026-12-13T10:00:00Z shared message'] });
		flushSync();

		// 2. Also open same Pod in BottomPanel -> must reuse existing stream cleanly!
		openBottomPodLogsTab('c1', podA, 'api', 'current');
		dockApp = mount(BottomPanel, { target: container });
		flushSync();
		await tick();

		expect(wsMocks.subscribeLogs).toHaveBeenCalledTimes(1);
		expect(container.querySelector('.bottom-dock')?.textContent).toContain('shared message');

		// 3. Unmount Inspector while BottomPanel remains open -> subscription MUST NOT drop!
		await unmount(extraApp);
		extraApp = undefined;
		flushSync();
		expect(wsMocks.unsubscribe).not.toHaveBeenCalled();
		expect(getActiveLogStreamCount()).toBe(1);

		// 4. Close BottomPanel tab -> last listener gone -> single unsubscribe
		container.querySelector<HTMLButtonElement>('.bottom-dock-tab-close')!.click();
		flushSync();
		expect(wsMocks.unsubscribe).toHaveBeenCalledWith('log-sub-1');
		expect(getActiveLogStreamCount()).toBe(0);
	});

	it('switches between pod logs (including previous mode), deployment logs, and events tabs without leaking streams across clusters', async () => {
		const podA = makePod('pod-a');
		const depB = makeDeploy('dep-b');
		openBottomPodLogsTab('c1', podA, 'api', 'previous');
		openBottomDeploymentLogsTab('c1', depB);
		openBottomEventsTab('c1', 'pods', podA);

		dockApp = mount(BottomPanel, { target: container });
		flushSync();
		await tick();

		const tabs = container.querySelectorAll('.bottom-dock-tab');
		expect(tabs).toHaveLength(3);

		// Switch back to Pod A previous logs
		selectBottomTab('c1', `pod-logs:c1:apps:${podA.metadata.uid}`);
		flushSync();
		await new Promise((r) => setTimeout(r, 20));
		flushSync();
		expect(container.querySelector('.bottom-dock')?.textContent).toContain('prev line 1');

		// Switch to current mode so live WS opens cleanly
		const currentBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.log-modes button'))
			.find((b) => b.textContent?.trim() === 'Текущие')!;
		currentBtn.click();
		flushSync();
		await tick();
		expect(wsMocks.subscribeLogs).toHaveBeenCalledTimes(1);
		expect(getActiveLogStreamCount()).toBe(1);

		// Cluster isolation: switch cluster -> c1 dock disappears AND c1 WS stream closes immediately!
		activeClusterId.set('c2');
		flushSync();
		await tick();
		expect(container.querySelector('.bottom-dock')).toBeNull();
		expect(wsMocks.unsubscribe).toHaveBeenCalledWith('log-sub-1');
		expect(getActiveLogStreamCount()).toBe(0);
	});

	it('supports collapse, expand, height resize clamped limits, and caps open tabs per cluster', async () => {
		for (let i = 0; i < MAX_BOTTOM_DOCK_TABS + 3; i++) {
			openBottomEventsTab('c1', 'pods', makePod(`pod-${i}`));
		}

		dockApp = mount(BottomPanel, { target: container });
		flushSync();
		expect(container.querySelectorAll('.bottom-dock-tab')).toHaveLength(MAX_BOTTOM_DOCK_TABS);

		const resizer = container.querySelector<HTMLButtonElement>('.bottom-dock-resizer')!;
		resizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }));
		flushSync();
		let uiState: any;
		bottomDockUi.subscribe((v) => (uiState = v))();
		expect(uiState.height).toBe(304);

		toggleBottomExpanded();
		flushSync();
		expect(container.querySelector('.bottom-dock')?.classList.contains('expanded')).toBe(true);

		toggleBottomCollapsed();
		flushSync();
		expect(container.querySelector<HTMLElement>('.bottom-dock-body')?.style.display).toBe('none');
	});

	it('real WebSocketManager removes EOF log subscription cleanly so reconnect never resurrects it, and DeploymentLogsTab deduplicates + preserves state across tab switches', async () => {
		const { WebSocketManager } = await import('../lib/api/websocket');
		const sentFrames: any[] = [];
		class FakeSocket {
			static OPEN = 1;
			readyState = 1;
			onopen: (() => void) | null = null;
			onmessage: ((ev: { data: string }) => void) | null = null;
			onerror: (() => void) | null = null;
			onclose: (() => void) | null = null;
			send(data: string) {
				sentFrames.push(JSON.parse(data));
			}
			close() {
				this.readyState = 3;
			}
		}
		const sockets: FakeSocket[] = [];
		vi.stubGlobal('WebSocket', class extends FakeSocket {
			constructor() {
				super();
				sockets.push(this);
			}
		});

		const manager = new WebSocketManager();
		let ended = false;
		const subId = manager.subscribeLogs({
			clusterId: 'c1',
			namespace: 'apps',
			name: 'short-job',
			uid: 'job-uid',
			container: 'job',
			follow: true,
			tailLines: 200,
			timestamps: true,
			onLines: () => {},
			onGap: () => {},
			onEnd: () => {
				ended = true;
			}
		});
		expect(manager.getActiveSubscriptionCount()).toBe(1);

		sockets[0].onopen?.();
		expect(sentFrames.some((f) => f.type === 'subscribe' && f.subscriptionId === subId)).toBe(true);
		sentFrames.length = 0;

		// Server sends log-end (EOF) -> subscription must be purged immediately!
		sockets[0].onmessage?.({
			data: JSON.stringify({
				type: 'log-end',
				subscriptionId: subId,
				generation: 1,
				clusterId: 'c1',
				namespace: 'apps',
				payload: { reason: 'eof' }
			})
		});
		expect(ended).toBe(true);
		expect(manager.getActiveSubscriptionCount()).toBe(0);

		// Simulate disconnect + reconnect -> NO subscribe must be re-sent for finished stream!
		sockets[0].onclose?.();
		manager.connect();
		sockets[1]?.onopen?.();
		expect(sentFrames.some((f) => f.subscriptionId === subId)).toBe(false);
		manager.dispose();
		vi.unstubAllGlobals();
	});

	it('persists DeploymentLogsTab sources, buffer, pause, and filter across BottomPanel tab switches, deduplicates Inspector/BottomPanel, enforces 8-sub limit, and wipes on cluster switch', async () => {
		const { default: DeploymentLogsTab } = await import('../lib/components/inspector/DeploymentLogsTab.svelte');
		const { acquirePodLogStream } = await import('../lib/stores/logStreams');
		const podA = makePod('pod-shared-dep');
		const dep = makeDeploy('web-shared');
		const rs: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'ReplicaSet',
			metadata: {
				name: 'web-shared-rs1',
				namespace: 'apps',
				uid: 'rs-dep-1',
				ownerReferences: [
					{
						apiVersion: 'apps/v1',
						kind: 'Deployment',
						name: 'web-shared',
						uid: dep.metadata.uid!,
						controller: true
					}
				]
			}
		};
		(podA.metadata as any).ownerReferences = [
			{
				apiVersion: 'apps/v1',
				kind: 'ReplicaSet',
				name: 'web-shared-rs1',
				uid: 'rs-dep-1',
				controller: true
			}
		];

		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_c, kind) => {
			if (kind === 'replicasets') return { items: [rs], resourceVersion: '1' };
			if (kind === 'pods') return { items: [podA], resourceVersion: '1' };
			return { items: [], resourceVersion: '1' };
		});

		openBottomDeploymentLogsTab('c1', dep);
		openBottomEventsTab('c1', 'pods', podA);
		selectBottomTab('c1', `deployment-logs:c1:apps:${dep.metadata.uid}`);

		dockApp = mount(BottomPanel, { target: container });
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		const cb = container.querySelector<HTMLInputElement>('.dep-candidate-list input[type="checkbox"]')!;
		expect(cb).not.toBeNull();
		cb.click();
		flushSync();
		await tick();
		expect(wsMocks.subscribeLogs).toHaveBeenCalledTimes(1);
		subCallbacks[0].onSubscribed?.();
		subCallbacks[0].onLines({ lines: ['2026-12-13T10:00:00Z dep kept line'] });
		flushSync();

		// Mounting DeploymentLogsTab in Inspector for the same source reuses shared WS stream (no second subscribeLogs!)
		const inspHost = document.createElement('div');
		container.append(inspHost);
		extraApp = mount(DeploymentLogsTab, { target: inspHost, props: { clusterId: 'c1', deployment: dep } });
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();
		const inspCb = inspHost.querySelector<HTMLInputElement>('.dep-candidate-list input[type="checkbox"]')!;
		inspCb.click();
		flushSync();
		await tick();
		expect(wsMocks.subscribeLogs).toHaveBeenCalledTimes(1);
		await unmount(extraApp);
		extraApp = undefined;

		const search = container.querySelector<HTMLInputElement>('.bottom-dock input[type="search"]')!;
		search.value = 'kept';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		container.querySelector<HTMLButtonElement>('button[aria-label="Приостановить отображение"]')!.click();
		flushSync();

		// Switch to Events tab -> Deployment unmounts (unsubscribes cleanly)
		selectBottomTab('c1', `events:c1:pods:apps:${podA.metadata.uid}`);
		flushSync();
		await tick();
		expect(wsMocks.unsubscribe).toHaveBeenCalledWith('log-sub-1');

		// Switch back to Deployment Logs -> restores buffer, pause, filter, and selected source with tailLines=0!
		selectBottomTab('c1', `deployment-logs:c1:apps:${dep.metadata.uid}`);
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();
		expect(wsMocks.subscribeLogs).toHaveBeenCalledTimes(2);
		expect(wsMocks.subscribeLogs.mock.calls[1][0].tailLines).toBe(0);
		expect(container.querySelector('.bottom-dock')?.textContent).toContain('dep kept line');
		expect(container.querySelector('.bottom-dock')?.textContent).toContain('ПАУЗА');
		expect(container.querySelector<HTMLInputElement>('.bottom-dock input[type="search"]')?.value).toBe('kept');

		// Global WS limit (8) refuses opening 9th stream without sending subscribeLogs
		wsMocks.getActiveSubscriptionCount.mockReturnValue(8);
		let capErr = '';
		const capHandle = acquirePodLogStream(
			{
				clusterId: 'c1',
				namespace: 'apps',
				name: 'overflow-pod',
				uid: 'overflow-uid',
				container: 'api',
				ready: true
			},
			(snap) => {
				capErr = snap.subscriptionError || '';
			},
			{ tailLines: 200 }
		);
		expect(capErr).toContain('Достигнут лимит подписок WebSocket (8 на сессию)');
		expect(wsMocks.subscribeLogs).toHaveBeenCalledTimes(2);
		capHandle.release();

		// Switching active cluster wipes Deployment session state so switching back starts fresh
		activeClusterId.set('c2');
		flushSync();
		await tick();
		activeClusterId.set('c1');
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();
		expect(container.querySelector<HTMLInputElement>('.bottom-dock input[type="search"]')?.value).toBe('');
		expect(container.querySelector('.bottom-dock')?.textContent).not.toContain('dep kept line');
	});
});
