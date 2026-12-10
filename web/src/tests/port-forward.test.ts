import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import PortForwardTarget from '../lib/components/resources/PortForwardTarget.svelte';
import * as forward from '../lib/api/portForward';
import type { RawResource } from '../lib/api/types';

const svc: RawResource = {apiVersion:'v1',kind:'Service',metadata:{name:'echo',namespace:'apps',uid:'service'},spec:{type:'ClusterIP',clusterIP:'192.0.2.12',selector:{app:'echo'},ports:[{port:80},{port:81,protocol:'UDP'}]}};
const pod: forward.ForwardPod={name:'replica',namespace:'apps',uid:'replica-uid',port:8080};
let target: HTMLDivElement;
let instance: ReturnType<typeof mount>|undefined;
async function paint(){flushSync();await tick();await Promise.resolve();flushSync();}
function render(){target=document.createElement('div');document.body.append(target);instance=mount(PortForwardTarget,{target,props:{clusterId:'fixture',kind:'services',resource:svc}});}
afterEach(async()=>{if(instance)await unmount(instance);instance=undefined;target?.remove();vi.restoreAllMocks();});

it('filters UDP, terminating targets and unsupported Services',()=>{
 expect(forward.advertisedTCP('services',svc)).toEqual([80]);
 expect(forward.advertisedTCP('services',{...svc,spec:{...svc.spec,clusterIP:'None'}})).toEqual([]);
 expect(forward.advertisedTCP('services',{...svc,metadata:{...svc.metadata,deletionTimestamp:'now'}})).toEqual([]);
 const resource:RawResource={...svc,kind:'Pod',status:{phase:'Running'},spec:{containers:[{ports:[{containerPort:8080},{containerPort:53,protocol:'UDP'}]}],initContainers:[{ports:[{containerPort:8081}]}]}};
 expect(forward.advertisedTCP('pods',resource)).toEqual([8080]);
 expect(forward.advertisedTCP('pods',{...resource,status:{phase:'Pending'}})).toEqual([]);
});

it('does not expose a start control without the opt-in',async()=>{
 vi.spyOn(forward,'portForwardEnabled').mockResolvedValue(false);
 render();await paint();
 expect(target.querySelector('button')).toBeNull();
});

it('requires a deliberate Ready Pod choice and passes the exact identity',async()=>{
 vi.spyOn(forward,'portForwardEnabled').mockResolvedValue(true);
 const candidates=vi.spyOn(forward,'listForwardCandidates').mockResolvedValue([pod]);
 const start=vi.spyOn(forward,'startForward').mockResolvedValue({id:'new',target:{resource:'services',namespace:'apps',name:'echo',uid:'service',port:80},pod,state:'starting',expiresAt:'2027-01-01T00:00:00Z'});
 render();await paint();target.querySelector('button')!.click();await paint();
 const button=target.querySelector<HTMLButtonElement>('.fields button')!;
 expect(button.disabled).toBe(true);expect(candidates).toHaveBeenCalledOnce();
 const choice=target.querySelectorAll('select')[1];
 await vi.waitFor(()=>{expect(choice.disabled).toBe(false);expect(choice.options[1]?.value).toBe(pod.uid);});
 expect(choice.value).toBe('');
 choice.value=pod.uid;choice.dispatchEvent(new Event('change',{bubbles:true}));await paint();
 expect(button.disabled).toBe(false);button.click();await paint();
 expect(start).toHaveBeenCalledOnce();expect(start).toHaveBeenCalledWith('fixture',{resource:'services',namespace:'apps',name:'echo',uid:'service',port:80},pod);
 expect(target.textContent).toContain('Запуск принят');
});
