import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

const nav = vi.hoisted(() => ({ before: null as (() => void) | null }));
vi.mock('$app/navigation', () => ({
	beforeNavigate: (cb: () => void) => {
		nav.before = cb;
	}
}));

vi.mock('../../api/helm', async () => {
	const actual = await vi.importActual<typeof import('../../api/helm')>('../../api/helm');
	return {
		...actual,
		getHelmHistory: vi.fn(),
		revealHelm: vi.fn(),
		previewHelm: vi.fn(),
		commitHelm: vi.fn(),
		previewHelmChart: vi.fn(),
		commitHelmChart: vi.fn()
	};
});

import HelmDetail from './HelmDetail.svelte';
import { getHelmHistory, revealHelm, type HelmRelease } from '../../api/helm';
import { activeClusterId, availableNamespacesStore, namespacesForbiddenStore } from '../../stores/clusters';
import { clearClusterProtectionCache, setClusterProtectionCache } from '../../stores/protection';
import { resetLocaleForTests, setLocale } from '../../i18n';

const historyMock = vi.mocked(getHelmHistory);
const revealMock = vi.mocked(revealHelm);

const mkRel = (o: Partial<HelmRelease> = {}): HelmRelease => ({
	namespace: 'prod',
	name: 'web-api',
	revision: 5,
	uid: 'uid-5',
	resourceVersion: '105',
	chart: 'web-api',
	chartVersion: '2.4.0',
	appVersion: '1.9.0',
	status: 'deployed',
	updated: '2026-12-23T12:00:00Z',
	...o
});

const rev5 = mkRel();
const rev4 = mkRel({ revision: 4, uid: 'uid-4', resourceVersion: '104', status: 'superseded' });

function deferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (e?: unknown) => void;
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
	await Promise.resolve();
	flushSync();
}

