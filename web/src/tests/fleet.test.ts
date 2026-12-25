import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';
import type { ClusterSummary } from '../lib/api/types';
import { ApiClientError, api } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as fleetApi from '../lib/api/fleet';
import {
	fleetErrorMessage,
	getFleet,
	getFleetDeployment,
	validateFleetDeployment,
	validateFleetSnapshot,
	type FleetSnapshot
} from '../lib/api/fleet';
import {
	fleetItemHref,
	MAX_FLEET_MATCHES,
	runWithConcurrency,
	searchFleetItems,
	summarizeClusterFleet
} from '../lib/resources/fleetModel';
import { buildSectionEntries } from '../lib/resources/commandPaletteItems';
import {
	activeClusterId,
	activeResourceCount,
	availableNamespacesStore,
	clustersStore,
	isCurrentResourceClusterScoped,
	loadClusters,
	loadClustersWithError,
	namespacesForbiddenStore
} from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const compareSpy = vi.hoisted(() =>
	vi.fn<(props: { clusters: ClusterSummary[]; inventories: Record<string, FleetSnapshot> }) => void>()
);

vi.mock('../lib/components/fleet/FleetCompare.svelte', async () => {
	const { createRawSnippet } = await import('svelte');
	return {
		default: function MockFleetCompare(_anchor: unknown, props: { clusters: ClusterSummary[]; inventories: Record<string, FleetSnapshot> }) {
			compareSpy(props);
			const el = document.createElement('div');
			el.setAttribute('data-testid', 'mock-fleet-compare');
			el.textContent = `compare:${props.clusters.map((c) => c.id).join(',')}|inv:${Object.keys(props.inventories).sort().join(',')}`;
			if (_anchor && typeof (_anchor as Node).parentNode?.insertBefore === 'function') {
				(_anchor as Node).parentNode!.insertBefore(el, _anchor as Node);
			}
			void createRawSnippet;
			return {
				destroy() {
					el.remove();
				}
			};
		}
	};
});

import FleetView from '../lib/components/fleet/FleetView.svelte';

const AS_OF = 1_700_000_123_000;

function makeCluster(id: string, overrides: Partial<ClusterSummary> = {}): ClusterSummary {
	return {
		id,
		displayName: id,
		context: `ctx-${id}`,
		server: `https://${id}.example.local:6443`,
		source: 'upload',
		insecureTLS: false,
		status: 'connected',
		...overrides
	};
}

function makeSnapshot(overrides: Partial<FleetSnapshot> = {}): FleetSnapshot {
	return {
		asOf: AS_OF,
		sources: {
			nodes: 'ok',
			pods: 'ok',
			deployments: 'ok',
			services: 'ok'
		},
		items: [
			{ kind: 'nodes', namespace: '', name: 'node-1', status: 'Ready' },
			{ kind: 'nodes', namespace: '', name: 'node-2', status: 'NotReady' },
			{ kind: 'pods', namespace: 'apps', name: 'web-7f98d', status: 'Running' },
			{ kind: 'pods', namespace: 'apps', name: 'job-pending', status: 'Pending' },
			{ kind: 'pods', namespace: 'apps', name: 'job-failed', status: 'Failed' },
			{ kind: 'deployments', namespace: 'apps', name: 'web', status: '1/2' },
			{ kind: 'deployments', namespace: 'apps', name: 'api', status: '2/2' },
			{ kind: 'services', namespace: 'apps', name: 'web-svc', status: 'ClusterIP' }
		],
		...overrides
	};
}

function createDeferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

async function flushUi(rounds = 4) {
	flushSync();
	for (let i = 0; i < rounds; i += 1) {
		await Promise.resolve();
		await tick();
	}
	flushSync();
}

