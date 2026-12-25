import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import BudgetView from '../lib/components/budget/BudgetView.svelte';
import UsageView from '../lib/components/usage/UsageView.svelte';
import SchedulesView from '../lib/components/schedules/SchedulesView.svelte';
import { ApiClientError, api } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as budgetApi from '../lib/api/budget';
import * as usageApi from '../lib/api/usage';
import * as schedulesApi from '../lib/api/schedules';
import { getBudget, validateBudgetSnapshot, type BudgetSnapshot } from '../lib/api/budget';
import { getUsage, validateUsageSnapshot, type UsageSnapshot } from '../lib/api/usage';
import { getSchedules, validateSchedulesSnapshot, type SchedulesSnapshot } from '../lib/api/schedules';
import { estimateNextRun } from '../lib/resources/cronSchedule';
import { filterAndSortWorkloads, formatCpuMilli, formatMemoryBytes } from '../lib/resources/budgetModel';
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

const AS_OF = Date.UTC(2026, 11, 22, 10, 0, 0);

function makeBudget(overrides: Partial<BudgetSnapshot> = {}): BudgetSnapshot {
	return {
		namespace: 'apps',
		asOf: AS_OF,
		sources: { quotas: 'ok', limits: 'ok', pods: 'ok', replicaSets: 'ok' },
		quotas: [
			{
				name: 'compute-quota',
				scopes: ['NotTerminating'],
				resources: [{ name: 'requests.cpu', used: '5', hard: '4', remaining: '-1' }]
			},
			{
				name: 'overlap-quota',
				scopes: [],
				resources: [{ name: 'requests.cpu', used: '5', hard: '8', remaining: '3' }]
			}
		],
		limits: [
			{
				name: 'defaults',
				type: 'Container',
				resource: 'cpu',
				min: '50m',
				max: '2',
				defaultRequest: '100m',
				defaultLimit: '500m',
				maxRatio: ''
			}
		],
		workloads: [
			{ kind: 'Deployment', name: 'web', pods: 2, cpuMilli: 500, memoryBytes: 512 * 1024 * 1024, missingCPU: 0, missingMemory: 1 },
			{ kind: 'StatefulSet', name: 'db', pods: 1, cpuMilli: 1500, memoryBytes: 2 * 1024 * 1024 * 1024, missingCPU: 1, missingMemory: 0 }
		],
		...overrides
	};
}

function makeUsage(overrides: Partial<UsageSnapshot> = {}): UsageSnapshot {
	return {
		namespace: 'apps',
		asOf: AS_OF,
		kind: 'secrets',
		name: 'db-creds',
		sources: {
			pods: 'ok',
			deployments: 'ok',
			replicasets: 'ok',
			statefulsets: 'ok',
			daemonsets: 'ok',
			jobs: 'ok',
			cronjobs: 'ok'
		},
		usages: [
			{ kind: 'deployments', name: 'api', locations: ['envFrom', 'volumes.secret'] },
			{ kind: 'cronjobs', name: 'backup', locations: ['imagePullSecrets'] }
		],
		...overrides
	};
}

