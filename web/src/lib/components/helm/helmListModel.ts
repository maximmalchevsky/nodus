import { ApiClientError } from '$lib/api/client';
import type { HelmRelease } from '$lib/api/helm';
import { tr, type AppLocale } from '$lib/i18n';

export type HelmSortColumn = 'name' | 'namespace' | 'status' | 'chart' | 'revision' | 'updated';
export type HelmSortDirection = 'asc' | 'desc';
export type HelmStatusTone = 'running' | 'warn' | 'error' | 'muted';
export type HelmStatusBucketId = 'deployed' | 'failed' | 'pending' | 'other';

export interface HelmStatusBucket {
	id: HelmStatusBucketId;
	label: string;
	tone: HelmStatusTone;
	count: number;
}

export type HelmErrorKind = 'forbidden' | 'unauthorized' | 'tls' | 'offline' | 'limit' | 'error';

export interface HelmErrorInfo {
	kind: HelmErrorKind;
	detail?: string;
}

export interface HelmReleaseRow {
	release: HelmRelease;
	key: string;
}

export interface HelmFilterSortOptions {
	searchQuery: string;
	statusFilter: HelmStatusBucketId | '';
	sortColumn: HelmSortColumn;
	sortDirection: HelmSortDirection;
}

const BUCKET_ORDER: HelmStatusBucketId[] = ['deployed', 'failed', 'pending', 'other'];

export function normalizeNamespaceParam(raw: string | null | undefined): string {
	const trimmed = raw?.trim() ?? '';
	return trimmed || '*';
}

export function buildHelmDetailHref(
	basePath: string,
	namespace: string | null | undefined
): string {
	const trimmed = namespace?.trim() ?? '';
	if (!trimmed || trimmed === '*') {
		return basePath;
	}
	const sep = basePath.includes('?') ? '&' : '?';
	return `${basePath}${sep}ns=${encodeURIComponent(trimmed)}`;
}

export function getHelmStatusBucketId(status: string | undefined): HelmStatusBucketId {
	const normalized = (status ?? '').trim().toLowerCase();
	if (normalized === 'deployed') return 'deployed';
	if (normalized === 'failed') return 'failed';
	if (normalized.startsWith('pending-') || normalized === 'uninstalling') return 'pending';
	return 'other';
}

export function getHelmStatusTone(status: string | undefined): HelmStatusTone {
	const bucket = getHelmStatusBucketId(status);
	if (bucket === 'deployed') return 'running';
	if (bucket === 'failed') return 'error';
	if (bucket === 'pending') return 'warn';
	return 'muted';
}

export function getHelmStatusClass(status: string | undefined): string {
	return `status-${getHelmStatusTone(status)}`;
}

export function getHelmStatusBucketMeta(
	id: HelmStatusBucketId,
	loc: AppLocale
): { label: string; tone: HelmStatusTone } {
	switch (id) {
		case 'deployed':
			return { label: 'Deployed', tone: 'running' };
		case 'failed':
			return { label: tr(loc, 'Ошибки', 'Failed'), tone: 'error' };
		case 'pending':
			return { label: tr(loc, 'В процессе', 'Pending'), tone: 'warn' };
		default:
			return { label: tr(loc, 'Другие', 'Other'), tone: 'muted' };
	}
}

export function buildHelmStatusBuckets(
	items: readonly HelmRelease[],
	loc: AppLocale,
	activeFilter: HelmStatusBucketId | '' = ''
): HelmStatusBucket[] {
	const counts = new Map<HelmStatusBucketId, number>();
	for (const item of items) {
		const id = getHelmStatusBucketId(item.status);
		counts.set(id, (counts.get(id) ?? 0) + 1);
	}
	const buckets: HelmStatusBucket[] = [];
	for (const id of BUCKET_ORDER) {
		const count = counts.get(id) ?? 0;
		if (count > 0 || id === activeFilter) {
			const meta = getHelmStatusBucketMeta(id, loc);
			buckets.push({ id, label: meta.label, tone: meta.tone, count });
		}
	}
	return buckets;
}

export function defaultHelmSortDirection(column: HelmSortColumn): HelmSortDirection {
	return column === 'revision' || column === 'updated' ? 'desc' : 'asc';
}

export function formatHelmChart(release: Pick<HelmRelease, 'chart' | 'chartVersion'>): string {
	const chart = (release.chart ?? '').trim();
	const version = (release.chartVersion ?? '').trim();
	if (chart && version) return `${chart}-${version}`;
	if (chart) return chart;
	if (version) return version;
	return '—';
}

export function parseHelmTimestamp(value: string | undefined): number | null {
	if (!value) return null;
	const ms = Date.parse(value);
	return Number.isFinite(ms) ? ms : null;
}

export function formatHelmRelativeAge(timestamp: string | undefined, now: number): string {
	const created = parseHelmTimestamp(timestamp);
	if (created === null || !Number.isFinite(now)) return '—';
	const diff = Math.max(0, now - created);
	const seconds = Math.floor(diff / 1000);
	if (seconds < 60) return `${seconds}s`;
	const minutes = Math.floor(seconds / 60);
	if (minutes < 60) return `${minutes}m`;
	const hours = Math.floor(minutes / 60);
	if (hours < 24) return `${hours}h`;
	const days = Math.floor(hours / 24);
	if (days < 365) return `${days}d`;
	const years = Math.floor(days / 365);
	return `${years}y`;
}

