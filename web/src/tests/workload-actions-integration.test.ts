import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

const mocks = vi.hoisted(() => ({
	goto: vi.fn().mockResolvedValue(undefined),
	subscribeResources: vi.fn((_cfg: any) => 'wb-sub-1'),
	unsubscribe: vi.fn((_id: string) => {}),
	updateResourceVersion: vi.fn(),
	page: {
		params: {
			id: 'c1',
			resource: 'cronjobs',
			namespace: undefined as string | undefined,
			name: undefined as string | undefined
		},
		url: new URL('http://localhost/c/c1/resources/cronjobs'),
		state: {} as Record<string, any>
	}
}));

vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('$app/state', () => ({ page: mocks.page }));
vi.mock('../lib/api/websocket', () => ({ getSharedWebSocket: () => mocks }));
vi.mock('../lib/api/workloadActions', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../lib/api/workloadActions')>();
	return {
		...actual,
		previewWorkloadAction: vi.fn(),
		commitWorkloadAction: vi.fn()
	};
});

import ComponentHarness from './ComponentHarness.svelte';
import DeploymentRolloutTab from '../lib/components/inspector/DeploymentRolloutTab.svelte';
import ResourceWorkbench from '../lib/components/resources/ResourceWorkbench.svelte';
import { api } from '../lib/api/client';
import * as resourceActions from '../lib/api/resourceActions';
import { commitWorkloadAction, previewWorkloadAction } from '../lib/api/workloadActions';
import type { RawResource, ResourceListResponse } from '../lib/api/types';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const previewMock = vi.mocked(previewWorkloadAction);
const commitMock = vi.mocked(commitWorkloadAction);

function ensureDialogPolyfill() {
	if (typeof HTMLDialogElement === 'undefined') return;
	if (typeof HTMLDialogElement.prototype.showModal !== 'function') {
		HTMLDialogElement.prototype.showModal = function showModal() {
			this.setAttribute('open', '');
		};
	}
	if (typeof HTMLDialogElement.prototype.close !== 'function') {
		HTMLDialogElement.prototype.close = function close() {
			if (!this.hasAttribute('open')) return;
			this.removeAttribute('open');
			this.dispatchEvent(new Event('close'));
		};
	}
}

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	flushSync();
	await tick();
}

function makeDeployment(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'Deployment',
		metadata: {
			name: 'web-frontend',
			namespace: 'apps',
			uid: 'deploy-uid-01',
			generation: 2,
			resourceVersion: '901',
			annotations: { 'deployment.kubernetes.io/revision': '2' },
			...(overrides.metadata || {})
		},
		spec: {
			replicas: 3,
			template: {
				metadata: { labels: { app: 'frontend' } },
				spec: { containers: [{ name: 'frontend', image: 'ghcr.io/nodus/frontend:v2.0-rc1' }] }
			},
			...(overrides.spec || {})
		},
		status: {
			observedGeneration: 2,
			replicas: 3,
			updatedReplicas: 2,
			readyReplicas: 2,
			availableReplicas: 2,
			unavailableReplicas: 1,
			...(overrides.status || {})
		}
	};
}

function makeRS(
	name: string,
	uid: string,
	rv: string,
	revision: string | undefined,
	image: string,
	replicas: number,
	extra: Partial<RawResource> = {}
): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'ReplicaSet',
		metadata: {
			name,
			namespace: 'apps',
			uid,
			resourceVersion: rv,
			annotations: revision ? { 'deployment.kubernetes.io/revision': revision } : {},
			ownerReferences: [
				{
					apiVersion: 'apps/v1',
					kind: 'Deployment',
					name: 'web-frontend',
					uid: 'deploy-uid-01',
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
		status: { replicas, readyReplicas: replicas, availableReplicas: replicas }
	};
}

function makeCronJob(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'batch/v1',
		kind: 'CronJob',
		metadata: {
			name: 'backup-nightly',
			namespace: 'apps',
			uid: 'cron-uid-01',
			resourceVersion: '1401',
			...(overrides.metadata || {})
		},
		spec: {
			schedule: '0 2 * * *',
			...(overrides.spec || {})
		}
	};
}

