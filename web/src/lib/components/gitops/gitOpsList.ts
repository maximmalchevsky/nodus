import { ApiClientError } from '$lib/api/client';
import { genericPath } from '$lib/api/discovery';
import type { GitOpsItem, GitOpsResult } from '$lib/api/gitops';
import { tr, type AppLocale } from '$lib/i18n';

export type GitOpsProviderFilter = '' | 'Argo CD' | 'Flux';
export type GitOpsAttentionFilter = '' | 'attention' | 'degraded' | 'outOfSync' | 'notReady' | 'suspended' | 'stale';
export type GitOpsStatusTone = 'running' | 'warn' | 'error' | 'muted';
export type GitOpsErrorKind = 'forbidden' | 'unauthorized' | 'tls' | 'offline' | 'error';
export type GitOpsReadFailureScope = 'none' | 'partial' | 'total';

export interface GitOpsErrorInfo { kind: GitOpsErrorKind; detail?: string; }
export interface GitOpsIssue { kind: string; code: string; }
export interface GitOpsIssueGroup { code: string; kinds: string[]; }
export interface GitOpsRow { item: GitOpsItem; key: string; }
export interface GitOpsFilterOptions { searchQuery: string; providerFilter: GitOpsProviderFilter; attentionFilter: GitOpsAttentionFilter; }
export interface GitOpsCounts { argo: number; flux: number; attention: number; degraded: number; outOfSync: number; notReady: number; suspended: number; stale: number; }

const norm = (value: string | undefined) => (value ?? '').trim().toLowerCase();
const cmpText = (a: string | undefined, b: string | undefined) => (a ?? '').localeCompare(b ?? '', undefined, { numeric: true, sensitivity: 'base' });

export function normalizeNamespaceParam(raw: string | null | undefined): string {
	return raw?.trim() || '*';
}

export function sanitizeNamespaceList(items: readonly { metadata?: { name?: string } }[]): string[] {
	const unique = new Set<string>();
	for (const item of items) {
		const name = item?.metadata?.name?.trim();
		if (name) unique.add(name);
	}
	return Array.from(unique).sort((a, b) => a.localeCompare(b));
}

export function normalizeGitOpsResult(raw: GitOpsResult | null | undefined): GitOpsResult {
	const items = Array.isArray(raw?.items) ? raw.items : [];
	const installedSet = new Set<string>();
	for (const kind of Array.isArray(raw?.installed) ? raw.installed : []) {
		if (typeof kind === 'string' && kind.trim()) installedSet.add(kind.trim());
	}
	const issues: { kind: string; code: string }[] = [];
	for (const issue of Array.isArray(raw?.issues) ? raw.issues : []) {
		if (issue && typeof issue === 'object') {
			const kind = typeof issue.kind === 'string' && issue.kind.trim() ? issue.kind.trim() : 'GitOps';
			const code = typeof issue.code === 'string' && issue.code.trim() ? issue.code.trim() : 'UNKNOWN';
			issues.push({ kind, code });
		}
	}
	return { items, installed: Array.from(installedSet), issues };
}

export function shortenRevision(revision: string | undefined): string {
	const value = (revision ?? '').trim();
	if (!value) return '—';
	if (/^[0-9a-f]{12,64}$/i.test(value)) return value.slice(0, 8);
	const digest = value.match(/^(.*@(?:sha1|sha256|sha512):)([0-9a-f]{12,128})$/i)
		?? value.match(/^(sha(?:1|256|512):)([0-9a-f]{12,128})$/i)
		?? value.match(/^([^\s@]+\/)([0-9a-f]{12,64})$/i);
	return digest ? `${digest[1]}${digest[2].slice(0, 8)}` : value;
}

export const isDegraded = (item: GitOpsItem) => norm(item.health) === 'degraded';
export const isOutOfSync = (item: GitOpsItem) => norm(item.sync) === 'outofsync';
export const isNotReady = (item: GitOpsItem) => {
	const ready = norm(item.ready);
	return ready === 'false' || ready === 'unknown';
};
export const needsAttention = (item: GitOpsItem) =>
	isDegraded(item) || isOutOfSync(item) || isNotReady(item) || Boolean(item.suspended) || Boolean(item.stale);

