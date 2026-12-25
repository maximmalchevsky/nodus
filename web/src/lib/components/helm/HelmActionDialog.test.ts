import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { createClassComponent } from 'svelte/legacy';

vi.mock('../../api/helm', () => ({
	previewHelm: vi.fn(),
	commitHelm: vi.fn()
}));

import HelmActionDialog from './HelmActionDialog.svelte';
import { ApiClientError } from '../../api/client';
import { commitHelm, previewHelm, type HelmAction, type HelmRelease } from '../../api/helm';
import { resetLocaleForTests, setLocale } from '../../i18n';

const previewMock = vi.mocked(previewHelm);
const commitMock = vi.mocked(commitHelm);

interface DialogProps {
	clusterId: string;
	action: HelmAction;
	current: HelmRelease;
	target: HelmRelease | null;
	onClose: () => void;
	onDone: () => void;
}

function makeRelease(overrides: Partial<HelmRelease> = {}): HelmRelease {
	return {
		namespace: 'prod',
		name: 'web-api',
		revision: 5,
		uid: 'uid-rev-5',
		resourceVersion: '105',
		chart: 'web-api',
		chartVersion: '2.4.0',
		appVersion: '1.9.0',
		status: 'deployed',
		updated: '2026-12-19T18:00:00Z',
		...overrides
	};
}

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
	flushSync();
}

function findButton(root: ParentNode, label: string): HTMLButtonElement {
	const found = Array.from(root.querySelectorAll('button')).find((btn) =>
		btn.textContent?.includes(label)
	);
	if (!found) throw new Error(`Button not found: ${label}`);
	return found;
}

function typeText(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
}

