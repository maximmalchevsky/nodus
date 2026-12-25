import { get } from 'svelte/store';
import { ApiClientError, ensureSession, request } from './client';
import type { RawResource } from './types';
import { localeStore, tr, type AppLocale } from '../i18n';

export interface ForwardTarget { resource: 'pods' | 'services'; namespace: string; name: string; uid: string; port: number }
export interface ForwardPod { namespace: string; name: string; uid: string; port: number }
export interface ForwardSession { id: string; target: ForwardTarget; pod: ForwardPod; state: 'starting' | 'ready' | 'stopped' | 'failed'; localPort?: number; expiresAt: string; reason?: string }

const path = (cluster: string) => `/api/v1/clusters/${encodeURIComponent(cluster)}/port-forward`;
export const forwardPage = (cluster: string) => `/c/${encodeURIComponent(cluster)}/port-forward`;
export async function portForwardEnabled(signal?: AbortSignal) {
 return (await request<{ portForward?: boolean }>('/api/v1/capabilities', { signal })).portForward === true;
}
async function forwardRead<T>(url: string, signal: AbortSignal): Promise<T> {
 await ensureSession();
 try { return await request<T>(url, {signal}); }
 catch (error) {
  if (!(error instanceof ApiClientError) || error.status !== 401 || signal.aborted) throw error;
  await ensureSession(true);
  return request<T>(url, {signal});
 }
}
export async function listForwardSessions(cluster: string, signal: AbortSignal) {
 return (await forwardRead<{sessions: ForwardSession[]}>(`${path(cluster)}/sessions`,signal)).sessions;
}
export async function listForwardCandidates(cluster: string, target: ForwardTarget, signal: AbortSignal) {
 const q = new URLSearchParams({ namespace:target.namespace, name:target.name, uid:target.uid, port:String(target.port) });
 return (await forwardRead<{pods: ForwardPod[]}>(`${path(cluster)}/candidates?${q}`,signal)).pods;
}
export async function startForward(cluster: string, target: ForwardTarget, pod?: ForwardPod) {
 const token = await ensureSession(true);
 return request<ForwardSession>(`${path(cluster)}/sessions`, {
  method:'POST', headers:{'Content-Type':'application/json','X-CSRF-Token':token},
  body:JSON.stringify({...target, ...(pod ? {podName:pod.name,podUid:pod.uid} : {})})
 });
}
export async function stopForward(cluster: string, id: string) {
 const token = await ensureSession(true);
 return request<void>(`${path(cluster)}/sessions/${encodeURIComponent(id)}`, { method:'DELETE',headers:{'X-CSRF-Token':token} });
}

export function advertisedTCP(kind: string, resource: RawResource): number[] {
 const spec = resource.spec;
 if (!spec || !resource.metadata.uid || !resource.metadata.namespace || resource.metadata.deletionTimestamp) return [];
 const ports = new Set<number>();
 const add=(input:unknown,key:string)=>{
  if (!Array.isArray(input)) return;
  for (const item of input) {
   if (!item || typeof item !== 'object' || (item.protocol && item.protocol !== 'TCP')) continue;
   const port:unknown=item[key];
   if (typeof port==='number' && Number.isInteger(port) && port>0 && port<=65535) ports.add(port);
  }
 };
 if (kind==='pods' && resource.status?.phase==='Running' && Array.isArray(spec.containers)) {
  for (const container of spec.containers) add(container?.ports,'containerPort');
 }
 if (kind==='services' && (!spec.type || ['ClusterIP','NodePort','LoadBalancer'].includes(String(spec.type))) && spec.clusterIP && spec.clusterIP!=='None' && spec.selector && typeof spec.selector==='object' && Object.keys(spec.selector).length) add(spec.ports,'port');
 return [...ports].sort((a,b)=>a-b);
}

const reasons: Record<AppLocale, Record<string, string>> = {
 ru: {
  EXPIRED:'Срок сессии истёк', STOPPED:'Остановлено', START_TIMEOUT:'Истекло время запуска', CONNECTION_CLOSED:'Подключение закрыто',
  TARGET_CHANGED:'Цель изменилась или недоступна', KUBERNETES_UNAUTHORIZED:'Kubernetes не подтвердил подключение', KUBERNETES_FORBIDDEN:'Kubernetes запретил проброс', CLUSTER_PROTECTED:'Кластер защищён от изменений',
  UPGRADE_FAILED:'Kubernetes не открыл транспорт', TRANSPORT_CLOSED:'Транспорт закрылся', POOL_EXHAUSTED:'Свободных портов нет', PORT_FORWARD_POOL_EXHAUSTED:'Свободных портов нет'
 },
 en: {
  EXPIRED:'Session expired', STOPPED:'Stopped', START_TIMEOUT:'Start timeout reached', CONNECTION_CLOSED:'Connection closed',
  TARGET_CHANGED:'Target changed or unavailable', KUBERNETES_UNAUTHORIZED:'Kubernetes did not authenticate the connection', KUBERNETES_FORBIDDEN:'Kubernetes denied port forwarding', CLUSTER_PROTECTED:'Cluster is protected against changes',
  UPGRADE_FAILED:'Kubernetes failed to open transport', TRANSPORT_CLOSED:'Transport closed', POOL_EXHAUSTED:'No free ports left', PORT_FORWARD_POOL_EXHAUSTED:'No free ports left'
 }
};
export function forwardReason(code?: string, loc: AppLocale = get(localeStore)) {
 const dict = reasons[loc] ?? reasons.ru;
 return code ? dict[code] || tr(loc, 'Сессия завершилась', 'Session ended') : '';
}
export function forwardMessage(error: unknown, loc: AppLocale = get(localeStore)) {
 const dict = reasons[loc] ?? reasons.ru;
 if (error instanceof ApiClientError) {
  if (dict[error.code]) return dict[error.code];
  if (error.status===403) return tr(loc, 'Доступ запрещён или проброс выключен.', 'Access denied or port forwarding is disabled.');
  if (error.status===409) return tr(loc, 'Цель или подключение изменились. Открой актуальную карточку.', 'Target or connection changed. Open the current inspector.');
  if (error.status===404) return tr(loc, 'Подключение или сессия не найдены.', 'Cluster or session not found.');
 }
 return tr(loc, 'Не удалось выполнить запрос. Проверь список сессий перед повтором.', 'Request failed. Check the sessions list before retrying.');
}
