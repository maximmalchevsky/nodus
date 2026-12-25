import { afterEach, describe, expect, it, vi } from 'vitest';
import { invalidateSession, setStoredCsrfToken } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';
import {
	buildRollbackIntent,
	buildRunJobIntent,
	commitWorkloadAction,
	extractWorkloadIdentity,
	isValidRevision,
	previewWorkloadAction,
	suggestManualJobName,
	validateManualJobName,
	type WorkloadRollbackIntent,
	type WorkloadRunJobIntent
} from '../lib/api/workloadActions';

const json = (value: unknown, status = 200) =>
	new Response(JSON.stringify(value), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});

const cronJob: RawResource = {
	apiVersion: 'batch/v1',
	kind: 'CronJob',
	metadata: {
		namespace: 'apps',
		name: 'backup-nightly',
		uid: 'cron-uid-01',
		resourceVersion: '1401'
	},
	spec: { schedule: '0 2 * * *' }
};

const deployment: RawResource = {
	apiVersion: 'apps/v1',
	kind: 'Deployment',
	metadata: {
		namespace: 'apps',
		name: 'web-frontend',
		uid: 'deploy-uid-01',
		resourceVersion: '901'
	},
	spec: { replicas: 3 }
};

afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
});

describe('workloadActions helpers', () => {
	it('validates manual job names strictly as DNS-1123 labels starting with manual- up to 63 chars', () => {
		expect(validateManualJobName('manual-a')).toBe(true);
		expect(validateManualJobName('manual-backup-nightly-123')).toBe(true);
		expect(validateManualJobName('manual-' + 'a'.repeat(56))).toBe(true); // 63 chars
		expect(validateManualJobName('manual-' + 'a'.repeat(57))).toBe(false); // 64 chars
		expect(validateManualJobName('manual-')).toBe(false);
		expect(validateManualJobName('manual-abc-')).toBe(false);
		expect(validateManualJobName('manual-ABC')).toBe(false);
		expect(validateManualJobName('manual-a_b')).toBe(false);
		expect(validateManualJobName('manual-a b')).toBe(false);
		expect(validateManualJobName('backup-manual-1')).toBe(false);
		expect(validateManualJobName('manual-a ')).toBe(false);
		expect(validateManualJobName('')).toBe(false);
	});

	it('suggests valid unique DNS-1123 manual-<short>-<suffix> job names even for long or dirty inputs', () => {
		const basic = suggestManualJobName('backup-nightly', 'abcd1234');
		expect(basic).toBe('manual-backup-nightly-abcd1234');
		expect(validateManualJobName(basic)).toBe(true);

		const dirty = suggestManualJobName('UPPER.Name_With__Chars---', 'z9');
		expect(dirty).toBe('manual-upper-name-with-chars-z9');
		expect(validateManualJobName(dirty)).toBe(true);

		const long = suggestManualJobName('a'.repeat(90), 'x1y2z3w4');
		expect(long.length).toBeLessThanOrEqual(63);
		expect(validateManualJobName(long)).toBe(true);
		expect(long.endsWith('-x1y2z3w4')).toBe(true);

		const hyphenEdge = suggestManualJobName('a'.repeat(47) + '-bbb', '12345678');
		expect(hyphenEdge.length).toBeLessThanOrEqual(63);
		expect(validateManualJobName(hyphenEdge)).toBe(true);

		const fallback = suggestManualJobName('---___', '99aa');
		expect(fallback).toBe('manual-job-99aa');
		expect(validateManualJobName(fallback)).toBe(true);

		const generatedA = suggestManualJobName('backup-nightly');
		const generatedB = suggestManualJobName('backup-nightly');
		expect(validateManualJobName(generatedA)).toBe(true);
		expect(validateManualJobName(generatedB)).toBe(true);
		expect(generatedA).not.toBe(generatedB);
	});

	it('validates revisions as canonical positive decimal int64 only and extracts exact workload identities', () => {
		expect(isValidRevision('1')).toBe(true);
		expect(isValidRevision('42')).toBe(true);
		expect(isValidRevision('9223372036854775807')).toBe(true); // max int64
		expect(isValidRevision('9223372036854775808')).toBe(false); // int64 overflow
		expect(isValidRevision('100000000000000000000')).toBe(false); // oversized > 19 digits
		expect(isValidRevision('9'.repeat(1000))).toBe(false);
		expect(isValidRevision('0')).toBe(false);
		expect(isValidRevision('01')).toBe(false); // leading zero
		expect(isValidRevision('00')).toBe(false);
		expect(isValidRevision(' 1')).toBe(false); // leading whitespace
		expect(isValidRevision('1 ')).toBe(false); // trailing whitespace
		expect(isValidRevision('\t1\n')).toBe(false);
		expect(isValidRevision('+1')).toBe(false);
		expect(isValidRevision('1.0')).toBe(false);
		expect(isValidRevision('-1')).toBe(false);
		expect(isValidRevision('1a')).toBe(false);
		expect(isValidRevision('')).toBe(false);
		expect(isValidRevision(undefined)).toBe(false);

		expect(
			buildRollbackIntent(deployment, { name: 'rs-1', uid: 'u1', resourceVersion: '10', revision: '01' })
		).toBeNull();
		expect(
			buildRollbackIntent(deployment, { name: 'rs-1', uid: 'u1', resourceVersion: '10', revision: ' 1' })
		).toBeNull();
		expect(
			buildRollbackIntent(deployment, { name: 'rs-1', uid: 'u1', resourceVersion: '10', revision: '9223372036854775808' })
		).toBeNull();

		expect(extractWorkloadIdentity(cronJob)).toEqual({
			namespace: 'apps',
			name: 'backup-nightly',
			uid: 'cron-uid-01',
			resourceVersion: '1401'
		});
		expect(
			extractWorkloadIdentity({
				...cronJob,
				metadata: { ...cronJob.metadata, deletionTimestamp: '2026-12-20T00:00:00Z' }
			})
		).toBeNull();
		expect(
			extractWorkloadIdentity({
				...cronJob,
				metadata: { ...cronJob.metadata, resourceVersion: '' }
			})
		).toBeNull();
		expect(
			extractWorkloadIdentity({
				...cronJob,
				metadata: { ...cronJob.metadata, namespace: '*' }
			})
		).toBeNull();
	});

	it('builds exact wire intents without extraneous fields and enforces guards', () => {
		const runIntent = buildRunJobIntent(cronJob, 'manual-backup-nightly-01');
		expect(runIntent).toEqual({
			action: 'runJob',
			namespace: 'apps',
			name: 'backup-nightly',
			uid: 'cron-uid-01',
			resourceVersion: '1401',
			jobName: 'manual-backup-nightly-01'
		});
		expect('replicaSet' in runIntent!).toBe(false);
		expect(buildRunJobIntent(cronJob, 'bad-name')).toBeNull();

		const rollbackIntent = buildRollbackIntent(deployment, {
			name: 'web-frontend-7f98d',
			uid: 'rs-uid-01',
			resourceVersion: '1001',
			revision: '1'
		});
		expect(rollbackIntent).toEqual({
			action: 'rollback',
			namespace: 'apps',
			name: 'web-frontend',
			uid: 'deploy-uid-01',
			resourceVersion: '901',
			replicaSet: {
				name: 'web-frontend-7f98d',
				uid: 'rs-uid-01',
				resourceVersion: '1001',
				revision: '1'
			}
		});
		expect('jobName' in rollbackIntent!).toBe(false);

		expect(
			buildRollbackIntent(
				{ ...deployment, spec: { paused: true } },
				{ name: 'rs-1', uid: 'u1', resourceVersion: '10', revision: '1' }
			)
		).toBeNull();
		expect(
			buildRollbackIntent(deployment, { name: 'rs-1', uid: '', resourceVersion: '10', revision: '1' })
		).toBeNull();
		expect(
			buildRollbackIntent(deployment, { name: 'rs-1', uid: 'u1', resourceVersion: '', revision: '1' })
		).toBeNull();
		expect(
			buildRollbackIntent(deployment, { name: 'rs-1', uid: 'u1', resourceVersion: '10', revision: '0' })
		).toBeNull();
	});
});

