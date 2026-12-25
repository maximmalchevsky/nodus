import { describe, expect, it } from 'vitest';
import { ApiClientError } from '$lib/api/client';
import type { GitOpsItem } from '$lib/api/gitops';
import {
	assignGitOpsRowKeys,
	buildGitOpsInspectorHref,
	classifyGitOpsError,
	classifyGitOpsReadFailure,
	countGitOpsFilters,
	describeGitOpsIssueCode,
	filterGitOpsItems,
	filterGitOpsRows,
	formatRelativeAge,
	getStatusTone,
	groupGitOpsIssues,
	matchesAttention,
	normalizeGitOpsResult,
	normalizeNamespaceParam,
	sanitizeNamespaceList,
	shortenRevision
} from './gitOpsList';

function makeItem(overrides: Partial<GitOpsItem> = {}): GitOpsItem {
	return {
		group: 'argoproj.io',
		version: 'v1alpha1',
		resource: 'applications',
		kind: 'Application',
		provider: 'Argo CD',
		namespace: 'argocd',
		name: 'payments',
		uid: 'uid-1',
		resourceVersion: '10',
		sync: 'Synced',
		health: 'Healthy',
		ready: '',
		revision: 'abcdef0123456789abcdef0123456789abcdef01',
		source: 'https://github.com/org/repo.git',
		path: 'envs/prod',
		destination: 'https://kubernetes.default.svc/prod',
		project: 'default',
		updated: '2026-12-19T19:00:00Z',
		suspended: false,
		stale: false,
		conditions: [],
		actions: ['refresh', 'sync'],
		...overrides
	};
}

