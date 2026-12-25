import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';
import Harness from './ComponentHarness.svelte';
import CapacityView from '../lib/components/capacity/CapacityView.svelte';
import { ApiClientError } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as capacityApi from '../lib/api/capacity';
import {
	capacityErrorMessage,
	getCapacity,
	validateCapacitySnapshot,
	type CapacitySnapshot
} from '../lib/api/capacity';
import {
	computeCapacitySummary,
	filterAndSortNamespaces,
	filterAndSortNodes,
	formatSignedCapacity,
	rowHeadroom,
	rowRequestPercent,
	rowUsagePercent
} from '../lib/resources/capacityModel';
import {
	activeClusterId,
	activeResourceCount,
	availableNamespacesStore,
	isCurrentResourceClusterScoped,
	namespacesForbiddenStore
} from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const AS_OF = 1_700_000_000_000;

function makeSnapshot(overrides: Partial<CapacitySnapshot> = {}): CapacitySnapshot {
	return {
		asOf: AS_OF,
		metrics: 'available',
		nodes: [
			{
				name: 'node-a',
				ready: true,
				unschedulable: false,
				pods: 4,
				cpu: { allocatable: 4, requests: 5, limits: 6, missingRequests: 1, missingLimits: 2, usage: 4.5 },
				memory: { allocatable: 4096, requests: 2048, limits: 3072, missingRequests: 0, missingLimits: 1, usage: 0 }
			},
			{
				name: 'node-b',
				ready: true,
				unschedulable: false,
				pods: 2,
				cpu: { allocatable: 4, requests: 2, limits: 3, missingRequests: 0, missingLimits: 0, usage: 1 },
				memory: { allocatable: 4096, requests: 1024, limits: 2048, missingRequests: 0, missingLimits: 0, usage: 1024 }
			},
			{
				name: 'node-cordoned',
				ready: true,
				unschedulable: true,
				pods: 1,
				cpu: { allocatable: 8, requests: 1, limits: 1, missingRequests: 0, missingLimits: 0, usage: 0.5 },
				memory: { allocatable: 8192, requests: 512, limits: 512, missingRequests: 0, missingLimits: 0, usage: 256 }
			},
			{
				name: 'node-notready',
				ready: false,
				unschedulable: false,
				pods: 1,
				cpu: { allocatable: 8, requests: 1, limits: 1, missingRequests: 0, missingLimits: 0 },
				memory: { allocatable: 8192, requests: 512, limits: 512, missingRequests: 0, missingLimits: 0 }
			}
		],
		namespaces: [
			{
				name: 'apps',
				pods: 7,
				cpu: { requests: 7.5, limits: 9, missingRequests: 1, missingLimits: 2 },
				memory: { requests: 3584, limits: 5120, missingRequests: 0, missingLimits: 1 }
			},
			{
				name: 'kube-system',
				pods: 3,
				cpu: { requests: 2.5, limits: 3, missingRequests: 0, missingLimits: 0 },
				memory: { requests: 1024, limits: 1536, missingRequests: 0, missingLimits: 0 }
			}
		],
		unassigned: {
			pods: 2,
			cpu: { requests: 1, limits: 1, missingRequests: 1, missingLimits: 1 },
			memory: { requests: 512, limits: 1024, missingRequests: 0, missingLimits: 0 }
		},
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
	setLocale('en');
	activeClusterId.set(null);
	isCurrentResourceClusterScoped.set(false);
	activeResourceCount.set(99);
	availableNamespacesStore.set(['stale-ns']);
	namespacesForbiddenStore.set(true);
	container = document.createElement('div');
	document.body.append(container);
});

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	container?.remove();
	activeClusterId.set(null);
	isCurrentResourceClusterScoped.set(false);
	activeResourceCount.set(null);
	availableNamespacesStore.set([]);
	namespacesForbiddenStore.set(false);
	resetLocaleForTests();
	vi.restoreAllMocks();
});

