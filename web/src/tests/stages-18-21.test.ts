import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';
import Harness from './ComponentHarness.svelte';
import HpaView from '../lib/components/hpa/HpaView.svelte';
import YamlCheckView from '../lib/components/yaml-check/YamlCheckView.svelte';
import SavedViewsBar from '../lib/components/resources/SavedViewsBar.svelte';
import { ApiClientError, api } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as hpaApi from '../lib/api/hpa';
import { getHpa, validateHpaSnapshot, type HpaSnapshot } from '../lib/api/hpa';
import {
	getClusterProtection,
	isClusterProtectedError,
	protectionErrorMessage,
	updateClusterProtection,
	validateClusterProtection
} from '../lib/api/protection';
import * as yamlCheckApi from '../lib/api/yamlCheck';
import {
	checkManifestYaml,
	MAX_YAML_CHECK_BYTES,
	validateYamlCheckResult
} from '../lib/api/yamlCheck';
import {
	buildSavedViewHref,
	bumpSavedViewApplySeq,
	clearSavedViewsForTests,
	deleteResourceView,
	parseSavedViewFromSearch,
	reloadSavedViews,
	savedViewApplySeq,
	savedViewsStore,
	saveResourceView
} from '../lib/stores/savedViews';
import {
	activeClusterProtection,
	clearClusterProtectionCache,
	loadClusterProtection,
	setClusterProtectionCache
} from '../lib/stores/protection';
import { estimateNextRun } from '../lib/resources/cronSchedule';
import { resolveClusterSwitchPath } from '../lib/components/shell/Header.svelte';
import { buildSectionEntries } from '../lib/resources/commandPaletteItems';
import { activeClusterId, availableNamespacesStore } from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const gotoMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock('$app/navigation', () => ({ goto: gotoMock }));

const AS_OF = Date.UTC(2026, 11, 22, 12, 0, 0);

function makeHpa(overrides: Partial<HpaSnapshot> = {}): HpaSnapshot {
	return {
		namespace: 'apps',
		asOf: AS_OF,
		sources: { hpas: 'ok' },
		items: [
			{
				name: 'web-hpa',
				targetKind: 'Deployment',
				targetName: 'web',
				min: 2,
				max: 5,
				current: 5,
				desired: 5,
				lastScaleAt: AS_OF - 60_000,
				metrics: [
					{ type: 'Resource', name: 'cpu', container: '', unit: 'Utilization', current: '85%', target: '70%' },
					{ type: 'Pods', name: 'reqs', container: '', unit: 'AverageValue', current: '', target: '100' }
				],
				conditions: [
					{ type: 'ScalingActive', status: 'False', reason: 'FailedGetResourceMetric' },
					{ type: 'ScalingLimited', status: 'True', reason: 'TooManyReplicas' }
				]
			}
		],
		...overrides
	};
}

async function flushUi(rounds = 4) {
	flushSync();
	for (let i = 0; i < rounds; i += 1) {
		await Promise.resolve();
		await tick();
	}
	flushSync();
}

