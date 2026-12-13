import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Overview from '../lib/components/inspector/OverviewTab.svelte';
import Events from '../lib/components/inspector/EventsTab.svelte';
import Workbench from '../lib/components/resources/ResourceWorkbench.svelte';
import Logs from '../lib/components/inspector/LogsTab.svelte';
import { api } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';

const mocks = vi.hoisted(() => ({ goto: vi.fn(), subscribeLogs: vi.fn((_config: any) => 'logs'), subscribeResources: vi.fn(() => 'resources'), unsubscribe: vi.fn(), updateResourceVersion: vi.fn(), page: { url: new URL('http://localhost/c/c1/resources/pods/apps/test?ns=apps&tab=overview&keep=yes') } }));
vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('$app/state', () => ({ page: mocks.page }));
vi.mock('../lib/api/websocket', () => ({ getSharedWebSocket: () => mocks }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(false),
	forwardPage: () => '/unused'
}));
let app: Record<string, any> | undefined;
let target: HTMLDivElement;
const pod = (): RawResource => ({ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'test', namespace: 'apps', uid: 'pod-uid' }, spec: { containers: [{ name: 'api' }], initContainers: [{ name: 'setup' }] }, status: { phase: 'Pending', conditions: [{ type: 'Ready', status: 'Unknown' }], containerStatuses: [{ name: 'api', state: { waiting: { reason: 'PodInitializing' } } }], initContainerStatuses: [{ name: 'setup', state: { running: {} } }] } });
function start(component: any, props: any) { target = document.createElement('div'); document.body.append(target); app = mount(component, { target, props }); }
async function settle() { flushSync(); await tick(); await Promise.resolve(); flushSync(); }
afterEach(async () => { if (app) await unmount(app); app = undefined; target?.remove(); vi.restoreAllMocks(); vi.clearAllMocks(); });

