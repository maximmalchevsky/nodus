<script lang="ts">
 import type { RawResource } from '../../api/types';
 import { advertisedTCP, forwardMessage, forwardPage, listForwardCandidates, portForwardEnabled, startForward, type ForwardPod, type ForwardTarget } from '../../api/portForward';
 import { localeStore, tr } from '../../i18n';
 let { clusterId, kind, resource }: { clusterId: string; kind: 'pods' | 'services'; resource: RawResource } = $props();
 let loc=$derived($localeStore);
 let enabled=$state(false), open=$state(false), busy=$state(false), loading=$state(false), started=$state(false);
 let port=$state(''), podUid=$state(''), rawError=$state<unknown>(null), rawCandidatesError=$state<unknown>(null);
 let error=$derived(rawError ? forwardMessage(rawError, loc) : '');
 let candidatesError=$derived(rawCandidatesError ? forwardMessage(rawCandidatesError, loc) : '');
 let candidates=$state<ForwardPod[]>([]);
 const ports=$derived(advertisedTCP(kind,resource));
 const namespace=$derived(resource.metadata.namespace || '');
 const target=$derived<ForwardTarget | null>(port && namespace && resource.metadata.uid && ports.includes(Number(port)) ? {resource:kind,namespace,name:resource.metadata.name,uid:resource.metadata.uid,port:Number(port)} : null);
 const chosen=$derived(candidates.find(item=>item.uid===podUid));
 $effect(()=>{
  if (!ports.length) {enabled=false;return;}
  const controller=new AbortController();
  void portForwardEnabled(controller.signal).then(value=>{if(!controller.signal.aborted)enabled=value;}).catch(()=>{});
  return ()=>controller.abort();
 });
 $effect(()=>{
  const value=target;
  candidates=[]; podUid=''; rawCandidatesError=null; loading=false;
  if (kind!=='services' || !open || !value) return;
  const controller=new AbortController();loading=true;
  void listForwardCandidates(clusterId,value,controller.signal).then(items=>{
   if(!controller.signal.aborted)candidates=items;
  }).catch((e:unknown)=>{if(!controller.signal.aborted)rawCandidatesError=e;})
    .finally(()=>{if(!controller.signal.aborted)loading=false;});
  return ()=>controller.abort();
 });
 async function run() {
  const selected=target;
  if (busy || !selected || (kind==='services'&&!chosen)) return;
  busy=true;rawError=null;started=false;
  try { await startForward(clusterId,selected,kind==='services'?chosen:undefined); started=true; }
  catch (e) { rawError=e; }
  finally { busy=false; }
 }
</script>

{#if enabled && ports.length}
 <section class="forward-target" aria-label={tr(loc,'Локальный TCP-проброс','Local TCP port forward')}>
  <button type="button" class="hdr-btn" aria-expanded={open} onclick={()=>{open=!open;if(open && !port && ports.length===1)port=String(ports[0]);}}>Port-forward</button>
  <a class="detail-sub-link" href={forwardPage(clusterId)}>{tr(loc,'Сессии проброса','Forwarding sessions')}</a>
  {#if open}
   <p class="notice">{tr(loc,'Любое локальное приложение сможет подключиться к этому порту. TCP не требует входа в Nodus. Сессия живёт до часа, даже если закрыть вкладку.','Any local application will be able to connect to this port. TCP connections do not require Nodus authentication. The session lasts up to 1 hour even if you close this tab.')}</p>
   <div class="fields">
    <label>{tr(loc,'TCP-порт','TCP port')}
     <select class="select" bind:value={port} disabled={busy}><option value="">{tr(loc,'Выбери порт','Select port')}</option>{#each ports as value (value)}<option value={String(value)}>{value}</option>{/each}</select>
    </label>
    {#if kind==='services' && target}
     <label>Ready Pod
      <select class="select" value={podUid} onchange={(event)=>{podUid=event.currentTarget.value;}} disabled={loading||busy||candidates.length===0}>
       <option value="">{tr(loc,'Выбери Pod','Select Pod')}</option>
       {#each candidates as item (item.uid)}<option value={item.uid}>{item.name}:{item.port}</option>{/each}
      </select>
     </label>
    {/if}
    <button type="button" class="btn btn-primary" disabled={busy||!target||(kind==='services'&&!chosen)} onclick={run}>{busy?tr(loc,'Запускаем…','Starting…'):tr(loc,'Запустить проброс','Start forward')}</button>
   </div>
   <div aria-live="polite" class="forward-status">
    {#if loading}<span>{tr(loc,'Ищем Ready Pod…','Searching Ready Pods…')}</span>
    {:else if candidatesError}<span class="err">{candidatesError}</span>
    {:else if kind==='services' && target && !candidates.length}<span>{tr(loc,'Подходящих Ready Pod нет.','No matching Ready Pods found.')}</span>{/if}
    {#if error}<p class="err" role="alert">{error}</p>{/if}
    {#if started}
     <p>
      {#if loc==='en'}
       Start accepted. Local address will appear in <a class="detail-sub-link" href={forwardPage(clusterId)}>the sessions list</a> once the transport is ready.
      {:else}
       Запуск принят. Адрес появится в <a class="detail-sub-link" href={forwardPage(clusterId)}>списке сессий</a>, когда транспорт будет готов.
      {/if}
     </p>
    {/if}
   </div>
  {/if}
 </section>
{/if}

<style>
 .forward-target{padding:8px 16px;display:flex;gap:8px 12px;align-items:center;flex-wrap:wrap;flex-shrink:0;border-bottom:1px solid var(--border-subtle);font-size:12px}
 .notice,.fields,.forward-status{flex-basis:100%;margin:0}.notice{color:var(--text-muted);font-size:12px}.fields{display:flex;gap:8px 12px;align-items:end;flex-wrap:wrap}
 label{display:grid;gap:4px;font-size:12px;color:var(--text-muted)}
 select{height:28px;font-size:12px}
 .err{color:var(--status-error)}
 p{margin:4px 0}
</style>
