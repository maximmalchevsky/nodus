import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import ResourceMetrics from '../lib/components/inspector/ResourceMetrics.svelte';
import { ApiClientError } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as telemetry from '../lib/api/telemetry';
import * as prometheusApi from '../lib/api/prometheus';
import {
	getPrometheusHistory,
	prometheusErrorMessage,
	validatePrometheusHistory,
	type PrometheusHistory
} from '../lib/api/prometheus';
import {
	buildPrometheusSeries,
	CHART_PAD_X,
	CHART_WIDTH,
	findNearestPointIndex,
	timeToX
} from '../lib/resources/prometheusChart';
import { prometheusEnabled } from '../lib/stores/features';
import { resetLocaleForTests, setLocale } from '../lib/i18n';
import type { RawResource } from '../lib/api/types';

const BASE_START = 1_700_000_010_000;
const STEP_MS = 30_000;

function makeHistory(overrides: Partial<PrometheusHistory> = {}): PrometheusHistory {
	const range = overrides.range ?? '1h';
	const step = overrides.step ?? (range === '24h' ? 600_000 : range === '6h' ? 180_000 : STEP_MS);
	const start = overrides.start ?? BASE_START;
	const end = overrides.end ?? start + (range === '24h' ? 86_400_000 : range === '6h' ? 21_600_000 : 3_600_000);
	return {
		source: 'prometheus',
		range,
		start,
		end,
		step,
		partial: false,
		points: [
			{ time: start, cpu: 0, memory: 128 },
			{ time: start + step, cpu: 0.25, memory: 256 },
			{ time: start + step * 2, cpu: 0.5 }, // missing memory
			// gap of 3 steps
			{ time: start + step * 5, cpu: 1.5, memory: 1024 }
		],
		...overrides
	};
}

function deferred<T>() {
	let resolve!: (value: T | PromiseLike<T>) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

const pod: RawResource = {
	apiVersion: 'v1',
	kind: 'Pod',
	metadata: { namespace: 'apps', name: 'web-frontend-7f98d', uid: 'pod-uid-1' }
};
const pod2: RawResource = {
	apiVersion: 'v1',
	kind: 'Pod',
	metadata: { namespace: 'apps', name: 'worker-0', uid: 'pod-uid-2' }
};

let container: HTMLDivElement;
let app: ReturnType<typeof mount> | undefined;

async function paint() {
	for (let i = 0; i < 6; i++) await Promise.resolve();
	flushSync();
	await tick();
	flushSync();
}

beforeEach(() => {
	vi.clearAllMocks();
	prometheusEnabled.set(false);
	setLocale('en');
	container = document.createElement('div');
	document.body.append(container);
});

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	container?.remove();
	prometheusEnabled.set(false);
	resetLocaleForTests();
	vi.restoreAllMocks();
	vi.useRealTimers();
});

