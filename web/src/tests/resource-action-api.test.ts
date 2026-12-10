import { afterEach, expect, it, vi } from 'vitest';
import { invalidateSession, setStoredCsrfToken } from '../lib/api/client';
import { commitResourceAction, previewResourceAction, type ResourceActionIntent } from '../lib/api/resourceActions';

const intent: ResourceActionIntent = {action:'scale',resource:'deployments',namespace:'apps',name:'demo',replicas:2};
const json = (value: unknown, status=200) => new Response(JSON.stringify(value), {status,headers:{'Content-Type':'application/json'}});
afterEach(()=>{invalidateSession();vi.unstubAllGlobals();});

it('refreshes the session for a new preview before posting', async()=>{
 setStoredCsrfToken('previous-test-token');
 const fetch=vi.fn().mockResolvedValueOnce(json({csrfToken:'fixture-token'})).mockResolvedValueOnce(json({previewId:'fixture'}));
 vi.stubGlobal('fetch',fetch);
 await previewResourceAction('fixture',intent);
 expect(fetch).toHaveBeenCalledTimes(2);
 expect(fetch.mock.calls[0][0]).toBe('/api/v1/session');
 expect(new Headers(fetch.mock.calls[1][1].headers).get('X-CSRF-Token')).toBe('fixture-token');
});

it.each([[401,'UNAUTHORIZED'],[403,'FORBIDDEN'],[400,'INVALID_REQUEST']])('never retries commit on HTTP %d', async(status,code)=>{
 setStoredCsrfToken('fixture-token');
 const fetch=vi.fn().mockResolvedValue(json({error:{message:'fixture failure',code}},status));
 vi.stubGlobal('fetch',fetch);
 await expect(commitResourceAction('fixture','preview-id',intent)).rejects.toMatchObject({status,code});
 expect(fetch).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('/resource-actions/commit'),expect.objectContaining({method:'POST'}));
});
