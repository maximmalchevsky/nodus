import { describe, expect, it } from 'vitest';
import { ApiClientError } from '../../api/client';
import type { HelmRelease } from '../../api/helm';
import {
	backToHelmListHref,
	canRollbackHelm,
	canUninstallHelm,
	canUpgradeHelm,
	formatHelmChart,
	formatHelmUpdated,
	helmDiffScopeKey,
	helmErrorMessage,
	helmRevealScopeKey,
	helmStatusClass,
	isHelmCurrentActionable,
	isHelmRollbackTarget,
	pickDiffRevisions,
	pickSelectedRevision,
	sortHelmHistoryLatestFirst
} from './helmDetail';

function makeRelease(overrides: Partial<HelmRelease> = {}): HelmRelease {
	return {
		namespace: 'prod',
		name: 'web',
		revision: 3,
		uid: 'uid-3',
		resourceVersion: 'rv-3',
		chart: 'web',
		chartVersion: '1.2.3',
		appVersion: '2.0.0',
		status: 'deployed',
		updated: '2026-12-19T12:00:00Z',
		...overrides
	};
}

describe('backToHelmListHref', () => {
	it('preserves explicit ns query parameter including wildcard', () => {
		expect(backToHelmListHref('c1', 'prod', 'staging')).toBe('/c/c1/helm?ns=staging');
		expect(backToHelmListHref('c1', 'prod', '*')).toBe('/c/c1/helm?ns=*');
		expect(backToHelmListHref('cluster 1', 'prod', 'team/a')).toBe('/c/cluster%201/helm?ns=team%2Fa');
	});

	it('falls back to release namespace when query ns is absent or blank', () => {
		expect(backToHelmListHref('c1', 'prod', null)).toBe('/c/c1/helm?ns=prod');
		expect(backToHelmListHref('c1', 'prod', '   ')).toBe('/c/c1/helm?ns=prod');
		expect(backToHelmListHref('c1', '_cluster', null)).toBe('/c/c1/helm');
		expect(backToHelmListHref('c1', '', '')).toBe('/c/c1/helm');
	});
});

describe('history ordering and revision selection', () => {
	it('sorts revisions latest first without mutating input', () => {
		const input = [
			makeRelease({ revision: 1 }),
			makeRelease({ revision: 4 }),
			makeRelease({ revision: 2 })
		];
		const sorted = sortHelmHistoryLatestFirst(input);
		expect(sorted.map((r) => r.revision)).toEqual([4, 2, 1]);
		expect(input.map((r) => r.revision)).toEqual([1, 4, 2]);
	});

	it('picks latest on initial load and preserves existing revision on refresh when still present', () => {
		const items = [makeRelease({ revision: 5 }), makeRelease({ revision: 3 }), makeRelease({ revision: 2 })];
		expect(pickSelectedRevision(items, null, true)).toBe(5);
		expect(pickSelectedRevision(items, 3, true)).toBe(5);
		expect(pickSelectedRevision(items, 3, false)).toBe(3);
		expect(pickSelectedRevision(items, 9, false)).toBe(5);
		expect(pickSelectedRevision([], 3, false)).toBeNull();
	});
});

