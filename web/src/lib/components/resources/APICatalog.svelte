<script lang="ts">
 import { onDestroy, untrack } from 'svelte';
 import { getDiscovery, genericPath } from '../../api/discovery';
 import type { DiscoveryResponse, DiscoveredResource } from '../../api/types';
 import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '../../stores/clusters';
 import ErrorState from '../common/ErrorState.svelte';
 let {clusterId}: {clusterId:string}=$props();
 let catalog=$state<DiscoveryResponse|null>(null);let error=$state('');let loading=$state(false);let search=$state('');
 let generation=0;let controller:AbortController|undefined;
 async function load(refresh=false){const g=++generation;controller?.abort();controller=new AbortController();loading=true;error='';try{const result=await getDiscovery(clusterId,controller.signal,refresh);if(g===generation)catalog=result;}catch(e:any){if(g===generation&&e?.name!=='AbortError'){error=e?.message||'Не удалось получить каталог API';catalog=null;}}finally{if(g===generation)loading=false;}}
 $effect(()=>{const id=clusterId;activeClusterId.set(id);activeResourceCount.set(null);isCurrentResourceClusterScoped.set(true);catalog=null;search='';untrack(()=>load());});
 onDestroy(()=>{generation++;controller?.abort();});
 let groups=$derived.by(()=>{const result=new Map<string,DiscoveredResource[]>();for(const d of catalog?.resources||[]){if(![d.group,d.kind,d.resource,d.version].join(' ').toLowerCase().includes(search.toLowerCase().trim()))continue;const key=d.group||'core';result.set(key,[...(result.get(key)||[]),d]);}return [...result];});
 function link(d:DiscoveredResource){return d.canonicalResource?`/c/${encodeURIComponent(clusterId)}/resources/${d.canonicalResource}`:genericPath(clusterId,d);}
</script>
<div class="clusters-scroll">
 <div class="page-header"><div class="page-header-row"><h1 class="page-title">Каталог API</h1><button class="hdr-btn" disabled={loading} onclick={()=>load(true)}>Обновить</button></div></div>
 <div class="catalog-controls"><input class="input" type="search" aria-label="Поиск по каталогу API" placeholder="Group, kind или resource" bind:value={search}/><span>{catalog?.resources.length??'—'} типов · доступ к объектам проверяется при чтении</span></div>
 <p class="catalog-note">Колонки API и YAML неизвестных типов могут содержать чувствительные данные.</p>
 {#if error}<ErrorState type="error" message={error} actionLabel="Повторить" onAction={()=>load(true)}/>{:else if loading&&!catalog}<p>Загрузка API discovery…</p>{:else if catalog}
  {#if catalog.partial}<div class="alert alert-warning">Каталог неполный.{#each catalog.failures as f}<div>{f.group||'core'}/{f.version}: {f.code} · {f.message}</div>{/each}</div>{/if}
  {#if groups.length===0}<div class="empty-state">{search?'Нет совпадений':'API-ресурсы не обнаружены'}</div>{/if}
  {#each groups as [group,resources] (group)}
   <section class="api-group"><h2 class="section-title">{group}</h2><div class="table-scroll"><table class="res-table"><thead><tr><th>Kind / Resource</th><th>Версия</th><th>Scope</th><th>Поддерживаемые операции</th></tr></thead><tbody>{#each resources as d (d.version+'/'+d.resource)}<tr class="res-row"><td><a class="detail-sub-link" href={link(d)}>{d.kind}</a><div class="catalog-note">{d.resource}{d.canonicalResource?' · специализированный экран':''}</div></td><td>{d.version}</td><td>{d.namespaced?'Namespaced':'Cluster'}</td><td>{d.verbs.filter(v=>['get','list','watch'].includes(v)).join(', ')}</td></tr>{/each}</tbody></table></div></section>
  {/each}
 {/if}
</div>
<style>
 .catalog-controls{display:flex;gap:12px;flex-wrap:wrap;align-items:center;padding:12px 0;color:var(--text-muted);font-size:12px}.catalog-controls input{max-width:360px;width:100%}.catalog-note{font-size:11px;color:var(--text-dim);overflow-wrap:anywhere}.api-group{flex-shrink:0;margin:16px 0;border:1px solid var(--border);border-radius:var(--radius-md);overflow:hidden}.table-scroll{overflow-x:auto}.api-group h2{margin:0}.api-group td{overflow-wrap:anywhere}
</style>
