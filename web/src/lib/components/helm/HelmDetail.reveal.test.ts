import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { get } from 'svelte/store';
import { createClassComponent } from 'svelte/legacy';
const nav = vi.hoisted(() => ({ before: null as (() => void) | null }));
vi.mock('$app/navigation', () => ({ beforeNavigate: (cb: () => void) => { nav.before = cb; } }));
vi.mock('../../api/helm', () => ({
	helmPath: (id: string, ns?: string, name?: string) => `/c/${encodeURIComponent(id)}/helm${ns && name ? `/${encodeURIComponent(ns)}/${encodeURIComponent(name)}` : ''}`,
	getHelmHistory: vi.fn(), revealHelm: vi.fn(), previewHelm: vi.fn(), commitHelm: vi.fn()
}));
import HelmDetail from './HelmDetail.svelte';
import { getHelmHistory, previewHelm, revealHelm, type HelmRelease } from '../../api/helm';
import { activeClusterId, availableNamespacesStore, namespacesForbiddenStore } from '../../stores/clusters';
import { resetLocaleForTests, setLocale } from '../../i18n';
const historyMock = vi.mocked(getHelmHistory);
const previewMock = vi.mocked(previewHelm);
const revealMock = vi.mocked(revealHelm);
const mkRel = (o: Partial<HelmRelease> = {}): HelmRelease => ({
	namespace: 'prod', name: 'web-api', revision: 5, uid: 'uid-5', resourceVersion: '105',
	chart: 'web-api', chartVersion: '2.4.0', appVersion: '1.9.0', status: 'deployed', updated: '2026-12-19T18:00:00Z', ...o
});
const rev5 = mkRel();
const rev4 = mkRel({ revision: 4, uid: 'uid-4', resourceVersion: '104', status: 'superseded' });
const deferred = <T>() => { let resolve!: (v: T) => void; return { promise: new Promise<T>((r) => (resolve = r)), resolve }; };
const flush = async () => { flushSync(); await tick(); await Promise.resolve(); flushSync(); };

