import {
	INCIDENT_SOURCE_KEYS,
	type IncidentGroup,
	type IncidentMember,
	type IncidentMemberKind,
	type IncidentSeverity,
	type IncidentSource,
	type IncidentSources
} from '../api/incidents';
import type { ResourceKind } from '../api/types';
import { tr, type AppLocale } from '../i18n';

const SEVERITY_RANK: Record<IncidentSeverity, number> = {
	error: 0,
	warning: 1,
	info: 2
};

const OWNER_KIND_TO_RESOURCE: Record<string, ResourceKind> = {
	Pod: 'pods',
	Deployment: 'deployments',
	ReplicaSet: 'replicasets',
	StatefulSet: 'statefulsets',
	DaemonSet: 'daemonsets',
	Job: 'jobs',
	CronJob: 'cronjobs',
	PersistentVolumeClaim: 'persistentvolumeclaims'
};

const MEMBER_KIND_TO_RESOURCE: Record<IncidentMemberKind, ResourceKind> = {
	Pod: 'pods',
	Deployment: 'deployments',
	Job: 'jobs',
	PersistentVolumeClaim: 'persistentvolumeclaims'
};

const SAFE_IDENT_RE = /^[A-Za-z0-9._-]+$/;
const SAFE_CODE_RE = /^[A-Za-z0-9._/+-]+$/;
const SAFE_INIT_CODE_RE = /^Init:(?:[A-Za-z][A-Za-z0-9._-]*|\d+\/\d+)$/;
const SENSITIVE_CODE_RE =
	/(?:token|pass(?:word)?|pwd|secret|api[-_]?key|apikey|bearer|cookie|credential|auth(?:orization)?|session|jwt|private[-_]?key)/i;
const SAFE_IMAGE_RE =
	/^(?:[A-Za-z0-9.-]+(?::[0-9]{1,5})?\/)?[A-Za-z0-9._/-]+(?::[A-Za-z0-9._-]+)?(?:@sha256:[A-Fa-f0-9]{64})?$/;

export function incidentGroupKey(group: IncidentGroup): string {
	return group.id;
}

export function duplicateOwnerMemberHints(groups: readonly IncidentGroup[]): Map<string, string> {
	const byOwner = new Map<string, IncidentGroup[]>();
	for (const group of groups) {
		const ownerKey = `${group.namespace}\0${group.ownerKind}\0${group.ownerName}`;
		const list = byOwner.get(ownerKey);
		if (list) list.push(group);
		else byOwner.set(ownerKey, [group]);
	}
	const hints = new Map<string, string>();
	for (const list of byOwner.values()) {
		if (list.length < 2) continue;
		for (const group of list) {
			const first = group.members[0];
			if (!first) continue;
			const extra = group.members.length > 1 ? ` +${group.members.length - 1}` : '';
			hints.set(group.id, `${first.kind}/${first.name}${extra}`);
		}
	}
	return hints;
}

export function memberHref(clusterId: string, namespace: string, member: IncidentMember): string {
	const kind = MEMBER_KIND_TO_RESOURCE[member.kind];
	return `/c/${encodeURIComponent(clusterId)}/resources/${kind}/${encodeURIComponent(namespace)}/${encodeURIComponent(member.name)}`;
}

export function ownerHref(clusterId: string, group: IncidentGroup): string | null {
	if (!group.ownerResolved) return null;
	const kind = OWNER_KIND_TO_RESOURCE[group.ownerKind];
	if (!kind) return null;
	return `/c/${encodeURIComponent(clusterId)}/resources/${kind}/${encodeURIComponent(group.namespace)}/${encodeURIComponent(group.ownerName)}`;
}

export function degradedIncidentSources(
	sources: IncidentSources
): Array<{ key: keyof IncidentSources; status: IncidentSource }> {
	const out: Array<{ key: keyof IncidentSources; status: IncidentSource }> = [];
	for (const key of INCIDENT_SOURCE_KEYS) {
		if (sources[key] !== 'ok') {
			out.push({ key, status: sources[key] });
		}
	}
	return out;
}

export function sortIncidentGroups(groups: readonly IncidentGroup[]): IncidentGroup[] {
	return [...groups].sort((a, b) => {
		const sev = SEVERITY_RANK[a.severity] - SEVERITY_RANK[b.severity];
		if (sev !== 0) return sev;
		const ns = a.namespace.localeCompare(b.namespace);
		if (ns !== 0) return ns;
		const kind = a.ownerKind.localeCompare(b.ownerKind);
		if (kind !== 0) return kind;
		const name = a.ownerName.localeCompare(b.ownerName);
		if (name !== 0) return name;
		return a.id.localeCompare(b.id);
	});
}

export function filterIncidentGroups(
	groups: readonly IncidentGroup[],
	query: string,
	severityFilter: 'all' | IncidentSeverity
): IncidentGroup[] {
	const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
	const filtered = groups.filter((group) => {
		if (severityFilter !== 'all' && group.severity !== severityFilter) return false;
		if (tokens.length === 0) return true;
		const parts: string[] = [group.namespace, group.ownerKind, group.ownerName, group.severity];
		for (const member of group.members) {
			parts.push(member.kind, member.name, member.status, member.reason);
			for (const img of member.images) parts.push(img);
			for (const ev of member.events) parts.push(ev.reason, ev.type);
		}
		const haystack = parts.join(' ').toLowerCase();
		return tokens.every((tok) => haystack.includes(tok));
	});
	return sortIncidentGroups(filtered);
}

