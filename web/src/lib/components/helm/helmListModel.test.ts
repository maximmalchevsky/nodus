import { describe, expect, it } from 'vitest';
import { ApiClientError } from '$lib/api/client';
import type { HelmRelease } from '$lib/api/helm';
import {
	assignHelmRowKeys,
	buildHelmDetailHref,
	buildHelmStatusBuckets,
	classifyHelmError,
	defaultHelmSortDirection,
	filterAndSortHelmReleases,
	formatHelmChart,
	formatHelmRelativeAge,
	getHelmStatusBucketId,
	getHelmStatusTone,
	normalizeHelmListResponse,
	normalizeNamespaceParam,
	sanitizeNamespaceList
} from './helmListModel';

function makeRelease(overrides: Partial<HelmRelease> = {}): HelmRelease {
	return {
		namespace: 'default',
		name: 'web',
		revision: 1,
		uid: 'uid-1',
		resourceVersion: '10',
		chart: 'web-app',
		chartVersion: '1.2.3',
		appVersion: '2.0.0',
		status: 'deployed',
		updated: '2026-12-19T19:00:00Z',
		...overrides
	};
}

describe('helmListModel', () => {
	it('normalizes namespace query param and preserves ?ns= on detail links', () => {
		expect(normalizeNamespaceParam(null)).toBe('*');
		expect(normalizeNamespaceParam('')).toBe('*');
		expect(normalizeNamespaceParam('   ')).toBe('*');
		expect(normalizeNamespaceParam('prod')).toBe('prod');

		expect(buildHelmDetailHref('/c/a/helm/default/web', '*')).toBe('/c/a/helm/default/web');
		expect(buildHelmDetailHref('/c/a/helm/default/web', null)).toBe('/c/a/helm/default/web');
		expect(buildHelmDetailHref('/c/a/helm/default/web', '   ')).toBe('/c/a/helm/default/web');
		expect(buildHelmDetailHref('/c/a/helm/default/web', 'team-a')).toBe(
			'/c/a/helm/default/web?ns=team-a'
		);
		expect(buildHelmDetailHref('/c/a/helm/default/web', 'team a&b')).toBe(
			'/c/a/helm/default/web?ns=team%20a%26b'
		);
		expect(buildHelmDetailHref('/c/a/helm/default/web?view=compact', 'prod')).toBe(
			'/c/a/helm/default/web?view=compact&ns=prod'
		);
	});

	it('classifies Helm statuses into tones and deterministic buckets', () => {
		expect(getHelmStatusBucketId('deployed')).toBe('deployed');
		expect(getHelmStatusBucketId('FAILED')).toBe('failed');
		expect(getHelmStatusBucketId('pending-install')).toBe('pending');
		expect(getHelmStatusBucketId('pending-upgrade')).toBe('pending');
		expect(getHelmStatusBucketId('pending-rollback')).toBe('pending');
		expect(getHelmStatusBucketId('uninstalling')).toBe('pending');
		expect(getHelmStatusBucketId('superseded')).toBe('other');
		expect(getHelmStatusBucketId('')).toBe('other');

		expect(getHelmStatusTone('deployed')).toBe('running');
		expect(getHelmStatusTone('failed')).toBe('error');
		expect(getHelmStatusTone('pending-upgrade')).toBe('warn');
		expect(getHelmStatusTone('unknown')).toBe('muted');

		const buckets = buildHelmStatusBuckets(
			[
				makeRelease({ uid: '1', status: 'deployed' }),
				makeRelease({ uid: '2', status: 'pending-upgrade' }),
				makeRelease({ uid: '3', status: 'failed' })
			],
			'en',
			'other'
		);
		expect(buckets.map((b) => [b.id, b.count])).toEqual([
			['deployed', 1],
			['failed', 1],
			['pending', 1],
			['other', 0]
		]);
	});

	it('filters by query and status and sorts accurately including invalid timestamps', () => {
		const items: HelmRelease[] = [
			makeRelease({
				uid: 'a',
				name: 'api-10',
				namespace: 'prod',
				chart: 'api',
				chartVersion: '1.10.0',
				appVersion: '4.5.1',
				status: 'deployed',
				revision: 2,
				updated: '2026-12-19T18:00:00Z'
			}),
			makeRelease({
				uid: 'b',
				name: 'api-2',
				namespace: 'alpha',
				chart: 'api',
				chartVersion: '1.2.0',
				appVersion: '4.0.0',
				status: 'failed',
				revision: 12,
				updated: '2026-12-19T19:30:00Z'
			}),
			makeRelease({
				uid: 'c',
				name: 'worker',
				namespace: 'beta',
				chart: 'jobs',
				chartVersion: '0.9.0',
				appVersion: '1.0.0',
				status: 'pending-rollback',
				revision: 5,
				updated: 'not-a-date'
			})
		];

		expect(defaultHelmSortDirection('name')).toBe('asc');
		expect(defaultHelmSortDirection('revision')).toBe('desc');
		expect(defaultHelmSortDirection('updated')).toBe('desc');

		// Search matches chart-version, appVersion, status, revision
		expect(
			filterAndSortHelmReleases(items, {
				searchQuery: 'api-1.10.0',
				statusFilter: '',
				sortColumn: 'name',
				sortDirection: 'asc'
			}).map((r) => r.name)
		).toEqual(['api-10']);
		expect(
			filterAndSortHelmReleases(items, {
				searchQuery: '4.5.1',
				statusFilter: '',
				sortColumn: 'name',
				sortDirection: 'asc'
			}).map((r) => r.name)
		).toEqual(['api-10']);
		expect(
			filterAndSortHelmReleases(items, {
				searchQuery: 'rollback',
				statusFilter: 'pending',
				sortColumn: 'name',
				sortDirection: 'asc'
			}).map((r) => r.name)
		).toEqual(['worker']);

		// Numeric revision sorting
		expect(
			filterAndSortHelmReleases(items, {
				searchQuery: '',
				statusFilter: '',
				sortColumn: 'revision',
				sortDirection: 'desc'
			}).map((r) => r.revision)
		).toEqual([12, 5, 2]);

		// Natural chart sorting
		expect(
			filterAndSortHelmReleases(items, {
				searchQuery: '',
				statusFilter: '',
				sortColumn: 'chart',
				sortDirection: 'asc'
			}).map((r) => r.name)
		).toEqual(['api-2', 'api-10', 'worker']);

		// Invalid timestamps stay last in both directions
		expect(
			filterAndSortHelmReleases(items, {
				searchQuery: '',
				statusFilter: '',
				sortColumn: 'updated',
				sortDirection: 'desc'
			}).map((r) => r.name)
		).toEqual(['api-2', 'api-10', 'worker']);
		expect(
			filterAndSortHelmReleases(items, {
				searchQuery: '',
				statusFilter: '',
				sortColumn: 'updated',
				sortDirection: 'asc'
			}).map((r) => r.name)
		).toEqual(['api-10', 'api-2', 'worker']);
	});

	it('generates unique row keys even with missing or duplicate uids', () => {
		const rows = assignHelmRowKeys([
			makeRelease({ uid: '', namespace: 'ns', name: 'rel', revision: 1 }),
			makeRelease({ uid: '', namespace: 'ns', name: 'rel', revision: 1 }),
			makeRelease({ uid: 'same', namespace: 'ns', name: 'a', revision: 2 }),
			makeRelease({ uid: 'same', namespace: 'ns', name: 'b', revision: 3 })
		]);
		expect(new Set(rows.map((r) => r.key)).size).toBe(4);
	});

	it('formats charts and relative ages deterministically', () => {
		expect(formatHelmChart({ chart: 'nginx', chartVersion: '1.2.3' })).toBe('nginx-1.2.3');
		expect(formatHelmChart({ chart: 'nginx', chartVersion: '' })).toBe('nginx');
		expect(formatHelmChart({ chart: '', chartVersion: '1.2.3' })).toBe('1.2.3');
		expect(formatHelmChart({ chart: '', chartVersion: '' })).toBe('—');

		const now = Date.parse('2026-12-19T20:00:00Z');
		expect(formatHelmRelativeAge('2026-12-19T19:59:30Z', now)).toBe('30s');
		expect(formatHelmRelativeAge('2026-12-19T19:55:00Z', now)).toBe('5m');
		expect(formatHelmRelativeAge('2026-12-19T17:00:00Z', now)).toBe('3h');
		expect(formatHelmRelativeAge('2026-12-17T20:00:00Z', now)).toBe('2d');
		expect(formatHelmRelativeAge('2024-12-19T20:00:00Z', now)).toBe('2y');
		expect(formatHelmRelativeAge('invalid', now)).toBe('—');
		expect(formatHelmRelativeAge(undefined, now)).toBe('—');
	});

	it('classifies API errors and normalizes responses and namespaces', () => {
		expect(classifyHelmError(new ApiClientError(403, 'FORBIDDEN', 'secrets forbidden'))).toEqual({
			kind: 'forbidden',
			detail: 'secrets forbidden'
		});
		expect(classifyHelmError(new ApiClientError(401, 'UNAUTHORIZED', 'no auth')).kind).toBe(
			'unauthorized'
		);
		expect(classifyHelmError(new ApiClientError(502, 'TLS_ERROR', 'bad cert')).kind).toBe('tls');
		expect(classifyHelmError(new ApiClientError(503, 'UNREACHABLE', 'down')).kind).toBe('offline');
		expect(classifyHelmError(new ApiClientError(422, 'LIMIT_EXCEEDED', 'too many')).kind).toBe(
			'limit'
		);
		expect(classifyHelmError(new Error('boom'))).toEqual({ kind: 'error', detail: 'boom' });

		expect(normalizeHelmListResponse({ items: [], skipped: 2.9 })).toEqual({
			items: [],
			skipped: 2
		});
		expect(normalizeHelmListResponse({ items: undefined, skipped: -5 })).toEqual({
			items: [],
			skipped: 0
		});
		expect(
			sanitizeNamespaceList([
				{ metadata: { name: 'prod' } },
				{ metadata: { name: 'default' } },
				{ metadata: { name: 'prod' } },
				{ metadata: { name: '  ' } },
				{}
			])
		).toEqual(['default', 'prod']);
	});
});