export function matchesAttention(item: GitOpsItem, filter: GitOpsAttentionFilter): boolean {
	switch (filter) {
		case '': return true;
		case 'attention': return needsAttention(item);
		case 'degraded': return isDegraded(item);
		case 'outOfSync': return isOutOfSync(item);
		case 'notReady': return isNotReady(item);
		case 'suspended': return Boolean(item.suspended);
		case 'stale': return Boolean(item.stale);
	}
}

export function getStatusTone(value: string | undefined): GitOpsStatusTone {
	const status = norm(value);
	if (status === 'healthy' || status === 'synced' || status === 'true') return 'running';
	if (status === 'degraded' || status === 'false' || status === 'missing') return 'error';
	if (status === 'outofsync' || status === 'progressing' || status === 'unknown' || status === 'suspended' || status === 'stale') return 'warn';
	return 'muted';
}

export function countGitOpsFilters(items: readonly GitOpsItem[]): GitOpsCounts {
	const counts: GitOpsCounts = { argo: 0, flux: 0, attention: 0, degraded: 0, outOfSync: 0, notReady: 0, suspended: 0, stale: 0 };
	for (const item of items) {
		if (item.provider === 'Argo CD') counts.argo++;
		else if (item.provider === 'Flux') counts.flux++;
		if (isDegraded(item)) counts.degraded++;
		if (isOutOfSync(item)) counts.outOfSync++;
		if (isNotReady(item)) counts.notReady++;
		if (item.suspended) counts.suspended++;
		if (item.stale) counts.stale++;
		if (needsAttention(item)) counts.attention++;
	}
	return counts;
}

function matchesSearch(item: GitOpsItem, query: string): boolean {
	const q = query.trim().toLowerCase();
	if (!q) return true;
	const fields = [item.name, item.namespace, item.kind, item.provider, item.group, item.resource, item.sync, item.health, item.ready, item.revision, item.source, item.path, item.destination, item.project, item.suspended ? 'suspended' : '', item.stale ? 'stale' : ''];
	if (fields.some((f) => (f ?? '').toLowerCase().includes(q))) return true;
	return (Array.isArray(item.conditions) ? item.conditions : []).some(
		(c) => (c.type ?? '').toLowerCase().includes(q) || (c.status ?? '').toLowerCase().includes(q) || (c.reason ?? '').toLowerCase().includes(q)
	);
}

function compareGitOpsItems(a: GitOpsItem, b: GitOpsItem): number {
	return cmpText(a.provider, b.provider) || cmpText(a.kind, b.kind) || cmpText(a.namespace, b.namespace) || cmpText(a.name, b.name);
}

export function filterGitOpsItems(items: readonly GitOpsItem[], options: GitOpsFilterOptions): GitOpsItem[] {
	return items
		.filter((item) => (!options.providerFilter || item.provider === options.providerFilter) && matchesAttention(item, options.attentionFilter) && matchesSearch(item, options.searchQuery))
		.sort(compareGitOpsItems);
}

export function filterGitOpsRows(rows: readonly GitOpsRow[], options: GitOpsFilterOptions): GitOpsRow[] {
	return rows
		.filter(({ item }) => (!options.providerFilter || item.provider === options.providerFilter) && matchesAttention(item, options.attentionFilter) && matchesSearch(item, options.searchQuery))
		.sort((a, b) => compareGitOpsItems(a.item, b.item));
}

export function assignGitOpsRowKeys(items: readonly GitOpsItem[]): GitOpsRow[] {
	const seen = new Map<string, number>();
	return items.map((item) => {
		const base = item.uid?.trim() || JSON.stringify([item.group, item.version, item.resource, item.namespace, item.name]);
		const count = seen.get(base) ?? 0;
		seen.set(base, count + 1);
		return { item, key: count === 0 ? base : `${base}#${count}` };
	});
}

