import { describe, expect, it } from 'vitest';
import {
	buildRestartMap,
	degradedHealthSources,
	filterHealthIssues,
	hasAnyReadableHealthSource,
	healthReasonDescription,
	issueHref,
	restartHref,
	restartPodKey,
	sanitizeDisplayReason
} from './healthModel';
import type { HealthIssue, HealthSnapshot } from '../../api/clusterHealth';

const sampleIssues: HealthIssue[] = [
	{
		resource: 'persistentvolumeclaims',
		namespace: 'db',
		name: 'data-0',
		uid: 'pvc-1',
		reason: 'PendingStuck',
		severity: 'warning'
	},
	{
		resource: 'pods',
		namespace: 'apps',
		name: 'api-0',
		uid: 'pod-1',
		reason: 'CrashLoopBackOff',
		severity: 'critical'
	},
	{
		resource: 'nodes',
		namespace: '',
		name: 'worker-1',
		uid: 'node-1',
		reason: 'NotReady',
		severity: 'critical'
	},
	{
		resource: 'deployments',
		namespace: 'apps',
		name: 'web',
		uid: 'dep-1',
		reason: 'ProgressDeadlineExceeded',
		severity: 'critical'
	}
];

describe('healthModel', () => {
	it('prioritizes critical before warning and orders by resource kind', () => {
		const out = filterHealthIssues(sampleIssues, '', 'all', 'all');
		expect(out.map((i) => `${i.severity}:${i.resource}:${i.name}`)).toEqual([
			'critical:nodes:worker-1',
			'critical:deployments:web',
			'critical:pods:api-0',
			'warning:persistentvolumeclaims:data-0'
		]);
	});

	it('filters by query tokens, severity, and resource', () => {
		expect(filterHealthIssues(sampleIssues, 'apps crash', 'critical', 'pods').map((i) => i.name)).toEqual([
			'api-0'
		]);
		expect(filterHealthIssues(sampleIssues, 'cluster', 'all', 'all').map((i) => i.name)).toEqual([
			'worker-1'
		]);
		expect(filterHealthIssues(sampleIssues, '', 'warning', 'pods')).toEqual([]);
	});

	it('builds exact diagnostic links with proper encoding', () => {
		expect(
			issueHref('prod/1', {
				resource: 'nodes',
				namespace: '',
				name: 'worker-1',
				uid: 'n1',
				reason: 'NotReady',
				severity: 'critical'
			})
		).toBe('/c/prod%2F1/resources/nodes/_cluster/worker-1');

		expect(
			issueHref('prod/1', {
				resource: 'pods',
				namespace: 'team-a',
				name: 'api-0',
				uid: 'p1',
				reason: 'CrashLoopBackOff',
				severity: 'critical'
			})
		).toBe('/c/prod%2F1/resources/pods/team-a/api-0');

		expect(restartHref('prod/1', { namespace: 'team-a', name: 'api-0' })).toBe(
			'/c/prod%2F1/resources/pods/team-a/api-0'
		);
	});

	it('detects degraded sources and readable coverage honestly', () => {
		const partial: HealthSnapshot['sources'] = {
			nodes: 'ok',
			pods: 'forbidden',
			deployments: 'limit',
			statefulsets: 'ok',
			jobs: 'unavailable',
			persistentvolumeclaims: 'ok'
		};
		expect(degradedHealthSources(partial)).toEqual([
			{ key: 'pods', status: 'forbidden' },
			{ key: 'deployments', status: 'limit' },
			{ key: 'jobs', status: 'unavailable' }
		]);
		expect(hasAnyReadableHealthSource(partial)).toBe(true);
		expect(
			hasAnyReadableHealthSource({
				nodes: 'forbidden',
				pods: 'unavailable',
				deployments: 'limit',
				statefulsets: 'forbidden',
				jobs: 'unavailable',
				persistentvolumeclaims: 'forbidden'
			})
		).toBe(false);
	});

	it('sanitizes unexpected reason strings and maps restarts by ns/name/uid', () => {
		expect(sanitizeDisplayReason('CrashLoopBackOff')).toBe('CrashLoopBackOff');
		expect(sanitizeDisplayReason('token=secret http://evil')).toBe('UnknownReason');
		expect(healthReasonDescription('ProgressDeadlineExceeded', 'en')).toBe('Rollout stalled');
		expect(healthReasonDescription('ProgressDeadlineExceeded', 'ru')).toBe('Выкатка остановлена');
		expect(healthReasonDescription('RolloutNotProgressing', 'en')).toBe('Rollout not progressing');
		expect(healthReasonDescription('RolloutNotProgressing', 'ru')).toBe('Выкатка не продвигается');
		expect(healthReasonDescription('SomeFutureCode', 'en')).toBe('Issue detected');

		const map = buildRestartMap([{ namespace: 'apps', name: 'api-0', uid: 'u1', count: 5 }]);
		expect(map.get(restartPodKey({ namespace: 'apps', name: 'api-0', uid: 'u1' }))).toBe(5);
		expect(map.get(restartPodKey({ namespace: 'apps', name: 'api-0', uid: 'u2' }))).toBeUndefined();
	});
});
