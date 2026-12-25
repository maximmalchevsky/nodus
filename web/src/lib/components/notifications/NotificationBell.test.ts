import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { localeStore } from '../../i18n';
import { ApiClientError } from '../../api/client';
import type { HealthSnapshot, HealthSource } from '../../api/clusterHealth';
import {
	HEALTH_POLL_INTERVAL_MS,
	resetNotificationCenterForTests
} from './notificationCenter';

const getClusterHealthMock = vi.fn<(clusterId: string, signal: AbortSignal) => Promise<HealthSnapshot>>();

vi.mock('../../api/clusterHealth', async () => {
	const actual = await vi.importActual<typeof import('../../api/clusterHealth')>('../../api/clusterHealth');
	return {
		...actual,
		getClusterHealth: (clusterId: string, signal: AbortSignal) => getClusterHealthMock(clusterId, signal)
	};
});

import NotificationBell from './NotificationBell.svelte';

function createMemoryStorage(): Storage {
	const data = new Map<string, string>();
	return {
		get length() {
			return data.size;
		},
		clear() {
			data.clear();
		},
		getItem(key: string) {
			return data.has(key) ? data.get(key)! : null;
		},
		key(index: number) {
			return Array.from(data.keys())[index] ?? null;
		},
		removeItem(key: string) {
			data.delete(key);
		},
		setItem(key: string, value: string) {
			data.set(String(key), String(value));
		}
	};
}

function makeSources(overrides: Partial<Record<keyof HealthSnapshot['sources'], HealthSource>> = {}): HealthSnapshot['sources'] {
	return {
		nodes: 'ok',
		pods: 'ok',
		deployments: 'ok',
		statefulsets: 'ok',
		jobs: 'ok',
		persistentvolumeclaims: 'ok',
		...overrides
	};
}

function makeSnapshot(overrides: Partial<HealthSnapshot> = {}): HealthSnapshot {
	return {
		asOf: 1000,
		sources: makeSources(),
		issues: [],
		restarts: [],
		...overrides
	};
}

async function paint() {
	flushSync();
	await tick();
	await Promise.resolve();
	flushSync();
	await Promise.resolve();
	flushSync();
}

let target: HTMLDivElement | undefined;
let app: ReturnType<typeof mount> | undefined;
let testLocalStorage: Storage;
let testSessionStorage: Storage;

beforeEach(() => {
	vi.useFakeTimers();
	vi.setSystemTime(new Date('2026-12-23T18:00:00Z'));
	testLocalStorage = createMemoryStorage();
	testSessionStorage = createMemoryStorage();
	vi.stubGlobal('localStorage', testLocalStorage);
	vi.stubGlobal('sessionStorage', testSessionStorage);
	Object.defineProperty(document, 'hidden', { configurable: true, value: false });
	Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
	getClusterHealthMock.mockReset();
	resetNotificationCenterForTests(true);
	localeStore.set('en');
});

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	target?.remove();
	target = undefined;
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	resetNotificationCenterForTests(true);
	localeStore.set('ru');
});

