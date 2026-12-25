import { mount, tick, unmount } from 'svelte';
import { expect, it, vi } from 'vitest';
import CustomResourceEditor from '../lib/components/resources/CustomResourceEditor.svelte';
import * as actions from '../lib/api/customResources';

it('previews integer input as a number and invalidates confirmation after edits', async () => {
 const preview = vi.spyOn(actions, 'previewCustomResource').mockResolvedValue({
  previewId: 'once', before: '', after: 'spec:\n  replicas: 3\n'
 });
 const target = document.createElement('div');
 document.body.append(target);
 const descriptor = {group:'example.test',version:'v1',resource:'widgets',kind:'Widget',namespaced:true,verbs:['create']};
 const schema = {properties:{spec:{required:['replicas'],properties:{replicas:{type:'integer'}}}}};
 const definition = {...descriptor,versions:[{name:'v1',served:true,storage:true,schema}]};
 const editor = mount(CustomResourceEditor, {target, props:{
  descriptor, definition, clusterId:'fixture', action:'create', namespace:'apps', onClose:vi.fn(), onDone:vi.fn()
 }});
 const set = (key:string,value:string)=>{
  const input = target.querySelector<HTMLInputElement>('input[id$="-'+key+'"]')!;
  input.value=value;
  input.dispatchEvent(new Event('input',{bubbles:true}));
 };
 try {
  await tick();
  set('name','sample');
  set('replicas','3');
  await tick();
  const buttons = target.querySelectorAll<HTMLButtonElement>('button.btn');
  const commit = buttons[buttons.length-1];
  expect(commit.disabled).toBe(true);
  buttons[buttons.length-2].click();
  await vi.waitFor(()=>expect(commit.disabled).toBe(false));
  const body = preview.mock.calls[0][2];
  expect(JSON.parse(body.yaml).spec.replicas).toBe(3);
  set('replicas','4');
  await tick();
  expect(commit.disabled).toBe(true);
 } finally {
  await unmount(editor);
  target.remove();
  vi.restoreAllMocks();
 }
});
