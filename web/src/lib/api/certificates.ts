import { ApiClientError, request } from './client';

export interface CertificateCondition {
 status: 'True' | 'False' | 'Unknown';
 observation: 'current' | 'stale' | 'unknown';
}

export interface CalendarCertificate {
 name: string;
 namespace: string;
 notAfter?: string;
 renewalTime?: string;
 ready?: CertificateCondition;
 issuing?: CertificateCondition;
 ingresses: string[];
}

export interface CertificateCalendar {
 certificates: CalendarCertificate[];
 ingressStatus: 'complete' | 'forbidden' | 'unavailable';
}

const VALID_NAMESPACE_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;

export function isValidCertificateNamespace(value: string): boolean {
 return VALID_NAMESPACE_RE.test(value);
}

export function resolveCertificateNamespace(value: string | null | undefined): string {
 const trimmed = value?.trim() ?? '';
 return VALID_NAMESPACE_RE.test(trimmed) ? trimmed : 'default';
}

export function withCertificateNamespaceUrl(currentUrl: { href: string } | string, nextNamespace: string): string {
 const url = new URL(typeof currentUrl === 'string' ? currentUrl : currentUrl.href);
 url.searchParams.set('ns', nextNamespace);
 return url.pathname + url.search + url.hash;
}

export function getCertificateCalendar(clusterId: string, namespace: string, signal: AbortSignal): Promise<CertificateCalendar> {
 return request(`/api/v1/clusters/${encodeURIComponent(clusterId)}/certificates?${new URLSearchParams({ namespace })}`, { signal });
}

export function calendarError(error: unknown): string {
 if (error instanceof ApiClientError) {
  if (error.code === 'CERTIFICATE_API_UNAVAILABLE') return 'API сертификатов cert-manager недоступен для этого namespace.';
  if (error.status === 403) return 'Недостаточно прав Kubernetes для чтения сертификатов.';
  if (error.status === 401) return 'Kubernetes не подтвердил подключение.';
  if (error.status === 422) return 'В namespace больше объектов, чем календарь может показать.';
 }
 return 'Не удалось загрузить сертификаты. Попробуйте обновить.';
}

const thirtyDays = 30 * 24 * 60 * 60 * 1000;
function timestamp(date?: string): number {
 const value = date ? Date.parse(date) : NaN;
 return Number.isFinite(value) ? value : Infinity;
}

export function expiryState(date: string | undefined, now: number): 'expired' | 'soon' | 'valid' | 'unknown' {
 const time = timestamp(date);
 if (!Number.isFinite(time)) return 'unknown';
 if (time <= now) return 'expired';
 return time - now <= thirtyDays ? 'soon' : 'valid';
}

export function orderCertificates(rows: CalendarCertificate[]): CalendarCertificate[] {
 return [...rows].sort((a, b) => timestamp(a.notAfter) - timestamp(b.notAfter) || a.name.localeCompare(b.name));
}
