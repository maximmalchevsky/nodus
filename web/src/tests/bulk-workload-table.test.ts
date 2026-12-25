import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import type { RawResource } from '../lib/api/types';

const bulkDialogMock = vi.hoisted(() => ({
	mountedCount: 0,
	lastProps: null as null | {
		clusterId: string;
		resource: 'deployments' | 'statefulsets';
		action: 'scale' | 'restart';
		targets: RawResource[];
		items: RawResource[];
		onClose: (attempted: boolean) => void;
	},
	capturedTargets: [] as RawResource[],
	unmountCount: 0
}));

const navMocks = vi.hoisted(() => ({
	goto: vi.fn().mockResolvedValue(undefined),
	subscribeResources: vi.fn((_cfg: any) => 'wb-sub-1'),
	unsubscribe: vi.fn((_id: string) => {}),
	updateResourceVersion: vi.fn(),
	watchEvent: null as null | ((event: any) => void),
	page: {
		params: {
			id: 'c1',
			resource: 'deployments',
			namespace: undefined as string | undefined,
			name: undefined as string | undefined
		},
		url: new URL('http://localhost/c/c1/resources/deployments'),
		state: {} as Record<string, any>
	}
}));

vi.mock('$app/navigation', () => ({ goto: navMocks.goto }));
vi.mock('$app/state', () => ({ page: navMocks.page }));
vi.mock('../lib/api/websocket', () => ({
	getSharedWebSocket: () => ({
		subscribeResources: (cfg: any) => {
			navMocks.watchEvent = cfg.onEvent;
			return navMocks.subscribeResources(cfg);
		},
		unsubscribe: navMocks.unsubscribe,
		updateResourceVersion: navMocks.updateResourceVersion
	})
}));
vi.mock('../lib/components/resources/BulkWorkloadDialog.svelte', async () => {
	const { onDestroy } = await import('svelte');
	return {
		default: (anchor: Node, props: any) => {
			bulkDialogMock.mountedCount++;
			bulkDialogMock.lastProps = props;
			bulkDialogMock.capturedTargets = props.targets;
			const el = document.createElement('div');
			el.setAttribute('data-mock-bulk-dialog', 'true');
			el.setAttribute('data-action', props.action);
			el.setAttribute('data-resource', props.resource);
			el.setAttribute('data-count', String(props.targets.length));
			anchor.parentNode?.insertBefore(el, anchor);
			onDestroy(() => {
				bulkDialogMock.unmountCount++;
				el.remove();
			});
			return {};
		}
	};
});

import ComponentHarness from './ComponentHarness.svelte';
import ResourceTable from '../lib/components/resources/ResourceTable.svelte';
import ResourceWorkbench from '../lib/components/resources/ResourceWorkbench.svelte';
import { api } from '../lib/api/client';
import * as resourceActions from '../lib/api/resourceActions';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

function makeWorkload(
	kind: 'Deployment' | 'StatefulSet',
	name: string,
	uid: string,
	rv: string,
	extra: Partial<RawResource> = {}
): RawResource {
	const ready = (extra.status as any)?.readyReplicas ?? 2;
	const replicas = (extra.spec as any)?.replicas ?? 2;
	return {
		apiVersion: 'apps/v1',
		kind,
		metadata: {
			name,
			namespace: 'apps',
			uid,
			resourceVersion: rv,
			...(extra.metadata || {})
		},
		spec: {
			replicas,
			...(extra.spec || {})
		},
		status: {
			replicas,
			readyReplicas: ready,
			availableReplicas: ready,
			...(extra.status || {})
		}
	};
}

function makePod(name: string, uid: string, rv: string): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: { name, namespace: 'apps', uid, resourceVersion: rv },
		spec: { containers: [{ name: 'app', image: 'nginx:1' }] },
		status: { phase: 'Running', containerStatuses: [{ name: 'app', ready: true, state: { running: {} } }] }
	};
}

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => (data.has(key) ? data.get(key)! : null),
		setItem: (key: string, value: string) => data.set(key, String(value)),
		removeItem: (key: string) => data.delete(key),
		clear: () => data.clear()
	};
}

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	flushSync();
	await tick();
}

function findButton(root: ParentNode, label: string): HTMLButtonElement | undefined {
	return Array.from(root.querySelectorAll('button')).find((b) =>
		b.textContent?.trim().includes(label)
	);
}

