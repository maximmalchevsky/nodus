import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync, mount, tick, unmount } from 'svelte';
import ComponentHarness from './ComponentHarness.svelte';
import DeploymentRolloutTab from '../lib/components/inspector/DeploymentRolloutTab.svelte';
import Inspector from '../lib/components/inspector/Inspector.svelte';
import { api, ApiClientError } from '../lib/api/client';
import type { RawResource, ResourceListResponse } from '../lib/api/types';
import { buildDeploymentRolloutView } from '../lib/resources/deploymentRollout';

let app: Record<string, any> | undefined;
let target: HTMLDivElement;

const unexpectedFetch = vi.fn<typeof fetch>(() =>
	Promise.reject(new Error('Deployment rollout tests must not hit real HTTP'))
);

function makeDeployment(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'Deployment',
		metadata: {
			name: 'web-frontend',
			namespace: 'apps',
			uid: 'deploy-uid-1',
			generation: 3,
			resourceVersion: '30',
			annotations: { 'deployment.kubernetes.io/revision': '3' },
			...(overrides.metadata || {})
		},
		spec: {
			replicas: 4,
			template: {
				metadata: { labels: { app: 'frontend' } },
				spec: { containers: [{ name: 'frontend', image: 'ghcr.io/nodus/frontend:v3.0' }] }
			},
			...(overrides.spec || {})
		},
		status: {
			observedGeneration: 3,
			replicas: 4,
			updatedReplicas: 2,
			readyReplicas: 2,
			availableReplicas: 2,
			unavailableReplicas: 2,
			conditions: [
				{
					type: 'Available',
					status: 'True',
					reason: 'MinimumReplicasAvailable',
					message: 'Deployment has minimum availability.',
					lastTransitionTime: '2026-12-05T09:00:00Z'
				},
				{
					type: 'Progressing',
					status: 'False',
					reason: 'ProgressDeadlineExceeded',
					message: 'ReplicaSet "web-frontend-v3" has timed out progressing.',
					lastTransitionTime: '2026-12-05T09:10:00Z'
				}
			],
			...(overrides.status || {})
		}
	};
}

function makeRS(
	name: string,
	uid: string,
	revision: string | undefined,
	image: string,
	replicas: number,
	readyReplicas: number,
	extra: Partial<RawResource> = {}
): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'ReplicaSet',
		metadata: {
			name,
			namespace: 'apps',
			uid,
			annotations: revision ? { 'deployment.kubernetes.io/revision': revision } : {},
			ownerReferences: [
				{
					apiVersion: 'apps/v1',
					kind: 'Deployment',
					name: 'web-frontend',
					uid: 'deploy-uid-1',
					controller: true
				}
			],
			...(extra.metadata || {})
		},
		spec: {
			replicas,
			template: {
				metadata: { labels: { app: 'frontend', 'pod-template-hash': `hash-${revision || 'x'}` } },
				spec: { containers: [{ name: 'frontend', image }] }
			},
			...(extra.spec || {})
		},
		status: extra.status !== undefined ? extra.status : { replicas, readyReplicas, availableReplicas: readyReplicas }
	};
}