describe('Stage 17 cronSchedule regressions', () => {
	it('rejects inherited property names as cron macros', () => {
		const now = Date.UTC(2026, 0, 1, 0, 0, 0);
		for (const bad of ['constructor', 'toString', 'valueOf', '__proto__', 'hasOwnProperty']) {
			expect(estimateNextRun(bad, 'UTC', false, now)).toEqual({
				kind: 'unsupported',
				reason: 'syntax'
			});
		}
	});

	it('supports ? wildcard only in dom/dow fields', () => {
		const now = Date.UTC(2026, 11, 22, 10, 0, 0); // Tue
		expect(estimateNextRun('30 12 ? * *', 'UTC', false, now)).toEqual({
			kind: 'ok',
			at: Date.UTC(2026, 11, 22, 12, 30, 0),
			timeZone: 'UTC',
			assumedUtc: false
		});
		expect(estimateNextRun('0 9 23 * ?', 'UTC', false, now)).toEqual({
			kind: 'ok',
			at: Date.UTC(2026, 11, 23, 9, 0, 0),
			timeZone: 'UTC',
			assumedUtc: false
		});
		expect(estimateNextRun('? 12 * * *', 'UTC', false, now)).toEqual({
			kind: 'unsupported',
			reason: 'syntax'
		});
		expect(estimateNextRun('0 ? * * *', 'UTC', false, now)).toEqual({
			kind: 'unsupported',
			reason: 'syntax'
		});
		expect(estimateNextRun('0 12 * ? *', 'UTC', false, now)).toEqual({
			kind: 'unsupported',
			reason: 'syntax'
		});
	});

	it('handles DST spring transition skipping local midnight (America/Havana 2026-03-08 00:00 -> 01:00)', () => {
		// 2026-03-07 23:30 America/Havana (EST UTC-5) = 2026-03-08T04:30:00Z
		const beforeMidnightJump = Date.UTC(2026, 2, 8, 4, 30, 0);
		// 01:00 local exists immediately after jump (2026-03-08T05:00:00Z, EDT UTC-4)
		expect(estimateNextRun('0 1 * * *', 'America/Havana', false, beforeMidnightJump)).toEqual({
			kind: 'ok',
			at: Date.UTC(2026, 2, 8, 5, 0, 0),
			timeZone: 'America/Havana',
			assumedUtc: false
		});
		// 00:00 local does NOT exist on 2026-03-08 -> skips cleanly to 2026-03-09 00:00 EDT (2026-03-09T04:00:00Z)
		expect(estimateNextRun('0 0 * * *', 'America/Havana', false, beforeMidnightJump)).toEqual({
			kind: 'ok',
			at: Date.UTC(2026, 2, 9, 4, 0, 0),
			timeZone: 'America/Havana',
			assumedUtc: false
		});
		// Day jump from 2026-03-07 00:00 EST (2026-03-07T05:00:00Z) targeting 01:00 on March 8 must NOT skip March 8
		expect(estimateNextRun('0 1 8 3 *', 'America/Havana', false, Date.UTC(2026, 2, 7, 5, 0, 0))).toEqual({
			kind: 'ok',
			at: Date.UTC(2026, 2, 8, 5, 0, 0),
			timeZone: 'America/Havana',
			assumedUtc: false
		});
	});
});

