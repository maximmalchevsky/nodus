import type {
	HealthIssue,
	HealthResource,
	HealthRestart,
	HealthSeverity,
	HealthSnapshot
} from '../../api/clusterHealth';
import { HEALTH_RESOURCES, issueKey, restartPodKey, sortHealthIssues } from './healthModel';

type HealthChange =
	| { kind: 'new' | 'gone'; item: HealthIssue }
	| { kind: 'severity'; item: HealthIssue; before: HealthSeverity }
	| { kind: 'restart'; item: HealthRestart; before: number };

function restartIncreases(previous: HealthSnapshot, current: HealthSnapshot, namespace: string) {
	const known = new Map<string, number>();
	// A complete restart list omits zeroes, but does not establish that a Pod existed.
	for (const issue of previous.issues) {
		if (issue.resource === 'pods' && issue.uid.trim()) known.set(restartPodKey(issue), 0);
	}
	for (const pod of previous.restarts) {
		if (pod.uid.trim()) known.set(restartPodKey(pod), pod.count);
	}
	const changes: HealthChange[] = [];
	for (const pod of current.restarts) {
		if (namespace && pod.namespace !== namespace) continue;
		const before = known.get(restartPodKey(pod));
		if (before !== undefined && before < pod.count) {
			changes.push({ kind: 'restart', item: pod, before });
		}
	}
	return changes;
}

export function compareHealth(previous: HealthSnapshot, current: HealthSnapshot, namespace: string) {
	const rows: HealthChange[] = [];
	const skipped: HealthResource[] = [];
	if (
		!Number.isFinite(new Date(previous.asOf).getTime()) ||
		!Number.isFinite(new Date(current.asOf).getTime()) ||
		previous.asOf <= 0 ||
		current.asOf <= previous.asOf
	) {
		return { status: 'stale', rows, skipped } as const;
	}

	const usable = new Set<HealthResource>();
	for (const resource of HEALTH_RESOURCES) {
		if (namespace && (resource === 'nodes') !== (namespace === '_cluster')) continue;
		if (previous.sources[resource] === 'ok' && current.sources[resource] === 'ok') {
			usable.add(resource);
		} else {
			skipped.push(resource);
		}
	}
	if (!usable.size) return { status: 'unavailable', rows, skipped } as const;

	function comparable(issues: HealthIssue[]) {
		const included = issues.filter((issue) => {
			if (!usable.has(issue.resource)) return false;
			if (namespace && namespace !== '_cluster' && issue.namespace !== namespace) return false;
			// A Pending PVC is flagged only when a Pod references it. Lost is independent.
			return issue.resource !== 'persistentvolumeclaims' || issue.reason !== 'PendingStuck' || usable.has('pods');
		});
		return new Map(sortHealthIssues(included).map((issue) => [issueKey(issue), issue]));
	}

	const old = comparable(previous.issues);
	const next = comparable(current.issues);
	for (const [key, item] of next) {
		const before = old.get(key);
		if (!before) rows.push({ kind: 'new', item });
		else if (before.severity !== item.severity) {
			rows.push({ kind: 'severity', item, before: before.severity });
		}
	}
	if (usable.has('pods')) rows.push(...restartIncreases(previous, current, namespace));
	for (const [key, item] of old) {
		if (!next.has(key)) rows.push({ kind: 'gone', item });
	}
	return { status: 'compared', rows, skipped } as const;
}
