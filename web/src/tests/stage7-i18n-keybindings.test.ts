import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';
import SettingsPage from '../routes/settings/+page.svelte';
import OverviewPage from '../routes/c/[id]/+page.svelte';
import ClustersPage from '../routes/clusters/+page.svelte';
import Sidebar from '../lib/components/shell/Sidebar.svelte';
import Header from '../lib/components/shell/Header.svelte';
import ResourceTabsBar from '../lib/components/shell/ResourceTabsBar.svelte';
import ResourceTable from '../lib/components/resources/ResourceTable.svelte';
import CommandPalette from '../lib/components/shell/CommandPalette.svelte';
import YamlTab from '../lib/components/inspector/YamlTab.svelte';
import OverviewTab from '../lib/components/inspector/OverviewTab.svelte';
import EventsTab from '../lib/components/inspector/EventsTab.svelte';
import PodLogsPanel from '../lib/components/inspector/PodLogsPanel.svelte';
import DeploymentRolloutTab from '../lib/components/inspector/DeploymentRolloutTab.svelte';
import DeploymentRelations from '../lib/components/inspector/DeploymentRelations.svelte';
import NetworkRelations from '../lib/components/inspector/NetworkRelations.svelte';
import ResourceMetrics from '../lib/components/inspector/ResourceMetrics.svelte';
import SecretViewer from '../lib/components/inspector/SecretViewer.svelte';
import GenericResourceInspector from '../lib/components/inspector/GenericResourceInspector.svelte';
import BottomPanel from '../lib/components/shell/BottomPanel.svelte';
import ErrorState from '../lib/components/common/ErrorState.svelte';
import NamespaceFilter from '../lib/components/resources/NamespaceFilter.svelte';
import APICatalog from '../lib/components/resources/APICatalog.svelte';
import CertificateCalendar from '../lib/components/resources/CertificateCalendar.svelte';
import PortForwardTarget from '../lib/components/resources/PortForwardTarget.svelte';
import PortForwardSessions from '../lib/components/resources/PortForwardSessions.svelte';
import ResourceActionDialog from '../lib/components/resources/ResourceActionDialog.svelte';
import AddClusterPage from '../routes/clusters/add/+page.svelte';
import ConnectionPage from '../routes/clusters/[id]/connection/+page.svelte';
import TopologyPage from '../routes/c/[id]/topology/+page.svelte';
import ResourceLayout from '../routes/c/[id]/resources/[resource]/+layout.svelte';
import * as discoveryApi from '../lib/api/discovery';
import * as pfApi from '../lib/api/portForward';
import { api } from '../lib/api/client';
import * as certApi from '../lib/api/certificates';
import * as telemetryApi from '../lib/api/telemetry';
import type { RawResource } from '../lib/api/types';
import { activeClusterId, clustersStore } from '../lib/stores/clusters';
import { sidebarCollapsed, setSidebarCollapsed } from '../lib/stores/navigation';
import { openPreviewResourceTab, activeClusterResourceTabs, resetResourceTabsForTests } from '../lib/stores/resourceTabs';
import { openBottomEventsTab, clearClusterBottomDock } from '../lib/stores/bottomDock';
import { localeStore, setLocale, resetLocaleForTests } from '../lib/i18n';
import {
	keybindingsStore,
	resetAllKeybindings,
	setKeybinding,
	DEFAULT_KEYBINDINGS,
	formatShortcut
} from '../lib/stores/keybindings';

const mocks = vi.hoisted(() => ({
	goto: vi.fn().mockResolvedValue(undefined),
	subscribeResources: vi.fn(() => 'res-sub-1'),
	subscribeAPIResources: vi.fn(() => 'api-sub-1'),
	subscribeLogs: vi.fn(() => 'log-sub-1'),
	unsubscribe: vi.fn(),
	updateResourceVersion: vi.fn(),
	getActiveSubscriptionCount: vi.fn(() => 0),
	addStatusListener: vi.fn(),
	removeStatusListener: vi.fn(),
	page: {
		params: {
			id: 'c1',
			resource: 'pods' as string | undefined,
			namespace: undefined as string | undefined,
			name: undefined as string | undefined
		},
		url: new URL('http://localhost/c/c1'),
		state: {} as Record<string, any>
	}
}));

vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('$app/state', () => ({ page: mocks.page }));
vi.mock('../lib/api/websocket', () => ({ getSharedWebSocket: () => mocks }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(true),
	listForwardCandidates: vi.fn().mockResolvedValue([]),
	listForwardSessions: vi.fn().mockResolvedValue([]),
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

function makePodWithStatus(name: string, phase: string, ready: boolean, waitingReason?: string): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: { name, namespace: 'default', uid: `uid-${name}`, creationTimestamp: '2026-12-13T00:00:00Z' },
		spec: { containers: [{ name: 'c', image: 'busybox' }] },
		status: {
			phase,
			containerStatuses: [
				{
					name: 'c',
					ready,
					restartCount: 0,
					state: waitingReason ? { waiting: { reason: waitingReason } } : ready ? { running: {} } : { terminated: { reason: 'Completed', exitCode: 0 } }
				}
			]
		}
	};
}

describe('Stage 7 Batch 2: Offline RU/EN i18n, Russian Plurals & Customizable Keybindings', () => {
	let container: HTMLDivElement;
	let mounted: Record<string, any>[] = [];
	let storage: ReturnType<typeof memoryStorage>;

	beforeEach(() => {
		container = document.createElement('div');
		document.body.append(container);
		storage = memoryStorage();
		vi.stubGlobal('localStorage', storage);
		vi.stubGlobal('navigator', { platform: 'Linux x86_64', userAgentData: { platform: 'Linux' } });
		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockImplementation((q: string) => ({
				matches: q.includes('min-width: 961px'),
				media: q,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			}))
		);
		resetLocaleForTests();
		resetAllKeybindings();
		setSidebarCollapsed(false);
		resetResourceTabsForTests();
		mocks.goto.mockClear();
		mocks.page.params = { id: 'c1', resource: 'pods', namespace: undefined, name: undefined };
		mocks.page.url = new URL('http://localhost/c/c1');
		clustersStore.set([
			{ id: 'c1', displayName: 'prod', context: 'prod', server: 'https://prod.invalid', source: 'upload', status: 'connected', insecureTLS: false }
		]);
		activeClusterId.set('c1');
	});

	afterEach(async () => {
		for (const app of mounted.splice(0)) {
			await unmount(app);
		}
		resetLocaleForTests();
		resetAllKeybindings();
		container.remove();
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it('fixes Russian pod summary plurals on Cluster Overview and switches RU/EN locally offline without touching Kubernetes data', async () => {
		const pods: RawResource[] = [
			...Array.from({ length: 6 }, (_, i) => makePodWithStatus(`run-${i}`, 'Running', true)),
			...Array.from({ length: 6 }, (_, i) => makePodWithStatus(`err-${i}`, 'Pending', false, 'CrashLoopBackOff')),
			makePodWithStatus('job-done', 'Succeeded', false),
			...Array.from({ length: 4 }, (_, i) => makePodWithStatus(`warn-${i}`, 'Pending', false, 'ContainerCreating'))
		];
		const nodes: RawResource[] = [
			{ apiVersion: 'v1', kind: 'Node', metadata: { name: 'n1', uid: 'n1' }, status: { conditions: [{ type: 'Ready', status: 'True' }] } }
		];

		vi.spyOn(api, 'getAllResources').mockImplementation(async (_cid, kind) => {
			if (kind === 'pods') return { items: pods, resourceVersion: '1' };
			if (kind === 'nodes') return { items: nodes, resourceVersion: '1' };
			return { items: [], resourceVersion: '1' };
		});
		vi.spyOn(api, 'getClusters').mockResolvedValue([
			{ id: 'c1', displayName: 'prod', context: 'prod', server: 'https://prod.invalid', source: 'upload', status: 'connected', insecureTLS: false }
		]);
		vi.spyOn(telemetryApi, 'getNodesMetrics').mockResolvedValue({ available: true, items: [] });
		vi.spyOn(telemetryApi, 'getPodsMetrics').mockResolvedValue({ available: true, items: [] });
		vi.spyOn(certApi, 'getCertificateCalendar').mockResolvedValue({ certificates: [], partial: false } as any);

		mounted.push(mount(OverviewPage, { target: container }));
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		// Exact fix: 17 is cleanly separated from grammatically valid pod breakdown
		const statCards = Array.from(container.querySelectorAll('.overview-stat'));
		const podCard = statCards.find((el) => el.querySelector('.overview-stat-label')?.textContent?.trim() === 'Pods')!;
		expect(podCard.querySelector('.overview-stat-val')?.textContent?.trim()).toBe('17');
		expect(podCard.querySelector('.overview-stat-sub')?.textContent?.trim()).toBe(
			'6 работают, 6 ошибок, 4 не готовы, 1 завершён'
		);
		const textRu = container.textContent || '';
		expect(textRu).not.toContain('6 ошибки');
		expect(textRu).not.toContain('1 завершены');

		// Now switch locale in Settings offline and verify Settings + Overview + Sidebar + Header + Table + YamlTab flip to EN
		for (const app of mounted.splice(0)) await unmount(app);
		mounted.push(mount(SettingsPage, { target: container }));
		flushSync();

		const enRadio = container.querySelector<HTMLInputElement>('input[name="locale"][value="en"]')!;
		enRadio.click();
		enRadio.dispatchEvent(new Event('change', { bubbles: true }));
		flushSync();

		expect(get(localeStore)).toBe('en');
		expect(storage.getItem('nodus_locale_v1')).toBe('en');
		expect(document.documentElement.lang).toBe('en');
		expect(container.querySelector('h1')?.textContent).toBe('Settings');
		expect(container.textContent).toContain('Keyboard Shortcuts');

		for (const app of mounted.splice(0)) await unmount(app);
		mounted.push(mount(Sidebar, { target: container }));
		mounted.push(mount(Header, { target: container }));
		mounted.push(
			mount(ResourceTable, {
				target: container,
				props: { kind: 'pods', items: [pods[0], pods[6]], onSelect: vi.fn() }
			})
		);
		mounted.push(
			mount(YamlTab, {
				target: container,
				props: {
					clusterId: 'c1',
					kind: 'pods',
					namespace: 'default',
					name: 'run-0',
					loader: async () => 'apiVersion: v1\nkind: Pod\nmetadata:\n  name: run-0\n  note: Предотвращение правки данных'
				}
			})
		);
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();

		expect(container.textContent).toContain('Workloads');
		expect(container.textContent).toContain('Settings');
		expect(container.textContent).toContain('Refresh');
		expect(container.textContent).toContain('Name');
		// Kubernetes data, Pod names, statuses & YAML manifest stay untouched!
		expect(container.textContent).toContain('CrashLoopBackOff');
		expect(container.querySelector('.yaml-pre')?.textContent).toContain('Предотвращение правки данных');

		// Verify Cluster Overview and Connections screen in EN
		for (const app of mounted.splice(0)) await unmount(app);
		mounted.push(mount(OverviewPage, { target: container }));
		mounted.push(mount(ClustersPage, { target: container }));
		flushSync();
		await new Promise((r) => setTimeout(r, 30));
		flushSync();
		expect(container.textContent).toContain('Cluster Overview');
		expect(container.textContent).toContain('6 running, 6 errors, 4 not ready, 1 completed');
		expect(container.textContent).toContain('Connections');
		expect(container.textContent).toContain('Connected');
	});

	it('customizes keybindings in Settings with conflict/reserved validation, live hints, RU layout matching, input guards, and reset', async () => {
		const fakeTarget = document.createElement('div');
		container.appendChild(fakeTarget);

		mounted.push(mount(SettingsPage, { target: container }));
		mounted.push(mount(Sidebar, { target: container }));
		mounted.push(mount(CommandPalette, { target: container }));
		openPreviewResourceTab('c1', { resourceKind: 'pods', namespace: 'default', name: 'pod-1' });
		mounted.push(mount(ResourceTabsBar, { target: container }));
		mounted.push(
			mount(YamlTab, {
				target: container,
				props: {
					clusterId: 'c1',
					kind: 'pods',
					namespace: 'default',
					name: 'pod-1',
					loader: async () => 'kind: Pod\nmetadata:\n  name: pod-1'
				}
			})
		);
		flushSync();
		await tick();

		// Default hints render cleanly for Linux (Ctrl+K, Ctrl+B)
		expect(container.querySelector('.kbd')?.textContent?.trim()).toBe('Ctrl+K');
		expect(container.querySelector('.sidebar-collapse-btn')?.getAttribute('title')).toContain('Ctrl+B');

		// 1. Conflict detection: try binding Ctrl+K (commandPalette) onto toggleSidebar -> blocked cleanly
		container.querySelector<HTMLButtonElement>('[data-testid="edit-shortcut-toggleSidebar"]')!.click();
		flushSync();
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', ctrlKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(container.querySelector('[data-testid="keybinding-error"]')?.textContent).toContain('Конфликт');
		expect(get(keybindingsStore).toggleSidebar).toEqual(DEFAULT_KEYBINDINGS.toggleSidebar);

		// 2. Reject browser-reserved shortcut Ctrl+W
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'w', code: 'KeyW', ctrlKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(container.querySelector('[data-testid="keybinding-error"]')?.textContent).toContain('зарезервировано');

		// 3. Assign valid Alt+Shift+S to toggleSidebar
		window.dispatchEvent(
			new KeyboardEvent('keydown', {
				key: 'ы',
				code: 'KeyS',
				altKey: true,
				shiftKey: true,
				bubbles: true,
				cancelable: true
			})
		);
		flushSync();
		expect(container.querySelector('[data-testid="keybinding-error"]')).toBeNull();
		expect(get(keybindingsStore).toggleSidebar).toEqual({ code: 'KeyS', mod: false, alt: true, shift: true });
		expect(container.querySelector('.sidebar-collapse-btn')?.getAttribute('title')).toContain('Alt+Shift+S');

		// 4. Rebind yamlSearch to Alt+F -> YamlTab button hint updates and opens via Russian physical KeyF
		container.querySelector<HTMLButtonElement>('[data-testid="edit-shortcut-yamlSearch"]')!.click();
		flushSync();
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'а', code: 'KeyF', altKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(container.querySelector('[data-testid="yaml-search-toggle"]')?.getAttribute('title')).toContain('Alt+F');

		// Input guard: while typing inside Sidebar search input, toggleSidebar MUST NOT trigger
		const sidebarSearch = container.querySelector<HTMLInputElement>('.sidebar-search input')!;
		sidebarSearch.focus();
		sidebarSearch.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'ы', code: 'KeyS', altKey: true, shiftKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(get(sidebarCollapsed)).toBe(false);

		// Outside inputs (Russian layout KeyS with Alt+Shift) toggles Sidebar!
		(document.activeElement as HTMLElement | null)?.blur?.();
		document.body.focus();
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'ы', code: 'KeyS', altKey: true, shiftKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(get(sidebarCollapsed)).toBe(true);

		// Alt+F triggers YAML search with Russian KeyF
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'а', code: 'KeyF', altKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		await tick();
		expect(container.querySelector('#yaml-search-input')).not.toBeNull();

		// Close YAML search so it doesn't swallow Esc, and verify pin shortcut triggers cleanly on active tab
		container.querySelector<HTMLButtonElement>('.yaml-search-close')!.click();
		flushSync();
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'з', code: 'KeyP', altKey: true, shiftKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(get(activeClusterResourceTabs).tabs[0].pinned).toBe(true);

		// Reset all keybindings restores defaults cleanly
		container.querySelector<HTMLButtonElement>('[data-testid="reset-all-keybindings"]')!.click();
		flushSync();
		expect(get(keybindingsStore)).toEqual(DEFAULT_KEYBINDINGS);
		expect(formatShortcut(DEFAULT_KEYBINDINGS.commandPalette, true)).toBe('⌘K');
	});

	it('preempts CommandPalette during macOS/Linux capture, restores focus on Esc, checks single-reset conflict, aligns Setting rows, and protects text editing shortcuts', async () => {
		vi.stubGlobal('navigator', { platform: 'MacIntel', userAgentData: { platform: 'macOS' } });
		const indexSpy = vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [], resourceVersion: '1' });

		mounted.push(mount(SettingsPage, { target: container }));
		mounted.push(mount(Sidebar, { target: container }));
		mounted.push(mount(CommandPalette, { target: container }));
		openPreviewResourceTab('c1', { resourceKind: 'pods', namespace: 'default', name: 'pod-1' });
		mounted.push(mount(ResourceTabsBar, { target: container }));
		flushSync();
		await tick();

		// Language, Theme, and Density share uniform `.setting-row > .row-legend + .options` layout,
		// and Theme/Density fieldsets hide raw <legend> via `.sr-only` inside `.settings-fieldset`.
		const rows = Array.from(container.querySelectorAll('.setting-row'));
		expect(rows).toHaveLength(3);
		for (const row of rows) {
			expect(row.querySelector('.row-legend')).not.toBeNull();
			expect(row.querySelector('.options')).not.toBeNull();
		}
		const fieldsets = Array.from(container.querySelectorAll('.settings-fieldset'));
		expect(fieldsets).toHaveLength(2);
		for (const fs of fieldsets) {
			expect(fs.querySelector('legend.sr-only')).not.toBeNull();
			expect(fs.querySelector('.setting-row .row-legend')).not.toBeNull();
		}

		// Record ⌘K onto toggleSidebar -> conflict reported, CommandPalette does NOT open, 0 index requests!
		const editSidebarBtn = container.querySelector<HTMLButtonElement>('[data-testid="edit-shortcut-toggleSidebar"]')!;
		editSidebarBtn.click();
		flushSync();
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', metaKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		await tick();
		expect(container.querySelector('[data-testid="keybinding-error"]')?.textContent).toContain('Конфликт');
		expect(container.querySelector('.cmd-palette-dialog')).toBeNull();
		expect(indexSpy).not.toHaveBeenCalled();

		// Escape cancels capture without triggering CommandPalette and restores focus to the edit button
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', bubbles: true, cancelable: true })
		);
		flushSync();
		await tick();
		expect(document.activeElement).toBe(container.querySelector('[data-testid="edit-shortcut-toggleSidebar"]'));
		expect(container.querySelector('.cmd-palette-dialog')).toBeNull();

		// handleResetOne detects conflict when another action took toggleSidebar's default shortcut (⌘B)
		setKeybinding('toggleSidebar', { code: 'KeyS', mod: false, alt: true, shift: true });
		setKeybinding('commandPalette', { code: 'KeyB', mod: true, alt: false, shift: false });
		flushSync();
		container.querySelector<HTMLButtonElement>('[data-testid="reset-shortcut-toggleSidebar"]')!.click();
		flushSync();
		expect(container.querySelector('[data-testid="keybinding-error"]')?.textContent).toContain('Конфликт');
		expect(get(keybindingsStore).toggleSidebar).toEqual({ code: 'KeyS', mod: false, alt: true, shift: true });

		// Even if Command Palette is rebound to ⌘A, standard select-all inside <input> is NOT hijacked
		resetAllKeybindings();
		setKeybinding('commandPalette', { code: 'KeyA', mod: true, alt: false, shift: false });
		flushSync();
		const sidebarInput = container.querySelector<HTMLInputElement>('.sidebar-search input')!;
		sidebarInput.focus();
		sidebarInput.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'a', code: 'KeyA', metaKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(container.querySelector('.cmd-palette-dialog')).toBeNull();

		// Outside editable inputs, ⌘A opens CommandPalette
		(document.activeElement as HTMLElement | null)?.blur?.();
		document.body.focus();
		window.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'a', code: 'KeyA', metaKey: true, bubbles: true, cancelable: true })
		);
		flushSync();
		expect(container.querySelector('.cmd-palette-dialog')).not.toBeNull();
	});

	it('localizes Inspector tabs, BottomPanel, dialogs, secondary tools, and routes across EN <-> RU offline while leaving K8s object data intact', async () => {
		const pod: RawResource = {
			...makePodWithStatus('api-pod', 'Pending', false, 'CrashLoopBackOff'),
			metadata: {
				name: 'api-pod',
				namespace: 'apps',
				uid: 'pod-uid-1',
				creationTimestamp: '2026-12-13T00:00:00Z'
			}
		};
		const secret: RawResource = {
			apiVersion: 'v1',
			kind: 'Secret',
			metadata: { name: 'app-secret', namespace: 'apps', uid: 'sec-1', resourceVersion: '1' },
			data: { TOKEN: 'c2VjcmV0' }
		} as any;
		const svc: RawResource = {
			apiVersion: 'v1',
			kind: 'Service',
			metadata: { name: 'web-svc', namespace: 'apps', uid: 'svc-1' },
			spec: { type: 'ClusterIP', clusterIP: '10.0.0.1', selector: { app: 'web' }, ports: [{ port: 80, protocol: 'TCP' }] }
		};
		const dep: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web-deploy', namespace: 'apps', uid: 'dep-1', generation: 2, annotations: { 'deployment.kubernetes.io/revision': '2' } },
			spec: { replicas: 2, template: { spec: { containers: [{ name: 'web', image: 'nginx:1' }] } } },
			status: { observedGeneration: 1, replicas: 2, updatedReplicas: 1, readyReplicas: 1, availableReplicas: 1 }
		};
		const ev: RawResource = {
			apiVersion: 'v1',
			kind: 'Event',
			metadata: { name: 'ev-1', namespace: 'apps', uid: 'ev-1', creationTimestamp: '2026-12-13T00:05:00Z' },
			involvedObject: { kind: 'Pod', name: 'api-pod', namespace: 'apps', uid: 'pod-uid-1' },
			type: 'Warning',
			reason: 'BackOff',
			message: 'Back-off restarting failed container'
		} as any;

		vi.spyOn(api, 'getAllResources').mockImplementation(async (_c, k) => {
			if (k === 'events') return { items: [ev], resourceVersion: '1' };
			if (k === 'pods') return { items: [pod], resourceVersion: '1' };
			if (k === 'deployments') return { items: [dep], resourceVersion: '1' };
			if (k === 'services') return { items: [svc], resourceVersion: '1' };
			return { items: [], resourceVersion: '1' };
		});
		vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [], resourceVersion: '1', continue: '' });
		vi.spyOn(api, 'getCluster').mockResolvedValue({
			id: 'c1', displayName: 'prod', context: 'prod-ctx', server: 'https://prod.invalid', source: 'upload', status: 'connected', insecureTLS: false
		});
		vi.spyOn(api, 'getMounts').mockResolvedValue([]);
		vi.spyOn(discoveryApi, 'getDiscovery').mockResolvedValue({ resources: [], partial: false, failures: [], fetchedAt: '2026-12-13T10:00:00Z' });
		vi.spyOn(certApi, 'getCertificateCalendar').mockResolvedValue({ certificates: [], ingressStatus: 'complete' });
		vi.spyOn(telemetryApi, 'getMetrics').mockRejectedValue({ name: 'Error', message: 'missing' });
		vi.spyOn(pfApi, 'listForwardCandidates').mockResolvedValue([]);
		vi.spyOn(pfApi, 'listForwardSessions').mockResolvedValue([]);
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline test')));
		HTMLDialogElement.prototype.showModal = vi.fn();

		setLocale('en');
		openBottomEventsTab('c1', 'pods', pod);

		mounted.push(mount(OverviewTab, { target: container, props: { clusterId: 'c1', resource: pod, kind: 'pods', onOpenEvents: vi.fn(), onOpenLogs: vi.fn() } }));
		mounted.push(mount(EventsTab, { target: container, props: { clusterId: 'c1', kind: 'pods', resource: pod } }));
		mounted.push(mount(PodLogsPanel, { target: container, props: { clusterId: 'c1', pod } }));
		mounted.push(mount(DeploymentRolloutTab, { target: container, props: { clusterId: 'c1', deployment: dep } }));
		mounted.push(mount(DeploymentRelations, { target: container, props: { clusterId: 'c1', deployment: dep } }));
		mounted.push(mount(NetworkRelations, { target: container, props: { clusterId: 'c1', resource: svc, kind: 'services' } }));
		mounted.push(mount(ResourceMetrics, { target: container, props: { clusterId: 'c1', kind: 'pods', resource: pod } }));
		mounted.push(mount(SecretViewer, { target: container, props: { clusterId: 'c1', secret } }));
		mounted.push(
			mount(GenericResourceInspector, {
				target: container,
				props: {
					clusterId: 'c1',
					descriptor: { group: 'custom.io', version: 'v1', resource: 'widgets', kind: 'Widget', namespaced: true, verbs: ['get', 'list'] },
					resources: [],
					resource: { apiVersion: 'custom.io/v1', kind: 'Widget', metadata: { name: 'w-1', namespace: 'apps' } },
					onTabChange: vi.fn(),
					onClose: vi.fn()
				}
			})
		);
		mounted.push(mount(BottomPanel, { target: container }));
		mounted.push(mount(ErrorState, { target: container, props: { type: 'forbidden' } }));
		mounted.push(mount(NamespaceFilter, { target: container, props: { namespaces: ['apps'], selectedNamespace: '*', onSelect: vi.fn() } }));
		mounted.push(mount(APICatalog, { target: container, props: { clusterId: 'c1' } }));
		mounted.push(mount(CertificateCalendar, { target: container, props: { clusterId: 'c1', namespace: 'apps', onNamespaceChange: vi.fn() } }));
		mounted.push(mount(PortForwardTarget, { target: container, props: { clusterId: 'c1', kind: 'services', resource: svc } }));
		mounted.push(mount(PortForwardSessions, { target: container, props: { clusterId: 'c1' } }));
		mounted.push(
			mount(ResourceActionDialog, {
				target: container,
				props: {
					clusterId: 'c1',
					clusterLabel: 'prod',
					resource: 'deployments',
					kind: 'Deployment',
					apiVersion: 'apps/v1',
					action: 'delete',
					target: { namespace: 'apps', name: 'web-deploy', uid: 'dep-1' },
					onClose: vi.fn(),
					onAccepted: vi.fn(),
					onReload: vi.fn()
				}
			})
		);
		mounted.push(mount(AddClusterPage, { target: container }));
		mounted.push(mount(ConnectionPage, { target: container }));
		mounted.push(mount(TopologyPage, { target: container }));
		mocks.page.params = { id: 'c1', resource: 'unknown-crd', namespace: undefined, name: undefined };
		mounted.push(mount(ResourceLayout, { target: container, props: { children: (() => {}) as any } }));

		flushSync();
		await new Promise((r) => setTimeout(r, 40));
		flushSync();

		const enText = container.textContent || '';
		expect(enText).toContain('Pod phase');
		expect(enText).toContain('Containers');
		expect(enText).toContain('Object events');
		expect(enText).toContain('Deployment Rollout (read-only)');
		expect(enText).toContain('Related ReplicaSets and Pods');
		expect(enText).toContain('Pods & endpoints');
		expect(enText).toContain('CPU & Memory');
		expect(enText).toContain('Secret keys');
		expect(enText).toContain('Back to list');
		expect(enText).toContain('403 · Forbidden');
		expect(enText).toContain('All namespaces (*)');
		expect(enText).toContain('API Catalog');
		expect(enText).toContain('TLS Certificates');
		expect(enText).toContain('Port-forward sessions');
		expect(enText).toContain('Forwarding sessions');
		expect(enText).toContain('Import kubeconfig');
		expect(enText).toContain('Kubernetes API connection details');
		expect(enText).toContain('Topology');
		expect(enText).toContain('Unknown resource type');
		// K8s data stays untouched
		expect(enText).toContain('CrashLoopBackOff');
		expect(enText).toContain('Back-off restarting failed container');
		expect(enText).toContain('api-pod');

		// Switch back to RU and verify reactive headings return to Russian
		setLocale('ru');
		flushSync();
		await tick();
		const ruText = container.textContent || '';
		expect(ruText).toContain('Фаза Pod');
		expect(ruText).toContain('События объекта');
		expect(ruText).toContain('Каталог API');
		expect(ruText).toContain('TLS-сертификаты');
		expect(ruText).toContain('Топология связей');
		expect(ruText).toContain('Импорт kubeconfig');
		expect(ruText).toContain('Неизвестный тип ресурса');

		clearClusterBottomDock('c1');
	});
});