export function uniqueGroupReasons(
	group: IncidentGroup,
	max = 3
): { reasons: string[]; extra: number } {
	const seen = new Set<string>();
	const all: string[] = [];
	for (const member of group.members) {
		const r = member.reason.trim();
		if (r && !seen.has(r)) {
			seen.add(r);
			all.push(r);
		}
		for (const ev of member.events) {
			const er = ev.reason.trim();
			if (er && !seen.has(er)) {
				seen.add(er);
				all.push(er);
			}
		}
	}
	return {
		reasons: all.slice(0, max),
		extra: Math.max(0, all.length - max)
	};
}

export function severityLabel(severity: IncidentSeverity, loc: AppLocale): string {
	switch (severity) {
		case 'error':
			return tr(loc, 'Ошибка', 'Error');
		case 'warning':
			return tr(loc, 'Предупреждение', 'Warning');
		case 'info':
			return tr(loc, 'Инфо', 'Info');
	}
}

export function incidentSourceKeyLabel(key: keyof IncidentSources, loc: AppLocale): string {
	switch (key) {
		case 'pods':
			return 'Pods';
		case 'replicaSets':
			return 'ReplicaSets';
		case 'deployments':
			return 'Deployments';
		case 'jobs':
			return 'Jobs';
		case 'pvcs':
			return 'PVCs';
		case 'events':
			return 'Events';
		case 'nodes':
			return tr(loc, 'Узлы', 'Nodes');
		case 'storageClasses':
			return 'StorageClasses';
	}
}

export function incidentSourceStatusLabel(status: IncidentSource, loc: AppLocale): string {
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

export function formatIncidentTimestamp(ms: number, loc: AppLocale): string {
	if (!Number.isFinite(ms) || ms <= 0) {
		return tr(loc, 'время неизвестно', 'time unknown');
	}
	try {
		return new Date(ms).toLocaleString(loc === 'en' ? 'en-US' : 'ru-RU', {
			month: '2-digit',
			day: '2-digit',
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit',
			hour12: false
		});
	} catch {
		return tr(loc, 'время неизвестно', 'time unknown');
	}
}

function sanitizeIdent(value: string): string {
	const trimmed = value.trim();
	if (!trimmed || trimmed.length > 253 || !SAFE_IDENT_RE.test(trimmed)) {
		return '[omitted]';
	}
	return trimmed;
}

export function sanitizeCode(value: string): string | null {
	const trimmed = value.trim();
	if (
		!trimmed ||
		trimmed.length > 64 ||
		trimmed.includes('://') ||
		trimmed.includes('..') ||
		trimmed.includes('//') ||
		SENSITIVE_CODE_RE.test(trimmed)
	) {
		return null;
	}
	if (trimmed.includes(':')) {
		return SAFE_INIT_CODE_RE.test(trimmed) ? trimmed : null;
	}
	if (!SAFE_CODE_RE.test(trimmed)) {
		return null;
	}
	return trimmed;
}

export function sanitizeImageRef(value: string): string | null {
	const trimmed = value.trim();
	if (
		!trimmed ||
		trimmed.length > 256 ||
		trimmed.includes('..') ||
		trimmed.includes('//') ||
		trimmed.includes('?') ||
		trimmed.includes('#') ||
		trimmed.includes('://') ||
		trimmed.includes('@') && !trimmed.includes('@sha256:')
	) {
		return null;
	}
	if (!SAFE_IMAGE_RE.test(trimmed)) {
		return null;
	}
	return trimmed;
}

function formatUtcIso(ms: number): string {
	if (!Number.isFinite(ms) || ms <= 0) return 'unknown-time';
	try {
		return new Date(ms).toISOString();
	} catch {
		return 'unknown-time';
	}
}

export function buildGroupTicketReport(
	group: IncidentGroup,
	sources: IncidentSources,
	asOfMs: number
): string {
	const lines: string[] = [];
	lines.push(`Namespace: ${sanitizeIdent(group.namespace)}`);
	lines.push(`Owner: ${sanitizeIdent(group.ownerKind)}/${sanitizeIdent(group.ownerName)}`);
	lines.push(`Severity: ${group.severity}`);
	if (asOfMs > 0) {
		lines.push(`Snapshot: ${formatUtcIso(asOfMs)}`);
	}

	const degraded = degradedIncidentSources(sources);
	if (degraded.length > 0) {
		lines.push(`Partial sources: ${degraded.map((d) => `${d.key}=${d.status}`).join(', ')}`);
	}

	lines.push(`Members (${group.members.length}):`);
	for (const member of group.members) {
		const status = sanitizeCode(member.status) ?? 'unknown';
		const reason = sanitizeCode(member.reason);
		lines.push(
			`- ${sanitizeIdent(member.kind)}/${sanitizeIdent(member.name)} status=${status}${reason ? ` reason=${reason}` : ''}`
		);

		const safeImages = member.images
			.map((img) => sanitizeImageRef(img))
			.filter((img): img is string => img !== null);
		if (safeImages.length > 0) {
			lines.push(`  images: ${safeImages.join(', ')}`);
		}

		const latestEvents = [...member.events]
			.sort((a, b) => (b.at || -1) - (a.at || -1))
			.slice(0, 5);
		if (latestEvents.length > 0) {
			lines.push('  events:');
			for (const ev of latestEvents) {
				const evType = sanitizeCode(ev.type) ?? 'Event';
				const evReason = sanitizeCode(ev.reason) ?? 'unknown';
				const count = Number.isSafeInteger(ev.count) && ev.count >= 0 ? ev.count : 0;
				lines.push(`    - ${formatUtcIso(ev.at)} ${evType} ${evReason} x${count}`);
			}
		}
	}

	return lines.join('\n');
}