describe('prometheus API client and validation', () => {
	it('builds encoded pod/node history URLs with AbortSignal and no proxy URL or PromQL', async () => {
		const reqSpy = vi
			.spyOn(client, 'request')
			.mockResolvedValueOnce(makeHistory({ range: '1h' }))
			.mockResolvedValueOnce(makeHistory({ range: '24h', step: 600_000 }));
		const ac = new AbortController();

		await getPrometheusHistory('prod/1', 'pods', 'apps', 'web-frontend-7f98d', 'uid 1', '1h', ac.signal);
		expect(reqSpy).toHaveBeenNthCalledWith(
			1,
			'/api/v1/clusters/prod%2F1/telemetry/pods/apps/web-frontend-7f98d/history?uid=uid+1&range=1h',
			{ signal: ac.signal }
		);

		await getPrometheusHistory('prod-1', 'nodes', undefined, 'node-worker-1', 'n-uid', '24h', ac.signal);
		expect(reqSpy).toHaveBeenNthCalledWith(
			2,
			'/api/v1/clusters/prod-1/telemetry/nodes/node-worker-1/history?uid=n-uid&range=24h',
			{ signal: ac.signal }
		);
		for (const call of reqSpy.mock.calls) {
			expect(call[0]).not.toContain('proxy');
			expect(call[0]).not.toContain('rate(');
		}
	});

	it('validates history payloads strictly and never invents zeros for missing values', () => {
		const valid = validatePrometheusHistory(makeHistory(), '1h');
		expect(valid.points[2]).toEqual({ time: BASE_START + STEP_MS * 2, cpu: 0.5 });
		expect(valid.points[2].memory).toBeUndefined();
		expect(validatePrometheusHistory(makeHistory({ points: [] }), '1h').points).toEqual([]);

		// Sparse 145-point boundary is allowed; 146 is rejected
		const exact145 = makeHistory({
			range: '24h',
			step: 600_000,
			points: Array.from({ length: 145 }, (_, i) => ({ time: BASE_START + i * 600_000, cpu: 0.1 }))
		});
		expect(validatePrometheusHistory(exact145, '24h').points).toHaveLength(145);

		const over145 = makeHistory({
			range: '24h',
			step: 600_000,
			end: BASE_START + 146 * 600_000,
			points: Array.from({ length: 146 }, (_, i) => ({ time: BASE_START + i * 600_000, cpu: 0.1 }))
		});

		const badPayloads: unknown[] = [
			null,
			{ ...makeHistory(), source: 'other' },
			{ ...makeHistory(), range: '6h' },
			{ ...makeHistory(), start: -30_000 },
			{ ...makeHistory(), start: BASE_START + 0.5 },
			{ ...makeHistory(), start: Number.MAX_SAFE_INTEGER + 1 },
			{ ...makeHistory(), end: BASE_START },
			{ ...makeHistory(), end: BASE_START + 3_600_000.5 },
			{ ...makeHistory(), step: 0 },
			{ ...makeHistory(), step: 30_000.5 },
			{ ...makeHistory(), partial: 'yes' },
			{ ...makeHistory(), points: 'bad' },
			{ ...makeHistory(), points: [{ time: BASE_START - STEP_MS, cpu: 0.1 }] },
			{ ...makeHistory(), points: [{ time: BASE_START + 1000, cpu: 0.1 }] }, // off-step
			{ ...makeHistory(), points: [{ time: BASE_START + 0.5, cpu: 0.1 }] }, // fractional
			{ ...makeHistory(), points: [{ time: Number.MAX_SAFE_INTEGER + 1, cpu: 0.1 }] }, // unsafe
			{ ...makeHistory(), points: [{ time: BASE_START, cpu: 0.1 }, { time: BASE_START, cpu: 0.2 }] }, // duplicate
			{ ...makeHistory(), points: [{ time: BASE_START + 60_000, cpu: 0.1 }, { time: BASE_START + 30_000, cpu: 0.2 }] }, // unordered
			{ ...makeHistory(), points: [{ time: BASE_START }] }, // no metric
			{ ...makeHistory(), points: [{ time: BASE_START, cpu: -0.1 }] },
			{ ...makeHistory(), points: [{ time: BASE_START, memory: '128' }] },
			{ ...makeHistory(), points: [{ time: BASE_START, cpu: Number.NaN }] },
			over145
		];
		for (const bad of badPayloads) {
			expect(() => validatePrometheusHistory(bad, bad === over145 ? '24h' : '1h')).toThrow(ApiClientError);
		}
	});

	it('maps API errors safely without exposing raw messages or URLs', () => {
		const secret = 'http://monitoring/prometheus:9090/proxy?query=secret';
		expect(prometheusErrorMessage(new ApiClientError(403, 'FORBIDDEN', secret), 'en')).toContain('permissions');
		expect(prometheusErrorMessage(new ApiClientError(403, 'FORBIDDEN', secret), 'ru')).toContain('прав');
		expect(prometheusErrorMessage(new ApiClientError(409, 'RESOURCE_CHANGED', secret), 'en')).toContain('replaced');
		expect(prometheusErrorMessage(new ApiClientError(503, 'PROMETHEUS_UNAVAILABLE', secret), 'en')).toContain('unavailable');
		expect(prometheusErrorMessage(new ApiClientError(502, 'INVALID_METRICS', secret), 'en')).toContain('invalid');
		expect(prometheusErrorMessage(new ApiClientError(403, 'FORBIDDEN', secret), 'en')).not.toContain('proxy');
		expect(prometheusErrorMessage(new ApiClientError(503, 'PROMETHEUS_UNAVAILABLE', secret), 'ru')).not.toContain('prometheus:9090');
	});
});

