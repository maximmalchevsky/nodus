import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import Inspector from '../lib/components/inspector/Inspector.svelte';
import TimelineTab from '../lib/components/inspector/TimelineTab.svelte';
import EnvironmentSwitch from '../lib/components/inspector/EnvironmentSwitch.svelte';
import { api, ApiClientError } from '../lib/api/client';
import type { ClusterSummary, RawResource } from '../lib/api/types';
import {
	buildResourceTimeline,
	isTimelineKind,
	parseValidTimestamp
} from '../lib/resources/resourceTimeline';
import {
	computeEnvironmentConfigDiff,
	DEPLOYMENT_REVISION_ANNOTATION,
	formatCompareSideError,
	isEnvCompareSupported,
	LAST_APPLIED_ANNOTATION,
	normalizeResourceForCompare,
	verifyExactResourceIdentity
} from '../lib/resources/environmentCompare';
import { normalizeInspectorTab, resourceTabHref } from '../lib/stores/resourceTabs';
import { clustersStore } from '../lib/stores/clusters';
import {
	resetEnvironmentMappingsForTests,
	setEnvironmentMapping
} from '../lib/stores/environmentMapping';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const gotoMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock('$app/navigation', () => ({ goto: gotoMock }));

function createDeferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (r?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

function makeMemoryStorage(): Storage {
	const data = new Map<string, string>();
	return {
		get length() {
			return data.size;
		},
		clear: () => data.clear(),
		getItem: (key: string) => (data.has(key) ? data.get(key)! : null),
		key: (index: number) => Array.from(data.keys())[index] ?? null,
		removeItem: (key: string) => {
			data.delete(key);
		},
		setItem: (key: string, value: string) => {
			data.set(key, String(value));
		}
	};
}

function makeCluster(id: string, displayName: string, context: string): ClusterSummary {
	return {
		id,
		displayName,
		context,
		server: `https://${id}.local:6443`,
		source: 'upload',
		insecureTLS: false,
		status: 'connected'
	};
}

async function flushUi(rounds = 5) {
	flushSync();
	for (let i = 0; i < rounds; i++) {
		await Promise.resolve();
		await tick();
	}
	await new Promise((r) => setTimeout(r, 15));
	flushSync();
}

const samplePod: RawResource = {
	apiVersion: 'v1',
	kind: 'Pod',
	metadata: {
		name: 'api-0',
		namespace: 'apps',
		uid: 'pod-uid-1',
		creationTimestamp: '2026-12-23T10:00:00Z'
	},
	spec: {
		nodeName: 'worker-1',
		containers: [{ name: 'app', image: 'ghcr.io/example/api:1.2.3' }]
	},
	status: {
		phase: 'Running',
		startTime: '2026-12-23T10:00:05Z',
		conditions: [
			{
				type: 'PodScheduled',
				status: 'True',
				lastTransitionTime: '2026-12-23T10:00:01Z'
			},
			{
				type: 'Ready',
				status: 'False',
				reason: 'ContainersNotReady',
				message: 'app restarting',
				lastTransitionTime: '2026-12-23T10:05:00Z'
			}
		],
		containerStatuses: [
			{
				name: 'app',
				restartCount: 3,
				state: { running: { startedAt: '2026-12-23T10:04:30Z' } },
				lastState: {
					terminated: {
						reason: 'OOMKilled',
						exitCode: 137,
						startedAt: '2026-12-23T10:01:00Z',
						finishedAt: '2026-12-23T10:04:00Z'
					}
				}
			}
		]
	}
};

const sampleDeployment: RawResource = {
	apiVersion: 'apps/v1',
	kind: 'Deployment',
	metadata: {
		name: 'web',
		namespace: 'apps',
		uid: 'dep-uid-1',
		creationTimestamp: '2026-12-23T09:00:00Z',
		annotations: { 'deployment.kubernetes.io/revision': '2' }
	},
	spec: {
		replicas: 2,
		template: {
			metadata: { labels: { app: 'web' } },
			spec: { containers: [{ name: 'web', image: 'nginx:1.27' }] }
		}
	},
	status: {
		observedGeneration: 2,
		conditions: [
			{
				type: 'Progressing',
				status: 'True',
				reason: 'NewReplicaSetAvailable',
				lastTransitionTime: '2026-12-23T09:00:10Z',
				lastUpdateTime: '2026-12-23T09:30:20Z'
			}
		]
	}
};

const sampleStatefulSet: RawResource = {
	apiVersion: 'apps/v1',
	kind: 'StatefulSet',
	metadata: {
		name: 'db',
		namespace: 'apps',
		uid: 'sts-uid-1',
		creationTimestamp: '2026-12-23T08:00:00Z'
	},
	spec: { replicas: 3 },
	status: {
		currentRevision: 'db-aaa111',
		updateRevision: 'db-bbb222',
		conditions: [
			{ type: 'CustomCond', status: 'True' }
		]
	}
};

describe('Stage 28: resourceTimeline helper', () => {
	beforeEach(() => {
		resetLocaleForTests();
		setLocale('en');
	});

	afterEach(() => {
		resetLocaleForTests();
	});

	it('validates timestamps strictly and recognizes only timeline resource kinds', () => {
		expect(isTimelineKind('pods')).toBe(true);
		expect(isTimelineKind('deployments')).toBe(true);
		expect(isTimelineKind('statefulsets')).toBe(true);
		expect(isTimelineKind('services')).toBe(false);
		expect(isTimelineKind('secrets')).toBe(false);

		expect(parseValidTimestamp('2026-12-23T10:00:00Z')).not.toBeNull();
		expect(parseValidTimestamp('0001-01-01T00:00:00Z')).toBeNull();
		expect(parseValidTimestamp('')).toBeNull();
		expect(parseValidTimestamp('not-a-date')).toBeNull();
		expect(parseValidTimestamp(null)).toBeNull();
	});

	it('builds ordered Pod timeline with container terminations, UID-matched events, and undated earlier restarts', () => {
		const model = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'pods',
			resource: samplePod,
			sortOrder: 'asc',
			locale: 'en',
			events: {
				truncated: false,
				items: [
					{
						apiVersion: 'v1',
						kind: 'Event',
						metadata: { name: 'ev-match', namespace: 'apps', uid: 'ev-1' },
						type: 'Warning',
						reason: 'BackOff',
						message: 'Back-off restarting failed container',
						count: 4,
						lastTimestamp: '2026-12-23T10:04:45Z',
						involvedObject: {
							apiVersion: 'v1',
							kind: 'Pod',
							namespace: 'apps',
							name: 'api-0',
							uid: 'pod-uid-1'
						}
					},
					{
						apiVersion: 'v1',
						kind: 'Event',
						metadata: { name: 'ev-other-uid', namespace: 'apps', uid: 'ev-2' },
						type: 'Warning',
						reason: 'WrongUidEvent',
						lastTimestamp: '2026-12-23T10:02:00Z',
						involvedObject: {
							apiVersion: 'v1',
							kind: 'Pod',
							namespace: 'apps',
							name: 'api-0',
							uid: 'pod-uid-OLD'
						}
					},
					{
						apiVersion: 'v1',
						kind: 'Event',
						metadata: { name: 'ev-no-uid', namespace: 'apps', uid: 'ev-3' },
						type: 'Normal',
						reason: 'UnverifiedNoUid',
						lastTimestamp: '2026-12-23T10:03:00Z',
						involvedObject: {
							apiVersion: 'v1',
							kind: 'Pod',
							namespace: 'apps',
							name: 'api-0'
						}
					}
				]
			}
		});

		// Strictly ordered ascending
		for (let i = 1; i < model.entries.length; i++) {
			expect(model.entries[i].timestampMs).toBeGreaterThanOrEqual(model.entries[i - 1].timestampMs);
		}
		expect(model.entries.some((e) => e.source === 'metadata.creationTimestamp')).toBe(true);
		expect(model.entries.some((e) => e.transition?.includes('OOMKilled'))).toBe(true);
		expect(model.entries.some((e) => e.title === 'BackOff' && e.count === 4)).toBe(true);
		expect(model.entries.some((e) => e.title === 'WrongUidEvent')).toBe(false);
		expect(model.entries.some((e) => e.title === 'UnverifiedNoUid')).toBe(false);
		expect(model.stats.unverifiedEventsSkipped).toBe(1);
		expect(model.notices.some((n) => n.code === 'events-uidless-skipped')).toBe(true);
		// Earlier 2 restarts have no timestamps -> undated, never inferred
		expect(model.undated.some((u) => u.title.includes('Earlier restarts') && u.title.includes('2'))).toBe(true);
		expect(model.incomplete).toBe(true);
	});

	it('does not infer dates for Pod restartCount when termination timestamp is missing', () => {
		const podNoTermTs: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'no-ts', namespace: 'apps', uid: 'uid-no-ts', creationTimestamp: '2026-12-23T10:00:00Z' },
			spec: { containers: [{ name: 'app', image: 'busybox' }] },
			status: {
				containerStatuses: [{ name: 'app', restartCount: 2, state: { waiting: { reason: 'CrashLoopBackOff' } } }]
			}
		};
		const model = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'pods',
			resource: podNoTermTs,
			locale: 'en'
		});
		expect(model.entries.map((e) => e.source)).toEqual(['metadata.creationTimestamp']);
		expect(model.undated.some((u) => u.source === 'status.containerStatuses[name=app].restartCount')).toBe(true);
		expect(model.incomplete).toBe(true);
	});

	it('includes only verified controller-owned ReplicaSets in Deployment rollout history and handles forbidden/truncated states', () => {
		const model = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'deployments',
			resource: sampleDeployment,
			sortOrder: 'desc',
			locale: 'en',
			replicaSets: {
				truncated: true,
				truncationReason: 'RS list truncated',
				items: [
					{
						apiVersion: 'apps/v1',
						kind: 'ReplicaSet',
						metadata: {
							name: 'web-rev2',
							namespace: 'apps',
							uid: 'rs-uid-2',
							creationTimestamp: '2026-12-23T09:30:00Z',
							annotations: { 'deployment.kubernetes.io/revision': '2' },
							ownerReferences: [
								{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'dep-uid-1', controller: true }
							]
						},
						spec: { replicas: 2 },
						status: { replicas: 2, readyReplicas: 2 }
					},
					{
						apiVersion: 'apps/v1',
						kind: 'ReplicaSet',
						metadata: {
							name: 'web-foreign',
							namespace: 'apps',
							uid: 'rs-uid-foreign',
							creationTimestamp: '2026-12-23T09:35:00Z',
							ownerReferences: [
								{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'OTHER-UID', controller: true }
							]
						}
					},
					{
						apiVersion: 'apps/v1',
						kind: 'ReplicaSet',
						metadata: {
							name: 'web-non-controller',
							namespace: 'apps',
							uid: 'rs-uid-nc',
							creationTimestamp: '2026-12-23T09:36:00Z',
							ownerReferences: [
								{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'dep-uid-1', controller: false }
							]
						}
					}
				]
			},
			eventsError: {
				forbidden: true,
				message: 'Insufficient permissions (403 Forbidden) to read Events.'
			}
		});

		expect(model.entries.some((e) => e.title.includes('web-rev2') && e.resourceLink?.href.includes('web-rev2'))).toBe(true);
		expect(model.entries.some((e) => e.title.includes('web-rev2') && e.detail?.includes('Current replicas: 2 / 2 ready'))).toBe(true);
		expect(model.entries.some((e) => e.title.includes('web-foreign'))).toBe(false);
		expect(model.entries.some((e) => e.title.includes('web-non-controller'))).toBe(false);
		expect(model.notices.some((n) => n.code === 'replicasets-truncated')).toBe(true);
		expect(model.notices.some((n) => n.code === 'events-forbidden')).toBe(true);
		expect(model.incomplete).toBe(true);
	});

	it('marks history incomplete when events or ReplicaSets sources are missing (not loaded)', () => {
		const depModel = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'deployments',
			resource: sampleDeployment,
			locale: 'en'
		});
		expect(depModel.incomplete).toBe(true);
		expect(depModel.notices.some((n) => n.code === 'replicasets-unavailable')).toBe(true);
		expect(depModel.notices.some((n) => n.code === 'events-unavailable')).toBe(true);

		const stsModel = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'statefulsets',
			resource: {
				...sampleStatefulSet,
				status: { currentRevision: 'db-1', updateRevision: 'db-1' }
			},
			locale: 'en'
		});
		expect(stsModel.incomplete).toBe(true);
		expect(stsModel.notices.some((n) => n.code === 'events-unavailable')).toBe(true);
	});

	it('handles StatefulSet revisions without inventing timestamps and flags missing UID', () => {
		const model = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'statefulsets',
			resource: sampleStatefulSet,
			locale: 'en'
		});
		expect(model.statefulSetRevisions).toEqual({
			current: 'db-aaa111',
			update: 'db-bbb222',
			differs: true
		});
		expect(model.undated.some((u) => u.title === 'CustomCond: True')).toBe(true);
		expect(model.incomplete).toBe(true);

		const noUidModel = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'statefulsets',
			resource: { ...sampleStatefulSet, metadata: { ...sampleStatefulSet.metadata, uid: undefined } },
			locale: 'en'
		});
		expect(noUidModel.notices.some((n) => n.code === 'missing-uid')).toBe(true);
	});

	it('normalizes timeline tab only for pods, deployments, and statefulsets', () => {
		expect(normalizeInspectorTab('pods', 'timeline')).toBe('timeline');
		expect(normalizeInspectorTab('deployments', 'timeline')).toBe('timeline');
		expect(normalizeInspectorTab('statefulsets', 'timeline')).toBe('timeline');
		expect(normalizeInspectorTab('services', 'timeline')).toBe('overview');
		expect(normalizeInspectorTab('secrets', 'timeline')).toBe('overview');

		expect(
			resourceTabHref({
				id: 'pods:apps:api-0',
				clusterId: 'c1',
				resourceKind: 'pods',
				namespace: 'apps',
				name: 'api-0',
				tab: 'timeline',
				pinned: false
			})
		).toBe('/c/c1/resources/pods/apps/api-0?tab=timeline');
	});
});

