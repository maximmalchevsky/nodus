import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import DeploymentRelations from '../lib/components/inspector/DeploymentRelations.svelte';
import OverviewTab from '../lib/components/inspector/OverviewTab.svelte';
import Harness from './ComponentHarness.svelte';
import { api, ApiClientError } from '../lib/api/client';
import type { RawResource, ResourceKind, ResourceListResponse } from '../lib/api/types';
import {
	MAX_RELATION_PAGES,
	buildRelatedReplicaSets,
	fetchBoundedNamespaceResources,
	formatRelationError,
	isOwnedByController
} from '../lib/resources/deploymentRelations';

let app: Record<string, any> | undefined;
let target: HTMLDivElement;

const unexpectedFetch = vi.fn<typeof fetch>(() =>
	Promise.reject(new Error('Deployment relations tests must not hit real HTTP'))
);

function makeDeployment(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'Deployment',
		metadata: {
			name: 'web-frontend',
			namespace: 'apps',
			uid: 'deploy-uid-1',
			resourceVersion: '10',
			...(overrides.metadata || {})
		},
		spec: { replicas: 3, ...(overrides.spec || {}) },
		status: { readyReplicas: 1, updatedReplicas: 2, availableReplicas: 1, ...(overrides.status || {}) }
	};
}

function makeRS(name: string, uid: string, ownerRefs: any[] = [], extra: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'ReplicaSet',
		metadata: {
			name,
			namespace: 'apps',
			uid,
			ownerReferences: ownerRefs,
			...(extra.metadata || {})
		},
		spec: { replicas: 1, ...(extra.spec || {}) },
		status: extra.status !== undefined ? extra.status : { readyReplicas: 1 }
	};
}

function makePod(name: string, uid: string, ownerRefs: any[] = [], extra: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: {
			name,
			namespace: 'apps',
			uid,
			ownerReferences: ownerRefs,
			...(extra.metadata || {})
		},
		spec: { containers: [{ name: 'app' }], ...(extra.spec || {}) },
		status: {
			phase: 'Running',
			conditions: [{ type: 'Ready', status: 'True' }],
			containerStatuses: [{ name: 'app', ready: true, state: { running: {} } }],
			...(extra.status || {})
		}
	};
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		flushSync();
		await tick();
		await Promise.resolve();
	}
	await new Promise((resolve) => setTimeout(resolve, 10));
	flushSync();
}

beforeEach(() => {
	vi.restoreAllMocks();
	unexpectedFetch.mockClear();
	vi.stubGlobal('fetch', unexpectedFetch);
});

afterEach(async () => {
	try {
		expect(unexpectedFetch).not.toHaveBeenCalled();
	} finally {
		if (app) await unmount(app);
		app = undefined;
		target?.remove();
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	}
});

