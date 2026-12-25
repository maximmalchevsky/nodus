import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { createClassComponent } from 'svelte/legacy';

vi.mock('../../api/helm', async () => {
	const actual = await vi.importActual<typeof import('../../api/helm')>('../../api/helm');
	return {
		...actual,
		previewHelmChart: vi.fn(),
		commitHelmChart: vi.fn()
	};
});

import HelmChartDialog from './HelmChartDialog.svelte';
import { ApiClientError } from '../../api/client';
import {
	HELM_MAX_CHART_BYTES,
	HELM_MAX_VALUES_BYTES,
	commitHelmChart,
	previewHelmChart,
	type HelmChartAction,
	type HelmRelease
} from '../../api/helm';
import { resetLocaleForTests, setLocale } from '../../i18n';

const previewMock = vi.mocked(previewHelmChart);
const commitMock = vi.mocked(commitHelmChart);

interface Props {
	clusterId: string;
	action: HelmChartAction;
	initialNamespace?: string;
	availableNamespaces?: string[];
	current?: HelmRelease | null;
	clusterProtected?: boolean;
	onClose: () => void;
	onDone: (result: { namespace: string; name: string }) => void;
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
		updated: '2026-12-23T12:00:00Z',
		...overrides
	};
}

function makeChartFile(name = 'web-api-3.0.0.tgz', bytes = new Uint8Array([0x1f, 0x8b, 0x08, 0x01])) {
	return new File([bytes], name, { type: 'application/gzip' });
}

function deferred<T>() {
	let resolve!: (value: T) => void;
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
	await new Promise((r) => setTimeout(r, 0));
	flushSync();
}

function findButton(root: ParentNode, label: string): HTMLButtonElement {
	const found = Array.from(root.querySelectorAll('button')).find((btn) =>
		btn.textContent?.includes(label)
	);
	if (!found) throw new Error(`Button not found: ${label}`);
	return found;
}

function typeInput(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
}

function selectFile(input: HTMLInputElement, file: File) {
	Object.defineProperty(input, 'files', { configurable: true, value: [file] });
	input.dispatchEvent(new Event('change', { bubbles: true }));
}

