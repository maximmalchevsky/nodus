import { ApiClientError, request } from './client';

export interface MetricValue { value: number; percent?: number }
export interface Usage { name?: string; cpu?: MetricValue; memory?: MetricValue }
export interface MetricsSample { timestamp: string; window: string; usage: Usage; containers?: Usage[]; partial: boolean }
export type LogDepth = 200 | 500 | 1000;
export interface LogSnapshot { text: string; truncated: boolean }

export function getMetrics(cluster: string, kind: 'pods' | 'nodes', namespace: string | undefined, name: string, uid: string, signal: AbortSignal): Promise<MetricsSample> {
 const target = (kind === 'pods' ? [kind, namespace ?? '', name] : [kind, name]).map(encodeURIComponent).join('/');
 return request(`/api/v1/clusters/${encodeURIComponent(cluster)}/telemetry/${target}?${new URLSearchParams({uid})}`, {signal});
}

export function getPreviousLogs(cluster: string, namespace: string, name: string, uid: string, container: string, tailLines: LogDepth, signal: AbortSignal): Promise<LogSnapshot> {
 const target = [namespace, name].map(encodeURIComponent).join('/');
 return request(`/api/v1/clusters/${encodeURIComponent(cluster)}/telemetry/pods/${target}/previous-logs?${new URLSearchParams({uid, container, tailLines: String(tailLines)})}`, {signal});
}

const messages: Record<string,string> = {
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
};
export function telemetryMessage(error: unknown): string {
 return error instanceof ApiClientError && messages[error.code] ? messages[error.code] : 'Не удалось получить данные. Попробуйте обновить.';
}
