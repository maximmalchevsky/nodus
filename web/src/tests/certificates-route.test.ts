import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

const mocks = vi.hoisted(() => ({
 urlHref: 'http://localhost/c/fixture/certificates',
 historyStack: [] as string[],
 goto: vi.fn(),
 pageUrl: null as any,
 pageParams: { id: 'fixture' }
}));

vi.mock('$app/state', async () => {
 const { SvelteURL } = await import('svelte/reactivity');
 mocks.pageUrl = new SvelteURL(mocks.urlHref);
 return {
  page: {
   get params() {
    return mocks.pageParams;
   },
   get url() {
    return mocks.pageUrl;
   }
  }
 };
});

vi.mock('$app/navigation', () => ({
 goto: mocks.goto
}));

import RoutePage from '../routes/c/[id]/certificates/+page.svelte';
import { api } from '../lib/api/client';
import * as calendar from '../lib/api/certificates';

let target: HTMLDivElement;
let app: ReturnType<typeof mount> | undefined;

async function paint() {
 flushSync();
 await tick();
 await Promise.resolve();
 flushSync();
}

function resetMocks(initialUrl: string) {
 mocks.historyStack = [initialUrl];
 mocks.pageParams.id = 'fixture';
 mocks.pageUrl.href = initialUrl;
 mocks.goto.mockReset();
 mocks.goto.mockImplementation(async (next: string, opts?: { replace?: boolean }) => {
  const nextHref = new URL(next, 'http://localhost').href;
  if (!opts?.replace) {
   mocks.historyStack.push(nextHref);
  } else if (mocks.historyStack.length > 0) {
   mocks.historyStack[mocks.historyStack.length - 1] = nextHref;
  }
  mocks.pageUrl.href = nextHref;
 });
}

function mountRoute(initialUrl: string, namespaces = ['default', 'apps', 'monitoring']) {
 resetMocks(initialUrl);
 vi.spyOn(api, 'getResourcesPage').mockResolvedValue({
  items: namespaces.map(name => ({
   apiVersion: 'v1',
   kind: 'Namespace',
   metadata: { name },
   status: { phase: 'Active' }
  })),
  resourceVersion: ''
 });
 target = document.createElement('div');
 document.body.append(target);
 app = mount(RoutePage, { target });
}

afterEach(async () => {
 if (app) await unmount(app);
 app = undefined;
 target?.remove();
 vi.restoreAllMocks();
});

it('direct link with ns loads target namespace immediately without intermediate default fetch', async () => {
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockResolvedValue({
  certificates: [{ name: 'mon-cert', namespace: 'monitoring', ingresses: [] }],
  ingressStatus: 'complete'
 });

 mountRoute('http://localhost/c/fixture/certificates?ns=monitoring&view=all#anchor');
 await paint();

 expect(get).toHaveBeenCalledTimes(1);
 expect(get).toHaveBeenCalledWith('fixture', 'monitoring', expect.any(AbortSignal));
 expect(target.querySelector<HTMLSelectElement>('select#cert-namespace')!.value).toBe('monitoring');
 expect(target.textContent).toContain('mon-cert');
});

it('treats missing or invalid ns (including wildcard) as default and never requests invalid scope', async () => {
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockResolvedValue({
  certificates: [],
  ingressStatus: 'complete'
 });

 mountRoute('http://localhost/c/fixture/certificates?ns=*');
 await paint();
 expect(get).toHaveBeenCalledTimes(1);
 expect(get).toHaveBeenCalledWith('fixture', 'default', expect.any(AbortSignal));
 expect(target.querySelector<HTMLSelectElement>('select#cert-namespace')!.value).toBe('default');

 mocks.pageUrl.href = 'http://localhost/c/fixture/certificates?ns=Bad_NS';
 await paint();
 expect(get).toHaveBeenCalledTimes(1);
});

