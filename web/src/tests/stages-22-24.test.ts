import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import ResilienceView from '../lib/components/resilience/ResilienceView.svelte';
import MaintenanceView from '../lib/components/maintenance/MaintenanceView.svelte';
import PolicyTraceView from '../lib/components/policy-trace/PolicyTraceView.svelte';
import { ApiClientError, api } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as resilienceApi from '../lib/api/resilience';
import { getResilience, validateResilienceSnapshot, type ResilienceSnapshot } from '../lib/api/resilience';
import * as maintenanceApi from '../lib/api/maintenance';
import { getMaintenance, validateMaintenanceSnapshot, type MaintenanceSnapshot } from '../lib/api/maintenance';
import * as policyTraceApi from '../lib/api/policyTrace';
import {
	getPolicyTrace,
	isValidTracePort,
	validatePolicyTraceSnapshot,
	type PolicyTraceSnapshot
} from '../lib/api/policyTrace';
import { resolveClusterSwitchPath } from '../lib/components/shell/Header.svelte';
import { buildSectionEntries } from '../lib/resources/commandPaletteItems';
import { activeClusterId, availableNamespacesStore } from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const gotoMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock('$app/navigation', () => ({ goto: gotoMock }));

const AS_OF = Date.UTC(2026, 11, 22, 18, 0, 0);

function makeResilience(overrides: Partial<ResilienceSnapshot> = {}): ResilienceSnapshot {
	return {
		namespace: 'apps',
		asOf: AS_OF,
		sources: { deployments: 'ok', statefulsets: 'ok', replicasets: 'ok', pods: 'ok' },
		items: [
			{
				kind: 'Deployment',
				name: 'rel-api',
				desired: 2,
				ready: 2,
				missingReadiness: ['api'],
				pods: [
					{ name: 'rel-api-a', nodeName: 'node-worker-1', ready: true },
					{ name: 'rel-api-b', nodeName: 'node-worker-1', ready: true }
				]
			},
			{
				kind: 'Deployment',
				name: 'singleton',
				desired: 1,
				ready: 1,
				missingReadiness: [],
				pods: [{ name: 'singleton-a', nodeName: '', ready: true }]
			},
			{
				kind: 'StatefulSet',
				name: 'parked',
				desired: 0,
				ready: 0,
				missingReadiness: [],
				pods: []
			}
		],
		...overrides
	};
}

function makeMaintenance(overrides: Partial<MaintenanceSnapshot> = {}): MaintenanceSnapshot {
	return {
		node: 'node-worker-1',
		asOf: AS_OF,
		sources: {
			pods: 'ok',
			pdbs: 'ok',
			pvcs: 'ok',
			pvs: 'ok',
			replicasets: 'ok',
			deployments: 'ok',
			statefulsets: 'ok'
		},
		pods: [
			{
				namespace: 'apps',
				name: 'rel-api-a',
				ownerKind: 'Deployment',
				ownerName: 'rel-api',
				replicas: null,
				pdbs: [
					{ name: 'rel-pdb', disruptionsAllowed: 0 },
					{ name: 'stale-pdb', disruptionsAllowed: null }
				],
				localVolumes: ['scratch'],
				storageUnknown: true
			}
		],
		...overrides
	};
}

function makePolicyTrace(overrides: Partial<PolicyTraceSnapshot> = {}): PolicyTraceSnapshot {
	return {
		asOf: AS_OF,
		fromNamespace: 'apps',
		fromPod: 'rel-client',
		toNamespace: 'apps',
		toPod: 'rel-server',
		port: 443,
		sources: { pods: 'ok', namespaces: 'ok', policies: 'ok' },
		egress: {
			status: 'matched',
			policies: [{ name: 'allow-egress', matchedRules: [1], unknownRules: [2] }]
		},
		ingress: {
			status: 'unknown',
			policies: [{ name: 'allow-ingress', matchedRules: [], unknownRules: [1] }]
		},
		...overrides
	};
}

function createDeferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (r?: unknown) => void;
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

