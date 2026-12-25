import {
	BUDGET_SOURCE_KEYS,
	type BudgetSource,
	type BudgetSources,
	type BudgetWorkload
} from '../api/budget';
import type { ResourceKind } from '../api/types';
import { tr, type AppLocale } from '../i18n';

export type BudgetSortKey = 'cpu' | 'memory' | 'pods' | 'missing' | 'name';

const WORKLOAD_KIND_MAP: Record<string, ResourceKind> = {
	Pod: 'pods',
	pods: 'pods',
	Deployment: 'deployments',
	deployments: 'deployments',
	ReplicaSet: 'replicasets',
	replicasets: 'replicasets',
	StatefulSet: 'statefulsets',
	statefulsets: 'statefulsets',
	DaemonSet: 'daemonsets',
	daemonsets: 'daemonsets',
	Job: 'jobs',
	jobs: 'jobs',
	CronJob: 'cronjobs',
	cronjobs: 'cronjobs'
};

export function budgetWorkloadHref(
	clusterId: string,
	namespace: string,
	workload: BudgetWorkload
): string | null {
	const kind = WORKLOAD_KIND_MAP[workload.kind];
	if (!kind) return null;
	return `/c/${encodeURIComponent(clusterId)}/resources/${kind}/${encodeURIComponent(namespace)}/${encodeURIComponent(workload.name)}`;
}

export function degradedBudgetSources(
	sources: BudgetSources
): Array<{ key: keyof BudgetSources; status: BudgetSource }> {
	const out: Array<{ key: keyof BudgetSources; status: BudgetSource }> = [];
	for (const key of BUDGET_SOURCE_KEYS) {
		if (sources[key] !== 'ok') out.push({ key, status: sources[key] });
	}
	return out;
}

export function filterAndSortWorkloads(
	workloads: readonly BudgetWorkload[],
	query: string,
	sortKey: BudgetSortKey,
	sortDir: 'asc' | 'desc'
): BudgetWorkload[] {
	const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
	const list = workloads.filter((w) => {
		if (tokens.length === 0) return true;
		const hay = `${w.kind} ${w.name}`.toLowerCase();
		return tokens.every((tok) => hay.includes(tok));
	});

	const factor = sortDir === 'asc' ? 1 : -1;
	return [...list].sort((a, b) => {
		let cmp = 0;
		switch (sortKey) {
			case 'cpu':
				cmp = a.cpuMilli - b.cpuMilli;
				break;
			case 'memory':
				cmp = a.memoryBytes - b.memoryBytes;
				break;
			case 'pods':
				cmp = a.pods - b.pods;
				break;
			case 'missing':
				cmp = a.missingCPU + a.missingMemory - (b.missingCPU + b.missingMemory);
				break;
			case 'name':
				cmp = `${a.kind}/${a.name}`.localeCompare(`${b.kind}/${b.name}`);
				break;
		}
		if (cmp !== 0) return cmp * factor;
		return `${a.kind}/${a.name}`.localeCompare(`${b.kind}/${b.name}`);
	});
}

export function formatCpuMilli(milli: number): string {
	if (!Number.isFinite(milli) || milli < 0) return '—';
	if (milli === 0) return '0m';
	if (milli >= 1000 && milli % 1000 === 0) return `${milli / 1000}`;
	if (milli >= 1000) return `${(milli / 1000).toFixed(2).replace(/\.?0+$/, '')}`;
	return `${milli}m`;
}

export function formatMemoryBytes(bytes: number): string {
	if (!Number.isFinite(bytes) || bytes < 0) return '—';
	if (bytes === 0) return '0';
	const gi = 1024 * 1024 * 1024;
	const mi = 1024 * 1024;
	const ki = 1024;
	if (bytes >= gi) return `${(bytes / gi).toFixed(bytes % gi === 0 ? 0 : 2).replace(/\.?0+$/, '')} GiB`;
	if (bytes >= mi) return `${(bytes / mi).toFixed(bytes % mi === 0 ? 0 : 1).replace(/\.?0+$/, '')} MiB`;
	if (bytes >= ki) return `${(bytes / ki).toFixed(0)} KiB`;
	return `${bytes} B`;
}

export function isNegativeQuantity(value: string): boolean {
	return value.trim().startsWith('-');
}

export function budgetSourceKeyLabel(key: keyof BudgetSources, loc: AppLocale): string {
	switch (key) {
		case 'quotas':
			return 'ResourceQuotas';
		case 'limits':
			return 'LimitRanges';
		case 'pods':
			return 'Pods';
		case 'replicaSets':
			return tr(loc, 'ReplicaSets', 'ReplicaSets');
	}
}

export function budgetSourceStatusLabel(status: BudgetSource, loc: AppLocale): string {
	switch (status) {
		case 'forbidden':
			return tr(loc, 'нет прав', 'forbidden');
		case 'unavailable':
			return tr(loc, 'недоступно', 'unavailable');
		case 'limit':
			return tr(loc, 'лимит', 'limit');
		case 'ok':
			return 'ok';
	}
}

export function formatBudgetTime(ms: number, loc: AppLocale): string {
	if (!Number.isFinite(ms) || ms <= 0) return '—';
	try {
		return new Date(ms).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit',
			hour12: false
		});
	} catch {
		return '—';
	}
}
