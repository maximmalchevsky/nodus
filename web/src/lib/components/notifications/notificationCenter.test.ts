import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { get } from 'svelte/store';
import { ApiClientError } from '../../api/client';
import {
	HEALTH_POLL_INTERVAL_MS,
	MAX_NOTIFICATION_ITEMS,
	buildNotificationHref,
	createNotificationController,
	formatHealthError,
	isClusterNotificationsEnabled,
	resetNotificationCenterForTests,
	setClusterNotificationsEnabled,
	type HealthSnapshot,
	type HealthSource
} from './notificationCenter';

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

function setDocumentVisibility(hidden: boolean) {
	Object.defineProperty(document, 'hidden', { configurable: true, value: hidden });
	Object.defineProperty(document, 'visibilityState', {
		configurable: true,
		value: hidden ? 'hidden' : 'visible'
	});
	document.dispatchEvent(new Event('visibilitychange'));
}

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

let testLocalStorage: Storage;
let testSessionStorage: Storage;

beforeEach(() => {
	vi.useFakeTimers();
	vi.setSystemTime(new Date('2026-12-23T18:00:00Z'));
	testLocalStorage = createMemoryStorage();
	testSessionStorage = createMemoryStorage();
	vi.stubGlobal('localStorage', testLocalStorage);
	vi.stubGlobal('sessionStorage', testSessionStorage);
	resetNotificationCenterForTests(true);
	setDocumentVisibility(false);
});

afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	resetNotificationCenterForTests(true);
	setDocumentVisibility(false);
});

