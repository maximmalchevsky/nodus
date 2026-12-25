import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { createClassComponent } from 'svelte/legacy';

vi.mock('../../api/gitops', () => ({
	previewGitOps: vi.fn(),
	commitGitOps: vi.fn(),
	gitOpsActionLabel: vi.fn((action: string, loc: string) => {
		const map: Record<string, { ru: string; en: string }> = {
			refresh: { ru: 'Обновить статус', en: 'Refresh status' },
			sync: { ru: 'Синхронизировать', en: 'Sync' },
			reconcile: { ru: 'Запустить reconcile', en: 'Reconcile' },
			suspend: { ru: 'Приостановить', en: 'Suspend' },
			resume: { ru: 'Возобновить', en: 'Resume' }
		};
		return map[action]?.[loc === 'en' ? 'en' : 'ru'] ?? action;
	})
}));

import GitOpsDialog from './GitOpsDialog.svelte';
import { ApiClientError } from '../../api/client';
import { commitGitOps, previewGitOps, type GitOpsAction, type GitOpsItem } from '../../api/gitops';
import { clustersStore } from '../../stores/clusters';
import { resetLocaleForTests, setLocale } from '../../i18n';

const previewMock = vi.mocked(previewGitOps);
const commitMock = vi.mocked(commitGitOps);

interface DialogProps {
	clusterId: string;
	item: GitOpsItem;
	action: GitOpsAction;
	onClose: () => void;
	onDone: () => void;
}

