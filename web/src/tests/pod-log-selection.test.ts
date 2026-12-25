import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { getSharedWebSocket, type LogSubscriptionConfig } from '../lib/api/websocket';
import type { RawResource } from '../lib/api/types';
import ResourceTable from '../lib/components/resources/ResourceTable.svelte';
import ComponentHarness from './ComponentHarness.svelte';

function pod(namespace: string, uid: string, waiting = false): RawResource {
	return {
		apiVersion: 'v1', kind: 'Pod',
		metadata: { name: 'worker', namespace, uid },
		spec: { containers: [{ name: 'main' }, { name: 'sidecar' }] },
		status: {
			phase: waiting ? 'Pending' : 'Running',
			containerStatuses: ['main', 'sidecar'].map(name => ({
				name, ready: !waiting, state: waiting ? { waiting: { reason: 'ContainerCreating' } } : { running: {} }
			}))
		}
	};
}

describe('Pod table log selection', () => {
	let target: HTMLDivElement;
	let app: { update: (next: Record<string, unknown>) => void };
	const ws = getSharedWebSocket();

	function setup(items: RawResource[]) {
		target = document.createElement('div');
		document.body.append(target);
		const onSelect = vi.fn();
		const streams: LogSubscriptionConfig[] = [];
		vi.spyOn(ws, 'subscribeLogs').mockImplementation(config => 's' + streams.push(config));
		const unsubscribe = vi.spyOn(ws, 'unsubscribe').mockImplementation(() => {});
		app = mount(ComponentHarness, {
			target, props: {
				component: ResourceTable,
				initial: { podLogClusterId: 'cluster-a', kind: 'pods', items, onSelect }
			}
		});
		flushSync();
		const action = () => target.querySelector<HTMLButtonElement>('.log-selection button')!;
		action().click();
		flushSync();
		const select = (ns: string) => {
			target.querySelector<HTMLInputElement>(`.log-checkbox input[aria-label$="${ns}/worker"]`)!.click();
			flushSync();
		};
		const open = () => { action().click(); flushSync(); };
		return { streams, onSelect, unsubscribe, select, open };
	}

	afterEach(async () => {
		await unmount(app);
		target.remove();
		vi.restoreAllMocks();
	});

	it('limits explicit selections, labels identical names by namespace and releases streams on close', async () => {
		const { streams, onSelect, unsubscribe, select, open } = setup(['a','b','c','d','e'].map(ns => pod(ns, ns)));
		for (const ns of ['a','b','c','d','e']) select(ns);
		expect(target.querySelectorAll('.log-checkbox input:checked')).toHaveLength(4);
		expect(onSelect).not.toHaveBeenCalled();
		expect(streams).toHaveLength(0);
		open();
		expect(streams.map(s => s.namespace)).toEqual(['a','b','c','d']);
		expect(streams.every(s => s.container === 'main' && s.clusterId === 'cluster-a' && s.uid === s.namespace)).toBe(true);
		streams[0].onLines({ lines: ['first'] });
		streams[1].onLines({ lines: ['second'] });
		flushSync();
		expect(Array.from(target.querySelectorAll('.col-dep-pod'), el => el.textContent)).toEqual(['a/worker', 'b/worker']);
		target.querySelector<HTMLButtonElement>('dialog header button')!.click();
		await tick();
		expect(unsubscribe).toHaveBeenCalledTimes(4);
	});

	it('shows unavailable sources, allows a second container and never reattaches a replacement UID', () => {
		const waiting = pod('b', 'pending', true);
		const { streams, unsubscribe, select, open } = setup([pod('a', 'original'), waiting]);
		select('a');
		select('b');
		open();
		expect(streams).toHaveLength(1);
		expect(target.querySelectorAll('.dep-candidate-list input:disabled')).toHaveLength(2);
		target.querySelector<HTMLInputElement>('.dep-candidate-list input:not(:disabled):not(:checked)')!.click();
		flushSync();
		expect(streams[1].container).toBe('sidecar');
		app.update({ items: [pod('a', 'replacement'), waiting] });
		flushSync();
		expect(unsubscribe).toHaveBeenCalledTimes(2);
		expect(streams).toHaveLength(2);
		expect(target.querySelectorAll('.dep-source-chip-error')).toHaveLength(2);
	});
});
