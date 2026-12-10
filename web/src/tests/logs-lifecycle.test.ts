import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ComponentHarness from './ComponentHarness.svelte';
import LogsTab from '../lib/components/inspector/LogsTab.svelte';
import { getSharedWebSocket } from '../lib/api/websocket';
import type { RawResource } from '../lib/api/types';

function pod(name: string): RawResource {
	return {
		apiVersion: 'v1', kind: 'Pod',
		metadata: { name, namespace: 'apps', uid: `${name}-uid`, resourceVersion: '1' },
		spec: { containers: [{ name: 'api' }, { name: 'sidecar' }] },
		status: { phase: 'Running', containerStatuses: ['api', 'sidecar'].map(name => ({ name, state: { running: {} } })) }
	};
}

async function settle() {
	flushSync();
	await tick();
	flushSync();
}

describe('LogsTab lifecycle on the same mounted component', () => {
	let target: HTMLDivElement;
	let app: { update: (next: Record<string, any>) => void } | undefined;
	const ws = getSharedWebSocket();
	let subscriptions: Parameters<typeof ws.subscribeLogs>[0][];

	beforeEach(() => {
		target = document.createElement('div');
		document.body.append(target);
		subscriptions = [];
		vi.spyOn(ws, 'subscribeLogs').mockImplementation(config => {
			subscriptions.push(config);
			return `lifecycle-${subscriptions.length}`;
		});
		vi.spyOn(ws, 'unsubscribe').mockImplementation(() => {});
	});

	afterEach(async () => {
		if (app) await unmount(app);
		app = undefined;
		target.remove();
		vi.restoreAllMocks();
	});

	function start(resource: RawResource, initialContainer = 'api') {
		app = mount(ComponentHarness, { target, props: {
			component: LogsTab,
			initial: { clusterId: 'test-cluster', pod: resource, initialContainer }
		} });
		return app;
	}

	it('does not resubscribe on actual metadata prop updates, but cancels the previous UID', async () => {
		const resource = pod('metadata-lifecycle');
		const view = start(resource);
		await settle();
		expect(subscriptions).toHaveLength(1);
		view.update({ pod: { ...resource, metadata: { ...resource.metadata, resourceVersion: '2', labels: { changed: 'true' } } } });
		await settle();
		expect(subscriptions).toHaveLength(1);
		expect(ws.unsubscribe).not.toHaveBeenCalled();
		view.update({ pod: { ...resource, metadata: { ...resource.metadata, uid: 'replacement-uid', resourceVersion: '3' } } });
		await settle();
		expect(ws.unsubscribe).toHaveBeenCalledWith('lifecycle-1');
		expect(subscriptions).toHaveLength(2);
		expect(subscriptions[1].uid).toBe('replacement-uid');
	});

	it('follows container query prop changes and restores cached targets with tailLines zero', async () => {
		const view = start(pod('url-container-lifecycle'));
		await settle();
		subscriptions[0].onLines({ lines: ['2026-11-15T00:00:00Z original api line'] });
		await settle();
		view.update({ initialContainer: 'sidecar' });
		await settle();
		expect((target.querySelector('select') as HTMLSelectElement).value).toBe('sidecar');
		expect(ws.unsubscribe).toHaveBeenCalledWith('lifecycle-1');
		expect(subscriptions).toHaveLength(2);
		expect(subscriptions[1].container).toBe('sidecar');
		view.update({ initialContainer: 'api' });
		await settle();
		expect(subscriptions).toHaveLength(3);
		expect(subscriptions[2].container).toBe('api');
		expect(subscriptions[2].tailLines).toBe(0);
		expect(target.textContent).toContain('original api line');
	});

	it('shows EOF after final lines without reconnecting the log subscription', async () => {
		start(pod('eof-lifecycle'));
		await settle();
		subscriptions[0].onLines({ lines: ['2026-11-15T00:00:00Z final log line'] });
		subscriptions[0].onEnd?.({ reason: 'eof' });
		await settle();
		expect(target.textContent).toContain('final log line');
		expect(target.textContent).toContain('Поток завершён (EOF)');
		expect(target.textContent).not.toContain('Поток активен');
		expect(subscriptions).toHaveLength(1);
	});
});