export function buildGitOpsInspectorHref(clusterId: string, item: Pick<GitOpsItem, 'group' | 'version' | 'resource' | 'namespace' | 'name'>, listNamespace: string | null | undefined): string {
	const base = genericPath(clusterId, item) + '/' + encodeURIComponent(item.namespace || '_cluster') + '/' + encodeURIComponent(item.name);
	const ns = listNamespace?.trim() ?? '';
	return !ns || ns === '*' ? base : `${base}${base.includes('?') ? '&' : '?'}ns=${encodeURIComponent(ns)}`;
}

export function formatRelativeAge(timestamp: string | undefined, now: number): string {
	const ms = timestamp ? Date.parse(timestamp) : NaN;
	if (!Number.isFinite(ms) || !Number.isFinite(now)) return '—';
	const sec = Math.floor(Math.max(0, now - ms) / 1000);
	if (sec < 60) return `${sec}s`;
	const min = Math.floor(sec / 60);
	if (min < 60) return `${min}m`;
	const hr = Math.floor(min / 60);
	if (hr < 24) return `${hr}h`;
	const day = Math.floor(hr / 24);
	return day < 365 ? `${day}d` : `${Math.floor(day / 365)}y`;
}

export function formatExactTime(timestamp: string | undefined, loc: AppLocale): string {
	const ms = timestamp ? Date.parse(timestamp) : NaN;
	if (!Number.isFinite(ms)) return '';
	try {
		return new Intl.DateTimeFormat(loc === 'en' ? 'en-US' : 'ru-RU', { dateStyle: 'medium', timeStyle: 'medium' }).format(new Date(ms));
	} catch {
		return new Date(ms).toISOString();
	}
}

export function describeGitOpsIssueCode(code: string, loc: AppLocale): string {
	switch (code.trim().toUpperCase()) {
		case 'FORBIDDEN': return tr(loc, 'нет прав на чтение (RBAC)', 'forbidden (missing RBAC permission)');
		case 'DISCOVERY_FAILED': return tr(loc, 'ошибка discovery API', 'API discovery failed');
		case 'UNAVAILABLE': return tr(loc, 'API временно недоступен', 'API temporarily unavailable');
		default: return code.trim() || tr(loc, 'ошибка чтения', 'read error');
	}
}

export function groupGitOpsIssues(issues: readonly GitOpsIssue[]): GitOpsIssueGroup[] {
	const groups = new Map<string, Set<string>>();
	for (const issue of issues) {
		if (!issue || typeof issue !== 'object') continue;
		const kind = typeof issue.kind === 'string' && issue.kind.trim() ? issue.kind.trim() : 'GitOps';
		const rawCode = typeof issue.code === 'string' && issue.code.trim() ? issue.code.trim() : 'UNKNOWN';
		const code = rawCode.toUpperCase();
		let kinds = groups.get(code);
		if (!kinds) {
			kinds = new Set<string>();
			groups.set(code, kinds);
		}
		kinds.add(kind);
	}
	return Array.from(groups.entries(), ([code, kinds]) => ({ code, kinds: Array.from(kinds) }));
}

export function classifyGitOpsReadFailure(
	itemCount: number,
	installed: readonly string[],
	issues: readonly GitOpsIssue[]
): GitOpsReadFailureScope {
	if (issues.length === 0) return 'none';
	if (itemCount > 0) return 'partial';
	const normalizedInstalled = Array.from(new Set(installed.map((kind) => kind.trim().toLowerCase()).filter(Boolean)));
	if (normalizedInstalled.length === 0) return 'total';
	const failedKinds = new Set(issues.map((issue) => (issue?.kind ?? '').trim().toLowerCase()).filter(Boolean));
	return normalizedInstalled.every((kind) => failedKinds.has(kind)) ? 'total' : 'partial';
}

export function classifyGitOpsError(error: unknown): GitOpsErrorInfo {
	if (error instanceof ApiClientError) {
		const detail = error.message?.trim() || undefined;
		if (error.status === 403) return { kind: 'forbidden', detail };
		if (error.status === 401) return { kind: 'unauthorized', detail };
		if (error.code === 'TLS_ERROR') return { kind: 'tls', detail };
		if (error.code === 'UNREACHABLE') return { kind: 'offline', detail };
		return { kind: 'error', detail };
	}
	return error instanceof Error && error.message.trim() ? { kind: 'error', detail: error.message.trim() } : { kind: 'error' };
}
