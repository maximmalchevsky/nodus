import { describe, expect, it, vi } from 'vitest';
import type { ClusterSummary, RawResource, ResourceKind } from '../api/types';
import type { NavItemEntry } from '../stores/navigation';
import {
	SEARCHABLE_RESOURCE_KINDS,
	buildClusterEntries,
	buildCurrentPodActionEntries,
	buildRecentEntries,
	buildResourceEntries,
	buildSectionEntries,
	dedupePaletteEntries,
	matchPaletteEntries,
	resolvePaletteHref
} from './commandPaletteItems';

function makePod(name: string, namespace: string, uid = 'uid-1'): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: { name, namespace, uid }
	};
}

function makeNode(name: string): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Node',
		metadata: { name, uid: `node-${name}` }
	};
}

function makeCluster(overrides: Partial<ClusterSummary> & Pick<ClusterSummary, 'id'>): ClusterSummary {
	return {
		displayName: overrides.id,
		context: overrides.id,
		server: `https://${overrides.id}.example.com:6443`,
		source: 'upload',
		insecureTLS: false,
		status: 'connected',
		...overrides
	};
}

function makeRecent(overrides: Partial<NavItemEntry> & Pick<NavItemEntry, 'id' | 'clusterId' | 'label' | 'href'>): NavItemEntry {
	return {
		kind: 'resource',
		updatedAt: 1000,
		...overrides
	};
}

