import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';
import Harness from './ComponentHarness.svelte';
import IncidentsView from '../lib/components/incidents/IncidentsView.svelte';
import { ApiClientError, api } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as incidentsApi from '../lib/api/incidents';
import {
	getIncidents,
	incidentsErrorMessage,
	isValidIncidentNamespace,
	validateIncidentSnapshot,
	type IncidentSnapshot
} from '../lib/api/incidents';
import {
	buildGroupTicketReport,
	duplicateOwnerMemberHints,
	filterIncidentGroups,
	memberHref,
	ownerHref,
	sanitizeCode,
	sanitizeImageRef
} from '../lib/resources/incidentsModel';
import { resolveClusterSwitchPath } from '../lib/components/shell/Header.svelte';
import { buildSectionEntries } from '../lib/resources/commandPaletteItems';
import {
	activeClusterId,
	availableNamespacesStore,
	isCurrentResourceClusterScoped,
	namespacesForbiddenStore
} from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const AS_OF = 1_700_000_500_000;
const ID_SHOP = '0123456789abcdef0123456789abcdef';
const ID_QUEUE = 'fedcba9876543210fedcba9876543210';
const ID_BACKUP = 'aaaaaaaaaaaaaaaabbbbbbbbbbbbbbbb';
const ID_DUP = 'ccccccccccccccccdddddddddddddddd';

