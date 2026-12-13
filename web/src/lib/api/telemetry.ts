import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export interface MetricValue { value: number; percent?: number }
export interface Usage { name?: string; cpu?: MetricValue; memory?: MetricValue }
export interface MetricsSample { timestamp: string; window: string; usage: Usage; containers?: Usage[]; partial: boolean }
export interface ResourceMetricsItem {
	name: string;
	namespace?: string;
	uid?: string;
	timestamp: string;
	window: string;
	usage: Usage;
	partial?: boolean;
	measuredContainers?: string[];
}
export interface ResourceMetricsList { available: boolean; items: ResourceMetricsItem[] }
export type LogDepth = 200 | 500 | 1000;
export interface LogSnapshot { text: string; truncated: boolean }

export function getMetrics(cluster: string, kind: 'pods' | 'nodes', namespace: string | undefined, name: string, uid: string, signal: AbortSignal): Promise<MetricsSample> {
 const target = (kind === 'pods' ? [kind, namespace ?? '', name] : [kind, name]).map(encodeURIComponent).join('/');
 return request(`/api/v1/clusters/${encodeURIComponent(cluster)}/telemetry/${target}?${new URLSearchParams({uid})}`, {signal});
}

export function getNodesMetrics(cluster: string, signal?: AbortSignal): Promise<ResourceMetricsList> {
 return request(`/api/v1/clusters/${encodeURIComponent(cluster)}/telemetry/nodes`, { signal });
}

export function getPodsMetrics(cluster: string, namespace: string | undefined, signal?: AbortSignal): Promise<ResourceMetricsList> {
 const qs = namespace && namespace !== '*' && namespace !== '_cluster'
  ? `?${new URLSearchParams({ namespace })}`
  : '';
 return request(`/api/v1/clusters/${encodeURIComponent(cluster)}/telemetry/pods${qs}`, { signal });
}

export function metricsTargetKey(namespace: string | undefined, name: string): string {
 return namespace ? `${namespace}/${name}` : name;
}

function trimDecimal(n: number, maxDecimals: number): string {
 return String(Number(n.toFixed(maxDecimals)));
}

export function formatCpu(v: MetricValue | undefined): string {
 if (v === undefined) return '—';
 if (v.value === 0) return '0m';
 if (v.value < 1) {
  const m = v.value * 1000;
  if (m < 0.1) return '<1m';
  if (m < 1) return `${trimDecimal(m, 1)}m`;
  return `${Math.round(m)}m`;
 }
 return `${trimDecimal(v.value, 2)} CPU`;
}

export function formatMemory(v: MetricValue | undefined): string {
 if (v === undefined) return '—';
 if (v.value === 0) return '0 MiB';
 if (v.value < 1024) {
  if (v.value < 0.1) return '<1 MiB';
  if (v.value < 1) return `${trimDecimal(v.value, 1)} MiB`;
  return `${Math.round(v.value)} MiB`;
 }
 if (v.value < 1024 * 1024) {
  return `${trimDecimal(v.value / 1024, 2)} GiB`;
 }
 return `${trimDecimal(v.value / (1024 * 1024), 2)} TiB`;
}

export function formatPercent(percent: number): string {
 return `${trimDecimal(percent, 1)}%`;
}

export function getPreviousLogs(cluster: string, namespace: string, name: string, uid: string, container: string, tailLines: LogDepth, signal: AbortSignal): Promise<LogSnapshot> {
 const target = [namespace, name].map(encodeURIComponent).join('/');
 return request(`/api/v1/clusters/${encodeURIComponent(cluster)}/telemetry/pods/${target}/previous-logs?${new URLSearchParams({uid, container, tailLines: String(tailLines)})}`, {signal});
}

const messages: Record<AppLocale, Record<string, string>> = {
 ru: {
  METRICS_API_MISSING: 'Resource Metrics API не установлен или не обслуживает эту версию.',
  METRICS_SAMPLE_MISSING: 'Для ресурса пока нет замера.',
  METRICS_UNAVAILABLE: 'Сервис метрик недоступен.',
  INVALID_METRICS: 'Сервис вернул некорректный замер.',
  PREVIOUS_LOGS_MISSING: 'Для этого контейнера нет логов предыдущего запуска.',
  PREVIOUS_LOGS_UNAVAILABLE: 'Не удалось прочитать логи предыдущего запуска.',
  RESOURCE_CHANGED: 'Объект был заменён. Откройте актуальную карточку.',
  NOT_FOUND: 'Объект не найден.',
  FORBIDDEN: 'Недостаточно прав Kubernetes для чтения.',
  UNAUTHORIZED: 'Kubernetes не подтвердил подключение.',
  LIMIT_EXCEEDED: 'Kubernetes ограничил частоту запросов.'
 },
 en: {
  METRICS_API_MISSING: 'Resource Metrics API is not installed or does not serve this version.',
  METRICS_SAMPLE_MISSING: 'No metrics sample is available for this resource yet.',
  METRICS_UNAVAILABLE: 'Metrics service is unavailable.',
  INVALID_METRICS: 'Metrics service returned an invalid sample.',
  PREVIOUS_LOGS_MISSING: 'No previous container run logs exist for this container.',
  PREVIOUS_LOGS_UNAVAILABLE: 'Failed to read previous run logs.',
  RESOURCE_CHANGED: 'Resource was replaced. Re-open the latest inspector.',
  NOT_FOUND: 'Resource not found.',
  FORBIDDEN: 'Insufficient Kubernetes permissions to read.',
  UNAUTHORIZED: 'Kubernetes did not authenticate the connection.',
  LIMIT_EXCEEDED: 'Kubernetes rate-limited the request.'
 }
};
export function telemetryMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
 const dict = messages[loc] ?? messages.ru;
 return error instanceof ApiClientError && dict[error.code]
  ? dict[error.code]
  : tr(loc, 'Не удалось получить данные. Попробуйте обновить.', 'Failed to fetch data. Try refreshing.');
}