describe('workload actions integration', () => {
	let container: HTMLDivElement;
	let app: Record<string, any> | undefined;

	beforeEach(() => {
		ensureDialogPolyfill();
		vi.clearAllMocks();
		setLocale('en');
		container = document.createElement('div');
		document.body.appendChild(container);
		vi.stubGlobal(
			'matchMedia',
			vi.fn().mockImplementation((q: string) => ({
				matches: q.includes('min-width: 961px'),
				media: q,
				addEventListener: vi.fn(),
				removeEventListener: vi.fn()
			}))
		);
	});

	afterEach(async () => {
		if (app) await unmount(app);
		app = undefined;
		container.remove();
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('DeploymentRolloutTab offers rollback only for valid older owned RS when actionsEnabled is true', async () => {
		const deployment = makeDeployment();
		const rsCurrent = makeRS('web-frontend-6b4c9', 'rs-uid-02', '502', '2', 'ghcr.io/nodus/frontend:v2.0-rc1', 2);
		const rsOldValid = makeRS('web-frontend-7f98d', 'rs-uid-01', '1001', '1', 'ghcr.io/nodus/frontend:v1.0', 1);
		const rsMissingUid = makeRS('web-frontend-nouid', '', '1002', '1', 'ghcr.io/nodus/frontend:v0.9', 0);
		const rsMissingRv = makeRS('web-frontend-norv', 'rs-uid-03', '', '1', 'ghcr.io/nodus/frontend:v0.8', 0);
		// Use distinct valid older revision 3? No, deployment is rev 2, so bump deployment to 5 and test invalid cases cleanly.
		const dep5 = makeDeployment({
			metadata: {
				name: 'web-frontend',
				namespace: 'apps',
				uid: 'deploy-uid-01',
				generation: 5,
				resourceVersion: '905',
				annotations: { 'deployment.kubernetes.io/revision': '5' }
			},
			status: { observedGeneration: 5, replicas: 3, updatedReplicas: 2, readyReplicas: 2, availableReplicas: 2 }
		});
		const rsRev5 = makeRS('web-frontend-rev5', 'rs-uid-05', '505', '5', 'ghcr.io/nodus/frontend:v2.0-rc1', 2);
		const rsRev4Active = makeRS('web-frontend-rev4', 'rs-uid-04', '504', '4', 'ghcr.io/nodus/frontend:v1.4', 1);
		const rsRev3Inactive = makeRS('web-frontend-rev3', 'rs-uid-03', '503', '3', 'ghcr.io/nodus/frontend:v1.3', 0);
		const rsNoRv = makeRS('web-frontend-norv', 'rs-uid-02', '', '2', 'ghcr.io/nodus/frontend:v1.2', 0);
		const rsNoUid = makeRS('web-frontend-nouid', '', '501', '1', 'ghcr.io/nodus/frontend:v1.1', 0);
		const rsNoTpl = makeRS('web-frontend-notpl', 'rs-uid-06', '506', '2', 'ghcr.io/nodus/frontend:v1.0', 0, {
			spec: { replicas: 0 }
		});
		const rsZeroRev = makeRS('web-frontend-zero', 'rs-uid-07', '507', '0', 'ghcr.io/nodus/frontend:v0.0', 0);
		const rsLeadingZero = makeRS('web-frontend-leadzero', 'rs-uid-13', '513', '01', 'ghcr.io/nodus/frontend:v0.1z', 0);
		const rsSpaceRev = makeRS('web-frontend-space', 'rs-uid-14', '514', ' 1 ', 'ghcr.io/nodus/frontend:v0.1s', 0);
		const rsOverflowRev = makeRS(
			'web-frontend-overflow',
			'rs-uid-15',
			'515',
			'9223372036854775808',
			'ghcr.io/nodus/frontend:v0.1o',
			0
		);
		const rsBadRev = makeRS('web-frontend-bad', 'rs-uid-08', '508', 'abc', 'ghcr.io/nodus/frontend:v0.1', 0);
		const rsNewer = makeRS('web-frontend-rev6', 'rs-uid-09', '509', '6', 'ghcr.io/nodus/frontend:v6.0', 0);
		const rsDupA = makeRS('web-frontend-dup-a', 'rs-uid-10', '510', '2', 'ghcr.io/nodus/frontend:v2.0a', 0);
		const rsDupB = makeRS('web-frontend-dup-b', 'rs-uid-11', '511', '2', 'ghcr.io/nodus/frontend:v2.0b', 0);
		const rsTerminating = makeRS('web-frontend-del', 'rs-uid-12', '512', '1', 'ghcr.io/nodus/frontend:v1.0d', 0, {
			metadata: {
				name: 'web-frontend-del',
				namespace: 'apps',
				uid: 'rs-uid-12',
				resourceVersion: '512',
				deletionTimestamp: '2026-12-20T00:00:00Z',
				annotations: { 'deployment.kubernetes.io/revision': '1' },
				ownerReferences: [
					{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web-frontend', uid: 'deploy-uid-01', controller: true }
				]
			}
		});
		const rsUnowned = makeRS('web-frontend-alien', 'rs-uid-99', '599', '1', 'ghcr.io/nodus/frontend:alien', 0, {
			metadata: {
				name: 'web-frontend-alien',
				namespace: 'apps',
				uid: 'rs-uid-99',
				resourceVersion: '599',
				annotations: { 'deployment.kubernetes.io/revision': '1' },
				ownerReferences: [
					{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'other', uid: 'other-uid', controller: true }
				]
			}
		});

		const allRs = [
			rsRev5,
			rsRev4Active,
			rsRev3Inactive,
			rsNoRv,
			rsNoUid,
			rsNoTpl,
			rsZeroRev,
			rsLeadingZero,
			rsSpaceRev,
			rsOverflowRev,
			rsBadRev,
			rsNewer,
			rsDupA,
			rsDupB,
			rsTerminating,
			rsUnowned
		];

		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_c, res): Promise<ResourceListResponse> => {
			if (res === 'replicasets') return { items: allRs, resourceVersion: '1' };
			return { items: [], resourceVersion: '1' };
		});

		const onRefreshDeployment = vi.fn();
		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: DeploymentRolloutTab,
				initial: { clusterId: 'c1', deployment: dep5, actionsEnabled: true, onRefreshDeployment }
			}
		});
		await settle();

		const rollbackButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.rollout-rollback-btn'));
		expect(rollbackButtons.map((b) => b.getAttribute('aria-label'))).toEqual([
			'Roll back to web-frontend-rev4 (rev 4)',
			'Roll back to web-frontend-rev3 (rev 3)'
		]);

		// Paused deployment hides all rollback buttons.
		app.update({ deployment: { ...dep5, spec: { ...dep5.spec, paused: true } } });
		await settle();
		expect(container.querySelectorAll('.rollout-rollback-btn')).toHaveLength(0);
		expect(container.textContent).toContain('paused — rollback unavailable');

		// Missing deployment RV hides all rollback buttons.
		app.update({
			deployment: {
				...dep5,
				metadata: { ...dep5.metadata, resourceVersion: '' }
			}
		});
		await settle();
		expect(container.querySelectorAll('.rollout-rollback-btn')).toHaveLength(0);

		// Leading-zero or whitespace deployment revision hides all rollback buttons.
		app.update({
			deployment: {
				...dep5,
				metadata: { ...dep5.metadata, annotations: { 'deployment.kubernetes.io/revision': '05' } }
			}
		});
		await settle();
		expect(container.querySelectorAll('.rollout-rollback-btn')).toHaveLength(0);
		app.update({
			deployment: {
				...dep5,
				metadata: { ...dep5.metadata, annotations: { 'deployment.kubernetes.io/revision': ' 5' } }
			}
		});
		await settle();
		expect(container.querySelectorAll('.rollout-rollback-btn')).toHaveLength(0);

		// Restore unpaused deployment with RV and click rollback on rev 4.
		app.update({ deployment: dep5 });
		await settle();
		const targetBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.rollout-rollback-btn'))[0];
		targetBtn.click();
		await settle();

		const dialog = container.querySelector('dialog');
		expect(dialog?.open).toBe(true);
		expect(dialog?.textContent).toContain('web-frontend-rev4 (rev 4)');

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-int-rb',
			expiresAt: new Date(Date.now() + 60_000).toISOString(),
			before: 'rev 5',
			after: 'rev 4'
		});
		commitMock.mockResolvedValueOnce({ accepted: true });

		Array.from(dialog!.querySelectorAll('button')).find((b) => b.textContent?.includes('Run dry run'))!.click();
		await settle();
		const confirmInput = dialog!.querySelector<HTMLInputElement>('input[type="text"]')!;
		confirmInput.value = 'web-frontend';
		confirmInput.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		Array.from(dialog!.querySelectorAll('button')).find((b) => b.textContent?.includes('Confirm rollback'))!.click();
		await settle();

		expect(previewMock).toHaveBeenCalledWith(
			'c1',
			{
				action: 'rollback',
				namespace: 'apps',
				name: 'web-frontend',
				uid: 'deploy-uid-01',
				resourceVersion: '905',
				replicaSet: {
					name: 'web-frontend-rev4',
					uid: 'rs-uid-04',
					resourceVersion: '504',
					revision: '4'
				}
			},
			expect.any(AbortSignal)
		);
		expect(onRefreshDeployment).toHaveBeenCalledTimes(1);

		// Disabled capability hides rollback buttons completely (keeps fixture read-only check).
		await unmount(app);
		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_c, res): Promise<ResourceListResponse> => {
			if (res === 'replicasets') return { items: [rsCurrent, rsOldValid, rsMissingUid, rsMissingRv], resourceVersion: '1' };
			return { items: [], resourceVersion: '1' };
		});
		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: DeploymentRolloutTab,
				initial: { clusterId: 'c1', deployment, actionsEnabled: false }
			}
		});
		await settle();
		expect(container.querySelectorAll('.rollout-rollback-btn')).toHaveLength(0);
		expect(container.textContent).toContain('(read-only)');
	});

	it('ResourceWorkbench hides CronJob run action when disabled and exposes detail + row menu when enabled', async () => {
		const cron = makeCronJob();
		vi.spyOn(api, 'getAllResources').mockImplementation(async (_c, kind) => ({
			items:
				kind === 'namespaces'
					? [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } }]
					: [cron],
			resourceVersion: '20'
		}));
		vi.spyOn(api, 'getResource').mockResolvedValue(cron);
		const capSpy = vi.spyOn(resourceActions, 'resourceActionsEnabled').mockResolvedValue(false);

		mocks.page.params = { id: 'c1', resource: 'cronjobs', namespace: 'apps', name: 'backup-nightly' };
		mocks.page.url = new URL('http://localhost/c/c1/resources/cronjobs/apps/backup-nightly');

		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: {
					clusterId: 'c1',
					resource: 'cronjobs',
					selectedItemNamespace: 'apps',
					selectedItemName: 'backup-nightly'
				}
			}
		});
		await settle();
		expect(container.textContent).not.toContain('Run Job now');

		// Open row menu when disabled -> no Run Job now item.
		const rowMenuBtn = container.querySelector<HTMLButtonElement>('.row-menu-btn');
		rowMenuBtn?.click();
		await settle();
		expect(container.querySelector('[role="menu"]')?.textContent).not.toContain('Run Job now');
		await unmount(app);

		// Enabled capability shows button in detail and row menu, and submits + shows Job link.
		capSpy.mockResolvedValue(true);
		app = mount(ComponentHarness, {
			target: container,
			props: {
				component: ResourceWorkbench,
				initial: {
					clusterId: 'c1',
					resource: 'cronjobs',
					selectedItemNamespace: 'apps',
					selectedItemName: 'backup-nightly'
				}
			}
		});
		await settle();
		const detailBtn = Array.from(container.querySelectorAll('button')).find((b) =>
			b.textContent?.includes('Run Job now')
		);
		expect(detailBtn).toBeTruthy();

		// Open from row menu
		container.querySelector<HTMLButtonElement>('.row-menu-btn')?.click();
		await settle();
		const menuItem = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find((b) =>
			b.textContent?.includes('Run Job now')
		);
		expect(menuItem).toBeTruthy();
		menuItem!.click();
		await settle();

		const dialog = container.querySelector('dialog');
		expect(dialog?.open).toBe(true);
		const jobInput = dialog!.querySelector<HTMLInputElement>('input[type="text"]')!;
		jobInput.value = 'manual-backup-e2e';
		jobInput.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-cj-1',
			expiresAt: new Date(Date.now() + 60_000).toISOString(),
			before: 'none',
			after: 'Job/manual-backup-e2e'
		});
		commitMock.mockResolvedValueOnce({ accepted: true });

		Array.from(dialog!.querySelectorAll('button')).find((b) => b.textContent?.includes('Run dry run'))!.click();
		await settle();
		const confirmInput = dialog!.querySelectorAll<HTMLInputElement>('input[type="text"]')[1];
		confirmInput.value = 'backup-nightly';
		confirmInput.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		Array.from(dialog!.querySelectorAll('button')).find((b) => b.textContent?.includes('Run Job'))!.click();
		await settle();

		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(dialog!.querySelector<HTMLAnchorElement>('a')?.getAttribute('href')).toBe(
			'/c/c1/resources/jobs/apps/manual-backup-e2e'
		);
		expect(container.querySelector('.action-result a')?.getAttribute('href')).toBe(
			'/c/c1/resources/jobs/apps/manual-backup-e2e'
		);
	});
});