function makeSnapshot(overrides: Partial<IncidentSnapshot> = {}): IncidentSnapshot {
	return {
		asOf: AS_OF,
		namespace: 'apps',
		sources: {
			pods: 'ok',
			replicaSets: 'ok',
			deployments: 'ok',
			jobs: 'ok',
			pvcs: 'ok',
			events: 'ok',
			nodes: 'ok',
			storageClasses: 'ok'
		},
		nodeTaints: ['node-a: env=prod:NoSchedule'],
		groups: [
			{
				id: ID_SHOP,
				ownerResolved: true,
				namespace: 'apps',
				ownerKind: 'Deployment',
				ownerName: 'diag-shop',
				severity: 'error',
				members: [
					{
						kind: 'Pod',
						name: 'diag-shop-a',
						status: 'CrashLoopBackOff',
						reason: 'BackOff',
						images: ['ghcr.io/example/shop:v1.2.3'],
						events: [
							{ reason: 'BackOff', type: 'Warning', count: 5, at: AS_OF - 30_000 },
							{ reason: 'Pulled', type: 'Normal', count: 1, at: 0 }
						]
					},
					{
						kind: 'Pod',
						name: 'diag-shop-b',
						status: 'ImagePullBackOff',
						reason: 'ErrImagePull',
						images: ['ghcr.io/example/shop:v1.2.3'],
						events: [{ reason: 'Failed', type: 'Warning', count: 2, at: AS_OF - 10_000 }]
					}
				]
			},
			{
				id: ID_QUEUE,
				ownerResolved: true,
				namespace: 'apps',
				ownerKind: 'Pod',
				ownerName: 'diag-queue',
				severity: 'warning',
				members: [
					{
						kind: 'Pod',
						name: 'diag-queue',
						status: 'Pending',
						reason: 'Unschedulable',
						images: ['redis:7.4'],
						events: [{ reason: 'FailedScheduling', type: 'Warning', count: 3, at: AS_OF - 5_000 }],
						scheduling: {
							message: '0/2 nodes are available: secret-hint-do-not-copy insufficient cpu.',
							requests: ['queue: cpu=500m, memory=512Mi'],
							nodeSelector: ['workload=queue'],
							tolerations: ['env=batch:NoSchedule'],
							affinity: ['nodeAffinity: required'],
							claims: ['data: Pending']
						}
					}
				]
			},
			{
				id: ID_BACKUP,
				ownerResolved: true,
				namespace: 'apps',
				ownerKind: 'Job',
				ownerName: 'diag-backup',
				severity: 'error',
				members: [
					{
						kind: 'Job',
						name: 'diag-backup',
						status: 'Failed',
						reason: 'BackoffLimitExceeded',
						images: ['alpine:3.20'],
						events: [{ reason: 'BackoffLimitExceeded', type: 'Warning', count: 1, at: AS_OF - 60_000 }]
					}
				]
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

describe('incidents API validation and routing helpers', () => {
	afterEach(() => {
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('validates incident namespaces and snapshots strictly while stripping extra fields', () => {
		expect(isValidIncidentNamespace('*')).toBe(true);
		expect(isValidIncidentNamespace('')).toBe(true);
		expect(isValidIncidentNamespace('apps')).toBe(true);
		expect(isValidIncidentNamespace('Apps/Bad')).toBe(false);

		const base = makeSnapshot();
		const withExtras = {
			...base,
			secretTop: 'must-strip',
			groups: [
				{
					...base.groups[0],
					rawLogs: 'must-strip',
					members: [{ ...base.groups[0].members[0], env: { TOKEN: 'x' } }]
				}
			]
		};
		const validated = validateIncidentSnapshot(withExtras, 'apps');
		expect('secretTop' in validated).toBe(false);
		expect('rawLogs' in validated.groups[0]).toBe(false);
		expect('env' in validated.groups[0].members[0]).toBe(false);

		const invalidCases: unknown[] = [
			null,
			{ ...base, namespace: 'other' },
			{ ...base, asOf: -1 },
			{ ...base, nodeTaints: null },
			{ ...base, sources: { ...base.sources, events: 'partial' } },
			{ ...base, groups: null },
			{ ...base, groups: [{ ...base.groups[0], id: 'UPPERCASE00000000000000000000000' }] },
			{ ...base, groups: [{ ...base.groups[0], id: 'short' }] },
			{ ...base, groups: [base.groups[0], { ...base.groups[1], id: base.groups[0].id }] },
			{ ...base, groups: [{ ...base.groups[0], ownerResolved: 'yes' }] },
			{ ...base, groups: [{ ...base.groups[0], namespace: 'other-ns' }] },
			{ ...base, groups: [{ ...base.groups[0], members: [] }] },
			{
				...base,
				groups: [
					{
						...base.groups[0],
						members: [base.groups[0].members[0], base.groups[0].members[0]]
					}
				]
			},
			{
				...base,
				groups: [
					{
						...base.groups[2],
						members: [
							{
								...base.groups[2].members[0],
								scheduling: {
									message: 'bad on job',
									requests: [],
									nodeSelector: [],
									tolerations: [],
									affinity: [],
									claims: []
								}
							}
						]
					}
				]
			},
			{
				...base,
				groups: [
					{
						...base.groups[0],
						members: [{ ...base.groups[0].members[0], kind: 'Secret' }]
					}
				]
			},
			{
				...base,
				groups: [
					{
						...base.groups[0],
						members: [
							{
								...base.groups[0].members[0],
								events: [{ reason: 'BackOff', type: 'Warning', count: -1, at: 0 }]
							}
						]
					}
				]
			}
		];
		for (const payload of invalidCases) {
			expect(() => validateIncidentSnapshot(payload, 'apps')).toThrow(ApiClientError);
		}
	});

	it('encodes cluster/namespace in getIncidents and omits query for all namespaces', async () => {
		const base = makeSnapshot();
		const reqSpy = vi
			.spyOn(client, 'request')
			.mockResolvedValueOnce(makeSnapshot({ namespace: '*' }))
			.mockResolvedValueOnce(
				makeSnapshot({
					namespace: 'team-a',
					groups: base.groups.map((g) => ({ ...g, namespace: 'team-a' }))
				})
			);
		const ctrl = new AbortController();

		await getIncidents('prod/1', '*', ctrl.signal);
		await getIncidents('prod/1', 'team-a', ctrl.signal);

		expect(reqSpy).toHaveBeenNthCalledWith(1, '/api/v1/clusters/prod%2F1/incidents', {
			signal: ctrl.signal
		});
		expect(reqSpy).toHaveBeenNthCalledWith(
			2,
			'/api/v1/clusters/prod%2F1/incidents?namespace=team-a',
			{ signal: ctrl.signal }
		);
	});

	it('maps errors safely in RU and EN and integrates navigation helpers', () => {
		setLocale('ru');
		expect(incidentsErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'secret'))).toBe(
			'Недостаточно прав Kubernetes для чтения диагностики.'
		);
		setLocale('en');
		expect(incidentsErrorMessage(new ApiClientError(502, 'INVALID_INCIDENTS', 'raw'))).toBe(
			'Server returned an invalid diagnostics snapshot.'
		);

		expect(resolveClusterSwitchPath('c2', '/c/c1/incidents')).toBe('/c/c2/incidents');
		const entries = buildSectionEntries('c1', false, 'en');
		expect(entries.find((e) => e.id === 'section:c1:incidents')?.href).toBe('/c/c1/incidents');
		expect(
			memberHref('c/1', 'apps', {
				kind: 'PersistentVolumeClaim',
				name: 'data',
				status: 'Pending',
				reason: 'ProvisioningFailed',
				images: [],
				events: []
			})
		).toBe('/c/c%2F1/resources/persistentvolumeclaims/apps/data');
		expect(ownerHref('c1', makeSnapshot().groups[0])).toBe('/c/c1/resources/deployments/apps/diag-shop');
		expect(ownerHref('c1', { ...makeSnapshot().groups[0], ownerResolved: false })).toBeNull();
		expect(
			ownerHref('c1', {
				id: ID_DUP,
				ownerResolved: true,
				namespace: 'apps',
				ownerKind: 'CustomThing',
				ownerName: 'x',
				severity: 'info',
				members: []
			})
		).toBeNull();
	});

	it('builds strictly allowlisted ticket reports and strips scheduler text, IDs, sensitive codes, URIs, and unsafe refs', () => {
		expect(sanitizeImageRef('ghcr.io/org/app:1.0')).toBe('ghcr.io/org/app:1.0');
		expect(sanitizeImageRef('https://user:pass@evil.example/img?token=abc')).toBeNull();
		expect(sanitizeImageRef('registry.local:5000/app@sha256:' + 'a'.repeat(64))).toBeTruthy();

		expect(sanitizeCode('CrashLoopBackOff')).toBe('CrashLoopBackOff');
		expect(sanitizeCode('Init:CrashLoopBackOff')).toBe('Init:CrashLoopBackOff');
		expect(sanitizeCode('Init:0/1')).toBe('Init:0/1');
		expect(sanitizeCode('token:abc')).toBeNull();
		expect(sanitizeCode('password:xyz')).toBeNull();
		expect(sanitizeCode('secret_value')).toBeNull();
		expect(sanitizeCode('https://internal.example/path')).toBeNull();
		expect(sanitizeCode('ftp://host')).toBeNull();

		const snap = makeSnapshot({
			sources: {
				pods: 'ok',
				replicaSets: 'ok',
				deployments: 'ok',
				jobs: 'ok',
				pvcs: 'ok',
				events: 'forbidden',
				nodes: 'limit',
				storageClasses: 'ok'
			}
		});
		const queueGroup = snap.groups[1];
		queueGroup.members[0].images.push('https://user:pass@example.com/app?secret=123');
		queueGroup.members[0].events.push(
			{ reason: 'Bearer secret-token-value', type: 'Warning', count: 2, at: 0 },
			{ reason: 'token:abc', type: 'Warning', count: 1, at: 0 },
			{ reason: 'https://evil.example', type: 'Warning', count: 1, at: 0 }
		);

		const report = buildGroupTicketReport(queueGroup, snap.sources, snap.asOf);
		expect(report).toContain('Namespace: apps');
		expect(report).toContain('Owner: Pod/diag-queue');
		expect(report).toContain('Partial sources: events=forbidden, nodes=limit');
		expect(report).toContain('Pod/diag-queue status=Pending reason=Unschedulable');
		expect(report).toContain('images: redis:7.4');
		expect(report).toContain('FailedScheduling x3');
		expect(report).toContain('unknown-time Warning unknown x2');
		expect(report).not.toContain(ID_QUEUE);
		expect(report).not.toContain('token:abc');
		expect(report).not.toContain('https://evil.example');
		expect(report).not.toContain('secret-hint-do-not-copy');
		expect(report).not.toContain('insufficient cpu');
		expect(report).not.toContain('user:pass');
		expect(report).not.toContain('Bearer');
		expect(report).not.toContain('secret-token-value');
		expect(report).not.toContain('node-a: env=prod:NoSchedule');
		expect(report).not.toContain('workload=queue');
	});

	it('sorts groups by severity and filters by query and severity', () => {
		const groups = makeSnapshot().groups;
		const sorted = filterIncidentGroups(groups, '', 'all');
		expect(sorted.map((g) => g.ownerName)).toEqual(['diag-shop', 'diag-backup', 'diag-queue']);
		expect(filterIncidentGroups(groups, 'errimagepull', 'all').map((g) => g.ownerName)).toEqual([
			'diag-shop'
		]);
		expect(filterIncidentGroups(groups, '', 'warning').map((g) => g.ownerName)).toEqual([
			'diag-queue'
		]);
	});
});

describe('IncidentsView component', () => {
	let target: HTMLDivElement;
	let instance: Record<string, any> | null = null;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.appendChild(target);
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

	it('supports keyboard selection, member switching, separated scheduling facts, and safe report copy', async () => {
		vi.spyOn(incidentsApi, 'getIncidents').mockResolvedValue(makeSnapshot());
		const writeText = vi.fn().mockRejectedValueOnce(new Error('denied')).mockResolvedValueOnce(undefined);
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText },
			configurable: true
		});

		instance = mount(Harness, {
			target,
			props: {
				component: IncidentsView,
				initial: { clusterId: 'c1', namespace: 'apps' }
			}
		});
		await flushUi(6);

		expect(get(activeClusterId)).toBe('c1');
		expect(get(isCurrentResourceClusterScoped)).toBe(false);
		expect(get(availableNamespacesStore)).toEqual(['apps']);

		// Sorted order: Deployment/diag-shop (error), Job/diag-backup (error), Pod/diag-queue (warning)
		const firstRowBtn = target.querySelector('[data-incident-row="0"]') as HTMLButtonElement;
		expect(firstRowBtn.textContent).toContain('diag-shop');
		firstRowBtn.focus();

		// Switch member tab on diag-shop
		expect(target.querySelector('.inc-detail-title')?.textContent).toContain('Deployment/diag-shop');
		const memberTabs = target.querySelectorAll('.inc-member-tab');
		expect(memberTabs).toHaveLength(2);
		(memberTabs[1] as HTMLButtonElement).click();
		await flushUi();
		expect(target.querySelector('.inc-member-name')?.textContent).toContain('diag-shop-b');
		expect(target.querySelector('.inc-member-name')?.getAttribute('href')).toBe(
			'/c/c1/resources/pods/apps/diag-shop-b'
		);

		// Move down to diag-backup, then jump to End (diag-queue unscheduled Pod)
		firstRowBtn.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
		await flushUi();
		expect(target.querySelector('.inc-detail-title')?.textContent).toContain('Job/diag-backup');

		const secondRowBtn = target.querySelector('[data-incident-row="1"]') as HTMLButtonElement;
		secondRowBtn.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
		await flushUi();
		expect(target.querySelector('.inc-detail-title')?.textContent).toContain('Pod/diag-queue');
		expect(target.querySelector('.inc-sched-msg')?.textContent).toContain('secret-hint-do-not-copy');
		expect(target.querySelector('.inc-facts-grid')?.textContent).toContain('queue: cpu=500m, memory=512Mi');
		expect(target.querySelector('.inc-facts-grid')?.textContent).toContain('node-a: env=prod:NoSchedule');

		// Open Ticket report -> preview omits scheduler message and handles clipboard rejection cleanly
		const reportToggle = [...target.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Ticket report'
		) as HTMLButtonElement;
		reportToggle.click();
		await flushUi();

		const preText = target.querySelector('.inc-report-pre')?.textContent || '';
		expect(preText).toContain('Owner: Pod/diag-queue');
		expect(preText).not.toContain('secret-hint-do-not-copy');
		expect(preText).not.toContain('node-a: env=prod:NoSchedule');

		const copyBtn = [...target.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Copy'
		) as HTMLButtonElement;
		copyBtn.click();
		await flushUi();
		expect(target.querySelector('.inc-copy-error')?.textContent).toContain('Failed to copy');
		expect(target.textContent).not.toContain('Copied');

		copyBtn.click();
		await flushUi();
		expect(target.textContent).toContain('Copied');

		// Verify Home jumps back to diag-shop and closes report preview
		const thirdRowBtn = target.querySelector('[data-incident-row="2"]') as HTMLButtonElement;
		thirdRowBtn.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }));
		await flushUi();
		expect(target.querySelector('.inc-detail-title')?.textContent).toContain('Deployment/diag-shop');
		expect(target.querySelector('.inc-report-pre')).toBeNull();
	});

	it('avoids false all-clear on degraded empty snapshot, clears snapshot on auth error, and aborts stale scope fetch', async () => {
		const d1 = createDeferred<IncidentSnapshot>();
		const d2 = createDeferred<IncidentSnapshot>();
		const signals: AbortSignal[] = [];

		vi.spyOn(incidentsApi, 'getIncidents')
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
				component: IncidentsView,
				initial: { clusterId: 'c1', namespace: 'apps' }
			}
		});
		await flushUi();

		// Switch namespace before first finishes -> aborts first
		(instance as any).update({ namespace: '*' });
		await flushUi();
		expect(signals[0].aborted).toBe(true);

		d1.resolve(makeSnapshot());
		d2.resolve(
			makeSnapshot({
				namespace: '*',
				groups: [],
				sources: {
					pods: 'ok',
					replicaSets: 'ok',
					deployments: 'ok',
					jobs: 'ok',
					pvcs: 'ok',
					events: 'forbidden',
					nodes: 'unavailable',
					storageClasses: 'limit'
				}
			})
		);
		await flushUi(6);

		expect(target.textContent).toContain('No issues found in available sources');
		expect(target.textContent).toContain('health cannot be fully confirmed');
		expect(target.textContent).toContain('Events (forbidden)');
		expect(target.textContent).not.toContain('No active issues found');

		// Refresh returns 403 -> clears previous snapshot
		const refreshBtn = target.querySelector('button[aria-label="Refresh diagnostics"]') as HTMLButtonElement;
		refreshBtn.click();
		await flushUi(6);

		expect(target.textContent).toContain('Insufficient Kubernetes permissions');
		expect(target.textContent).not.toContain('No issues found in available sources');
	});

	it('renders concise Russian copy, shows unknown node taints when nodes forbidden, and never shows filtered-out details', async () => {
		setLocale('ru');
		vi.spyOn(incidentsApi, 'getIncidents').mockResolvedValue(
			makeSnapshot({
				nodeTaints: [],
				sources: {
					pods: 'ok',
					replicaSets: 'ok',
					deployments: 'ok',
					jobs: 'ok',
					pvcs: 'ok',
					events: 'ok',
					nodes: 'forbidden',
					storageClasses: 'ok'
				}
			})
		);

		instance = mount(Harness, {
			target,
			props: {
				component: IncidentsView,
				initial: { clusterId: 'c1', namespace: 'apps' }
			}
		});
		await flushUi(6);

		expect(target.querySelector('h1')?.textContent).toBe('Проблемы');
		const queueRow = target.querySelector('[data-incident-row="2"]') as HTMLButtonElement;
		queueRow.click();
		await flushUi();
		expect(target.querySelector('.inc-facts-grid')?.textContent).toContain('Неизвестно (нет прав)');
		expect(target.querySelector('.inc-facts-grid')?.textContent).not.toContain('Не обнаружены');

		const input = target.querySelector('input[type="search"]') as HTMLInputElement;
		input.value = 'no-such-owner';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();

		expect(target.textContent).toContain('Совпадений не найдено');
		expect(target.querySelector('.inc-detail-pane')).toBeNull();
	});

	it('distinguishes two groups with the same owner name by opaque id and member hints, disables unresolved owner links, and guards report state on refresh/switch', async () => {
		const dupGroups = [
			{
				id: ID_SHOP,
				ownerResolved: true,
				namespace: 'apps',
				ownerKind: 'Deployment',
				ownerName: 'same-name',
				severity: 'error' as const,
				members: [
					{
						kind: 'Pod' as const,
						name: 'pod-live-owner',
						status: 'CrashLoopBackOff',
						reason: 'BackOff',
						images: ['nginx:1.27'],
						events: []
					}
				]
			},
			{
				id: ID_DUP,
				ownerResolved: false,
				namespace: 'apps',
				ownerKind: 'Deployment',
				ownerName: 'same-name',
				severity: 'error' as const,
				members: [
					{
						kind: 'Pod' as const,
						name: 'pod-orphaned-owner',
						status: 'Failed',
						reason: 'Error',
						images: ['nginx:1.26'],
						events: []
					}
				]
			}
		];

		const hints = duplicateOwnerMemberHints(dupGroups);
		expect(hints.get(ID_SHOP)).toBe('Pod/pod-live-owner');
		expect(hints.get(ID_DUP)).toBe('Pod/pod-orphaned-owner');

		const copyDeferred = createDeferred<void>();
		const writeText = vi.fn().mockReturnValueOnce(copyDeferred.promise);
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText },
			configurable: true
		});

		vi.spyOn(incidentsApi, 'getIncidents')
			.mockResolvedValueOnce(makeSnapshot({ groups: dupGroups }))
			.mockResolvedValueOnce(makeSnapshot({ groups: [dupGroups[0]] }));

		instance = mount(Harness, {
			target,
			props: {
				component: IncidentsView,
				initial: { clusterId: 'c1', namespace: 'apps' }
			}
		});
		await flushUi(6);

		const row0 = target.querySelector('[data-incident-row="0"]') as HTMLButtonElement;
		const row1 = target.querySelector('[data-incident-row="1"]') as HTMLButtonElement;
		expect(row0.textContent).toContain('pod-live-owner');
		expect(row1.textContent).toContain('pod-orphaned-owner');
		expect(row1.textContent).toContain('unverified');
		expect(row0.textContent).not.toContain(ID_SHOP);
		expect(target.querySelector('.inc-detail-title a')?.getAttribute('href')).toBe(
			'/c/c1/resources/deployments/apps/same-name'
		);

		// Select unresolved duplicate -> owner link must be disabled, explanation shown
		row1.click();
		await flushUi();
		expect(target.querySelector('.inc-detail-title a')).toBeNull();
		expect(target.querySelector('.inc-unresolved-note')?.textContent).toContain('link disabled');
		expect(target.querySelector('.inc-member-name')?.textContent).toContain('pod-orphaned-owner');

		// Open report, start async copy, then refresh where row1 disappears -> preview closes and stale copy never marks row0 as Copied
		const reportToggle = [...target.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Ticket report'
		) as HTMLButtonElement;
		reportToggle.click();
		await flushUi();
		expect(target.querySelector('.inc-report-pre')?.textContent).not.toContain(ID_DUP);

		const copyBtn = [...target.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Copy'
		) as HTMLButtonElement;
		copyBtn.click();
		await flushUi();

		const refreshBtn = target.querySelector('button[aria-label="Refresh diagnostics"]') as HTMLButtonElement;
		refreshBtn.click();
		await flushUi(6);

		copyDeferred.resolve(undefined);
		await flushUi();

		expect(target.querySelector('.inc-member-name')?.textContent).toContain('pod-live-owner');
		expect(target.querySelector('.inc-report-pre')).toBeNull();
		expect(target.textContent).not.toContain('Copied');
	});

	it('shows unknown status and hides zero count when all primary sources are unreadable', async () => {
		setLocale('ru');
		vi.spyOn(incidentsApi, 'getIncidents').mockResolvedValue(
			makeSnapshot({
				groups: [],
				sources: {
					pods: 'forbidden',
					replicaSets: 'forbidden',
					deployments: 'forbidden',
					jobs: 'forbidden',
					pvcs: 'forbidden',
					events: 'forbidden',
					nodes: 'forbidden',
					storageClasses: 'forbidden'
				}
			})
		);

		instance = mount(Harness, {
			target,
			props: {
				component: IncidentsView,
				initial: { clusterId: 'c1', namespace: 'apps' }
			}
		});
		await flushUi(6);

		expect(target.querySelector('.page-count-badge')?.textContent?.trim()).toBe('—');
		expect(target.textContent).toContain('Не удалось проверить ресурсы');
		expect(target.textContent).toContain('Pods (нет прав)');
		expect(target.textContent).not.toContain('В доступных источниках проблем не найдено');
		expect(target.textContent).not.toContain('Активных проблем не обнаружено');
	});
});