function makePod(name: string, uid: string, rsName: string, rsUid: string, broken = false): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: {
			name,
			namespace: 'apps',
			uid,
			ownerReferences: [
				{
					apiVersion: 'apps/v1',
					kind: 'ReplicaSet',
					name: rsName,
					uid: rsUid,
					controller: true
				}
			]
		},
		spec: { containers: [{ name: 'frontend', image: 'ghcr.io/nodus/frontend:v3.0' }] },
		status: broken
			? {
					phase: 'Running',
					conditions: [{ type: 'Ready', status: 'False', reason: 'ContainersNotReady' }],
					containerStatuses: [
						{
							name: 'frontend',
							ready: false,
							restartCount: 3,
							state: { waiting: { reason: 'CrashLoopBackOff', message: 'back-off' } },
							lastState: { terminated: { exitCode: 1, reason: 'Error' } }
						}
					]
				}
			: {
					phase: 'Running',
					conditions: [{ type: 'Ready', status: 'True' }],
					containerStatuses: [{ name: 'frontend', ready: true, state: { running: {} } }]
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

describe('Deployment Rollout Tab (9.3)', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
		unexpectedFetch.mockClear();
		vi.stubGlobal('fetch', unexpectedFetch);
		target = document.createElement('div');
		document.body.append(target);
	});

	afterEach(async () => {
		try {
			expect(unexpectedFetch).not.toHaveBeenCalled();
		} finally {
			if (app) await unmount(app);
			app = undefined;
			target.remove();
			vi.restoreAllMocks();
			vi.unstubAllGlobals();
		}
	});

	it('identifies current RS by revision + template (ignoring pod-template-hash), keeps multiple old active RS, and filters Events by exact UID', () => {
		const deployment = makeDeployment();
		const rsCurrent = makeRS('web-frontend-v3', 'rs-3', '3', 'ghcr.io/nodus/frontend:v3.0', 2, 0);
		const rsOldActive1 = makeRS('web-frontend-v2', 'rs-2', '2', 'ghcr.io/nodus/frontend:v2.0', 1, 1);
		const rsOldActive2 = makeRS('web-frontend-v1', 'rs-1', '1', 'ghcr.io/nodus/frontend:v1.0', 1, 1);
		const rsInactive = makeRS('web-frontend-v0', 'rs-0', '0', 'ghcr.io/nodus/frontend:v0.9', 0, 0);
		// Wrong owner UID must be excluded completely
		const rsAlien = makeRS('web-frontend-alien', 'rs-alien', '3', 'ghcr.io/nodus/frontend:v3.0', 1, 1, {
			metadata: {
				name: 'web-frontend-alien',
				namespace: 'apps',
				uid: 'rs-alien',
				annotations: { 'deployment.kubernetes.io/revision': '3' },
				ownerReferences: [{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web-frontend', uid: 'other-deploy', controller: true }]
			}
		});

		const podBroken = makePod('web-frontend-v3-pod', 'pod-3', 'web-frontend-v3', 'rs-3', true);
		const podOld = makePod('web-frontend-v2-pod', 'pod-2', 'web-frontend-v2', 'rs-2', false);

		const events: RawResource[] = [
			{
				apiVersion: 'v1',
				kind: 'Event',
				metadata: { name: 'ev-pod-current', namespace: 'apps', uid: 'ev-1' },
				involvedObject: { kind: 'Pod', name: 'web-frontend-v3-pod', namespace: 'apps', uid: 'pod-3' },
				type: 'Warning',
				reason: 'BackOff',
				message: 'Current pod crash',
				lastTimestamp: '2026-12-05T09:11:00Z'
			},
			{
				// Reused Pod name with old UID must be excluded!
				apiVersion: 'v1',
				kind: 'Event',
				metadata: { name: 'ev-pod-reused-name', namespace: 'apps', uid: 'ev-2' },
				involvedObject: { kind: 'Pod', name: 'web-frontend-v3-pod', namespace: 'apps', uid: 'pod-3-deleted-old' },
				type: 'Warning',
				reason: 'OldCrash',
				message: 'Must not appear for new UID'
			},
			{
				// Event without involvedObject.uid must also be excluded in Rollout!
				apiVersion: 'v1',
				kind: 'Event',
				metadata: { name: 'ev-pod-no-uid', namespace: 'apps', uid: 'ev-no-uid' },
				involvedObject: { apiVersion: 'v1', kind: 'Pod', name: 'web-frontend-v3-pod', namespace: 'apps' },
				type: 'Warning',
				reason: 'MissingUID',
				message: 'UID-less event must not attach to pod'
			},
			{
				apiVersion: 'v1',
				kind: 'Event',
				metadata: { name: 'ev-deploy', namespace: 'apps', uid: 'ev-3' },
				involvedObject: { kind: 'Deployment', name: 'web-frontend', namespace: 'apps', uid: 'deploy-uid-1' },
				type: 'Normal',
				reason: 'ScalingReplicaSet',
				message: 'Scaled up web-frontend-v3'
			}
		];

		const view = buildDeploymentRolloutView(
			'c1',
			deployment,
			[rsOldActive1, rsInactive, rsCurrent, rsOldActive2, rsAlien],
			[podBroken, podOld],
			events
		);

		expect(view.currentReplicaSetStatus).toBe('identified');
		expect(view.currentReplicaSetUid).toBe('rs-3');
		expect(view.oldActiveReplicaSetsCount).toBe(2);
		expect(view.inactiveReplicaSetsCount).toBe(1);
		expect(view.replicaSets.map((r) => r.name)).toEqual([
			'web-frontend-v3',
			'web-frontend-v2',
			'web-frontend-v1',
			'web-frontend-v0'
		]);
		expect(view.replicaSets[0].role).toBe('current');
		expect(view.replicaSets[1].role).toBe('old-active');
		expect(view.replicaSets[1].images[0].differsFromDeployment).toBe(true);
		expect(view.replicaSets[2].role).toBe('old-active');
		expect(view.replicaSets[3].role).toBe('inactive');

		expect(view.events.map((e) => e.reason)).toEqual(['BackOff', 'ScalingReplicaSet']);
		expect(view.events[0].targetUid).toBe('pod-3');
		expect(view.events[1].targetUid).toBe('deploy-uid-1');
	});

	it('conservatively marks current RS unknown on template/revision conflict, stale observedGeneration, missing fields, or truncation without guessing by age/name', () => {
		// 1. Conflict: RS revision matches Deployment, but template differs
		const deployment = makeDeployment();
		const rsConflict = makeRS('web-frontend-v3', 'rs-3', '3', 'ghcr.io/nodus/frontend:v2.9-mismatch', 2, 2);
		const rsOld = makeRS('web-frontend-v2', 'rs-2', '2', 'ghcr.io/nodus/frontend:v2.0', 1, 1);
		const conflictView = buildDeploymentRolloutView('c1', deployment, [rsConflict, rsOld], [], []);
		expect(conflictView.currentReplicaSetStatus).toBe('unknown');
		expect(conflictView.currentReplicaSetReason).toContain('Конфликт');
		expect(conflictView.replicaSets.every((r) => r.role !== 'current')).toBe(true);

		// 2. Ambiguous: two RS match same template & revision
		const rsMatchA = makeRS('web-frontend-a', 'rs-a', '3', 'ghcr.io/nodus/frontend:v3.0', 1, 1);
		const rsMatchB = makeRS('web-frontend-b', 'rs-b', '3', 'ghcr.io/nodus/frontend:v3.0', 1, 1);
		const ambigView = buildDeploymentRolloutView('c1', deployment, [rsMatchA, rsMatchB], [], []);
		expect(ambigView.currentReplicaSetStatus).toBe('unknown');

		// 3. Stale observedGeneration < generation
		const staleDeploy = makeDeployment({
			metadata: { name: 'web-frontend', namespace: 'apps', uid: 'deploy-uid-1', generation: 5, annotations: { 'deployment.kubernetes.io/revision': '3' } },
			status: { observedGeneration: 3, replicas: 2, readyReplicas: 2 }
		});
		const rsExact = makeRS('web-frontend-v3', 'rs-3', '3', 'ghcr.io/nodus/frontend:v3.0', 2, 2);
		const staleView = buildDeploymentRolloutView('c1', staleDeploy, [rsExact], [], []);
		expect(staleView.generationStatus).toBe('stale');
		expect(staleView.currentReplicaSetStatus).toBe('unknown');
		expect(staleView.currentReplicaSetReason).toContain('observedGeneration');

		// 4. Truncated RS list
		const truncView = buildDeploymentRolloutView('c1', deployment, [rsExact], [], [], {
			replicaSetsTruncated: true
		});
		expect(truncView.currentReplicaSetStatus).toBe('unknown');

		// 5. Missing fields stay null (not coerced to 0)
		const sparseDeploy: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'sparse', namespace: 'apps', uid: 'deploy-sparse' }
		};
		const sparseRS: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'ReplicaSet',
			metadata: {
				name: 'sparse-rs',
				namespace: 'apps',
				uid: 'rs-sparse',
				ownerReferences: [{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'sparse', uid: 'deploy-sparse', controller: true }]
			},
			spec: {},
			status: {}
		};
		const sparseView = buildDeploymentRolloutView('c1', sparseDeploy, [sparseRS], [], []);
		expect(sparseView.generationStatus).toBe('unknown');
		expect(sparseView.desiredReplicas).toBeNull();
		expect(sparseView.readyReplicas).toBeNull();
		expect(sparseView.replicaSets[0].desired).toBeNull();
		expect(sparseView.replicaSets[0].ready).toBeNull();
		expect(sparseView.replicaSets[0].templateAvailable).toBe(false);
	});

	it('handles partial RBAC 403 on Pods/Events independently, renders no mutation buttons, and ignores watch resourceVersion bumps', async () => {
		const deployment = makeDeployment();
		const rsCurrent = makeRS('web-frontend-v3', 'rs-3', '3', 'ghcr.io/nodus/frontend:v3.0', 2, 1);

		const getSpy = vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_c, res): Promise<ResourceListResponse> => {
			if (res === 'replicasets') return { items: [rsCurrent], resourceVersion: '1' };
			if (res === 'pods') throw new ApiClientError(403, 'FORBIDDEN', 'pods denied');
			if (res === 'events') throw new ApiClientError(403, 'FORBIDDEN', 'events denied');
			return { items: [], resourceVersion: '1' };
		});

		app = mount(ComponentHarness, {
			target,
			props: {
				component: DeploymentRolloutTab,
				initial: { clusterId: 'c1', deployment }
			}
		});
		await settle();

		expect(getSpy).toHaveBeenCalledTimes(3);
		// ReplicaSets and Conditions remain visible even when Pods & Events return 403
		expect(target.textContent).toContain('web-frontend-v3');
		expect(target.textContent).toContain('ghcr.io/nodus/frontend:v3.0');
		expect(target.textContent).toContain('403 Forbidden');
		expect(target.textContent).toContain('ProgressDeadlineExceeded');
		expect(target.textContent).toContain('UID: deploy-uid-1');

		// Strictly read-only: no restart, rollback, scale, edit, delete buttons inside Rollout tab
		const buttonsText = Array.from(target.querySelectorAll('button')).map((b) =>
			(b.textContent || '').toLowerCase()
		);
		for (const forbidden of ['перезапуск', 'restart', 'rollback', 'откат', 'scale', 'удалить', 'редактировать']) {
			expect(buttonsText.some((t) => t.includes(forbidden))).toBe(false);
		}

		// Watch resourceVersion update on same Deployment must NOT trigger collection refetch,
		// while still updating Deployment fields (e.g. stale generation) reactively
		app.update({
			deployment: makeDeployment({
				metadata: {
					name: 'web-frontend',
					namespace: 'apps',
					uid: 'deploy-uid-1',
					generation: 4,
					resourceVersion: '31',
					annotations: { 'deployment.kubernetes.io/revision': '3' }
				}
			})
		});
		await settle();
		expect(getSpy).toHaveBeenCalledTimes(3);
		expect(target.textContent).toContain('observedGeneration: 3) отстаёт от generation (4)');

		// Direct tab=rollout support in Inspector hides header mutation actions on rollout only
		await unmount(app);
		const actionsSnippet = createRawSnippet(() => ({
			render: () => '<button type="button" data-test-header-action="restart">Перезапустить</button>'
		}));
		app = mount(ComponentHarness, {
			target,
			props: {
				component: Inspector,
				initial: {
					clusterId: 'c1',
					kind: 'deployments',
					resource: deployment,
					activeTab: 'overview',
					actions: actionsSnippet
				}
			}
		});
		await settle();
		expect(target.querySelector('[data-test-header-action="restart"]')).not.toBeNull();

		app.update({ activeTab: 'rollout' });
		await settle();
		expect(target.querySelector('#tab-rollout')?.getAttribute('aria-selected')).toBe('true');
		expect(target.querySelector('[aria-label="Сводка rollout Deployment"]')).not.toBeNull();
		expect(target.querySelector('[data-test-header-action="restart"]')).toBeNull();

		// Verify truncated events list does not claim complete emptiness
		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_c, res): Promise<ResourceListResponse> => {
			if (res === 'replicasets') return { items: [rsCurrent], resourceVersion: '1' };
			if (res === 'pods') return { items: [], resourceVersion: '1' };
			if (res === 'events') return { items: [], resourceVersion: '1', continue: 'repeat-tok' };
			return { items: [], resourceVersion: '1' };
		});
		await unmount(app);
		app = mount(ComponentHarness, {
			target,
			props: {
				component: DeploymentRolloutTab,
				initial: { clusterId: 'c1', deployment }
			}
		});
		await settle();
		expect(target.textContent).toContain('В загруженной части списка Events связанные события не найдены');
		expect(target.textContent).not.toContain('Связанные Events для этого Deployment и его реплик отсутствуют');
	});
});