describe('Pod diagnostic integration', () => {
	it('shows init and Unknown, escapes API text and does not fetch Events from Overview', async () => {
		const p = pod(); (p.status as any).message = '<img src=x onerror=alert(1)>';
		const load = vi.spyOn(api, 'getAllResources'); const events = vi.fn(); const logs = vi.fn();
		start(Overview, { clusterId: 'c1', kind: 'pods', resource: p, onOpenEvents: events, onOpenLogs: logs }); await settle();
		expect(target.textContent).toContain('init / setup'); expect(target.textContent).toContain('Unknown');
		expect(target.textContent).toContain('<img src=x'); expect(target.querySelector('img')).toBeNull();
		expect(target.textContent).toContain('Перезапусков: —'); expect(load).not.toHaveBeenCalled();
		[...target.querySelectorAll('button')].find(b => b.textContent === 'Связанные Events')!.click(); expect(events).toHaveBeenCalledOnce();
		const setup = [...target.querySelectorAll('button')].find(b => b.textContent === 'Логи' && !b.disabled)!;
		setup.click(); expect(logs).toHaveBeenCalledWith('setup');
	});
	it('opens logs from an explicitly container-bound probe Event only', async () => {
		const p = pod(); const logs = vi.fn();
		const e = (name: string, fieldPath?: string, uid = 'pod-uid'): RawResource => ({ apiVersion: 'v1', kind: 'Event', metadata: { name, uid: name }, involvedObject: { kind: 'Pod', name: 'test', namespace: 'apps', uid, fieldPath }, reason: 'Unhealthy', message: 'Readiness probe failed', type: 'Warning' });
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [e('explicit', 'spec.initContainers{setup}'), e('no-field'), e('old', 'spec.initContainers{setup}', 'old-uid')], resourceVersion: '1' });
		start(Events, { clusterId: 'c1', resource: p, onOpenLogs: logs }); await settle();
		expect(target.textContent).toContain('Readiness probe failed');
		const buttons = [...target.querySelectorAll('button')].filter(b => b.textContent === 'Логи: setup'); expect(buttons).toHaveLength(1);
		buttons[0].click(); expect(logs).toHaveBeenCalledWith('setup');
	});
	it('updates tab and container in one navigation, preserving other query parameters', async () => {
		const p = pod();
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [p], resourceVersion: '1' });
		vi.spyOn(api, 'getResource').mockResolvedValue(p);
		start(Workbench, { clusterId: 'c1', resource: 'pods', selectedItemNamespace: 'apps', selectedItemName: 'test' });
		await settle(); await settle(); mocks.goto.mockClear();
		const button = [...target.querySelectorAll<HTMLButtonElement>('#panel-overview button')].find(b => b.textContent === 'Логи' && !b.disabled)!;
		expect(button).toBeDefined(); button.click();
		expect(mocks.goto).toHaveBeenCalledTimes(1);
		const url = new URL(mocks.goto.mock.calls[0][0], 'http://localhost');
		expect(url.searchParams.get('tab')).toBe('logs'); expect(url.searchParams.get('container')).toBe('setup');
		expect(url.searchParams.get('ns')).toBe('apps'); expect(url.searchParams.get('keep')).toBe('yes');
	});
	it('subscribes to the running init of a Pending Pod, not to a waiting container', async () => {
		start(Logs, { clusterId: 'c1', pod: pod(), initialContainer: 'setup' }); await settle();
		expect(mocks.subscribeLogs).toHaveBeenCalledTimes(1); expect(mocks.subscribeLogs.mock.calls[0][0].container).toBe('setup');
	});
	it('places Pod diagnostics and previous-log shortcut before metadata/metrics while keeping node metrics first', async () => {
		const finishedAt = '2026-11-20T11:55:00Z';
		const crashing: RawResource = {
			apiVersion: 'v1', kind: 'Pod', metadata: { name: 'crash-pod', namespace: 'apps', uid: 'crash-uid' },
			spec: { containers: [{ name: 'api' }] },
			status: {
				phase: 'Running',
				conditions: [{ type: 'Ready', status: 'False' }],
				containerStatuses: [{
					name: 'api', ready: false, restartCount: 4,
					state: { waiting: { reason: 'CrashLoopBackOff', message: 'back-off 5m' } },
					lastState: { terminated: { exitCode: 1, reason: 'Error', finishedAt } }
				}]
			}
		};
		const logs = vi.fn();
		start(Overview, { clusterId: 'c1', kind: 'pods', resource: crashing, onOpenEvents: vi.fn(), onOpenLogs: logs });
		await settle();
		const text = target.textContent || '';
		expect(text.indexOf('CrashLoopBackOff')).toBeGreaterThan(-1);
		expect(text.indexOf('CrashLoopBackOff')).toBeLessThan(text.indexOf('Метаданные'));
		expect(text.indexOf('Метаданные')).toBeLessThan(text.indexOf('CPU и память'));
		expect(text).toContain('status.containerStatuses[name=api].state.waiting');
		expect(text).toContain('Перезапуски');
		const formattedFinishedAt = new Date(finishedAt).toLocaleString('ru-RU');
		expect(target.querySelector('[aria-label="Диагностика Pod"]')?.textContent).toContain(formattedFinishedAt);
		expect(target.querySelector('.overview-scroll')?.classList.contains('overview-console')).toBe(true);
		expect(text).toContain('Условия Pod');
		expect(text).not.toContain('Условия Pod (Conditions)');
		const prevBtn = [...target.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Предыдущие логи: api')!;
		expect(prevBtn).toBeDefined();
		prevBtn.click();
		expect(logs).toHaveBeenCalledWith('api', 'previous');

		await unmount(app!); app = undefined; target.remove();
		const node: RawResource = {
			apiVersion: 'v1',
			kind: 'Node',
			metadata: { name: 'n1', uid: 'node-uid' },
			status: {
				addresses: [{ type: 'InternalIP', address: '10.0.0.10' }]
			}
		};
		start(Overview, { clusterId: 'c1', kind: 'nodes', resource: node });
		await settle();
		const nodeText = target.textContent || '';
		expect(nodeText.indexOf('CPU и память')).toBeLessThan(nodeText.indexOf('Метаданные'));
		expect(target.querySelector('.overview-scroll')?.classList.contains('overview-console')).toBe(true);
		expect(nodeText).toContain('Сведения об узле');
		expect(nodeText).not.toContain('Сведения об узле (Node Info)');
		expect(nodeText).toContain('Сетевые адреса');
		expect(nodeText).not.toContain('Сетевые адреса (Addresses)');
	});
	it('does not show previous logs without lastState.terminated and shows honest status in waiting LogsTab', async () => {
		const p = pod();
		const logs = vi.fn();
		start(Overview, { clusterId: 'c1', kind: 'pods', resource: p, onOpenLogs: logs });
		await settle();
		expect(target.textContent).not.toContain('Предыдущие логи');
		await unmount(app!); app = undefined; target.remove();

		start(Logs, { clusterId: 'c1', pod: p, initialContainer: 'api' });
		await settle();
		expect(mocks.subscribeLogs).not.toHaveBeenCalled();
		expect(target.textContent).toContain('Поток недоступен');
		expect(target.textContent).not.toContain('Поток активен');
	});
	it('offers previous logs from EventsTab only when lastState.terminated is present', async () => {
		const p = pod();
		(p.status as any).containerStatuses = [{
			name: 'api', ready: false, restartCount: 2,
			state: { waiting: { reason: 'CrashLoopBackOff' } },
			lastState: { terminated: { exitCode: 1, reason: 'Error' } }
		}];
		const logs = vi.fn();
		const ev: RawResource = { apiVersion: 'v1', kind: 'Event', metadata: { name: 'e1', uid: 'e1' }, involvedObject: { kind: 'Pod', name: 'test', namespace: 'apps', uid: 'pod-uid', fieldPath: 'spec.containers{api}' }, reason: 'BackOff', message: 'Back-off restarting', type: 'Warning' };
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [ev], resourceVersion: '1' });
		start(Events, { clusterId: 'c1', resource: p, onOpenLogs: logs });
		await settle();
		const prevBtn = [...target.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Предыдущие логи: api')!;
		expect(prevBtn).toBeDefined();
		prevBtn.click();
		expect(logs).toHaveBeenCalledWith('api', 'previous');
	});
});

// Telemetry lifecycle is covered separately; this suite makes no network calls.
vi.mock(import('../lib/api/telemetry'), async original => ({
	...await original(),
	getMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', usage: {}, partial: true }),
	getNodesMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', items: [] }),
	getPodsMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', items: [] })
}));