describe('Stage 28: Inspector & TimelineTab UI integration', () => {
	let target: HTMLDivElement;
	let instance: Record<string, any> | null = null;

	beforeEach(() => {
		vi.stubGlobal('localStorage', makeMemoryStorage());
		resetLocaleForTests();
		setLocale('en');
		target = document.createElement('div');
		document.body.appendChild(target);
	});

	afterEach(async () => {
		if (instance) {
			await unmount(instance);
			instance = null;
		}
		target.remove();
		vi.restoreAllMocks();
		resetLocaleForTests();
		vi.unstubAllGlobals();
	});

	it('renders Timeline tab for Pod, Deployment, StatefulSet only, supports keyboard navigation and direct activeTab', async () => {
		vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [], resourceVersion: '1' });
		const onTabChange = vi.fn();

		instance = mount(Harness, {
			target,
			props: {
				component: Inspector,
				initial: {
					clusterId: 'c1',
					kind: 'deployments',
					resource: sampleDeployment,
					activeTab: 'timeline',
					onTabChange
				}
			}
		});
		await flushUi();

		const timelineTab = target.querySelector<HTMLButtonElement>('#tab-timeline')!;
		expect(timelineTab).not.toBeNull();
		expect(timelineTab.getAttribute('aria-selected')).toBe('true');
		expect(target.querySelector('[data-testid="timeline-tab"]')).not.toBeNull();

		// ArrowRight from timeline -> yaml
		timelineTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		flushSync();
		expect(onTabChange).toHaveBeenCalledWith('yaml');

		// ArrowLeft from timeline -> events
		timelineTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
		flushSync();
		expect(onTabChange).toHaveBeenCalledWith('events');

		// StatefulSet shows timeline tab
		instance.update({ kind: 'statefulsets', resource: sampleStatefulSet, activeTab: 'timeline' });
		await flushUi();
		expect(target.querySelector('#tab-timeline')).not.toBeNull();
		expect(target.textContent).toContain('db-aaa111');
		expect(target.textContent).toContain('db-bbb222');

		// Service hides timeline tab and falls back to overview
		instance.update({
			kind: 'services',
			resource: { apiVersion: 'v1', kind: 'Service', metadata: { name: 'svc', namespace: 'apps', uid: 's1' } },
			activeTab: 'timeline'
		});
		await flushUi();
		expect(target.querySelector('#tab-timeline')).toBeNull();
		expect(target.querySelector('#tab-overview')?.getAttribute('aria-selected')).toBe('true');
	});

	it('displays 403 notice, supports sort toggle, category filter, and cancels stale requests on identity change', async () => {
		const slow = createDeferred<any>();
		const pageSpy = vi
			.spyOn(api, 'getResourcesPage')
			.mockReturnValueOnce(slow.promise)
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'secret-payload-canary'));

		const onOpenTab = vi.fn();
		instance = mount(Harness, {
			target,
			props: {
				component: TimelineTab,
				initial: {
					clusterId: 'c1',
					kind: 'pods',
					resource: samplePod,
					onOpenTab
				}
			}
		});
		flushSync();
		expect(pageSpy).toHaveBeenCalledTimes(1);

		const secondPod: RawResource = {
			...samplePod,
			metadata: { ...samplePod.metadata, name: 'api-1', uid: 'pod-uid-2' }
		};
		instance.update({ resource: secondPod });
		await flushUi();

		// Resolve stale request with warning event that must NOT appear
		slow.resolve({
			items: [
				{
					apiVersion: 'v1',
					kind: 'Event',
					metadata: { name: 'stale-ev', namespace: 'apps', uid: 'ev-stale' },
					type: 'Warning',
					reason: 'StaleEventMustNotAppear',
					lastTimestamp: '2026-12-23T10:09:00Z',
					involvedObject: { apiVersion: 'v1', kind: 'Pod', namespace: 'apps', name: 'api-0', uid: 'pod-uid-1' }
				}
			],
			resourceVersion: '1'
		});
		await flushUi();

		expect(target.textContent).not.toContain('StaleEventMustNotAppear');
		expect(target.textContent).not.toContain('secret-payload-canary');
		expect(target.textContent).toContain('403');
		expect(target.textContent).toContain('Incomplete history (403)');

		// Sort toggle button switches aria-pressed
		const sortBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('button')).find((b) =>
			b.textContent?.includes('Newest first')
		)!;
		sortBtn.click();
		flushSync();
		expect(sortBtn.textContent).toContain('Oldest first');

		// Redundant second nav under timeline title is removed
		expect(target.querySelector('.timeline-links')).toBeNull();
		expect(target.querySelector('.timeline-link-btn')).toBeNull();
	});

	it('includes undated items in All and category filter counts and keeps per-entry links without redundant nav', async () => {
		const podWithUndatedReady: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: {
				name: 'rel-api-7b1-a',
				namespace: 'apps',
				uid: 'pod-rel-uid',
				creationTimestamp: '2026-12-23T10:00:00Z'
			},
			spec: {
				containers: [{ name: 'api', image: 'ghcr.io/example/api:1.0.0' }]
			},
			status: {
				phase: 'Running',
				startTime: '2026-12-23T10:00:05Z',
				conditions: [{ type: 'Ready', status: 'True' }],
				containerStatuses: [
					{
						name: 'api',
						state: { running: { startedAt: '2026-12-23T10:00:10Z' } }
					}
				]
			}
		};

		const model = buildResourceTimeline({
			clusterId: 'c1',
			kind: 'pods',
			resource: podWithUndatedReady,
			locale: 'en',
			events: {
				truncated: false,
				items: [
					{
						apiVersion: 'v1',
						kind: 'Event',
						metadata: { name: 'ev-started', namespace: 'apps', uid: 'ev-rel-1' },
						type: 'Normal',
						reason: 'Started',
						message: 'Started container api',
						lastTimestamp: '2026-12-23T10:00:11Z',
						involvedObject: {
							apiVersion: 'v1',
							kind: 'Pod',
							namespace: 'apps',
							name: 'rel-api-7b1-a',
							uid: 'pod-rel-uid'
						}
					}
				]
			}
		});
		// 4 timestamped (creation, pod start, container start, event) + 1 undated (Ready condition)
		expect(model.entries.length).toBe(4);
		expect(model.undated.length).toBe(1);
		expect(model.stats.total).toBe(5);
		expect(model.stats.conditions).toBe(1);
		expect(model.stats.events).toBe(1);

		vi.spyOn(api, 'getResourcesPage').mockResolvedValueOnce({
			items: [
				{
					apiVersion: 'v1',
					kind: 'Event',
					metadata: { name: 'ev-started', namespace: 'apps', uid: 'ev-rel-1' },
					type: 'Normal',
					reason: 'Started',
					message: 'Started container api',
					lastTimestamp: '2026-12-23T10:00:11Z',
					involvedObject: {
						apiVersion: 'v1',
						kind: 'Pod',
						namespace: 'apps',
						name: 'rel-api-7b1-a',
						uid: 'pod-rel-uid'
					}
				}
			],
			resourceVersion: '1'
		});
		const onOpenTab = vi.fn();
		const onOpenLogs = vi.fn();

		instance = mount(Harness, {
			target,
			props: {
				component: TimelineTab,
				initial: {
					clusterId: 'c1',
					kind: 'pods',
					resource: podWithUndatedReady,
					onOpenTab,
					onOpenLogs
				}
			}
		});
		await flushUi();

		// No redundant top nav under timeline title
		expect(target.querySelector('.timeline-links')).toBeNull();

		const filterButtons = Array.from(
			target.querySelectorAll<HTMLButtonElement>('.status-filter-bar .status-filter-btn')
		);
		const findFilter = (label: string) =>
			filterButtons.find((b) => b.textContent?.trim().startsWith(label))!;

		const allBtn = findFilter('All');
		const condBtn = findFilter('Conditions');
		expect(allBtn.querySelector('.status-filter-count')?.textContent?.trim()).toBe('5');
		expect(condBtn.querySelector('.status-filter-count')?.textContent?.trim()).toBe('1');

		// Per-entry Events and Logs links remain functional
		const eventInlineBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('.timeline-inline-btn')).find(
			(b) => b.textContent?.trim() === 'Events'
		)!;
		eventInlineBtn.click();
		expect(onOpenTab).toHaveBeenCalledWith('events');

		const logsInlineBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('.timeline-inline-btn')).find(
			(b) => b.textContent?.trim() === 'Logs'
		)!;
		logsInlineBtn.click();
		expect(onOpenLogs).toHaveBeenCalledWith('api', 'current');

		// Selecting Conditions shows the undated Ready condition and hides timestamped rows
		condBtn.click();
		flushSync();
		expect(condBtn.getAttribute('aria-pressed')).toBe('true');
		expect(target.querySelector('.timeline-list')).toBeNull();
		expect(target.querySelector('.timeline-undated-section')?.textContent).toContain('Ready: True');
	});

	it('retains per-entry Rollout link for Deployment timeline entries', async () => {
		vi.spyOn(api, 'getResourcesPage')
			.mockResolvedValueOnce({ items: [], resourceVersion: '1' })
			.mockResolvedValueOnce({
				items: [
					{
						apiVersion: 'apps/v1',
						kind: 'ReplicaSet',
						metadata: {
							name: 'web-rev2',
							namespace: 'apps',
							uid: 'rs-uid-2',
							creationTimestamp: '2026-12-23T09:30:00Z',
							annotations: { 'deployment.kubernetes.io/revision': '2' },
							ownerReferences: [
								{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'dep-uid-1', controller: true }
							]
						},
						spec: { replicas: 2 },
						status: { replicas: 2, readyReplicas: 2 }
					}
				],
				resourceVersion: '1'
			});
		const onOpenTab = vi.fn();

		instance = mount(Harness, {
			target,
			props: {
				component: TimelineTab,
				initial: {
					clusterId: 'c1',
					kind: 'deployments',
					resource: sampleDeployment,
					onOpenTab
				}
			}
		});
		await flushUi();

		expect(target.querySelector('.timeline-links')).toBeNull();
		const rolloutBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('.timeline-inline-btn')).find(
			(b) => b.textContent?.trim() === 'Rollout'
		)!;
		expect(rolloutBtn).toBeTruthy();
		rolloutBtn.click();
		expect(onOpenTab).toHaveBeenCalledWith('rollout');
	});
});