it('updates URL preserving other query and hash, pushes history for Back, and refreshes without history entry', async () => {
 const get = vi.spyOn(calendar, 'getCertificateCalendar').mockResolvedValue({
  certificates: [],
  ingressStatus: 'complete'
 });

 mountRoute('http://localhost/c/fixture/certificates?keep=yes#frag');
 await paint();
 expect(get).toHaveBeenCalledTimes(1);
 expect(get).toHaveBeenLastCalledWith('fixture', 'default', expect.any(AbortSignal));

 const select = target.querySelector<HTMLSelectElement>('select#cert-namespace')!;
 select.value = 'apps';
 select.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();

 expect(mocks.goto).toHaveBeenCalledTimes(1);
 expect(mocks.goto).toHaveBeenLastCalledWith('/c/fixture/certificates?keep=yes&ns=apps#frag', {
  replace: false,
  reset: false
 });
 expect(get).toHaveBeenCalledTimes(2);
 expect(get).toHaveBeenLastCalledWith('fixture', 'apps', expect.any(AbortSignal));

 select.value = '__manual__';
 select.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 const input = target.querySelector<HTMLInputElement>('input#cert-namespace')!;
 input.value = '*';
 input.dispatchEvent(new Event('input', { bubbles: true }));
 target.querySelector('form')!.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
 await paint();
 expect(mocks.goto).toHaveBeenCalledTimes(1);
 expect(get).toHaveBeenCalledTimes(2);

 input.value = 'monitoring';
 input.dispatchEvent(new Event('input', { bubbles: true }));
 target.querySelector('form')!.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
 await paint();
 expect(mocks.goto).toHaveBeenCalledTimes(2);
 expect(mocks.goto).toHaveBeenLastCalledWith('/c/fixture/certificates?keep=yes&ns=monitoring#frag', {
  replace: false,
  reset: false
 });
 expect(get).toHaveBeenCalledTimes(3);
 expect(get).toHaveBeenLastCalledWith('fixture', 'monitoring', expect.any(AbortSignal));

 const refreshBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('button[type="button"]'))
  .find(b => b.textContent === 'Обновить')!;
 refreshBtn.click();
 await paint();
 expect(mocks.goto).toHaveBeenCalledTimes(2);
 expect(get).toHaveBeenCalledTimes(4);
 expect(get).toHaveBeenLastCalledWith('fixture', 'monitoring', expect.any(AbortSignal));

 // Simulate browser Back to apps
 mocks.pageUrl.href = mocks.historyStack[1];
 await paint();
 expect(get).toHaveBeenCalledTimes(5);
 expect(get).toHaveBeenLastCalledWith('fixture', 'apps', expect.any(AbortSignal));
 expect(input.value).toBe('apps');
});

it('handles rapid consecutive selections without intermediate default fetch or resetting manual draft on refresh', async () => {
 let resolveApps!: (result: calendar.CertificateCalendar) => void;
 const appsPending = new Promise<calendar.CertificateCalendar>(resolve => { resolveApps = resolve; });
 const get = vi.spyOn(calendar, 'getCertificateCalendar')
  .mockResolvedValueOnce({ certificates: [], ingressStatus: 'complete' })
  .mockReturnValueOnce(appsPending)
  .mockResolvedValue({ certificates: [{ name: 'mon-cert', namespace: 'monitoring', ingresses: [] }], ingressStatus: 'complete' });

 mountRoute('http://localhost/c/fixture/certificates');
 await paint();
 const select = target.querySelector<HTMLSelectElement>('select#cert-namespace')!;
 select.value = 'apps';
 select.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 expect(get.mock.calls.map(c => c[1])).toEqual(['default', 'apps']);

 select.value = 'monitoring';
 select.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 expect(get.mock.calls[1][2].aborted).toBe(true);
 expect(get.mock.calls.map(c => c[1])).toEqual(['default', 'apps', 'monitoring']);

 resolveApps({ certificates: [{ name: 'stale-app-cert', namespace: 'apps', ingresses: [] }], ingressStatus: 'complete' });
 await paint();
 expect(target.textContent).toContain('mon-cert');
 expect(target.textContent).not.toContain('stale-app-cert');

 select.value = '__manual__';
 select.dispatchEvent(new Event('change', { bubbles: true }));
 await paint();
 const input = target.querySelector<HTMLInputElement>('input#cert-namespace')!;
 input.value = 'apps-draft';
 input.dispatchEvent(new Event('input', { bubbles: true }));
 Array.from(target.querySelectorAll<HTMLButtonElement>('button[type="button"]'))
  .find(b => b.textContent === 'Обновить')!.click();
 await paint();
 expect(input.value).toBe('apps-draft');
 expect(get.mock.calls.map(c => c[1])).toEqual(['default', 'apps', 'monitoring', 'monitoring']);
});