describe('HelmActionDialog', () => {
	let container: HTMLDivElement;
	let cleanups: Array<() => void>;

	beforeEach(() => {
		ensureDialogPolyfill();
		vi.clearAllMocks();
		setLocale('en');
		container = document.createElement('div');
		document.body.appendChild(container);
		cleanups = [];
	});

	afterEach(() => {
		while (cleanups.length > 0) {
			cleanups.pop()?.();
		}
		container.remove();
		vi.useRealTimers();
		resetLocaleForTests();
	});

	function mountDialog(overrides: Partial<DialogProps> = {}) {
		const props: DialogProps = {
			clusterId: 'cluster-prod',
			action: 'rollback',
			current: makeRelease(),
			target: makeRelease({
				revision: 3,
				uid: 'uid-rev-3',
				resourceVersion: '103',
				chartVersion: '2.2.1',
				appVersion: '1.8.0',
				status: 'superseded'
			}),
			onClose: vi.fn(),
			onDone: vi.fn(),
			...overrides
		};
		const instance = mount(HelmActionDialog, { target: container, props });
		cleanups.push(() => {
			void unmount(instance);
		});
		const dialog = container.querySelector('dialog');
		if (!dialog) throw new Error('Expected native <dialog> element');
		return { instance, dialog, props };
	}

	function mountClassDialog(overrides: Partial<DialogProps> = {}) {
		const props: DialogProps = {
			clusterId: 'cluster-prod',
			action: 'rollback',
			current: makeRelease(),
			target: makeRelease({
				revision: 3,
				uid: 'uid-rev-3',
				resourceVersion: '103',
				chartVersion: '2.2.1',
				appVersion: '1.8.0',
				status: 'superseded'
			}),
			onClose: vi.fn(),
			onDone: vi.fn(),
			...overrides
		};
		const instance = createClassComponent({
			component: HelmActionDialog,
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
		const dialog = container.querySelector('dialog');
		if (!dialog) throw new Error('Expected native <dialog> element');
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

	it('opens native dialog with rollback metadata and waits for explicit dry run', async () => {
		const { dialog } = mountDialog();
		await flush();

		expect(dialog.open).toBe(true);
		expect(dialog.getAttribute('aria-modal')).toBe('true');
		expect(dialog.textContent).toContain('Roll back Helm release');
		expect(dialog.textContent).toContain('cluster-prod');
		expect(dialog.textContent).toContain('prod');
		expect(dialog.textContent).toContain('#5');
		expect(dialog.textContent).toContain('web-api:2.4.0');
		expect(dialog.textContent).toContain('#3');
		expect(dialog.textContent).toContain('web-api:2.2.1');
		expect(dialog.textContent).toContain("Restores the selected revision's manifest as a new revision.");
		expect(dialog.textContent).toContain('without hooks');
		expect(dialog.textContent).toContain('Helm simulates the operation without saving changes');
		expect(previewMock).not.toHaveBeenCalled();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);
	});

	it('completes rollback only after dry run, exact name match, and explicit confirm click', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-rollback-1',
			expiresAt: '2026-12-19T20:02:00Z'
		});
		commitMock.mockResolvedValueOnce(undefined);

		const { dialog, props } = mountDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();

		expect(previewMock).toHaveBeenCalledTimes(1);
		expect(previewMock).toHaveBeenCalledWith(
			'cluster-prod',
			'rollback',
			props.current,
			props.target,
			expect.any(AbortSignal)
		);

		const input = dialog.querySelector<HTMLInputElement>('input[type="text"]');
		if (!input) throw new Error('Expected confirmation input');
		const confirmBtn = findButton(dialog, 'Confirm rollback');
		expect(confirmBtn.disabled).toBe(true);

		// Trailing whitespace and wrong case must not unlock confirm.
		typeText(input, 'web-api ');
		await flush();
		expect(confirmBtn.disabled).toBe(true);
		expect(input.getAttribute('aria-invalid')).toBe('true');

		typeText(input, 'Web-Api');
		await flush();
		expect(confirmBtn.disabled).toBe(true);

		typeText(input, 'web-api');
		await flush();
		expect(confirmBtn.disabled).toBe(false);
		expect(input.getAttribute('aria-invalid')).toBeNull();

		// Pressing Enter inside the input must not submit automatically.
		input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
		await flush();
		expect(commitMock).not.toHaveBeenCalled();

		confirmBtn.click();
		await flush();

		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(commitMock).toHaveBeenCalledWith(
			'cluster-prod',
			'rollback',
			props.current,
			props.target,
			'pv-rollback-1',
			'web-api',
			expect.any(AbortSignal)
		);
		expect(props.onDone).toHaveBeenCalledTimes(1);
		expect(props.onClose).not.toHaveBeenCalled();
		expect(dialog.textContent).toContain('Rollback completed.');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
	});

	it('renders uninstall flow with null target and keeps history / no-hooks notice', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-uninstall-1',
			expiresAt: '2026-12-19T20:01:00Z'
		});
		commitMock.mockResolvedValueOnce(undefined);

		const { dialog, props } = mountDialog({
			action: 'uninstall',
			target: null
		});
		await flush();

		expect(dialog.textContent).toContain('Uninstall Helm release');
		expect(dialog.textContent).toContain('Removes managed resources while keeping release history.');
		expect(dialog.textContent).toContain('without hooks');

		findButton(dialog, 'Run dry run').click();
		await flush();

		expect(previewMock).toHaveBeenCalledWith(
			'cluster-prod',
			'uninstall',
			props.current,
			null,
			expect.any(AbortSignal)
		);

		const input = dialog.querySelector<HTMLInputElement>('input[type="text"]')!;
		typeText(input, 'web-api');
		await flush();

		findButton(dialog, 'Confirm uninstall').click();
		await flush();

		expect(commitMock).toHaveBeenCalledWith(
			'cluster-prod',
			'uninstall',
			props.current,
			null,
			'pv-uninstall-1',
			'web-api',
			expect.any(AbortSignal)
		);
		expect(props.onDone).toHaveBeenCalledTimes(1);
		expect(dialog.textContent).toContain('Uninstall completed.');
	});

	it('prevents repeat requests and blocks cancel while commit is in flight', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		const pendingPreview = deferred<{ previewId: string; expiresAt: string }>();
		const pendingCommit = deferred<void>();
		previewMock.mockReturnValueOnce(pendingPreview.promise);
		commitMock.mockReturnValueOnce(pendingCommit.promise);

		const { dialog, props } = mountDialog();
		await flush();

		const previewBtn = findButton(dialog, 'Run dry run');
		previewBtn.click();
		previewBtn.click();
		await flush();
		expect(previewMock).toHaveBeenCalledTimes(1);
		expect(findButton(dialog, 'Running dry run…').disabled).toBe(true);

		pendingPreview.resolve({
			previewId: 'pv-1',
			expiresAt: '2026-12-19T20:05:00Z'
		});
		await flush();

		const input = dialog.querySelector<HTMLInputElement>('input[type="text"]')!;
		typeText(input, 'web-api');
		await flush();

		const confirmBtn = findButton(dialog, 'Confirm rollback');
		confirmBtn.click();
		confirmBtn.click();
		await flush();
		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(findButton(dialog, 'Cancel').disabled).toBe(true);

		const cancelEvent = new Event('cancel', { cancelable: true });
		dialog.dispatchEvent(cancelEvent);
		await flush();
		expect(cancelEvent.defaultPrevented).toBe(true);
		expect(dialog.open).toBe(true);
		expect(props.onClose).not.toHaveBeenCalled();

		pendingCommit.resolve(undefined);
		await flush();
		expect(props.onDone).toHaveBeenCalledTimes(1);
	});

	it('transitions to expired state on timer and on HTTP 410 from commit', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		previewMock
			.mockResolvedValueOnce({
				previewId: 'pv-short',
				expiresAt: '2026-12-19T20:00:05Z'
			})
			.mockResolvedValueOnce({
				previewId: 'pv-server-exp',
				expiresAt: '2026-12-19T20:05:00Z'
			});
		commitMock.mockRejectedValueOnce(new ApiClientError(410, 'PREVIEW_EXPIRED', 'Preview expired'));

		const { dialog } = mountDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();

		const input = dialog.querySelector<HTMLInputElement>('input[type="text"]')!;
		typeText(input, 'web-api');
		await flush();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(false);

		vi.advanceTimersByTime(5000);
		await flush();

		expect(dialog.textContent).toContain('Preview expired.');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);

		findButton(dialog, 'Run new dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		findButton(dialog, 'Confirm rollback').click();
		await flush();

		expect(dialog.textContent).toContain('Preview expired.');
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);
		expect(findButton(dialog, 'Run new dry run').disabled).toBe(false);
	});

	it('handles already-expired expiresAt without unlocking confirm', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-old',
			expiresAt: '2026-12-19T19:59:59Z'
		});

		const { dialog } = mountDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();

		expect(dialog.textContent).toContain('Preview expired.');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);
	});

	it('clears stale preview after failed re-run or failed commit', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		previewMock
			.mockResolvedValueOnce({
				previewId: 'pv-1',
				expiresAt: '2026-12-19T20:05:00Z'
			})
			.mockRejectedValueOnce(new ApiClientError(500, 'INTERNAL', 'Dry run failed'))
			.mockResolvedValueOnce({
				previewId: 'pv-2',
				expiresAt: '2026-12-19T20:05:00Z'
			});
		commitMock.mockRejectedValueOnce(new ApiClientError(409, 'RESOURCE_CHANGED', 'Conflict'));

		const { dialog } = mountDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.querySelector('input[type="text"]')).not.toBeNull();

		findButton(dialog, 'Re-run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Dry run failed');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);

		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		findButton(dialog, 'Confirm rollback').click();
		await flush();

		expect(dialog.textContent).toContain('Release changed in the cluster.');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);
	});

	it('invalidates preview and aborts pending request when context changes', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		const latePreview = deferred<{ previewId: string; expiresAt: string }>();
		previewMock
			.mockResolvedValueOnce({
				previewId: 'pv-old-ctx',
				expiresAt: '2026-12-19T20:05:00Z'
			})
			.mockReturnValueOnce(latePreview.promise);

		const { instance, dialog } = mountClassDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(false);

		// Change target revision -> clears ready preview and typed name.
		flushSync(() => {
			instance.$set({
				target: makeRelease({
					revision: 2,
					uid: 'uid-rev-2',
					resourceVersion: '102',
					chartVersion: '2.1.0',
					status: 'superseded'
				})
			});
		});
		await flush();

		expect(dialog.textContent).toContain('#2');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);

		// Start a pending preview, then switch clusterId -> abort and ignore late response.
		findButton(dialog, 'Run dry run').click();
		await flush();
		const secondSignal = previewMock.mock.calls[1]?.[4];
		expect(secondSignal?.aborted).toBe(false);

		flushSync(() => {
			instance.$set({ clusterId: 'cluster-staging' });
		});
		await flush();
		expect(secondSignal?.aborted).toBe(true);

		latePreview.resolve({
			previewId: 'pv-stale',
			expiresAt: '2026-12-19T20:10:00Z'
		});
		await flush();
		expect(dialog.textContent).toContain('cluster-staging');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);
	});

	it('aborts pending requests on destroy and on Escape cancel during preview', async () => {
		const pendingPreview = deferred<{ previewId: string; expiresAt: string }>();
		previewMock.mockReturnValueOnce(pendingPreview.promise);

		const first = mountClassDialog();
		await flush();
		findButton(first.dialog, 'Run dry run').click();
		await flush();
		const previewSignal = previewMock.mock.calls[0]?.[4];
		expect(previewSignal?.aborted).toBe(false);

		first.dialog.dispatchEvent(new Event('cancel', { cancelable: true }));
		await flush();
		expect(previewSignal?.aborted).toBe(true);
		expect(first.props.onClose).toHaveBeenCalledTimes(1);
		first.destroy();

		// Unmount during pending commit aborts commit signal without calling callbacks.
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-destroy',
			expiresAt: '2026-12-19T20:05:00Z'
		});
		const pendingCommit = deferred<void>();
		commitMock.mockReturnValueOnce(pendingCommit.promise);

		const second = mountClassDialog();
		await flush();
		findButton(second.dialog, 'Run dry run').click();
		await flush();
		typeText(second.dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		findButton(second.dialog, 'Confirm rollback').click();
		await flush();

		const commitSignal = commitMock.mock.calls[0]?.[6];
		expect(commitSignal?.aborted).toBe(false);

		second.destroy();
		expect(commitSignal?.aborted).toBe(true);
		pendingCommit.resolve(undefined);
		await flush();
		expect(second.props.onDone).not.toHaveBeenCalled();
		expect(second.props.onClose).not.toHaveBeenCalled();
	});

	it('blocks dry run and confirm when rollback target is missing and renders Russian copy', async () => {
		setLocale('ru');
		const { dialog } = mountDialog({
			action: 'rollback',
			target: null
		});
		await flush();

		expect(dialog.textContent).toContain('Откат Helm-релиза');
		expect(dialog.textContent).toContain('Для отката выберите целевую ревизию.');
		expect(dialog.textContent).toContain('Хуки отключены.');
		expect(dialog.textContent).toContain('Helm проверит операцию без сохранения.');
		expect(findButton(dialog, 'Запустить dry run').disabled).toBe(true);
		expect(findButton(dialog, 'Подтвердить откат').disabled).toBe(true);
	});

	it('keeps dialog open and does not abort commit on forced close or non-cancelable Escape', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-forced-close',
			expiresAt: '2026-12-19T20:05:00Z'
		});
		const pendingCommit = deferred<void>();
		commitMock.mockReturnValueOnce(pendingCommit.promise);

		const { dialog, props } = mountDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		findButton(dialog, 'Confirm rollback').click();
		await flush();

		const commitSignal = commitMock.mock.calls[0]?.[6];
		expect(commitSignal?.aborted).toBe(false);

		const nonCancelableEscape = new Event('cancel', { cancelable: false });
		dialog.dispatchEvent(nonCancelableEscape);
		dialog.close();
		await flush();

		expect(commitSignal?.aborted).toBe(false);
		expect(dialog.open).toBe(true);
		expect(props.onClose).not.toHaveBeenCalled();
		expect(findButton(dialog, 'Cancel').disabled).toBe(true);
		expect(findButton(dialog, 'Rolling back…').disabled).toBe(true);

		pendingCommit.resolve(undefined);
		await flush();
		expect(props.onDone).toHaveBeenCalledTimes(1);
		expect(props.onClose).not.toHaveBeenCalled();
	});

	it('reopens after forced close failure and warns on HELM_RESULT_UNKNOWN without allowing re-commit', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-unknown-502',
			expiresAt: '2026-12-19T20:05:00Z'
		});
		const pendingCommit = deferred<void>();
		commitMock.mockReturnValueOnce(pendingCommit.promise);

		const { dialog, props } = mountDialog();
		await flush();
		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		findButton(dialog, 'Confirm rollback').click();
		await flush();

		const showModalSpy = vi.spyOn(dialog, 'showModal').mockImplementationOnce(() => {
			throw new Error('blocked');
		});
		const commitSignal = commitMock.mock.calls[0]?.[6];
		dialog.close();
		await flush();
		expect(commitSignal?.aborted).toBe(false);
		expect(props.onClose).not.toHaveBeenCalled();

		pendingCommit.reject(
			new ApiClientError(502, 'HELM_RESULT_UNKNOWN', 'Helm did not confirm completion.')
		);
		await flush();
		showModalSpy.mockRestore();

		expect(dialog.open).toBe(true);
		expect(props.onDone).not.toHaveBeenCalled();
		expect(props.onClose).not.toHaveBeenCalled();
		expect(dialog.querySelector('.helm-banner-warn')?.textContent).toContain(
			'may have already completed'
		);
		expect(dialog.querySelector('.helm-banner-warn')?.textContent).toContain(
			'Refresh release history'
		);
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);
		expect(findButton(dialog, 'Close').disabled).toBe(false);
		expect(
			Array.from(dialog.querySelectorAll('button')).some((b) =>
				b.textContent?.includes('Confirm rollback')
			)
		).toBe(false);

		findButton(dialog, 'Close').click();
		await flush();
		expect(props.onClose).toHaveBeenCalledTimes(1);
	});

	it.each([
		['network error', () => new TypeError('Failed to fetch')],
		['external AbortError', () => new DOMException('Timed out', 'AbortError')]
	])('warns in Russian and blocks re-commit on %s during commit', async (_label, makeErr) => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		setLocale('ru');
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-unknown-ru',
			expiresAt: '2026-12-19T20:05:00Z'
		});
		commitMock.mockRejectedValueOnce(makeErr());

		const { dialog, props } = mountDialog();
		await flush();
		findButton(dialog, 'Запустить dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		findButton(dialog, 'Подтвердить откат').click();
		await flush();

		const warnText = dialog.querySelector('.helm-banner-warn')?.textContent ?? '';
		expect(warnText).toContain('Возможно, операция уже завершилась');
		expect(warnText).toContain('Обновите историю релиза');
		expect(findButton(dialog, 'Запустить dry run').disabled).toBe(true);
		expect(findButton(dialog, 'Закрыть').disabled).toBe(false);
		expect(props.onDone).not.toHaveBeenCalled();
	});

	it.each([
		{
			label: 'target revision equals current',
			current: undefined,
			target: { revision: 5, status: 'superseded' },
			allowed: false,
			expected: 'Cannot roll back to the current revision.'
		},
		{
			label: 'target revision newer than current',
			current: undefined,
			target: { revision: 6, status: 'superseded' },
			allowed: false,
			expected: 'Cannot roll back to a newer revision.'
		},
		{
			label: 'target status is failed',
			current: undefined,
			target: { revision: 3, status: 'failed' },
			allowed: false,
			expected: 'status deployed or superseded'
		},
		{
			label: 'target status is uninstalled',
			current: undefined,
			target: { revision: 3, status: 'uninstalled' },
			allowed: false,
			expected: 'status deployed or superseded'
		},
		{
			label: 'current status is uninstalled',
			current: { status: 'uninstalled' },
			target: { revision: 3, status: 'superseded' },
			allowed: false,
			expected: 'current revision is deployed or failed'
		},
		{
			label: 'current failed and older target deployed',
			current: { status: 'failed' },
			target: { revision: 3, status: 'deployed' },
			allowed: true,
			expected: undefined
		},
		{
			label: 'current deployed and older target superseded',
			current: { status: 'deployed' },
			target: { revision: 3, status: 'superseded' },
			allowed: true,
			expected: undefined
		}
	])('validates rollback target when $label', async ({ current, target, allowed, expected }) => {
		const { dialog } = mountDialog({
			action: 'rollback',
			current: makeRelease(current),
			target: makeRelease({
				uid: 'uid-rev-3',
				resourceVersion: '103',
				chartVersion: '2.2.1',
				...target
			})
		});
		await flush();

		expect(findButton(dialog, 'Run dry run').disabled).toBe(!allowed);
		expect(findButton(dialog, 'Confirm rollback').disabled).toBe(true);
		if (expected) {
			expect(dialog.textContent).toContain(expected);
		}
	});

	it('localizes 403/FORBIDDEN errors before raw err.message on preview and commit', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-19T20:00:00Z'));
		setLocale('ru');

		previewMock
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'Helm actions are disabled'))
			.mockResolvedValueOnce({
				previewId: 'pv-403',
				expiresAt: '2026-12-19T20:05:00Z'
			});
		commitMock.mockRejectedValueOnce(new ApiClientError(403, 'CUSTOM_DENIED', 'Server denied'));

		const { dialog } = mountDialog();
		await flush();

		findButton(dialog, 'Запустить dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Недостаточно прав для выполнения операции.');
		expect(dialog.textContent).not.toContain('Helm actions are disabled');

		findButton(dialog, 'Запустить dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'web-api');
		await flush();
		findButton(dialog, 'Подтвердить откат').click();
		await flush();

		expect(dialog.textContent).toContain('Недостаточно прав для выполнения операции.');
		expect(dialog.textContent).not.toContain('Server denied');
	});
});