describe('Bulk workload selection in ResourceTable and ResourceWorkbench', () => {
	let container: HTMLDivElement;
	let app: Record<string, any> | undefined;

	beforeEach(() => {
		container = document.createElement('div');
		document.body.append(container);
		setLocale('en');
		vi.stubGlobal('localStorage', memoryStorage());
		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockImplementation((q: string) => ({
				matches: q.includes('min-width: 961px'),
				media: q,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			}))
		);
		bulkDialogMock.mountedCount = 0;
		bulkDialogMock.unmountCount = 0;
		bulkDialogMock.lastProps = null;
		bulkDialogMock.capturedTargets = [];
		navMocks.goto.mockClear();
		navMocks.watchEvent = null;
		navMocks.page.params = { id: 'c1', resource: 'deployments', namespace: undefined, name: undefined };
		navMocks.page.url = new URL('http://localhost/c/c1/resources/deployments');
	});

	afterEach(async () => {
		if (app) await unmount(app);
		app = undefined;
		container.remove();
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('gates bulk toggle by capability, kind, and absence of presentation mode without interfering with Pod logs', async () => {
		const deployments = [makeWorkload('Deployment', 'alpha', 'u-1', '10')];
		const onSelect = vi.fn();
		const onBulkAction = vi.fn();

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceTable,
				initial: {
					items: deployments,
					kind: 'deployments',
					scope: 'c1:deployments:*',
					bulkActionsEnabled: false,
					onSelect,
					onBulkAction
				}
			}
		});
		await settle();
		expect(findButton(container, 'Bulk actions')).toBeUndefined();

		// Presentation mode must never show bulk toggle even when enabled.
		app.update({
			bulkActionsEnabled: true,
			presentation: {
				displayName: 'Custom',
				scope: 'Namespaced',
				columns: [{ id: 'name', header: 'Name', accessor: (i: RawResource) => i.metadata.name }],
				getSummary: () => ({ text: '1' })
			}
		});
		await settle();
		expect(findButton(container, 'Bulk actions')).toBeUndefined();

		// Pods keep Multi-Pod logs and never show bulk workload toggle.
		app.update({
			presentation: undefined,
			kind: 'pods',
			podLogClusterId: 'c1',
			items: [makePod('p-1', 'pu-1', '10')],
			bulkActionsEnabled: true
		});
		await settle();
		expect(findButton(container, 'Multi-Pod logs')).toBeTruthy();
		expect(findButton(container, 'Bulk actions')).toBeUndefined();

		// StatefulSets show Bulk actions when enabled.
		app.update({
			kind: 'statefulsets',
			podLogClusterId: undefined,
			items: [makeWorkload('StatefulSet', 'db-1', 'su-1', '20')],
			bulkActionsEnabled: true
		});
		await settle();
		expect(findButton(container, 'Bulk actions')).toBeTruthy();
	});

	it('supports accessible eligible-only selection, keyboard nav, displayed order, RU/EN labels, and no delete button', async () => {
		const items: RawResource[] = [
			makeWorkload('Deployment', 'charlie', 'u-c', '13'),
			makeWorkload('Deployment', 'alpha', 'u-a', '11'),
			makeWorkload('Deployment', 'bravo', 'u-b', '12'),
			makeWorkload('Deployment', 'terminating', 'u-t', '14', {
				metadata: {
					name: 'terminating',
					namespace: 'apps',
					uid: 'u-t',
					resourceVersion: '14',
					deletionTimestamp: '2026-12-20T00:00:00Z'
				}
			}),
			makeWorkload('Deployment', 'no-rv', 'u-norv', ''),
			makeWorkload('Deployment', 'no-uid', '', '15'),
			makeWorkload('Deployment', 'cluster-ns', 'u-cl', '16', {
				metadata: { name: 'cluster-ns', namespace: '_cluster', uid: 'u-cl', resourceVersion: '16' }
			}),
			makeWorkload('Deployment', '', 'u-noname', '17')
		];
		const onSelect = vi.fn();
		const onPinSelect = vi.fn();
		const onBulkAction = vi.fn();

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceTable,
				initial: {
					items,
					kind: 'deployments',
					scope: 'c1:deployments:*',
					bulkActionsEnabled: true,
					followSelectionOnArrow: true,
					onSelect,
					onPinSelect,
					onBulkAction
				}
			}
		});
		await settle();

		// Ordinary click before bulk mode calls onSelect.
		const initialRows = container.querySelectorAll<HTMLTableRowElement>('tbody tr[data-resource-row]');
		initialRows[0].click();
		expect(onSelect).toHaveBeenCalledTimes(1);
		onSelect.mockClear();

		findButton(container, 'Bulk actions')!.click();
		await settle();

		expect(findButton(container, 'Delete')).toBeUndefined();
		expect(container.textContent).toContain('Selected 0/10');
		expect(findButton(container, 'Scale')!.disabled).toBe(true);
		expect(findButton(container, 'Restart')!.disabled).toBe(true);

		const checkboxFor = (label: string) =>
			container.querySelector<HTMLInputElement>(`input[type="checkbox"][aria-label="${label}"]`);

		expect(checkboxFor('Select apps/alpha')?.disabled).toBe(false);
		expect(checkboxFor('Select apps/terminating')?.disabled).toBe(true);
		expect(checkboxFor('Select apps/no-rv')?.disabled).toBe(true);
		expect(checkboxFor('Select apps/no-uid')?.disabled).toBe(true);
		expect(checkboxFor('Select _cluster/cluster-ns')?.disabled).toBe(true);
		expect(checkboxFor('Select apps/—')?.disabled).toBe(true);

		// Toggle charlie via row click and alpha via Space key; double-click does not pin.
		const rows = Array.from(container.querySelectorAll<HTMLTableRowElement>('tbody tr[data-resource-row]'));
		const rowByName = (name: string) => rows.find((r) => r.textContent?.includes(name))!;

		rowByName('charlie').click();
		await settle();
		rowByName('charlie').dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
		await settle();
		expect(onSelect).not.toHaveBeenCalled();
		expect(onPinSelect).not.toHaveBeenCalled();

		// Ineligible row click does nothing.
		rowByName('terminating').click();
		await settle();
		expect(container.textContent).toContain('Selected 1/10');

		// ArrowDown moves focus without toggling rows.
		rowByName('alpha').focus();
		rowByName('alpha').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
		await settle();
		expect(container.textContent).toContain('Selected 1/10');

		// Enter toggles alpha.
		rowByName('alpha').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
		await settle();
		expect(container.textContent).toContain('Selected 2/10');

		// Displayed order (sorted ascending by name: alpha before charlie).
		findButton(container, 'Scale')!.click();
		expect(onBulkAction).toHaveBeenCalledTimes(1);
		expect(onBulkAction.mock.calls[0][0]).toBe('scale');
		expect(onBulkAction.mock.calls[0][1].map((r: RawResource) => r.metadata.name)).toEqual([
			'alpha',
			'charlie'
		]);

		// RU labels render cleanly.
		setLocale('ru');
		await settle();
		expect(container.textContent).toContain('Выбрано 2/10');
		expect(findButton(container, 'Масштабировать')).toBeTruthy();
		expect(findButton(container, 'Перезапустить')).toBeTruthy();
		expect(findButton(container, 'Отмена')).toBeTruthy();

		// Escape cancels bulk mode and clears selection.
		rowByName('alpha').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await settle();
		expect(findButton(container, 'Массовые действия')).toBeTruthy();
		expect(container.querySelectorAll('tbody input[type="checkbox"]')).toHaveLength(0);
	});

	it('enforces max 10 limit including select-all-visible header checkbox', async () => {
		const items = Array.from({ length: 12 }, (_, idx) =>
			makeWorkload('Deployment', `svc-${String(idx + 1).padStart(2, '0')}`, `uid-${idx + 1}`, `${100 + idx}`)
		);
		const onBulkAction = vi.fn();

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceTable,
				initial: {
					items,
					kind: 'deployments',
					scope: 'c1:deployments:*',
					bulkActionsEnabled: true,
					onSelect: vi.fn(),
					onBulkAction
				}
			}
		});
		await settle();

		findButton(container, 'Bulk actions')!.click();
		await settle();

		const headerCb = container.querySelector<HTMLInputElement>('thead input[type="checkbox"]')!;
		expect(headerCb).toBeTruthy();
		headerCb.checked = true;
		headerCb.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();

		expect(container.textContent).toContain('Selected 10/10');
		expect(headerCb.checked).toBe(true);
		expect(headerCb.indeterminate).toBe(false);

		const cb11 = container.querySelector<HTMLInputElement>('input[aria-label="Select apps/svc-11"]')!;
		const cb12 = container.querySelector<HTMLInputElement>('input[aria-label="Select apps/svc-12"]')!;
		expect(cb11.disabled).toBe(true);
		expect(cb12.disabled).toBe(true);

		// Uncheck one row -> header checkbox becomes indeterminate and row 11 unlocks.
		const cb01 = container.querySelector<HTMLInputElement>('input[aria-label="Select apps/svc-01"]')!;
		cb01.checked = false;
		cb01.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		expect(container.textContent).toContain('Selected 9/10');
		expect(headerCb.indeterminate).toBe(true);
		expect(cb11.disabled).toBe(false);

		findButton(container, 'Restart')!.click();
		expect(onBulkAction).toHaveBeenCalledWith(
			'restart',
			expect.arrayContaining([expect.objectContaining({ metadata: expect.objectContaining({ name: 'svc-02' }) })])
		);
		expect(onBulkAction.mock.calls[0][1]).toHaveLength(9);
	});

	it('prunes hidden (search/status filter), deleted, replaced, and stale selections and resets on scope change', async () => {
		const healthy = makeWorkload('Deployment', 'web-alpha', 'u-1', '10', {
			spec: { replicas: 2 },
			status: { replicas: 2, readyReplicas: 2, availableReplicas: 2 }
		});
		const degraded = makeWorkload('Deployment', 'api-beta', 'u-2', '11', {
			spec: { replicas: 2 },
			status: { replicas: 2, readyReplicas: 0, availableReplicas: 0 }
		});
		const worker = makeWorkload('Deployment', 'worker-gamma', 'u-3', '12');

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceTable,
				initial: {
					items: [healthy, degraded, worker],
					kind: 'deployments',
					scope: 'c1:deployments:*',
					bulkActionsEnabled: true,
					onSelect: vi.fn(),
					onBulkAction: vi.fn()
				}
			}
		});
		await settle();

		findButton(container, 'Bulk actions')!.click();
		await settle();

		const selectBox = (name: string) => {
			const cb = container.querySelector<HTMLInputElement>(`input[aria-label="Select apps/${name}"]`)!;
			cb.checked = true;
			cb.dispatchEvent(new Event('change', { bubbles: true }));
		};

		selectBox('web-alpha');
		selectBox('api-beta');
		selectBox('worker-gamma');
		await settle();
		expect(container.textContent).toContain('Selected 3/10');

		// Search filter hides api-beta and worker-gamma -> both pruned and stay unchecked after clearing search.
		const search = container.querySelector<HTMLInputElement>('input[type="search"], .search-filter-box input')!;
		search.value = 'web-alpha';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(container.textContent).toContain('Selected 1/10');

		search.value = '';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(container.textContent).toContain('Selected 1/10');
		expect(container.querySelector<HTMLInputElement>('input[aria-label="Select apps/api-beta"]')?.checked).toBe(false);

		// Status filter hiding web-alpha prunes it.
		selectBox('api-beta');
		await settle();
		expect(container.textContent).toContain('Selected 2/10');
		const bucketBtns = Array.from(container.querySelectorAll<HTMLButtonElement>('.status-filter-btn'));
		const degradedBucket = bucketBtns.find((b) => b.textContent?.includes('1') && !b.textContent?.includes('All'));
		if (degradedBucket) {
			degradedBucket.click();
			await settle();
			expect(container.textContent).toContain('Selected 1/10');
			bucketBtns[0].click(); // All statuses
			await settle();
			expect(container.textContent).toContain('Selected 1/10');
		}

		// Re-select worker-gamma, then replace api-beta with new UID and remove worker-gamma RV -> both pruned.
		selectBox('worker-gamma');
		await settle();
		app.update({
			items: [
				healthy,
				makeWorkload('Deployment', 'api-beta', 'u-2-new', '21'),
				makeWorkload('Deployment', 'worker-gamma', 'u-3', '')
			]
		});
		await settle();
		expect(container.textContent).toContain('Selected 0/10');

		// Select healthy, then change scope -> resets bulk mode and selection.
		selectBox('web-alpha');
		await settle();
		expect(container.textContent).toContain('Selected 1/10');
		app.update({ scope: 'c1:deployments:apps' });
		await settle();
		expect(findButton(container, 'Bulk actions')).toBeTruthy();
		expect(container.querySelectorAll('tbody input[type="checkbox"]')).toHaveLength(0);
	});

	it('ResourceWorkbench launches dialog with frozen targets + live items, keeps dialog open on selection/watch changes, and handles onClose(attempted)', async () => {
		const d1 = makeWorkload('Deployment', 'web-frontend', 'dep-u1', '100', { spec: { replicas: 2 } });
		const d2 = makeWorkload('Deployment', 'api-backend', 'dep-u2', '200', { spec: { replicas: 3 } });

		const getAllSpy = vi.spyOn(api, 'getAllResources').mockImplementation(async (_c, kind) => ({
			items:
				kind === 'namespaces'
					? [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } }]
					: [d1, d2],
			resourceVersion: '200'
		}));
		const capSpy = vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'deployments' }
			}
		});
		await settle();
		expect(findButton(container, 'Bulk actions')).toBeUndefined();

		await unmount(app);
		capSpy.mockResolvedValue(true);
		getAllSpy.mockClear();

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: { clusterId: 'c1', resource: 'deployments' }
			}
		});
		await settle();
		expect(findButton(container, 'Bulk actions')).toBeTruthy();

		findButton(container, 'Bulk actions')!.click();
		await settle();

		const cb1 = container.querySelector<HTMLInputElement>('input[aria-label="Select apps/web-frontend"]')!;
		cb1.checked = true;
		cb1.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();

		findButton(container, 'Scale')!.click();
		await settle();
		expect(bulkDialogMock.mountedCount).toBe(1);
		expect(bulkDialogMock.lastProps?.clusterId).toBe('c1');
		expect(bulkDialogMock.lastProps?.resource).toBe('deployments');
		expect(bulkDialogMock.lastProps?.action).toBe('scale');
		expect(bulkDialogMock.capturedTargets[0].metadata.resourceVersion).toBe('100');

		// Live watch update bumps RV and deletes d2; dialog stays open, targets remain frozen, items are live.
		navMocks.watchEvent?.({
			eventType: 'MODIFIED',
			object: makeWorkload('Deployment', 'web-frontend', 'dep-u1', '101', { spec: { replicas: 5 } })
		});
		navMocks.watchEvent?.({ eventType: 'DELETED', object: d2 });
		await settle();
		expect(container.querySelector('[data-mock-bulk-dialog]')).not.toBeNull();
		expect(bulkDialogMock.capturedTargets[0].metadata.resourceVersion).toBe('100');
		expect((bulkDialogMock.capturedTargets[0].spec as any).replicas).toBe(2);
		expect(bulkDialogMock.lastProps?.items.map((i) => i.metadata.resourceVersion)).toEqual(['101']);

		// Canceling selection in the table must NOT dismiss the open dialog.
		findButton(container, 'Cancel')!.click();
		await settle();
		expect(container.querySelector('[data-mock-bulk-dialog]')).not.toBeNull();

		// onClose(false): closes dialog, resets selection, does NOT refetch list.
		const callsBeforeCancelClose = getAllSpy.mock.calls.filter((c) => c[1] === 'deployments').length;
		bulkDialogMock.lastProps!.onClose(false);
		await settle();
		expect(container.querySelector('[data-mock-bulk-dialog]')).toBeNull();
		expect(findButton(container, 'Bulk actions')).toBeTruthy();
		expect(getAllSpy.mock.calls.filter((c) => c[1] === 'deployments').length).toBe(callsBeforeCancelClose);

		// Re-launch and close with attempted=true -> closes dialog, resets selection, AND refetches list.
		findButton(container, 'Bulk actions')!.click();
		await settle();
		const cb1Again = container.querySelector<HTMLInputElement>('input[aria-label="Select apps/web-frontend"]')!;
		cb1Again.checked = true;
		cb1Again.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		findButton(container, 'Restart')!.click();
		await settle();

		const callsBeforeAttemptedClose = getAllSpy.mock.calls.filter((c) => c[1] === 'deployments').length;
		bulkDialogMock.lastProps!.onClose(true);
		await settle();
		expect(container.querySelector('[data-mock-bulk-dialog]')).toBeNull();
		expect(findButton(container, 'Bulk actions')).toBeTruthy();
		expect(getAllSpy.mock.calls.filter((c) => c[1] === 'deployments').length).toBe(
			callsBeforeAttemptedClose + 1
		);
	});
});