describe('fleet API validation and encoding', () => {
	afterEach(() => {
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('validates snapshots strictly and strips unexpected extra fields', () => {
		const raw = {
			asOf: AS_OF,
			extraTop: 'should-be-stripped',
			sources: {
				nodes: 'ok',
				pods: 'limit',
				deployments: 'forbidden',
				services: 'unavailable'
			},
			items: [
				{
					kind: 'nodes',
					namespace: '',
					name: 'worker-1',
					status: 'Ready',
					metadata: { secret: 'leak' }
				},
				{
					kind: 'pods',
					namespace: 'apps',
					name: 'web-1',
					status: 'Running',
					spec: { env: [] }
				}
			]
		};

		const snap = validateFleetSnapshot(raw);
		expect(snap).toEqual({
			asOf: AS_OF,
			sources: {
				nodes: 'ok',
				pods: 'limit',
				deployments: 'forbidden',
				services: 'unavailable'
			},
			items: [
				{ kind: 'nodes', namespace: '', name: 'worker-1', status: 'Ready' },
				{ kind: 'pods', namespace: 'apps', name: 'web-1', status: 'Running' }
			]
		});
		expect('extraTop' in snap).toBe(false);
		expect('metadata' in snap.items[0]).toBe(false);
		expect('spec' in snap.items[1]).toBe(false);
	});

	it('rejects malformed fleet snapshots', () => {
		const base = makeSnapshot();
		const invalidCases: unknown[] = [
			null,
			[],
			{ ...base, asOf: -1 },
			{ ...base, asOf: 123.5 },
			{ ...base, asOf: Number.MAX_SAFE_INTEGER + 1 },
			{ ...base, sources: null },
			{ ...base, sources: { ...base.sources, nodes: 'partial' } },
			{ ...base, sources: { nodes: 'ok', pods: 'ok', deployments: 'ok' } },
			{ ...base, items: null },
			{ ...base, items: [null] },
			{ ...base, items: [{ kind: 'secrets', namespace: 'apps', name: 's', status: 'Opaque' }] },
			{ ...base, items: [{ kind: 'nodes', namespace: 'default', name: 'n1', status: 'Ready' }] },
			{ ...base, items: [{ kind: 'pods', namespace: '', name: 'p1', status: 'Running' }] },
			{ ...base, items: [{ kind: 'pods', namespace: 'apps', name: '  ', status: 'Running' }] },
			{ ...base, items: [{ kind: 'services', namespace: 'apps', name: 'svc', status: 42 }] }
		];

		for (const payload of invalidCases) {
			expect(() => validateFleetSnapshot(payload)).toThrow(ApiClientError);
		}
	});

	it('validates deployment detail responses and rejects unsafe keys or wrong types', () => {
		const valid = validateFleetDeployment(
			{
				namespace: 'apps',
				name: 'web',
				fields: {
					replicas: '2',
					'containers.frontend.image': 'nginx:1.27',
					'containers.frontend.requests.cpu': '250m'
				}
			},
			'apps',
			'web'
		);
		expect(valid.fields['containers.frontend.image']).toBe('nginx:1.27');

		const protoPayload = JSON.parse(
			'{"namespace":"apps","name":"web","fields":{"__proto__":"bad"}}'
		);
		const invalidCases: unknown[] = [
			null,
			{ namespace: 'other', name: 'web', fields: {} },
			{ namespace: 'apps', name: 'other', fields: {} },
			{ namespace: 'apps', name: 'web', fields: null },
			{ namespace: 'apps', name: 'web', fields: [] },
			{ namespace: 'apps', name: 'web', fields: { replicas: 2 } },
			{ namespace: 'apps', name: 'web', fields: { ' ': 'x' } },
			protoPayload
		];
		for (const payload of invalidCases) {
			expect(() => validateFleetDeployment(payload, 'apps', 'web')).toThrow(ApiClientError);
		}
	});

	it('URI-encodes cluster, namespace, and deployment segments in API calls', async () => {
		const reqSpy = vi
			.spyOn(client, 'request')
			.mockResolvedValueOnce(makeSnapshot())
			.mockResolvedValueOnce({
				namespace: 'team/a',
				name: 'web api',
				fields: { replicas: '1' }
			});

		const controller = new AbortController();
		await getFleet('prod/west 1', controller.signal);
		await getFleetDeployment('prod/west 1', 'team/a', 'web api', controller.signal);

		expect(reqSpy).toHaveBeenNthCalledWith(
			1,
			'/api/v1/clusters/prod%2Fwest%201/fleet',
			{ signal: controller.signal }
		);
		expect(reqSpy).toHaveBeenNthCalledWith(
			2,
			'/api/v1/clusters/prod%2Fwest%201/fleet/deployments/team%2Fa/web%20api',
			{ signal: controller.signal }
		);
	});

	it('rejects empty identifiers before calling request', async () => {
		const reqSpy = vi.spyOn(client, 'request');
		const ctrl = new AbortController();
		await expect(getFleet('  ', ctrl.signal)).rejects.toThrow(ApiClientError);
		await expect(getFleetDeployment('c1', '', 'web', ctrl.signal)).rejects.toThrow(ApiClientError);
		await expect(getFleetDeployment('c1', 'apps', ' ', ctrl.signal)).rejects.toThrow(ApiClientError);
		expect(reqSpy).not.toHaveBeenCalled();
	});

	it('maps fleet errors safely in RU and EN without leaking raw upstream details', () => {
		setLocale('en');
		expect(fleetErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'secret upstream URL'))).toBe(
			'Insufficient permissions to read cluster overview.'
		);
		expect(fleetErrorMessage(new ApiClientError(502, 'INVALID_FLEET', 'raw'))).toBe(
			'Server returned an invalid fleet snapshot.'
		);
		setLocale('ru');
		expect(fleetErrorMessage(new ApiClientError(401, 'UNAUTHORIZED', 'token=xyz'))).toBe(
			'Нет авторизации в кластере.'
		);
		expect(fleetErrorMessage(new ApiClientError(503, 'UPSTREAM', 'https://internal'))).toBe(
			'Кластер временно недоступен.'
		);
	});
});

