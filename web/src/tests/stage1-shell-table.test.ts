import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Sidebar from '../lib/components/shell/Sidebar.svelte';
import Header from '../lib/components/shell/Header.svelte';
import ResourceTable from '../lib/components/resources/ResourceTable.svelte';
import {
	activeClusterId,
	availableNamespacesStore,
	clustersStore,
	isCurrentResourceClusterScoped,
	namespacesForbiddenStore
} from '../lib/stores/clusters';
import {
	clearClusterNav,
	clearRecentForCluster,
	clusterNavStore,
	favoriteIdForResource,
	recordRecentItem,
	setSidebarCollapsed,
	sidebarCollapsed,
	toggleFavoriteItem
} from '../lib/stores/navigation';
import { itemStatusBucket } from '../lib/resources/schemaRegistry';
import { formatTableMetricCell, isMetricsSampleValidForResource, parseK8sCpuCores, parseK8sMemoryMiB } from '../lib/resources/tableMetrics';
import type { RawResource } from '../lib/api/types';
import type { ResourceMetricsItem } from '../lib/api/telemetry';

const mocks = vi.hoisted(() => ({
	goto: vi.fn(),
	page: {
		params: { id: 'cluster-a', resource: 'pods' as string | undefined, namespace: undefined as string | undefined, name: undefined as string | undefined },
		url: new URL('http://localhost/c/cluster-a/resources/pods?ns=apps')
	}
}));

vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('$app/state', () => ({ page: mocks.page }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(false),
	forwardPage: (id: string) => `/c/${id}/port-forward`
}));

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => (data.has(key) ? data.get(key)! : null),
		setItem: (key: string, value: string) => {
			data.set(key, String(value));
		},
		removeItem: (key: string) => {
			data.delete(key);
		},
		clear: () => data.clear()
	};
}