describe('NotificationBell component', () => {
	it('opens popover, focuses switch, supports Escape focus restore, RU/EN, and stays opt-in', async () => {
		target = document.createElement('div');
		document.body.append(target);
		app = mount(NotificationBell, { target, props: { clusterId: 'c1' } });
		await paint();

		const bellBtn = target.querySelector<HTMLButtonElement>('.notif-bell-btn')!;
		expect(bellBtn).not.toBeNull();
		expect(bellBtn.getAttribute('aria-expanded')).toBe('false');
		expect(getClusterHealthMock).not.toHaveBeenCalled();

		bellBtn.click();
		await paint();

		expect(bellBtn.getAttribute('aria-expanded')).toBe('true');
		const dialog = target.querySelector<HTMLDivElement>('[role="dialog"]')!;
		expect(dialog).not.toBeNull();
		expect(dialog.textContent).toContain('Notifications');
		expect(dialog.textContent).toContain('Only the enabled preference is saved locally');

		const toggle = target.querySelector<HTMLButtonElement>('[role="switch"]')!;
		expect(toggle.getAttribute('aria-checked')).toBe('false');
		expect(document.activeElement).toBe(toggle);

		// Dynamic switch to RU
		localeStore.set('ru');
		await paint();
		expect(dialog.textContent).toContain('Уведомления');
		expect(dialog.textContent).toContain('Сохраняется только флаг включения');

		// Escape closes popover and restores focus to bell button
		window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await paint();
		expect(target.querySelector('[role="dialog"]')).toBeNull();
		expect(document.activeElement).toBe(bellBtn);
		expect(getClusterHealthMock).not.toHaveBeenCalled();
	});

	it('polls after opt-in, renders partial banner, alerts with direct links, mark all read, clear, and safe errors', async () => {
		const snapshots: Array<HealthSnapshot | Error> = [
			makeSnapshot({
				asOf: 1000,
				sources: makeSources({ jobs: 'forbidden' }),
				issues: [{ resource: 'pods', namespace: 'apps', name: 'old-pod', uid: 'p-old', reason: 'Pending', severity: 'warning' }]
			}),
			makeSnapshot({
				asOf: 2000,
				sources: makeSources({ jobs: 'forbidden' }),
				issues: [
					{ resource: 'pods', namespace: 'apps', name: 'old-pod', uid: 'p-old', reason: 'Pending', severity: 'warning' },
					{ resource: 'deployments', namespace: 'apps', name: 'api', uid: 'd1', reason: 'ProgressDeadlineExceeded', severity: 'critical' }
				],
				restarts: [{ namespace: 'apps', name: 'worker-0', uid: 'w0', count: 2 }]
			}),
			new ApiClientError(403, 'FORBIDDEN', 'secret raw kubernetes path')
		];
		let idx = 0;
		getClusterHealthMock.mockImplementation(async () => {
			const next = snapshots[idx++];
			if (next instanceof Error) throw next;
			return next;
		});

		target = document.createElement('div');
		document.body.append(target);
		app = mount(NotificationBell, { target, props: { clusterId: 'c-ui' } });
		await paint();

		target.querySelector<HTMLButtonElement>('.notif-bell-btn')!.click();
		await paint();

		target.querySelector<HTMLButtonElement>('[role="switch"]')!.click();
		await vi.waitFor(() => expect(getClusterHealthMock).toHaveBeenCalledTimes(1));
		await paint();

		// First snapshot is baseline -> zero items, partial banner shown.
		expect(target.querySelectorAll('.notif-item')).toHaveLength(0);
		expect(target.textContent).toContain('Partial snapshot');
		expect(target.textContent).toContain('Jobs: forbidden');
		expect(target.textContent).toContain('Unavailable sources do not mean issues are gone.');

		// Next poll emits deployment issue + restart increase (0 -> 2).
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		await paint();
		expect(getClusterHealthMock).toHaveBeenCalledTimes(2);
		expect(target.querySelector('.notif-badge')?.textContent?.trim()).toBe('2');
		expect(target.querySelectorAll('.notif-item')).toHaveLength(2);

		const deployLink = target.querySelector<HTMLAnchorElement>('a[href="/c/c-ui/resources/deployments/apps/api?tab=rollout"]');
		expect(deployLink).not.toBeNull();
		expect(target.textContent).toContain('Restarts: 0 → 2');

		// Privacy check: only enabled cluster id stored.
		expect(testLocalStorage.getItem('nodus.notifications.enabled.v1')).toBe(JSON.stringify(['c-ui']));
		expect(testSessionStorage.length).toBe(0);

		// Mark all read clears unread badge without deleting items.
		const markAllBtn = Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.includes('Mark all read'))!;
		markAllBtn.click();
		await paint();
		expect(target.querySelector('.notif-badge')).toBeNull();
		expect(target.querySelectorAll('.notif-item')).toHaveLength(2);

		// Error poll shows safe message and keeps existing items (no false recovery).
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		await paint();
		const alert = target.querySelector('[role="alert"]');
		expect(alert?.textContent).toContain('Insufficient Kubernetes permissions to read health summary.');
		expect(alert?.textContent).not.toContain('secret raw kubernetes path');
		expect(target.querySelectorAll('.notif-item')).toHaveLength(2);

		// Clear removes items.
		const clearBtn = Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.includes('Clear'))!;
		clearBtn.click();
		await paint();
		expect(target.querySelectorAll('.notif-item')).toHaveLength(0);
	});

	it('frames disappeared issues neutrally as no longer observed in EN and RU', async () => {
		const snapshots: HealthSnapshot[] = [
			makeSnapshot({
				asOf: 1000,
				issues: [{ resource: 'pods', namespace: 'apps', name: 'old-pod', uid: 'p-1', reason: 'CrashLoopBackOff', severity: 'critical' }]
			}),
			makeSnapshot({ asOf: 2000, issues: [] })
		];
		let idx = 0;
		getClusterHealthMock.mockImplementation(async () => snapshots[idx++]);

		target = document.createElement('div');
		document.body.append(target);
		app = mount(NotificationBell, { target, props: { clusterId: 'c-neutral' } });
		await paint();

		target.querySelector<HTMLButtonElement>('.notif-bell-btn')!.click();
		await paint();
		target.querySelector<HTMLButtonElement>('[role="switch"]')!.click();
		await vi.waitFor(() => expect(getClusterHealthMock).toHaveBeenCalledTimes(1));
		await paint();

		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		await paint();
		expect(target.textContent).toContain('No longer observed');
		expect(target.textContent).toContain('Object may have disappeared or changed reason.');
		expect(target.textContent).not.toContain('Recovered');

		localeStore.set('ru');
		await paint();
		expect(target.textContent).toContain('Не наблюдается');
		expect(target.textContent).toContain('Объект мог исчезнуть или сменить причину.');
		expect(target.textContent).not.toContain('Восстановлено');
	});
});
