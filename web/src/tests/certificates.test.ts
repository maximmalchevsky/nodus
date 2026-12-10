import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { SvelteMap } from 'svelte/reactivity';
import CertificateCalendar from '../lib/components/resources/CertificateCalendar.svelte';
import { api, ApiClientError } from '../lib/api/client';
import * as calendar from '../lib/api/certificates';

let target: HTMLDivElement;
let app: ReturnType<typeof mount> | undefined;
afterEach(async () => {
 if (app) await unmount(app);
 app = undefined;
 target?.remove();
 vi.restoreAllMocks();
});
async function paint() { flushSync(); await tick(); await Promise.resolve(); flushSync(); }
function mountCalendar(initialNs = 'default', onNamespaceChange?: (ns: string) => void) {
 const state = new SvelteMap([['ns', initialNs]]);
 target = document.createElement('div');
 document.body.append(target);
 app = mount(CertificateCalendar, {
  target,
  props: {
   clusterId: 'fixture',
   get namespace() { return state.get('ns') ?? 'default'; },
   onNamespaceChange: onNamespaceChange ?? ((ns: string) => { state.set('ns', ns); })
  }
 });
 return state;
}
function render(namespaces: string[] = [], initialNs = 'default') {
 vi.spyOn(api, 'getResourcesPage').mockResolvedValue({
  items: namespaces.map(name => ({ apiVersion: 'v1', kind: 'Namespace', metadata: { name }, status: { phase: 'Active' } })),
  resourceVersion: ''
 });
 return mountCalendar(initialNs);
}

it('sorts by known deadlines and uses an inclusive 30-day threshold', () => {
 const now = Date.parse('2027-01-01T00:00:00Z');
 expect(calendar.expiryState('2027-01-01T00:00:00Z', now)).toBe('expired');
 expect(calendar.expiryState('2027-01-31T00:00:00Z', now)).toBe('soon');
 expect(calendar.expiryState('2027-01-31T00:00:01Z', now)).toBe('valid');
 expect(calendar.expiryState('n/a', now)).toBe('unknown');
 expect(calendar.orderCertificates([
  {name:'missing',namespace:'apps',ingresses:[]},
  {name:'later',namespace:'apps',ingresses:[],notAfter:'2027-02-01T00:00:00Z'},
  {name:'first',namespace:'apps',ingresses:[],notAfter:'2027-01-01T00:00:00Z'}
 ]).map(row => row.name)).toEqual(['first','later','missing']);
});

it('aborts old namespace requests and retains dates with partial Ingress access', async () => {
 let finish!: (result: calendar.CertificateCalendar) => void;
 const pending = new Promise<calendar.CertificateCalendar>(resolve => { finish = resolve; });
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockReturnValueOnce(pending).mockResolvedValue({
  certificates: [{name:'new-certificate',namespace:'apps',ingresses:[],notAfter:'2027-01-01T00:00:00Z'}], ingressStatus:'forbidden'
 });
 render(); await paint();
 const input = target.querySelector('input')!;
 input.value = 'apps'; input.dispatchEvent(new Event('input', {bubbles:true}));
 target.querySelector('form')!.dispatchEvent(new SubmitEvent('submit', {bubbles:true,cancelable:true}));
 await paint();
 expect(get.mock.calls[0][2].aborted).toBe(true);
 expect(get.mock.calls[1][1]).toBe('apps');
 finish({certificates:[{name:'obsolete-certificate',namespace:'default',ingresses:[]}],ingressStatus:'complete'});
 await paint();
 expect(target.textContent).not.toContain('obsolete-certificate');
 expect(target.textContent).toContain('new-certificate');
 expect(target.textContent).toContain('Недостаточно прав на чтение Ingress');
 expect(target.querySelector('time')?.dateTime).toBe('2027-01-01T00:00:00Z');
});

it('distinguishes empty data from unavailable API on refresh', async () => {
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockResolvedValueOnce({certificates:[],ingressStatus:'complete'})
  .mockRejectedValueOnce(new ApiClientError(404,'CERTIFICATE_API_UNAVAILABLE','private upstream message'));
 render(); await paint();
 expect(target.textContent).toContain('нет сертификатов cert-manager');
 target.querySelector<HTMLButtonElement>('button[type="button"]')!.click(); await paint();
 expect(get).toHaveBeenCalledTimes(2);
 expect(target.textContent).toContain('API сертификатов cert-manager недоступен');
 expect(target.textContent).not.toContain('нет сертификатов cert-manager');
 expect(target.textContent).not.toContain('private upstream message');
});

