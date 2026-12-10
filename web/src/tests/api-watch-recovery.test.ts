import { flushSync, mount, tick, unmount } from 'svelte';
import { expect, it, vi } from 'vitest';
import Workbench from '../lib/components/resources/GenericResourceWorkbench.svelte';
import type { DiscoveredResource, GenericCollectionResponse } from '../lib/api/types';
import { WebSocketManager } from '../lib/api/websocket';
import * as transport from '../lib/api/discovery';
import * as sockets from '../lib/api/websocket';
import { api } from '../lib/api/client';

vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/c/fixture/api/recovery.test/v1/expiring?ns=apps') } }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

it('reloads once after a scoped overflow envelope, then subscribes from the fresh RV', async () => {
 const t = {group:'recovery.test',version:'v1',resource:'expiring'};
 const descriptor: DiscoveredResource = {...t,kind:'Expiring',namespaced:true,verbs:['get','list','watch']};
 const snapshot = (name: string, rv: string): GenericCollectionResponse => ({target:t,view:'metadata',columns:[],rows:[{metadata:{name,namespace:'apps',uid:name,resourceVersion:rv},cells:[]}],resourceVersion:rv});
 const manager = new WebSocketManager();
 const attach = vi.spyOn(manager,'subscribeAPIResources');
 vi.spyOn(manager,'connect').mockImplementation(()=>{});
 vi.spyOn(sockets,'getSharedWebSocket').mockReturnValue(manager);
 vi.spyOn(transport,'getDiscovery').mockResolvedValue({resources:[descriptor],fetchedAt:'',partial:false,failures:[]});
 vi.spyOn(api,'getAllResources').mockResolvedValue({items:[],resourceVersion:''});
 const list = vi.spyOn(transport,'getAllGeneric').mockResolvedValueOnce(snapshot('old-row','old-rv')).mockResolvedValue(snapshot('new-row','new-rv'));
 const target = document.createElement('div');document.body.append(target);
 const app = mount(Workbench,{target,props:{clusterId:'fixture',target:t}});
 const dispatch = (generation: number, group = t.group) => (manager as unknown as {handleMessage(data:string):void}).handleMessage(JSON.stringify({type:'resync-required',subscriptionId:attach.mock.results[0].value,generation,clusterId:'fixture',resource:t.resource,namespace:'apps',target:{...t,group},payload:{reason:'overflow'}}));
 try {
  await vi.waitFor(()=>expect(attach).toHaveBeenCalledTimes(1));
  flushSync();expect(target.textContent).toContain('old-row');
  dispatch(1,'other.test');dispatch(1);
  await vi.waitFor(()=>expect(attach).toHaveBeenCalledTimes(2),{timeout:2500});
  await tick();expect(list).toHaveBeenCalledTimes(2);
  expect(attach.mock.calls[1][0].resourceVersion).toBe('new-rv');
  expect(target.textContent).toContain('new-row');expect(target.textContent).not.toContain('old-row');
  dispatch(1);expect(list).toHaveBeenCalledTimes(2);
 } finally { await unmount(app); manager.dispose();target.remove();vi.restoreAllMocks(); }
});
