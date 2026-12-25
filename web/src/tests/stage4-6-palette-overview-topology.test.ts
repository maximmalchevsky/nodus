import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import CommandPalette from '../lib/components/shell/CommandPalette.svelte';
import { openCommandPalette, closeCommandPalette } from '../lib/stores/commandPalette';
import { activeClusterId } from '../lib/stores/clusters';
import { api, ApiClientError } from '../lib/api/client';
import { buildClusterOverview } from '../lib/resources/clusterOverview';
import {
	buildTopologyGraph,
	getConnectedSubgraph,
	layoutTopologyNodes
} from '../lib/resources/topologyGraph';
import type { RawResource } from '../lib/api/types';

const navMocks = vi.hoisted(() => ({
	goto: vi.fn(),
	page: {
		params: { id: 'c1' },
		url: new URL('http://localhost/c/c1?ns=apps')
	}
}));

vi.mock('$app/navigation', () => ({ goto: navMocks.goto }));
vi.mock('$app/state', () => ({ page: navMocks.page }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(true)
}));

describe('Stages 4-6: Command Palette, Cluster Overview & Topology Map', () => {
	let target: HTMLDivElement;
	let app: Record<string, any> | undefined;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.append(target);
		navMocks.goto.mockReset();
		closeCommandPalette();
		activeClusterId.set('c1');
	});

	afterEach(async () => {
		closeCommandPalette();
		if (app) await unmount(app);
		app = undefined;
		target.remove();
		vi.restoreAllMocks();
	});

	it('Stage 4: Command Palette searches resources, sections, YAML/logs jumps, reports 403 honestly, and NEVER fetches Secrets', async () => {
		const requestedKinds: string[] = [];
		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_cId, kind) => {
			requestedKinds.push(kind);
			if (kind === 'nodes') {
				throw new ApiClientError(403, 'FORBIDDEN', 'forbidden nodes');
			}
			if (kind === 'pods') {
				return {
					items: [
						{
							apiVersion: 'v1',
							kind: 'Pod',
							metadata: { name: 'checkout-api', namespace: 'apps', uid: 'p-1' }
						}
					],
					resourceVersion: '10'
				};
			}
			return { items: [], resourceVersion: '10' };
		});

		const trigger = document.createElement('button');
		document.body.append(trigger);
		trigger.focus();

		app = mount(CommandPalette, { target });
		openCommandPalette('');
		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		expect(requestedKinds).not.toContain('secrets');
		expect(target.textContent).toContain('Нет прав (403) для поиска: Nodes');
		expect(target.textContent).toContain('Обзор кластера');
		expect(target.textContent).toContain('Карта связей (Топология)');

		const input = target.querySelector<HTMLInputElement>('.cmd-palette-input')!;
		input.value = 'checkout-api логи';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();

		const options = Array.from(target.querySelectorAll<HTMLButtonElement>('[role="option"]'));
		expect(options.length).toBeGreaterThanOrEqual(2);
		expect(options[0].textContent).toContain('checkout-api — Логи');

		input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
		flushSync();
		expect(navMocks.goto).toHaveBeenCalledWith(
			'/c/c1/resources/pods/apps/checkout-api?tab=logs&ns=apps'
		);

		// Reopen & Escape restores focus
		trigger.focus();
		openCommandPalette('');
		flushSync();
		await tick();
		target.querySelector<HTMLInputElement>('.cmd-palette-input')!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		flushSync();
		await tick();
		expect(target.querySelector('.cmd-palette-dialog')).toBeNull();
		expect(document.activeElement).toBe(trigger);
		trigger.remove();
	});

	it('Stage 5: Cluster Overview aggregates CPU/RAM coverage, problem workloads, restarts, warnings, certificates & unavailable metrics honestly', () => {
		const nodes: RawResource[] = [
			{
				apiVersion: 'v1',
				kind: 'Node',
				metadata: { name: 'node-worker-1' },
				status: {
					allocatable: { cpu: '4', memory: '8Gi' },
					conditions: [{ type: 'Ready', status: 'True' }]
				}
			},
			{
				apiVersion: 'v1',
				kind: 'Node',
				metadata: { name: 'node-worker-2' },
				status: {
					allocatable: { cpu: '4', memory: '8Gi' },
					conditions: [{ type: 'Ready', status: 'False', reason: 'KubeletNotReady' }]
				}
			}
		];
		const pods: RawResource[] = [
			{
				apiVersion: 'v1',
				kind: 'Pod',
				metadata: { name: 'api-ok', namespace: 'apps' },
				status: { phase: 'Running', containerStatuses: [{ name: 'api', ready: true, restartCount: 1, state: { running: {} } }] }
			},
			{
				apiVersion: 'v1',
				kind: 'Pod',
				metadata: { name: 'worker-crash', namespace: 'apps' },
				spec: { containers: [{ name: 'w' }] },
				status: {
					phase: 'Pending',
					containerStatuses: [{ name: 'w', ready: false, restartCount: 6, state: { waiting: { reason: 'CrashLoopBackOff' } } }]
				}
			}
		];
		const deployments: RawResource[] = [
			{
				apiVersion: 'apps/v1',
				kind: 'Deployment',
				metadata: { name: 'web', namespace: 'apps' },
				spec: { replicas: 3 },
				status: { readyReplicas: 1 }
			}
		];
		const events: RawResource[] = [
			{
				apiVersion: 'v1',
				kind: 'Event',
				metadata: { name: 'ev-warn', namespace: 'apps', uid: 'ew-1' },
				type: 'Warning',
				reason: 'BackOff',
				message: 'Back-off restarting',
				lastTimestamp: '2026-12-13T10:00:00Z',
				involvedObject: { apiVersion: 'v1', kind: 'Pod', name: 'worker-crash', namespace: 'apps' }
			} as any
		];

		const overview = buildClusterOverview({
			clusterId: 'c1',
			namespace: 'apps',
			nodes,
			nodesStatus: { status: 'ok', count: 2 },
			pods,
			podsStatus: { status: 'ok', count: 2 },
			deployments,
			statefulsets: [],
			daemonsets: [],
			workloadsStatus: { status: 'ok' },
			events,
			eventsStatus: { status: 'ok', count: 1 },
			nodeMetrics: {
				available: true,
				items: [
					{
						name: 'node-worker-1',
						timestamp: '2026-12-13T10:00:00Z',
						window: '30s',
						usage: { cpu: { value: 1 }, memory: { value: 2048 } }
					}
				]
			},
			nodeMetricsStatus: { status: 'ok', count: 1 },
			podMetrics: null,
			podMetricsStatus: { status: 'unavailable', message: 'Metrics API (Pods) недоступен в кластере' },
			certificates: [
				{
					name: 'edge-tls',
					namespace: 'apps',
					notAfter: '2026-12-20T00:00:00Z',
					ready: { status: 'True', observation: 'current' },
					ingresses: ['web-ingress']
				}
			],
			certificatesStatus: { status: 'ok', count: 1, scopeNote: 'namespace: apps' },
			nowMs: new Date('2026-12-13T00:00:00Z').getTime()
		});

		expect(overview.cpu.reportingNodes).toBe(1);
		expect(overview.cpu.totalNodes).toBe(2);
		expect(overview.cpu.usedFormatted).toBe('1 CPU');
		expect(overview.nodeSummary.ready).toBe(1);
		expect(overview.nodeSummary.notReady).toBe(1);
		expect(overview.podSummary.totalRestarts).toBe(7);
		expect(overview.podSummary.problemPods[0]).toMatchObject({
			name: 'worker-crash', readyLabel: '0/1', status: 'CrashLoopBackOff', restarts: 6
		});
		expect(overview.problemWorkloads[0].readyLabel).toBe('1/3');
		expect(overview.warnings.items[0].involvedHref).toBe('/c/c1/resources/pods/apps/worker-crash');
		expect(overview.sources.podMetrics.status).toBe('unavailable');
		expect(overview.certificates[0].state).toBe('soon');
	});

	it('Stage 6: Topology Graph distinguishes Ingress->Service, EndpointSlice, selector fallback, and ownerReferences', () => {
		const dep: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web', namespace: 'apps', uid: 'dep-1' },
			spec: { replicas: 1 },
			status: { readyReplicas: 1 }
		};
		const rs: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'ReplicaSet',
			metadata: {
				name: 'web-rs',
				namespace: 'apps',
				uid: 'rs-1',
				ownerReferences: [{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'dep-1' }]
			},
			spec: { replicas: 1 },
			status: { readyReplicas: 1 }
		};
		const pod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: {
				name: 'web-pod-1',
				namespace: 'apps',
				uid: 'pod-1',
				labels: { app: 'web' },
				ownerReferences: [{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'web-rs', uid: 'rs-1' }]
			},
			status: { phase: 'Running', containerStatuses: [{ name: 'web', ready: true, state: { running: {} } }] }
		};
		const svcReady: RawResource = {
			apiVersion: 'v1',
			kind: 'Service',
			metadata: { name: 'web-svc', namespace: 'apps', uid: 'svc-1' },
			spec: { type: 'ClusterIP', selector: { app: 'web' } }
		};
		const svcForbiddenEp: RawResource = {
			apiVersion: 'v1',
			kind: 'Service',
			metadata: { name: 'web-fallback', namespace: 'apps', uid: 'svc-2' },
			spec: { type: 'ClusterIP', selector: { app: 'web' } }
		};
		const ing: RawResource = {
			apiVersion: 'networking.k8s.io/v1',
			kind: 'Ingress',
			metadata: { name: 'web-ing', namespace: 'apps', uid: 'ing-1' },
			spec: {
				rules: [{ host: 'app.example.invalid', http: { paths: [{ path: '/', backend: { service: { name: 'web-svc', port: { number: 80 } } } }] } }]
			}
		};

		const graph = buildTopologyGraph({
			clusterId: 'c1',
			ingresses: [ing],
			services: [svcReady, svcForbiddenEp],
			deployments: [dep],
			replicasets: [rs],
			pods: [pod],
			endpointEvidence: {
				'svc-1': { status: 'ok', pods: { 'pod-1': 'ready' } },
				'svc-2': { status: 'forbidden' }
			},
			layerAvailability: {
				ingresses: 'ok',
				services: 'ok',
				endpointslices: 'ok',
				deployments: 'ok',
				replicasets: 'ok',
				pods: 'ok'
			}
		});

		expect(graph.edges.some((e) => e.kind === 'ingress-service')).toBe(true);
		expect(graph.edges.some((e) => e.kind === 'endpoint-slice' && e.state === 'ready')).toBe(true);
		expect(graph.edges.some((e) => e.kind === 'service-selector')).toBe(true);
		expect(graph.edges.filter((e) => e.kind === 'owner-ref')).toHaveLength(2);

		const connected = getConnectedSubgraph(graph, 'ingress:apps:ing-1');
		expect(connected.nodeIds.has('service:apps:svc-1')).toBe(true);
		expect(connected.nodeIds.has('pod:apps:pod-1')).toBe(true);
		expect(connected.nodeIds.has('deployment:apps:dep-1')).toBe(true);
	});

	it('keeps standalone matches and overlapping connections without including unrelated pods', () => {
		const graph = buildTopologyGraph({
			clusterId: 'c1',
			ingresses: [], deployments: [], replicasets: [],
			services: [{
				apiVersion: 'v1', kind: 'Service', metadata: { name: 'web', namespace: 'apps', uid: 'svc' },
				spec: { selector: { app: 'web' } }
			}],
			pods: ['web', 'probe', 'unrelated'].map(name => ({
				apiVersion: 'v1', kind: 'Pod', metadata: { name, uid: name, namespace: 'apps', labels: { app: name } },
				status: { phase: 'Running', containerStatuses: [{ name: 'main', ready: false }] }
			})),
			endpointEvidence: { svc: { status: 'forbidden' } },
			layerAvailability: {
				ingresses: 'ok', services: 'ok', endpointslices: 'forbidden',
				deployments: 'ok', replicasets: 'ok', pods: 'ok'
			}
		});
		expect(graph.nodes.find(n => n.name === 'probe')?.statusText).toBe('Not ready');
		const roots = ['service:apps:svc', 'pod:apps:probe', 'pod:apps:web'];
		const result = getConnectedSubgraph(graph, roots);
		expect(result.nodeIds).toEqual(new Set(roots));
		expect(result.edgeIds.size).toBe(1);
		expect(getConnectedSubgraph(graph, []).nodeIds.size).toBe(0);
	});

	it('Stage 4 extended: Command Palette traps Tab focus, closes via Escape from Close button, clears index on cluster switch, and reports truncated continue index', async () => {
		const requestedClusters: string[] = [];
		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (cId, kind) => {
			requestedClusters.push(cId);
			if (cId === 'c1' && kind === 'pods') {
				return {
					items: [{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'c1-only-pod', namespace: 'apps', uid: 'p-c1' } }],
					resourceVersion: '10',
					continue: 'next-page-token'
				};
			}
			return { items: [], resourceVersion: '10' };
		});

		const trigger = document.createElement('button');
		document.body.append(trigger);
		trigger.focus();

		app = mount(CommandPalette, { target });
		openCommandPalette('');
		flushSync();
		await tick();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		expect(target.textContent).toContain('Индекс неполный');
		expect(target.textContent).toContain('c1-only-pod');

		const dialog = target.querySelector<HTMLElement>('.cmd-palette-dialog')!;
		const closeBtn = target.querySelector<HTMLButtonElement>('button[aria-label="Закрыть палитру команд"]')!;
		const input = target.querySelector<HTMLInputElement>('.cmd-palette-input')!;
		const options = Array.from(target.querySelectorAll<HTMLElement>('.cmd-palette-option'));

		// Tab from last focusable loops to input; Shift+Tab from input loops to last focusable
		options.at(-1)!.focus();
		dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }));
		expect(document.activeElement).toBe(input);

		input.focus();
		dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }));
		expect(document.activeElement).toBe(options.at(-1));

		// Switching cluster immediately purges stale c1 index items
		activeClusterId.set('c2');
		navMocks.page.params = { id: 'c2' };
		navMocks.page.url = new URL('http://localhost/c/c2?ns=');
		flushSync();
		await tick();
		expect(target.textContent).not.toContain('c1-only-pod');
		await new Promise((r) => setTimeout(r, 30));
		flushSync();
		expect(requestedClusters).toContain('c2');

		// Escape from Close button closes palette and restores focus to trigger
		closeBtn.focus();
		dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
		flushSync();
		await tick();
		expect(target.querySelector('.cmd-palette-dialog')).toBeNull();
		expect(document.activeElement).toBe(trigger);
		trigger.remove();
	});

	it('Stage 5 extended: preserves Completed/Unknown Pod buckets, enforces full comparable-node coverage for %, and rejects mismatched UID/timestamp metrics', () => {
		const nodes: RawResource[] = [
			{
				apiVersion: 'v1',
				kind: 'Node',
				metadata: { name: 'n1', uid: 'n1-uid', creationTimestamp: '2026-12-13T09:00:00Z' },
				status: { allocatable: { cpu: '4', memory: '8Gi' }, conditions: [{ type: 'Ready', status: 'True' }] }
			},
			{
				apiVersion: 'v1',
				kind: 'Node',
				metadata: { name: 'n2', uid: 'n2-uid', creationTimestamp: '2026-12-13T09:00:00Z' },
				status: { allocatable: { cpu: '4', memory: '8Gi' }, conditions: [{ type: 'Ready', status: 'True' }] }
			}
		];
		const pods: RawResource[] = [
			{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'p-run', namespace: 'apps' }, status: { phase: 'Running', containerStatuses: [{ name: 'c', ready: true, state: { running: {} } }] } },
			{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'p-done', namespace: 'apps' }, status: { phase: 'Succeeded' } },
			{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'p-unk', namespace: 'apps' }, status: { phase: 'Unknown' } },
			{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'p-err', namespace: 'apps' }, status: { phase: 'Failed' } }
		];

		// Sample for n1 has stale timestamp (before creation), n2 has wrong UID -> both rejected, percentValue MUST stay null!
		const partialOverview = buildClusterOverview({
			clusterId: 'c1',
			namespace: '',
			nodes,
			nodesStatus: { status: 'ok', count: 2 },
			pods,
			podsStatus: { status: 'ok', count: 4 },
			deployments: [],
			statefulsets: [],
			daemonsets: [],
			workloadsStatus: { status: 'ok' },
			events: [],
			eventsStatus: { status: 'ok', count: 0 },
			nodeMetrics: {
				available: true,
				items: [
					{
						name: 'n1',
						uid: 'n1-uid',
						timestamp: '2026-12-13T08:00:00Z',
						window: '30s',
						usage: { cpu: { value: 2 }, memory: { value: 4096 } }
					},
					{
						name: 'n2',
						uid: 'n2-old-uid',
						timestamp: '2026-12-13T10:00:00Z',
						window: '30s',
						usage: { cpu: { value: 2 }, memory: { value: 4096 } }
					}
				]
			},
			nodeMetricsStatus: { status: 'ok', count: 2 },
			podMetrics: null,
			podMetricsStatus: { status: 'ok', count: 0 },
			certificates: [],
			certificatesStatus: { status: 'ok', count: 0, scopeNote: 'cluster' }
		});

		expect(partialOverview.podSummary.running).toBe(1);
		expect(partialOverview.podSummary.completed).toBe(1);
		expect(partialOverview.podSummary.unknown).toBe(1);
		expect(partialOverview.podSummary.error).toBe(1);
		expect(partialOverview.cpu.reportingNodes).toBe(0);
		expect(partialOverview.cpu.percentValue).toBeNull();
		expect(partialOverview.memory.percentValue).toBeNull();

		// Valid matching UID + fresh timestamp across ALL nodes produces exact comparable %
		const fullOverview = buildClusterOverview({
			clusterId: 'c1',
			namespace: '',
			nodes,
			nodesStatus: { status: 'ok', count: 2 },
			pods,
			podsStatus: { status: 'ok', count: 4 },
			deployments: [],
			statefulsets: [],
			daemonsets: [],
			workloadsStatus: { status: 'ok' },
			events: [],
			eventsStatus: { status: 'ok', count: 0 },
			nodeMetrics: {
				available: true,
				items: [
					{ name: 'n1', uid: 'n1-uid', timestamp: '2026-12-13T10:00:00Z', window: '30s', usage: { cpu: { value: 2 }, memory: { value: 4096 } } },
					{ name: 'n2', uid: 'n2-uid', timestamp: '2026-12-13T10:00:00Z', window: '30s', usage: { cpu: { value: 2 }, memory: { value: 4096 } } }
				]
			},
			nodeMetricsStatus: { status: 'ok', count: 2 },
			podMetrics: null,
			podMetricsStatus: { status: 'ok', count: 0 },
			certificates: [],
			certificatesStatus: { status: 'ok', count: 0, scopeNote: 'cluster' }
		});
		expect(fullOverview.cpu.reportingNodes).toBe(2);
		expect(fullOverview.cpu.percentValue).toBeCloseTo(50, 1);
		expect(fullOverview.memory.percentValue).toBeCloseTo(50, 1);
	});

	it('Stage 6 extended: isolates same-name recreated Deployment from orphan ownerRef UID, keeps 0-endpoint Ingress honest, and re-packs filtered layout', () => {
		const recreatedDep: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web', namespace: 'apps', uid: 'dep-live-new' },
			spec: { replicas: 1 },
			status: { readyReplicas: 1 }
		};
		const orphanRs: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'ReplicaSet',
			metadata: {
				name: 'web-orphan-rs',
				namespace: 'apps',
				uid: 'rs-orphan',
				ownerReferences: [{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'dep-deleted-old' }]
			},
			spec: { replicas: 0 },
			status: { readyReplicas: 0 }
		};
		const emptySvc: RawResource = {
			apiVersion: 'v1',
			kind: 'Service',
			metadata: { name: 'empty-svc', namespace: 'apps', uid: 'svc-empty' },
			spec: { type: 'ClusterIP', selector: { app: 'ghost' } }
		};
		const ingToEmpty: RawResource = {
			apiVersion: 'networking.k8s.io/v1',
			kind: 'Ingress',
			metadata: { name: 'empty-ing', namespace: 'apps', uid: 'ing-empty' },
			spec: {
				rules: [{ host: 'empty.invalid', http: { paths: [{ path: '/', backend: { service: { name: 'empty-svc', port: { number: 80 } } } }] } }]
			}
		};

		const graph = buildTopologyGraph({
			clusterId: 'c1',
			ingresses: [ingToEmpty],
			services: [emptySvc],
			deployments: [recreatedDep],
			replicasets: [orphanRs],
			pods: [],
			endpointEvidence: {
				'svc-empty': { status: 'ok', pods: {} }
			},
			layerAvailability: {
				ingresses: 'ok',
				services: 'ok',
				endpointslices: 'partial-forbidden',
				deployments: 'ok',
				replicasets: 'ok',
				pods: 'ok'
			}
		});

		// Live recreated Deployment MUST NOT link to orphan ReplicaSet with old UID
		const liveDepNode = graph.nodes.find((n) => n.uid === 'dep-live-new' && !n.missing)!;
		const ghostDepNode = graph.nodes.find((n) => n.uid === 'dep-deleted-old' && n.missing)!;
		expect(liveDepNode).toBeDefined();
		expect(ghostDepNode).toBeDefined();
		expect(graph.edges.some((e) => e.fromId === liveDepNode.id)).toBe(false);
		expect(graph.edges.some((e) => e.fromId === ghostDepNode.id && e.unverified)).toBe(true);

		// Ingress to 0-endpoint Service is warn ("нет ready backend"), NOT ok
		const ingNode = graph.nodes.find((n) => n.uid === 'ing-empty')!;
		expect(ingNode.statusTone).toBe('warn');
		expect(ingNode.statusText).toContain('нет ready backend');
		expect(graph.layerAvailability.endpointslices).toBe('partial-forbidden');

		// Filtered relayout places connected nodes at smaller Y above disconnected live Deployment
		const relaid = layoutTopologyNodes(graph.nodes, graph.edges);
		const laidGhost = relaid.find((n) => n.id === ghostDepNode.id)!;
		const laidLive = relaid.find((n) => n.id === liveDepNode.id)!;
		expect(laidGhost.y).toBeLessThan(laidLive.y);
	});

	it('Stage 5 partial Pod metrics: shows explicit incompleteness for missing container CPU or omitted regular container while keeping valid Memory', () => {
		const podPartialCpu: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'api-partial-cpu', namespace: 'apps', uid: 'p-cpu' },
			spec: { containers: [{ name: 'main' }, { name: 'sidecar' }] },
			status: { phase: 'Running', containerStatuses: [{ name: 'main', ready: true, state: { running: {} } }] }
		};
		const podMissingSidecar: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'api-missing-ctr', namespace: 'apps', uid: 'p-ctr' },
			spec: { containers: [{ name: 'main' }, { name: 'sidecar' }] },
			status: { phase: 'Running', containerStatuses: [{ name: 'main', ready: true, state: { running: {} } }] }
		};

		const overview = buildClusterOverview({
			clusterId: 'c1',
			namespace: 'apps',
			nodes: [],
			nodesStatus: { status: 'ok', count: 0 },
			pods: [podPartialCpu, podMissingSidecar],
			podsStatus: { status: 'ok', count: 2 },
			deployments: [],
			statefulsets: [],
			daemonsets: [],
			workloadsStatus: { status: 'ok' },
			events: [],
			eventsStatus: { status: 'ok', count: 0 },
			nodeMetrics: null,
			nodeMetricsStatus: { status: 'unavailable' },
			podMetrics: {
				available: true,
				items: [
					{
						name: 'api-partial-cpu',
						namespace: 'apps',
						uid: 'p-cpu',
						timestamp: '2026-12-13T10:00:00Z',
						window: '30s',
						usage: { memory: { value: 192 } },
						partial: true,
						measuredContainers: ['main', 'sidecar']
					},
					{
						name: 'api-missing-ctr',
						namespace: 'apps',
						uid: 'p-ctr',
						timestamp: '2026-12-13T10:00:00Z',
						window: '30s',
						usage: { cpu: { value: 0.2 }, memory: { value: 128 } },
						measuredContainers: ['main']
					}
				]
			},
			podMetricsStatus: { status: 'ok', count: 2 },
			certificates: [],
			certificatesStatus: { status: 'ok', count: 0, scopeNote: 'namespace: apps' }
		});

		const rowPartialCpu = overview.topPodConsumers.find((c) => c.name === 'api-partial-cpu')!;
		expect(rowPartialCpu.partial).toBe(true);
		expect(rowPartialCpu.cpuText).toBe('— (неполн.)');
		expect(rowPartialCpu.memoryText).toBe('192 MiB');
		expect(rowPartialCpu.memoryMiB).toBe(192);

		const rowMissingCtr = overview.topPodConsumers.find((c) => c.name === 'api-missing-ctr')!;
		expect(rowMissingCtr.partial).toBe(true);
		expect(rowMissingCtr.cpuText).toBe('— (неполн.)');
		expect(rowMissingCtr.memoryText).toBe('— (неполн.)');
		expect(rowMissingCtr.cpuCores).toBe(-1);
		expect(rowMissingCtr.memoryMiB).toBe(-1);
	});
});
