<script lang="ts">
 import { onMount } from 'svelte';
 import { forwardMessage, forwardReason, listForwardSessions, portForwardEnabled, stopForward, type ForwardSession } from '../../api/portForward';
 import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '../../stores/clusters';
 let {clusterId}: {clusterId:string}=$props();
 let sessions=$state<ForwardSession[]>([]), loading=$state(true), allowed=$state(false), checked=$state(false), error=$state(''), stopping=$state('');
 let controller:AbortController|undefined, timer:ReturnType<typeof setTimeout>|undefined, disposed=false;
 const states={starting:'Запускается',ready:'Готов',stopped:'Остановлен',failed:'Ошибка'};
 function schedule() {
  clearTimeout(timer);
  if (!disposed && !document.hidden && sessions.some(s=>s.state==='ready'||s.state==='starting')) timer=setTimeout(()=>void refresh(),2000);
 }
 async function refresh() {
  if (disposed || !clusterId) return;
  controller?.abort();clearTimeout(timer);
  const request=new AbortController();controller=request;error='';
  try {
   if (!checked) {
    const enabled=await portForwardEnabled(request.signal);
    if(request.signal.aborted)return;
    allowed=enabled;checked=true;
   }
   if (!allowed)return;
   const rows=await listForwardSessions(clusterId,request.signal);
   if(!request.signal.aborted){sessions=rows;schedule();}
  }catch(e){if(!request.signal.aborted) error=forwardMessage(e);}
  finally{if(!request.signal.aborted)loading=false;}
 }
 async function stop(id:string) {
  if(stopping)return;
  stopping=id;error='';
  try{await stopForward(clusterId,id);await refresh();}
  catch(e){if(!disposed)error=forwardMessage(e);}
  finally{stopping='';}
 }
 onMount(()=>{
  activeClusterId.set(clusterId);activeResourceCount.set(null);isCurrentResourceClusterScoped.set(true);
  const visibility=()=>{if(document.hidden)clearTimeout(timer);else void refresh();};
  document.addEventListener('visibilitychange',visibility);void refresh();
  return ()=>{disposed=true;controller?.abort();clearTimeout(timer);document.removeEventListener('visibilitychange',visibility);};
 });
</script>

<section class="sessions" aria-labelledby="forward-title">
 <h1 id="forward-title">Сессии port-forward</h1>
 <p class="hint">Запусти проброс из карточки Pod или Service. Локальный TCP-порт не требует входа в Nodus.</p>
 <button type="button" onclick={refresh} disabled={loading}>Обновить список</button>
 {#if loading}<p>Загружаем сессии…</p>
 {:else if checked && !allowed}<p>Port-forward выключен.</p>
 {:else if !error && !sessions.length}<p>Нет сессий проброса.</p>{/if}
 {#if error}<p role="alert">{error}</p>{/if}
 <ul>
  {#each sessions as s (s.id)}
   <li>
    <div class="title"><h2>{s.target.namespace}/{s.target.name}:{s.target.port}</h2><span>{states[s.state]}</span></div>
    <dl>
     <div><dt>Pod</dt><dd>{s.pod.name}:{s.pod.port}</dd></div>
     <div><dt>Локальный адрес</dt><dd>{#if s.state==='ready' && s.localPort}<code>127.0.0.1:{s.localPort}</code>{:else}—{/if}</dd></div>
     <div><dt>Срок сессии</dt><dd><time datetime={s.expiresAt}>{new Date(s.expiresAt).toLocaleString('ru-RU')}</time></dd></div>
    </dl>
    {#if s.reason}<p>{forwardReason(s.reason)}</p>{/if}
    {#if s.state==='ready'||s.state==='starting'}<button type="button" disabled={!!stopping} onclick={()=>stop(s.id)}>{stopping===s.id?'Останавливаем…':'Остановить'}</button>{/if}
   </li>
  {/each}
 </ul>
</section>

<style>
 .sessions{padding:clamp(16px,3vw,32px);width:100%;min-width:0;overflow:auto;box-sizing:border-box}h1{margin:0 0 6px}h2{font-size:1rem;margin:0;overflow-wrap:anywhere}.hint,dt{color:var(--text-muted)}
 button{font:inherit;border:1px solid var(--border);border-radius:5px;color:var(--text);background:var(--bg-surface);padding:6px 10px}button:disabled{opacity:.6}
 ul{list-style:none;padding:0;display:grid;gap:10px;max-width:900px}li{border:1px solid var(--border);border-radius:6px;padding:12px;background:var(--bg-surface)}
 .title{display:flex;flex-wrap:wrap;justify-content:space-between;gap:8px}dl{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(160px,100%),1fr));gap:8px;overflow-wrap:anywhere}dd{margin:2px 0}
</style>
