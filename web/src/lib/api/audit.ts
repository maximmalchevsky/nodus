import { ApiClientError, ensureSession, invalidateSession, request } from './client';
import { tr, type AppLocale } from '../i18n';

export type AuditOutcome = 'accepted' | 'failed' | 'unknown';

export interface AuditEntry {
	timestamp: number;
	action: string;
	resource: string;
	namespace: string;
	name: string;
	outcome: AuditOutcome;
	status: number;
}

export interface AuditListResponse {
	items: AuditEntry[];
}

export interface AuditFilter {
	query?: string;
	outcome?: 'all' | AuditOutcome;
}

function normalizeOutcome(raw: unknown): AuditOutcome {
	if (raw === 'accepted' || raw === 'failed' || raw === 'unknown') {
		return raw;
	}
	return 'unknown';
}

function normalizeEntry(raw: unknown): AuditEntry | null {
	if (!raw || typeof raw !== 'object') return null;
	const item = raw as Record<string, unknown>;
	const ts = typeof item.timestamp === 'number' && Number.isFinite(item.timestamp) ? item.timestamp : 0;
	const status = typeof item.status === 'number' && Number.isFinite(item.status) ? Math.trunc(item.status) : 0;
	return {
		timestamp: ts,
		action: typeof item.action === 'string' && item.action ? item.action : 'unknown',
		resource: typeof item.resource === 'string' ? item.resource : '',
		namespace: typeof item.namespace === 'string' ? item.namespace : '',
		name: typeof item.name === 'string' ? item.name : '',
		outcome: normalizeOutcome(item.outcome),
		status
	};
}

export async function getClusterAudit(
	clusterId: string,
	signal?: AbortSignal,
	retried = false
): Promise<AuditEntry[]> {
	if (!clusterId) return [];
	await ensureSession();
	const url = `/api/v1/clusters/${encodeURIComponent(clusterId)}/audit`;
	try {
		const res = await request<AuditListResponse>(url, { method: 'GET', signal });
		const rawItems = Array.isArray(res?.items) ? res.items : [];
		return rawItems.map(normalizeEntry).filter((entry): entry is AuditEntry => entry !== null);
	} catch (err) {
		if (
			!retried &&
			err instanceof ApiClientError &&
			err.status === 401 &&
			err.source === 'session'
		) {
			invalidateSession();
			await ensureSession(true);
			return getClusterAudit(clusterId, signal, true);
		}
		throw err;
	}
}

export function filterAuditEntries(entries: AuditEntry[], filter: AuditFilter): AuditEntry[] {
	const outcome = filter.outcome && filter.outcome !== 'all' ? filter.outcome : null;
	const tokens = (filter.query || '')
		.trim()
		.toLowerCase()
		.split(/\s+/)
		.filter(Boolean);

	return entries.filter((entry) => {
		if (outcome && entry.outcome !== outcome) return false;
		if (tokens.length === 0) return true;
		const hay = `${entry.action} ${entry.resource} ${entry.namespace} ${entry.name} ${entry.outcome} ${entry.status}`.toLowerCase();
		return tokens.every((tok) => hay.includes(tok));
	});
}

export function formatAuditOutcome(outcome: AuditOutcome, loc: AppLocale): string {
	switch (outcome) {
		case 'accepted':
			return tr(loc, 'Принято', 'Accepted');
		case 'failed':
			return tr(loc, 'Ошибка', 'Failed');
		default:
			return tr(loc, 'Неизвестно', 'Unknown');
	}
}

export function formatAuditTarget(entry: Pick<AuditEntry, 'namespace' | 'name'>): string {
	if (!entry.name && !entry.namespace) return '—';
	if (!entry.namespace || entry.namespace === '_cluster') return entry.name || '—';
	if (!entry.name) return entry.namespace;
	return `${entry.namespace}/${entry.name}`;
}

export function auditErrorMessage(err: unknown, loc: AppLocale): string {
	if (err instanceof ApiClientError) {
		if (err.status === 401) {
			return tr(loc, 'Сессия истекла. Обновите страницу и повторите попытку.', 'Session expired. Reload the page and try again.');
		}
		if (err.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection was not found.');
		}
		if (err.status === 503) {
			return tr(loc, 'Локальный журнал действий временно недоступен.', 'Local action journal is temporarily unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить локальный журнал действий.', 'Failed to load local action journal.');
}