describe('helm status and action gating', () => {
	it('maps statuses to theme status classes', () => {
		expect(helmStatusClass('deployed')).toBe('status-running');
		expect(helmStatusClass('DEPLOYED')).toBe('status-running');
		expect(helmStatusClass('failed')).toBe('status-error');
		expect(helmStatusClass('pending-upgrade')).toBe('status-warn');
		expect(helmStatusClass('uninstalling')).toBe('status-warn');
		expect(helmStatusClass('superseded')).toBe('status-muted');
		expect(helmStatusClass('uninstalled')).toBe('status-muted');
	});

	it('allows actions only when actions flag is true and statuses match', () => {
		const deployedCurrent = makeRelease({ revision: 4, status: 'deployed' });
		const failedCurrent = makeRelease({ revision: 4, status: 'failed' });
		const pendingCurrent = makeRelease({ revision: 4, status: 'pending-upgrade' });
		const supersededOlder = makeRelease({ revision: 3, status: 'superseded' });
		const deployedOlder = makeRelease({ revision: 2, status: 'deployed' });
		const failedOlder = makeRelease({ revision: 2, status: 'failed' });
		const otherNameOlder = makeRelease({ revision: 2, status: 'superseded', name: 'other' });
		const otherNsOlder = makeRelease({ revision: 2, status: 'superseded', namespace: 'staging' });

		expect(isHelmCurrentActionable(deployedCurrent)).toBe(true);
		expect(isHelmCurrentActionable(failedCurrent)).toBe(true);
		expect(isHelmCurrentActionable(pendingCurrent)).toBe(false);
		expect(isHelmCurrentActionable(null)).toBe(false);

		expect(isHelmRollbackTarget(supersededOlder, deployedCurrent)).toBe(true);
		expect(isHelmRollbackTarget(deployedOlder, failedCurrent)).toBe(true);
		expect(isHelmRollbackTarget(deployedCurrent, deployedCurrent)).toBe(false);
		expect(isHelmRollbackTarget(failedOlder, deployedCurrent)).toBe(false);
		expect(isHelmRollbackTarget(otherNameOlder, deployedCurrent)).toBe(false);
		expect(isHelmRollbackTarget(otherNsOlder, deployedCurrent)).toBe(false);

		expect(canUninstallHelm(true, deployedCurrent)).toBe(true);
		expect(canUninstallHelm(true, failedCurrent)).toBe(true);
		expect(canUninstallHelm(false, deployedCurrent)).toBe(false);
		expect(canUninstallHelm(true, pendingCurrent)).toBe(false);

		expect(canUpgradeHelm(true, deployedCurrent)).toBe(true);
		expect(canUpgradeHelm(true, failedCurrent)).toBe(true);
		expect(canUpgradeHelm(false, deployedCurrent)).toBe(false);
		expect(canUpgradeHelm(true, pendingCurrent)).toBe(false);

		const rev5 = makeRelease({ revision: 5 });
		const rev4 = makeRelease({ revision: 4 });
		const rev2 = makeRelease({ revision: 2 });
		expect(pickDiffRevisions([rev5, rev4, rev2], null, null, true)).toEqual({ from: 4, to: 5 });
		expect(pickDiffRevisions([rev5, rev4, rev2], 2, 5, false)).toEqual({ from: 2, to: 5 });
		expect(pickDiffRevisions([rev5, rev4, rev2], 2, 2, false)).toEqual({ from: 4, to: 5 });
		expect(pickDiffRevisions([rev5], null, null, true)).toEqual({ from: null, to: null });

		expect(helmDiffScopeKey('c1', rev4, rev5, 'values')).not.toBe(
			helmDiffScopeKey('c1', rev4, rev5, 'manifest')
		);
		expect(helmDiffScopeKey('c1', rev4, rev5, 'values')).not.toBe(
			helmDiffScopeKey('c1', rev2, rev5, 'values')
		);

		expect(canRollbackHelm(true, deployedCurrent, supersededOlder)).toBe(true);
		expect(canRollbackHelm(true, failedCurrent, deployedOlder)).toBe(true);
		expect(canRollbackHelm(false, deployedCurrent, supersededOlder)).toBe(false);
		expect(canRollbackHelm(true, pendingCurrent, supersededOlder)).toBe(false);
		expect(canRollbackHelm(true, deployedCurrent, failedOlder)).toBe(false);
		expect(canRollbackHelm(true, deployedCurrent, deployedCurrent)).toBe(false);
	});
});

describe('formatting, scope keys, and error messages', () => {
	it('formats chart labels and timestamps gracefully', () => {
		expect(formatHelmChart({ chart: 'nginx', chartVersion: '1.0.0' })).toBe('nginx-1.0.0');
		expect(formatHelmChart({ chart: 'nginx', chartVersion: '' })).toBe('nginx');
		expect(formatHelmChart({ chart: '', chartVersion: '1.0.0' })).toBe('1.0.0');
		expect(formatHelmChart({ chart: '', chartVersion: '' })).toBe('—');
		expect(formatHelmUpdated(undefined, 'en')).toBe('—');
		expect(formatHelmUpdated('invalid-date', 'en')).toBe('—');
		expect(formatHelmUpdated('2026-12-19T12:00:00Z', 'en')).not.toBe('—');
	});

	it('creates distinct reveal keys across revisions, resourceVersions, and sections', () => {
		const rev3 = makeRelease({ revision: 3, uid: 'u3', resourceVersion: '10' });
		const rev3Updated = makeRelease({ revision: 3, uid: 'u3', resourceVersion: '11' });
		const rev2 = makeRelease({ revision: 2, uid: 'u2', resourceVersion: '9' });
		expect(helmRevealScopeKey('c1', rev3, 'values')).not.toBe(helmRevealScopeKey('c1', rev3, 'manifest'));
		expect(helmRevealScopeKey('c1', rev3, 'values')).not.toBe(helmRevealScopeKey('c1', rev3Updated, 'values'));
		expect(helmRevealScopeKey('c1', rev3, 'values')).not.toBe(helmRevealScopeKey('c1', rev2, 'values'));
		expect(helmRevealScopeKey('c1', rev3, 'values')).not.toBe(helmRevealScopeKey('c2', rev3, 'values'));
	});

	it('returns localized error messages for API errors', () => {
		expect(helmErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'no'), 'en', 'history')).toContain('Insufficient permissions');
		expect(helmErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'no'), 'ru', 'reveal')).toContain('Недостаточно прав');
		expect(helmErrorMessage(new ApiClientError(404, 'NOT_FOUND', 'missing'), 'en', 'history')).toContain('not found');
		expect(helmErrorMessage(new ApiClientError(409, 'CONFLICT', 'changed'), 'en', 'reveal')).toContain('changed');
		expect(helmErrorMessage(new ApiClientError(401, 'UNAUTHORIZED', 'auth'), 'en', 'history')).toContain('authenticate');
		expect(helmErrorMessage('boom', 'en', 'reveal')).toBe('Failed to reveal release data.');
	});
});
