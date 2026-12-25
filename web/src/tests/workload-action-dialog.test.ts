import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { createClassComponent } from 'svelte/legacy';

vi.mock('../lib/api/workloadActions', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../lib/api/workloadActions')>();
	return {
		...actual,
		previewWorkloadAction: vi.fn(),
		commitWorkloadAction: vi.fn()
	};
});

import WorkloadActionDialog from '../lib/components/resources/WorkloadActionDialog.svelte';
import { ApiClientError } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';
import {
	commitWorkloadAction,
	previewWorkloadAction,
	validateManualJobName,
	type WorkloadActionKind,
	type WorkloadActionPreview,
	type WorkloadReplicaSetRef
} from '../lib/api/workloadActions';
import { clustersStore } from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const previewMock = vi.mocked(previewWorkloadAction);
const commitMock = vi.mocked(commitWorkloadAction);

function makeCronJob(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'batch/v1',
		kind: 'CronJob',
		metadata: {
			namespace: 'apps',
			name: 'backup-nightly',
			uid: 'cron-uid-01',
			resourceVersion: '1401',
			...(overrides.metadata || {})
		},
		spec: {
			schedule: '0 2 * * *',
			suspend: false,
			...(overrides.spec || {})
		}
	};
}

function makeDeployment(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'Deployment',
		metadata: {
			namespace: 'apps',
			name: 'web-frontend',
			uid: 'deploy-uid-01',
			resourceVersion: '901',
			...(overrides.metadata || {})
		},
		spec: {
			replicas: 3,
			...(overrides.spec || {})
		}
	};
}

const oldRs: WorkloadReplicaSetRef = {
	name: 'web-frontend-7f98d',
	uid: 'rs-uid-01',
	resourceVersion: '1001',
	revision: '1'
};