describe('capacity API validation and model', () => {
	it('calls cluster-wide endpoint without namespace parameter and validates response strictly', async () => {
		const spy = vi.spyOn(client, 'request').mockResolvedValueOnce(makeSnapshot());
		const ac = new AbortController();
		const res = await getCapacity('prod/1', ac.signal);
		expect(spy).toHaveBeenCalledWith('/api/v1/clusters/prod%2F1/capacity', { signal: ac.signal });
		expect(res.nodes[0].memory.usage).toBe(0);
		expect(res.nodes[3].cpu.usage).toBeUndefined();

		const empty = validateCapacitySnapshot(makeSnapshot({ nodes: [], namespaces: [] }));
		expect(empty.nodes).toEqual([]);
		expect(empty.namespaces).toEqual([]);

		const bad: unknown[] = [
			null,
			{ ...makeSnapshot(), asOf: -1 },
			{ ...makeSnapshot(), asOf: 1.5 },
			{ ...makeSnapshot(), metrics: 'ok' },
			{ ...makeSnapshot(), nodes: null },
			{ ...makeSnapshot(), namespaces: null },
			{ ...makeSnapshot(), unassigned: null },
			{ ...makeSnapshot(), nodes: [{ ...makeSnapshot().nodes[0], pods: -1 }] },
			{ ...makeSnapshot(), nodes: [{ ...makeSnapshot().nodes[0], cpu: { ...makeSnapshot().nodes[0].cpu, usage: -0.1 } }] },
			{ ...makeSnapshot(), nodes: [{ ...makeSnapshot().nodes[0], cpu: { ...makeSnapshot().nodes[0].cpu, allocatable: '4' } }] }
		];
		for (const item of bad) {
			expect(() => validateCapacitySnapshot(item)).toThrow(ApiClientError);
		}
		expect(capacityErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'raw-secret'), 'en')).not.toContain('raw-secret');
	});

	it('aggregates only eligible Ready non-cordoned nodes, preserves >100% and deficits, and avoids misleading partial sums', () => {
		const snap = makeSnapshot();
		const cpu = computeCapacitySummary(snap, 'cpu');
		expect(cpu.totalNodes).toBe(4);
		expect(cpu.eligibleNodes).toBe(2);
		expect(cpu.notReadyNodes).toBe(1);
		expect(cpu.cordonedNodes).toBe(1);
		expect(cpu.assignedPods).toBe(8);
		expect(cpu.eligiblePods).toBe(6);
		expect(cpu.totalUsageReporting).toBe(3);
		expect(cpu.otherMetricUsageReporting).toBe(3);
		expect(cpu.eligibleAllocatable).toBe(8);
		expect(cpu.eligibleRequests).toBe(7);
		expect(cpu.eligibleHeadroom).toBe(1);
		expect(cpu.eligibleRequestPercent).toBeCloseTo(87.5);
		expect(cpu.eligibleUsage).toBe(5.5);
		expect(cpu.eligibleUsagePercent).toBeCloseTo(68.75);
		expect(cpu.unassignedPods).toBe(2);

		// Per-node signed deficit & >100% usage preserved
		expect(rowHeadroom(snap.nodes[0], 'cpu')).toBe(-1);
		expect(formatSignedCapacity(-1, 'cpu')).toBe('−1 CPU');
		expect(formatSignedCapacity(1.5, 'cpu')).toBe('+1.5 CPU');
		expect(rowRequestPercent(snap.nodes[0], 'cpu')).toBe(125);
		expect(rowUsagePercent(snap.nodes[0], 'cpu')).toBe(112.5);

		// Genuine 0 usage stays distinct from undefined
		const mem = computeCapacitySummary(snap, 'memory');
		expect(mem.eligibleUsage).toBe(1024);
		expect(snap.nodes[0].memory.usage).toBe(0);

		// Partial allocatable or usage yields undefined aggregate (no misleading partial sums)
		const partialSnap = makeSnapshot({
			metrics: 'partial',
			nodes: [
				snap.nodes[0],
				{ ...snap.nodes[1], cpu: { ...snap.nodes[1].cpu, allocatable: undefined, usage: undefined } }
			]
		});
		const partial = computeCapacitySummary(partialSnap, 'cpu');
		expect(partial.eligibleAllocatable).toBeUndefined();
		expect(partial.eligibleHeadroom).toBeUndefined();
		expect(partial.eligibleRequestPercent).toBeUndefined();
		expect(partial.eligibleUsage).toBeUndefined();
		expect(partial.eligibleUsageReporting).toBe(1);
		expect(partial.eligibleAllocatableMissing).toBe(1);

		// Filtering & sorting keeps missing values last
		expect(filterAndSortNodes(partialSnap.nodes, 'cpu', '', 'all', 'usage', 'desc').map((n) => n.name)).toEqual([
			'node-a',
			'node-b'
		]);
		expect(filterAndSortNodes(partialSnap.nodes, 'cpu', '', 'all', 'usage', 'asc').map((n) => n.name)).toEqual([
			'node-a',
			'node-b'
		]);
		expect(filterAndSortNodes(snap.nodes, 'cpu', '', 'eligible', 'name', 'asc')).toHaveLength(2);
		expect(filterAndSortNodes(snap.nodes, 'cpu', 'cordoned', 'attention', 'name', 'asc').map((n) => n.name)).toEqual([
			'node-cordoned'
		]);
		expect(filterAndSortNamespaces(snap.namespaces, 'cpu', '', 'requests', 'desc').map((n) => n.name)).toEqual([
			'apps',
			'kube-system'
		]);

		// Floating-point residual (0.1 + 0.2 vs 0.3) snaps to exact 0, never negative residual
		const fpSnap = makeSnapshot({
			nodes: [
				{
					name: 'node-fp',
					ready: true,
					unschedulable: false,
					pods: 2,
					cpu: { allocatable: 0.1 + 0.2, requests: 0.3, limits: 0.5, missingRequests: 0, missingLimits: 0, usage: 0.1 },
					memory: { allocatable: 1024, requests: 1024, limits: 1024, missingRequests: 0, missingLimits: 0, usage: 512 }
				}
			]
		});
		const fpSum = computeCapacitySummary(fpSnap, 'cpu');
		expect(rowHeadroom(fpSnap.nodes[0], 'cpu')).toBe(0);
		expect(fpSum.eligibleHeadroom).toBe(0);
		expect(formatSignedCapacity(0.3 - (0.1 + 0.2), 'cpu')).toBe('0m');
		expect(formatSignedCapacity(-1e-16, 'cpu')).toBe('0m');

		// Zero eligible nodes shows no misleading 0m totals
		const zeroEligible = computeCapacitySummary(
			makeSnapshot({
				nodes: [{ ...snap.nodes[2] }, { ...snap.nodes[3] }]
			}),
			'cpu'
		);
		expect(zeroEligible.eligibleNodes).toBe(0);
		expect(zeroEligible.eligibleAllocatable).toBeUndefined();
		expect(zeroEligible.eligibleRequests).toBeUndefined();
		expect(zeroEligible.eligibleLimits).toBeUndefined();
		expect(zeroEligible.eligibleHeadroom).toBeUndefined();
		expect(zeroEligible.eligibleUsage).toBeUndefined();
	});
});

