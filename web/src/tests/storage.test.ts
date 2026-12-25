import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';
import Harness from './ComponentHarness.svelte';
import StorageView from '../lib/components/storage/StorageView.svelte';
import { ApiClientError, api } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as storageApi from '../lib/api/storage';
import {
	getStorage,
	isConcreteStorageNamespace,
	isValidStorageNamespace,
	storageErrorMessage,
	validateStorageSnapshot,
	type StorageSnapshot
} from '../lib/api/storage';
import {
	filterStorageClaims,
	hasProvisioningFailure,
	isNormalWffc,
	nodeHref,
	podHref,
	podMountWarnings,
	pvcHref,
	pvHref
} from '../lib/resources/storageModel';
import { resolveClusterSwitchPath, resolveNamespaceChangePath } from '../lib/components/shell/Header.svelte';
import { buildSectionEntries } from '../lib/resources/commandPaletteItems';
import {
	activeClusterId,
	availableNamespacesStore,
	isCurrentResourceClusterScoped,
	namespacesForbiddenStore
} from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const gotoMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock('$app/navigation', () => ({ goto: gotoMock }));

const AS_OF = 1_700_000_900_000;

function makeSnapshot(overrides: Partial<StorageSnapshot> = {}): StorageSnapshot {
	return {
		asOf: AS_OF,
		namespace: 'apps',
		sources: {
			pvcs: 'ok',
			pvs: 'ok',
			storageClasses: 'ok',
			pods: 'ok',
			events: 'ok'
		},
		claims: [
			{
				namespace: 'apps',
				name: 'store-cache',
				phase: 'Bound',
				requested: '10Gi',
				capacity: '10Gi',
				accessModes: ['ReadWriteOnce'],
				storageClassName: 'fast-ssd',
				storageClass: {
					name: 'fast-ssd',
					provisioner: 'ebs.csi.aws.com',
					bindingMode: 'WaitForFirstConsumer',
					reclaimPolicy: 'Delete'
				},
				volumeName: 'pv-store-cache',
				volume: {
					name: 'pv-store-cache',
					phase: 'Bound',
					capacity: '10Gi',
					accessModes: ['ReadWriteOnce'],
					reclaimPolicy: 'Delete',
					storageClassName: 'fast-ssd',
					events: []
				},
				binding: 'verified',
				waitingForConsumer: false,
				consumers: [
					{
						name: 'store-api',
						phase: 'Running',
						nodeName: 'worker-1',
						readOnly: true,
						events: [
							{ reason: 'FailedMount', type: 'Warning', count: 2, at: AS_OF - 15_000 }
						]
					}
				],
				events: []
			},
			{
				namespace: 'apps',
				name: 'store-lazy',
				phase: 'Pending',
				requested: '5Gi',
				capacity: '',
				accessModes: ['ReadWriteOnce'],
				storageClassName: 'fast-ssd',
				storageClass: {
					name: 'fast-ssd',
					provisioner: 'ebs.csi.aws.com',
					bindingMode: 'WaitForFirstConsumer',
					reclaimPolicy: 'Delete'
				},
				volumeName: '',
				binding: 'unbound',
				waitingForConsumer: true,
				consumers: [],
				events: []
			},
			{
				namespace: 'apps',
				name: 'store-broken',
				phase: 'Pending',
				requested: '20Gi',
				capacity: '',
				accessModes: ['ReadWriteOnce'],
				storageClassName: 'broken-sc',
				volumeName: '',
				binding: 'unbound',
				waitingForConsumer: false,
				consumers: [],
				events: [{ reason: 'ProvisioningFailed', type: 'Warning', count: 4, at: AS_OF - 5_000 }]
			}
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

describe('storage API validation and helpers', () => {
	afterEach(() => {
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('validates namespaces, snapshots, binding states, uniqueness, and strips extra fields', () => {
		expect(isValidStorageNamespace('*')).toBe(true);
		expect(isValidStorageNamespace('apps')).toBe(true);
		expect(isValidStorageNamespace('Bad/Ns')).toBe(false);
		expect(isConcreteStorageNamespace('*')).toBe(false);
		expect(isConcreteStorageNamespace('apps')).toBe(true);

		const base = makeSnapshot();
		const withExtra = {
			...base,
			rawSecret: 'strip',
			claims: [{ ...base.claims[0], extra: 1 }, base.claims[1], base.claims[2]]
		};
		const parsed = validateStorageSnapshot(withExtra, 'apps');
		expect('rawSecret' in parsed).toBe(false);
		expect('extra' in parsed.claims[0]).toBe(false);

		const invalidCases: unknown[] = [
			null,
			{ ...base, namespace: 'other' },
			{ ...base, asOf: -1 },
			{ ...base, sources: { ...base.sources, pvs: 'partial' } },
			{ ...base, claims: null },
			{ ...base, claims: [base.claims[0], base.claims[0]] },
			{ ...base, claims: [{ ...base.claims[0], namespace: 'other-ns' }] },
			{ ...base, claims: [{ ...base.claims[0], binding: 'bound' }] },
			{ ...base, claims: [{ ...base.claims[0], waitingForConsumer: 'no' }] },
			{ ...base, claims: [{ ...base.claims[0], consumers: null }] },
			{
				...base,
				claims: [
					{
						...base.claims[0],
						consumers: [base.claims[0].consumers[0], base.claims[0].consumers[0]]
					}
				]
			},
			{ ...base, claims: [{ ...base.claims[0], storageClass: null }] },
			{ ...base, claims: [{ ...base.claims[0], volume: [] }] }
		];
		for (const payload of invalidCases) {
			expect(() => validateStorageSnapshot(payload, 'apps')).toThrow(ApiClientError);
		}
	});

	it('encodes segments in getStorage and omits namespace query for all namespaces', async () => {
		const base = makeSnapshot();
		const reqSpy = vi
			.spyOn(client, 'request')
			.mockResolvedValueOnce(makeSnapshot({ namespace: '*' }))
			.mockResolvedValueOnce(
				makeSnapshot({
					namespace: 'team-a',
					claims: base.claims.map((c) => ({ ...c, namespace: 'team-a' }))
				})
			);
		const ctrl = new AbortController();

		await getStorage('prod/1', '*', ctrl.signal);
		await getStorage('prod/1', 'team-a', ctrl.signal);

		expect(reqSpy).toHaveBeenNthCalledWith(1, '/api/v1/clusters/prod%2F1/storage', {
			signal: ctrl.signal
		});
		expect(reqSpy).toHaveBeenNthCalledWith(
			2,
			'/api/v1/clusters/prod%2F1/storage?namespace=team-a',
			{ signal: ctrl.signal }
		);
	});

	it('classifies WFFC vs provisioning failure, builds exact links, and wires Header & command palette', () => {
		const claims = makeSnapshot().claims;
		expect(isNormalWffc(claims[1])).toBe(true);
		expect(hasProvisioningFailure(claims[2])).toBe(true);
		expect(
			hasProvisioningFailure({
				...claims[0],
				phase: 'Bound',
				events: [{ reason: 'ProvisioningFailed', type: 'Warning', count: 1, at: AS_OF - 90_000 }]
			})
		).toBe(false);
		expect(podMountWarnings(claims[0].consumers[0]).map((e) => e.reason)).toEqual(['FailedMount']);

		expect(filterStorageClaims(claims, '', 'all').map((c) => c.name)).toEqual([
			'store-broken',
			'store-lazy',
			'store-cache'
		]);
		expect(filterStorageClaims(claims, 'worker-1', 'all').map((c) => c.name)).toEqual([
			'store-cache'
		]);
		expect(filterStorageClaims(claims, '', 'attention').map((c) => c.name)).toEqual([
			'store-broken'
		]);
		expect(filterStorageClaims(claims, '', 'waiting').map((c) => c.name)).toEqual(['store-lazy']);

		expect(pvcHref('c/1', claims[0])).toBe('/c/c%2F1/resources/persistentvolumeclaims/apps/store-cache');
		expect(pvHref('c/1', 'pv-store-cache')).toBe(
			'/c/c%2F1/resources/persistentvolumes/_cluster/pv-store-cache'
		);
		expect(podHref('c/1', 'apps', 'store-api')).toBe('/c/c%2F1/resources/pods/apps/store-api');
		expect(nodeHref('c/1', 'worker-1')).toBe('/c/c%2F1/resources/nodes/_cluster/worker-1');

		expect(resolveClusterSwitchPath('c2', '/c/c1/storage')).toBe('/c/c2/storage');
		expect(
			resolveNamespaceChangePath('http://localhost/c/c1/storage?ns=apps&claim=store-cache', 'prod')
		).toBe('/c/c1/storage?ns=prod');
		expect(
			resolveNamespaceChangePath('http://localhost/c/c1/storage?ns=apps&claim=store-cache', '*')
		).toBe('/c/c1/storage');
		expect(buildSectionEntries('c1', false, 'en').find((e) => e.id === 'section:c1:storage')?.href).toBe(
			'/c/c1/storage'
		);

		setLocale('ru');
		expect(storageErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'raw'))).toBe(
			'Недостаточно прав Kubernetes для чтения связей томов.'
		);
	});
});

describe('StorageView component', () => {
	let target: HTMLDivElement;
	let instance: Record<string, any> | null = null;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.appendChild(target);
		gotoMock.mockClear();
		setLocale('en');
		activeClusterId.set(null);
		availableNamespacesStore.set([]);
		namespacesForbiddenStore.set(false);
		isCurrentResourceClusterScoped.set(true);
		vi.spyOn(api, 'getAllResources').mockResolvedValue({
			items: [
				{
					apiVersion: 'v1',
					kind: 'Namespace',
					metadata: { name: 'apps', uid: 'ns-1', resourceVersion: '1' }
				}
			],
			resourceVersion: '1'
		});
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

	it('renders verified chain links, non-causal Pod mount warnings, WFFC normal state, and syncs selected claim in URL without refetch', async () => {
		const getStorageSpy = vi.spyOn(storageApi, 'getStorage').mockResolvedValue(makeSnapshot());

		instance = mount(Harness, {
			target,
			props: {
				component: StorageView,
				initial: { clusterId: 'c1', namespace: 'apps', claim: 'store-cache' }
			}
		});
		await flushUi(6);

		expect(get(activeClusterId)).toBe('c1');
		expect(get(isCurrentResourceClusterScoped)).toBe(false);
		expect(getStorageSpy).toHaveBeenCalledTimes(1);

		const detail = target.querySelector('.st-detail-pane')!;
		expect(detail.textContent).toContain('ebs.csi.aws.com');
		expect(detail.textContent).toContain('Verified');
		expect(detail.textContent).toContain('RO');
		expect(detail.textContent).toContain('Pod-level observation (does not prove this specific claim failed)');
		expect(detail.querySelector('a[href="/c/c1/resources/persistentvolumes/_cluster/pv-store-cache"]')).toBeTruthy();
		expect(detail.querySelector('a[href="/c/c1/resources/persistentvolumeclaims/apps/store-cache"]')).toBeTruthy();
		expect(detail.querySelector('a[href="/c/c1/resources/pods/apps/store-api"]')).toBeTruthy();
		expect(detail.querySelector('a[href="/c/c1/resources/nodes/_cluster/worker-1"]')).toBeTruthy();

		// Select store-lazy via keyboard (row 1) -> updates URL without refetching
		const row2 = target.querySelector('[data-storage-row="2"]') as HTMLButtonElement;
		row2.focus();
		row2.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }));
		await flushUi();

		expect(getStorageSpy).toHaveBeenCalledTimes(1);
		expect(gotoMock).toHaveBeenCalledWith('/c/c1/storage?ns=apps&claim=store-lazy', {
			replace: true,
			reset: false
		});
		expect(target.querySelector('.st-detail-pane')?.textContent).toContain(
			'normal pending state without provisioning errors'
		);
	});

	it('does not silently fall back on missing direct claim link and avoids false empty when pvcs source is unreadable', async () => {
		const d1 = createDeferred<StorageSnapshot>();
		const d2 = createDeferred<StorageSnapshot>();
		const signals: AbortSignal[] = [];

		vi.spyOn(storageApi, 'getStorage')
			.mockImplementationOnce((_c, _ns, signal) => {
				signals.push(signal);
				return d1.promise;
			})
			.mockImplementationOnce((_c, _ns, signal) => {
				signals.push(signal);
				return d2.promise;
			})
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'denied'));

		instance = mount(Harness, {
			target,
			props: {
				component: StorageView,
				initial: { clusterId: 'c1', namespace: 'apps', claim: 'missing-pvc' }
			}
		});
		await flushUi();

		// Resolve first load with claims lacking missing-pvc -> must show warning, NO detail fallback
		d1.resolve(makeSnapshot());
		await flushUi(6);
		expect(target.textContent).toContain('PVC "missing-pvc" was not found in namespace apps.');
		expect(target.querySelector('.st-detail-pane')).toBeNull();

		// Switch scope -> unreadable PVCs source hides 0 and says Unable to inspect PVCs
		(instance as any).update({ namespace: '*', claim: '' });
		await flushUi();
		d2.resolve(
			makeSnapshot({
				namespace: '*',
				claims: [],
				sources: {
					pvcs: 'forbidden',
					pvs: 'forbidden',
					storageClasses: 'ok',
					pods: 'forbidden',
					events: 'ok'
				}
			})
		);
		await flushUi(6);

		expect(target.querySelector('.page-count-badge')?.textContent?.trim()).toBe('—');
		expect(target.textContent).toContain('Unable to inspect PVCs');
		expect(target.textContent).not.toContain('No PersistentVolumeClaims found');

		// Refresh returns 403 -> clears previous snapshot
		const refreshBtn = target.querySelector('button[aria-label="Refresh storage map"]') as HTMLButtonElement;
		refreshBtn.click();
		await flushUi(6);
		expect(target.textContent).toContain('Insufficient Kubernetes permissions');
		expect(target.textContent).not.toContain('Unable to inspect PVCs');
	});

	it('aborts in-flight fetch on namespace change and shows unverified/unknown binding states in RU', async () => {
		setLocale('ru');
		const d1 = createDeferred<StorageSnapshot>();
		const d2 = createDeferred<StorageSnapshot>();
		const signals: AbortSignal[] = [];

		vi.spyOn(storageApi, 'getStorage')
			.mockImplementationOnce((_c, _ns, signal) => {
				signals.push(signal);
				return d1.promise;
			})
			.mockImplementationOnce((_c, _ns, signal) => {
				signals.push(signal);
				return d2.promise;
			});

		instance = mount(Harness, {
			target,
			props: {
				component: StorageView,
				initial: { clusterId: 'c1', namespace: 'apps' }
			}
		});
		await flushUi();

		(instance as any).update({ namespace: 'data' });
		await flushUi();
		expect(signals[0].aborted).toBe(true);

		d1.resolve(makeSnapshot());
		d2.resolve(
			makeSnapshot({
				namespace: 'data',
				sources: {
					pvcs: 'ok',
					pvs: 'forbidden',
					storageClasses: 'unavailable',
					pods: 'limit',
					events: 'ok'
				},
				claims: [
					{
						...makeSnapshot().claims[0],
						namespace: 'data',
						name: 'db-vol',
						binding: 'unknown',
						storageClass: undefined,
						volume: undefined,
						consumers: []
					}
				]
			})
		);
		await flushUi(6);

		expect(target.querySelector('h1')?.textContent).toBe('Связи томов');
		expect(target.textContent).toContain('Привязка не проверена');
		expect(target.textContent).toContain('Pod со ссылкой на PVC');
		expect(target.textContent).not.toContain('Pod warn');
		expect(target.textContent).not.toContain('Подключённые Pods');
		expect(target.textContent).not.toContain('провижининга');
		expect(target.textContent).toContain('Неизвестно — источник Pods: лимит');
		expect(target.textContent).not.toContain('Нет Pod в этом namespace');
	});

	it('syncs URL on filter auto-selection, clears claim when unmatched, and avoids extra goto on initial default or keystrokes', async () => {
		vi.spyOn(storageApi, 'getStorage').mockResolvedValue(makeSnapshot());

		instance = mount(Harness, {
			target,
			props: {
				component: StorageView,
				initial: { clusterId: 'c1', namespace: 'apps', claim: 'store-cache' }
			}
		});
		await flushUi(6);
		expect(gotoMock).not.toHaveBeenCalled();

		// Click WFFC filter -> store-cache excluded, auto-selects store-lazy and updates URL once
		const wffcBtn = [...target.querySelectorAll('.st-filter-btn')].find(
			(b) => b.textContent?.trim() === 'WFFC'
		) as HTMLButtonElement;
		wffcBtn.click();
		await flushUi();
		expect(target.querySelector('.st-detail-title')?.textContent).toContain('store-lazy');
		expect(gotoMock).toHaveBeenCalledTimes(1);
		expect(gotoMock).toHaveBeenLastCalledWith('/c/c1/storage?ns=apps&claim=store-lazy', {
			replace: true,
			reset: false
		});

		// Switching back to All keeps store-lazy selected with no extra navigation
		const allBtn = [...target.querySelectorAll('.st-filter-btn')].find(
			(b) => b.textContent?.trim() === 'All'
		) as HTMLButtonElement;
		allBtn.click();
		await flushUi();
		expect(target.querySelector('.st-detail-title')?.textContent).toContain('store-lazy');
		expect(gotoMock).toHaveBeenCalledTimes(1);

		// Unmatched search clears claim once; further keystrokes do not trigger extra navigation
		const input = target.querySelector('input[type="search"]') as HTMLInputElement;
		input.value = 'nope';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		expect(gotoMock).toHaveBeenCalledTimes(2);
		expect(gotoMock).toHaveBeenLastCalledWith('/c/c1/storage?ns=apps', {
			replace: true,
			reset: false
		});
		input.value = 'nope2';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		expect(gotoMock).toHaveBeenCalledTimes(2);
	});

	it('handles Bound with empty volumeName, historic ProvisioningFailed on Bound PVC, and suppresses PV hyperlink on mismatch', async () => {
		setLocale('ru');
		const base = makeSnapshot();
		vi.spyOn(storageApi, 'getStorage').mockResolvedValue(
			makeSnapshot({
				claims: [
					{
						...base.claims[0],
						name: 'bound-empty-pv',
						phase: 'Bound',
						volumeName: '',
						volume: undefined,
						binding: 'unverified',
						events: [{ reason: 'ProvisioningFailed', type: 'Warning', count: 1, at: AS_OF - 10_000 }]
					},
					{
						...base.claims[0],
						name: 'mismatch-pvc',
						phase: 'Bound',
						volumeName: 'pv-other',
						volume: {
							name: 'pv-other',
							phase: 'Bound',
							capacity: '10Gi',
							accessModes: ['ReadWriteOnce'],
							reclaimPolicy: 'Delete',
							storageClassName: 'fast-ssd',
							events: []
						},
						binding: 'mismatch',
						events: []
					}
				]
			})
		);

		instance = mount(Harness, {
			target,
			props: {
				component: StorageView,
				initial: { clusterId: 'c1', namespace: 'apps', claim: 'bound-empty-pv' }
			}
		});
		await flushUi(6);

		// Bound with empty volumeName shows missing volumeName note (not "PV ещё не назначен") and keeps historic event without marking failed
		const detail1 = target.querySelector('.st-detail-pane')!;
		expect(detail1.textContent).toContain('Имя PV (volumeName) отсутствует в снимке PVC.');
		expect(detail1.textContent).not.toContain('PV ещё не назначен');
		expect(detail1.textContent).toContain('ProvisioningFailed');
		expect(detail1.textContent).not.toContain('Ошибка выделения');
		expect(target.querySelector('.st-tr.selected')?.textContent).toContain('Bound');
		expect(target.querySelector('.st-tr.selected')?.textContent).toContain('Предупреждение Pod');

		// Mismatch PV suppresses hyperlink
		const mismatchRow = target.querySelector('[data-storage-row="0"]') as HTMLButtonElement;
		mismatchRow.click();
		await flushUi();
		const detail2 = target.querySelector('.st-detail-pane')!;
		expect(detail2.textContent).toContain('pv-other');
		expect(detail2.querySelector('a[href*="/persistentvolumes/"]')).toBeNull();
	});
});