describe('workloadActions network contract', () => {
	const runIntent: WorkloadRunJobIntent = {
		action: 'runJob',
		namespace: 'apps',
		name: 'backup-nightly',
		uid: 'cron-uid-01',
		resourceVersion: '1401',
		jobName: 'manual-backup-nightly-a1b2'
	};

	const rollbackIntent: WorkloadRollbackIntent = {
		action: 'rollback',
		namespace: 'apps',
		name: 'web-frontend',
		uid: 'deploy-uid-01',
		resourceVersion: '901',
		replicaSet: {
			name: 'web-frontend-7f98d',
			uid: 'rs-uid-01',
			resourceVersion: '1001',
			revision: '1'
		}
	};

	it('posts preview to /resource-actions/workload/preview and retries once only when CSRF token changes', async () => {
		setStoredCsrfToken('old-token');
		const fetchSpy = vi
			.fn()
			.mockResolvedValueOnce(json({ error: { code: 'FORBIDDEN', message: 'stale csrf' } }, 403))
			.mockResolvedValueOnce(json({ csrfToken: 'new-token' }))
			.mockResolvedValueOnce(
				json({
					previewId: 'pv-1',
					expiresAt: '2026-12-20T01:00:00Z',
					before: 'none',
					after: 'Job/manual-backup-nightly-a1b2'
				})
			);
		vi.stubGlobal('fetch', fetchSpy);

		const res = await previewWorkloadAction('cluster 1', runIntent, new AbortController().signal);
		expect(res.previewId).toBe('pv-1');
		expect(fetchSpy).toHaveBeenCalledTimes(3);
		expect(fetchSpy.mock.calls[0][0]).toBe(
			'/api/v1/clusters/cluster%201/resource-actions/workload/preview'
		);
		expect(JSON.parse(fetchSpy.mock.calls[0][1].body)).toEqual(runIntent);
		expect(fetchSpy.mock.calls[1][0]).toBe('/api/v1/session');
		expect(new Headers(fetchSpy.mock.calls[2][1].headers).get('X-CSRF-Token')).toBe('new-token');
	});

	it('posts commit with confirmed:true and typedName to /resource-actions/workload/commit', async () => {
		setStoredCsrfToken('csrf-ok');
		const fetchSpy = vi.fn().mockResolvedValueOnce(json({ accepted: true }));
		vi.stubGlobal('fetch', fetchSpy);

		const res = await commitWorkloadAction(
			'c1',
			rollbackIntent,
			'pv-rb-1',
			'web-frontend',
			new AbortController().signal
		);
		expect(res).toEqual({ accepted: true });
		expect(fetchSpy).toHaveBeenCalledTimes(1);
		expect(fetchSpy.mock.calls[0][0]).toBe(
			'/api/v1/clusters/c1/resource-actions/workload/commit'
		);
		expect(JSON.parse(fetchSpy.mock.calls[0][1].body)).toEqual({
			intent: rollbackIntent,
			previewId: 'pv-rb-1',
			confirmed: true,
			typedName: 'web-frontend'
		});
	});

	it.each([
		[401, 'UNAUTHORIZED'],
		[403, 'FORBIDDEN'],
		[400, 'INVALID_REQUEST'],
		[409, 'RESOURCE_CHANGED'],
		[500, 'INTERNAL']
	])('never retries commit on HTTP %d', async (status, code) => {
		setStoredCsrfToken('csrf-ok');
		const fetchSpy = vi.fn().mockResolvedValue(json({ error: { code, message: 'fail' } }, status));
		vi.stubGlobal('fetch', fetchSpy);

		await expect(
			commitWorkloadAction('c1', runIntent, 'pv-1', 'backup-nightly', new AbortController().signal)
		).rejects.toMatchObject({ status, code });

		expect(fetchSpy).toHaveBeenCalledTimes(1);
		expect(fetchSpy.mock.calls[0][0]).toContain('/resource-actions/workload/commit');
	});
});