describe('prometheus chart geometry', () => {
	it('breaks SVG path at gaps and missing values, preserves genuine zeros, marks isolated dots, and inverts plot padding on hit-test', () => {
		const h = makeHistory();
		const cpu = buildPrometheusSeries(h, 'cpu')!;
		expect(cpu.min).toBe(0);
		expect(cpu.max).toBe(1.5);
		expect(cpu.dots).toHaveLength(4);
		// Segment 1: points 0->1->2 (M..L..L); gap before point 3 -> second M (isolated)
		expect(cpu.path.match(/M/g)).toHaveLength(2);
		expect(cpu.path.match(/L/g)).toHaveLength(2);
		expect(cpu.dots.map((d) => d.isolated)).toEqual([false, false, false, true]);

		const mem = buildPrometheusSeries(h, 'memory')!;
		expect(mem.min).toBe(128);
		expect(mem.max).toBe(1024);
		expect(mem.dots).toHaveLength(3);
		expect(mem.path.match(/M/g)).toHaveLength(2);
		expect(mem.dots.map((d) => d.isolated)).toEqual([false, false, true]);

		const single = buildPrometheusSeries(
			makeHistory({ points: [{ time: BASE_START + STEP_MS, cpu: 0.4 }] }),
			'cpu'
		)!;
		expect(single.dots).toHaveLength(1);
		expect(single.dots[0].isolated).toBe(true);
		expect(single.path).toBe('');
		expect(buildPrometheusSeries(makeHistory({ points: [{ time: BASE_START + STEP_MS, cpu: 0.4 }] }), 'memory')).toBeNull();

		// 114-point 1h grid (indices 0..113) matches Home/End when hovering padded plot edges 4/320 and 316/320
		const dense = makeHistory({
			points: Array.from({ length: 114 }, (_, i) => ({
				time: BASE_START + i * STEP_MS,
				cpu: 0.2
			}))
		});
		expect(findNearestPointIndex(dense, 0)).toBe(0);
		expect(findNearestPointIndex(dense, -0.1)).toBe(0);
		expect(findNearestPointIndex(dense, CHART_PAD_X / CHART_WIDTH)).toBe(0);
		expect(findNearestPointIndex(dense, timeToX(dense.points[0].time, dense.start, dense.end) / CHART_WIDTH)).toBe(0);
		expect(findNearestPointIndex(dense, timeToX(dense.points[113].time, dense.start, dense.end) / CHART_WIDTH)).toBe(113);
		expect(findNearestPointIndex(dense, (CHART_WIDTH - CHART_PAD_X) / CHART_WIDTH)).toBe(113);
		expect(findNearestPointIndex(dense, 1)).toBe(113);
		expect(findNearestPointIndex(dense, 1.2)).toBe(113);
	});
});