describe('HelmChartDialog', () => {
	let container: HTMLDivElement;
	let cleanups: Array<() => void> = [];

	function clearStorageIfAvailable() {
		if (typeof localStorage !== 'undefined' && typeof localStorage.clear === 'function') {
			localStorage.clear();
		}
		if (typeof sessionStorage !== 'undefined' && typeof sessionStorage.clear === 'function') {
			sessionStorage.clear();
		}
	}

	function storageSnapshot(storage: Storage | undefined): Record<string, string | null> {
		if (!storage || typeof storage.length !== 'number') return {};
		const entries: Record<string, string | null> = {};
		for (let i = 0; i < storage.length; i++) {
			const key = storage.key(i);
			if (key !== null) entries[key] = storage.getItem(key);
		}
		return entries;
	}

	beforeEach(() => {
		ensureDialogPolyfill();
		vi.clearAllMocks();
		clearStorageIfAvailable();
		setLocale('en');
		container = document.createElement('div');
		document.body.appendChild(container);
		cleanups = [];
	});

	afterEach(() => {
		while (cleanups.length > 0) cleanups.pop()?.();
		container?.remove();
		clearStorageIfAvailable();
		vi.useRealTimers();
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	function mountDialog(overrides: Partial<Props> = {}) {
		const props: Props = {
			clusterId: 'cluster-prod',
			action: 'install',
			initialNamespace: 'apps',
			availableNamespaces: ['apps', 'staging'],
			onClose: vi.fn(),
			onDone: vi.fn(),
			...overrides
		};
		const instance = mount(HelmChartDialog, { target: container, props });
		cleanups.push(() => {
			void unmount(instance);
		});
		const dialog = container.querySelector('dialog');
		if (!dialog) throw new Error('Expected <dialog>');
		return { dialog, props };
	}

	function mountClassDialog(overrides: Partial<Props> = {}) {
		const props: Props = {
			clusterId: 'cluster-prod',
			action: 'upgrade',
			current: makeRelease(),
			onClose: vi.fn(),
			onDone: vi.fn(),
			...overrides
		};
		const instance = createClassComponent({ component: HelmChartDialog, target: container, props });
		let destroyed = false;
		cleanups.push(() => {
			if (!destroyed) {
				destroyed = true;
				instance.$destroy();
			}
		});
		const dialog = container.querySelector('dialog')!;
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

	it('completes install flow with exact zero identity, chartBase64, valuesYaml, and clears storage/logs', async () => {
		const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
		const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-install-1',
			expiresAt: new Date(Date.now() + 120_000).toISOString()
		});
		commitMock.mockResolvedValueOnce(undefined);

		const initialLocalStorage = storageSnapshot(
			typeof localStorage === 'undefined' ? undefined : localStorage
		);
		const initialSessionStorage = storageSnapshot(
			typeof sessionStorage === 'undefined' ? undefined : sessionStorage
		);
		// Only the test harness locale preference set in beforeEach may exist in localStorage.
		expect(Object.keys(initialLocalStorage).every((k) => k === 'nodus_locale_v1')).toBe(true);
		expect(initialSessionStorage).toEqual({});

		const { dialog, props } = mountDialog();
		await flush();

		expect(dialog.textContent).toContain('Install Helm chart');
		expect(dialog.textContent).toContain('Local .tgz only');
		expect(dialog.textContent).toContain('no declared dependencies or nested archives');
		expect(dialog.textContent).toContain('Browser fields are cleared when closed');
		expect(dialog.textContent).toContain('Use trusted charts only');
		expect(dialog.textContent).not.toContain('stay in memory only');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);
		expect(previewMock).not.toHaveBeenCalled();

		const inputs = dialog.querySelectorAll<HTMLInputElement>('input[type="text"]');
		const nsInput = inputs[0]!;
		const nameInput = inputs[1]!;
		const fileInput = dialog.querySelector<HTMLInputElement>('input[type="file"]')!;
		const valuesInput = dialog.querySelector<HTMLTextAreaElement>('textarea')!;

		expect(nsInput.value).toBe('apps');
		typeInput(nameInput, 'new-release');
		selectFile(fileInput, makeChartFile('demo-1.0.0.tgz'));
		typeInput(valuesInput, 'secretToken: do-not-log\n');
		await flush();

		expect(dialog.textContent).toContain('demo-1.0.0.tgz');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(false);

		findButton(dialog, 'Run dry run').click();
		await flush();

		const expectedB64 = btoa(String.fromCharCode(0x1f, 0x8b, 0x08, 0x01));
		expect(previewMock).toHaveBeenCalledWith(
			'cluster-prod',
			'install',
			{ namespace: 'apps', name: 'new-release', revision: 0, uid: '', resourceVersion: '' },
			{ chartBase64: expectedB64, valuesYaml: 'secretToken: do-not-log\n' },
			expect.any(AbortSignal)
		);

		const confirmInput = dialog.querySelector<HTMLInputElement>('input.helm-confirm-input')!;
		const confirmBtn = findButton(dialog, 'Confirm install');
		expect(confirmBtn.disabled).toBe(true);

		typeInput(confirmInput, 'new-release ');
		await flush();
		expect(confirmBtn.disabled).toBe(true);

		typeInput(confirmInput, 'new-release');
		await flush();
		expect(confirmBtn.disabled).toBe(false);

		// Enter must not submit.
		confirmInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
		await flush();
		expect(commitMock).not.toHaveBeenCalled();

		confirmBtn.click();
		await flush();

		expect(commitMock).toHaveBeenCalledWith(
			'cluster-prod',
			'install',
			{ namespace: 'apps', name: 'new-release', revision: 0, uid: '', resourceVersion: '' },
			{ chartBase64: expectedB64, valuesYaml: 'secretToken: do-not-log\n' },
			'pv-install-1',
			'new-release',
			expect.any(AbortSignal)
		);
		expect(props.onDone).toHaveBeenCalledWith({ namespace: 'apps', name: 'new-release' });
		expect(valuesInput.value).toBe('');
		expect(
			storageSnapshot(typeof localStorage === 'undefined' ? undefined : localStorage)
		).toEqual(initialLocalStorage);
		expect(
			storageSnapshot(typeof sessionStorage === 'undefined' ? undefined : sessionStorage)
		).toEqual(initialSessionStorage);
		expect(logSpy).not.toHaveBeenCalled();
		expect(errorSpy).not.toHaveBeenCalled();
	});

	it('sends exact current identity for upgrade and documents --reuse-values', async () => {
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-upg-1',
			expiresAt: new Date(Date.now() + 120_000).toISOString()
		});
		commitMock.mockResolvedValueOnce(undefined);

		const current = makeRelease();
		const { dialog, props } = mountDialog({ action: 'upgrade', current });
		await flush();

		expect(dialog.textContent).toContain('Upgrade Helm release');
		expect(dialog.textContent).toContain('--reuse-values');
		expect(dialog.textContent).toContain('#5');
		expect(dialog.textContent).toContain('web-api:2.4.0');

		selectFile(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, makeChartFile('web-api-3.0.0.tgz'));
		typeInput(dialog.querySelector<HTMLTextAreaElement>('textarea')!, 'replicas: 3\n');
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();

		expect(previewMock).toHaveBeenCalledWith(
			'cluster-prod',
			'upgrade',
			{
				namespace: 'prod',
				name: 'web-api',
				revision: 5,
				uid: 'uid-rev-5',
				resourceVersion: '105'
			},
			{
				chartBase64: btoa(String.fromCharCode(0x1f, 0x8b, 0x08, 0x01)),
				valuesYaml: 'replicas: 3\n'
			},
			expect.any(AbortSignal)
		);

		typeInput(dialog.querySelector<HTMLInputElement>('input.helm-confirm-input')!, 'web-api');
		await flush();
		findButton(dialog, 'Confirm upgrade').click();
		await flush();

		expect(props.onDone).toHaveBeenCalledWith({ namespace: 'prod', name: 'web-api' });
	});

	it('rejects invalid chart files and oversized UTF-8 values', async () => {
		const { dialog } = mountDialog();
		await flush();

		const nameInput = dialog.querySelectorAll<HTMLInputElement>('input[type="text"]')[1]!;
		const fileInput = dialog.querySelector<HTMLInputElement>('input[type="file"]')!;
		const valuesInput = dialog.querySelector<HTMLTextAreaElement>('textarea')!;

		typeInput(nameInput, 'valid-app');

		selectFile(fileInput, makeChartFile('not-a-chart.zip'));
		await flush();
		expect(dialog.textContent).toContain('Select a local packaged Helm chart');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);

		selectFile(fileInput, makeChartFile('empty.tgz', new Uint8Array([])));
		await flush();
		expect(dialog.textContent).toContain('empty');

		selectFile(fileInput, makeChartFile('huge.tgz', new Uint8Array(HELM_MAX_CHART_BYTES + 1)));
		await flush();
		expect(dialog.textContent).toContain('exceeds the 1.00 MiB limit');

		selectFile(fileInput, makeChartFile('ok.tgz'));
		await flush();
		expect(findButton(dialog, 'Run dry run').disabled).toBe(false);

		// Multi-byte Cyrillic exceeds 64 KiB UTF-8 at (64 KiB / 2) + 1 characters.
		typeInput(valuesInput, 'я'.repeat(HELM_MAX_VALUES_BYTES / 2 + 1));
		await flush();
		expect(dialog.textContent).toContain('exceeds the 64 KiB UTF-8 limit');
		expect(valuesInput.getAttribute('aria-invalid')).toBe('true');
		expect(findButton(dialog, 'Run dry run').disabled).toBe(true);
	});

	it('invalidates preview on values edit, file removal, or context change and aborts pending preview', async () => {
		const pending = deferred<{ previewId: string; expiresAt: string }>();
		previewMock
			.mockResolvedValueOnce({
				previewId: 'pv-1',
				expiresAt: new Date(Date.now() + 120_000).toISOString()
			})
			.mockReturnValueOnce(pending.promise);

		const { instance, dialog } = mountClassDialog();
		await flush();

		const fileInput = dialog.querySelector<HTMLInputElement>('input[type="file"]')!;
		const valuesInput = dialog.querySelector<HTMLTextAreaElement>('textarea')!;
		selectFile(fileInput, makeChartFile('v1.tgz'));
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();
		expect(dialog.querySelector('input.helm-confirm-input')).not.toBeNull();

		// Editing values invalidates ready preview.
		typeInput(valuesInput, 'key: changed\n');
		await flush();
		expect(dialog.querySelector('input.helm-confirm-input')).toBeNull();
		expect(findButton(dialog, 'Confirm upgrade').disabled).toBe(true);

		// Start pending preview then switch current revision -> abort.
		findButton(dialog, 'Run dry run').click();
		await flush();
		const signal = previewMock.mock.calls[1]?.[4];
		expect(signal?.aborted).toBe(false);

		flushSync(() => {
			instance.$set({ current: makeRelease({ revision: 6, uid: 'uid-6', resourceVersion: '106' }) });
		});
		await flush();
		expect(signal?.aborted).toBe(true);

		pending.resolve({ previewId: 'pv-stale', expiresAt: new Date(Date.now() + 120_000).toISOString() });
		await flush();
		expect(dialog.querySelector('input.helm-confirm-input')).toBeNull();
	});

	it('blocks preview/confirm when protected and localizes CLUSTER_PROTECTED and unknown commit outcome', async () => {
		setLocale('ru');
		const protectedView = mountDialog({ clusterProtected: true });
		await flush();
		expect(protectedView.dialog.textContent).toContain('Кластер защищён от изменений');
		expect(findButton(protectedView.dialog, 'Запустить dry run').disabled).toBe(true);
		protectedView.dialog.close();
		await flush();

		// Unmount first instance cleanly before mounting next.
		while (cleanups.length > 0) cleanups.pop()?.();

		previewMock
			.mockRejectedValueOnce(new ApiClientError(403, 'CLUSTER_PROTECTED', 'protected'))
			.mockResolvedValueOnce({
				previewId: 'pv-ru',
				expiresAt: new Date(Date.now() + 120_000).toISOString()
			});
		commitMock.mockRejectedValueOnce(
			new ApiClientError(502, 'HELM_RESULT_UNKNOWN', 'unknown')
		);

		const { dialog, props } = mountDialog({ action: 'upgrade', current: makeRelease() });
		await flush();

		selectFile(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, makeChartFile('ru.tgz'));
		await flush();

		findButton(dialog, 'Запустить dry run').click();
		await flush();
		expect(dialog.textContent).toContain('Кластер защищён от изменений');

		findButton(dialog, 'Запустить dry run').click();
		await flush();
		typeInput(dialog.querySelector<HTMLInputElement>('input.helm-confirm-input')!, 'web-api');
		await flush();
		findButton(dialog, 'Подтвердить обновление').click();
		await flush();

		expect(dialog.textContent).toContain('Возможно, операция уже завершилась');
		expect(props.onDone).not.toHaveBeenCalled();
		expect(findButton(dialog, 'Запустить dry run').disabled).toBe(true);
		expect(findButton(dialog, 'Закрыть').disabled).toBe(false);
	});

	it('does not leak raw unexpected error messages on preview failure', async () => {
		previewMock.mockRejectedValueOnce(new Error('raw-secret-payload-xyz'));
		const { dialog } = mountDialog({ action: 'upgrade', current: makeRelease() });
		await flush();

		selectFile(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, makeChartFile('err.tgz'));
		await flush();

		findButton(dialog, 'Run dry run').click();
		await flush();

		expect(dialog.textContent).toContain('Failed to run Helm dry run.');
		expect(dialog.textContent).not.toContain('raw-secret-payload-xyz');
	});
});