describe('Deployment relations (Deployment -> ReplicaSets -> Pods)', () => {
	it('matches strict controller ownerReferences and excludes wrong UID, non-controller, wrong kind/apiVersion, and other namespaces', () => {
		const deployment = makeDeployment();
		const validOwner = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			name: 'web-frontend',
			uid: 'deploy-uid-1',
			controller: true
		};

		const rsValid1 = makeRS('web-frontend-v1', 'rs-1', [validOwner], {
			metadata: {
				name: 'web-frontend-v1',
				namespace: 'apps',
				uid: 'rs-1',
				annotations: { 'deployment.kubernetes.io/revision': '1' },
				ownerReferences: [validOwner]
			},
			spec: { replicas: 1 },
			status: { readyReplicas: 1 }
		});
		const rsValid2 = makeRS('web-frontend-v2', 'rs-2', [validOwner], {
			metadata: {
				name: 'web-frontend-v2',
				namespace: 'apps',
				uid: 'rs-2',
				annotations: { 'deployment.kubernetes.io/revision': '2' },
				ownerReferences: [validOwner]
			},
			spec: { replicas: 2 },
			status: { readyReplicas: 0 }
		});
		const rsWrongUid = makeRS('web-frontend-old', 'rs-wrong-uid', [
			{ ...validOwner, uid: 'deploy-uid-old' }
		]);
		const rsNonController = makeRS('web-frontend-nonctrl', 'rs-nonctrl', [
			{ ...validOwner, controller: false }
		]);
		const rsWrongVersion = makeRS('web-frontend-beta', 'rs-beta', [
			{ ...validOwner, apiVersion: 'extensions/v1beta1' }
		]);
		const rsWrongNs = makeRS('web-frontend-other-ns', 'rs-other-ns', [validOwner], {
			metadata: { name: 'web-frontend-other-ns', namespace: 'default', uid: 'rs-other-ns', ownerReferences: [validOwner] }
		});
		const rsOrphan = makeRS('web-frontend-orphan', 'rs-orphan', []);

		const rs2Owner = { apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'web-frontend-v2', uid: 'rs-2', controller: true };
		const rs1Owner = { apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'web-frontend-v1', uid: 'rs-1', controller: true };

		const podHealthy = makePod('web-frontend-v1-ok', 'pod-1', [rs1Owner]);
		const podRunningNotReady = makePod('web-frontend-v2-notready', 'pod-2', [rs2Owner], {
			status: {
				phase: 'Running',
				conditions: [{ type: 'Ready', status: 'False', reason: 'ContainersNotReady' }],
				containerStatuses: [{ name: 'app', ready: false, state: { running: {} } }]
			}
		});
		const podCrash = makePod('web-frontend-v2-crash', 'pod-3', [rs2Owner], {
			status: {
				phase: 'Running',
				conditions: [{ type: 'Ready', status: 'False' }],
				containerStatuses: [
					{
						name: 'app',
						ready: false,
						restartCount: 4,
						state: { waiting: { reason: 'CrashLoopBackOff', message: 'Back-off restarting' } },
						lastState: { terminated: { exitCode: 1, reason: 'Error' } }
					}
				]
			}
		});
		const podUnknownReady = makePod('web-frontend-v2-unknown', 'pod-4', [rs2Owner], {
			status: {
				phase: 'Running',
				conditions: [],
				containerStatuses: [{ name: 'app', ready: true, state: { running: {} } }]
			}
		});
		const podWrongNs = makePod('web-frontend-v2-other-ns', 'pod-other-ns', [rs2Owner], {
			metadata: { name: 'web-frontend-v2-other-ns', namespace: 'default', uid: 'pod-other-ns', ownerReferences: [rs2Owner] }
		});
		const podOrphanPrefix = makePod('web-frontend-v2-orphan', 'pod-orphan', []);

		expect(isOwnedByController(rsWrongUid, { kind: 'Deployment', apiVersion: 'apps/v1', uid: 'deploy-uid-1', namespace: 'apps' })).toBe(false);

		const groups = buildRelatedReplicaSets(
			'c1',
			deployment,
			[rsValid1, rsValid2, rsWrongUid, rsNonController, rsWrongVersion, rsWrongNs, rsOrphan],
			[podHealthy, podRunningNotReady, podCrash, podUnknownReady, podWrongNs, podOrphanPrefix]
		);

		expect(groups.map((g) => g.name)).toEqual(['web-frontend-v2', 'web-frontend-v1']);
		expect(groups[0].pods.map((p) => p.name)).toEqual([
			'web-frontend-v2-crash',
			'web-frontend-v2-notready',
			'web-frontend-v2-unknown'
		]);
		expect(groups[0].pods[1].readyText).toBe('Ready: False');
		expect(groups[0].pods[1].statusText).toBe('Not ready');
		expect(groups[0].pods[2].readyText).toBe('Ready: Unknown');
		expect(groups[1].pods.map((p) => p.name)).toEqual(['web-frontend-v1-ok']);

		// Omitted readyReplicas with valid status.replicas (k8s omitempty for 0) must resolve to 0;
		// missing status/status.replicas must stay null instead of coercing to 0.
		const rsOmittedZero = makeRS('web-frontend-zero', 'rs-zero', [validOwner], {
			spec: { replicas: 1 },
			status: { replicas: 1 }
		});
		const rsMissingCounts = makeRS('web-frontend-pending', 'rs-missing', [validOwner], {
			spec: { replicas: 2 },
			status: {}
		});
		const podMissingCounts = makePod('web-frontend-pending-pod', 'pod-missing', [
			{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'web-frontend-pending', uid: 'rs-missing', controller: true }
		], { status: { phase: 'Pending' } });
		const zeroAndMissing = buildRelatedReplicaSets(
			'c1',
			deployment,
			[rsOmittedZero, rsMissingCounts],
			[podMissingCounts]
		);
		const zeroView = zeroAndMissing.find((item) => item.uid === 'rs-zero');
		const missingView = zeroAndMissing.find((item) => item.uid === 'rs-missing');
		expect(zeroView?.ready).toBe(0);
		expect(missingView?.ready).toBeNull();
		expect(missingView?.pods[0].restarts).toBeNull();
	});

	it('sanitizes unexpected/upstream errors in formatRelationError and marks truncated Pod counts honestly', async () => {
		const rawErr = formatRelationError(new ApiClientError(500, 'INTERNAL', 'secret-token-xyz raw backend dump'), 'Pods');
		expect(rawErr.message).not.toContain('secret-token-xyz');
		expect(rawErr.message).not.toContain('raw backend dump');
		expect(rawErr.message).toBe('Не удалось загрузить Pods. Повторите попытку позже.');

		const genericErr = formatRelationError(new Error('Authorization: Bearer topsecret'), 'ReplicaSets');
		expect(genericErr.message).not.toContain('topsecret');
		expect(genericErr.message).toBe('Не удалось загрузить ReplicaSets. Повторите попытку позже.');

		const deployment = makeDeployment();
		const validOwner = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			name: 'web-frontend',
			uid: 'deploy-uid-1',
			controller: true
		};
		const rs = makeRS('web-frontend-v1', 'rs-1', [validOwner], { spec: { replicas: 1 }, status: { readyReplicas: 0 } });

		let podPage = 0;
		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_cid, kind): Promise<ResourceListResponse> => {
			if (kind === 'replicasets') return { items: [rs], resourceVersion: '1' };
			podPage++;
			return { items: [], resourceVersion: `${podPage}`, continue: `tok-${podPage}` };
		});

		target = document.createElement('div');
		document.body.append(target);
		app = mount(DeploymentRelations, {
			target,
			props: { clusterId: 'c1', deployment }
		});
		await settle();

		expect(target.textContent).toContain('Показано Pod: 0');
		expect(target.textContent).toContain('В загруженной части Pod не найдены.');
		expect(target.textContent).not.toContain('Нет Pod с controller ownerReference');
	});

	it('handles bounded pagination, detects repeated continue tokens, and stops at page cap without false completeness', async () => {
		const spy = vi.spyOn(api, 'getResourcesPage');
		spy
			.mockResolvedValueOnce({ items: [makeRS('rs-a', 'rs-a')], resourceVersion: '1', continue: 'tok-1' })
			.mockResolvedValueOnce({ items: [makeRS('rs-b', 'rs-b')], resourceVersion: '2', continue: 'tok-1' });

		const repeated = await fetchBoundedNamespaceResources('c1', 'replicasets', 'apps');
		expect(repeated.items.map((r) => r.metadata.name)).toEqual(['rs-a', 'rs-b']);
		expect(repeated.truncated).toBe(true);
		expect(repeated.truncationReason).toContain('повторил токен');
		expect(spy).toHaveBeenCalledTimes(2);

		spy.mockReset();
		let call = 0;
		spy.mockImplementation(async () => {
			call++;
			return {
				items: [makeRS(`rs-${call}`, `uid-${call}`)],
				resourceVersion: `${call}`,
				continue: `tok-${call}`
			};
		});

		const capped = await fetchBoundedNamespaceResources('c1', 'replicasets', 'apps');
		expect(capped.items).toHaveLength(MAX_RELATION_PAGES);
		expect(capped.truncated).toBe(true);
		expect(capped.truncationReason).toContain(`${MAX_RELATION_PAGES}`);
		expect(spy).toHaveBeenCalledTimes(MAX_RELATION_PAGES);
	});

	it('renders partial ReplicaSets when Pods return 403 and renders exact multi-container log/event links', async () => {
		const deployment = makeDeployment();
		const validOwner = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			name: 'web-frontend',
			uid: 'deploy-uid-1',
			controller: true
		};
		const rs = makeRS('web-frontend-v1', 'rs-1', [validOwner], { spec: { replicas: 1 }, status: { readyReplicas: 1 } });

		const pageSpy = vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_cid, kind): Promise<ResourceListResponse> => {
			if (kind === 'replicasets') {
				return { items: [rs], resourceVersion: '10' };
			}
			throw new ApiClientError(403, 'FORBIDDEN', 'pods forbidden');
		});

		target = document.createElement('div');
		document.body.append(target);
		app = mount(OverviewTab, {
			target,
			props: { clusterId: 'c1', kind: 'deployments', resource: deployment }
		});
		await settle();

		expect(target.textContent).toContain('web-frontend-v1');
		expect(target.textContent).toContain('1/1 ready');
		expect(target.textContent).toContain('403 Forbidden');
		expect(target.textContent).toContain('Показаны доступные ReplicaSets без списка Pods');
		expect(target.textContent).not.toContain('Связанные ReplicaSets не найдены');

		// Multi-container Pod: verify explicit container names in log links and exact Events link
		const rsOwner = { apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'web-frontend-v1', uid: 'rs-1', controller: true };
		const multiPod = makePod('web-frontend-v1-multi', 'pod-multi', [rsOwner], {
			spec: {
				containers: [{ name: 'api' }, { name: 'sidecar' }],
				initContainers: [{ name: 'setup' }]
			},
			status: {
				phase: 'Running',
				conditions: [{ type: 'Ready', status: 'False' }],
				containerStatuses: [
					{
						name: 'api',
						ready: false,
						restartCount: 2,
						state: { waiting: { reason: 'CrashLoopBackOff' } },
						lastState: { terminated: { exitCode: 1, reason: 'Error' } }
					},
					{
						name: 'sidecar',
						ready: true,
						state: { running: {} }
					}
				],
				initContainerStatuses: [
					{
						name: 'setup',
						state: { terminated: { exitCode: 0, reason: 'Completed' } }
					}
				]
			}
		});
		const waitingPod = makePod('web-frontend-v1-waiting', 'pod-waiting', [rsOwner], {
			spec: { containers: [{ name: 'app' }] },
			status: {
				phase: 'Pending',
				conditions: [{ type: 'Ready', status: 'False' }],
				containerStatuses: [{ name: 'app', ready: false, state: { waiting: { reason: 'ContainerCreating' } } }]
			}
		});

		pageSpy.mockImplementation(async (_cid, kind: ResourceKind): Promise<ResourceListResponse> => {
			if (kind === 'replicasets') return { items: [rs], resourceVersion: '11' };
			return { items: [multiPod, waitingPod], resourceVersion: '11' };
		});

		const retryBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('button')).find(
			(b) => b.textContent?.trim() === 'Повторить'
		)!;
		retryBtn.click();
		await settle();

		const hrefs = Array.from(target.querySelectorAll('a')).map((a) => ({
			text: a.textContent?.trim(),
			href: a.getAttribute('href')
		}));

		expect(hrefs).toContainEqual({
			text: 'Events',
			href: '/c/c1/resources/pods/apps/web-frontend-v1-multi?tab=events'
		});
		expect(hrefs).toContainEqual({
			text: 'Предыдущие: api',
			href: '/c/c1/resources/pods/apps/web-frontend-v1-multi?tab=logs&container=api&logMode=previous'
		});
		expect(hrefs).toContainEqual({
			text: 'Логи: sidecar',
			href: '/c/c1/resources/pods/apps/web-frontend-v1-multi?tab=logs&container=sidecar'
		});
		expect(hrefs).toContainEqual({
			text: 'Логи: init/setup',
			href: '/c/c1/resources/pods/apps/web-frontend-v1-multi?tab=logs&container=setup'
		});
		// Never silently emit current logs for waiting container `api`
		expect(hrefs.some((h) => h.href === '/c/c1/resources/pods/apps/web-frontend-v1-multi?tab=logs&container=api')).toBe(false);
		// Waiting single-container pod without lastState gets Events only and explicit unavailable note
		expect(hrefs).toContainEqual({
			text: 'Events',
			href: '/c/c1/resources/pods/apps/web-frontend-v1-waiting?tab=events'
		});
		expect(hrefs.some((h) => h.href?.includes('web-frontend-v1-waiting?tab=logs'))).toBe(false);
		expect(target.textContent).toContain('Логи недоступны');
	});

	it('does not refetch on watch resourceVersion changes and ignores stale responses after Deployment UID change', async () => {
		let resolveOldRS!: (res: ResourceListResponse) => void;
		const oldRSPromise = new Promise<ResourceListResponse>((r) => {
			resolveOldRS = r;
		});
		let firstSignal: AbortSignal | undefined;

		const spy = vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_cid, kind, _ns, _cont, signal) => {
			if (!firstSignal) firstSignal = signal;
			if (spy.mock.calls.length <= 2) {
				if (kind === 'replicasets') return oldRSPromise;
				return { items: [], resourceVersion: '1' };
			}
			if (kind === 'replicasets') {
				return {
					items: [
						makeRS('new-deploy-rs', 'rs-new', [
							{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web-frontend', uid: 'deploy-uid-2', controller: true }
						])
					],
					resourceVersion: '2'
				};
			}
			return { items: [], resourceVersion: '2' };
		});

		target = document.createElement('div');
		document.body.append(target);
		const view = mount(Harness, {
			target,
			props: {
				component: DeploymentRelations,
				initial: { clusterId: 'c1', deployment: makeDeployment() }
			}
		});
		app = view;
		flushSync();
		expect(spy).toHaveBeenCalledTimes(2);

		// Watch MODIFIED updates resourceVersion only: must NOT refetch
		view.update({
			deployment: makeDeployment({ metadata: { name: 'web-frontend', namespace: 'apps', uid: 'deploy-uid-1', resourceVersion: '11' } })
		});
		await settle();
		expect(spy).toHaveBeenCalledTimes(2);

		// Switching Deployment UID aborts first request and loads new Deployment's ReplicaSets
		view.update({
			deployment: makeDeployment({ metadata: { name: 'web-frontend', namespace: 'apps', uid: 'deploy-uid-2', resourceVersion: '12' } })
		});
		await settle();
		expect(firstSignal?.aborted).toBe(true);
		expect(target.textContent).toContain('new-deploy-rs');

		// Late resolution from old UID must NOT overwrite new result
		resolveOldRS({
			items: [
				makeRS('stale-old-rs', 'rs-old', [
					{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web-frontend', uid: 'deploy-uid-1', controller: true }
				])
			],
			resourceVersion: '1'
		});
		await settle();
		expect(target.textContent).toContain('new-deploy-rs');
		expect(target.textContent).not.toContain('stale-old-rs');
	});

	it('places Deployment relations and replicas above Metadata on Deployment overview without reordering other kinds', async () => {
		const deployment = makeDeployment();
		const validOwner = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			name: 'web-frontend',
			uid: 'deploy-uid-1',
			controller: true
		};
		const rs = makeRS('web-frontend-v2', 'rs-2', [validOwner], { spec: { replicas: 1 }, status: { replicas: 1 } });

		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_cid, kind): Promise<ResourceListResponse> => {
			if (kind === 'replicasets') return { items: [rs], resourceVersion: '1' };
			return { items: [], resourceVersion: '1' };
		});

		target = document.createElement('div');
		document.body.append(target);
		const view = mount(Harness, {
			target,
			props: {
				component: OverviewTab,
				initial: { clusterId: 'c1', kind: 'deployments' as ResourceKind, resource: deployment }
			}
		});
		app = view;
		await settle();

		const html = target.innerHTML;
		const relIdx = html.indexOf('Связанные ReplicaSets и Pods');
		const repIdx = html.indexOf('Состояние реплик');
		const metaIdx = html.indexOf('Метаданные');
		expect(relIdx).toBeGreaterThan(-1);
		expect(repIdx).toBeGreaterThan(relIdx);
		expect(metaIdx).toBeGreaterThan(repIdx);

		// Other workload kinds keep Metadata before Replicas
		view.update({
			kind: 'replicasets' as ResourceKind,
			resource: rs
		});
		await settle();
		const rsHtml = target.innerHTML;
		expect(rsHtml).not.toContain('Связанные ReplicaSets и Pods');
		expect(rsHtml.indexOf('Метаданные')).toBeLessThan(rsHtml.indexOf('Состояние реплик'));
	});
});