export function formatHelmExactTime(timestamp: string | undefined, loc: AppLocale): string {
	const ms = parseHelmTimestamp(timestamp);
	if (ms === null) return '';
	try {
		return new Intl.DateTimeFormat(loc === 'en' ? 'en-US' : 'ru-RU', {
			dateStyle: 'medium',
			timeStyle: 'medium'
		}).format(new Date(ms));
	} catch {
		return new Date(ms).toISOString();
	}
}

export function matchesHelmSearch(release: HelmRelease, query: string): boolean {
	const q = query.trim().toLowerCase();
	if (!q) return true;
	const chart = (release.chart ?? '').toLowerCase();
	const chartVersion = (release.chartVersion ?? '').toLowerCase();
	const combinedChart = chart && chartVersion ? `${chart}-${chartVersion}` : chart || chartVersion;
	const appVersion = (release.appVersion ?? '').toLowerCase();
	const revision = Number.isFinite(release.revision) ? String(release.revision) : '';
	return (
		(release.name ?? '').toLowerCase().includes(q) ||
		(release.namespace ?? '').toLowerCase().includes(q) ||
		(release.status ?? '').toLowerCase().includes(q) ||
		combinedChart.includes(q) ||
		appVersion.includes(q) ||
		revision.includes(q)
	);
}

function compareText(a: string | undefined, b: string | undefined): number {
	return (a ?? '').localeCompare(b ?? '', undefined, { numeric: true, sensitivity: 'base' });
}

function compareNumbers(a: number, b: number, direction: HelmSortDirection): number {
	const validA = Number.isFinite(a);
	const validB = Number.isFinite(b);
	if (!validA && !validB) return 0;
	if (!validA) return 1;
	if (!validB) return -1;
	return direction === 'asc' ? a - b : b - a;
}

function compareTimestamps(
	a: string | undefined,
	b: string | undefined,
	direction: HelmSortDirection
): number {
	const ta = parseHelmTimestamp(a);
	const tb = parseHelmTimestamp(b);
	if (ta === null && tb === null) return 0;
	if (ta === null) return 1;
	if (tb === null) return -1;
	return direction === 'asc' ? ta - tb : tb - ta;
}

export function filterAndSortHelmReleases(
	items: readonly HelmRelease[],
	options: HelmFilterSortOptions
): HelmRelease[] {
	const { searchQuery, statusFilter, sortColumn, sortDirection } = options;
	const mult = sortDirection === 'asc' ? 1 : -1;

	const filtered = items.filter((item) => {
		if (statusFilter && getHelmStatusBucketId(item.status) !== statusFilter) {
			return false;
		}
		return matchesHelmSearch(item, searchQuery);
	});

	return [...filtered].sort((a, b) => {
		let cmp = 0;
		switch (sortColumn) {
			case 'name':
				cmp = compareText(a.name, b.name) * mult;
				break;
			case 'namespace':
				cmp = compareText(a.namespace, b.namespace) * mult;
				break;
			case 'status':
				cmp = compareText(a.status || 'unknown', b.status || 'unknown') * mult;
				break;
			case 'chart':
				cmp =
					(compareText(a.chart, b.chart) || compareText(a.chartVersion, b.chartVersion)) * mult;
				break;
			case 'revision':
				cmp = compareNumbers(a.revision, b.revision, sortDirection);
				break;
			case 'updated':
				cmp = compareTimestamps(a.updated, b.updated, sortDirection);
				break;
		}
		if (cmp !== 0) return cmp;
		return (
			compareText(a.namespace, b.namespace) ||
			compareText(a.name, b.name) ||
			compareNumbers(a.revision, b.revision, 'desc')
		);
	});
}

export function assignHelmRowKeys(items: readonly HelmRelease[]): HelmReleaseRow[] {
	const seen = new Map<string, number>();
	return items.map((release) => {
		const base = release.uid
			? release.uid
			: `${release.namespace}\0${release.name}\0rev:${Number.isFinite(release.revision) ? release.revision : 'na'}`;
		const count = seen.get(base) ?? 0;
		seen.set(base, count + 1);
		return {
			release,
			key: count === 0 ? base : `${base}#${count}`
		};
	});
}

export function normalizeHelmListResponse(
	res: { items?: HelmRelease[]; skipped?: number } | null | undefined
): { items: HelmRelease[]; skipped: number } {
	const items = Array.isArray(res?.items) ? res.items : [];
	const rawSkipped = res?.skipped;
	const skipped =
		typeof rawSkipped === 'number' && Number.isFinite(rawSkipped) && rawSkipped > 0
			? Math.floor(rawSkipped)
			: 0;
	return { items, skipped };
}

export function sanitizeNamespaceList(
	items: readonly { metadata?: { name?: string } }[]
): string[] {
	const unique = new Set<string>();
	for (const item of items) {
		const name = item?.metadata?.name?.trim();
		if (name) unique.add(name);
	}
	return Array.from(unique).sort((a, b) => a.localeCompare(b));
}

export function classifyHelmError(error: unknown): HelmErrorInfo {
	if (error instanceof ApiClientError) {
		const detail = error.message?.trim() || undefined;
		if (error.status === 403) {
			return { kind: 'forbidden', detail };
		}
		if (error.status === 401) {
			return { kind: 'unauthorized', detail };
		}
		if (error.code === 'TLS_ERROR') {
			return { kind: 'tls', detail };
		}
		if (error.code === 'UNREACHABLE') {
			return { kind: 'offline', detail };
		}
		if (error.status === 422 || error.code === 'LIMIT_EXCEEDED') {
			return { kind: 'limit', detail };
		}
		return { kind: 'error', detail };
	}
	if (error instanceof Error && error.message.trim()) {
		return { kind: 'error', detail: error.message.trim() };
	}
	return { kind: 'error' };
}