function deferred<T>() {
	let resolve!: (value: T | PromiseLike<T>) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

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

async function flush() {
	flushSync();
	await tick();
	await Promise.resolve();
	await tick();
	await Promise.resolve();
	flushSync();
}

function findButton(root: ParentNode, label: string): HTMLButtonElement {
	const found = Array.from(root.querySelectorAll('button')).find((b) =>
		b.textContent?.includes(label)
	);
	if (!found) throw new Error(`Button not found: ${label}`);
	return found;
}

function typeText(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
}

interface DialogProps {
	clusterId: string;
	action: WorkloadActionKind;
	source: RawResource;
	replicaSet?: WorkloadReplicaSetRef | null;
	targetEligible?: boolean;
	onClose: () => void;
	onAccepted: (info: unknown) => void;
	onRefresh?: () => void;
}

describe('WorkloadActionDialog', () => {
	let container: HTMLDivElement;
	let cleanups: Array<() => void>;

	beforeEach(() => {
		ensureDialogPolyfill();
		previewMock.mockReset();
		commitMock.mockReset();
		setLocale('en');
		clustersStore.set([
			{
				id: 'cluster-prod',
				displayName: 'Production EU',
				context: 'prod-eu',
				server: 'https://prod.example.com',
				source: 'upload',
				insecureTLS: false,
				status: 'connected'
			},
			{
				id: 'cluster-stage',
				displayName: 'Staging',
				context: 'stage',
				server: 'https://stage.example.com',
				source: 'upload',
				insecureTLS: false,
				status: 'connected'
			}
		]);
		container = document.createElement('div');
		document.body.appendChild(container);
		cleanups = [];
	});

	afterEach(() => {
		while (cleanups.length > 0) cleanups.pop()?.();
		container.remove();
		clustersStore.set([]);
		vi.useRealTimers();
		resetLocaleForTests();
	});

	function mountDialog(overrides: Partial<DialogProps> = {}) {
		const props: DialogProps = {
			clusterId: 'cluster-prod',
			action: 'runJob',
			source: makeCronJob(),
			replicaSet: null,
			targetEligible: true,
			onClose: vi.fn(),
			onAccepted: vi.fn(),
			onRefresh: vi.fn(),
			...overrides
		};
		const instance = mount(WorkloadActionDialog, { target: container, props });
		cleanups.push(() => {
			void unmount(instance);
		});
		const dialog = Array.from(container.querySelectorAll('dialog')).at(-1);
		if (!dialog) throw new Error('Expected native <dialog>');
		return { instance, dialog, props };
	}

	function mountClassDialog(overrides: Partial<DialogProps> = {}) {
		const props: DialogProps = {
			clusterId: 'cluster-prod',
			action: 'runJob',
			source: makeCronJob(),
			replicaSet: null,
			targetEligible: true,
			onClose: vi.fn(),
			onAccepted: vi.fn(),
			onRefresh: vi.fn(),
			...overrides
		};
		const instance = createClassComponent({
			component: WorkloadActionDialog,
			target: container,
			props
		});
		let destroyed = false;
		cleanups.push(() => {
			if (!destroyed) {
				destroyed = true;
				instance.$destroy();
			}
		});
		const dialog = Array.from(container.querySelectorAll('dialog')).at(-1);
		if (!dialog) throw new Error('Expected native <dialog>');
		return {
			instance,
			dialog,
			props,
			destroy() {
				if (!destroyed) {
					destroyed = true;
					instance.$destroy();
				}
			}
		};
	}

	it('runs CronJob runJob flow with editable manual name, plain before/after, exact typedName, and Job link', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-job-1',
			expiresAt: '2026-12-20T00:02:00Z',
			before: '<script>alert(1)</script> no manual job',
			after: 'Job/manual-backup-custom created'
		});
		commitMock.mockResolvedValueOnce({ accepted: true });

		const { instance, dialog, props } = mountClassDialog({
			source: makeCronJob({ spec: { schedule: '0 2 * * *', suspend: true } })
		});
		await flush();

		expect(dialog.open).toBe(true);
		expect(dialog.getAttribute('aria-modal')).toBe('true');
		expect(dialog.getAttribute('aria-labelledby')).toBeTruthy();
		expect(dialog.getAttribute('aria-describedby')).toBeTruthy();
		expect(dialog.textContent).toContain('Production EU');
		expect(dialog.textContent).toContain('apps');
		expect(dialog.textContent).toContain('backup-nightly');
		expect(dialog.textContent).toContain('independently of the schedule');
		expect(dialog.textContent).toContain('CronJob is suspended');

		const jobInput = dialog.querySelector<HTMLInputElement>('input[type="text"]');
		if (!jobInput) throw new Error('Expected job name input');
		expect(document.activeElement).toBe(jobInput);
		expect(validateManualJobName(jobInput.value)).toBe(true);
		expect(jobInput.value.startsWith('manual-backup-nightly-')).toBe(true);

		// Invalid job name blocks dry run.
		typeText(jobInput, 'invalid-prefix');
		await flush();
		expect(jobInput.getAttribute('aria-invalid')).toBe('true');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);
		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(previewMock).not.toHaveBeenCalled();

		// Valid custom name runs dry run.
		typeText(jobInput, 'manual-backup-custom');
		await flush();
		expect(jobInput.getAttribute('aria-invalid')).toBeNull();
		expect(findButton(dialog, 'Run dry run').disabled).toBe(false);

		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(previewMock).toHaveBeenCalledTimes(1);
		expect(previewMock).toHaveBeenCalledWith(
			'cluster-prod',
			{
				action: 'runJob',
				namespace: 'apps',
				name: 'backup-nightly',
				uid: 'cron-uid-01',
				resourceVersion: '1401',
				jobName: 'manual-backup-custom'
			},
			expect.any(AbortSignal)
		);

		const pres = dialog.querySelectorAll('pre');
		expect(pres).toHaveLength(2);
		expect(pres[0].textContent).toBe('<script>alert(1)</script> no manual job');
		expect(pres[0].querySelector('script')).toBeNull();
		expect(pres[1].textContent).toBe('Job/manual-backup-custom created');

		const inputs = dialog.querySelectorAll<HTMLInputElement>('input[type="text"]');
		const confirmInput = inputs[1];
		expect(document.activeElement).toBe(confirmInput);

		// Editing jobName invalidates ready preview.
		typeText(jobInput, 'manual-backup-custom-2');
		await flush();
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);
		expect(dialog.textContent).toContain('Preview invalidated');

		// Re-run dry run with edited jobName.
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-job-2',
			expiresAt: '2026-12-20T00:02:00Z',
			before: 'none',
			after: 'Job/manual-backup-custom-2'
		});
		findButton(dialog, 'Run dry run').click();
		await flush();

		const nextConfirmInput = dialog.querySelectorAll<HTMLInputElement>('input[type="text"]')[1];
		const runJobBtn = findButton(dialog, 'Run Job');
		expect(runJobBtn.disabled).toBe(true);

		typeText(nextConfirmInput, 'backup-nightly ');
		await flush();
		expect(runJobBtn.disabled).toBe(true);
		expect(nextConfirmInput.getAttribute('aria-invalid')).toBe('true');

		typeText(nextConfirmInput, 'backup-nightly');
		await flush();
		expect(runJobBtn.disabled).toBe(false);

		// Enter must not submit commit.
		nextConfirmInput.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
		);
		await flush();
		expect(commitMock).not.toHaveBeenCalled();

		runJobBtn.click();
		await flush();
		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(commitMock).toHaveBeenCalledWith(
			'cluster-prod',
			{
				action: 'runJob',
				namespace: 'apps',
				name: 'backup-nightly',
				uid: 'cron-uid-01',
				resourceVersion: '1401',
				jobName: 'manual-backup-custom-2'
			},
			'pv-job-2',
			'backup-nightly',
			expect.any(AbortSignal)
		);
		expect(props.onAccepted).toHaveBeenCalledWith({
			action: 'runJob',
			jobName: 'manual-backup-custom-2'
		});
		expect(dialog.textContent).toContain('Request accepted');
		const jobLink = dialog.querySelector<HTMLAnchorElement>('a');
		expect(jobLink?.getAttribute('href')).toBe(
			'/c/cluster-prod/resources/jobs/apps/manual-backup-custom-2'
		);

		// Refresh bumping resourceVersion after acceptance must preserve the accepted banner & link.
		flushSync(() => {
			instance.$set({ source: makeCronJob({ metadata: { namespace: 'apps', name: 'backup-nightly', uid: 'cron-uid-01', resourceVersion: '1402' } }) });
		});
		await flush();
		expect(dialog.textContent).toContain('Request accepted');
		expect(dialog.querySelector<HTMLAnchorElement>('a')?.getAttribute('href')).toBe(
			'/c/cluster-prod/resources/jobs/apps/manual-backup-custom-2'
		);
	});

	it('runs Deployment rollback flow with RU/EN full-template impact and exact RS ref', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-rb-1',
			expiresAt: '2026-12-20T00:02:00Z',
			before: 'rev 2: frontend:v2.0-rc1',
			after: 'rev 1: frontend:v1.0'
		});
		commitMock.mockResolvedValueOnce({ accepted: true });

		const { dialog, props } = mountDialog({
			action: 'rollback',
			source: makeDeployment(),
			replicaSet: oldRs
		});
		await flush();

		expect(dialog.textContent).toContain('full Pod template');
		expect(dialog.textContent).toContain('more than images');
		expect(dialog.textContent).toContain('web-frontend-7f98d (rev 1)');
		expect(document.activeElement).toBe(findButton(dialog, 'Run dry run'));

		setLocale('ru');
		await flush();
		expect(dialog.textContent).toContain('весь шаблон Pod');
		expect(dialog.textContent).toContain('не только образы');

		findButton(dialog, 'Запустить dry run').click();
		await flush();
		expect(previewMock).toHaveBeenCalledWith(
			'cluster-prod',
			{
				action: 'rollback',
				namespace: 'apps',
				name: 'web-frontend',
				uid: 'deploy-uid-01',
				resourceVersion: '901',
				replicaSet: oldRs
			},
			expect.any(AbortSignal)
		);

		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-frontend');
		await flush();
		findButton(dialog, 'Подтвердить откат').click();
		await flush();

		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(commitMock).toHaveBeenCalledWith(
			'cluster-prod',
			{
				action: 'rollback',
				namespace: 'apps',
				name: 'web-frontend',
				uid: 'deploy-uid-01',
				resourceVersion: '901',
				replicaSet: oldRs
			},
			'pv-rb-1',
			'web-frontend',
			expect.any(AbortSignal)
		);
		expect(props.onAccepted).toHaveBeenCalledWith({
			action: 'rollback',
			replicaSet: oldRs
		});
		expect(dialog.textContent).toContain('Запрос на откат принят');
	});

	it('prevents duplicate commits, blocks dismiss during commit, and keeps commit alive on RV bump', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-dup',
			expiresAt: '2026-12-20T00:05:00Z',
			before: 'rev 2',
			after: 'rev 1'
		});
		const pendingCommit = deferred<{ accepted: boolean }>();
		commitMock.mockReturnValueOnce(pendingCommit.promise);

		const { instance, dialog, props } = mountClassDialog({
			action: 'rollback',
			source: makeDeployment(),
			replicaSet: oldRs
		});
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-frontend');
		await flush();

		const confirmBtn = findButton(dialog, 'Confirm rollback');
		confirmBtn.click();
		confirmBtn.click();
		await flush();
		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(findButton(dialog, 'Cancel').disabled).toBe(true);

		const cancelEvent = new Event('cancel', { cancelable: true });
		dialog.dispatchEvent(cancelEvent);
		dialog.close();
		await flush();
		expect(cancelEvent.defaultPrevented).toBe(true);
		expect(dialog.open).toBe(true);
		expect(props.onClose).not.toHaveBeenCalled();

		// Watch RV bump while commit is in flight must not abort the commit.
		const commitSignal = commitMock.mock.calls[0]?.[4];
		flushSync(() => {
			instance.$set({
				source: makeDeployment({
					metadata: {
						namespace: 'apps',
						name: 'web-frontend',
						uid: 'deploy-uid-01',
						resourceVersion: '902'
					}
				})
			});
		});
		await flush();
		expect(commitSignal?.aborted).toBe(false);

		pendingCommit.resolve({ accepted: true });
		await flush();
		expect(props.onAccepted).toHaveBeenCalledTimes(1);
		expect(dialog.textContent).toContain('Rollback request accepted');
	});

	it('handles invalid preview metadata, expiry, HTTP 410/409/403, and unknown commit outcomes', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));

		previewMock
			.mockResolvedValueOnce({ previewId: '  ', expiresAt: '2026-12-20T00:02:00Z', before: '', after: '' })
			.mockResolvedValueOnce({ previewId: 'pv-bad-exp', expiresAt: 'nope', before: '', after: '' })
			.mockResolvedValueOnce({ previewId: 'pv-past', expiresAt: '2026-12-19T23:59:59Z', before: '', after: '' })
			.mockResolvedValueOnce({ previewId: 'pv-exp', expiresAt: '2026-12-20T00:00:04Z', before: 'a', after: 'b' })
			.mockResolvedValueOnce({ previewId: 'pv-410', expiresAt: '2026-12-20T00:05:00Z', before: 'a', after: 'b' })
			.mockResolvedValueOnce({ previewId: 'pv-409', expiresAt: '2026-12-20T00:05:00Z', before: 'a', after: 'b' })
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'Denied'))
			.mockResolvedValueOnce({ previewId: 'pv-unk', expiresAt: '2026-12-20T00:05:00Z', before: 'a', after: 'b' });

		commitMock
			.mockRejectedValueOnce(new ApiClientError(410, 'PREVIEW_EXPIRED', 'expired'))
			.mockRejectedValueOnce(new ApiClientError(409, 'RESOURCE_CHANGED', 'conflict'))
			.mockResolvedValueOnce({ accepted: false });

		const { dialog, props } = mountDialog({
			action: 'rollback',
			source: makeDeployment(),
			replicaSet: oldRs
		});
		await flush();

		// Empty previewId
		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Server did not return a preview ID');

		// Invalid expiresAt
		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Invalid preview expiration time');

		// Already expired
		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Preview expired');

		// Timer expiration
		findButton(dialog, 'New dry run').click();
		await flush();
		vi.advanceTimersByTime(4000);
		await flush();
		expect(dialog.textContent).toContain('Preview expired');
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);

		// HTTP 410 on commit
		findButton(dialog, 'New dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-frontend');
		await flush();
		findButton(dialog, 'Confirm rollback').click();
		await flush();
		expect(dialog.textContent).toContain('Preview expired');

		// HTTP 409 on commit
		findButton(dialog, 'New dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-frontend');
		await flush();
		findButton(dialog, 'Confirm rollback').click();
		await flush();
		expect(dialog.textContent).toContain('Conflict');

		// HTTP 403 on preview
		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Insufficient permissions');

		// Missing accepted: true -> unknown outcome blocks resubmit
		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-frontend');
		await flush();
		findButton(dialog, 'Confirm rollback').click();
		await flush();
		expect(dialog.textContent).toContain('Could not confirm the outcome');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);
		expect(Array.from(dialog.querySelectorAll('button')).some((b) => b.textContent?.includes('Confirm rollback'))).toBe(false);
		findButton(dialog, 'Refresh data').click();
		expect(props.onRefresh).toHaveBeenCalledTimes(1);
	});

	it('invalidates preview on context/eligibility changes and aborts pending requests on Escape/destroy', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));

		const latePreview = deferred<WorkloadActionPreview>();
		previewMock
			.mockResolvedValueOnce({
				previewId: 'pv-1',
				expiresAt: '2026-12-20T00:05:00Z',
				before: 'a',
				after: 'b'
			})
			.mockReturnValueOnce(latePreview.promise);

		const { instance, dialog, props } = mountClassDialog({
			action: 'rollback',
			source: makeDeployment(),
			replicaSet: oldRs
		});
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.querySelectorAll('pre')).toHaveLength(2);

		// Target becoming ineligible clears preview and disables dry run.
		flushSync(() => {
			instance.$set({ targetEligible: false });
		});
		await flush();
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);
		expect(dialog.textContent).toContain('Rollback is unavailable');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);

		// Restore eligibility and test cluster switch aborting pending preview.
		flushSync(() => {
			instance.$set({ targetEligible: true });
		});
		await flush();
		findButton(dialog, 'Run dry run').click();
		await flush();
		const signal = previewMock.mock.calls[1]?.[2];
		expect(signal?.aborted).toBe(false);

		flushSync(() => {
			instance.$set({ clusterId: 'cluster-stage' });
		});
		await flush();
		expect(signal?.aborted).toBe(true);
		expect(dialog.textContent).toContain('Staging');

		latePreview.resolve({
			previewId: 'pv-late',
			expiresAt: '2026-12-20T00:10:00Z',
			before: 'stale',
			after: 'stale'
		});
		await flush();
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);

		// Escape closes cleanly.
		dialog.dispatchEvent(new Event('cancel', { cancelable: true }));
		await flush();
		expect(props.onClose).toHaveBeenCalledTimes(1);
	});
});
