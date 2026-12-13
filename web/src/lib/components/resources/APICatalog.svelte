<script lang="ts">
 import { onDestroy, untrack } from 'svelte';
 import { RefreshCw, Search, X } from '@lucide/svelte';
 import { getDiscovery, genericPath } from '../../api/discovery';
 import type { DiscoveryResponse, DiscoveredResource } from '../../api/types';
 import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '../../stores/clusters';
 import { localeStore, tr } from '../../i18n';
 import ErrorState from '../common/ErrorState.svelte';

 let { clusterId }: { clusterId: string } = $props();
 let loc = $derived($localeStore);
 let catalog = $state<DiscoveryResponse | null>(null);
 let errorState = $state<{ hasError: boolean; message?: string }>({ hasError: false });
 let error = $derived(errorState.hasError ? (errorState.message || tr(loc, 'Не удалось получить каталог API', 'Failed to load API catalog')) : '');
 let loading = $state(false);
 let search = $state('');
 let generation = 0;
 let controller: AbortController | undefined;

 async function load(refresh = false) {
  const g = ++generation;
  controller?.abort();
  controller = new AbortController();
  loading = true;
  errorState = { hasError: false };
  try {
   const result = await getDiscovery(clusterId, controller.signal, refresh);
   if (g === generation) catalog = result;
  } catch (e: any) {
   if (g === generation && e?.name !== 'AbortError') {
    errorState = { hasError: true, message: e?.message };
    catalog = null;
   }
  } finally {
   if (g === generation) loading = false;
  }
 }

 $effect(() => {
  const id = clusterId;
  activeClusterId.set(id);
  activeResourceCount.set(null);
  isCurrentResourceClusterScoped.set(true);
  catalog = null;
  search = '';
  untrack(() => load());
 });

 onDestroy(() => {
  generation++;
  controller?.abort();
 });

 let groups = $derived.by(() => {
  const result = new Map<string, DiscoveredResource[]>();
  const q = search.toLowerCase().trim();
  for (const d of catalog?.resources || []) {
   if (q && ![d.group, d.kind, d.resource, d.version].join(' ').toLowerCase().includes(q)) continue;
   const key = d.group || 'core';
   result.set(key, [...(result.get(key) || []), d]);
  }
  return [...result];
 });

 function link(d: DiscoveredResource) {
  return d.canonicalResource
   ? `/c/${encodeURIComponent(clusterId)}/resources/${d.canonicalResource}`
   : genericPath(clusterId, d);
 }
</script>

<div class="api-catalog-view">
 <header class="page-header">
  <div class="page-header-row">
   <div class="page-title-wrap">
    <h1 class="page-title">{tr(loc, 'Каталог API', 'API Catalog')}</h1>
    {#if catalog}
     <span class="page-count-badge tabular-num">{catalog.resources.length}</span>
    {/if}
   </div>
   <div class="page-actions-bar">
    <div class="search-filter-box">
     <Search size={14} style="color:var(--text-muted); margin-right:6px; flex-shrink:0;" aria-hidden="true" />
     <input
      type="search"
      aria-label={tr(loc, 'Поиск по каталогу API', 'Search API catalog')}
      placeholder={tr(loc, 'Group, kind или resource', 'Group, kind or resource')}
      bind:value={search}
     />
     {#if search}
      <button type="button" class="btn-ghost" aria-label={tr(loc, 'Очистить фильтр', 'Clear filter')} onclick={() => (search = '')}>
       <X size={12} />
      </button>
     {/if}
    </div>
    <button class="hdr-btn hdr-btn-quiet" type="button" disabled={loading} onclick={() => load(true)}>
     <RefreshCw size={14} class={loading ? 'spinning' : ''} aria-hidden="true" />
     <span>{tr(loc, 'Обновить', 'Refresh')}</span>
    </button>
   </div>
  </div>
  <p class="catalog-note">{tr(loc, 'Доступ к объектам проверяется при чтении. Колонки API и YAML неизвестных типов могут содержать чувствительные данные.', 'Access to objects is checked on read. API columns and YAML manifests of unknown resource types may contain sensitive data.')}</p>
 </header>

 <div class="api-catalog-scroll">
  {#if error}
   <ErrorState type="error" message={error} actionLabel={tr(loc, 'Повторить', 'Retry')} onAction={() => load(true)} />
  {:else if loading && !catalog}
   <p class="catalog-state" role="status">{tr(loc, 'Загрузка API discovery…', 'Loading API discovery…')}</p>
  {:else if catalog}
   {#if catalog.partial}
    <div class="alert alert-warning" role="status">
     {tr(loc, 'Каталог неполный.', 'Catalog is incomplete.')}
     {#each catalog.failures as f}
      <div>{f.group || 'core'}/{f.version}: {f.code} · {f.message}</div>
     {/each}
    </div>
   {/if}
   {#if groups.length === 0}
    <div class="catalog-state">{search ? tr(loc, 'Нет совпадений', 'No matches') : tr(loc, 'API-ресурсы не обнаружены', 'No API resources discovered')}</div>
   {/if}
   {#each groups as [group, resources] (group)}
    <section class="api-group">
     <h2 class="api-group-title">{group}</h2>
     <div class="table-scroll">
      <table class="res-table">
       <thead>
        <tr>
         <th scope="col">Kind / Resource</th>
         <th scope="col">{tr(loc, 'Версия', 'Version')}</th>
         <th scope="col">{tr(loc, 'Область', 'Scope')}</th>
         <th scope="col">{tr(loc, 'Операции', 'Verbs')}</th>
        </tr>
       </thead>
       <tbody>
        {#each resources as d (d.version + '/' + d.resource)}
         <tr class="res-row">
          <td>
           <a class="res-link" href={link(d)}>{d.kind}</a>
           <div class="catalog-note">{d.resource}{d.canonicalResource ? tr(loc, ' · основной раздел', ' · built-in section') : ''}</div>
          </td>
          <td class="mono">{d.version}</td>
          <td>{d.namespaced ? 'Namespaced' : 'Cluster'}</td>
          <td class="mono">{d.verbs.filter((v) => ['get', 'list', 'watch'].includes(v)).join(', ')}</td>
         </tr>
        {/each}
       </tbody>
      </table>
     </div>
    </section>
   {/each}
  {/if}
 </div>
</div>

<style>
 .api-catalog-view {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
 }

 .api-catalog-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
 }

 .catalog-note {
  font-size: 11.5px;
  color: var(--text-muted);
  overflow-wrap: anywhere;
 }

 .catalog-state {
  padding: 20px 16px;
  color: var(--text-muted);
  font-size: 12.5px;
 }

 .api-group {
  border-bottom: 1px solid var(--border);
 }

 .api-group-title {
  margin: 0;
  padding: 10px 16px 6px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-muted);
  background: var(--bg-subtle);
  border-bottom: 1px solid var(--border-subtle);
  font-family: var(--font-mono);
 }

 .table-scroll {
  overflow-x: auto;
 }

 .api-group :is(th, td):first-child {
  padding-left: 16px;
 }

 .api-group :is(th, td):last-child {
  padding-right: 16px;
 }

 .api-group td {
  white-space: normal;
  overflow-wrap: anywhere;
  padding-top: var(--table-padding-y);
  padding-bottom: var(--table-padding-y);
 }

 .mono {
  font-family: var(--font-mono);
  font-size: 12px;
  color: var(--text-muted);
 }
</style>