describe('notificationCenter baseline, diffing, dedup, recovery, and restarts', () => {
	it('starts disabled per cluster and performs zero fetches while disabled', async () => {
		const fetcher = vi.fn(async () => makeSnapshot());
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();

		expect(get(ctrl.state).enabled).toBe(false);
		expect(isClusterNotificationsEnabled('c1')).toBe(false);

		await ctrl.checkNow();
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS * 5);
		expect(fetcher).not.toHaveBeenCalled();

		ctrl.destroy();
	});

	it('uses the first successful snapshot as baseline without flooding', async () => {
		const fetcher = vi.fn(async () =>
			makeSnapshot({
				asOf: 1000,
				issues: [
					{ resource: 'pods', namespace: 'apps', name: 'api-1', uid: 'u1', reason: 'CrashLoopBackOff', severity: 'critical' },
					{ resource: 'deployments', namespace: 'apps', name: 'web', uid: 'd1', reason: 'ProgressDeadlineExceeded', severity: 'critical' }
				],
				restarts: [{ namespace: 'apps', name: 'api-1', uid: 'u1', count: 3 }]
			})
		);

		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));

		const view = get(ctrl.state);
		expect(view.hasBaseline).toBe(true);
		expect(view.items).toHaveLength(0);
		expect(view.unreadCount).toBe(0);
		expect(view.lastCheckAt).not.toBeNull();

		ctrl.destroy();
	});

	it('baselines newly readable sources without flooding on partial first snapshots', async () => {
		const snapshots: HealthSnapshot[] = [
			makeSnapshot({
				asOf: 1000,
				sources: makeSources({ deployments: 'forbidden' }),
				issues: [{ resource: 'pods', namespace: 'apps', name: 'pod-a', uid: 'p1', reason: 'Pending', severity: 'warning' }]
			}),
			makeSnapshot({
				asOf: 2000,
				sources: makeSources({ deployments: 'ok' }),
				issues: [
					{ resource: 'pods', namespace: 'apps', name: 'pod-a', uid: 'p1', reason: 'Pending', severity: 'warning' },
					{ resource: 'deployments', namespace: 'apps', name: 'deploy-old', uid: 'd1', reason: 'ProgressDeadlineExceeded', severity: 'critical' }
				]
			}),
			makeSnapshot({
				asOf: 3000,
				sources: makeSources(),
				issues: [
					{ resource: 'pods', namespace: 'apps', name: 'pod-a', uid: 'p1', reason: 'Pending', severity: 'warning' },
					{ resource: 'deployments', namespace: 'apps', name: 'deploy-old', uid: 'd1', reason: 'ProgressDeadlineExceeded', severity: 'critical' },
					{ resource: 'deployments', namespace: 'apps', name: 'deploy-new', uid: 'd2', reason: 'ProgressDeadlineExceeded', severity: 'critical' }
				]
			})
		];

		let idx = 0;
		const fetcher = vi.fn(async () => snapshots[idx++]);
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
		expect(get(ctrl.state).partialSources).toEqual([{ resource: 'deployments', status: 'forbidden' }]);
		expect(get(ctrl.state).items).toHaveLength(0);

		// Deployments becomes readable for the first time -> baselines without flooding deploy-old.
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		expect(fetcher).toHaveBeenCalledTimes(2);
		expect(get(ctrl.state).partialSources).toEqual([]);
		expect(get(ctrl.state).items).toHaveLength(0);

		// Now deploy-new triggers a deployment notification.
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		expect(fetcher).toHaveBeenCalledTimes(3);
		const items = get(ctrl.state).items;
		expect(items).toHaveLength(1);
		expect(items[0]).toMatchObject({
			kind: 'deployment',
			resource: 'deployments',
			namespace: 'apps',
			name: 'deploy-new',
			reason: 'ProgressDeadlineExceeded',
			severity: 'critical',
			href: '/c/c1/resources/deployments/apps/deploy-new?tab=rollout'
		});

		ctrl.destroy();
	});

	it('notifies new issues, failed deploys, deduplicates, and handles recovery and reoccurrence', async () => {
		const nodeIssue = { resource: 'nodes' as const, namespace: '', name: 'node-1', uid: 'n1', reason: 'NotReady', severity: 'critical' as const };
		const deployIssue = { resource: 'deployments' as const, namespace: 'apps', name: 'web', uid: 'd1', reason: 'ProgressDeadlineExceeded', severity: 'critical' as const };

		const snapshots: HealthSnapshot[] = [
			makeSnapshot({ asOf: 1000, issues: [] }),
			makeSnapshot({ asOf: 2000, issues: [nodeIssue, deployIssue] }),
			// Duplicate active issues -> must NOT re-notify.
			makeSnapshot({ asOf: 3000, issues: [nodeIssue, deployIssue] }),
			// Node recovers; deploy stays.
			makeSnapshot({ asOf: 4000, issues: [deployIssue] }),
			// Node reoccurs -> fresh notification.
			makeSnapshot({ asOf: 5000, issues: [nodeIssue, deployIssue] })
		];

		let idx = 0;
		const fetcher = vi.fn(async () => snapshots[idx++]);
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(2);
		expect(get(ctrl.state).items.find((i) => i.name === 'node-1')?.href).toBe('/c/c1/resources/nodes/_cluster/node-1');
		expect(get(ctrl.state).items.find((i) => i.name === 'web')?.kind).toBe('deployment');

		// Dedup check
		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(2);

		// Recovery check
		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(3);
		expect(get(ctrl.state).items[0]).toMatchObject({
			kind: 'recovery',
			resource: 'nodes',
			namespace: '',
			name: 'node-1',
			severity: 'info'
		});

		// Reoccurrence check
		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(4);
		expect(get(ctrl.state).items[0]).toMatchObject({
			kind: 'issue',
			resource: 'nodes',
			name: 'node-1',
			severity: 'critical'
		});

		ctrl.destroy();
	});

	it('suppresses pending PVC no-longer-observed events when pods source is not ok, while VolumeLost still updates', async () => {
		const pendingPvc = {
			resource: 'persistentvolumeclaims' as const,
			namespace: 'apps',
			name: 'data-claim',
			uid: 'pvc-1',
			reason: 'PendingStuck',
			severity: 'warning' as const
		};
		const lostPvc = {
			resource: 'persistentvolumeclaims' as const,
			namespace: 'apps',
			name: 'lost-claim',
			uid: 'pvc-2',
			reason: 'VolumeLost',
			severity: 'critical' as const
		};

		const snapshots: HealthSnapshot[] = [
			makeSnapshot({ asOf: 1000, issues: [pendingPvc, lostPvc] }),
			// pods forbidden while PVCs ok and empty: pendingPvc MUST stay active; lostPvc may emit no-longer-observed.
			makeSnapshot({
				asOf: 2000,
				sources: makeSources({ pods: 'forbidden', persistentvolumeclaims: 'ok' }),
				issues: []
			}),
			// pods ok again and pendingPvc still absent -> now emits no-longer-observed for pendingPvc.
			makeSnapshot({
				asOf: 3000,
				sources: makeSources({ pods: 'ok', persistentvolumeclaims: 'ok' }),
				issues: []
			}),
			// pendingPvc reappears -> fresh issue alert.
			makeSnapshot({
				asOf: 4000,
				sources: makeSources({ pods: 'ok', persistentvolumeclaims: 'ok' }),
				issues: [pendingPvc]
			})
		];

		let idx = 0;
		const fetcher = vi.fn(async () => snapshots[idx++]);
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));

		await ctrl.checkNow();
		let items = get(ctrl.state).items;
		expect(items).toHaveLength(1);
		expect(items[0]).toMatchObject({
			kind: 'recovery',
			resource: 'persistentvolumeclaims',
			name: 'lost-claim',
			severity: 'info'
		});

		await ctrl.checkNow();
		items = get(ctrl.state).items;
		expect(items).toHaveLength(2);
		expect(items[0]).toMatchObject({
			kind: 'recovery',
			resource: 'persistentvolumeclaims',
			name: 'data-claim',
			reason: 'PendingStuck',
			severity: 'info'
		});

		await ctrl.checkNow();
		items = get(ctrl.state).items;
		expect(items).toHaveLength(3);
		expect(items[0]).toMatchObject({
			kind: 'issue',
			resource: 'persistentvolumeclaims',
			name: 'data-claim',
			reason: 'PendingStuck',
			severity: 'warning'
		});

		ctrl.destroy();
	});

	it('rejects snapshots containing malformed issue or restart items without clearing baseline', async () => {
		const podIssue = {
			resource: 'pods' as const,
			namespace: 'apps',
			name: 'api-1',
			uid: 'u1',
			reason: 'CrashLoopBackOff',
			severity: 'critical' as const
		};
		const validRestart = { namespace: 'apps', name: 'api-1', uid: 'u1', count: 3 };

		const snapshots: HealthSnapshot[] = [
			makeSnapshot({
				asOf: 1000,
				issues: [podIssue],
				restarts: [validRestart]
			}),
			// Invalid issue item (missing name) -> whole snapshot rejected, baseline preserved!
			{
				asOf: 2000,
				sources: makeSources(),
				issues: [{ resource: 'pods', namespace: 'apps', name: '', uid: 'u1', reason: 'CrashLoopBackOff', severity: 'critical' }],
				restarts: []
			} as HealthSnapshot,
			// Invalid issue item (non-empty namespace for node) -> whole snapshot rejected!
			{
				asOf: 2500,
				sources: makeSources(),
				issues: [{ resource: 'nodes', namespace: 'default', name: 'node-1', uid: 'n1', reason: 'NotReady', severity: 'critical' }],
				restarts: []
			} as HealthSnapshot,
			// Invalid restart item (empty uid) -> whole snapshot rejected, restart baseline preserved!
			{
				asOf: 3000,
				sources: makeSources(),
				issues: [podIssue],
				restarts: [{ namespace: 'apps', name: 'api-1', uid: '', count: 5 }]
			} as HealthSnapshot,
			// Invalid restart item (zero/negative count) -> whole snapshot rejected!
			{
				asOf: 3500,
				sources: makeSources(),
				issues: [podIssue],
				restarts: [{ namespace: 'apps', name: 'api-1', uid: 'u1', count: 0 }]
			} as HealthSnapshot,
			// Valid snapshot matching original baseline -> ZERO false alerts or baseline reset!
			makeSnapshot({
				asOf: 4000,
				issues: [podIssue],
				restarts: [validRestart]
			})
		];

		let idx = 0;
		const fetcher = vi.fn(async () => snapshots[idx++]);
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));

		for (let i = 0; i < 4; i++) {
			await ctrl.checkNow();
			expect(get(ctrl.state).lastErrorCode).toBe('invalid');
			expect(get(ctrl.state).items).toHaveLength(0);
			expect(get(ctrl.state).hasBaseline).toBe(true);
		}

		// Recovery snapshot matching original baseline confirms neither issues nor restart counts were cleared.
		await ctrl.checkNow();
		expect(get(ctrl.state).lastErrorCode).toBeNull();
		expect(get(ctrl.state).items).toHaveLength(0);

		ctrl.destroy();
	});

	it('does NOT emit false recovery on partial sources or failed requests', async () => {
		const podIssue = { resource: 'pods' as const, namespace: 'apps', name: 'api-1', uid: 'u1', reason: 'CrashLoopBackOff', severity: 'critical' as const };
		const snapshots: Array<HealthSnapshot | Error> = [
			makeSnapshot({
				asOf: 1000,
				issues: [podIssue],
				restarts: [{ namespace: 'apps', name: 'api-1', uid: 'u1', count: 2 }]
			}),
			// Partial: pods unavailable and empty arrays -> NO false recovery, NO restart reset!
			makeSnapshot({
				asOf: 2000,
				sources: makeSources({ pods: 'unavailable' }),
				issues: [],
				restarts: []
			}),
			// Request failure -> NO false recovery, safe error code set!
			new ApiClientError(403, 'FORBIDDEN', 'raw secret backend detail'),
			// Recovery attempt where pods is ok again with identical state -> ZERO notifications!
			makeSnapshot({
				asOf: 3000,
				sources: makeSources({ pods: 'ok' }),
				issues: [podIssue],
				restarts: [{ namespace: 'apps', name: 'api-1', uid: 'u1', count: 2 }]
			})
		];

		let idx = 0;
		const fetcher = vi.fn(async () => {
			const next = snapshots[idx++];
			if (next instanceof Error) throw next;
			return next;
		});
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(0);
		expect(get(ctrl.state).partialSources).toEqual([{ resource: 'pods', status: 'unavailable' }]);

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(0);
		expect(get(ctrl.state).lastErrorCode).toBe('forbidden');
		expect(formatHealthError('forbidden', 'en')).not.toContain('raw secret');

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(0);
		expect(get(ctrl.state).lastErrorCode).toBeNull();

		ctrl.destroy();
	});

	it('tracks pod restarts by UID including zero to positive and missing-as-zero only when pods ok', async () => {
		const snapshots: HealthSnapshot[] = [
			makeSnapshot({ asOf: 1000, restarts: [{ namespace: 'apps', name: 'p1', uid: 'uid-1', count: 2 }] }),
			// uid-1 stays 2, uid-2 goes 0 -> 1
			makeSnapshot({
				asOf: 2000,
				restarts: [
					{ namespace: 'apps', name: 'p1', uid: 'uid-1', count: 2 },
					{ namespace: 'apps', name: 'p2', uid: 'uid-2', count: 1 }
				]
			}),
			// uid-1 increases 2 -> 5
			makeSnapshot({
				asOf: 3000,
				restarts: [
					{ namespace: 'apps', name: 'p1', uid: 'uid-1', count: 5 },
					{ namespace: 'apps', name: 'p2', uid: 'uid-2', count: 1 }
				]
			}),
			// pods ok and empty -> missing means zero
			makeSnapshot({ asOf: 4000, restarts: [] }),
			// uid-2 reappears with count 1 -> 0 -> 1 notifies again
			makeSnapshot({ asOf: 5000, restarts: [{ namespace: 'apps', name: 'p2', uid: 'uid-2', count: 1 }] }),
			// recreated pod with same name but NEW uid starts from 0 -> notifies 0 -> 1
			makeSnapshot({
				asOf: 6000,
				restarts: [
					{ namespace: 'apps', name: 'p2', uid: 'uid-2', count: 1 },
					{ namespace: 'apps', name: 'p2', uid: 'uid-2-new', count: 1 }
				]
			})
		];

		let idx = 0;
		const fetcher = vi.fn(async () => snapshots[idx++]);
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));

		await ctrl.checkNow();
		expect(get(ctrl.state).items[0]).toMatchObject({ kind: 'restart', name: 'p2', previousCount: 0, count: 1 });

		await ctrl.checkNow();
		expect(get(ctrl.state).items[0]).toMatchObject({ kind: 'restart', name: 'p1', previousCount: 2, count: 5 });

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(2);

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(3);
		expect(get(ctrl.state).items[0]).toMatchObject({ kind: 'restart', name: 'p2', previousCount: 0, count: 1 });

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(4);
		expect(get(ctrl.state).items[0]).toMatchObject({ kind: 'restart', name: 'p2', previousCount: 0, count: 1 });

		ctrl.destroy();
	});

	it('bounds in-memory items, manages unread/markRead/markAllRead/clear without losing baseline', async () => {
		const manyIssues = Array.from({ length: 60 }, (_, i) => ({
			resource: 'jobs' as const,
			namespace: 'batch',
			name: `job-${i}`,
			uid: `j-${i}`,
			reason: 'BackoffLimitExceeded',
			severity: 'warning' as const
		}));

		const snapshots: HealthSnapshot[] = [
			makeSnapshot({ asOf: 1000, issues: [] }),
			makeSnapshot({ asOf: 2000, issues: manyIssues }),
			makeSnapshot({ asOf: 3000, issues: manyIssues })
		];
		let idx = 0;
		const fetcher = vi.fn(async () => snapshots[idx++]);
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));

		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(MAX_NOTIFICATION_ITEMS);
		expect(get(ctrl.state).unreadCount).toBe(MAX_NOTIFICATION_ITEMS);

		const firstId = get(ctrl.state).items[0].id;
		ctrl.markRead(firstId);
		expect(get(ctrl.state).unreadCount).toBe(MAX_NOTIFICATION_ITEMS - 1);

		ctrl.markAllRead();
		expect(get(ctrl.state).unreadCount).toBe(0);

		ctrl.clearItems();
		expect(get(ctrl.state).items).toHaveLength(0);

		// Clearing list preserves baseline so ongoing issues do NOT re-flood.
		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(0);

		ctrl.destroy();
	});
});

