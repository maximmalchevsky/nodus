<script lang="ts">
 import { tick } from 'svelte';
 import type { DiscoveredResource, RawResource } from '../../api/types';
 import { targetKey, getGenericYAML } from '../../api/discovery';
 import { discoveredReferencePath } from '../../resources/discoveryPresentation';
 import { localeStore, tr } from '../../i18n';
 import YamlTab from './YamlTab.svelte';
 import EventsTab from './EventsTab.svelte';
 let {clusterId,descriptor,resources,resource,activeTab='overview',onTabChange,onClose}:{clusterId:string;descriptor:DiscoveredResource;resources:DiscoveredResource[];resource:RawResource;activeTab?:'overview'|'yaml'|'events';onTabChange:(tab:'overview'|'yaml'|'events')=>void;onClose:()=>void}=$props();
 let loc=$derived($localeStore);
 let refs=$derived(Array.isArray(resource.metadata.ownerReferences)?resource.metadata.ownerReferences as {apiVersion?:string;kind?:string;name?:string}[]:[]);
 const tabs=['overview','yaml','events'] as const;
 async function tabKey(event:KeyboardEvent,tab:typeof tabs[number]){let index=tabs.indexOf(tab);if(event.key==='ArrowRight')index=(index+1)%tabs.length;else if(event.key==='ArrowLeft')index=(index+tabs.length-1)%tabs.length;else if(event.key==='Home')index=0;else if(event.key==='End')index=tabs.length-1;else return;event.preventDefault();onTabChange(tabs[index]);await tick();document.getElementById(`generic-tab-${tabs[index]}`)?.focus();}
</script>
<div class="detail-page-view">
 <div class="detail-nav-header"><div class="detail-breadcrumb-bar"><button class="btn-back" onclick={onClose}>{tr(loc,'К списку','Back to list')}</button><span class="breadcrumb-sep">/</span><h1 class="breadcrumb-title">{resource.metadata.name}</h1></div><div class="detail-sub-meta">{descriptor.group||'core'}/{descriptor.version} · {descriptor.resource} · {descriptor.namespaced?resource.metadata.namespace:'Cluster'}</div>
 <div class="detail-tabs-row" role="tablist" aria-label={tr(loc,'Вкладки API ресурса','API resource tabs')}>{#each tabs as tab}<button class="tab-item" class:active={activeTab===tab} role="tab" id={`generic-tab-${tab}`} tabindex={activeTab===tab?0:-1} onkeydown={e=>tabKey(e,tab)} aria-selected={activeTab===tab} aria-controls={`generic-panel-${tab}`} onclick={()=>onTabChange(tab)}>{tab==='overview'?tr(loc,'Обзор','Overview'):tab==='yaml'?'YAML':'Events'}</button>{/each}</div></div>
 <div class="tab-panel" id={`generic-panel-${activeTab}`} role="tabpanel" aria-labelledby={`generic-tab-${activeTab}`}>
 {#if activeTab==='yaml'}
  <YamlTab {clusterId} name={resource.metadata.name} namespace={resource.metadata.namespace||'_cluster'} identity={`${targetKey(descriptor)}:${resource.metadata.uid||''}:${resource.metadata.resourceVersion||''}`} loader={signal=>getGenericYAML(clusterId,descriptor,resource.metadata.namespace||'_cluster',resource.metadata.name,signal)}/>
 {:else if activeTab==='events'}<EventsTab {clusterId} {resource} requireAPIVersion/>
 {:else}<div class="overview-scroll"><section class="detail-section"><h2 class="section-title">{tr(loc,'Метаданные','Metadata')}</h2><table class="kv-table"><tbody>{#each ['name','namespace','uid','resourceVersion','creationTimestamp','deletionTimestamp'] as key}{#if resource.metadata[key]}<tr><td class="kv-key">{key}</td><td class="kv-val">{String(resource.metadata[key])}</td></tr>{/if}{/each}
 {#if resource.metadata.labels}<tr><td class="kv-key">Labels</td><td class="kv-val">{JSON.stringify(resource.metadata.labels)}</td></tr>{/if}
 {#if refs.length}<tr><td class="kv-key">Owners</td><td class="kv-val">{#each refs as ref}{@const href=discoveredReferencePath(clusterId,ref,resource.metadata.namespace,resources)}<div>{ref.kind} {#if href}<a class="detail-sub-link" {href}>{ref.name}</a>{:else}{ref.name}{/if}</div>{/each}</td></tr>{/if}
 </tbody></table></section><p class="generic-note">{tr(loc,'Полный объект доступен во вкладке YAML. Значения неизвестных типов не маскируются автоматически.','Full manifest is available in the YAML tab. Values of unknown resource types are not automatically masked.')}</p></div>{/if}
 </div>
</div>
<style>.detail-section{flex-shrink:0}.detail-section h2{margin:0}.generic-note{font-size:12px;color:var(--text-dim)}.kv-val{overflow-wrap:anywhere}.detail-sub-meta{overflow-wrap:anywhere}.breadcrumb-title{overflow-wrap:anywhere}</style>
