import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ComponentHarness from './ComponentHarness.svelte';
import DeploymentLogsTab from '../lib/components/inspector/DeploymentLogsTab.svelte';
import OverviewTab from '../lib/components/inspector/OverviewTab.svelte';
import Inspector from '../lib/components/inspector/Inspector.svelte';
import { api, ApiClientError } from '../lib/api/client';
import { getSharedWebSocket, type LogSubscriptionConfig, type WSConnectionStatus } from '../lib/api/websocket';
import type { RawResource, ResourceListResponse } from '../lib/api/types';
import { MAX_DEPLOYMENT_LOG_SOURCES, formatLogStreamError } from '../lib/resources/deploymentLogs';

let app: Record<string, any> | undefined;
let target: HTMLDivElement;

const unexpectedFetch = vi.fn<typeof fetch>(() =>
	Promise.reject(new Error('Deployment logs tests must not hit real HTTP'))
);

function makeDeployment(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'Deployment',
		metadata: {
			name: 'web-frontend',
			namespace: 'apps',
			uid: 'deploy-uid-1',
			resourceVersion: '10',
			...(overrides.metadata || {})
		},
		spec: { replicas: 3, ...(overrides.spec || {}) },
		status: { readyReplicas: 2, ...(overrides.status || {}) }
	};
}

function makeRS(name: string, uid: string, revision = '1'): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'ReplicaSet',
		metadata: {
			name,
			namespace: 'apps',
			uid,
			annotations: { 'deployment.kubernetes.io/revision': revision },
			ownerReferences: [
				{
					apiVersion: 'apps/v1',
					kind: 'Deployment',
					name: 'web-frontend',
					uid: 'deploy-uid-1',
					controller: true
				}
			]
		},
		spec: { replicas: 2 },
		status: { replicas: 2, readyReplicas: 2 }
	};
}

function makePod(
	name: string,
	uid: string,
	rsName: string,
	rsUid: string,
	containers: { name: string; ready?: boolean; waitingReason?: string }[] = [{ name: 'app', ready: true }]
): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: {
			name,
			namespace: 'apps',
			uid,
			ownerReferences: [
				{
					apiVersion: 'apps/v1',
					kind: 'ReplicaSet',
					name: rsName,
					uid: rsUid,
					controller: true
				}
			]
		},
		spec: {
			containers: containers.map((c) => ({ name: c.name, image: 'ghcr.io/nodus/app:v1' }))
		},
		status: {
			phase: 'Running',
			conditions: [{ type: 'Ready', status: containers.every((c) => c.ready !== false) ? 'True' : 'False' }],
			containerStatuses: containers.map((c) => ({
				name: c.name,
				ready: c.ready !== false,
				state: c.waitingReason
					? { waiting: { reason: c.waitingReason, message: 'waiting' } }
					: { running: {} }
			}))
		}
	};
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		flushSync();
		await tick();
		await Promise.resolve();
	}
	await new Promise((resolve) => setTimeout(resolve, 10));
	flushSync();
}

