<script lang="ts">
 import { onMount } from 'svelte';
 import { RefreshCw } from '@lucide/svelte';
 import { forwardMessage, forwardReason, listForwardSessions, portForwardEnabled, stopForward, type ForwardSession } from '../../api/portForward';
 import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '../../stores/clusters';
 import { localeStore, tr } from '../../i18n';

 let { clusterId }: { clusterId: string } = $props();
 let loc = $derived($localeStore);
 let sessions = $state<ForwardSession[]>([]);
 let loading = $state(true);
 let allowed = $state(false);
 let checked = $state(false);
 let rawError = $state<unknown>(null);
 let error = $derived(rawError ? forwardMessage(rawError, loc) : '');
 let stopping = $state('');
 let controller: AbortController | undefined;
 let timer: ReturnType<typeof setTimeout> | undefined;
 let disposed = false;
 let states = $derived({
  starting: tr(loc, 'Запускается', 'Starting'),
  ready: tr(loc, 'Готов', 'Ready'),
  stopped: tr(loc, 'Остановлен', 'Stopped'),
  failed: tr(loc, 'Ошибка', 'Failed')
 });

 function schedule() {
  clearTimeout(timer);
  if (!disposed && !document.hidden && sessions.some((s) => s.state === 'ready' || s.state === 'starting')) {
   timer = setTimeout(() => void refresh(), 2000);
  }
 }

 async function refresh() {
  if (disposed || !clusterId) return;
  controller?.abort();
  clearTimeout(timer);
  const request = new AbortController();
  controller = request;
  rawError = null;
  try {
   if (!checked) {
    const enabled = await portForwardEnabled(request.signal);
    if (request.signal.aborted) return;
    allowed = enabled;
    checked = true;
   }
   if (!allowed) return;
   const rows = await listForwardSessions(clusterId, request.signal);
   if (!request.signal.aborted) {
    sessions = rows;
    schedule();
   }
  } catch (e) {
   if (!request.signal.aborted) rawError = e;
  } finally {
   if (!request.signal.aborted) loading = false;
  }
 }

 async function stop(id: string) {
  if (stopping) return;
  stopping = id;
  rawError = null;
  try {
   await stopForward(clusterId, id);
   await refresh();
  } catch (e) {
   if (!disposed) rawError = e;
  } finally {
   stopping = '';
  }
 }

 onMount(() => {
  activeClusterId.set(clusterId);
  activeResourceCount.set(null);
  isCurrentResourceClusterScoped.set(true);
  const visibility = () => {
   if (document.hidden) clearTimeout(timer);
   else void refresh();
  };
  document.addEventListener('visibilitychange', visibility);
  void refresh();
  return () => {
   disposed = true;
   controller?.abort();
   clearTimeout(timer);
   document.removeEventListener('visibilitychange', visibility);
  };
 });
</script>

<section class="sessions" aria-labelledby="forward-title">
 <header class="page-header">
  <div class="page-header-row">
   <div class="page-title-wrap">
    <h1 id="forward-title" class="page-title">{tr(loc, 'Сессии port-forward', 'Port-forward sessions')}</h1>
    {#if allowed}<span class="page-count-badge tabular-num">{sessions.length}</span>{/if}
   </div>
   <button class="hdr-btn hdr-btn-quiet" type="button" onclick={refresh} disabled={loading}>
    <RefreshCw size={14} class={loading ? 'spinning' : ''} aria-hidden="true" />
    <span>{tr(loc, 'Обновить список', 'Refresh list')}</span>
   </button>
  </div>
  <p class="hint">{tr(loc, 'Запустите проброс из карточки Pod или Service. Локальный TCP-порт не требует входа в Nodus.', 'Start forwarding from a Pod or Service inspector. The local TCP port does not require Nodus authentication.')}</p>
 </header>

 {#if loading}
  <p class="message" role="status">{tr(loc, 'Загружаем сессии…', 'Loading sessions…')}</p>
 {:else if checked && !allowed}
  <p class="message">{tr(loc, 'Port-forward выключен.', 'Port forwarding is disabled.')}</p>
 {:else if !error && !sessions.length}
  <p class="message">{tr(loc, 'Нет активных или прошлых сессий проброса.', 'No active or past forwarding sessions.')}</p>
 {/if}
 {#if error}
  <p class="message error" role="alert">{error}</p>
 {/if}

 {#if sessions.length > 0}
  <div class="table-container">
   <table class="res-table" aria-label={tr(loc, 'Сессии port-forward', 'Port-forward sessions')}>
    <thead>
     <tr>
      <th scope="col">{tr(loc, 'Цель', 'Target')}</th>
      <th scope="col">Pod</th>
      <th scope="col">{tr(loc, 'Статус', 'Status')}</th>
      <th scope="col">{tr(loc, 'Локальный адрес', 'Local address')}</th>
      <th scope="col">{tr(loc, 'Истекает', 'Expires')}</th>
      <th scope="col">{tr(loc, 'Действие', 'Action')}</th>
     </tr>
    </thead>
    <tbody>
     {#each sessions as s (s.id)}
      <tr>
       <td class="mono">{s.target.namespace}/{s.target.name}:{s.target.port}</td>
       <td class="mono">{s.pod.name}:{s.pod.port}</td>
       <td>
        <span>{states[s.state]}</span>
        {#if s.reason}<div class="hint">{forwardReason(s.reason, loc)}</div>{/if}
       </td>
       <td class="mono">
        {#if s.state === 'ready' && s.localPort}
         <code>127.0.0.1:{s.localPort}</code>
        {:else}
         —
        {/if}
       </td>
       <td class="tabular-num">
        <time datetime={s.expiresAt}>{new Date(s.expiresAt).toLocaleString(loc === 'en' ? 'en-US' : 'ru-RU')}</time>
       </td>
       <td>
        {#if s.state === 'ready' || s.state === 'starting'}
         <button class="hdr-btn" type="button" disabled={!!stopping} onclick={() => stop(s.id)}>
          {stopping === s.id ? tr(loc, 'Останавливаем…', 'Stopping…') : tr(loc, 'Остановить', 'Stop')}
         </button>
        {:else}
         —
        {/if}
       </td>
      </tr>
     {/each}
    </tbody>
   </table>
  </div>
 {/if}
</section>

<style>
 .sessions {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
 }
 .hint, .message { color: var(--text-muted); font-size: 12px; }
 .message { padding: 16px; }
 .error { color: var(--status-error); }
 .mono { font-family: var(--font-mono); font-size: 12px; }
 .res-table :is(th, td):first-child { padding-left: 16px; }
 .res-table :is(th, td):last-child { padding-right: 16px; }
 .res-table td { white-space: normal; overflow-wrap: anywhere; padding-top: var(--table-padding-y); padding-bottom: var(--table-padding-y); }
</style>