function makeSchedules(overrides: Partial<SchedulesSnapshot> = {}): SchedulesSnapshot {
	return {
		namespace: 'apps',
		asOf: AS_OF,
		sources: { cronjobs: 'ok', jobs: 'ok', pods: 'ok' },
		cronJobs: [
			{
				name: 'nightly-tz',
				schedule: '0 9 * * *',
				timeZone: 'Europe/Moscow',
				suspended: false,
				lastScheduleAt: AS_OF - 86_400_000,
				lastSuccessfulAt: AS_OF - 86_300_000,
				concurrencyPolicy: 'Forbid',
				jobs: [
					{
						name: 'nightly-tz-289',
						status: 'Failed',
						startedAt: AS_OF - 3_600_000,
						finishedAt: AS_OF - 3_500_000,
						pods: ['nightly-tz-289-abc']
					}
				]
			},
			{
				name: 'paused-job',
				schedule: '*/15 * * * *',
				timeZone: '',
				suspended: true,
				lastScheduleAt: 0,
				lastSuccessfulAt: 0,
				concurrencyPolicy: 'Allow',
				jobs: []
			},
			{
				name: 'utc-assumed',
				schedule: '30 12 * * *',
				timeZone: '',
				suspended: false,
				lastScheduleAt: 0,
				lastSuccessfulAt: 0,
				concurrencyPolicy: 'Allow',
				jobs: []
			},
			{
				name: 'weird-cron',
				schedule: '@every 5m',
				timeZone: 'UTC',
				suspended: false,
				lastScheduleAt: 0,
				lastSuccessfulAt: 0,
				concurrencyPolicy: 'Allow',
				jobs: []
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

describe('budget, usage, schedules API validation & helpers', () => {
	afterEach(() => {
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('validates budget/usage/schedules payloads strictly and encodes query params', async () => {
		const reqSpy = vi
			.spyOn(client, 'request')
			.mockResolvedValueOnce(makeBudget())
			.mockResolvedValueOnce(makeUsage())
			.mockResolvedValueOnce(makeSchedules());
		const ctrl = new AbortController();

		await getBudget('c/1', 'apps', ctrl.signal);
		await getUsage('c/1', 'apps', 'secrets', 'db-creds', ctrl.signal);
		await getSchedules('c/1', 'apps', ctrl.signal);

		expect(reqSpy).toHaveBeenNthCalledWith(1, '/api/v1/clusters/c%2F1/budget?namespace=apps', { signal: ctrl.signal });
		expect(reqSpy).toHaveBeenNthCalledWith(2, '/api/v1/clusters/c%2F1/usage?namespace=apps&kind=secrets&name=db-creds', { signal: ctrl.signal });
		expect(reqSpy).toHaveBeenNthCalledWith(3, '/api/v1/clusters/c%2F1/schedules?namespace=apps', { signal: ctrl.signal });

		await expect(getBudget('c1', '*', ctrl.signal)).rejects.toThrow(ApiClientError);
		await expect(getUsage('c1', 'apps', 'pods', 'x', ctrl.signal)).rejects.toThrow(ApiClientError);
		await expect(getSchedules('c1', '', ctrl.signal)).rejects.toThrow(ApiClientError);

		expect(() => validateBudgetSnapshot({ ...makeBudget(), quotas: null }, 'apps')).toThrow(ApiClientError);
		expect(() => validateUsageSnapshot({ ...makeUsage(), kind: 'configmaps' }, 'apps', 'secrets', 'db-creds')).toThrow(ApiClientError);
		expect(() =>
			validateSchedulesSnapshot(
				{ ...makeSchedules(), cronJobs: [{ ...makeSchedules().cronJobs[0], jobs: [{ name: 'j', status: 'Bogus', startedAt: 0, finishedAt: 0, pods: [] }] }] },
				'apps'
			)
		).toThrow(ApiClientError);
	});

	it('sorts budget workloads and formats CPU/memory', () => {
		const wl = makeBudget().workloads;
		expect(filterAndSortWorkloads(wl, '', 'cpu', 'desc').map((w) => w.name)).toEqual(['db', 'web']);
		expect(filterAndSortWorkloads(wl, '', 'cpu', 'asc').map((w) => w.name)).toEqual(['web', 'db']);
		expect(formatCpuMilli(1500)).toBe('1.5');
		expect(formatCpuMilli(500)).toBe('500m');
		expect(formatMemoryBytes(2 * 1024 * 1024 * 1024)).toBe('2 GiB');
	});

	it('estimates cron next run with IANA tz, explicit UTC assumption, suspend, and unsupported state', () => {
		const now = Date.UTC(2026, 11, 22, 10, 0, 0);
		// 0 9 * * * in Europe/Moscow (UTC+3) -> 06:00 UTC next day (Dec 23)
		const msk = estimateNextRun('0 9 * * *', 'Europe/Moscow', false, now);
		expect(msk).toEqual({
			kind: 'ok',
			at: Date.UTC(2026, 11, 23, 6, 0, 0),
			timeZone: 'Europe/Moscow',
			assumedUtc: false
		});

		const utcAssumed = estimateNextRun('30 12 * * *', '', false, now);
		expect(utcAssumed).toEqual({
			kind: 'ok',
			at: Date.UTC(2026, 11, 22, 12, 30, 0),
			timeZone: 'UTC',
			assumedUtc: true
		});

		expect(estimateNextRun('*/15 * * * *', 'UTC', true, now)).toEqual({ kind: 'suspended' });
		expect(estimateNextRun('@every 5m', 'UTC', false, now)).toEqual({ kind: 'unsupported', reason: 'syntax' });
		expect(estimateNextRun('0 0 * * *', 'Mars/Phobos', false, now)).toEqual({ kind: 'unsupported', reason: 'invalid-timezone' });
		expect(estimateNextRun('0 0 31 2 *', 'UTC', false, now)).toEqual({ kind: 'unsupported', reason: 'no-match' });
		// Leap-year 29 Feb 2028
		const leap = estimateNextRun('0 0 29 2 *', 'UTC', false, Date.UTC(2026, 0, 1, 0, 0, 0));
		expect(leap).toEqual({ kind: 'ok', at: Date.UTC(2028, 1, 29, 0, 0, 0), timeZone: 'UTC', assumedUtc: false });
	});

	it('wires Header scope resets, cluster switch paths, and command palette entries', () => {
		expect(resolveClusterSwitchPath('c2', '/c/c1/budget')).toBe('/c/c2/budget');
		expect(resolveClusterSwitchPath('c2', '/c/c1/usage')).toBe('/c/c2/usage');
		expect(resolveClusterSwitchPath('c2', '/c/c1/schedules')).toBe('/c/c2/schedules');
		expect(
			resolveNamespaceChangePath('http://localhost/c/c1/usage?ns=apps&kind=secrets&name=db', 'prod')
		).toBe('/c/c1/usage?ns=prod');
		const entries = buildSectionEntries('c1', false, 'en');
		expect(entries.find((e) => e.id === 'section:c1:budget')?.href).toBe('/c/c1/budget');
		expect(entries.find((e) => e.id === 'section:c1:usage')?.href).toBe('/c/c1/usage');
		expect(entries.find((e) => e.id === 'section:c1:schedules')?.href).toBe('/c/c1/schedules');
	});
});

describe('BudgetView, UsageView, and SchedulesView components', () => {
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
			items: [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps', uid: 'ns-1', resourceVersion: '1' } }],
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

	it('BudgetView keeps overlapping quotas separate, shows negative remaining, sorts workloads, and clears on 403', async () => {
		vi.spyOn(budgetApi, 'getBudget')
			.mockResolvedValueOnce(makeBudget())
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'denied'));

		instance = mount(Harness, {
			target,
			props: { component: BudgetView, initial: { clusterId: 'c1', namespace: 'apps' } }
		});
		await flushUi(6);

		expect(target.textContent).toContain('compute-quota');
		expect(target.textContent).toContain('overlap-quota');
		expect(target.querySelector('.tone-error')?.textContent?.trim()).toBe('-1');
		expect(target.querySelector('a[href="/c/c1/resources/deployments/apps/web"]')).toBeTruthy();

		// Sort by pods descending -> web (2) first
		const podsSort = [...target.querySelectorAll('.sort-btn')].find((b) => b.textContent?.includes('Pods')) as HTMLButtonElement;
		podsSort.click();
		await flushUi();
		expect(target.querySelectorAll('.bg-section:last-of-type tbody tr')[0].textContent).toContain('web');

		// Refresh 403 clears snapshot
		(target.querySelector('button[aria-label="Refresh budget"]') as HTMLButtonElement).click();
		await flushUi(6);
		expect(target.textContent).toContain('Insufficient Kubernetes permissions');
		expect(target.textContent).not.toContain('compute-quota');
	});

	it('BudgetView renders duplicate kind:name workloads as distinct rows without ambiguous links', async () => {
		vi.spyOn(budgetApi, 'getBudget').mockResolvedValue(
			makeBudget({
				workloads: [
					{ kind: 'Deployment', name: 'recreated', pods: 1, cpuMilli: 250, memoryBytes: 128 * 1024 * 1024, missingCPU: 0, missingMemory: 0 },
					{ kind: 'Deployment', name: 'recreated', pods: 2, cpuMilli: 500, memoryBytes: 256 * 1024 * 1024, missingCPU: 0, missingMemory: 1 }
				]
			})
		);

		instance = mount(Harness, {
			target,
			props: { component: BudgetView, initial: { clusterId: 'c1', namespace: 'apps' } }
		});
		await flushUi(6);

		const rows = [...target.querySelectorAll('.bg-section:last-of-type tbody tr')];
		expect(rows).toHaveLength(2);
		expect(rows[0].textContent).toContain('multiple owners');
		expect(rows[1].textContent).toContain('multiple owners');
		expect(target.querySelector('a[href="/c/c1/resources/deployments/apps/recreated"]')).toBeNull();
	});

	it('UsageView renders locations/links, avoids false unused on partial sources, and aborts stale scope fetch', async () => {
		const d1 = createDeferred<UsageSnapshot>();
		const d2 = createDeferred<UsageSnapshot>();
		const signals: AbortSignal[] = [];

		vi.spyOn(usageApi, 'getUsage')
			.mockImplementationOnce((_c, _ns, _k, _n, sig) => {
				signals.push(sig);
				return d1.promise;
			})
			.mockImplementationOnce((_c, _ns, _k, _n, sig) => {
				signals.push(sig);
				return d2.promise;
			});

		instance = mount(Harness, {
			target,
			props: { component: UsageView, initial: { clusterId: 'c1', namespace: 'apps', kind: 'secrets', name: 'db-creds' } }
		});
		await flushUi();

		(instance as any).update({ name: 'other-secret' });
		await flushUi();
		expect(signals[0].aborted).toBe(true);

		d1.resolve(makeUsage());
		d2.resolve(
			makeUsage({
				name: 'other-secret',
				usages: [],
				sources: {
					pods: 'ok',
					deployments: 'forbidden',
					replicasets: 'ok',
					statefulsets: 'ok',
					daemonsets: 'ok',
					jobs: 'ok',
					cronjobs: 'ok'
				}
			})
		);
		await flushUi(6);

		expect(target.textContent).toContain('No references found in readable workloads');
		expect(target.textContent).toContain('cannot be confirmed unused');
		expect(target.textContent).toContain('Deployments (forbidden)');
	});

	it('SchedulesView shows IANA next run, explicit UTC assumption, suspended, unsupported, and Job/Pod/Logs links', async () => {
		setLocale('ru');
		vi.spyOn(schedulesApi, 'getSchedules').mockResolvedValue(makeSchedules());

		instance = mount(Harness, {
			target,
			props: { component: SchedulesView, initial: { clusterId: 'c1', namespace: 'apps' } }
		});
		await flushUi(6);

		expect(target.querySelector('h1')?.textContent).toBe('Расписания');
		const text = target.textContent || '';
		expect(text).toContain('Europe/Moscow');
		expect(text).toContain('оценка в UTC');
		expect(text).toContain('Приостановлен');
		expect(text).toContain('Не поддерживается');
		expect(target.querySelector('a[href="/c/c1/resources/jobs/apps/nightly-tz-289"]')).toBeTruthy();
		expect(target.querySelector('a[href="/c/c1/resources/pods/apps/nightly-tz-289-abc"]')).toBeTruthy();
		expect(target.querySelector('a[href="/c/c1/resources/pods/apps/nightly-tz-289-abc?tab=logs"]')).toBeTruthy();
	});
});