describe('Stages 22–24 API validation and routing helpers', () => {
	afterEach(() => {
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('validates and encodes resilience, maintenance, and policy-trace requests', async () => {
		const reqSpy = vi
			.spyOn(client, 'request')
			.mockResolvedValueOnce(makeResilience())
			.mockResolvedValueOnce(makeMaintenance())
			.mockResolvedValueOnce(makePolicyTrace());
		const ctrl = new AbortController();

		await getResilience('c/1', 'apps', ctrl.signal);
		await getMaintenance('c/1', 'node-worker-1', ctrl.signal);
		await getPolicyTrace(
			'c/1',
			{ fromNamespace: 'apps', fromPod: 'rel-client', toNamespace: 'apps', toPod: 'rel-server', port: 443 },
			ctrl.signal
		);

		expect(reqSpy).toHaveBeenNthCalledWith(1, '/api/v1/clusters/c%2F1/resilience?namespace=apps', { signal: ctrl.signal });
		expect(reqSpy).toHaveBeenNthCalledWith(2, '/api/v1/clusters/c%2F1/maintenance?node=node-worker-1', { signal: ctrl.signal });
		expect(reqSpy).toHaveBeenNthCalledWith(
			3,
			'/api/v1/clusters/c%2F1/policy-trace?fromNamespace=apps&fromPod=rel-client&toNamespace=apps&toPod=rel-server&port=443',
			{ signal: ctrl.signal }
		);

		expect(isValidTracePort('443')).toBe(443);
		expect(isValidTracePort('0')).toBeNull();
		expect(isValidTracePort('70000')).toBeNull();
		await expect(getResilience('c1', '*', ctrl.signal)).rejects.toThrow(ApiClientError);
		await expect(getMaintenance('c1', 'bad/node', ctrl.signal)).rejects.toThrow(ApiClientError);
		expect(() => validateResilienceSnapshot({ ...makeResilience(), items: null }, 'apps')).toThrow(ApiClientError);
		expect(() => validateMaintenanceSnapshot({ ...makeMaintenance(), node: 'other' }, 'node-worker-1')).toThrow(ApiClientError);
		expect(() =>
			validatePolicyTraceSnapshot(
				{ ...makePolicyTrace(), egress: { status: 'matched', policies: [{ name: 'p', matchedRules: [0], unknownRules: [] }] } },
				{ fromNamespace: 'apps', fromPod: 'rel-client', toNamespace: 'apps', toPod: 'rel-server', port: 443 }
			)
		).toThrow(ApiClientError);

		expect(resolveClusterSwitchPath('c2', '/c/c1/resilience')).toBe('/c/c2/resilience');
		expect(resolveClusterSwitchPath('c2', '/c/c1/maintenance')).toBe('/c/c2/maintenance');
		expect(resolveClusterSwitchPath('c2', '/c/c1/policy-trace')).toBe('/c/c2/policy-trace');
		const entries = buildSectionEntries('c1', false, 'en');
		expect(entries.find((e) => e.id === 'section:c1:resilience')?.href).toBe('/c/c1/resilience');
		expect(entries.find((e) => e.id === 'section:c1:maintenance')?.href).toBe('/c/c1/maintenance');
		expect(entries.find((e) => e.id === 'section:c1:policy-trace')?.href).toBe('/c/c1/policy-trace');
	});
});

describe('ResilienceView, MaintenanceView, and PolicyTraceView components', () => {
	let target: HTMLDivElement;
	let instance: Record<string, any> | null = null;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.appendChild(target);
		gotoMock.mockClear();
		setLocale('en');
		activeClusterId.set(null);
		availableNamespacesStore.set([]);
		vi.spyOn(api, 'getAllResources').mockResolvedValue({
			items: [{ apiVersion: 'v1', kind: 'Node', metadata: { name: 'node-worker-1', uid: 'n1', resourceVersion: '1' } }],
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

	it('ResilienceView highlights desired=1, colocated replicas, unscheduled, missing readinessProbe, scaled-to-0, and clears on 403', async () => {
		vi.spyOn(resilienceApi, 'getResilience')
			.mockResolvedValueOnce(makeResilience())
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'denied'));

		instance = mount(Harness, {
			target,
			props: { component: ResilienceView, initial: { clusterId: 'c1', namespace: 'apps' } }
		});
		await flushUi(6);

		const text = target.textContent || '';
		expect(text).toContain('Colocated: node-worker-1');
		expect(text).toContain('No readinessProbe: api');
		expect(text).toContain('Single replica (desired=1)');
		expect(text).toContain('Unscheduled: 1');
		expect(text).toContain('Scaled to 0');
		expect(text).not.toContain('No listed risks');
		expect(target.querySelector('a[href="/c/c1/resources/deployments/apps/rel-api"]')).toBeTruthy();

		(target.querySelector('button[aria-label="Refresh resilience"]') as HTMLButtonElement).click();
		await flushUi(6);
		expect(target.textContent).toContain('Insufficient Kubernetes permissions');
		expect(target.textContent).not.toContain('rel-api');
	});

	it('ResilienceView suppresses all-clear for 0/insufficient pods, hides Deployment count when replicaSets unreadable, and uses plain RU colocation label', async () => {
		const snap = makeResilience({
			items: [
				{
					kind: 'Deployment',
					name: 'ghost-ready',
					desired: 2,
					ready: 2,
					missingReadiness: [],
					pods: []
				},
				{
					kind: 'StatefulSet',
					name: 'partial-sts',
					desired: 3,
					ready: 3,
					missingReadiness: [],
					pods: [
						{ name: 'partial-sts-0', nodeName: 'n1', ready: true },
						{ name: 'partial-sts-1', nodeName: 'n2', ready: true }
					]
				},
				{
					kind: 'StatefulSet',
					name: 'healthy-sts',
					desired: 2,
					ready: 2,
					missingReadiness: [],
					pods: [
						{ name: 'healthy-sts-0', nodeName: 'n1', ready: true },
						{ name: 'healthy-sts-1', nodeName: 'n2', ready: true }
					]
				}
			]
		});
		const rsDownSnap = makeResilience({
			sources: { deployments: 'ok', statefulsets: 'ok', replicasets: 'forbidden', pods: 'ok' },
			items: [
				{
					kind: 'Deployment',
					name: 'opaque-dep',
					desired: 2,
					ready: 2,
					missingReadiness: [],
					pods: []
				}
			]
		});
		const ruColocSnap = makeResilience({
			items: [
				{
					kind: 'StatefulSet',
					name: 'coloc-sts',
					desired: 2,
					ready: 2,
					missingReadiness: [],
					pods: [
						{ name: 'coloc-sts-0', nodeName: 'node-a', ready: true },
						{ name: 'coloc-sts-1', nodeName: 'node-a', ready: true }
					]
				}
			]
		});
		vi.spyOn(resilienceApi, 'getResilience')
			.mockResolvedValueOnce(snap)
			.mockResolvedValueOnce(rsDownSnap)
			.mockResolvedValueOnce(ruColocSnap);

		instance = mount(Harness, {
			target,
			props: { component: ResilienceView, initial: { clusterId: 'c1', namespace: 'apps' } }
		});
		await flushUi(6);
		const rows = Array.from(target.querySelectorAll('tbody tr'));
		const ghostText = rows.find((r) => r.textContent?.includes('ghost-ready'))?.textContent || '';
		const partialText = rows.find((r) => r.textContent?.includes('partial-sts'))?.textContent || '';
		const healthyText = rows.find((r) => r.textContent?.includes('healthy-sts'))?.textContent || '';
		expect(ghostText).toContain('Incomplete observations: observed 0 of 2 Pods');
		expect(ghostText).not.toContain('No listed risks');
		expect(partialText).toContain('Incomplete observations: observed 2 of 3 Pods');
		expect(partialText).not.toContain('No listed risks');
		expect(healthyText).toContain('No listed risks');

		(target.querySelector('button[aria-label="Refresh resilience"]') as HTMLButtonElement).click();
		await flushUi(6);
		const opaqueCells = target.querySelectorAll('tbody tr td');
		expect(opaqueCells[2]?.textContent).toContain('Placement unknown (replicaSets: forbidden)');
		expect(opaqueCells[2]?.textContent).not.toContain('No listed risks');
		expect(opaqueCells[3]?.textContent?.trim()).toBe('—');

		setLocale('ru');
		await flushUi();
		(target.querySelector('button[aria-label="Обновить устойчивость"]') as HTMLButtonElement).click();
		await flushUi(6);
		expect(target.textContent).toContain('Реплики на одном узле: node-a');
		expect(target.textContent).not.toContain('Колокация:');
	});

	it('MaintenanceView renders null replicas without owner hyperlink, links verified owners, and shows read-only disclaimer', async () => {
		setLocale('ru');
		vi.spyOn(maintenanceApi, 'getMaintenance').mockResolvedValue(
			makeMaintenance({
				pods: [
					...makeMaintenance().pods,
					{
						namespace: 'apps',
						name: 'verified-pod',
						ownerKind: 'Deployment',
						ownerName: 'verified-dep',
						replicas: 2,
						pdbs: [],
						localVolumes: [],
						storageUnknown: false
					}
				]
			})
		);

		instance = mount(Harness, {
			target,
			props: { component: MaintenanceView, initial: { clusterId: 'c1', node: 'node-worker-1' } }
		});
		await flushUi(6);

		const text = target.textContent || '';
		expect(text).toContain('без drain и cordon');
		expect(text).toContain('неизв.');
		expect(text).toContain('устар./неизв.');
		expect(text).toContain('scratch');
		expect(text).toContain('хранилище не подтверждено');
		expect(target.querySelector('a[href="/c/c1/resources/pods/apps/rel-api-a"]')).toBeTruthy();
		expect(target.querySelector('a[href="/c/c1/resources/deployments/apps/rel-api"]')).toBeNull();
		expect(target.textContent).toContain('rel-api');
		expect(target.querySelector('a[href="/c/c1/resources/deployments/apps/verified-dep"]')).toBeTruthy();
	});

	it('PolicyTraceView rejects duplicate params, aborts stale fetch, displays 1-based rules and static caveat', async () => {
		const d1 = createDeferred<PolicyTraceSnapshot>();
		const signals: AbortSignal[] = [];
		const spy = vi.spyOn(policyTraceApi, 'getPolicyTrace').mockImplementation((_c, _q, sig) => {
			signals.push(sig);
			return signals.length === 1 ? d1.promise : Promise.resolve(makePolicyTrace());
		});

		instance = mount(Harness, {
			target,
			props: {
				component: PolicyTraceView,
				initial: {
					clusterId: 'c1',
					fromNamespace: 'apps',
					fromPod: 'rel-client',
					toNamespace: 'apps',
					toPod: 'rel-server',
					port: '443',
					hasDuplicateParams: true
				}
			}
		});
		await flushUi();
		expect(spy).not.toHaveBeenCalled();
		expect(target.textContent).toContain('Duplicate URL query parameters');

		(instance as any).update({ hasDuplicateParams: false });
		await flushUi();
		expect(spy).toHaveBeenCalledTimes(1);

		(instance as any).update({ port: '8443' });
		await flushUi();
		expect(signals[0].aborted).toBe(true);
		d1.resolve(makePolicyTrace());
		await flushUi(6);

		expect(target.textContent).toContain('No network probes are run');
		expect(target.textContent).toContain('Matched rules: #1');
		expect(target.textContent).toContain('Unknown rules: #2');
		expect(target.querySelector('a[href="/c/c1/resources/networkpolicies/apps/allow-egress"]')).toBeTruthy();
		expect(target.querySelector('a[href="/c/c1/resources/networkpolicies/apps/allow-ingress"]')).toBeTruthy();
	});
});
