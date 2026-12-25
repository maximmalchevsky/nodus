import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type LokiRange = '15m' | '1h' | '6h' | '24h';
export type LokiLimit = 100 | 200 | 500;

export const LOKI_RANGES: readonly LokiRange[] = ['15m', '1h', '6h', '24h'];
export const LOKI_LIMITS: readonly LokiLimit[] = [100, 200, 500];
export const LOKI_TEXT_MAX_BYTES = 256;
export const LOKI_MAX_HIGHLIGHTS_PER_LINE = 32;

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const DNS_SUBDOMAIN_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;
// eslint-disable-next-line no-control-regex
const CONTROL_CHAR_RE = /[\x00-\x1f\x7f-\x9f]/;

export interface LokiSearchRequest {
	namespace: string;
	pod?: string;
	container?: string;
	text?: string;
	range: LokiRange;
	limit: LokiLimit;
}

export interface LokiLogEntry {
	time: number;
	pod: string;
	container: string;
	line: string;
}

export interface LokiSearchResult {
	source: 'loki';
	start: number;
	end: number;
	truncated: boolean;
	entries: LokiLogEntry[];
}

export interface HighlightSegment {
	text: string;
	match: boolean;
}

export function utf8ByteLength(text: string): number {
	return new TextEncoder().encode(text).length;
}