describe('gitOpsList helpers', () => {
	it('normalizes namespace params and preserves ?ns= on generic inspector hrefs', () => {
		expect(normalizeNamespaceParam(null)).toBe('*');
		expect(normalizeNamespaceParam('   ')).toBe('*');
		expect(normalizeNamespaceParam('flux-system')).toBe('flux-system');

		const item = makeItem({ namespace: 'team a', name: 'web/api' });
		expect(buildGitOpsInspectorHref('c1', item, '*')).toBe(
			'/c/c1/api/argoproj.io/v1alpha1/applications/team%20a/web%2Fapi'
		);
		expect(buildGitOpsInspectorHref('c1', item, 'prod')).toBe(
			'/c/c1/api/argoproj.io/v1alpha1/applications/team%20a/web%2Fapi?ns=prod'
		);
		expect(buildGitOpsInspectorHref('c1', item, 'team a&b')).toBe(
			'/c/c1/api/argoproj.io/v1alpha1/applications/team%20a/web%2Fapi?ns=team%20a%26b'
		);
		expect(buildGitOpsInspectorHref('c1', makeItem({ namespace: '', name: 'root' }), '*')).toBe(
			'/c/c1/api/argoproj.io/v1alpha1/applications/_cluster/root'
		);
	});

	it('shortens SHA revisions while preserving refs and tags', () => {
		expect(shortenRevision('')).toBe('—');
		expect(shortenRevision('abcdef0123456789abcdef0123456789abcdef01')).toBe('abcdef01');
		expect(shortenRevision('main@sha1:abcdef0123456789abcdef0123456789abcdef01')).toBe(
			'main@sha1:abcdef01'
		);
		expect(shortenRevision('sha256:0123456789abcdef0123456789abcdef')).toBe('sha256:01234567');
		expect(shortenRevision('refs/heads/main/0123456789abcdef0123456789abcdef')).toBe(
			'refs/heads/main/01234567'
		);
		expect(shortenRevision('v1.4.2')).toBe('v1.4.2');
		expect(shortenRevision('abc1234')).toBe('abc1234');
	});

	it('evaluates attention filters, counts, search, and deterministic sorting', () => {
		const degraded = makeItem({ uid: '1', name: 'b-deg', health: 'Degraded' });
		const outOfSync = makeItem({ uid: '2', name: 'a-oos', sync: 'OutOfSync' });
		const notReady = makeItem({
			uid: '3',
			provider: 'Flux',
			group: 'kustomize.toolkit.fluxcd.io',
			version: 'v1',
			resource: 'kustomizations',
			kind: 'Kustomization',
			namespace: 'flux-system',
			name: 'core',
			sync: '',
			health: '',
			ready: 'False',
			conditions: [{ type: 'Ready', status: 'False', reason: 'BuildFailed', updated: '' }]
		});
		const unknownReady = makeItem({
			uid: '4',
			provider: 'Flux',
			group: 'helm.toolkit.fluxcd.io',
			version: 'v2',
			resource: 'helmreleases',
			kind: 'HelmRelease',
			namespace: 'flux-system',
			name: 'ingress',
			sync: '',
			health: '',
			ready: 'Unknown'
		});
		const suspended = makeItem({ uid: '5', name: 'c-susp', suspended: true });
		const stale = makeItem({ uid: '6', name: 'd-stale', stale: true });
		const healthy = makeItem({ uid: '7', name: 'e-ok' });

		const all = [degraded, outOfSync, notReady, unknownReady, suspended, stale, healthy];

		expect(matchesAttention(healthy, 'attention')).toBe(false);
		expect(matchesAttention(unknownReady, 'notReady')).toBe(true);
		expect(countGitOpsFilters(all)).toEqual({
			argo: 5,
			flux: 2,
			attention: 6,
			degraded: 1,
			outOfSync: 1,
			notReady: 2,
			suspended: 1,
			stale: 1
		});

		expect(
			filterGitOpsItems(all, {
				searchQuery: 'buildfailed',
				providerFilter: 'Flux',
				attentionFilter: 'notReady'
			}).map((i) => i.name)
		).toEqual(['core']);

		expect(
			filterGitOpsItems(all, {
				searchQuery: '',
				providerFilter: 'Argo CD',
				attentionFilter: 'degraded'
			}).map((i) => i.name)
		).toEqual(['b-deg']);

		expect(
			filterGitOpsItems(all, {
				searchQuery: 'stale',
				providerFilter: '',
				attentionFilter: 'stale'
			}).map((i) => i.name)
		).toEqual(['d-stale']);
	});

	it('maps status tones, unique row keys, issues, results, namespaces, ages, and errors', () => {
		expect(getStatusTone('Healthy')).toBe('running');
		expect(getStatusTone('Synced')).toBe('running');
		expect(getStatusTone('True')).toBe('running');
		expect(getStatusTone('Degraded')).toBe('error');
		expect(getStatusTone('False')).toBe('error');
		expect(getStatusTone('OutOfSync')).toBe('warn');
		expect(getStatusTone('Unknown')).toBe('warn');
		expect(getStatusTone('Progressing')).toBe('warn');
		expect(getStatusTone('')).toBe('muted');

		const rows = assignGitOpsRowKeys([
			makeItem({ uid: '', namespace: 'ns', name: 'dup' }),
			makeItem({ uid: '', namespace: 'ns', name: 'dup' }),
			makeItem({ uid: 'x', name: 'unique-alpha' }),
			makeItem({ uid: 'x', name: 'unique-beta' })
		]);
		expect(new Set(rows.map((r) => r.key)).size).toBe(4);
		expect(
			filterGitOpsRows(rows, {
				searchQuery: 'unique-beta',
				providerFilter: '',
				attentionFilter: ''
			}).map((r) => r.key)
		).toEqual(['x#1']);

		expect(
			normalizeGitOpsResult({
				items: [],
				installed: [' Application ', 'Application', ''],
				issues: [{ kind: 'Kustomization', code: 'FORBIDDEN' }]
			})
		).toEqual({
			items: [],
			installed: ['Application'],
			issues: [{ kind: 'Kustomization', code: 'FORBIDDEN' }]
		});

		expect(describeGitOpsIssueCode('FORBIDDEN', 'en')).toContain('RBAC');
		expect(describeGitOpsIssueCode('DISCOVERY_FAILED', 'en')).toContain('discovery');
		expect(describeGitOpsIssueCode('UNAVAILABLE', 'en')).toContain('unavailable');
		expect(describeGitOpsIssueCode('CUSTOM_ERR', 'ru')).toBe('CUSTOM_ERR');

		expect(
			sanitizeNamespaceList([
				{ metadata: { name: 'prod' } },
				{ metadata: { name: 'default' } },
				{ metadata: { name: 'prod' } },
				{ metadata: { name: '  ' } }
			])
		).toEqual(['default', 'prod']);

		const now = Date.parse('2026-12-19T20:00:00Z');
		expect(formatRelativeAge('2026-12-19T19:55:00Z', now)).toBe('5m');
		expect(formatRelativeAge('invalid', now)).toBe('—');

		expect(classifyGitOpsError(new ApiClientError(403, 'FORBIDDEN', 'denied'))).toEqual({
			kind: 'forbidden',
			detail: 'denied'
		});
		expect(classifyGitOpsError(new ApiClientError(401, 'UNAUTHORIZED', 'no')).kind).toBe(
			'unauthorized'
		);
		expect(classifyGitOpsError(new ApiClientError(502, 'TLS_ERROR', 'cert')).kind).toBe('tls');
		expect(classifyGitOpsError(new ApiClientError(503, 'UNREACHABLE', 'down')).kind).toBe(
			'offline'
		);
	});

	it('groups repeated issue codes and classifies total vs partial read failures', () => {
		expect(
			groupGitOpsIssues([
				{ kind: 'Application', code: 'FORBIDDEN' },
				{ kind: 'Kustomization', code: 'forbidden' },
				{ kind: 'HelmRelease', code: 'UNAVAILABLE' },
				{ kind: 'Application', code: 'FORBIDDEN' },
				{ kind: 'GitRepository', code: 'FORBIDDEN' },
				{ kind: '  ', code: '  ' }
			])
		).toEqual([
			{ code: 'FORBIDDEN', kinds: ['Application', 'Kustomization', 'GitRepository'] },
			{ code: 'UNAVAILABLE', kinds: ['HelmRelease'] },
			{ code: 'UNKNOWN', kinds: ['GitOps'] }
		]);

		expect(classifyGitOpsReadFailure(0, [], [])).toBe('none');
		expect(classifyGitOpsReadFailure(0, ['Application'], [])).toBe('none');
		expect(classifyGitOpsReadFailure(0, [], [{ kind: 'GitOps', code: 'DISCOVERY_FAILED' }])).toBe(
			'total'
		);
		expect(
			classifyGitOpsReadFailure(
				0,
				['Application', 'Kustomization', 'HelmRelease', 'GitRepository'],
				[
					{ kind: 'Application', code: 'FORBIDDEN' },
					{ kind: 'kustomization', code: 'FORBIDDEN' },
					{ kind: 'HelmRelease', code: 'FORBIDDEN' },
					{ kind: 'GitRepository', code: 'FORBIDDEN' }
				]
			)
		).toBe('total');
		expect(
			classifyGitOpsReadFailure(
				0,
				['Application', 'Kustomization'],
				[{ kind: 'Application', code: 'FORBIDDEN' }]
			)
		).toBe('partial');
		expect(
			classifyGitOpsReadFailure(
				0,
				['Application'],
				[{ kind: 'GitOps', code: 'DISCOVERY_FAILED' }]
			)
		).toBe('partial');
		expect(
			classifyGitOpsReadFailure(
				1,
				['Application'],
				[{ kind: 'Application', code: 'UNAVAILABLE' }]
			)
		).toBe('partial');
	});
});