describe('Stage 29: environmentCompare helper', () => {
	it('allows supported namespaced nonsecret kinds and disables secrets/pods/events/replicasets', () => {
		expect(isEnvCompareSupported('deployments')).toBe(true);
		expect(isEnvCompareSupported('statefulsets')).toBe(true);
		expect(isEnvCompareSupported('configmaps')).toBe(true);
		expect(isEnvCompareSupported('services')).toBe(true);
		expect(isEnvCompareSupported('ingresses')).toBe(true);
		expect(isEnvCompareSupported('networkpolicies')).toBe(true);
		expect(isEnvCompareSupported('cronjobs')).toBe(true);
		expect(isEnvCompareSupported('persistentvolumeclaims')).toBe(true);

		expect(isEnvCompareSupported('secrets')).toBe(false);
		expect(isEnvCompareSupported('pods')).toBe(false);
		expect(isEnvCompareSupported('events')).toBe(false);
		expect(isEnvCompareSupported('replicasets')).toBe(false);
		expect(isEnvCompareSupported('nodes')).toBe(false);
	});

	it('verifies exact resource identity and always rejects Secrets', () => {
		const valid: RawResource = {
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: { name: 'cfg', namespace: 'prod-ns' }
		};
		expect(verifyExactResourceIdentity(valid, 'ConfigMap', 'prod-ns', 'cfg').ok).toBe(true);
		expect(verifyExactResourceIdentity(valid, 'ConfigMap', 'other-ns', 'cfg')).toEqual({
			ok: false,
			reason: 'mismatch'
		});
		expect(
			verifyExactResourceIdentity(
				{ apiVersion: 'v1', kind: 'Secret', metadata: { name: 'sec', namespace: 'prod-ns' } },
				'Secret',
				'prod-ns',
				'sec'
			)
		).toEqual({ ok: false, reason: 'secret' });
	});

	it('ignores runtime noise and detects meaningful structural config diffs without mutating input', () => {
		const left: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: {
				name: 'web',
				namespace: 'dev-apps',
				uid: 'uid-left',
				resourceVersion: '101',
				generation: 5,
				creationTimestamp: '2026-01-01T00:00:00Z',
				managedFields: [{ manager: 'kubectl' }],
				labels: { app: 'web' },
				annotations: {
					[LAST_APPLIED_ANNOTATION]: '{"old":true}',
					'custom/note': 'same'
				}
			},
			spec: { replicas: 2 },
			status: { readyReplicas: 2, availableReplicas: 2 }
		};

		const rightSameConfig: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: {
				name: 'web',
				namespace: 'prod-apps',
				uid: 'uid-right',
				resourceVersion: '999',
				generation: 12,
				creationTimestamp: '2026-06-01T00:00:00Z',
				managedFields: [{ manager: 'helm' }],
				annotations: {
					'custom/note': 'same',
					[LAST_APPLIED_ANNOTATION]: '{"new":true}'
				},
				labels: { app: 'web' }
			},
			spec: { replicas: 2 },
			status: { readyReplicas: 1, availableReplicas: 1 }
		};

		const equalRes = computeEnvironmentConfigDiff(left, rightSameConfig);
		expect(equalRes.diff.status).toBe('equal');
		// Input must not be mutated
		expect(left.metadata.uid).toBe('uid-left');
		expect(normalizeResourceForCompare(left).status).toBeUndefined();

		const rightChanged: RawResource = {
			...rightSameConfig,
			spec: { replicas: 4 }
		};
		const changedRes = computeEnvironmentConfigDiff(left, rightChanged);
		expect(changedRes.diff.status).toBe('changed');
		expect(changedRes.diff.addedCount).toBe(1);
		expect(changedRes.diff.removedCount).toBe(1);
	});

	it('uses null-prototype dicts to preserve ConfigMap __proto__ key, ignores ownerReferences[].uid and revision annotation, ignores key order, and retains repeated array order', () => {
		const makeDataWithProto = (protoVal: string, extraFirst: boolean) => {
			const data: Record<string, string> = Object.create(null);
			if (extraFirst) {
				data.b = '2';
				data.a = '1';
				data.__proto__ = protoVal;
			} else {
				data.__proto__ = protoVal;
				data.a = '1';
				data.b = '2';
			}
			return data;
		};

		const cmLeft: RawResource = {
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: {
				name: 'proto-cm',
				namespace: 'dev',
				annotations: {
					[DEPLOYMENT_REVISION_ANNOTATION]: '3',
					'app/note': 'same'
				},
				ownerReferences: [
					{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'owner-uid-1', controller: true }
				]
			},
			data: makeDataWithProto('dev-val', true)
		};

		const cmSameConfig: RawResource = {
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: {
				name: 'proto-cm',
				namespace: 'prod',
				ownerReferences: [
					{ controller: true, uid: 'owner-uid-999', name: 'web', kind: 'Deployment', apiVersion: 'apps/v1' }
				],
				annotations: {
					'app/note': 'same',
					[DEPLOYMENT_REVISION_ANNOTATION]: '42'
				}
			},
			data: makeDataWithProto('dev-val', false)
		};

		const normLeft = normalizeResourceForCompare(cmLeft);
		expect(Object.getPrototypeOf(normLeft)).toBeNull();
		expect(Object.getPrototypeOf(normLeft.data)).toBeNull();
		expect(Object.prototype.propertyIsEnumerable.call(normLeft.data, '__proto__')).toBe(true);
		expect((normLeft.data as Record<string, unknown>).__proto__).toBe('dev-val');

		// Equal despite different key order, ownerReferences[].uid, and deployment.kubernetes.io/revision
		expect(computeEnvironmentConfigDiff(cmLeft, cmSameConfig).diff.status).toBe('equal');

		// __proto__ value change IS detected
		const cmProtoChanged: RawResource = {
			...cmSameConfig,
			data: makeDataWithProto('prod-val', false)
		};
		const protoDiff = computeEnvironmentConfigDiff(cmLeft, cmProtoChanged);
		expect(protoDiff.diff.status).toBe('changed');
		expect(protoDiff.diff.addedCount).toBe(1);
		expect(protoDiff.diff.removedCount).toBe(1);

		// ownerReferences name/kind/controller changes ARE detected
		for (const badRef of [
			{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'other-web', uid: 'owner-uid-999', controller: true },
			{ apiVersion: 'apps/v1', kind: 'StatefulSet', name: 'web', uid: 'owner-uid-999', controller: true },
			{ apiVersion: 'apps/v1', kind: 'Deployment', name: 'web', uid: 'owner-uid-999', controller: false }
		]) {
			const res = computeEnvironmentConfigDiff(cmLeft, {
				...cmSameConfig,
				metadata: { ...cmSameConfig.metadata, ownerReferences: [badRef] }
			});
			expect(res.diff.status).toBe('changed');
		}

		// Repeated array values retain order
		const depArrLeft: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'arr', namespace: 'dev' },
			spec: { args: ['--flag', 'a', '--flag', 'b'] }
		};
		const depArrSame: RawResource = {
			...depArrLeft,
			metadata: { name: 'arr', namespace: 'prod' },
			spec: { args: ['--flag', 'a', '--flag', 'b'] }
		};
		const depArrReordered: RawResource = {
			...depArrLeft,
			metadata: { name: 'arr', namespace: 'prod' },
			spec: { args: ['--flag', 'b', '--flag', 'a'] }
		};
		expect(computeEnvironmentConfigDiff(depArrLeft, depArrSame).diff.status).toBe('equal');
		expect(computeEnvironmentConfigDiff(depArrLeft, depArrReordered).diff.status).toBe('changed');
	});

	it('stops early with too-large on oversized objects and sanitizes side errors', () => {
		const hugeLeft: RawResource = {
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: { name: 'big', namespace: 'dev' },
			data: { blob: 'x'.repeat(2000) }
		};
		const hugeRight: RawResource = {
			...hugeLeft,
			metadata: { name: 'big', namespace: 'prod' }
		};
		const res = computeEnvironmentConfigDiff(hugeLeft, hugeRight, { maxChars: 200 });
		expect(res.diff.status).toBe('too-large');
		if (res.diff.status === 'too-large') {
			expect(res.diff.reason).toBe('char-limit');
		}

		const canary = 'TOP-SECRET-RAW-ERROR';
		expect(
			formatCompareSideError(
				new ApiClientError(403, 'FORBIDDEN', canary),
				'Target',
				'ConfigMap',
				'prod',
				'cfg',
				'en'
			)
		).not.toContain(canary);
		expect(
			formatCompareSideError(
				new ApiClientError(404, 'NOT_FOUND', canary),
				'Target',
				'ConfigMap',
				'prod',
				'cfg',
				'en'
			)
		).toContain('404');
	});
});

