import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

const nav = vi.hoisted(() => ({ before: null as (() => void) | null }));
vi.mock('$app/navigation', () => ({
	beforeNavigate: (cb: () => void) => {
		nav.before = cb;
	},
	goto: vi.fn()
}));

vi.mock('$lib/api/client', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/client')>('$lib/api/client');
	return {
		...actual,
		api: {
			getAllResources: vi.fn().mockResolvedValue({ items: [{ metadata: { name: 'apps' } }] })
		}
	};
});

vi.mock('$lib/api/helm', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/helm')>('$lib/api/helm');
	return {
		...actual,
		listHelm: vi.fn(),
		previewHelmChart: vi.fn(),
		commitHelmChart: vi.fn()
	};
});

import HelmList from './HelmList.svelte';
import { commitHelmChart, listHelm, previewHelmChart } from '$lib/api/helm';
import { activeClusterId, availableNamespacesStore, namespacesForbiddenStore } from '$lib/stores/clusters';
import { clearClusterProtectionCache, setClusterProtectionCache } from '$lib/stores/protection';
import { resetLocaleForTests, setLocale } from '$lib/i18n';

const listMock = vi.mocked(listHelm);
const previewMock = vi.mocked(previewHelmChart);
const commitMock = vi.mocked(commitHelmChart);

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

function findButton(root: ParentNode, label: string): HTMLButtonElement | undefined {
	return Array.from(root.querySelectorAll('button')).find((btn) =>
		btn.textContent?.includes(label)
	);
}

describe('HelmList install integration', () => {
	let container: HTMLDivElement;
	let cleanups: Array<() => void>;

	beforeEach(() => {
		ensureDialogPolyfill();
		vi.clearAllMocks();
		nav.before = null;
		setLocale('en');
		clearClusterProtectionCache();
		container = document.createElement('div');
		document.body.appendChild(container);
		cleanups = [];
	});

	afterEach(() => {
		while (cleanups.length > 0) cleanups.pop()?.();
		container.remove();
		activeClusterId.set(null);
		availableNamespacesStore.set([]);
		namespacesForbiddenStore.set(false);
		clearClusterProtectionCache();
		resetLocaleForTests();
	});

	function mountList(clusterId = 'c1', namespace = 'apps') {
		const instance = mount(HelmList, { target: container, props: { clusterId, namespace } });
		cleanups.push(() => {
			void unmount(instance);
		});
	}

	it('hides Install when actions flag is false', async () => {
		listMock.mockResolvedValueOnce({ items: [], skipped: 0, actions: false });
		mountList();
		await flush();

		expect(container.textContent).toContain('No Helm releases found');
		expect(findButton(container, 'Install')).toBeUndefined();
	});

	it('shows Install on empty list when enabled, completes install, shows link, and clears on navigation', async () => {
		listMock
			.mockResolvedValueOnce({ items: [], skipped: 0, actions: true })
			.mockResolvedValueOnce({
				items: [
					{
						namespace: 'apps',
						name: 'demo',
						revision: 1,
						uid: 'u1',
						resourceVersion: '1',
						chart: 'demo',
						chartVersion: '1.0.0',
						appVersion: '1.0.0',
						status: 'deployed',
						updated: '2026-12-23T12:00:00Z'
					}
				],
				skipped: 0,
				actions: true
			});
		previewMock.mockResolvedValueOnce({
			previewId: 'pv-1',
			expiresAt: new Date(Date.now() + 120_000).toISOString()
		});
		commitMock.mockResolvedValueOnce(undefined);

		mountList();
		await flush();

		const installBtn = findButton(container, 'Install chart');
		expect(installBtn).toBeDefined();
		installBtn!.click();
		await flush();

		const dialog = container.querySelector('dialog')!;
		expect(dialog.open).toBe(true);

		// Navigating away closes dialog and unmounts form state.
		nav.before?.();
		await flush();
		expect(container.querySelector('dialog')).toBeNull();

		// Re-open and complete install.
		findButton(container, 'Install chart')!.click();
		await flush();

		const dlg = container.querySelector('dialog')!;
		const nameInput = dlg.querySelectorAll<HTMLInputElement>('input[type="text"]')[1]!;
		nameInput.value = 'demo';
		nameInput.dispatchEvent(new Event('input', { bubbles: true }));

		const fileInput = dlg.querySelector<HTMLInputElement>('input[type="file"]')!;
		const file = new File([new Uint8Array([0x1f, 0x8b, 0x08])], 'demo.tgz');
		Object.defineProperty(fileInput, 'files', { configurable: true, value: [file] });
		fileInput.dispatchEvent(new Event('change', { bubbles: true }));
		await flush();

		findButton(dlg, 'Run dry run')!.click();
		await flush();

		const confirmInput = dlg.querySelector<HTMLInputElement>('input.helm-confirm-input')!;
		confirmInput.value = 'demo';
		confirmInput.dispatchEvent(new Event('input', { bubbles: true }));
		await flush();

		findButton(dlg, 'Confirm install')!.click();
		await flush();

		expect(listMock).toHaveBeenCalledTimes(2);
		expect(container.textContent).toContain('Release apps/demo installed.');
		expect(container.querySelector('a.helm-notice-link')?.getAttribute('href')).toBe(
			'/c/c1/helm/apps/demo?ns=apps'
		);
	});

	it('disables Install and displays notice when cluster is protected', async () => {
		setClusterProtectionCache('c1', { environment: 'production', protected: true });
		listMock.mockResolvedValueOnce({ items: [], skipped: 0, actions: true });

		mountList('c1', 'apps');
		await flush();

		expect(container.textContent).toContain('Cluster is protected against changes');
		expect(findButton(container, 'Install')?.disabled).toBe(true);
		expect(findButton(container, 'Install chart')?.disabled).toBe(true);
	});
});