function makeItem(overrides: Partial<GitOpsItem> = {}): GitOpsItem {
	return {
		group: 'argoproj.io',
		version: 'v1alpha1',
		resource: 'applications',
		kind: 'Application',
		provider: 'Argo CD',
		namespace: 'argocd',
		name: 'payments-app',
		uid: 'uid-1',
		resourceVersion: '42',
		sync: 'OutOfSync',
		health: 'Healthy',
		ready: 'True',
		revision: 'abc1234',
		source: 'https://github.com/org/repo',
		path: 'apps/payments',
		destination: 'https://kubernetes.default.svc',
		project: 'default',
		updated: '2026-12-20T00:00:00Z',
		suspended: false,
		stale: false,
		conditions: [],
		actions: ['refresh', 'sync'],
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

describe('GitOpsDialog', () => {
	let container: HTMLDivElement;
	let cleanups: Array<() => void>;

	beforeEach(() => {
		ensureDialogPolyfill();
		vi.clearAllMocks();
		setLocale('en');
		clustersStore.set([
			{
				id: 'cluster-prod',
				displayName: 'Production EU',
				context: 'prod-eu-ctx',
				server: 'https://prod.example.com',
				source: 'upload',
				insecureTLS: false,
				status: 'connected'
			},
			{
				id: 'cluster-ctx-only',
				displayName: '',
				context: 'staging-ctx',
				server: 'https://staging.example.com',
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
			item: makeItem(),
			action: 'sync',
			onClose: vi.fn(),
			onDone: vi.fn(),
			...overrides
		};
		const instance = mount(GitOpsDialog, { target: container, props });
		cleanups.push(() => {
			void unmount(instance);
		});
		const dialog = Array.from(container.querySelectorAll('dialog')).at(-1);
		if (!dialog) throw new Error('Expected native <dialog> element');
		return { instance, dialog, props };
	}

	function mountClassDialog(overrides: Partial<DialogProps> = {}) {
		const props: DialogProps = {
			clusterId: 'cluster-prod',
			item: makeItem(),
			action: 'sync',
			onClose: vi.fn(),
			onDone: vi.fn(),
			...overrides
		};
		const instance = createClassComponent({
			component: GitOpsDialog,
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

	it('renders accessible native dialog with cluster display name, metadata, and waits for explicit dry run', async () => {
		const { dialog } = mountDialog();
		await flush();

		expect(dialog.open).toBe(true);
		expect(dialog.getAttribute('aria-modal')).toBe('true');
		expect(dialog.getAttribute('aria-labelledby')).toBeTruthy();
		expect(dialog.getAttribute('aria-describedby')).toBeTruthy();
		expect(dialog.textContent).toContain('Production EU');
		expect(dialog.textContent).toContain('argocd');
		expect(dialog.textContent).toContain('Application');
		expect(dialog.textContent).toContain('payments-app');
		expect(dialog.textContent).toContain('Argo CD');
		expect(dialog.textContent).toContain('Dry run validates the Kubernetes patch only, not controller outcomes.');
		expect(previewMock).not.toHaveBeenCalled();
		expect(findButton(dialog, 'Sync').disabled).toBe(true);
	});

	it('falls back to context and then clusterId when displayName is missing', async () => {
		const first = mountDialog({ clusterId: 'cluster-ctx-only' });
		await flush();
		expect(first.dialog.textContent).toContain('staging-ctx');

		const second = mountDialog({ clusterId: 'cluster-unknown' });
		await flush();
		expect(second.dialog.textContent).toContain('cluster-unknown');
	});

	it.each([
		{
			action: 'refresh' as GitOpsAction,
			provider: 'Argo CD' as const,
			en: 'normal status refresh',
			ru: 'обычное обновление статуса'
		},
		{
			action: 'sync' as GitOpsAction,
			provider: 'Argo CD' as const,
			en: 'pinned revision rollout',
			ru: 'выкат зафиксированной ревизии'
		},
		{
			action: 'reconcile' as GitOpsAction,
			provider: 'Flux' as const,
			en: 'Triggers reconciliation now',
			ru: 'Запускает reconciliation сейчас'
		},
		{
			action: 'suspend' as GitOpsAction,
			provider: 'Flux' as const,
			en: 'Pauses reconciliation',
			ru: 'Приостанавливает работу контроллера'
		},
		{
			action: 'resume' as GitOpsAction,
			provider: 'Flux' as const,
			en: 'Restarts reconciliation and may deploy changes',
			ru: 'Возобновляет работу контроллера и может развернуть изменения'
		}
	])('displays EN and RU implications for $action', async ({ action, provider, en, ru }) => {
		const item = makeItem({ provider, actions: [action] });
		const enView = mountDialog({ item, action });
		await flush();
		expect(enView.dialog.textContent).toContain(en);

		setLocale('ru');
		await flush();
		expect(enView.dialog.textContent).toContain(ru);
		expect(enView.dialog.textContent).toContain('только патч Kubernetes');
	});

	it('disables dry run and confirm when item.actions is empty or omits the action', async () => {
		const emptyView = mountDialog({ item: makeItem({ actions: [] }), action: 'sync' });
		await flush();
		expect(emptyView.dialog.textContent).toContain('This action is unavailable for this object.');
		expect(findButton(emptyView.dialog, 'Run dry run').disabled).toBe(true);
		expect(findButton(emptyView.dialog, 'Sync').disabled).toBe(true);
		findButton(emptyView.dialog, 'Run dry run').click();
		await flush();
		expect(previewMock).not.toHaveBeenCalled();

		const missingView = mountDialog({ item: makeItem({ actions: ['refresh'] }), action: 'sync' });
		await flush();
		expect(findButton(missingView.dialog, 'Run dry run').disabled).toBe(true);
		expect(findButton(missingView.dialog, 'Sync').disabled).toBe(true);
	});

	it('runs dry run, renders plain-text before/after safely, enforces exact name and blocks Enter submit', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));

		previewMock.mockResolvedValueOnce({
			previewId: 'pv-1',
			expiresAt: '2026-12-20T00:02:00Z',
			before: 'operation: <img src=x onerror=alert(1)>',
			after: 'operation.sync.revision: "abc1234"'
		});
		commitMock.mockResolvedValueOnce(undefined);

		const { dialog, props } = mountDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();

		expect(previewMock).toHaveBeenCalledTimes(1);
		expect(previewMock).toHaveBeenCalledWith(
			'cluster-prod',
			props.item,
			'sync',
			expect.any(AbortSignal)
		);

		const pres = dialog.querySelectorAll('pre');
		expect(pres).toHaveLength(2);
		expect(pres[0].textContent).toBe('operation: <img src=x onerror=alert(1)>');
		expect(pres[0].querySelector('img')).toBeNull();
		expect(pres[1].textContent).toBe('operation.sync.revision: "abc1234"');

		const input = dialog.querySelector<HTMLInputElement>('input[type="text"]');
		if (!input) throw new Error('Expected confirmation input');
		const confirmBtn = findButton(dialog, 'Sync');
		expect(confirmBtn.disabled).toBe(true);

		typeText(input, 'payments-app ');
		await flush();
		expect(confirmBtn.disabled).toBe(true);
		expect(input.getAttribute('aria-invalid')).toBe('true');

		typeText(input, 'Payments-App');
		await flush();
		expect(confirmBtn.disabled).toBe(true);

		typeText(input, 'payments-app');
		await flush();
		expect(confirmBtn.disabled).toBe(false);
		expect(input.getAttribute('aria-invalid')).toBeNull();

		input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
		await flush();
		expect(commitMock).not.toHaveBeenCalled();

		confirmBtn.click();
		await flush();

		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(commitMock).toHaveBeenCalledWith(
			'cluster-prod',
			props.item,
			'sync',
			'pv-1',
			'payments-app',
			expect.any(AbortSignal)
		);
		expect(props.onDone).toHaveBeenCalledTimes(1);
		expect(props.onClose).not.toHaveBeenCalled();
		expect(dialog.textContent).toContain('Action completed:');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);
	});

	it('avoids duplicate preview/commit requests and blocks dismissal during commit', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));
		const pendingPreview = deferred<{ previewId: string; expiresAt: string; before: string; after: string }>();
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
		expect(findButton(dialog, 'Running…').disabled).toBe(true);

		pendingPreview.resolve({
			previewId: 'pv-dup',
			expiresAt: '2026-12-20T00:05:00Z',
			before: 'suspend: false',
			after: 'suspend: true'
		});
		await flush();

		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'payments-app');
		await flush();

		const confirmBtn = findButton(dialog, 'Sync');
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

		pendingCommit.resolve(undefined);
		await flush();
		expect(props.onDone).toHaveBeenCalledTimes(1);
	});

	it('handles timer expiry, already-expired timestamp, invalid metadata, and HTTP 410', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));
		previewMock
			.mockResolvedValueOnce({ previewId: '   ', expiresAt: '2026-12-20T00:02:00Z', before: '', after: '' })
			.mockResolvedValueOnce({ previewId: 'pv-bad-ts', expiresAt: 'not-a-date', before: '', after: '' })
			.mockResolvedValueOnce({ previewId: 'pv-past', expiresAt: '2026-12-19T23:59:59Z', before: '', after: '' })
			.mockResolvedValueOnce({ previewId: 'pv-short', expiresAt: '2026-12-20T00:00:05Z', before: 'a', after: 'b' })
			.mockResolvedValueOnce({ previewId: 'pv-410', expiresAt: '2026-12-20T00:05:00Z', before: 'c', after: 'd' });
		commitMock.mockRejectedValueOnce(new ApiClientError(410, 'PREVIEW_EXPIRED', 'expired'));

		const { dialog } = mountDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Server did not return a preview ID.');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();

		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Invalid preview expiration time.');

		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Preview expired. Run dry run again.');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'New dry run').disabled).toBe(false);

		findButton(dialog, 'New dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'payments-app');
		await flush();
		expect(findButton(dialog, 'Sync').disabled).toBe(false);

		vi.advanceTimersByTime(5000);
		await flush();
		expect(dialog.textContent).toContain('Preview expired. Run dry run again.');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);
		expect(findButton(dialog, 'Sync').disabled).toBe(true);

		findButton(dialog, 'New dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'payments-app');
		await flush();
		findButton(dialog, 'Sync').click();
		await flush();
		expect(dialog.textContent).toContain('Preview expired. Run dry run again.');
		expect(findButton(dialog, 'New dry run').disabled).toBe(false);
		expect(findButton(dialog, 'Sync').disabled).toBe(true);
	});

	it('clears preview on failed re-run, localizes 403/409, and does not retry', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));
		setLocale('ru');
		previewMock
			.mockResolvedValueOnce({ previewId: 'pv-1', expiresAt: '2026-12-20T00:05:00Z', before: 'old', after: 'new' })
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'Raw denied'))
			.mockResolvedValueOnce({ previewId: 'pv-2', expiresAt: '2026-12-20T00:05:00Z', before: 'old2', after: 'new2' });
		commitMock.mockRejectedValueOnce(new ApiClientError(409, 'RESOURCE_CHANGED', 'Conflict'));

		const { dialog } = mountDialog();
		await flush();

		findButton(dialog, 'Запустить dry run').click();
		await flush();
		expect(dialog.querySelectorAll('pre')).toHaveLength(2);

		findButton(dialog, 'Повторить dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Недостаточно прав для выполнения операции.');
		expect(dialog.textContent).not.toContain('Raw denied');
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);
		expect(previewMock).toHaveBeenCalledTimes(2);

		findButton(dialog, 'Запустить dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'payments-app');
		await flush();
		findButton(dialog, 'Синхронизировать').click();
		await flush();
		expect(dialog.textContent).toContain('Объект изменился в кластере.');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(commitMock).toHaveBeenCalledTimes(1);
	});

	it.each([
		['502 server error', () => new ApiClientError(502, 'INTERNAL', 'Bad gateway')],
		['network error', () => new TypeError('Failed to fetch')],
		['external AbortError', () => new DOMException('Timeout', 'AbortError')]
	])('warns and blocks re-commit on unknown commit outcome (%s)', async (_label, makeErr) => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-unk',
			expiresAt: '2026-12-20T00:05:00Z',
			before: 'a',
			after: 'b'
		});
		const pendingCommit = deferred<void>();
		commitMock.mockReturnValueOnce(pendingCommit.promise);

		const { dialog, props } = mountDialog();
		await flush();
		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'payments-app');
		await flush();
		findButton(dialog, 'Sync').click();
		await flush();

		const showModalSpy = vi.spyOn(dialog, 'showModal').mockImplementationOnce(() => {
			throw new Error('blocked');
		});
		dialog.close();
		await flush();

		pendingCommit.reject(makeErr());
		await flush();
		showModalSpy.mockRestore();

		expect(dialog.open).toBe(true);
		expect(dialog.textContent).toContain('The action may have already run');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);
		expect(findButton(dialog, 'Close').disabled).toBe(false);
		expect(Array.from(dialog.querySelectorAll('button')).some((b) => b.textContent?.trim() === 'Sync')).toBe(false);
		expect(props.onDone).not.toHaveBeenCalled();

		findButton(dialog, 'Close').click();
		await flush();
		expect(props.onClose).toHaveBeenCalledTimes(1);
	});

	it('resets and aborts pending request on scope changes, keeping preview on equivalent item copy', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));
		const latePreview = deferred<{ previewId: string; expiresAt: string; before: string; after: string }>();
		previewMock
			.mockResolvedValueOnce({
				previewId: 'pv-ctx',
				expiresAt: '2026-12-20T00:05:00Z',
				before: 'a',
				after: 'b'
			})
			.mockReturnValueOnce(latePreview.promise);

		const { instance, dialog } = mountClassDialog();
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		typeText(dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'payments-app');
		await flush();
		expect(findButton(dialog, 'Sync').disabled).toBe(false);

		// Equivalent item object with reordered actions should not clear ready preview.
		flushSync(() => {
			instance.$set({ item: makeItem({ actions: ['sync', 'refresh'] }) });
		});
		await flush();
		expect(findButton(dialog, 'Sync').disabled).toBe(false);

		// Updating resourceVersion invalidates preview and typed name.
		flushSync(() => {
			instance.$set({ item: makeItem({ resourceVersion: '43' }) });
		});
		await flush();
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(findButton(dialog, 'Sync').disabled).toBe(true);

		// Switching clusterId aborts pending preview and ignores late result.
		findButton(dialog, 'Run dry run').click();
		await flush();
		const signal = previewMock.mock.calls[1]?.[3];
		expect(signal?.aborted).toBe(false);

		flushSync(() => {
			instance.$set({ clusterId: 'cluster-ctx-only' });
		});
		await flush();
		expect(signal?.aborted).toBe(true);

		latePreview.resolve({
			previewId: 'pv-late',
			expiresAt: '2026-12-20T00:10:00Z',
			before: 'stale',
			after: 'stale2'
		});
		await flush();
		expect(dialog.textContent).toContain('staging-ctx');
		expect(dialog.querySelector('input[type="text"]')).toBeNull();
		expect(dialog.querySelectorAll('pre')).toHaveLength(0);
	});

	it('aborts pending requests on Escape cancel and on destroy without spurious callbacks', async () => {
		const pendingPreview = deferred<{ previewId: string; expiresAt: string; before: string; after: string }>();
		previewMock.mockReturnValueOnce(pendingPreview.promise);

		const first = mountClassDialog();
		await flush();
		findButton(first.dialog, 'Run dry run').click();
		await flush();
		const previewSignal = previewMock.mock.calls[0]?.[3];
		expect(previewSignal?.aborted).toBe(false);

		first.dialog.dispatchEvent(new Event('cancel', { cancelable: true }));
		await flush();
		expect(previewSignal?.aborted).toBe(true);
		expect(first.props.onClose).toHaveBeenCalledTimes(1);
		first.destroy();

		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-destroy',
			expiresAt: '2026-12-20T00:05:00Z',
			before: 'a',
			after: 'b'
		});
		const pendingCommit = deferred<void>();
		commitMock.mockReturnValueOnce(pendingCommit.promise);

		const second = mountClassDialog();
		await flush();
		findButton(second.dialog, 'Run dry run').click();
		await flush();
		typeText(second.dialog.querySelector<HTMLInputElement>('input[type="text"]')!, 'payments-app');
		await flush();
		findButton(second.dialog, 'Sync').click();
		await flush();

		const commitSignal = commitMock.mock.calls[0]?.[5];
		expect(commitSignal?.aborted).toBe(false);

		second.destroy();
		expect(commitSignal?.aborted).toBe(true);
		pendingCommit.resolve(undefined);
		await flush();
		expect(second.props.onDone).not.toHaveBeenCalled();
		expect(second.props.onClose).not.toHaveBeenCalled();
	});
});