describe('Deployment Logs Tab (9.2)', () => {
	const ws = getSharedWebSocket();
	let logSubs: { id: string; config: LogSubscriptionConfig }[];
	let unsubscribedIds: string[];
	let statusListeners: Set<(s: WSConnectionStatus) => void>;
	let wsReconnectingFlag = false;

	beforeEach(() => {
		vi.restoreAllMocks();
		unexpectedFetch.mockClear();
		vi.stubGlobal('fetch', unexpectedFetch);
		target = document.createElement('div');
		document.body.append(target);

		logSubs = [];
		unsubscribedIds = [];
		statusListeners = new Set();
		wsReconnectingFlag = false;

		vi.spyOn(ws, 'subscribeLogs').mockImplementation((config) => {
			const id = `dep-log-${logSubs.length + 1}`;
			logSubs.push({ id, config });
			return id;
		});
		vi.spyOn(ws, 'unsubscribe').mockImplementation((id) => {
			unsubscribedIds.push(id);
		});
		vi.spyOn(ws, 'addStatusListener').mockImplementation((fn) => {
			statusListeners.add(fn);
			return () => statusListeners.delete(fn);
		});
		vi.spyOn(ws, 'isReconnecting', 'get').mockImplementation(() => wsReconnectingFlag);
	});

	afterEach(async () => {
		try {
			expect(unexpectedFetch).not.toHaveBeenCalled();
		} finally {
			if (app) await unmount(app);
			app = undefined;
			target.remove();
			vi.restoreAllMocks();
			vi.unstubAllGlobals();
		}
	});

	function mockHierarchy(replicaSets: RawResource[], pods: RawResource[]) {
		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_c, res): Promise<ResourceListResponse> => {
			if (res === 'replicasets') return { items: replicaSets, resourceVersion: '1' };
			if (res === 'pods') return { items: pods, resourceVersion: '1' };
			return { items: [], resourceVersion: '1' };
		});
	}

	it('does NOT auto-subscribe on Overview or on Logs tab mount without explicit user selection', async () => {
		const rs = makeRS('web-frontend-v1', 'rs-1', '1');
		const pod1 = makePod('pod-alpha', 'uid-alpha', 'web-frontend-v1', 'rs-1');
		mockHierarchy([rs], [pod1]);

		// 1. Overview must never start log subscriptions
		app = mount(ComponentHarness, {
			target,
			props: {
				component: OverviewTab,
				initial: { clusterId: 'c1', kind: 'deployments', resource: makeDeployment() }
			}
		});
		await settle();
		expect(ws.subscribeLogs).not.toHaveBeenCalled();
		await unmount(app);

		// 2. DeploymentLogsTab must show explicit candidates unchecked and NOT subscribe until user picks one
		app = mount(ComponentHarness, {
			target,
			props: {
				component: DeploymentLogsTab,
				initial: { clusterId: 'c1', deployment: makeDeployment() }
			}
		});
		await settle();
		expect(ws.subscribeLogs).not.toHaveBeenCalled();
		const checkboxes = target.querySelectorAll<HTMLInputElement>('.dep-candidate-list input[type="checkbox"]');
		expect(checkboxes).toHaveLength(1);
		expect(checkboxes[0].checked).toBe(false);
	});

	it('streams multiple labeled sources, isolates partial error/EOF, signals gaps/eviction/reconnect, and keeps search/pause local', async () => {
		const rs = makeRS('web-frontend-v1', 'rs-1', '1');
		const pod1 = makePod('pod-alpha', 'uid-alpha', 'web-frontend-v1', 'rs-1', [
			{ name: 'frontend', ready: true }
		]);
		const pod2 = makePod('pod-beta', 'uid-beta', 'web-frontend-v1', 'rs-1', [
			{ name: 'sidecar', ready: true }
		]);
		const podBroken = makePod('pod-broken', 'uid-broken', 'web-frontend-v1', 'rs-1', [
			{ name: 'frontend', ready: false, waitingReason: 'CrashLoopBackOff' }
		]);
		// Pod without UID cannot be safely subscribed
		const podNoUid = makePod('pod-nouid', '', 'web-frontend-v1', 'rs-1');
		mockHierarchy([rs], [pod1, pod2, podBroken, podNoUid]);

		app = mount(ComponentHarness, {
			target,
			props: {
				component: DeploymentLogsTab,
				initial: { clusterId: 'c1', deployment: makeDeployment() }
			}
		});
		await settle();

		const checkboxes = Array.from(
			target.querySelectorAll<HTMLInputElement>('.dep-candidate-list input[type="checkbox"]')
		);
		expect(checkboxes).toHaveLength(4);
		// Broken waiting pod and no-UID pod are disabled
		expect(checkboxes[2].disabled).toBe(true);
		expect(checkboxes[3].disabled).toBe(true);

		// Select pod-alpha/frontend and pod-beta/sidecar
		checkboxes[0].click();
		checkboxes[1].click();
		await settle();
		expect(logSubs).toHaveLength(2);
		expect(logSubs[0].config.uid).toBe('uid-alpha');
		expect(logSubs[1].config.uid).toBe('uid-beta');

		logSubs[0].config.onSubscribed?.();
		logSubs[1].config.onSubscribed?.();
		logSubs[0].config.onLines({ lines: ['2026-12-05T10:00:00Z alpha boot ok'] });
		logSubs[1].config.onLines({ lines: ['2026-12-05T10:00:01Z beta sidecar ready'] });
		await settle();

		const rows = Array.from(target.querySelectorAll('.log-row-railway'));
		expect(rows).toHaveLength(2);
		expect(rows[0].textContent).toContain('pod-alpha');
		expect(rows[0].textContent).toContain('frontend');
		expect(rows[0].textContent).toContain('alpha boot ok');
		expect(rows[1].textContent).toContain('pod-beta');
		expect(rows[1].textContent).toContain('sidecar');
		expect(rows[1].textContent).toContain('beta sidecar ready');

		// Search filters locally without resubscribing
		const search = target.querySelector<HTMLInputElement>('input[type="search"]')!;
		search.value = 'sidecar';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(target.querySelectorAll('.log-row-railway')).toHaveLength(1);
		expect(target.textContent).toContain('beta sidecar ready');
		expect(logSubs).toHaveLength(2);
		search.value = '';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();

		// Pause freezes visible output while active streams keep buffering
		const pauseBtn = target.querySelector<HTMLButtonElement>('button[aria-label="Приостановить отображение"]')!;
		pauseBtn.click();
		await settle();
		expect(target.textContent).toContain('PAUSED');
		logSubs[0].config.onLines({ lines: ['2026-12-05T10:00:02Z alpha buffered while paused'] });
		await settle();
		expect(target.querySelectorAll('.log-row-railway')).toHaveLength(2);

		// Resume displays buffered line
		target.querySelector<HTMLButtonElement>('button[aria-label="Возобновить отображение"]')!.click();
		await settle();
		expect(target.querySelectorAll('.log-row-railway')).toHaveLength(3);
		expect(target.textContent).toContain('alpha buffered while paused');

		// Upstream gap on pod-alpha
		logSubs[0].config.onGap({ droppedLines: 12, reason: 'overflow' });
		await settle();
		expect(target.textContent).toContain('Upstream-пропуски: 12');

		// Reconnecting banner on WS drop, then recovery with explicit possible-gap notice (tailLines=0)
		wsReconnectingFlag = true;
		for (const listener of statusListeners) listener('closed');
		await settle();
		expect(target.textContent).toContain('Переподключение WS');
		wsReconnectingFlag = false;
		for (const listener of statusListeners) listener('open');
		logSubs[0].config.onSubscribed?.();
		logSubs[1].config.onSubscribed?.();
		await settle();
		expect(target.textContent).not.toContain('Соединение WebSocket потеряно');
		expect(target.textContent).toContain('Соединение WebSocket восстанавливалось (tailLines=0)');
		expect(target.textContent).toContain('за время разрыва возможен пропуск строк');

		// Partial failure on pod-beta unsubscribes ONLY pod-beta while pod-alpha keeps streaming
		logSubs[1].config.onError?.({ code: 'FORBIDDEN', message: 'forbidden' });
		await settle();
		expect(unsubscribedIds).toEqual(['dep-log-2']);
		expect(target.textContent).toContain('pod-beta / sidecar');
		expect(target.textContent).toContain('остальные источники продолжают работу');

		logSubs[0].config.onLines({ lines: ['2026-12-05T10:00:05Z alpha still alive'] });
		await settle();
		expect(target.textContent).toContain('alpha still alive');

		// Bounded buffer eviction (exceed 2000 lines) signals local eviction clearly
		const burst = Array.from({ length: 2010 }, (_, i) => `2026-12-05T10:01:00Z burst line ${i}`);
		logSubs[0].config.onLines({ lines: burst });
		await settle();
		expect(target.textContent).toContain('Локальное вытеснение');
		expect(target.querySelectorAll('.log-row-railway').length).toBeLessThanOrEqual(2001);
	});

	it('enforces UI source limit (4), unsubscribes single removed source, ignores watch resourceVersion, blocks reused pod name on refresh, and cleans up on UID/cluster/unmount', async () => {
		const rs = makeRS('web-frontend-v1', 'rs-1', '1');
		const pods = [1, 2, 3, 4, 5].map((n) =>
			makePod(`pod-${n}`, `uid-${n}`, 'web-frontend-v1', 'rs-1')
		);
		mockHierarchy([rs], pods);

		const deployment = makeDeployment();
		app = mount(ComponentHarness, {
			target,
			props: {
				component: DeploymentLogsTab,
				initial: { clusterId: 'c1', deployment }
			}
		});
		await settle();

		let checkboxes = Array.from(
			target.querySelectorAll<HTMLInputElement>('.dep-candidate-list input[type="checkbox"]')
		);
		expect(checkboxes).toHaveLength(5);
		for (let i = 0; i < MAX_DEPLOYMENT_LOG_SOURCES; i++) {
			checkboxes[i].click();
		}
		await settle();
		expect(logSubs).toHaveLength(4);
		expect(checkboxes[4].disabled).toBe(true);
		expect(target.textContent).toContain('Выбрано максимум 4 источников');

		// Remove only source #2 -> only dep-log-2 is unsubscribed
		target.querySelector<HTMLButtonElement>('button[aria-label="Отключить источник pod-2/app"]')?.click();
		await settle();
		expect(unsubscribedIds).toEqual(['dep-log-2']);
		expect(checkboxes[4].disabled).toBe(false);

		// Watch resourceVersion update on same Deployment UID must NOT resubscribe or refetch
		const getResourcesSpy = vi.spyOn(api, 'getResourcesPage');
		getResourcesSpy.mockClear();
		app.update({
			deployment: makeDeployment({
				metadata: { name: 'web-frontend', namespace: 'apps', uid: 'deploy-uid-1', resourceVersion: '99' }
			})
		});
		await settle();
		expect(getResourcesSpy).not.toHaveBeenCalled();
		expect(unsubscribedIds).toEqual(['dep-log-2']);

		// Late callback for unsubscribed source dep-log-2 must NOT mutate shared buffer
		logSubs[1].config.onLines({ lines: ['2026-12-05T10:02:00Z LATE_AFTER_UNSUB'] });
		await settle();
		expect(target.textContent).not.toContain('LATE_AFTER_UNSUB');

		// Refresh failure (e.g. Pods 403) must preserve active subscriptions instead of marking them stale
		getResourcesSpy.mockImplementation(async (_c, res) => {
			if (res === 'replicasets') return { items: [rs], resourceVersion: '2' };
			throw new ApiClientError(403, 'FORBIDDEN', 'pods denied');
		});
		target.querySelector<HTMLButtonElement>('button[title*="Обновить список"]')?.click();
		await settle();
		expect(unsubscribedIds).toEqual(['dep-log-2']);
		expect(target.textContent).toContain('активные подписки сохранены');

		// Reused pod name with DIFFERENT UID on complete refresh must NOT attach to existing subscription
		const replacedPod1 = makePod('pod-1', 'uid-1-recreated', 'web-frontend-v1', 'rs-1');
		mockHierarchy([rs], [replacedPod1, pods[2], pods[3]]);
		target.querySelector<HTMLButtonElement>('button[title*="Обновить список"]')?.click();
		await settle();
		expect(unsubscribedIds).toContain('dep-log-1');
		expect(target.textContent).toContain('UID изменён');
		checkboxes = Array.from(
			target.querySelectorAll<HTMLInputElement>('.dep-candidate-list input[type="checkbox"]')
		);
		expect(checkboxes[0].checked).toBe(false);

		// Changing Deployment UID cancels all remaining active subscriptions (dep-log-3, dep-log-4) without duplicate unsubscribe
		const beforeUidSwitchCount = unsubscribedIds.length;
		app.update({
			deployment: makeDeployment({
				metadata: { name: 'web-frontend', namespace: 'apps', uid: 'deploy-uid-2', resourceVersion: '100' }
			})
		});
		await settle();
		expect(unsubscribedIds.slice(beforeUidSwitchCount)).toEqual(['dep-log-3', 'dep-log-4']);

		// formatLogStreamError must never leak raw fallback error messages
		expect(formatLogStreamError({ code: 'UNKNOWN_CODE', message: 'secret-bearer-leak' })).toBe('Ошибка потока логов.');
		expect(formatLogStreamError({ code: 'INTERNAL', message: 'raw stack trace' })).not.toContain('raw stack trace');

		// Direct tab=logs support on Inspector for Deployment
		await unmount(app);
		app = mount(Inspector, {
			target,
			props: {
				clusterId: 'c1',
				kind: 'deployments',
				resource: deployment,
				activeTab: 'logs'
			}
		});
		await settle();
		expect(target.querySelector('#tab-logs')?.getAttribute('aria-selected')).toBe('true');
		expect(target.querySelector('[aria-label="Источники логов Deployment"]')).not.toBeNull();
	});
});