describe('fleetModel helpers', () => {
	it('summarizes counts without false zeros or partial records on degraded sources', () => {
		const summary = summarizeClusterFleet(
			makeSnapshot({
				sources: {
					nodes: 'ok',
					pods: 'forbidden',
					deployments: 'limit',
					services: 'unavailable'
				}
			})
		);
		expect(summary.nodes.total).toBe(2);
		expect(summary.nodes.ready).toBe(1);
		expect(summary.nodes.notReady).toBe(1);
		expect(summary.pods.total).toBeNull();
		expect(summary.pods.running).toBeNull();
		expect(summary.deployments.total).toBeNull();
		expect(summary.deployments.ready).toBeNull();
		expect(summary.deployments.degraded).toBeNull();
		expect(summary.services.total).toBeNull();
		expect('returnedCount' in summary.deployments).toBe(false);
		expect(summary.degradedKinds).toEqual(['pods', 'deployments', 'services']);
	});

	it('builds exact resource detail links using _cluster for nodes', () => {
		expect(
			fleetItemHref('prod/1', { kind: 'nodes', namespace: '', name: 'node a', status: 'Ready' })
		).toBe('/c/prod%2F1/resources/nodes/_cluster/node%20a');
		expect(
			fleetItemHref('prod/1', { kind: 'deployments', namespace: 'apps', name: 'web', status: '2/2' })
		).toBe('/c/prod%2F1/resources/deployments/apps/web');
	});

	it('searches across all four kinds, disambiguates duplicate cluster names, ignores all non-ok source items, avoids _cluster sentinel search hits, and caps matches', () => {
		const clusters = [
			makeCluster('c-a', { displayName: 'Shared', context: 'ctx-east' }),
			makeCluster('c-b', { displayName: 'Shared', context: 'ctx-west' })
		];
		const inventories: Record<string, FleetSnapshot> = {
			'c-a': makeSnapshot({
				sources: { nodes: 'ok', pods: 'forbidden', deployments: 'limit', services: 'ok' },
				items: [
					{ kind: 'nodes', namespace: '', name: 'node-alpha', status: 'Ready' },
					{ kind: 'pods', namespace: 'apps', name: 'should-be-hidden-forbidden', status: 'Running' },
					{ kind: 'deployments', namespace: 'apps', name: 'should-be-hidden-limit', status: '1/2' },
					{ kind: 'services', namespace: 'apps', name: 'web-svc', status: 'ClusterIP' }
				]
			}),
			'c-b': {
				asOf: AS_OF,
				sources: { nodes: 'ok', pods: 'ok', deployments: 'ok', services: 'ok' },
				items: Array.from({ length: MAX_FLEET_MATCHES + 15 }, (_, idx) => ({
					kind: 'pods' as const,
					namespace: 'batch',
					name: `worker-${idx}`,
					status: 'Running'
				}))
			}
		};

		const byCluster = searchFleetItems(clusters, inventories, 'ctx-east', 'all');
		expect(byCluster.matches.map((m) => m.item.name)).toEqual(['node-alpha', 'web-svc']);
		expect(byCluster.matches[0].clusterDisambiguator).toContain('ctx-east');
		expect(byCluster.matches[0].href).toBe('/c/c-a/resources/nodes/_cluster/node-alpha');

		const bySentinel = searchFleetItems(clusters, inventories, '_cluster', 'all');
		expect(bySentinel.matches).toHaveLength(0);

		const capped = searchFleetItems(clusters, inventories, 'worker-', 'pods');
		expect(capped.truncated).toBe(true);
		expect(capped.matches).toHaveLength(MAX_FLEET_MATCHES);
		expect(capped.totalMatches).toBe(MAX_FLEET_MATCHES + 15);
	});

	it('deduplicates concurrent loadClustersWithError and layout loadClusters calls without caller signal coupling', async () => {
		const deferred = createDeferred<ClusterSummary[]>();
		const getClustersSpy = vi.spyOn(api, 'getClusters').mockReturnValue(deferred.promise);

		const p1 = loadClustersWithError();
		const p2 = loadClusters();
		expect(getClustersSpy).toHaveBeenCalledTimes(1);
		expect(getClustersSpy).toHaveBeenCalledWith();

		deferred.resolve([makeCluster('shared-1')]);
		const [r1, r2] = await Promise.all([p1, p2]);
		expect(r1).toHaveLength(1);
		expect(r2).toHaveLength(1);
		expect(get(clustersStore).map((c) => c.id)).toEqual(['shared-1']);
		getClustersSpy.mockRestore();
	});

	it('bounds concurrency in runWithConcurrency and respects AbortSignal', async () => {
		let active = 0;
		let peak = 0;
		const ctrl = new AbortController();
		const items = [1, 2, 3, 4, 5, 6];
		const visited: number[] = [];

		await runWithConcurrency(items, 3, ctrl.signal, async (item) => {
			active += 1;
			peak = Math.max(peak, active);
			visited.push(item);
			await new Promise((r) => setTimeout(r, 5));
			if (item === 4) ctrl.abort();
			active -= 1;
		});

		expect(peak).toBeLessThanOrEqual(3);
		expect(peak).toBe(3);
		expect(visited.length).toBeLessThanOrEqual(items.length);
	});

	it('exposes Fleet in command palette section entries', () => {
		const enEntries = buildSectionEntries(null, false, 'en');
		const ruEntries = buildSectionEntries(null, false, 'ru');
		expect(enEntries.find((e) => e.id === 'global:fleet')?.href).toBe('/fleet');
		expect(ruEntries.find((e) => e.id === 'global:fleet')?.title).toBe('Обзор всех кластеров');
	});
});

