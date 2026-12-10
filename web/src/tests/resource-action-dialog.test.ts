import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Dialog from '../lib/components/resources/ResourceActionDialog.svelte';
import { ApiClientError } from '../lib/api/client';
import * as actions from '../lib/api/resourceActions';

const response = () => ({previewId:'first',expiresAt:new Date(Date.now()+60000).toISOString(),target:{clusterId:'fixture',resource:'configmaps' as const,kind:'ConfigMap',namespace:'apps',name:'demo'},effect:'fixture',before:{data:{change:'old'}},after:{data:{change:'new'}}});
let view: ReturnType<typeof mount> | undefined;
let host: HTMLDivElement;
async function paint() { flushSync(); await tick(); flushSync(); }
async function open(action: actions.ActionKind) {
 vi.spyOn(HTMLDialogElement.prototype, 'showModal').mockImplementation(function (this: HTMLDialogElement) {this.open = true;});
 host=document.createElement('div');document.body.append(host);
 view=mount(Dialog,{target:host,props:{action,resource:'configmaps',kind:'ConfigMap',apiVersion:'v1',clusterId:'fixture',target:{namespace:'apps',name:'demo',uid:'fixture-uid'},onAccepted:vi.fn(),onClose:vi.fn(),onReload:vi.fn()}});
 await paint();
}
function input(selector:string,value:string) { const field=host.querySelector<HTMLInputElement | HTMLTextAreaElement>(selector)!;field.value=value;field.dispatchEvent(new Event('input',{bubbles:true}));flushSync(); }
async function submit() { host.querySelector('form')!.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}));await paint(); }
afterEach(async()=>{if(view)await unmount(view);view=undefined;host?.remove();vi.restoreAllMocks();});

it('requires the exact name and sends the selected UID',async()=>{
 vi.spyOn(actions,'previewResourceAction').mockResolvedValue(response());
 const commit=vi.spyOn(actions,'commitResourceAction').mockResolvedValue({accepted:true});
 await open('delete');await submit();input('[name=typedName]','demo ');await submit();expect(commit).not.toHaveBeenCalled();
 input('[name=typedName]','demo');await submit();expect(commit).toHaveBeenCalledWith('fixture','first',expect.objectContaining({action:'delete',expectedUid:'fixture-uid'}),'demo');
});
it('keeps the edit draft but discards the confirmation on conflict',async()=>{
 const preview=vi.spyOn(actions,'previewResourceAction').mockResolvedValue(response());
 const commit=vi.spyOn(actions,'commitResourceAction').mockRejectedValue(new ApiClientError(409,'RESOURCE_CHANGED','fixture conflict'));
 await open('edit');input('[name=yaml]','data: {change: new}');await submit();expect(host.textContent).toContain('old');await submit();
 expect(host.textContent).toContain('новый предпросмотр');expect(host.querySelector<HTMLTextAreaElement>('[name=yaml]')?.value).toBe('data: {change: new}');
 await submit();expect(preview).toHaveBeenCalledTimes(2);expect(commit).toHaveBeenCalledTimes(1);
});
it('does not offer resubmission after an unknown result',async()=>{
 const preview=vi.spyOn(actions,'previewResourceAction').mockResolvedValue(response());
 const commit=vi.spyOn(actions,'commitResourceAction').mockRejectedValue(new ApiClientError(502,'OUTCOME_UNKNOWN','fixture'));
 await open('delete');await submit();input('[name=typedName]','demo');await submit();
 expect(host.textContent).toContain('Результат записи неизвестен');expect(host.querySelector('button[type=submit]')).toBeNull();
 await submit();expect(commit).toHaveBeenCalledTimes(1);expect(preview).toHaveBeenCalledTimes(1);
});