it('shows all namespace options when default is selected, retains selection on refresh, and avoids datalist or wildcard', async () => {
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockResolvedValue({ certificates: [], ingressStatus: 'complete' });
 render(['default', 'apps', 'kube-system']);
 await paint();
 expect(target.querySelector('datalist')).toBeNull();
 const select = target.querySelector<HTMLSelectElement>('select#cert-namespace');
 expect(select).not.toBeNull();
 expect(select!.value).toBe('default');
 const values = Array.from(select!.options).map(o => o.value);
 expect(values).toEqual(['apps', 'default', 'kube-system', '__manual__']);
 expect(values).not.toContain('*');

 select!.value = 'apps';
 select!.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 expect(get).toHaveBeenLastCalledWith('fixture', 'apps', expect.any(AbortSignal));

 target.querySelector<HTMLButtonElement>('button[type="button"]')!.click();
 await paint();
 expect(select!.value).toBe('apps');
 expect(get).toHaveBeenLastCalledWith('fixture', 'apps', expect.any(AbortSignal));

 select!.value = '__manual__';
 select!.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 const input = target.querySelector<HTMLInputElement>('input#cert-namespace');
 expect(input).not.toBeNull();
 expect(document.activeElement).toBe(input);
 const callsBeforeInvalid = get.mock.calls.length;
 input!.value = '*';
 input!.dispatchEvent(new Event('input', { bubbles: true }));
 target.querySelector('form')!.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
 await paint();
 expect(get).toHaveBeenCalledTimes(callsBeforeInvalid);
 expect(target.textContent).toContain('Укажи один namespace в формате DNS-метки.');

 const backBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('button[type="button"]')).find(b => b.textContent?.includes('К списку'))!;
 backBtn.click();
 await paint();
 const selectAgain = target.querySelector<HTMLSelectElement>('select#cert-namespace');
 expect(selectAgain).not.toBeNull();
 expect(document.activeElement).toBe(selectAgain);
});

it('falls back to manual input on 403 namespace list and aborts stale namespace list requests', async () => {
 let rejectList!: (reason: unknown) => void;
 const pendingList = new Promise<never>((_, reject) => { rejectList = reject; });
 const listSpy = vi.spyOn(api, 'getResourcesPage').mockReturnValueOnce(pendingList as any);
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockResolvedValue({ certificates: [], ingressStatus: 'complete' });
 mountCalendar();
 await paint();
 const listSignal = listSpy.mock.calls[0][4]!;
 expect(listSignal.aborted).toBe(false);

 rejectList(new ApiClientError(403, 'FORBIDDEN', 'denied'));
 await paint();
 expect(target.querySelector('select#cert-namespace')).toBeNull();
 const input = target.querySelector<HTMLInputElement>('input#cert-namespace');
 expect(input).not.toBeNull();
 expect(target.textContent).toContain('(список недоступен: 403)');
 input!.value = 'apps';
 input!.dispatchEvent(new Event('input', { bubbles: true }));
 target.querySelector('form')!.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
 await paint();
 expect(get).toHaveBeenLastCalledWith('fixture', 'apps', expect.any(AbortSignal));

 if (app) await unmount(app);
 app = undefined;
 expect(listSignal.aborted).toBe(true);
});

it('resolves valid/invalid ns params and updates only ns while keeping query and hash', () => {
 expect(calendar.resolveCertificateNamespace(undefined)).toBe('default');
 expect(calendar.resolveCertificateNamespace(null)).toBe('default');
 expect(calendar.resolveCertificateNamespace('')).toBe('default');
 expect(calendar.resolveCertificateNamespace('*')).toBe('default');
 expect(calendar.resolveCertificateNamespace('Invalid_NS')).toBe('default');
 expect(calendar.resolveCertificateNamespace('monitoring')).toBe('monitoring');

 expect(
  calendar.withCertificateNamespaceUrl('http://localhost/c/fixture/certificates?foo=1&ns=default&bar=2#sec', 'monitoring')
 ).toBe('/c/fixture/certificates?foo=1&ns=monitoring&bar=2#sec');
});

it('supports controlled namespace prop without double fetches and keeps manual draft while editing or refreshing', async () => {
 vi.spyOn(api, 'getResourcesPage').mockResolvedValue({
  items: ['default', 'apps', 'monitoring'].map(name => ({ apiVersion: 'v1', kind: 'Namespace', metadata: { name }, status: { phase: 'Active' } })),
  resourceVersion: ''
 });
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockResolvedValue({ certificates: [], ingressStatus: 'complete' });
 const onNamespaceChange = vi.fn();
 target = document.createElement('div');
 document.body.append(target);
 app = mount(CertificateCalendar, {
  target,
  props: { clusterId: 'fixture', namespace: 'monitoring', onNamespaceChange }
 });
 await paint();

 expect(get).toHaveBeenCalledTimes(1);
 expect(get).toHaveBeenCalledWith('fixture', 'monitoring', expect.any(AbortSignal));

 const select = target.querySelector<HTMLSelectElement>('select#cert-namespace')!;
 expect(select.value).toBe('monitoring');
 select.value = 'apps';
 select.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 expect(onNamespaceChange).toHaveBeenCalledWith('apps');
 expect(get).toHaveBeenCalledTimes(1);

 select.value = '__manual__';
 select.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 const input = target.querySelector<HTMLInputElement>('input#cert-namespace')!;
 input.value = 'custom-ns';
 input.dispatchEvent(new Event('input', { bubbles: true }));
 target.querySelector<HTMLButtonElement>('button[type="button"]')!.click();
 await paint();
 expect(input.value).toBe('custom-ns');
 expect(onNamespaceChange).toHaveBeenCalledTimes(1);
 expect(get).toHaveBeenCalledTimes(2);
 expect(get).toHaveBeenLastCalledWith('fixture', 'monitoring', expect.any(AbortSignal));
});
