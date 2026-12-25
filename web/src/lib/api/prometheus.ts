import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type PrometheusRange = '1h' | '6h' | '24h';
export const PROMETHEUS_RANGES: readonly PrometheusRange[] = ['1h', '6h', '24h'];
export const PROMETHEUS_MAX_POINTS = 145;

export interface PrometheusPoint {
	time: number;
	cpu?: number;
	memory?: number;
}

export interface PrometheusHistory {
	source: 'prometheus';
	range: PrometheusRange;
	start: number;
	end: number;
	step: number;
	points: PrometheusPoint[];
	partial: boolean;
}

function invalidHistory(): ApiClientError {
	return new ApiClientError(502, 'INVALID_METRICS', 'Invalid Prometheus history response');
}

function isValidOptionalMetric(value: unknown): value is number | undefined {
	return value === undefined || (typeof value === 'number' && Number.isFinite(value) && value >= 0);
}

export function validatePrometheusHistory(raw: unknown, expectedRange: PrometheusRange): PrometheusHistory {
	if (!raw || typeof raw !== 'object') throw invalidHistory();
	const data = raw as Record<string, unknown>;
	if (data.source !== 'prometheus' || data.range !== expectedRange) throw invalidHistory();
	if (
		typeof data.start !== 'number' ||
		typeof data.end !== 'number' ||
		typeof data.step !== 'number' ||
		!Number.isSafeInteger(data.start) ||
		!Number.isSafeInteger(data.end) ||
		!Number.isSafeInteger(data.step) ||
		data.start < 0 ||
		data.end <= data.start ||
		data.step <= 0
	) {
		throw invalidHistory();
	}
	if (!Array.isArray(data.points) || data.points.length > PROMETHEUS_MAX_POINTS || typeof data.partial !== 'boolean') {
		throw invalidHistory();
	}

	const start = data.start;
	const end = data.end;
	const step = data.step;
	const points: PrometheusPoint[] = [];
	let prevTime = -Infinity;
	for (const item of data.points) {
		if (!item || typeof item !== 'object') throw invalidHistory();
		const p = item as Record<string, unknown>;
		if (
			typeof p.time !== 'number' ||
			!Number.isSafeInteger(p.time) ||
			p.time < start ||
			p.time > end ||
			p.time <= prevTime ||
			(p.time - start) % step !== 0
		) {
			throw invalidHistory();
		}
		if (!isValidOptionalMetric(p.cpu) || !isValidOptionalMetric(p.memory)) {
			throw invalidHistory();
		}
		if (p.cpu === undefined && p.memory === undefined) {
			throw invalidHistory();
		}
		const clean: PrometheusPoint = { time: p.time };
		if (p.cpu !== undefined) clean.cpu = p.cpu;
		if (p.memory !== undefined) clean.memory = p.memory;
		points.push(clean);
		prevTime = p.time;
	}

	return {
		source: 'prometheus',
		range: expectedRange,
		start,
		end,
		step,
		points,
		partial: data.partial
	};
}

export async function getPrometheusHistory(
	cluster: string,
	kind: 'pods' | 'nodes',
	namespace: string | undefined,
	name: string,
	uid: string,
	range: PrometheusRange,
	signal: AbortSignal
): Promise<PrometheusHistory> {
	const target = (kind === 'pods' ? [kind, namespace ?? '', name] : [kind, name])
		.map(encodeURIComponent)
		.join('/');
	const query = new URLSearchParams({ uid, range });
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(cluster)}/telemetry/${target}/history?${query}`,
		{ signal }
	);
	return validatePrometheusHistory(raw, range);
}

export function prometheusErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения истории Prometheus.',
				'Insufficient Kubernetes permissions to read Prometheus history.'
			);
		}
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(
				loc,
				'Kubernetes не подтвердил подключение.',
				'Kubernetes did not authenticate the connection.'
			);
		}
		if (error.code === 'RESOURCE_CHANGED' || error.status === 409) {
			return tr(
				loc,
				'Объект был заменён. Откройте актуальную карточку.',
				'Resource was replaced. Re-open the latest inspector.'
			);
		}
		if (error.code === 'LIMIT_EXCEEDED' || error.status === 429) {
			return tr(
				loc,
				'Превышен лимит запросов к Prometheus.',
				'Prometheus request rate limit exceeded.'
			);
		}
		if (error.code === 'INVALID_METRICS') {
			return tr(
				loc,
				'Prometheus вернул некорректные исторические данные.',
				'Prometheus returned invalid historical data.'
			);
		}
		if (error.code === 'PROMETHEUS_DISABLED') {
			return tr(
				loc,
				'История Prometheus отключена на сервере.',
				'Prometheus history is disabled on the server.'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(
				loc,
				'Ресурс или сервис Prometheus не найден.',
				'Resource or Prometheus service not found.'
			);
		}
		if (
			error.code === 'PROMETHEUS_UNAVAILABLE' ||
			error.code === 'METRICS_UNAVAILABLE' ||
			error.code === 'UNREACHABLE' ||
			error.status === 502 ||
			error.status === 503 ||
			error.status === 504 ||
			error.status === 0
		) {
			return tr(
				loc,
				'История Prometheus сейчас недоступна.',
				'Prometheus history is currently unavailable.'
			);
		}
	}
	return tr(
		loc,
		'Не удалось загрузить историю Prometheus.',
		'Failed to load Prometheus history.'
	);
}
