import { afterEach, describe, expect, it } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { HealthIssue, HealthRestart, HealthSnapshot } from '../../api/clusterHealth';
import { localeStore } from '../../i18n';
import { compareHealth } from './healthChanges';
import HealthChanges from './HealthChanges.svelte';

const pod: HealthIssue = {
	resource: 'pods', namespace: 'apps', name: 'api', uid: 'uid-a',
	reason: 'CrashLoopBackOff', severity: 'critical'
};
const node: HealthIssue = {
	resource: 'nodes', namespace: '', name: 'worker', uid: 'uid-n',
	reason: 'NotReady', severity: 'critical'
};
const restart: HealthRestart = { namespace: 'apps', name: 'api', uid: 'uid-a', count: 4 };

function snapshot(asOf: number, issues: HealthIssue[] = [], restarts: HealthRestart[] = []): HealthSnapshot {
	return {
		asOf, issues, restarts,
		sources: {
			nodes: 'ok', pods: 'ok', deployments: 'ok', statefulsets: 'ok',
			jobs: 'ok', persistentvolumeclaims: 'ok'
		}
	};
}

describe('compareHealth', () => {
	it('distinguishes severity changes, replacement UIDs and changed reasons', () => {
		const previous = snapshot(1, [pod, node]);
		const current = snapshot(2, [{ ...pod, uid: 'uid-b' }, { ...node, severity: 'warning' }]);
		expect(compareHealth(previous, current, '').rows).toEqual([
			{ kind: 'new', item: current.issues[0] },
			{ kind: 'severity', before: 'critical', item: current.issues[1] },
			{ kind: 'gone', item: pod }
		]);
		const next = snapshot(3, [{ ...pod, reason: 'ImagePullBackOff' }]);
		expect(compareHealth(previous, next, 'apps').rows.map((r) => r.kind)).toEqual(['new', 'gone']);
		expect(compareHealth(previous, next, '_cluster').rows).toEqual([{ kind: 'gone', item: node }]);
		expect(compareHealth(previous, next, 'app').rows).toEqual([]);
	});

	it('requires the same previously observed Pod for positive deltas including zero', () => {
		const current = snapshot(2, [pod], [restart]);
		const delta = { kind: 'restart', item: restart, before: 0 };
		expect(compareHealth(snapshot(1, [pod]), current, '').rows).toEqual([delta]);
		expect(compareHealth(snapshot(1, [pod], [{ ...restart, count: 2 }]), current, 'apps').rows)
			.toEqual([{ ...delta, before: 2 }]);
		for (const before of [
			[], [restart], [{ ...restart, uid: 'uid-b' }], [{ ...restart, name: 'other' }],
			[{ ...restart, namespace: 'test' }], [{ ...restart, count: 6 }]
		]) {
			expect(compareHealth(snapshot(1, [], before), snapshot(2, [], [restart]), '').rows).toEqual([]);
		}
		const missing = { ...restart, uid: '' };
		expect(compareHealth(snapshot(1, [], [missing]), snapshot(2, [], [{ ...missing, count: 5 }]), '').rows).toEqual([]);
		expect(compareHealth(snapshot(1, [pod]), current, '_cluster').rows).toEqual([]);
	});

	it('suppresses missing source changes in both directions, including dependent pending PVCs', () => {
		const pending: HealthIssue = { ...pod, resource: 'persistentvolumeclaims', reason: 'PendingStuck' };
		const lost: HealthIssue = { ...pending, reason: 'VolumeLost' };
		for (const side of ['before', 'after']) {
			const before = snapshot(1, [pod, pending]);
			const after = snapshot(2, [lost], [restart]);
			(side === 'before' ? before : after).sources.pods = 'forbidden';
			expect(compareHealth(before, after, '')).toEqual({
				status: 'compared', rows: [{ kind: 'new', item: lost }], skipped: ['pods']
			});
			expect(compareHealth(before, after, '_cluster').skipped).toEqual([]);
		}
	});

	it('distinguishes invalid times and incomparable reads from no changes', () => {
		const previous = snapshot(100);
		for (const t of [NaN, 0, 100, 90, Number.MAX_VALUE]) {
			expect(compareHealth(previous, snapshot(t), '').status).toBe('stale');
		}
		const current = snapshot(101);
		current.sources.nodes = 'limit';
		expect(compareHealth(previous, current, '_cluster').status).toBe('unavailable');
		expect(compareHealth(previous, current, 'apps')).toEqual({ status: 'compared', rows: [], skipped: [] });
	});
});

describe('HealthChanges', () => {
	let app: ReturnType<typeof mount>;
	const target = document.createElement('div');
	afterEach(async () => {
		await unmount(app);
		localeStore.set('en');
	});

	function render(previous: HealthSnapshot, current: HealthSnapshot) {
		localeStore.set('en');
		app = mount(HealthChanges, { target, props: { previous, current, namespace: '', clusterId: 'c/1' } });
		flushSync();
		expect(target.querySelector('li')).toBeNull();
		const details = target.querySelector('details')!;
		details.open = true;
		details.dispatchEvent(new Event('toggle'));
		flushSync();
	}

	it('links only current objects, explains disappearance and renders localized text', () => {
		render(snapshot(1, [pod]), snapshot(2, [node], [restart]));
		expect(target.textContent).toContain('No longer observed');
		expect(target.textContent).toContain('0 → 4');
		expect(Array.from(target.querySelectorAll('a'), (link) => link.getAttribute('href'))).toEqual([
			'/c/c%2F1/resources/nodes/_cluster/worker',
			'/c/c%2F1/resources/pods/apps/api'
		]);
		localeStore.set('ru');
		flushSync();
		expect(target.textContent).toContain('Изменения с прошлой проверки');
		expect(target.textContent).toContain('Не наблюдается');
	});

	it('paginates large lists and discloses partial coverage', () => {
		const previous = snapshot(1);
		previous.sources.nodes = 'unavailable';
		render(previous, snapshot(2, Array.from({ length: 28 }, (_, i) => ({ ...pod, name: 'p' + i, uid: String(i) }))));
		expect(target.querySelector('summary')?.textContent).toContain('Partial data');
		expect(target.querySelectorAll('li')).toHaveLength(25);
		target.querySelectorAll('button')[1].click();
		flushSync();
		expect(target.querySelectorAll('li')).toHaveLength(3);
	});
});
