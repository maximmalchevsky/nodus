import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ComponentHarness from './ComponentHarness.svelte';
import EventsTab from '../lib/components/inspector/EventsTab.svelte';
import Inspector from '../lib/components/inspector/Inspector.svelte';
import { api, ApiClientError } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';

let app: Record<string, any> | undefined;
let target: HTMLDivElement;
const resource: RawResource = { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'same-name', namespace: 'apps', uid: 'new-uid' } };
function event(name: string, uid: string | undefined, namespace = 'apps'): RawResource {
	return { apiVersion: 'v1', kind: 'Event', metadata: { name, namespace: 'apps', uid: name }, involvedObject: { kind: 'Pod', name: 'same-name', namespace, uid }, message: name, reason: 'Scheduled' };
}
async function settle() { flushSync(); await tick(); await Promise.resolve(); flushSync(); }
function start() {
	target = document.createElement('div'); document.body.append(target);
	app = mount(ComponentHarness, { target, props: { component: EventsTab, initial: { clusterId: 'test-cluster', resource } } });
	return app;
}
afterEach(async () => { if (app) await unmount(app); app = undefined; target?.remove(); vi.restoreAllMocks(); });

describe('Related Events identity and RBAC', () => {
	it('prefers UID over a reused name, and uses exact namespace/name only without an event UID', async () => {
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [event('current-event', 'new-uid'), event('old-object-event', 'old-uid'), event('fallback-event', undefined), event('other-namespace-event', undefined, 'other')], resourceVersion: '1' });
		start(); await settle();
		expect(target.textContent).toContain('current-event');
		expect(target.textContent).toContain('fallback-event');
		expect(target.textContent).not.toContain('old-object-event');
		expect(target.textContent).not.toContain('other-namespace-event');
	});
	it('keeps a real Events 403 distinct from an empty event list', async () => {
		vi.spyOn(api, 'getAllResources').mockRejectedValue(new ApiClientError(403, 'FORBIDDEN', 'denied'));
		start(); await settle();
		expect(target.textContent).toContain('403 Forbidden');
		expect(target.textContent).not.toContain('События отсутствуют');
	});
	it('reloads on actual object identity changes and ignores late results from the prior object', async () => {
		let resolveOld!: (value: any) => void;
		const oldRequest = new Promise<any>(resolve => { resolveOld = resolve; });
		const get = vi.spyOn(api, 'getAllResources').mockImplementationOnce(() => oldRequest).mockResolvedValue({ items: [event('replacement-event', 'replacement-uid')], resourceVersion: '2' });
		const view = start(); await settle();
		view.update({ resource: { ...resource, metadata: { ...resource.metadata, uid: 'replacement-uid' } } });
		await settle();
		expect(get).toHaveBeenCalledTimes(2);
		resolveOld({ items: [event('late-old-event', 'new-uid')], resourceVersion: '1' });
		await settle();
		expect(target.textContent).toContain('replacement-event');
		expect(target.textContent).not.toContain('late-old-event');
	});

	it('renders Pod Events as a message-first list without card chrome, keeping sorting, repeat count, and non-Pod table intact', async () => {
		const pod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'crash-pod', namespace: 'apps', uid: 'pod-uid' },
			spec: { containers: [{ name: 'api' }] },
			status: {
				phase: 'Running',
				containerStatuses: [
					{
						name: 'api',
						ready: false,
						state: { waiting: { reason: 'CrashLoopBackOff' } },
						lastState: { terminated: { exitCode: 1, reason: 'Error' } }
					}
				]
			}
		};
		const olderNormal: RawResource = {
			apiVersion: 'v1',
			kind: 'Event',
			metadata: { name: 'ev-normal', namespace: 'apps', uid: 'ev-normal', creationTimestamp: '2026-11-20T10:00:00Z' },
			involvedObject: { kind: 'Pod', name: 'crash-pod', namespace: 'apps', uid: 'pod-uid' },
			type: 'Normal',
			reason: 'Scheduled',
			source: { component: 'default-scheduler' },
			lastTimestamp: '2026-11-20T10:00:00Z',
			count: 1,
			message: 'Successfully assigned apps/crash-pod to node-worker-1'
		};
		const newerWarning: RawResource = {
			apiVersion: 'v1',
			kind: 'Event',
			metadata: { name: 'ev-warn', namespace: 'apps', uid: 'ev-warn', creationTimestamp: '2026-11-20T10:05:00Z' },
			involvedObject: { kind: 'Pod', name: 'crash-pod', namespace: 'apps', uid: 'pod-uid', fieldPath: 'spec.containers{api}' },
			type: 'Warning',
			reason: 'BackOff',
			reportingComponent: 'kubelet',
			eventTime: '2026-11-20T10:05:00Z',
			count: 4,
			message: 'Back-off restarting failed container api in pod crash-pod_apps'
		};

		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [olderNormal, newerWarning], resourceVersion: '1' });
		const onOpenLogs = vi.fn();
		target = document.createElement('div');
		document.body.append(target);
		app = mount(Inspector, {
			target,
			props: { clusterId: 'c1', kind: 'pods', resource: pod, activeTab: 'events', onOpenLogs }
		});
		await settle();

		expect(target.querySelector('.events-console')).not.toBeNull();
		expect(target.querySelector('.events-console .detail-section')).toBeNull();
		expect(target.querySelector('.events-console table.res-table')).toBeNull();

		const rows = Array.from(target.querySelectorAll('.pod-event-row'));
		expect(rows).toHaveLength(2);
		expect(rows[0].classList.contains('pod-event-warning')).toBe(true);
		expect(rows[0].textContent).toContain('BackOff');
		expect(rows[0].textContent).toContain('×4');
		expect(rows[0].textContent).toContain('kubelet');
		expect(rows[1].classList.contains('pod-event-warning')).toBe(false);
		expect(rows[1].textContent).toContain('Normal');
		expect(rows[1].textContent).not.toContain('×1');

		const refreshBtn = target.querySelector<HTMLButtonElement>('.events-refresh')!;
		expect(refreshBtn.type).toBe('button');

		const currentLogsBtn = Array.from(rows[0].querySelectorAll('button')).find(b => b.textContent?.trim() === 'Логи: api')!;
		expect(currentLogsBtn.disabled).toBe(true);
		const prevLogsBtn = Array.from(rows[0].querySelectorAll('button')).find(b => b.textContent?.trim() === 'Предыдущие логи: api')!;
		expect(prevLogsBtn.disabled).toBe(false);
		prevLogsBtn.click();
		expect(onOpenLogs).toHaveBeenCalledWith('api', 'previous');

		await unmount(app);
		app = undefined;
		target.remove();

		const deployment: RawResource = { apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: 'web', namespace: 'apps', uid: 'dep-uid' } };
		const depEvent: RawResource = { apiVersion: 'v1', kind: 'Event', metadata: { name: 'ev-dep', namespace: 'apps', uid: 'ev-dep' }, involvedObject: { kind: 'Deployment', name: 'web', namespace: 'apps', uid: 'dep-uid' }, reason: 'ScalingReplicaSet', message: 'Scaled up replica set web-7f98d to 2' };
		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [depEvent], resourceVersion: '1' });
		target = document.createElement('div');
		document.body.append(target);
		app = mount(Inspector, {
			target,
			props: { clusterId: 'c1', kind: 'deployments', resource: deployment, activeTab: 'events' }
		});
		await settle();

		expect(target.querySelector('.events-console')).toBeNull();
		expect(target.querySelector('.detail-section table.res-table')).not.toBeNull();
		expect(target.textContent).toContain('Scaled up replica set web-7f98d to 2');
	});
});