export function isValidNamespace(value: string): boolean {
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

export function isValidPodName(value: string): boolean {
	return value.length >= 1 && value.length <= 253 && DNS_SUBDOMAIN_RE.test(value);
}

export function isValidContainerName(value: string): boolean {
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

export function validateLokiSearchInput(
	input: {
		namespace: string;
		pod?: string;
		container?: string;
		text?: string;
		range: LokiRange;
		limit: LokiLimit;
	},
	loc: AppLocale = get(localeStore)
): { payload: LokiSearchRequest; error?: undefined } | { payload?: undefined; error: string } {
	const namespace = input.namespace.trim();
	if (!namespace || namespace === '*' || namespace === '_cluster' || !isValidNamespace(namespace)) {
		return {
			error: tr(
				loc,
				'Укажите один корректный namespace (без *).',
				'Enter a single valid namespace (no *).'
			)
		};
	}

	const pod = input.pod?.trim() ?? '';
	if (pod && !isValidPodName(pod)) {
		return {
			error: tr(
				loc,
				'Некорректное имя pod (DNS-1123).',
				'Invalid pod name (DNS-1123).'
			)
		};
	}

	const container = input.container?.trim() ?? '';
	if (container && !isValidContainerName(container)) {
		return {
			error: tr(
				loc,
				'Некорректное имя контейнера (DNS-1123).',
				'Invalid container name (DNS-1123).'
			)
		};
	}

	const text = input.text ?? '';
	if (text.length > 0) {
		if (CONTROL_CHAR_RE.test(text)) {
			return {
				error: tr(
					loc,
					'Текст поиска не должен содержать управляющие символы.',
					'Search text must not contain control characters.'
				)
			};
		}
		if (utf8ByteLength(text) > LOKI_TEXT_MAX_BYTES) {
			return {
				error: tr(
					loc,
					`Текст поиска превышает ${LOKI_TEXT_MAX_BYTES} байт UTF-8.`,
					`Search text exceeds ${LOKI_TEXT_MAX_BYTES} UTF-8 bytes.`
				)
			};
		}
	}

	if (!LOKI_RANGES.includes(input.range)) {
		return {
			error: tr(loc, 'Недопустимый период поиска.', 'Invalid search time range.')
		};
	}
	if (!LOKI_LIMITS.includes(input.limit)) {
		return {
			error: tr(loc, 'Недопустимый лимит записей.', 'Invalid result limit.')
		};
	}

	const payload: LokiSearchRequest = {
		namespace,
		range: input.range,
		limit: input.limit
	};
	if (pod) payload.pod = pod;
	if (container) payload.container = container;
	if (text.length > 0) payload.text = text;
	return { payload };
}

function invalidLogs(): ApiClientError {
	return new ApiClientError(502, 'INVALID_LOGS', 'Invalid Loki log search response');
}

export function validateLokiSearchResult(raw: unknown, expectedLimit: LokiLimit): LokiSearchResult {
	if (!raw || typeof raw !== 'object') throw invalidLogs();
	const data = raw as Record<string, unknown>;
	if (data.source !== 'loki') throw invalidLogs();
	if (
		typeof data.start !== 'number' ||
		typeof data.end !== 'number' ||
		!Number.isSafeInteger(data.start) ||
		!Number.isSafeInteger(data.end) ||
		data.start < 0 ||
		data.end <= data.start
	) {
		throw invalidLogs();
	}
	if (typeof data.truncated !== 'boolean' || !Array.isArray(data.entries)) {
		throw invalidLogs();
	}
	if (data.entries.length > expectedLimit) {
		throw invalidLogs();
	}

	const entries: LokiLogEntry[] = [];
	let prevTime = Infinity;
	for (const item of data.entries) {
		if (!item || typeof item !== 'object') throw invalidLogs();
		const e = item as Record<string, unknown>;
		if (
			typeof e.time !== 'number' ||
			!Number.isSafeInteger(e.time) ||
			e.time < data.start ||
			e.time >= data.end ||
			e.time > prevTime
		) {
			throw invalidLogs();
		}
		if (typeof e.pod !== 'string' || typeof e.container !== 'string' || typeof e.line !== 'string') {
			throw invalidLogs();
		}
		entries.push({ time: e.time, pod: e.pod, container: e.container, line: e.line });
		prevTime = e.time;
	}

	return {
		source: 'loki',
		start: data.start,
		end: data.end,
		truncated: data.truncated,
		entries
	};
}

export async function searchLokiLogs(
	clusterId: string,
	payload: LokiSearchRequest,
	signal: AbortSignal
): Promise<LokiSearchResult> {
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/logs/search`,
		{
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify(payload),
			signal
		},
		true
	);
	return validateLokiSearchResult(raw, payload.limit);
}

export function splitLiteralMatches(
	line: string,
	needle: string,
	maxHighlights = LOKI_MAX_HIGHLIGHTS_PER_LINE
): HighlightSegment[] {
	if (!needle || maxHighlights <= 0) return [{ text: line, match: false }];
	const segments: HighlightSegment[] = [];
	let pos = 0;
	let count = 0;
	while (pos < line.length && count < maxHighlights) {
		const idx = line.indexOf(needle, pos);
		if (idx === -1) break;
		if (idx > pos) {
			segments.push({ text: line.slice(pos, idx), match: false });
		}
		segments.push({ text: needle, match: true });
		pos = idx + needle.length;
		count++;
	}
	if (pos < line.length) {
		segments.push({ text: line.slice(pos), match: false });
	}
	return segments.length > 0 ? segments : [{ text: line, match: false }];
}

export function lokiErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(
				loc,
				'Некорректные параметры поиска. Проверьте namespace, фильтры и текст.',
				'Invalid search parameters. Check namespace, filters, and text.'
			);
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Доступ запрещён: Loki отключён или недостаточно прав pods/log в этом namespace.',
				'Access denied: Loki is disabled or pods/log permission is missing in this namespace.'
			);
		}
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(
				loc,
				'Kubernetes не подтвердил подключение.',
				'Kubernetes did not authenticate the connection.'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(
				loc,
				'Кластер или сервис Loki не найден.',
				'Cluster or Loki service not found.'
			);
		}
		if (error.code === 'LIMIT_EXCEEDED' || error.status === 429) {
			return tr(
				loc,
				'Превышен лимит запросов к Loki. Повторите позже.',
				'Loki request limit exceeded. Try again later.'
			);
		}
		if (error.code === 'INVALID_LOGS') {
			return tr(
				loc,
				'Loki вернул некорректный формат логов.',
				'Loki returned an invalid log response.'
			);
		}
		if (
			error.code === 'LOKI_UNAVAILABLE' ||
			error.code === 'UNREACHABLE' ||
			error.status === 502 ||
			error.status === 503 ||
			error.status === 504 ||
			error.status === 0
		) {
			return tr(
				loc,
				'Сервис Loki сейчас недоступен.',
				'Loki service is currently unavailable.'
			);
		}
	}
	return tr(
		loc,
		'Не удалось выполнить поиск по логам.',
		'Failed to search logs.'
	);
}