describe('Stages 18–21 API clients and stores', () => {
	afterEach(() => {
		vi.restoreAllMocks();
		clearSavedViewsForTests();
		clearClusterProtectionCache();
		resetLocaleForTests();
	});

	it('validates and encodes HPA requests', async () => {
		const spy = vi.spyOn(client, 'request').mockResolvedValueOnce(makeHpa());
		const ctrl = new AbortController();
		const res = await getHpa('c/1', 'apps', ctrl.signal);
		expect(spy).toHaveBeenCalledWith('/api/v1/clusters/c%2F1/hpa?namespace=apps', { signal: ctrl.signal });
		expect(res.items[0].name).toBe('web-hpa');
		await expect(getHpa('c1', '*', ctrl.signal)).rejects.toThrow(ApiClientError);
		expect(() =>
			validateHpaSnapshot(
				{ ...makeHpa(), items: [{ ...makeHpa().items[0], metrics: [{ type: 'Resource', name: 'cpu', container: '', unit: 'Bogus', current: '', target: '' }] }] },
				'apps'
			)
		).toThrow(ApiClientError);
	});

	it('saves strictly allowlisted views, round-trips share URLs, and deletes', () => {
		const mem = new Map<string, string>();
		vi.stubGlobal('localStorage', {
			getItem: (k: string) => mem.get(k) ?? null,
			setItem: (k: string, v: string) => { mem.set(k, v); },
			removeItem: (k: string) => { mem.delete(k); }
		});
		const saved = saveResourceView({
			name: 'Failing pods',
			clusterId: 'prod-1',
			resource: 'pods',
			namespace: 'apps',
			searchQuery: 'web',
			sortColumn: 'restarts',
			sortDirection: 'desc',
			statusFilter: 'error',
			...({ secret: 'must-drop', yaml: 'apiVersion: v1' } as any)
		})!;
		expect('secret' in saved).toBe(false);
		expect('yaml' in saved).toBe(false);

		const href = buildSavedViewHref(saved);
		expect(href).toBe('/c/prod-1/resources/pods?sv=1&ns=apps&svq=web&svs=restarts&svd=desc&svf=error');
		const parsed = parseSavedViewFromSearch(new URL(`http://localhost${href}`).searchParams);
		expect(parsed).toEqual({
			searchQuery: 'web',
			sortColumn: 'restarts',
			sortDirection: 'desc',
			statusFilter: 'error'
		});

		// Empty saved view emits sv=1 and explicitly resets all fields (never leaves stale filters).
		const emptyView = saveResourceView({
			name: 'All clean',
			clusterId: 'prod-1',
			resource: 'pods',
			namespace: 'apps',
			searchQuery: '',
			sortColumn: '',
			sortDirection: 'asc',
			statusFilter: ''
		})!;
		const emptyHref = buildSavedViewHref(emptyView);
		expect(emptyHref).toBe('/c/prod-1/resources/pods?sv=1&ns=apps');
		expect(parseSavedViewFromSearch(new URL(`http://localhost${emptyHref}`).searchParams)).toEqual({
			searchQuery: '',
			sortColumn: '',
			sortDirection: 'asc',
			statusFilter: ''
		});

		// Partial view (only svq) explicitly resets omitted statusFilter and sortColumn.
		expect(
			parseSavedViewFromSearch(new URL('http://localhost/c/prod-1/resources/pods?sv=1&svq=api').searchParams)
		).toEqual({
			searchQuery: 'api',
			sortColumn: '',
			sortDirection: 'asc',
			statusFilter: ''
		});

		const seqBefore = get(savedViewApplySeq);
		expect(bumpSavedViewApplySeq()).toBe(seqBefore + 1);

		reloadSavedViews();
		expect(get(savedViewsStore)).toHaveLength(2);
		deleteResourceView(saved.id);
		deleteResourceView(emptyView.id);
		expect(get(savedViewsStore)).toHaveLength(0);
		vi.unstubAllGlobals();
	});

	it('invalidates late in-flight protection GET reads when a newer save updates cache', async () => {
		let resolveLate!: (v: unknown) => void;
		vi.spyOn(client, 'request').mockReturnValueOnce(
			new Promise((res) => {
				resolveLate = res;
			})
		);
		activeClusterId.set('c-race');
		const pendingRead = loadClusterProtection('c-race');
		setClusterProtectionCache('c-race', { environment: 'production', protected: true });
		resolveLate({ environment: 'development', protected: false });
		await pendingRead;
		expect(get(activeClusterProtection)).toEqual({ environment: 'production', protected: true });
	});

	it('validates protection API, CSRF PUT, error messages, and active store', async () => {
		const reqSpy = vi
			.spyOn(client, 'request')
			.mockResolvedValueOnce({ environment: 'production', protected: true })
			.mockResolvedValueOnce({ environment: 'staging', protected: false });

		const got = await getClusterProtection('c1');
		expect(got).toEqual({ environment: 'production', protected: true });
		const put = await updateClusterProtection('c1', { environment: 'staging', protected: false });
		expect(put).toEqual({ environment: 'staging', protected: false });
		expect(reqSpy).toHaveBeenNthCalledWith(
			2,
			'/api/v1/clusters/c1/protection',
			expect.objectContaining({ method: 'PUT' }),
			true
		);

		expect(() => validateClusterProtection({ environment: 'prod', protected: true })).toThrow(ApiClientError);
		const err = new ApiClientError(403, 'CLUSTER_PROTECTED', 'blocked');
		expect(isClusterProtectedError(err)).toBe(true);
		setLocale('ru');
		expect(protectionErrorMessage(err)).toContain('Кластер защищён');

		activeClusterId.set('c1');
		setClusterProtectionCache('c1', { environment: 'production', protected: true });
		expect(get(activeClusterProtection)).toEqual({ environment: 'production', protected: true });
	});

	it('validates YAML check size limit, CSRF POST, and discovery results', async () => {
		const ctrl = new AbortController();
		await expect(checkManifestYaml('c1', '', ctrl.signal)).rejects.toThrow(ApiClientError);
		await expect(
			checkManifestYaml('c1', 'a'.repeat(MAX_YAML_CHECK_BYTES + 1), ctrl.signal)
		).rejects.toThrow(ApiClientError);

		const reqSpy = vi.spyOn(client, 'request').mockResolvedValueOnce({
			apiVersion: 'extensions/v1beta1',
			kind: 'Ingress',
			status: 'missing',
			alternatives: ['networking.k8s.io/v1']
		});
		const res = await checkManifestYaml('c1', 'apiVersion: extensions/v1beta1\nkind: Ingress', ctrl.signal);
		expect(res.alternatives).toEqual(['networking.k8s.io/v1']);
		expect(reqSpy).toHaveBeenCalledWith(
			'/api/v1/clusters/c1/yaml-check',
			expect.objectContaining({ method: 'POST' }),
			true
		);
		expect(() => validateYamlCheckResult({ apiVersion: 'v1', kind: 'Pod', status: 'deprecated', alternatives: [] })).toThrow(ApiClientError);

		expect(resolveClusterSwitchPath('c2', '/c/c1/hpa')).toBe('/c/c2/hpa');
		expect(resolveClusterSwitchPath('c2', '/c/c1/yaml-check')).toBe('/c/c2/yaml-check');
		const entries = buildSectionEntries('c1', false, 'en');
		expect(entries.find((e) => e.id === 'section:c1:hpa')?.href).toBe('/c/c1/hpa');
		expect(entries.find((e) => e.id === 'section:c1:yaml-check')?.href).toBe('/c/c1/yaml-check');
	});
});