describe('commandPaletteItems', () => {
	it('excludes secrets from searchable kinds and resource entry generation', () => {
		expect(SEARCHABLE_RESOURCE_KINDS).not.toContain('secrets');
		const secret: RawResource = {
			apiVersion: 'v1',
			kind: 'Secret',
			metadata: { name: 'db-pass', namespace: 'prod' }
		};
		expect(buildResourceEntries('c1', 'secrets' as ResourceKind, [secret], undefined, 'en')).toEqual([]);
	});

	it('marks cluster-scoped sections and resources with preserveNamespace=false', () => {
		const sections = buildSectionEntries('c1', true, 'en');
		const nodesSection = sections.find((s) => s.id === 'section:c1:nodes');
		const podsSection = sections.find((s) => s.id === 'section:c1:pods');
		const pfSection = sections.find((s) => s.id === 'section:c1:port-forward');
		const clustersGlobal = sections.find((s) => s.id === 'global:clusters');

		expect(nodesSection?.preserveNamespace).toBe(false);
		expect(podsSection?.preserveNamespace).toBe(true);
		expect(pfSection?.href).toBe('/c/c1/port-forward');
		expect(clustersGlobal?.preserveNamespace).toBe(false);

		const withoutPf = buildSectionEntries('c1', false, 'en');
		expect(withoutPf.find((s) => s.id === 'section:c1:port-forward')).toBeUndefined();
		expect(withoutPf.find((s) => s.id === 'section:c1:logs')).toBeUndefined();

		const withLokiEn = buildSectionEntries('c1', false, 'en', true);
		const lokiEn = withLokiEn.find((s) => s.id === 'section:c1:logs')!;
		expect(lokiEn).toMatchObject({
			category: 'section',
			title: 'Log search (Loki)',
			href: '/c/c1/logs',
			preserveNamespace: true
		});
		expect(resolvePaletteHref(lokiEn, 'c1', 'apps')).toBe('/c/c1/logs?ns=apps');
		expect(resolvePaletteHref(lokiEn, 'c1', '*')).toBe('/c/c1/logs');
		expect(matchPaletteEntries(withLokiEn, 'loki archive', 10).map((e) => e.id)).toEqual(['section:c1:logs']);

		const withLokiRu = buildSectionEntries('c1', false, 'ru', true);
		expect(matchPaletteEntries(withLokiRu, 'поиск логи', 10).map((e) => e.id)).toEqual(['section:c1:logs']);

		const nodeEntries = buildResourceEntries('c1', 'nodes', [makeNode('worker-1')], undefined, 'en');
		expect(nodeEntries.every((e) => e.preserveNamespace === false)).toBe(true);
		expect(nodeEntries[0]?.subtitle).toBe('Node · cluster');

		const podEntries = buildResourceEntries('c1', 'pods', [makePod('api-0', 'prod')], vi.fn(), 'en');
		expect(podEntries.map((e) => e.category)).toEqual(['resource', 'action', 'action', 'action']);
		expect(podEntries[0]?.preserveNamespace).toBe(true);
		expect(podEntries[0]?.dedupeKey).toBe('resource:c1:pods:prod:api-0');
	});

	it('builds recent entries strictly scoped to the active cluster and safe local URLs', () => {
		const recent: NavItemEntry[] = [
			makeRecent({
				id: 'resource:pods:prod:api-0',
				clusterId: 'c1',
				label: 'api-0',
				sublabel: 'prod',
				resourceKind: 'pods',
				href: '/c/c1/resources/pods/prod/api-0',
				updatedAt: 200
			}),
			makeRecent({
				id: 'resource:nodes:_cluster:node-1',
				clusterId: 'c1',
				label: 'node-1',
				sublabel: 'Nodes',
				resourceKind: 'nodes',
				href: '/c/c1/resources/nodes/_cluster/node-1',
				updatedAt: 300
			}),
			makeRecent({
				id: 'resource:pods:default:other-cluster-pod',
				clusterId: 'c2',
				label: 'other-cluster-pod',
				sublabel: 'default',
				resourceKind: 'pods',
				href: '/c/c2/resources/pods/default/other-cluster-pod',
				updatedAt: 999
			}),
			makeRecent({
				id: 'resource:pods:default:spoofed-href',
				clusterId: 'c1',
				label: 'spoofed-href',
				resourceKind: 'pods',
				href: '/c/c2/resources/pods/default/spoofed-href',
				updatedAt: 500
			}),
			makeRecent({
				id: 'resource:pods:default:external',
				clusterId: 'c1',
				label: 'external',
				resourceKind: 'pods',
				href: 'https://evil.example/c/c1/resources/pods/default/external',
				updatedAt: 600
			}),
			makeRecent({
				id: 'section:pods',
				clusterId: 'c1',
				kind: 'section',
				label: 'Pods',
				resourceKind: 'pods',
				href: '/c/c1/resources/pods',
				updatedAt: 700
			}),
			makeRecent({
				id: 'resource:invalid:default:bad',
				clusterId: 'c1',
				label: 'bad',
				resourceKind: 'unknownkind' as ResourceKind,
				href: '/c/c1/resources/unknownkind/default/bad',
				updatedAt: 800
			})
		];

		const entries = buildRecentEntries('c1', recent, 'en');
		expect(entries.map((e) => e.title)).toEqual(['node-1', 'api-0']);
		expect(entries[0]).toMatchObject({
			category: 'recent',
			subtitle: 'Node · cluster',
			preserveNamespace: false,
			dedupeKey: 'resource:c1:nodes:_cluster:node-1'
		});
		expect(entries[1]).toMatchObject({
			category: 'recent',
			subtitle: 'Pod · prod',
			preserveNamespace: false,
			dedupeKey: 'resource:c1:pods:prod:api-0'
		});
		expect(buildRecentEntries(null, recent, 'en')).toEqual([]);
	});

	it('builds quick actions for the current Pod (logs, events, YAML, and bottom dock actions when raw Pod matches)', () => {
		expect(
			buildCurrentPodActionEntries('c1', null, {}, 'en')
		).toEqual([]);
		expect(
			buildCurrentPodActionEntries('c1', { resourceKind: 'pods', namespace: '_cluster', name: 'api-0' }, {}, 'en')
		).toEqual([]);

		const onOpenBottomLogs = vi.fn();
		const onOpenBottomEvents = vi.fn();
		const mismatchedPod = makePod('other', 'prod', 'uid-2');

		const withoutMatch = buildCurrentPodActionEntries(
			'c1',
			{ resourceKind: 'pods', namespace: 'prod', name: 'api-0', activeTab: 'events' },
			{ currentNamespace: 'staging', rawPod: mismatchedPod, onOpenBottomLogs, onOpenBottomEvents },
			'en'
		);
		expect(withoutMatch.map((e) => e.href)).toEqual([
			'/c/c1/resources/pods/prod/api-0?tab=logs',
			'/c/c1/resources/pods/prod/api-0?tab=events',
			'/c/c1/resources/pods/prod/api-0?tab=yaml'
		]);
		expect(withoutMatch.every((e) => e.preserveNamespace === false)).toBe(true);
		expect(withoutMatch.find((e) => e.id.endsWith(':events'))?.badge).toBe('Active');
		expect(withoutMatch.find((e) => e.id.endsWith(':logs'))?.badge).toBeUndefined();

		const pod = makePod('api-0', 'prod', 'uid-1');
		const withMatch = buildCurrentPodActionEntries(
			'c1',
			{ resourceKind: 'pods', namespace: 'prod', name: 'api-0', activeTab: 'logs' },
			{ currentNamespace: 'prod', rawPod: pod, onOpenBottomLogs, onOpenBottomEvents },
			'ru'
		);
		expect(withMatch).toHaveLength(5);
		expect(withMatch.find((e) => e.id.endsWith(':logs'))?.badge).toBe('Открыто');
		expect(withMatch.find((e) => e.id.endsWith(':logs'))?.preserveNamespace).toBe(true);

		withMatch.find((e) => e.id.endsWith(':bottom-logs'))?.onExecute?.();
		withMatch.find((e) => e.id.endsWith(':bottom-events'))?.onExecute?.();
		expect(onOpenBottomLogs).toHaveBeenCalledWith(pod);
		expect(onOpenBottomEvents).toHaveBeenCalledWith(pod);
	});

	it('builds cluster switch entries without duplicating the active cluster and handles RU/EN status labels', () => {
		const clusters: ClusterSummary[] = [
			makeCluster({ id: 'c1', displayName: 'Prod', status: 'connected' }),
			makeCluster({ id: 'c2', displayName: 'Staging', context: 'stg-ctx', server: 'https://stg.internal:6443', status: 'unauthorized' }),
			makeCluster({ id: 'c3', displayName: '', context: 'dev-ctx', server: 'not-a-url', status: 'tls-error' }),
			makeCluster({ id: '', displayName: 'Empty ID' })
		];

		const enEntries = buildClusterEntries(clusters, 'c1', 'en');
		expect(enEntries.map((e) => e.title)).toEqual(['Switch to Staging', 'Switch to dev-ctx']);
		expect(enEntries[0]).toMatchObject({
			category: 'cluster',
			href: '/c/c2/resources/pods',
			preserveNamespace: false,
			statusTone: 'warn',
			subtitle: 'stg-ctx · stg.internal:6443 · Unauthorized'
		});
		expect(enEntries[1]).toMatchObject({
			statusTone: 'error',
			subtitle: 'not-a-url · TLS error'
		});

		const ruNoActive = buildClusterEntries(clusters, null, 'ru');
		expect(ruNoActive.map((e) => e.title)).toEqual([
			'Открыть Prod',
			'Открыть Staging',
			'Открыть dev-ctx'
		]);
		expect(ruNoActive[0]?.subtitle).toContain('Подключён');
	});

	it('deduplicates recent resources, current Pod actions, hrefs, and IDs while keeping priority order', () => {
		const pod = makePod('api-0', 'prod');
		const currentActions = buildCurrentPodActionEntries(
			'c1',
			{ resourceKind: 'pods', namespace: 'prod', name: 'api-0' },
			{ currentNamespace: 'prod', rawPod: pod, onOpenBottomLogs: vi.fn() },
			'en'
		);
		const recent = buildRecentEntries(
			'c1',
			[
				makeRecent({
					id: 'resource:pods:prod:api-0',
					clusterId: 'c1',
					label: 'api-0',
					sublabel: 'prod',
					resourceKind: 'pods',
					href: '/c/c1/resources/pods/prod/api-0',
					updatedAt: 500
				})
			],
			'en'
		);
		const loaded = buildResourceEntries('c1', 'pods', [pod, makePod('worker-1', 'prod', 'uid-2')], vi.fn(), 'en');
		const duplicateHrefEntry = {
			id: 'extra:dup-href',
			category: 'section' as const,
			title: 'Duplicate Worker',
			subtitle: 'dup',
			href: '/c/c1/resources/pods/prod/worker-1/',
			keywords: 'worker-1'
		};

		const deduped = dedupePaletteEntries([...currentActions, ...recent, ...loaded, duplicateHrefEntry]);
		const api0OverviewMatches = deduped.filter((e) => e.href === '/c/c1/resources/pods/prod/api-0');
		const api0LogsMatches = deduped.filter((e) => e.href === '/c/c1/resources/pods/prod/api-0?tab=logs');
		const api0YamlMatches = deduped.filter((e) => e.href === '/c/c1/resources/pods/prod/api-0?tab=yaml');
		const api0BottomLogsMatches = deduped.filter((e) => e.title === 'api-0 — Logs in bottom panel');
		const workerMatches = deduped.filter((e) => e.title === 'worker-1' || e.title === 'Duplicate Worker');

		expect(api0OverviewMatches).toHaveLength(1);
		expect(api0OverviewMatches[0]?.category).toBe('recent');
		expect(api0LogsMatches).toHaveLength(1);
		expect(api0LogsMatches[0]?.id).toBe('current-pod:prod:api-0:logs');
		expect(api0YamlMatches).toHaveLength(1);
		expect(api0YamlMatches[0]?.id).toBe('current-pod:prod:api-0:yaml');
		expect(api0BottomLogsMatches).toHaveLength(1);
		expect(api0BottomLogsMatches[0]?.id).toBe('current-pod:prod:api-0:bottom-logs');
		expect(workerMatches).toHaveLength(1);

		const searchMatches = matchPaletteEntries([...currentActions, ...recent, ...loaded], 'api-0', 20);
		expect(new Set(searchMatches.map((e) => e.id)).size).toBe(searchMatches.length);
		expect(searchMatches[0]?.title).toBe('api-0');
		expect(searchMatches[0]?.category).toBe('recent');
	});

	it('resolves hrefs without leaking namespace across clusters, cluster-scoped resources, or recent items', () => {
		expect(
			resolvePaletteHref(
				{ id: 's1', category: 'section', title: 'Deployments', subtitle: '', href: '/c/c1/resources/deployments', keywords: '' },
				'c1',
				'payments'
			)
		).toBe('/c/c1/resources/deployments?ns=payments');

		expect(
			resolvePaletteHref(
				{ id: 's2', category: 'section', title: 'Nodes', subtitle: '', href: '/c/c1/resources/nodes', keywords: '', preserveNamespace: false },
				'c1',
				'payments'
			)
		).toBe('/c/c1/resources/nodes');

		expect(
			resolvePaletteHref(
				{ id: 'c2', category: 'cluster', title: 'Staging', subtitle: '', href: '/c/c2/resources/pods', keywords: '' },
				'c1',
				'payments'
			)
		).toBe('/c/c2/resources/pods');

		expect(
			resolvePaletteHref(
				{ id: 'r1', category: 'recent', title: 'web-1', subtitle: '', href: '/c/c1/resources/pods/staging/web-1', keywords: '', preserveNamespace: false },
				'c1',
				'payments'
			)
		).toBe('/c/c1/resources/pods/staging/web-1');

		expect(
			resolvePaletteHref(
				{ id: 'g1', category: 'section', title: 'Settings', subtitle: '', href: '/settings', keywords: '' },
				'c1',
				'payments'
			)
		).toBe('/settings');

		expect(
			resolvePaletteHref(
				{ id: 'bad', category: 'section', title: 'Bad', subtitle: '', href: 'https://evil.example/x', keywords: '' },
				'c1',
				'payments'
			)
		).toBeNull();

		expect(
			resolvePaletteHref(
				{ id: 'proto-rel', category: 'section', title: 'Bad', subtitle: '', href: '//evil.example/c/c1/resources/pods', keywords: '' },
				'c1',
				'payments'
			)
		).toBeNull();

		expect(
			resolvePaletteHref(
				{ id: 'rel', category: 'section', title: 'Bad', subtitle: '', href: 'c/c1/resources/pods', keywords: '' },
				'c1',
				'payments'
			)
		).toBeNull();
	});

	it('ranks exact, prefix, and multi-token matches and respects limit', () => {
		const entries = [
			...buildResourceEntries(
				'c1',
				'pods',
				[makePod('my-api', 'prod', '1'), makePod('api', 'prod', '2'), makePod('api-worker', 'staging', '3')],
				undefined,
				'en'
			)
		];
		const apiMatches = matchPaletteEntries(entries, 'api', 3);
		expect(apiMatches).toHaveLength(3);
		expect(apiMatches[0]?.title).toBe('api');
		expect(apiMatches[1]?.title).toBe('api-worker');

		const scopedMatches = matchPaletteEntries(entries, 'staging logs', 10);
		expect(scopedMatches.map((e) => e.title)).toEqual(['api-worker — Logs']);
	});

	it('handles encoded cluster IDs in resolvePaletteHref and buildRecentEntries', () => {
		const cId = 'gke:proj/east';
		const cSeg = encodeURIComponent(cId);
		const recent = buildRecentEntries(
			cId,
			[
				makeRecent({
					id: 'resource:pods:prod:web',
					clusterId: cId,
					label: 'web',
					sublabel: 'prod',
					resourceKind: 'pods',
					href: `/c/${cSeg}/resources/pods/prod/web`,
					updatedAt: 100
				})
			],
			'en'
		);
		expect(recent).toHaveLength(1);
		expect(recent[0]?.dedupeKey).toBe(`resource:${cId}:pods:prod:web`);
		expect(
			resolvePaletteHref(
				{ id: 's', category: 'section', title: 'Pods', subtitle: '', href: `/c/${cSeg}/resources/pods`, keywords: '' },
				cId,
				'prod'
			)
		).toBe(`/c/${cSeg}/resources/pods?ns=prod`);
	});
});