describe('HelmDetail upgrade and revision diff', () => {
	let container: HTMLDivElement;
	let cleanups: Array<() => void>;

	const btn = (label: string) =>
		Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.includes(label));
	const diffTab = () => container.querySelector<HTMLButtonElement>('#helm-tab-diff')!;

	beforeEach(() => {
		ensureDialogPolyfill();
		vi.clearAllMocks();
		nav.before = null;
		setLocale('en');
		clearClusterProtectionCache();
		historyMock.mockResolvedValue({ items: [rev4, rev5], actions: true });
		container = document.createElement('div');
		document.body.appendChild(container);
		cleanups = [];
	});

	afterEach(() => {
		while (cleanups.length > 0) cleanups.pop()?.();
		container.remove();
		vi.useRealTimers();
		vi.restoreAllMocks();
		activeClusterId.set(null);
		availableNamespacesStore.set([]);
		namespacesForbiddenStore.set(false);
		clearClusterProtectionCache();
		resetLocaleForTests();
	});

	function mountDetail() {
		const instance = mount(HelmDetail, {
			target: container,
			props: { clusterId: 'c1', namespace: 'prod', name: 'web-api' }
		});
		cleanups.push(() => {
			void unmount(instance);
		});
	}

	it('reveals diff only after explicit click, computes diff, never logs, and clears on expiry/hide/nav', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-23T12:00:00Z'));
		const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
		const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});

		revealMock
			.mockResolvedValueOnce({ yaml: 'replicas: 1\ntoken: secret-old\n' })
			.mockResolvedValueOnce({ yaml: 'replicas: 3\ntoken: secret-new\n' })
			.mockResolvedValueOnce({ yaml: 'kind: ConfigMap\n' })
			.mockResolvedValueOnce({ yaml: 'kind: ConfigMap\n' });

		mountDetail();
		await flush();

		diffTab().click();
		await flush();

		// Never auto-fetches either revision.
		expect(revealMock).not.toHaveBeenCalled();
		expect(container.textContent).toContain('Values diff for #4 → #5 is hidden');

		btn('Reveal diff (Values · #4 → #5)')!.click();
		await flush();

		expect(revealMock).toHaveBeenNthCalledWith(1, 'c1', rev4, 'values', expect.any(AbortSignal));
		expect(revealMock).toHaveBeenNthCalledWith(2, 'c1', rev5, 'values', expect.any(AbortSignal));
		expect(container.textContent).toContain('+2');
		expect(container.textContent).toContain('-2');
		expect(container.textContent).toContain('replicas: 3');
		expect(container.textContent).toContain('clears in 30s');
		expect(logSpy).not.toHaveBeenCalled();
		expect(errorSpy).not.toHaveBeenCalled();

		// Expiry clears diff completely.
		vi.advanceTimersByTime(30_000);
		flushSync();
		expect(container.querySelector('.helm-diff-table')).toBeNull();
		expect(container.textContent).not.toContain('secret-old');
		expect(container.textContent).not.toContain('secret-new');

		// Switching to Manifest inside Diff panel shows equal state when both match.
		const manifestSectionBtn = Array.from(
			container.querySelectorAll<HTMLButtonElement>('#helm-panel-diff .helm-diff-group button')
		).find((b) => b.textContent?.includes('Manifest'))!;
		manifestSectionBtn.click();
		await flush();
		btn('Reveal diff (Manifest · #4 → #5)')!.click();
		await flush();
		expect(revealMock).toHaveBeenNthCalledWith(3, 'c1', rev4, 'manifest', expect.any(AbortSignal));
		expect(revealMock).toHaveBeenNthCalledWith(4, 'c1', rev5, 'manifest', expect.any(AbortSignal));
		expect(container.textContent).toContain('No Manifest differences between revision #4 and #5');

		// Navigation clears any active state cleanly.
		nav.before?.();
		flushSync();
		expect(container.textContent).not.toContain('No Manifest differences');
	});

	it('aborts sibling reveal request on error, expires error state, and guards against identical revisions', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-12-23T12:00:00Z'));
		const pendingTo = deferred<{ yaml: string }>();
		revealMock
			.mockRejectedValueOnce(new Error('boom'))
			.mockReturnValueOnce(pendingTo.promise);

		mountDetail();
		await flush();

		diffTab().click();
		await flush();

		btn('Reveal diff (Values · #4 → #5)')!.click();
		await flush();

		const toSignal = revealMock.mock.calls[1]?.[3];
		expect(toSignal?.aborted).toBe(true);
		expect(container.textContent).toContain('Failed to reveal release data.');
		expect(container.textContent).not.toContain('boom');
		expect(container.querySelector('.helm-diff-table')).toBeNull();

		// Even failure state clears after TTL expiry.
		vi.advanceTimersByTime(30_000);
		flushSync();
		expect(container.textContent).not.toContain('Failed to reveal release data.');

		// Selecting same revision disables Reveal diff button.
		const selects = container.querySelectorAll<HTMLSelectElement>('select.helm-diff-select');
		selects[0]!.value = '5';
		selects[0]!.dispatchEvent(new Event('change', { bubbles: true }));
		await flush();
		expect(container.textContent).toContain('Select two different revisions to compare');
		expect(btn('Reveal diff')!.disabled).toBe(true);
	});

	it('shows Upgrade when actions allowed, opens dialog, and disables mutating buttons when protected', async () => {
		mountDetail();
		await flush();

		const upgradeBtn = btn('Upgrade');
		expect(upgradeBtn).toBeDefined();
		expect(upgradeBtn!.disabled).toBe(false);

		upgradeBtn!.click();
		await flush();
		expect(container.querySelector<HTMLDialogElement>('dialog.helm-chart-dialog')?.open).toBe(true);
		expect(container.textContent).toContain('Upgrade Helm release');

		nav.before?.();
		await flush();
		expect(container.querySelector('dialog')).toBeNull();

		setClusterProtectionCache('c1', { environment: 'production', protected: true });
		await flush();
		expect(btn('Upgrade')!.disabled).toBe(true);
		expect(btn('Uninstall')!.disabled).toBe(true);
		expect(btn('Rollback')!.disabled).toBe(true);
		expect(container.textContent).toContain('Cluster is protected against changes');
	});
});