describe('ResourceMetrics Prometheus history integration', () => {
	it('hides history controls and makes no Prometheus requests when capability is disabled', async () => {
		const liveSpy = vi.spyOn(telemetry, 'getMetrics').mockRejectedValue(
			new ApiClientError(404, 'METRICS_SAMPLE_MISSING', 'missing')
		);
		const promSpy = vi.spyOn(prometheusApi, 'getPrometheusHistory');

		app = mount(ResourceMetrics, { target: container, props: { clusterId: 'c1', kind: 'pods', resource: pod } });
		await paint();

		expect(liveSpy).toHaveBeenCalledTimes(1);
		expect(promSpy).not.toHaveBeenCalled();
		expect(container.textContent).not.toContain('History');
		expect(container.textContent).not.toContain('Prometheus');
	});

	it('opens opt-in history even without live sample, handles ranges, abort/late reply, keyboard inspect, and returns to live', async () => {
		vi.useFakeTimers();
		prometheusEnabled.set(true);
		const liveSpy = vi.spyOn(telemetry, 'getMetrics').mockRejectedValue(
			new ApiClientError(404, 'METRICS_SAMPLE_MISSING', 'no live sample')
		);
		const d1 = deferred<PrometheusHistory>();
		const d6 = deferred<PrometheusHistory>();
		const d24 = deferred<PrometheusHistory>();
		const promSpy = vi
			.spyOn(prometheusApi, 'getPrometheusHistory')
			.mockReturnValueOnce(d1.promise)
			.mockReturnValueOnce(d6.promise)
			.mockReturnValueOnce(d24.promise)
			.mockResolvedValueOnce(makeHistory({ range: '24h', step: 600_000 }));

		app = mount(ResourceMetrics, { target: container, props: { clusterId: 'c1', kind: 'pods', resource: pod } });
		await paint();

		// No background Prometheus call before user selects History
		expect(promSpy).not.toHaveBeenCalled();
		expect(liveSpy).toHaveBeenCalledTimes(1);

		const findBtn = (label: string) =>
			[...container.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;

		findBtn('History').click();
		await paint();
		expect(container.textContent).toContain('Loading Prometheus history');
		expect(promSpy).toHaveBeenCalledTimes(1);
		expect(promSpy).toHaveBeenNthCalledWith(1, 'c1', 'pods', 'apps', 'web-frontend-7f98d', 'pod-uid-1', '1h', expect.any(AbortSignal));

		// Live polling is paused while viewing history
		await vi.advanceTimersByTimeAsync(60_000);
		expect(liveSpy).toHaveBeenCalledTimes(1);

		// Switch 1h -> 6h aborts 1h and ignores its late reply
		findBtn('6h').click();
		await paint();
		expect(promSpy.mock.calls[0][6].aborted).toBe(true);
		d1.resolve(makeHistory({ range: '1h', points: [{ time: BASE_START, cpu: 99, memory: 9999 }] }));
		await paint();
		expect(container.textContent).not.toContain('99 CPU');

		// Switch 6h -> 24h aborts 6h
		findBtn('24h').click();
		await paint();
		expect(promSpy.mock.calls[1][6].aborted).toBe(true);

		d24.resolve(makeHistory({ range: '24h', step: 600_000, partial: true }));
		await paint();
		expect(container.textContent).toContain('Source: Prometheus');
		expect(container.textContent).toContain('10m step');
		expect(container.textContent).toContain('partial data');
		expect(container.textContent).toContain('0m – 1.5 CPU');
		expect(container.textContent).toContain('128 MiB – 1 GiB');
		expect(container.querySelectorAll('svg.prom-svg')).toHaveLength(2);
		// Each populated chart has its own start/end time axis
		expect(container.querySelectorAll('.prom-axis')).toHaveLength(2);

		// Keyboard inspection across missing memory value shows '—' (never 0 MiB)
		const cpuSvg = container.querySelectorAll<SVGSVGElement>('svg.prom-svg')[0];
		cpuSvg.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		cpuSvg.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		cpuSvg.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		await paint();
		expect(container.textContent).toContain('CPU 500m');
		expect(container.textContent).toContain('Memory —');
		expect(container.textContent).not.toContain('Memory 0 MiB');

		// Escape clears readout
		cpuSvg.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await paint();
		expect(container.textContent).toContain('Hover or use ← → keys');

		// Explicit refresh triggers exactly 1 request
		findBtn('Refresh').click();
		await paint();
		expect(promSpy).toHaveBeenCalledTimes(4);

		// Return to Live clears history and resumes live polling
		findBtn('Live').click();
		await paint();
		expect(container.querySelectorAll('svg.prom-svg')).toHaveLength(0);
		expect(liveSpy).toHaveBeenCalledTimes(2);
	});

	it('distinguishes 403/RBAC, unavailable, changed object, empty data, and clears on identity change or unmount', async () => {
		prometheusEnabled.set(true);
		vi.spyOn(telemetry, 'getMetrics').mockRejectedValue(
			new ApiClientError(404, 'METRICS_SAMPLE_MISSING', 'no live sample')
		);
		const late = deferred<PrometheusHistory>();
		const promSpy = vi
			.spyOn(prometheusApi, 'getPrometheusHistory')
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'rbac'))
			.mockRejectedValueOnce(new ApiClientError(503, 'PROMETHEUS_UNAVAILABLE', 'down'))
			.mockRejectedValueOnce(new ApiClientError(409, 'RESOURCE_CHANGED', 'replaced'))
			.mockResolvedValueOnce(makeHistory({ points: [] }))
			.mockReturnValueOnce(late.promise);

		app = mount(Harness, {
			target: container,
			props: { component: ResourceMetrics, initial: { clusterId: 'c1', kind: 'pods', resource: pod } }
		});
		await paint();
		const findBtn = (label: string) =>
			[...container.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;

		findBtn('History').click();
		await paint();
		expect(container.textContent).toContain('Insufficient Kubernetes permissions');

		findBtn('Refresh').click();
		await paint();
		expect(container.textContent).toContain('currently unavailable');

		findBtn('Refresh').click();
		await paint();
		expect(container.textContent).toContain('Resource was replaced');

		findBtn('Refresh').click();
		await paint();
		expect(container.textContent).toContain('No Prometheus data for the selected range');

		// Switch locale to RU updates error/empty text dynamically
		setLocale('ru');
		await paint();
		expect(container.textContent).toContain('За выбранный период данных Prometheus нет.');

		// Start in-flight request then switch resource identity
		findBtn('Обновить').click();
		await paint();
		expect(promSpy).toHaveBeenCalledTimes(5);
		const inflightSignal = promSpy.mock.calls[4][6];

		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({ clusterId: 'c1', kind: 'pods', resource: pod2 });
		await paint();
		expect(inflightSignal.aborted).toBe(true);
		late.resolve(makeHistory());
		await paint();
		expect(container.querySelectorAll('svg.prom-svg')).toHaveLength(0);
		expect(promSpy).toHaveBeenCalledTimes(5);
	});

	it('renders isolated dots even in long (>24 point) series and omits axis on unavailable series', async () => {
		prometheusEnabled.set(true);
		vi.spyOn(telemetry, 'getMetrics').mockRejectedValue(
			new ApiClientError(404, 'METRICS_SAMPLE_MISSING', 'no live sample')
		);
		const points = Array.from({ length: 28 }, (_, i) => ({
			time: BASE_START + i * STEP_MS,
			cpu: 0.2 + i * 0.01
		}));
		// Add an isolated CPU point after a gap at index 30 (total 29 CPU dots > 24, zero memory dots)
		points.push({ time: BASE_START + 30 * STEP_MS, cpu: 0.9 });
		vi.spyOn(prometheusApi, 'getPrometheusHistory').mockResolvedValueOnce(
			makeHistory({ points, partial: true })
		);

		app = mount(ResourceMetrics, { target: container, props: { clusterId: 'c1', kind: 'pods', resource: pod } });
		await paint();
		const histBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'History')!;
		histBtn.click();
		await paint();

		const cpuSvg = container.querySelectorAll<SVGSVGElement>('svg.prom-svg');
		expect(cpuSvg).toHaveLength(1);
		// Only the populated CPU chart gets an axis
		expect(container.querySelectorAll('.prom-axis')).toHaveLength(1);
		// Isolated trailing dot is still drawn even though 29 > 24
		expect(cpuSvg[0].querySelectorAll('circle')).toHaveLength(1);
	});

	it('maps pointer hover at padded chart edges (4/320 and 316/320) to first and last points matching Home/End', async () => {
		prometheusEnabled.set(true);
		vi.spyOn(telemetry, 'getMetrics').mockRejectedValue(
			new ApiClientError(404, 'METRICS_SAMPLE_MISSING', 'no live sample')
		);
		const dense = makeHistory({
			points: Array.from({ length: 114 }, (_, i) => ({
				time: BASE_START + i * STEP_MS,
				cpu: i === 0 ? 0.05 : i === 113 ? 1.25 : 0.2
			}))
		});
		vi.spyOn(prometheusApi, 'getPrometheusHistory').mockResolvedValueOnce(dense);

		app = mount(ResourceMetrics, { target: container, props: { clusterId: 'c1', kind: 'pods', resource: pod } });
		await paint();
		const histBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'History')!;
		histBtn.click();
		await paint();

		const slider = container.querySelector<HTMLElement>('.prom-plot-hit')!;
		vi.spyOn(slider, 'getBoundingClientRect').mockReturnValue({
			x: 0,
			y: 0,
			left: 0,
			top: 0,
			right: 320,
			bottom: 72,
			width: 320,
			height: 72,
			toJSON: () => ({})
		});

		slider.dispatchEvent(new PointerEvent('pointermove', { clientX: 4, bubbles: true }));
		await paint();
		expect(slider.getAttribute('aria-valuenow')).toBe('0');
		expect(container.textContent).toContain('CPU 50m');

		slider.dispatchEvent(new PointerEvent('pointermove', { clientX: 316, bubbles: true }));
		await paint();
		expect(slider.getAttribute('aria-valuenow')).toBe('113');
		expect(container.textContent).toContain('CPU 1.25 CPU');

		slider.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }));
		await paint();
		expect(slider.getAttribute('aria-valuenow')).toBe('0');

		slider.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
		await paint();
		expect(slider.getAttribute('aria-valuenow')).toBe('113');
	});

	it('aborts in-flight history request on unmount', async () => {
		prometheusEnabled.set(true);
		vi.spyOn(telemetry, 'getMetrics').mockRejectedValue(
			new ApiClientError(404, 'METRICS_SAMPLE_MISSING', 'no live sample')
		);
		const late = deferred<PrometheusHistory>();
		const promSpy = vi.spyOn(prometheusApi, 'getPrometheusHistory').mockReturnValueOnce(late.promise);

		app = mount(ResourceMetrics, { target: container, props: { clusterId: 'c1', kind: 'nodes', resource: { apiVersion: 'v1', kind: 'Node', metadata: { name: 'node-worker-1', uid: 'n-uid-1' } } } });
		await paint();
		const histBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'History')!;
		histBtn.click();
		await paint();
		const signal = promSpy.mock.calls[0][6];
		expect(signal.aborted).toBe(false);

		await unmount(app);
		app = undefined;
		expect(signal.aborted).toBe(true);
		late.resolve(makeHistory());
		await Promise.resolve();
	});
});
