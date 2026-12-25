import {
	USAGE_SOURCE_KEYS,
	type UsageEntry,
	type UsageSource,
	type UsageSources,
	type UsageTargetKind
} from '../api/usage';
import type { ResourceKind } from '../api/types';
import { tr, type AppLocale } from '../i18n';

const PLURAL_KINDS = new Set<ResourceKind>([
	'pods',
	'deployments',
	'replicasets',
	'statefulsets',
	'daemonsets',
	'jobs',
	'cronjobs'
]);

export function usageEntryHref(
	clusterId: string,
	namespace: string,
	entry: UsageEntry
): string | null {
	if (!PLURAL_KINDS.has(entry.kind as ResourceKind)) return null;
	return `/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(entry.kind)}/${encodeURIComponent(namespace)}/${encodeURIComponent(entry.name)}`;
}

export function usageTargetHref(
	clusterId: string,
	namespace: string,
	kind: UsageTargetKind,
	name: string
): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(kind)}/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
}

export function degradedUsageSources(
	sources: UsageSources
): Array<{ key: keyof UsageSources; status: UsageSource }> {
	const out: Array<{ key: keyof UsageSources; status: UsageSource }> = [];
	for (const key of USAGE_SOURCE_KEYS) {
		if (sources[key] !== 'ok') out.push({ key, status: sources[key] });
	}
	return out;
}

export function filterUsageEntries(entries: readonly UsageEntry[], query: string): UsageEntry[] {
	const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
	const out = entries.filter((entry) => {
		if (tokens.length === 0) return true;
		const hay = [entry.kind, entry.name, ...entry.locations].join(' ').toLowerCase();
		return tokens.every((tok) => hay.includes(tok));
	});
	return [...out].sort((a, b) => {
		const k = a.kind.localeCompare(b.kind);
		return k !== 0 ? k : a.name.localeCompare(b.name);
	});
}

export function usageTargetKindLabel(kind: UsageTargetKind): string {
	switch (kind) {
		case 'configmaps':
			return 'ConfigMap';
		case 'secrets':
			return 'Secret';
		case 'persistentvolumeclaims':
			return 'PVC';
	}
}

export function usageSourceKeyLabel(key: keyof UsageSources): string {
	switch (key) {
		case 'pods':
			return 'Pods';
		case 'deployments':
			return 'Deployments';
		case 'replicasets':
			return 'ReplicaSets';
		case 'statefulsets':
			return 'StatefulSets';
		case 'daemonsets':
			return 'DaemonSets';
		case 'jobs':
			return 'Jobs';
		case 'cronjobs':
			return 'CronJobs';
	}
}

export function usageSourceStatusLabel(status: UsageSource, loc: AppLocale): string {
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

export function formatUsageTime(ms: number, loc: AppLocale): string {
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
