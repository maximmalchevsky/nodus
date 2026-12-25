import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import Events from '../lib/components/inspector/EventsTab.svelte';
import Metrics from '../lib/components/inspector/ResourceMetrics.svelte';
import { api } from '../lib/api/client';
import * as telemetry from '../lib/api/telemetry';
import { appendMetric, metricTrend, type MetricPoint } from '../lib/resources/metricHistory';

const pod = { apiVersion: 'v1', kind: 'Pod', metadata: { namespace: 'apps', name: 'api', uid: 'uid' } };
const target = document.createElement('div');
let app: ReturnType<typeof mount> | undefined;

async function settle() {
	flushSync();
	await tick();
	flushSync();
}

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	vi.restoreAllMocks();
});

it('groups identical repeats, preserving source and container boundaries and allowing raw rows and filters', async () => {
	const row = (name: string, container: string, host: string) => ({
		apiVersion: 'v1', kind: 'Event', metadata: { name, uid: name },
		involvedObject: { uid: 'uid', fieldPath: `spec.containers{${container}}` },
		type: 'Warning', reason: 'BackOff', message: 'Restarting', source: { component: 'kubelet', host },
		count: 2, lastTimestamp: '2026-03-01T10:00:00Z'
	});
	vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [
		row('old', 'api', 'node1'),
		row('sidecar', 'proxy', 'node1'),
		row('other-host', 'api', 'node2'),
		{ ...row('new', 'api', 'node1'), series: { count: 4, lastObservedTime: '2026-03-01T10:05:00Z' } },
		{ ...row('healthy', 'api', 'node1'), type: 'Normal', reason: 'Started', message: 'OK' }
	], resourceVersion: '1' });
	app = mount(Events, { target, props: { clusterId: 'c1', resource: pod } });
	await settle();
	const rows = () => target.querySelectorAll('.pod-event-row');
	expect(rows()).toHaveLength(4);
	expect(rows()[0].textContent).toContain('×6');
	expect(rows()[0].querySelector('.pod-event-age')?.getAttribute('title')).toBe('2026-03-01T10:05:00Z');
	const groupToggle = target.querySelector<HTMLInputElement>('input[type=checkbox]')!;
	expect(groupToggle.checked).toBe(true);
	groupToggle.checked = false;
	groupToggle.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
	expect(rows()).toHaveLength(5);
	target.querySelectorAll<HTMLButtonElement>('.status-filter-btn')[1].click();
	await settle();
	expect(rows()).toHaveLength(4);
	const search = target.querySelector<HTMLInputElement>('input[type=search]')!;
	search.value = 'PROXY';
	search.dispatchEvent(new Event('input'));
	await settle();
	expect(rows()).toHaveLength(1);
	search.value = 'started';
	search.dispatchEvent(new Event('input'));
	await settle();
	expect(rows()).toHaveLength(0);
	target.querySelector<HTMLButtonElement>('.events-no-results button')!.click();
	await settle();
	expect(rows()).toHaveLength(5);
});

function sample(second: number, partial = false): telemetry.MetricsSample {
	return {
		timestamp: new Date(second * 1000).toISOString(),
		window: '30s', partial,
		usage: { cpu: { value: second / 1000 }, memory: { value: 128 } }
	};
}

it('bounds metric history, deduplicates timestamps and breaks the line at incomplete samples and pauses', () => {
	let points: MetricPoint[] = [];
	for (let i = 1; i <= 50; i++) points = appendMetric(points, sample(i));
	expect(points).toHaveLength(31);
	expect(appendMetric(points, sample(50))).toHaveLength(31);
	expect(appendMetric(points, sample(30))).toBe(points);
	points = [sample(0), sample(30), sample(60, true), sample(90), sample(240)].reduce(appendMetric, [] as MetricPoint[]);
	const series = metricTrend(points, 'cpu')!;
	expect(series.dots.map(d => d.value)).toEqual([0, 0.03, 0.09, 0.24]);
	expect(series.path.match(/M/g)).toHaveLength(3);
	expect(appendMetric(points, sample(1300))).toHaveLength(1);
});

it('renders trends from distinct measurements with units and clears history on identity change', async () => {
	const get = vi.spyOn(telemetry, 'getMetrics')
		.mockResolvedValueOnce(sample(30)).mockResolvedValueOnce(sample(30))
		.mockResolvedValueOnce(sample(60)).mockResolvedValueOnce(sample(90));
	const view = mount(Harness, { target, props: {
		component: Metrics, initial: { clusterId: 'c1', kind: 'pods', resource: pod }
	} });
	app = view;
	await settle();
	const refresh = async () => {
		target.querySelector<HTMLButtonElement>('.metrics-refresh')!.click();
		await settle();
	};
	await refresh();
	expect(target.querySelector('svg')).toBeNull();
	await refresh();
	expect(target.querySelectorAll('.metric-trend svg')).toHaveLength(2);
	expect(target.querySelector('.metric-trends')?.textContent).toContain('30m – 60m');
	expect(target.querySelector('.metric-trends')?.textContent).toContain('128 MiB');
	view.update({ clusterId: 'c2' });
	await settle();
	expect(get).toHaveBeenCalledTimes(4);
	expect(target.querySelector('.metric-trends')).toBeNull();
	expect(target.textContent).toContain('90m');
});

it('groups event rows by target using the newest event without mutating its raw count', async () => {
	const { groupEventRows, matchesEvent } = await import('../lib/resources/relatedEvents');
	const event = (name: string, target: string, day: number) => ({
		apiVersion: 'v1', kind: 'Event', metadata: { name, namespace: 'apps' },
		involvedObject: { name: target, kind: 'Pod' }, reason: 'FailedScheduling',
		series: { count: 2, lastObservedTime: `2026-03-0${day}T08:00:00Z` }
	});
	const rows = [event('first', 'api', 1), event('second', 'api', 2), event('third', 'db', 1)];
	expect(groupEventRows(rows)).toMatchObject([
		{ metadata: { name: 'second' }, series: { count: 4 } },
		{ metadata: { name: 'third' }, count: 2 }
	]);
	expect(rows[1].series.count).toBe(2);
	expect(matchesEvent(rows[0], 'failedsched')).toBe(true);
	expect(matchesEvent(rows[0], 'api')).toBe(true);
});