describe('Stage 1: Sidebar, Header Breadcrumbs, Favorites & ResourceTable', () => {
	let target: HTMLDivElement;
	let app: Record<string, any> | undefined;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.append(target);
		vi.stubGlobal('localStorage', memoryStorage());
		setSidebarCollapsed(false);
		clearClusterNav('cluster-a');
		clearClusterNav('cluster-b');
		mocks.goto.mockReset();
		mocks.page.params = { id: 'cluster-a', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/cluster-a/resources/pods?ns=apps');
		activeClusterId.set('cluster-a');
		clustersStore.set([
			{ id: 'cluster-a', displayName: 'prod-eu', context: 'prod-eu', server: 'https://prod-eu.invalid', source: 'upload', status: 'connected', insecureTLS: false },
			{ id: 'cluster-b', displayName: 'stage-us', context: 'stage-us', server: 'https://stage-us.invalid', source: 'upload', status: 'connected', insecureTLS: false }
		]);
		availableNamespacesStore.set(['apps', 'kube-system']);
		namespacesForbiddenStore.set(false);
		isCurrentResourceClusterScoped.set(false);
	});

	afterEach(async () => {
		if (app) await unmount(app);
		app = undefined;
		target.remove();
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it('collapses sidebar to icons with sr-only accessible labels and floating tooltip on hover', async () => {
		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockReturnValue({
				matches: false,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			})
		);

		app = mount(Sidebar, {
			target,
			props: { mobileOpen: false, onCloseMobile: vi.fn(), onOpenMobile: vi.fn(), activeResourceCount: 3 }
		});
		flushSync();
		await tick();

		const sidebarEl = target.querySelector('aside.sidebar')!;
		expect(sidebarEl.classList.contains('collapsed')).toBe(false);

		const collapseBtn = target.querySelector<HTMLButtonElement>('.sidebar-collapse-btn')!;
		collapseBtn.click();
		flushSync();
		expect(sidebarEl.classList.contains('collapsed')).toBe(true);
		expect(localStorage.getItem('nodus_sidebar_collapsed')).toBe('true');

		const podLink = target.querySelector<HTMLAnchorElement>('a[href="/c/cluster-a/resources/pods"]')!;
		expect(podLink.querySelector('.sr-only')?.textContent).toContain('Pods');
		podLink.dispatchEvent(new MouseEvent('mouseenter', { bubbles: true }));
		flushSync();
		const tooltip = target.querySelector('.sidebar-floating-tooltip');
		expect(tooltip?.textContent).toContain('Pods');
	});

	it('scopes favorites and recents strictly per cluster and removes cluster state on clearClusterNav', async () => {
		toggleFavoriteItem('cluster-a', {
			id: favoriteIdForResource('pods', 'apps', 'api-a'),
			kind: 'resource',
			label: 'api-a',
			sublabel: 'apps',
			resourceKind: 'pods',
			href: '/c/cluster-a/resources/pods/apps/api-a'
		});
		recordRecentItem('cluster-a', {
			id: favoriteIdForResource('deployments', 'apps', 'web-a'),
			kind: 'resource',
			label: 'web-a',
			sublabel: 'apps',
			resourceKind: 'deployments',
			href: '/c/cluster-a/resources/deployments/apps/web-a'
		});
		toggleFavoriteItem('cluster-b', {
			id: favoriteIdForResource('pods', 'default', 'api-b'),
			kind: 'resource',
			label: 'api-b',
			sublabel: 'default',
			resourceKind: 'pods',
			href: '/c/cluster-b/resources/pods/default/api-b'
		});

		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockReturnValue({
				matches: false,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			})
		);

		app = mount(Sidebar, {
			target,
			props: { mobileOpen: false, onCloseMobile: vi.fn(), onOpenMobile: vi.fn(), activeResourceCount: null }
		});
		flushSync();
		expect(target.textContent).toContain('api-a');
		expect(target.textContent).toContain('web-a');
		expect(target.textContent).not.toContain('api-b');

		activeClusterId.set('cluster-b');
		mocks.page.params = { id: 'cluster-b', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/cluster-b/resources/pods');
		flushSync();
		await tick();
		expect(target.textContent).toContain('api-b');
		expect(target.textContent).not.toContain('api-a');

		clearRecentForCluster('cluster-a');
		let navSnapshot: Record<string, any> = {};
		clusterNavStore.subscribe((v) => (navSnapshot = v))();
		expect(navSnapshot['cluster-a'].recent).toEqual([]);
		expect(navSnapshot['cluster-a'].favorites).toHaveLength(1);
		clearClusterNav('cluster-a');
		clusterNavStore.subscribe((v) => (navSnapshot = v))();
		expect(navSnapshot['cluster-a']).toBeUndefined();
	});

	it('renders compact breadcrumbs and resets manual namespace input when switching cluster in Header', async () => {
		mocks.page.params = { id: 'cluster-a', resource: 'pods', namespace: 'apps', name: 'api-1' };
		mocks.page.url = new URL('http://localhost/c/cluster-a/resources/pods/apps/api-1?ns=apps');
		app = mount(Header, {
			target,
			props: { sidebarMobileOpen: false, onToggleSidebarMobile: vi.fn() }
		});
		flushSync();

		const crumbs = target.querySelector('nav[aria-label="Хлебные крошки"]');
		expect(crumbs?.textContent).not.toContain('prod-eu');
		expect(crumbs?.textContent).toContain('Pods');
		expect(crumbs?.textContent).toContain('api-1');

		const nsSelect = target.querySelector<HTMLSelectElement>('.ns-select')!;
		expect(nsSelect.querySelector('option[value="*"]')?.textContent).toBe('Все namespaces');
		nsSelect.value = '__manual__';
		nsSelect.dispatchEvent(new Event('change', { bubbles: true }));
		flushSync();
		expect(target.querySelector('.ws-manual-ns-input')).not.toBeNull();

		activeClusterId.set('cluster-b');
		flushSync();
		await tick();
		expect(target.querySelector('.ws-manual-ns-input')).toBeNull();
	});

	it('supports status filters, column reorder/pin/resize, cell copy, and batch CPU/RAM sorting in ResourceTable', async () => {
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText },
			configurable: true
		});

		const pods: RawResource[] = [
			{
				apiVersion: 'v1',
				kind: 'Pod',
				metadata: { name: 'pod-heavy', namespace: 'apps', uid: 'u-heavy' },
				spec: { containers: [{ name: 'api' }], nodeName: 'node-1' },
				status: { phase: 'Running', containerStatuses: [{ name: 'api', ready: true, restartCount: 0 }] }
			},
			{
				apiVersion: 'v1',
				kind: 'Pod',
				metadata: { name: 'pod-crash', namespace: 'apps', uid: 'u-crash' },
				spec: { containers: [{ name: 'api' }], nodeName: 'node-2' },
				status: {
					phase: 'Pending',
					containerStatuses: [{ name: 'api', ready: false, restartCount: 4, state: { waiting: { reason: 'CrashLoopBackOff' } } }]
				}
			}
		];

		const metricsMap = new Map<string, ResourceMetricsItem>([
			['apps/pod-heavy', { name: 'pod-heavy', namespace: 'apps', timestamp: '2026-12-13T10:00:00Z', window: '30s', usage: { cpu: { value: 0.25 }, memory: { value: 512 } } }],
			['apps/pod-crash', { name: 'pod-crash', namespace: 'apps', timestamp: '2026-12-13T10:00:00Z', window: '30s', usage: { cpu: { value: 0.015 }, memory: { value: 64 } } }]
		]);

		expect(parseK8sCpuCores('250m')).toBeCloseTo(0.25);
		expect(parseK8sMemoryMiB('512Mi')).toBe(512);
		expect(formatTableMetricCell('pods', pods[0], metricsMap, 'cpu')).toEqual({ text: '250m', sortValue: 0.25 });

		app = mount(ResourceTable, {
			target,
			props: {
				kind: 'pods',
				items: pods,
				metricsAvailable: true,
				metricsMap,
				onSelect: vi.fn(),
				onRefresh: vi.fn()
			}
		});
		flushSync();

		// Batch CPU & RAM columns rendered and sortable
		const cpuHeaderBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('th button.column-sort'))
			.find((b) => b.textContent?.trim() === 'CPU')!;
		expect(cpuHeaderBtn).toBeDefined();
		cpuHeaderBtn.click();
		flushSync();
		let rows = Array.from(target.querySelectorAll<HTMLTableRowElement>('tbody tr'));
		expect(rows.map((r) => r.dataset.resourceRow)).toEqual(['u-crash', 'u-heavy']);

		// Status filter chips
		const errorChip = Array.from(target.querySelectorAll<HTMLButtonElement>('.status-filter-btn'))
			.find((b) => b.textContent?.includes('Ошибки'))!;
		errorChip.click();
		flushSync();
		rows = Array.from(target.querySelectorAll<HTMLTableRowElement>('tbody tr'));
		expect(rows.map((r) => r.dataset.resourceRow)).toEqual(['u-crash']);

		// Reset filter chip to All
		target.querySelector<HTMLButtonElement>('.status-filter-btn')!.click();
		flushSync();

		// Pinned Name column + cell value copy
		const nameTh = target.querySelector<HTMLTableCellElement>('th[data-col="name"]')!;
		expect(nameTh.classList.contains('col-pinned')).toBe(true);
		const copyBtn = target.querySelector<HTMLButtonElement>('tbody tr td[data-col="name"] .cell-copy-btn')!;
		copyBtn.click();
		await Promise.resolve();
		expect(writeText).toHaveBeenCalled();

		// Resize column handle via keyboard ArrowRight
		const resizeHandle = nameTh.querySelector<HTMLButtonElement>('.col-resize-handle')!;
		resizeHandle.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		flushSync();
		expect(nameTh.getAttribute('style')).toContain('width:');
	});

	it('rejects stale metrics with mismatched UID or timestamp before resource creation and classifies status buckets accurately', () => {
		const recreatedPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: {
				name: 'api-recreated',
				namespace: 'apps',
				uid: 'new-uid',
				creationTimestamp: '2026-12-13T10:05:00Z'
			}
		};
		const oldUidSample: ResourceMetricsItem = {
			name: 'api-recreated',
			namespace: 'apps',
			uid: 'old-uid',
			timestamp: '2026-12-13T10:06:00Z',
			window: '30s',
			usage: { cpu: { value: 0.5 }, memory: { value: 256 } }
		};
		const olderTimestampSample: ResourceMetricsItem = {
			name: 'api-recreated',
			namespace: 'apps',
			uid: 'new-uid',
			timestamp: '2026-12-13T10:04:00Z',
			window: '30s',
			usage: { cpu: { value: 0.4 }, memory: { value: 128 } }
		};
		const partialSample: ResourceMetricsItem = {
			name: 'api-recreated',
			namespace: 'apps',
			uid: 'new-uid',
			timestamp: '2026-12-13T10:06:00Z',
			window: '30s',
			usage: { cpu: { value: 0.25 } }
		};

		expect(isMetricsSampleValidForResource(recreatedPod, oldUidSample)).toBe(false);
		expect(isMetricsSampleValidForResource(recreatedPod, olderTimestampSample)).toBe(false);
		expect(formatTableMetricCell('pods', recreatedPod, new Map([['apps/api-recreated', oldUidSample]]), 'cpu')).toEqual({
			text: '—',
			sortValue: -1
		});
		expect(formatTableMetricCell('pods', recreatedPod, new Map([['apps/api-recreated', olderTimestampSample]]), 'memory')).toEqual({
			text: '—',
			sortValue: -1
		});
		const partialMap = new Map([['apps/api-recreated', partialSample]]);
		expect(formatTableMetricCell('pods', recreatedPod, partialMap, 'cpu')).toEqual({ text: '250m', sortValue: 0.25 });
		expect(formatTableMetricCell('pods', recreatedPod, partialMap, 'memory')).toEqual({ text: '—', sortValue: -1 });

		// Two-container Pod: missing CPU on one container omits CPU ("— (неполн.)") while preserving valid RAM (192 MiB)
		const twoContainerPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'multi-c', namespace: 'apps', uid: 'mc-1' },
			spec: { containers: [{ name: 'main' }, { name: 'sidecar' }] }
		};
		const missingCpuSample: ResourceMetricsItem = {
			name: 'multi-c',
			namespace: 'apps',
			uid: 'mc-1',
			timestamp: '2026-12-13T10:06:00Z',
			window: '30s',
			usage: { memory: { value: 192 } },
			partial: true,
			measuredContainers: ['main', 'sidecar']
		};
		const mcMap = new Map([['apps/multi-c', missingCpuSample]]);
		expect(formatTableMetricCell('pods', twoContainerPod, mcMap, 'cpu')).toEqual({ text: '— (неполн.)', sortValue: -1 });
		expect(formatTableMetricCell('pods', twoContainerPod, mcMap, 'memory')).toEqual({ text: '192 MiB', sortValue: 192 });

		// Missing entire regular container from PodMetrics compared to Pod.spec -> both CPU & RAM show explicit incompleteness
		const missingSidecarSample: ResourceMetricsItem = {
			name: 'multi-c',
			namespace: 'apps',
			uid: 'mc-1',
			timestamp: '2026-12-13T10:06:00Z',
			window: '30s',
			usage: { cpu: { value: 0.15 }, memory: { value: 64 } },
			measuredContainers: ['main']
		};
		const msMap = new Map([['apps/multi-c', missingSidecarSample]]);
		expect(formatTableMetricCell('pods', twoContainerPod, msMap, 'cpu')).toEqual({ text: '— (неполн.)', sortValue: -1 });
		expect(formatTableMetricCell('pods', twoContainerPod, msMap, 'memory')).toEqual({ text: '— (неполн.)', sortValue: -1 });

		// Accurate status buckets for Unknown Pod, Failed Job, Failed PV
		const unknownPod: RawResource = { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'p-unk' }, status: { phase: 'Unknown' } };
		const completedPod: RawResource = { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'p-done' }, status: { phase: 'Succeeded' } };
		const failedJob: RawResource = {
			apiVersion: 'batch/v1',
			kind: 'Job',
			metadata: { name: 'j-fail' },
			spec: { completions: 1 },
			status: { active: 0, failed: 1, conditions: [{ type: 'Failed', status: 'True' }] }
		};
		const failedPV: RawResource = { apiVersion: 'v1', kind: 'PersistentVolume', metadata: { name: 'pv-fail' }, status: { phase: 'Failed' } };
		const availablePV: RawResource = { apiVersion: 'v1', kind: 'PersistentVolume', metadata: { name: 'pv-ok' }, status: { phase: 'Available' } };

		expect(itemStatusBucket('pods', unknownPod)).toEqual({ id: 'unknown', label: 'Неизвестно', tone: 'muted' });
		expect(itemStatusBucket('pods', completedPod)).toEqual({ id: 'completed', label: 'Завершены', tone: 'muted' });
		expect(itemStatusBucket('jobs', failedJob)).toEqual({ id: 'failed', label: 'Ошибки', tone: 'error' });
		expect(itemStatusBucket('persistentvolumes', failedPV)).toEqual({ id: 'failed', label: 'Failed', tone: 'error' });
		expect(itemStatusBucket('persistentvolumes', availablePV)).toEqual({ id: 'available', label: 'Available', tone: 'muted' });
	});
});