describe('Stage 29: EnvironmentSwitch read-only Compare UI integration', () => {
	let container: HTMLDivElement;
	let mounted: Record<string, any>[] = [];

	beforeEach(() => {
		vi.stubGlobal('localStorage', makeMemoryStorage());
		resetLocaleForTests();
		setLocale('en');
		resetEnvironmentMappingsForTests();
		clustersStore.set([
			makeCluster('c-dev', 'dev', 'ctx-dev'),
			makeCluster('c-prod', 'prod', 'ctx-prod')
		]);
		container = document.createElement('div');
		document.body.append(container);
	});

	afterEach(async () => {
		while (mounted.length > 0) {
			await unmount(mounted.pop()!);
		}
		container.remove();
		vi.restoreAllMocks();
		resetEnvironmentMappingsForTests();
		resetLocaleForTests();
		vi.unstubAllGlobals();
	});

	it('disables Compare for unsupported kinds (pods) and never renders for secrets', () => {
		setEnvironmentMapping({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'prod-apps'
		});

		const podApp = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'pods', namespace: 'apps', name: 'api-0' }
		});
		mounted.push(podApp);
		flushSync();
		const cmpBtn = container.querySelector<HTMLButtonElement>('.env-compare-btn');
		expect(cmpBtn).not.toBeNull();
		expect(cmpBtn?.disabled).toBe(true);

		const secApp = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'secrets', namespace: 'apps', name: 'my-sec' }
		});
		mounted.push(secApp);
		flushSync();
		// Only the pod switch exists; secret renders nothing
		expect(container.querySelectorAll('.env-switch').length).toBe(1);
	});

	it('fetches both sides only on explicit click, shows config diff, handles equal/403/404, and cancels stale mid-flight changes', async () => {
		const getSpy = vi.spyOn(api, 'getResource');
		const app = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'configmaps', namespace: 'apps', name: 'app-cfg' }
		});
		mounted.push(app);
		flushSync();

		// Configure mapping -> MUST NOT fetch
		setEnvironmentMapping({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'prod-apps'
		});
		flushSync();
		expect(getSpy).not.toHaveBeenCalled();

		// 1. Diff found
		getSpy.mockImplementation(async (cid, _kind, ns, name) => ({
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: {
				name,
				namespace: ns,
				uid: cid === 'c-dev' ? 'u1' : 'u2',
				resourceVersion: cid === 'c-dev' ? '1' : '99'
			},
			data: { LOG_LEVEL: cid === 'c-dev' ? 'debug' : 'info' }
		}));

		container.querySelector<HTMLButtonElement>('.env-compare-btn')!.click();
		await flushUi();

		expect(getSpy).toHaveBeenCalledTimes(2);
		expect(container.querySelector('[data-testid="env-compare-dialog"]')).not.toBeNull();
		expect(container.textContent).toContain('Read-only');
		expect(container.textContent).toContain('debug');
		expect(container.textContent).toContain('info');

		// Escape closes dialog
		window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await flushUi();
		expect(container.querySelector('[data-testid="env-compare-dialog"]')).toBeNull();

		// 2. Equal (only runtime noise differs)
		getSpy.mockImplementation(async (cid, _kind, ns, name) => ({
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: {
				name,
				namespace: ns,
				uid: cid === 'c-dev' ? 'u1' : 'u2',
				resourceVersion: cid === 'c-dev' ? '10' : '20'
			},
			data: { LOG_LEVEL: 'info' }
		}));
		container.querySelector<HTMLButtonElement>('.env-compare-btn')!.click();
		await flushUi();
		expect(container.querySelector('[data-testid="env-compare-equal"]')).not.toBeNull();

		// 3. Target 403 error without raw payload leak
		getSpy
			.mockResolvedValueOnce({
				apiVersion: 'v1',
				kind: 'ConfigMap',
				metadata: { name: 'app-cfg', namespace: 'apps' },
				data: { k: 'v' }
			})
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'RAW-LEAK-CANARY'));
		Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="env-compare-dialog"] button'))
			.find((b) => b.textContent?.includes('Refresh'))!
			.click();
		await flushUi();
		expect(container.textContent).toContain('403');
		expect(container.textContent).not.toContain('RAW-LEAK-CANARY');

		// 4. Mid-flight mapping change cancels stale result and displays notice
		const dLeft = createDeferred<RawResource>();
		const dRight = createDeferred<RawResource>();
		getSpy.mockReturnValueOnce(dLeft.promise).mockReturnValueOnce(dRight.promise);
		Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="env-compare-dialog"] button'))
			.find((b) => b.textContent?.includes('Refresh'))!
			.click();
		flushSync();

		setEnvironmentMapping({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'staging-apps'
		});
		flushSync();

		dLeft.resolve({
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: { name: 'app-cfg', namespace: 'apps' },
			data: { k: 'stale-left' }
		});
		dRight.resolve({
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: { name: 'app-cfg', namespace: 'prod-apps' },
			data: { k: 'stale-right' }
		});
		await flushUi();

		expect(container.textContent).toContain('mapping changed');
		expect(container.textContent).not.toContain('stale-left');
		expect(container.textContent).not.toContain('stale-right');
	});

	it('blocks comparison if server unexpectedly returns a Secret object', async () => {
		setEnvironmentMapping({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'prod-apps'
		});
		vi.spyOn(api, 'getResource')
			.mockResolvedValueOnce({
				apiVersion: 'v1',
				kind: 'ConfigMap',
				metadata: { name: 'app-cfg', namespace: 'apps' },
				data: { a: '1' }
			})
			.mockResolvedValueOnce({
				apiVersion: 'v1',
				kind: 'Secret',
				metadata: { name: 'app-cfg', namespace: 'prod-apps' },
				data: { password: 'should-never-appear' }
			});

		const app = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'configmaps', namespace: 'apps', name: 'app-cfg' }
		});
		mounted.push(app);
		flushSync();

		container.querySelector<HTMLButtonElement>('.env-compare-btn')!.click();
		await flushUi();

		expect(container.textContent).toContain('Secret comparison is disabled');
		expect(container.textContent).not.toContain('should-never-appear');
	});
});