describe('notificationCenter timers, concurrency, visibility, abort, cluster switch, and privacy', () => {
	it('prevents overlapping requests and rejects stale snapshots', async () => {
		const resolvers: Array<(snap: HealthSnapshot) => void> = [];
		const fetcher = vi.fn(
			(_cid: string, _signal: AbortSignal) =>
				new Promise<HealthSnapshot>((resolve) => {
					resolvers.push(resolve);
				})
		);

		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		expect(fetcher).toHaveBeenCalledTimes(1);

		// Overlapping manual check and timer advance must NOT spawn a second request.
		await ctrl.checkNow();
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS * 2);
		expect(fetcher).toHaveBeenCalledTimes(1);

		// Complete baseline snapshot at asOf=5000.
		resolvers[0](makeSnapshot({ asOf: 5000 }));
		await vi.waitFor(() => expect(get(ctrl.state).checking).toBe(false));

		// Next poll receives a stale snapshot with asOf=4000 -> ignored!
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		expect(fetcher).toHaveBeenCalledTimes(2);
		resolvers[1](
			makeSnapshot({
				asOf: 4000,
				issues: [{ resource: 'pods', namespace: 'apps', name: 'stale-pod', uid: 'sp1', reason: 'Error', severity: 'critical' }]
			})
		);
		await vi.waitFor(() => expect(get(ctrl.state).checking).toBe(false));
		expect(get(ctrl.state).items).toHaveLength(0);

		ctrl.destroy();
	});

	it('pauses when tab is hidden, aborts in-flight fetch, and resumes when visible', async () => {
		let lastSignal: AbortSignal | undefined;
		let callCount = 0;
		const fetcher = vi.fn((_cid: string, signal: AbortSignal) => {
			callCount++;
			lastSignal = signal;
			return new Promise<HealthSnapshot>((resolve, reject) => {
				signal.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')));
				if (callCount >= 2) {
					resolve(makeSnapshot({ asOf: callCount * 1000 }));
				}
			});
		});

		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		expect(fetcher).toHaveBeenCalledTimes(1);

		setDocumentVisibility(true);
		expect(lastSignal?.aborted).toBe(true);
		expect(get(ctrl.state).pausedByVisibility).toBe(true);
		expect(get(ctrl.state).checking).toBe(false);

		// While hidden, timers do not trigger requests.
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS * 3);
		expect(fetcher).toHaveBeenCalledTimes(1);

		// Becoming visible resumes checking.
		setDocumentVisibility(false);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(2));
		expect(get(ctrl.state).pausedByVisibility).toBe(false);

		ctrl.destroy();
	});

	it('aborts and stops polling on disable, unmount, and cluster switch isolation', async () => {
		let signalA: AbortSignal | undefined;
		const fetcherA = vi.fn((_cid: string, signal: AbortSignal) => {
			signalA = signal;
			return new Promise<HealthSnapshot>(() => {});
		});
		const ctrlA = createNotificationController('cluster-a', { fetcher: fetcherA });
		ctrlA.start();
		ctrlA.setEnabled(true);
		expect(fetcherA).toHaveBeenCalledTimes(1);

		// Cluster switch destroys A and mounts B (disabled by default).
		ctrlA.destroy();
		expect(signalA?.aborted).toBe(true);

		const fetcherB = vi.fn(async () => makeSnapshot({ asOf: 2000 }));
		const ctrlB = createNotificationController('cluster-b', { fetcher: fetcherB });
		ctrlB.start();
		expect(get(ctrlB.state).enabled).toBe(false);
		expect(get(ctrlB.state).items).toEqual([]);
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS * 2);
		expect(fetcherA).toHaveBeenCalledTimes(1);
		expect(fetcherB).toHaveBeenCalledTimes(0);

		// Enabling and then disabling B aborts/stops cleanly.
		ctrlB.setEnabled(true);
		await vi.waitFor(() => expect(fetcherB).toHaveBeenCalledTimes(1));
		ctrlB.setEnabled(false);
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS * 2);
		expect(fetcherB).toHaveBeenCalledTimes(1);

		ctrlB.destroy();
	});

	it('persists only enabled cluster IDs and never stores alert content or prompts browser Notification API', async () => {
		const notifSpy = vi.fn();
		Object.defineProperty(globalThis, 'Notification', {
			configurable: true,
			value: { requestPermission: notifSpy, permission: 'default' }
		});

		const snapshots: HealthSnapshot[] = [
			makeSnapshot({ asOf: 1000, issues: [] }),
			makeSnapshot({
				asOf: 2000,
				issues: [{ resource: 'pods', namespace: 'secret-ns', name: 'sensitive-pod', uid: 'sensitive-uid-123', reason: 'CrashLoopBackOff', severity: 'critical' }]
			})
		];
		let idx = 0;
		const fetcher = vi.fn(async () => snapshots[idx++]);

		const ctrl = createNotificationController('priv-cluster', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
		await ctrl.checkNow();
		expect(get(ctrl.state).items).toHaveLength(1);

		// Check browser storage contains ONLY the enabled cluster ID.
		const stored = localStorage.getItem('nodus.notifications.enabled.v1');
		expect(stored).toBe(JSON.stringify(['priv-cluster']));
		expect(localStorage.length).toBe(1);
		expect(stored).not.toContain('secret-ns');
		expect(stored).not.toContain('sensitive-pod');
		expect(stored).not.toContain('sensitive-uid-123');
		expect(stored).not.toContain('CrashLoopBackOff');
		if (typeof sessionStorage !== 'undefined') {
			expect(sessionStorage.length).toBe(0);
		}
		expect(notifSpy).not.toHaveBeenCalled();

		// Disabling removes clusterId from storage.
		setClusterNotificationsEnabled('priv-cluster', false);
		expect(localStorage.getItem('nodus.notifications.enabled.v1')).toBe('[]');
		expect(isClusterNotificationsEnabled('priv-cluster')).toBe(false);

		ctrl.destroy();
		delete (globalThis as Record<string, unknown>).Notification;
	});

	it('sanitizes malformed snapshots and builds safe direct links', async () => {
		const fetcher = vi.fn(async () => ({ bad: true }) as unknown as HealthSnapshot);
		const ctrl = createNotificationController('c1', { fetcher });
		ctrl.start();
		ctrl.setEnabled(true);
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
		expect(get(ctrl.state).lastErrorCode).toBe('invalid');
		expect(get(ctrl.state).hasBaseline).toBe(false);

		expect(buildNotificationHref('c1', 'nodes', '', 'node-1')).toBe('/c/c1/resources/nodes/_cluster/node-1');
		expect(buildNotificationHref('c1', 'deployments', 'apps', 'api', 'rollout')).toBe('/c/c1/resources/deployments/apps/api?tab=rollout');
		expect(buildNotificationHref('c1', 'pods', 'apps', '../bad')).toBe('/c/c1');

		ctrl.destroy();
	});

	it('persists enabled preference across remount and keeps polling after transient errors', async () => {
		setClusterNotificationsEnabled('c-persist', true);
		let calls = 0;
		const fetcher = vi.fn(async () => {
			calls++;
			if (calls === 1) {
				throw new ApiClientError(503, 'UNREACHABLE', 'raw host detail');
			}
			return makeSnapshot({ asOf: calls * 1000 });
		});

		const ctrl = createNotificationController('c-persist', { fetcher });
		ctrl.start();
		await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
		expect(get(ctrl.state).enabled).toBe(true);
		expect(get(ctrl.state).lastErrorCode).toBe('unavailable');

		// Next scheduled poll recovers cleanly.
		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		expect(fetcher).toHaveBeenCalledTimes(2);
		expect(get(ctrl.state).lastErrorCode).toBeNull();
		expect(get(ctrl.state).hasBaseline).toBe(true);

		// Remounting before interval elapses preserves baseline without immediate duplicate fetch.
		ctrl.destroy();
		const ctrl2 = createNotificationController('c-persist', { fetcher });
		ctrl2.start();
		expect(get(ctrl2.state).enabled).toBe(true);
		expect(get(ctrl2.state).hasBaseline).toBe(true);
		expect(fetcher).toHaveBeenCalledTimes(2);

		await vi.advanceTimersByTimeAsync(HEALTH_POLL_INTERVAL_MS);
		expect(fetcher).toHaveBeenCalledTimes(3);

		ctrl2.destroy();
	});
});