describe('HpaView, YamlCheckView, and SavedViewsBar components', () => {
	let target: HTMLDivElement;
	let instance: Record<string, any> | null = null;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.appendChild(target);
		gotoMock.mockClear();
		clearSavedViewsForTests();
		setLocale('en');
		activeClusterId.set(null);
		availableNamespacesStore.set([]);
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

	it('HpaView distinguishes unavailable metrics, ScalingDisabled, ScalingLimited, and at-max replicas, and clears on 403', async () => {
		vi.spyOn(hpaApi, 'getHpa')
			.mockResolvedValueOnce(
				makeHpa({
					items: [
						makeHpa().items[0],
						{
							name: 'disabled-at-max',
							targetKind: 'Deployment',
							targetName: 'worker',
							min: 1,
							max: 4,
							current: 4,
							desired: 4,
							lastScaleAt: 0,
							metrics: [
								{ type: 'Resource', name: 'cpu', container: '', unit: 'Utilization', current: '50%', target: '80%' }
							],
							conditions: [{ type: 'ScalingActive', status: 'False', reason: 'ScalingDisabled' }]
						}
					]
				})
			)
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'denied'));

		instance = mount(Harness, {
			target,
			props: { component: HpaView, initial: { clusterId: 'c1', namespace: 'apps' } }
		});
		await flushUi(6);

		const cards = [...target.querySelectorAll('.hpa-item')];
		const disabledCard = cards.find((c) => c.textContent?.includes('disabled-at-max'))!;
		const limitedCard = cards.find((c) => c.textContent?.includes('web-hpa'))!;

		expect(limitedCard.textContent).toContain('No observed metric');
		expect(limitedCard.textContent).toContain('Scaling limited');
		expect(disabledCard.textContent).toContain('Scaling inactive');
		expect(disabledCard.textContent).toContain('At max replicas');
		expect(disabledCard.textContent).not.toContain('No observed metric');
		expect(disabledCard.textContent).not.toContain('Scaling limited');
		expect(target.querySelector('a[href="/c/c1/resources/deployments/apps/web"]')).toBeTruthy();

		(target.querySelector('button[aria-label="Refresh HPA"]') as HTMLButtonElement).click();
		await flushUi(6);
		expect(target.textContent).toContain('Insufficient Kubernetes permissions');
		expect(target.textContent).not.toContain('web-hpa');
	});

	it('YamlCheckView checks manifest, shows alternatives, invalidates stale result/in-flight check on edit, and discards on cluster switch', async () => {
		let resolveLate!: (v: yamlCheckApi.YamlCheckResult) => void;
		const signals: AbortSignal[] = [];
		vi.spyOn(yamlCheckApi, 'checkManifestYaml')
			.mockImplementationOnce((_c, _y, sig) => {
				signals.push(sig);
				return Promise.resolve({
					apiVersion: 'apps/v1beta1',
					kind: 'Deployment',
					status: 'missing',
					alternatives: ['apps/v1']
				});
			})
			.mockImplementationOnce((_c, _y, sig) => {
				signals.push(sig);
				return new Promise((res) => {
					resolveLate = res;
				});
			});

		instance = mount(Harness, {
			target,
			props: { component: YamlCheckView, initial: { clusterId: 'c1' } }
		});
		await flushUi();

		const ta = target.querySelector('textarea') as HTMLTextAreaElement;
		ta.value = 'apiVersion: apps/v1beta1\nkind: Deployment';
		ta.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();

		(target.querySelector('button[type="submit"]') as HTMLButtonElement).click();
		await flushUi(4);

		expect(target.textContent).toContain('Missing in discovery');
		expect(target.textContent).toContain('apps/v1');
		expect(target.textContent).toContain('stays in the local app');

		// Editing textarea immediately clears stale result
		ta.value = 'apiVersion: apps/v1\nkind: Deployment';
		ta.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		expect(target.textContent).not.toContain('Missing in discovery');

		// Editing while request is in flight aborts and ignores late result
		(target.querySelector('button[type="submit"]') as HTMLButtonElement).click();
		await flushUi();
		ta.value = 'apiVersion: v1\nkind: Pod';
		ta.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		expect(signals[1].aborted).toBe(true);
		resolveLate({ apiVersion: 'apps/v1', kind: 'Deployment', status: 'available', alternatives: [] });
		await flushUi(4);
		expect(target.textContent).not.toContain('Available in discovery');

		// Switch cluster -> textarea & result discarded immediately
		(instance as any).update({ clusterId: 'c2' });
		await flushUi();
		expect((target.querySelector('textarea') as HTMLTextAreaElement).value).toBe('');
		expect(target.textContent).not.toContain('Missing in discovery');
	});

	it('SavedViewsBar saves, shares safely, reports storage failure honestly, and deletes views', async () => {
		const mem = new Map<string, string>();
		vi.stubGlobal('localStorage', {
			getItem: (k: string) => mem.get(k) ?? null,
			setItem: (k: string, v: string) => { mem.set(k, v); },
			removeItem: (k: string) => { mem.delete(k); }
		});
		const onApply = vi.fn();
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText: vi.fn().mockRejectedValueOnce(new Error('nope')) },
			configurable: true
		});

		instance = mount(SavedViewsBar, {
			target,
			props: {
				clusterId: 'c1',
				resource: 'pods',
				namespace: 'apps',
				captureCurrentView: () => ({
					searchQuery: 'api',
					sortColumn: 'name',
					sortDirection: 'asc',
					hiddenColumns: {},
					statusFilter: 'error',
					scrollTop: 0,
					scrollLeft: 0,
					focusedRow: ''
				}),
				onApplyView: onApply
			}
		});
		await flushUi();

		(target.querySelector('.sv-toggle') as HTMLButtonElement).click();
		await flushUi();
		const input = target.querySelector('.sv-input') as HTMLInputElement;
		input.value = 'API errors';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		(target.querySelector('.sv-save-btn') as HTMLButtonElement).click();
		await flushUi();

		expect(target.textContent).toContain('API errors');
		(target.querySelector('button[aria-label="Copy link for API errors"]') as HTMLButtonElement).click();
		await flushUi();
		expect(target.textContent).toContain('Failed to copy URL');

		(target.querySelector('.sv-apply') as HTMLButtonElement).click();
		expect(onApply).toHaveBeenCalledTimes(1);

		(target.querySelector('button[aria-label="Delete view API errors"]') as HTMLButtonElement).click();
		await flushUi();
		expect(target.textContent).not.toContain('API errors');

		// Storage quota error returns failure and never claims success
		vi.stubGlobal('localStorage', {
			getItem: () => null,
			setItem: () => { throw new Error('QuotaExceededError'); },
			removeItem: () => {}
		});
		(target.querySelector('.sv-toggle') as HTMLButtonElement).click();
		await flushUi();
		const failInput = target.querySelector('.sv-input') as HTMLInputElement;
		failInput.value = 'Will fail';
		failInput.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		(target.querySelector('.sv-save-btn') as HTMLButtonElement).click();
		await flushUi();
		expect(target.textContent).toContain('Could not save view');
		expect(target.textContent).not.toContain('View saved');
		expect(get(savedViewsStore)).toHaveLength(0);
		vi.unstubAllGlobals();
	});
});