describe('HelmDetail reveal regressions', () => {
	let container: HTMLDivElement, cleanups: Array<() => void>, prevHidden: PropertyDescriptor | undefined, prevVis: PropertyDescriptor | undefined;
	const pre = () => container.querySelector('.helm-yaml-pre');
	const badge = () => container.querySelector('.secret-timer-badge')?.textContent;
	const tab = (id: 'values' | 'manifest') => container.querySelector<HTMLButtonElement>(`#helm-tab-${id}`)!;
	const btn = (label: string) => {
		const el = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.includes(label));
		if (!el) throw new Error(`Button not found: ${label}`);
		return el;
	};
	const reveal = async (label: string) => { btn(label).click(); await flush(); };
	const useClock = () => { vi.useFakeTimers(); vi.setSystemTime(new Date('2026-12-19T20:00:00Z')); };
	const expectCleared = (secret: string) => { expect(pre()).toBeNull(); expect(container.textContent).not.toContain(secret); };
	const setHidden = (hidden: boolean) => {
		Object.defineProperty(document, 'hidden', { configurable: true, value: hidden });
		Object.defineProperty(document, 'visibilityState', { configurable: true, value: hidden ? 'hidden' : 'visible' });
	};
	const ensureDialogPolyfill = () => {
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
	};
	const mountDetail = (props: Partial<{ clusterId: string; namespace: string; name: string }> = {}) => {
		const instance = createClassComponent({ component: HelmDetail, target: container, props: { clusterId: 'c1', namespace: 'prod', name: 'web-api', ...props } });
		let destroyed = false;
		cleanups.push(() => { if (!destroyed) { destroyed = true; instance.$destroy(); } });
		return instance;
	};

	beforeEach(() => {
		vi.clearAllMocks();
		nav.before = null;
		setLocale('en');
		prevHidden = Object.getOwnPropertyDescriptor(document, 'hidden');
		prevVis = Object.getOwnPropertyDescriptor(document, 'visibilityState');
		historyMock.mockResolvedValue({ items: [rev4, rev5], actions: false });
		container = document.createElement('div');
		document.body.appendChild(container);
		cleanups = [];
	});
	afterEach(() => {
		while (cleanups.length) cleanups.pop()?.();
		container.remove();
		if (prevHidden) Object.defineProperty(document, 'hidden', prevHidden); else Reflect.deleteProperty(document, 'hidden');
		if (prevVis) Object.defineProperty(document, 'visibilityState', prevVis); else Reflect.deleteProperty(document, 'visibilityState');
		vi.useRealTimers();
		activeClusterId.set(null);
		availableNamespacesStore.set([]);
		namespacesForbiddenStore.set(false);
		resetLocaleForTests();
	});

	it('never auto-fetches or exposes Values/Manifest and reveals only on click', async () => {
		useClock();
		revealMock.mockResolvedValueOnce({ yaml: 'password: val-secret' }).mockResolvedValueOnce({ yaml: 'kind: Secret\ndata: man-secret' });
		mountDetail();
		await flush();
		expect(historyMock).toHaveBeenCalledWith('c1', 'prod', 'web-api', expect.any(AbortSignal));
		expect(revealMock).not.toHaveBeenCalled();
		expect(pre()).toBeNull();
		expect(container.textContent).toContain('Values for revision #5 is hidden');
		tab('manifest').click();
		await flush();
		expect(revealMock).not.toHaveBeenCalled();
		expect(container.textContent).toContain('Manifest for revision #5 is hidden');
		tab('values').click();
		await flush();
		await reveal('Reveal Values (rev #5)');
		expect(revealMock).toHaveBeenNthCalledWith(1, 'c1', rev5, 'values', expect.any(AbortSignal));
		expect(pre()?.textContent).toBe('password: val-secret');
		setLocale('ru');
		tab('manifest').click();
		await flush();
		expectCleared('val-secret');
		expect(container.textContent).toContain('Ревизия #5 · Manifest');
		await reveal('Показать Manifest (рев. #5)');
		expect(revealMock).toHaveBeenNthCalledWith(2, 'c1', rev5, 'manifest', expect.any(AbortSignal));
		expect(pre()?.textContent).toBe('kind: Secret\ndata: man-secret');
		expect(badge()).toContain('скроется через 30с');
	});

	it('clears immediately on section/revision change, 30s expiry, or hidden document', async () => {
		useClock();
		revealMock.mockResolvedValueOnce({ yaml: 'secret-v5' }).mockResolvedValueOnce({ yaml: 'secret-m5' }).mockResolvedValueOnce({ yaml: 'ttl-secret' }).mockResolvedValueOnce({ yaml: 'hidden-secret' });
		mountDetail();
		await flush();
		await reveal('Reveal Values (rev #5)');
		expect(pre()?.textContent).toBe('secret-v5');
		tab('manifest').click();
		flushSync();
		expectCleared('secret-v5');
		await reveal('Reveal Manifest (rev #5)');
		expect(pre()?.textContent).toBe('secret-m5');
		btn('#4').click();
		flushSync();
		expectCleared('secret-m5');
		await reveal('Reveal Manifest (rev #4)');
		expect(pre()?.textContent).toBe('ttl-secret');
		vi.advanceTimersByTime(29_000); flushSync();
		expect(pre()?.textContent).toBe('ttl-secret');
		expect(badge()).toContain('clears in 1s');
		vi.advanceTimersByTime(1_000); flushSync();
		expectCleared('ttl-secret');
		await reveal('Reveal Manifest (rev #4)');
		expect(pre()?.textContent).toBe('hidden-secret');
		setHidden(true);
		document.dispatchEvent(new Event('visibilitychange'));
		flushSync();
		expectCleared('hidden-secret');
		revealMock.mockClear();
		await reveal('Reveal Manifest (rev #4)');
		expect(revealMock).not.toHaveBeenCalled();
	});

	it('blocks stale reveal responses after beforeNavigate or route change', async () => {
		const navPending = deferred<{ yaml: string }>();
		const routePending = deferred<{ yaml: string }>();
		revealMock.mockReturnValueOnce(navPending.promise).mockReturnValueOnce(routePending.promise);
		const instance = mountDetail();
		await flush();
		await reveal('Reveal Values (rev #5)');
		const navSignal = revealMock.mock.calls[0]?.[3];
		expect(navSignal?.aborted).toBe(false);
		nav.before?.();
		flushSync();
		expect(navSignal?.aborted).toBe(true);
		navPending.resolve({ yaml: 'stale-nav-secret' });
		await flush();
		expectCleared('stale-nav-secret');
		historyMock.mockResolvedValueOnce({ items: [mkRel({ name: 'other-api', revision: 2, uid: 'uid-2', resourceVersion: '202' })], actions: false });
		await reveal('Reveal Values (rev #5)');
		const routeSignal = revealMock.mock.calls[1]?.[3];
		expect(routeSignal?.aborted).toBe(false);
		flushSync(() => { instance.$set({ name: 'other-api' }); });
		await flush();
		expect(routeSignal?.aborted).toBe(true);
		routePending.resolve({ yaml: 'stale-route-secret' });
		await flush();
		expect(container.textContent).toContain('other-api');
		expectCleared('stale-route-secret');
	});

	it('clears namespace stores on cluster change and absent clusterId', async () => {
		activeClusterId.set('c1');
		availableNamespacesStore.set(['ns-a']);
		namespacesForbiddenStore.set(true);
		const instance = mountDetail({ clusterId: 'c2' });
		await flush();
		expect(get(activeClusterId)).toBe('c2');
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(false);
		availableNamespacesStore.set(['ns-b']);
		namespacesForbiddenStore.set(true);
		flushSync(() => { instance.$set({ clusterId: '' }); });
		await flush();
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(false);
	});

	it('disables reveal while refreshing and prevents race disclosure when privileges are revoked', async () => {
		const raceReveal = deferred<{ yaml: string }>();
		const refreshPending = deferred<{ items: HelmRelease[]; actions: boolean }>();
		revealMock.mockResolvedValueOnce({ yaml: 'val-before' }).mockReturnValueOnce(raceReveal.promise);
		mountDetail();
		await flush();
		await reveal('Reveal Values (rev #5)');
		expect(pre()?.textContent).toBe('val-before');
		historyMock.mockReturnValueOnce(refreshPending.promise);
		btn('Refresh').click();
		flushSync();
		expectCleared('val-before');
		expect(btn('Reveal Values (rev #5)').disabled).toBe(true);
		refreshPending.resolve({ items: [rev4, rev5], actions: false });
		await flush();
		expect(btn('Reveal Values (rev #5)').disabled).toBe(false);
		await reveal('Reveal Values (rev #5)');
		const raceSignal = revealMock.mock.calls[1]?.[3];
		expect(raceSignal?.aborted).toBe(false);
		const secondRefresh = deferred<{ items: HelmRelease[]; actions: boolean }>();
		historyMock.mockReturnValueOnce(secondRefresh.promise);
		btn('Refresh').click();
		flushSync();
		expect(raceSignal?.aborted).toBe(true);
		expect(btn('Reveal Values (rev #5)').disabled).toBe(true);
		btn('Reveal Values (rev #5)').click();
		await flush();
		expect(revealMock).toHaveBeenCalledTimes(2);
		raceReveal.resolve({ yaml: 'race-secret' });
		await flush();
		expectCleared('race-secret');
		secondRefresh.resolve({ items: [rev4, rev5], actions: false });
		await flush();
		expectCleared('race-secret');
	});

	it('blocks rollback and uninstall while refreshing, clears stale dialogs, and handles forced close', async () => {
		ensureDialogPolyfill();
		historyMock.mockResolvedValueOnce({ items: [rev4, rev5], actions: true });
		const previewPending = deferred<{ previewId: string; expiresAt: string }>();
		previewMock.mockReturnValueOnce(previewPending.promise);
		mountDetail();
		await flush();
		btn('Uninstall').click();
		await flush();
		const uninstallDialog = container.querySelector('dialog');
		expect(uninstallDialog?.open).toBe(true);
		uninstallDialog?.close();
		await flush();
		expect(container.querySelector('dialog')).toBeNull();
		btn('Rollback').click();
		await flush();
		expect(container.querySelector('dialog')?.open).toBe(true);
		btn('Run dry run').click();
		await flush();
		const previewSignal = previewMock.mock.calls[0]?.[4];
		expect(previewSignal?.aborted).toBe(false);
		const refreshPending = deferred<{ items: HelmRelease[]; actions: boolean }>();
		historyMock.mockReturnValueOnce(refreshPending.promise);
		btn('Refresh').click();
		flushSync();
		expect(container.querySelector('dialog')).toBeNull();
		expect(previewSignal?.aborted).toBe(true);
		expect(btn('Uninstall').disabled).toBe(true);
		expect(btn('Rollback').disabled).toBe(true);
		refreshPending.resolve({ items: [rev4, rev5], actions: true });
		await flush();
		expect(container.querySelector('dialog')).toBeNull();
		expect(btn('Uninstall').disabled).toBe(false);
		expect(btn('Rollback').disabled).toBe(false);
	});
});