describe('CapacityView UI and lifecycle', () => {
	it('sets cluster-scoped shell state, renders dense summary and tables, links, toggles, filters, and sorts', async () => {
		vi.spyOn(capacityApi, 'getCapacity').mockResolvedValueOnce(makeSnapshot());
		app = mount(CapacityView, { target: container, props: { clusterId: 'fixture' } });
		await paint();

		expect(get(activeClusterId)).toBe('fixture');
		expect(get(isCurrentResourceClusterScoped)).toBe(true);
		expect(get(activeResourceCount)).toBeNull();
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(false);

		expect(container.textContent).toContain('Capacity planning');
		expect(container.textContent).toContain('Schedulable nodes');
		expect(container.textContent).toContain('2 / 4');
		expect(container.textContent).toContain('−1 CPU');
		expect(container.textContent).toContain('125%');
		expect(container.textContent).toContain('112.5%');
		expect(container.textContent).toContain('Unassigned Pods: 2');
		expect(container.textContent).toContain('6');
		expect(container.textContent).toContain('8 assigned total');
		expect(container.textContent).toContain('part.');
		expect(container.textContent).toContain('Placement constraints are not factored in');
		expect(container.querySelector('a[href="/c/fixture/resources/nodes/_cluster/node-a"]')).not.toBeNull();

		// aria-sort set accurately on active and inactive sortable headers
		expect(container.querySelector('#cap-panel th[aria-sort="ascending"]')?.textContent).toContain('Headroom');
		expect(container.querySelectorAll('#cap-panel th[aria-sort="none"]').length).toBeGreaterThan(0);

		// Filter nodes by 'node-a', then navigate tabs via keyboard — query must NOT carry over to Namespaces
		const nodeSearch = container.querySelector<HTMLInputElement>('input[name="search"]')!;
		nodeSearch.value = 'node-a';
		nodeSearch.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(container.querySelectorAll('tbody tr')).toHaveLength(1);

		const nodesTab = container.querySelector<HTMLButtonElement>('#cap-tab-nodes')!;
		nodesTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		await paint();
		expect(container.querySelector('#cap-tab-namespaces')?.getAttribute('aria-selected')).toBe('true');
		expect(container.querySelector<HTMLInputElement>('input[name="search"]')?.value).toBe('');
		expect(container.querySelectorAll('tbody tr')).toHaveLength(2);
		expect(container.querySelector('a[href="/c/fixture/resources/pods?ns=apps"]')).not.toBeNull();

		// Toggle to Memory and filter namespaces
		const memBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Memory')!;
		memBtn.click();
		await paint();

		const nsSearch = container.querySelector<HTMLInputElement>('input[name="search"]')!;
		nsSearch.value = 'kube';
		nsSearch.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(container.querySelectorAll('tbody tr')).toHaveLength(1);
		expect(container.textContent).toContain('kube-system');

		// Switch back to Nodes with ArrowLeft and verify nodeQuery was preserved
		const nsTab = container.querySelector<HTMLButtonElement>('#cap-tab-namespaces')!;
		nsTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
		await paint();
		expect(container.querySelector<HTMLInputElement>('input[name="search"]')?.value).toBe('node-a');
		expect(container.textContent).toContain('0 MiB');

		// Russian locale updates copy cleanly (no 'не Ready: 0', crisp partial/disclaimer text)
		setLocale('ru');
		await paint();
		expect(container.textContent).toContain('Планирование ёмкости');
		expect(container.textContent).toContain('Узлы, доступные для размещения');
		expect(container.textContent).toContain('Неназначенные Pods');
		expect(container.textContent).toContain('Ограничения размещения не учтены.');
		expect(container.textContent).not.toContain('не Ready: 0');
	});

	it('reports cluster-wide partial metrics scope incl. cordoned nodes, genuine zero usage, and other-metric missing notice', async () => {
		setLocale('ru');
		const partialSnap = makeSnapshot({
			metrics: 'partial',
			nodes: [
				{
					name: 'worker-1',
					ready: true,
					unschedulable: false,
					pods: 3,
					cpu: { allocatable: 4, requests: 5, limits: 6, missingRequests: 0, missingLimits: 0, usage: 0 },
					memory: { allocatable: 4096, requests: 2048, limits: 2048, missingRequests: 0, missingLimits: 0, usage: 1024 }
				},
				{
					name: 'worker-2',
					ready: true,
					unschedulable: true,
					pods: 1,
					cpu: { allocatable: 4, requests: 1, limits: 1, missingRequests: 0, missingLimits: 0 },
					memory: { allocatable: 4096, requests: 512, limits: 512, missingRequests: 0, missingLimits: 0 }
				}
			]
		});
		const late = deferred<CapacitySnapshot>();
		const spy = vi
			.spyOn(capacityApi, 'getCapacity')
			.mockReturnValueOnce(late.promise)
			.mockResolvedValueOnce(partialSnap)
			.mockResolvedValueOnce(
				makeSnapshot({
					metrics: 'partial',
					nodes: [
						{
							name: 'worker-1',
							ready: true,
							unschedulable: false,
							pods: 2,
							cpu: { allocatable: 4, requests: 2, limits: 2, missingRequests: 0, missingLimits: 0, usage: 1 },
							memory: { allocatable: 4096, requests: 1024, limits: 1024, missingRequests: 0, missingLimits: 0 }
						},
						{
							name: 'worker-2',
							ready: true,
							unschedulable: true,
							pods: 1,
							cpu: { allocatable: 4, requests: 1, limits: 1, missingRequests: 0, missingLimits: 0, usage: 0 },
							memory: { allocatable: 4096, requests: 512, limits: 512, missingRequests: 0, missingLimits: 0, usage: 256 }
						}
					]
				})
			);

		app = mount(Harness, {
			target: container,
			props: { component: CapacityView, initial: { clusterId: 'c1' } }
		});
		await paint();
		availableNamespacesStore.set(['from-c1-ns']);
		namespacesForbiddenStore.set(true);
		const firstSignal = spy.mock.calls[0][1];

		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({ clusterId: 'c2' });
		await paint();
		expect(firstSignal.aborted).toBe(true);
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(false);
		late.resolve(makeSnapshot({ nodes: [{ ...makeSnapshot().nodes[0], name: 'from-c1' }] }));
		await paint();

		expect(get(activeClusterId)).toBe('c2');
		expect(container.textContent).not.toContain('from-c1');
		// worker-1 reporting (genuine 0m usage), worker-2 cordoned without telemetry -> 1 of 2 cluster-wide!
		expect(container.textContent).toContain('Метрики есть у 1 из 2 узлов');
		expect(container.textContent).toContain('0m');
		expect(container.textContent).toContain('всего назначено 4');
		expect(container.textContent).not.toContain('доступно:');
		expect(container.textContent).toContain('worker-1');
		expect(container.textContent).toContain('−1 CPU');
		expect(container.textContent).not.toContain('не Ready: 0');

		// Refresh where ALL nodes report CPU (incl. genuine 0m on cordoned worker-2) but memory is missing on worker-1
		const refreshBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('Обновить'))!;
		refreshBtn.click();
		await paint();
		expect(container.textContent).toContain('Нет метрик памяти у 1 из 2 узлов');
	});
});
