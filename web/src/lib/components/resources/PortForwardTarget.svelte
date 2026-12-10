<script lang="ts">
 import type { RawResource } from '../../api/types';
 import { advertisedTCP, forwardMessage, forwardPage, listForwardCandidates, portForwardEnabled, startForward, type ForwardPod, type ForwardTarget } from '../../api/portForward';
 let { clusterId, kind, resource }: { clusterId: string; kind: 'pods' | 'services'; resource: RawResource } = $props();
 let enabled=$state(false), open=$state(false), busy=$state(false), loading=$state(false), started=$state(false);
 let port=$state(''), podUid=$state(''), error=$state(''), candidatesError=$state('');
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
  candidates=[]; podUid=''; candidatesError=''; loading=false;
  if (kind!=='services' || !open || !value) return;
  const controller=new AbortController();loading=true;
  void listForwardCandidates(clusterId,value,controller.signal).then(items=>{
   if(!controller.signal.aborted)candidates=items;
  }).catch((e:unknown)=>{if(!controller.signal.aborted)candidatesError=forwardMessage(e);})
    .finally(()=>{if(!controller.signal.aborted)loading=false;});
  return ()=>controller.abort();
 });
 async function run() {
  const selected=target;
  if (busy || !selected || (kind==='services'&&!chosen)) return;
  busy=true;error='';started=false;
  try { await startForward(clusterId,selected,kind==='services'?chosen:undefined); started=true; }
  catch (e) { error=forwardMessage(e); }
  finally { busy=false; }
 }
</script>

{#if enabled && ports.length}
 <section class="forward-target" aria-label="Локальный TCP-проброс">
  <button type="button" aria-expanded={open} onclick={()=>{open=!open;if(open && !port && ports.length===1)port=String(ports[0]);}}>Port-forward</button>
  <a href={forwardPage(clusterId)}>Сессии проброса</a>
  {#if open}
   <p class="notice">Любое локальное приложение сможет подключиться к этому порту. TCP не требует входа в Nodus. Сессия живёт до часа, даже если закрыть вкладку.</p>
   <div class="fields">
    <label>TCP-порт
     <select bind:value={port} disabled={busy}><option value="">Выбери порт</option>{#each ports as value (value)}<option value={String(value)}>{value}</option>{/each}</select>
    </label>
    {#if kind==='services' && target}
     <label>Ready Pod
      <select value={podUid} onchange={(event)=>{podUid=event.currentTarget.value;}} disabled={loading||busy||candidates.length===0}>
       <option value="">Выбери Pod</option>
       {#each candidates as item (item.uid)}<option value={item.uid}>{item.name}:{item.port}</option>{/each}
      </select>
     </label>
    {/if}
    <button type="button" disabled={busy||!target||(kind==='services'&&!chosen)} onclick={run}>{busy?'Запускаем…':'Запустить проброс'}</button>
   </div>
   <div aria-live="polite">
    {#if loading}<span>Ищем Ready Pod…</span>
    {:else if candidatesError}<span>{candidatesError}</span>
    {:else if kind==='services' && target && !candidates.length}<span>Подходящих Ready Pod нет.</span>{/if}
    {#if error}<p role="alert">{error}</p>{/if}
    {#if started}<p>Запуск принят. Адрес появится в <a href={forwardPage(clusterId)}>списке сессий</a>, когда транспорт будет готов.</p>{/if}
   </div>
  {/if}
 </section>
{/if}

<style>
 .forward-target{padding:8px 14px;display:flex;gap:8px 12px;align-items:center;flex-wrap:wrap;flex-shrink:0;border-top:1px solid var(--border-subtle)}
 .notice,.fields{flex-basis:100%;margin:0}.notice{color:var(--text-muted);font-size:.85rem}.fields{display:flex;gap:8px;align-items:end;flex-wrap:wrap}
 label{display:grid;gap:4px}button,select{font:inherit;color:var(--text);background:var(--bg-surface);border:1px solid var(--border);border-radius:5px;padding:5px 8px}button:disabled{opacity:.55}
 a{text-decoration:underline}p{margin:4px 0}
</style>