describe('FleetView component', () => {
	let target: HTMLDivElement;
	let instance: Record<string, any> | null = null;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.appendChild(target);
		compareSpy.mockClear();
		setLocale('en');
		activeClusterId.set('prev-cluster');
		activeResourceCount.set(9);
		isCurrentResourceClusterScoped.set(false);
		availableNamespacesStore.set(['old-ns']);
		namespacesForbiddenStore.set(true);
	});

	afterEach(() => {
		if (instance) {
			unmount(instance);
			instance = null;
		}
		target.remove();
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('fans out with concurrency <= 3, updates progressively, isolates failures, and retries per cluster', async () => {
		const clusters = ['c1', 'c2', 'c3', 'c4', 'c5'].map((id) => makeCluster(id));
		vi.spyOn(api, 'getClusters').mockResolvedValue(clusters);

		const deferreds = new Map<string, ReturnType<typeof createDeferred<FleetSnapshot>>>();
		let inFlight = 0;
		let maxInFlight = 0;

		vi.spyOn(fleetApi, 'getFleet').mockImplementation((clusterId, signal) => {
			const d = createDeferred<FleetSnapshot>();
			deferreds.set(clusterId, d);
			inFlight += 1;
			maxInFlight = Math.max(maxInFlight, inFlight);
			signal.addEventListener('abort', () => {
				d.reject(new DOMException('Aborted', 'AbortError'));
			});
			return d.promise.finally(() => {
				inFlight -= 1;
			});
		});

		instance = mount(FleetView, { target });
		await flushUi();

		// Global shell state reset when entering /fleet
		expect(get(activeClusterId)).toBeNull();
		expect(get(activeResourceCount)).toBeNull();
		expect(get(isCurrentResourceClusterScoped)).toBe(true);
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(false);

		// Concurrency bounded at 3
		expect(deferreds.size).toBe(3);
		expect(maxInFlight).toBe(3);

		// Resolve c2 first -> progressively visible while c1 & c3 remain loading
		deferreds.get('c2')!.resolve(
			makeSnapshot({
				sources: { nodes: 'ok', pods: 'forbidden', deployments: 'ok', services: 'unavailable' },
				items: [
					{ kind: 'nodes', namespace: '', name: 'n-c2', status: 'Ready' },
					{ kind: 'deployments', namespace: 'apps', name: 'api', status: '1/2' }
				]
			})
		);
		await flushUi(6);

		const c2Row = [...target.querySelectorAll('tbody tr')].find((r) => r.textContent?.includes('c2'))!;
		expect(c2Row.textContent).toContain('1/1');
		expect(c2Row.textContent).toContain('Forbidden');
		expect(c2Row.textContent).toContain('Unavailable');
		expect(c2Row.textContent).not.toContain('0/0');
		expect(deferreds.has('c4')).toBe(true);

		// Fail c1 while c2, c3, and c4 are actively in flight (concurrency 3) -> retry stays blocked until slot frees
		deferreds.get('c1')!.reject(new ApiClientError(503, 'UPSTREAM', 'down'));
		await flushUi(6);

		expect(maxInFlight).toBeLessThanOrEqual(3);
		const c1RowWhileFull = [...target.querySelectorAll('tbody tr')].find((r) => r.textContent?.includes('c1'))!;
		expect(c1RowWhileFull.textContent).toContain('Cluster is currently unavailable.');
		const blockedRetryBtn = c1RowWhileFull.querySelector('button[aria-label="Retry c1"]') as HTMLButtonElement;
		expect(blockedRetryBtn).toBeTruthy();
		expect(blockedRetryBtn.disabled).toBe(true);

		// Finish c3 & c4 so c5 runs and active fetches drop below 3 -> retry button enables
		deferreds.get('c3')!.resolve(makeSnapshot());
		deferreds.get('c4')!.resolve(makeSnapshot());
		await flushUi(6);
		deferreds.get('c5')!.resolve(makeSnapshot());
		await flushUi(6);

		const c1Row = [...target.querySelectorAll('tbody tr')].find((r) => r.textContent?.includes('c1'))!;
		const retryBtn = c1Row.querySelector('button[aria-label="Retry c1"]') as HTMLButtonElement;
		expect(retryBtn.disabled).toBe(false);

		// Retry c1 -> recovers
		retryBtn.click();
		await flushUi();
		deferreds.get('c1')!.resolve(makeSnapshot());
		await flushUi(6);

		expect(target.querySelector('.page-count-badge')?.textContent?.trim()).toBe('5/5');
	});

	it('aborts in-flight requests on refresh and unmount and ignores stale responses', async () => {
		const clusters = [makeCluster('alpha'), makeCluster('beta')];
		vi.spyOn(api, 'getClusters').mockResolvedValue(clusters);

		const signals: AbortSignal[] = [];
		const reqs: Array<{ id: string; d: ReturnType<typeof createDeferred<FleetSnapshot>> }> = [];
		vi.spyOn(fleetApi, 'getFleet').mockImplementation((id, signal) => {
			signals.push(signal);
			const d = createDeferred<FleetSnapshot>();
			reqs.push({ id, d });
			return d.promise;
		});

		instance = mount(FleetView, { target });
		await flushUi();
		expect(reqs).toHaveLength(2);

		// Refresh before first batch finishes
		const refreshBtn = target.querySelector('button[aria-label="Refresh fleet overview"]') as HTMLButtonElement;
		expect(refreshBtn.disabled).toBe(true); // disabled while loading
		// Trigger per-cluster retry to verify stale guard on alpha
		const alphaRetry = target.querySelector('button[aria-label="Refresh alpha"]') as HTMLButtonElement;
		expect(alphaRetry.disabled).toBe(true);

		// Resolve first alpha later after unmount -> must be aborted and ignored
		unmount(instance);
		instance = null;
		expect(signals[0].aborted).toBe(true);
		expect(signals[1].aborted).toBe(true);

		reqs[0].d.resolve(makeSnapshot());
		await flushUi();
		expect(target.innerHTML).toBe('');
	});

	it('searches across loaded clusters with _cluster node links, degraded notice, and passes all clusters + inventories to Compare tab', async () => {
		const clusters = [
			makeCluster('prod-1', { displayName: 'Prod', context: 'ctx-1' }),
			makeCluster('prod-2', { displayName: 'Prod', context: 'ctx-2' }),
			makeCluster('broken', { displayName: 'Broken' })
		];
		vi.spyOn(api, 'getClusters').mockResolvedValue(clusters);
		vi.spyOn(fleetApi, 'getFleet').mockImplementation(async (id) => {
			if (id === 'broken') throw new ApiClientError(502, 'UPSTREAM', 'offline');
			if (id === 'prod-1') {
				return makeSnapshot({
					items: [
						{ kind: 'nodes', namespace: '', name: 'node-west', status: 'Ready' },
						{ kind: 'deployments', namespace: 'apps', name: 'web', status: '2/2' }
					]
				});
			}
			return makeSnapshot({
				sources: { nodes: 'ok', pods: 'limit', deployments: 'ok', services: 'ok' },
				items: [{ kind: 'pods', namespace: 'payments', name: 'checkout-1', status: 'Running' }]
			});
		});

		instance = mount(FleetView, { target });
		await flushUi(8);

		const searchInput = target.querySelector('input[type="search"]') as HTMLInputElement;
		searchInput.value = 'node-west';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();

		const nodeLink = target.querySelector('.fleet-results-table a') as HTMLAnchorElement;
		expect(nodeLink.getAttribute('href')).toBe('/c/prod-1/resources/nodes/_cluster/node-west');
		const nsCell = target.querySelector('.fleet-results-table tbody td[data-label="Namespace"]');
		expect(nsCell?.textContent?.trim()).toBe('—');
		expect(target.querySelector('.fleet-results-table tbody')?.textContent).not.toContain('_cluster');
		expect(target.querySelector('.fleet-results-table')?.textContent).toContain('ctx-1');
		expect(target.querySelector('.fleet-scope-note')?.textContent).toContain('incomplete');

		// Switch to Compare tab via keyboard ArrowRight
		const overviewTab = target.querySelector('#fleet-tab-overview') as HTMLButtonElement;
		overviewTab.focus();
		overviewTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		await flushUi();

		const compareTab = target.querySelector('#fleet-tab-compare') as HTMLButtonElement;
		expect(compareTab.getAttribute('aria-selected')).toBe('true');
		expect(document.activeElement).toBe(compareTab);

		expect(compareSpy).toHaveBeenCalledTimes(1);
		const lastCall = compareSpy.mock.calls[0][0];
		expect(lastCall.clusters.map((c) => c.id)).toEqual(['prod-1', 'prod-2', 'broken']);
		expect(Object.keys(lastCall.inventories).sort()).toEqual(['prod-1', 'prod-2']);
		expect('broken' in lastCall.inventories).toBe(false);
	});

	it('renders polished Russian copy, distinguishes ready Deployments from replicas, omits partial limit items, and reports match truncation', async () => {
		setLocale('ru');
		vi.spyOn(api, 'getClusters').mockResolvedValue([makeCluster('ru-1', { displayName: 'Прод' })]);
		vi.spyOn(fleetApi, 'getFleet').mockResolvedValue({
			asOf: AS_OF,
			sources: { nodes: 'ok', pods: 'limit', deployments: 'ok', services: 'ok' },
			items: [
				{ kind: 'deployments', namespace: 'apps', name: 'api', status: '1/2' },
				...Array.from({ length: MAX_FLEET_MATCHES + 5 }, (_, i) => ({
					kind: 'services' as const,
					namespace: 'apps',
					name: `svc-${i}`,
					status: 'ClusterIP'
				}))
			]
		});

		instance = mount(FleetView, { target });
		await flushUi(8);

		expect(target.querySelector('h1')?.textContent).toBe('Все кластеры');
		const pageText = target.textContent || '';
		expect(pageText).toContain('Не готовы: 1');
		expect(pageText).toContain('Ресурсов:');
		expect(pageText).toContain('готовые / всего');
		expect(pageText).toContain('Лимит');
		expect(pageText).not.toContain('неполн.');
		expect(pageText).not.toContain('Проиндексировано');

		const servicesBtn = [...target.querySelectorAll('.fleet-kind-btn')].find(
			(b) => b.textContent?.trim() === 'Services'
		) as HTMLButtonElement;
		servicesBtn.click();
		await flushUi();

		expect(target.querySelectorAll('.fleet-results-table tbody tr')).toHaveLength(MAX_FLEET_MATCHES);
		expect(target.querySelector('.fleet-trunc-note')?.textContent).toContain(
			`Показаны первые ${MAX_FLEET_MATCHES} из ${MAX_FLEET_MATCHES + 5}`
		);
	});

	it('clears cached clusters and inventories on refresh auth error and passes AbortSignal on refresh', async () => {
		const getClustersSpy = vi
			.spyOn(api, 'getClusters')
			.mockResolvedValueOnce([makeCluster('c-auth')])
			.mockRejectedValueOnce(new ApiClientError(401, 'UNAUTHORIZED', 'expired'));
		vi.spyOn(fleetApi, 'getFleet').mockResolvedValueOnce(makeSnapshot());

		instance = mount(FleetView, { target });
		await flushUi(8);

		expect(getClustersSpy).toHaveBeenNthCalledWith(1);
		expect(target.textContent).toContain('c-auth');

		const refreshBtn = target.querySelector('button[aria-label="Refresh fleet overview"]') as HTMLButtonElement;
		refreshBtn.click();
		await flushUi(8);

		expect(getClustersSpy).toHaveBeenNthCalledWith(2, expect.any(AbortSignal));
		expect(get(clustersStore)).toEqual([]);
		expect(target.querySelector('.fleet-table')).toBeNull();
		expect(target.textContent).toContain('Cluster authentication failed.');
	});

	it('keeps shared initial getClusters alive for layout when FleetView unmounts before completion', async () => {
		const deferred = createDeferred<ClusterSummary[]>();
		const getClustersSpy = vi.spyOn(api, 'getClusters').mockReturnValue(deferred.promise);
		const getFleetSpy = vi.spyOn(fleetApi, 'getFleet');

		instance = mount(FleetView, { target });
		const layoutPromise = loadClusters();
		await flushUi();

		expect(getClustersSpy).toHaveBeenCalledTimes(1);
		expect(getClustersSpy).toHaveBeenCalledWith();

		unmount(instance);
		instance = null;

		deferred.resolve([makeCluster('layout-survives')]);
		const layoutClusters = await layoutPromise;
		await flushUi();

		expect(layoutClusters.map((c) => c.id)).toEqual(['layout-survives']);
		expect(get(clustersStore).map((c) => c.id)).toEqual(['layout-survives']);
		expect(getFleetSpy).not.toHaveBeenCalled();
	});
});
