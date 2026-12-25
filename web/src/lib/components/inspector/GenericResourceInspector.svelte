<script lang="ts">
 import { tick } from 'svelte';
 import type { DiscoveredResource, RawResource } from '../../api/types';
 import type { CustomDefinition } from '../../api/customResources';
 import { targetKey, genericPath, getGenericYAML } from '../../api/discovery';
 import { discoveredReferencePath } from '../../resources/discoveryPresentation';
 import { localeStore, tr } from '../../i18n';
 import YamlTab from './YamlTab.svelte';
 import EventsTab from './EventsTab.svelte';
 import CustomResourceSchema from './CustomResourceSchema.svelte';
 interface OwnerRef { apiVersion?: string; kind?: string; name?: string; controller?: boolean }
 interface ConditionRow { type: string; status: string; reason: string; message: string; lastTransitionTime: string; observedGeneration: string }
 let {clusterId,descriptor,resources,resource,definition=null,schemaFailed=false,activeTab='overview',onTabChange,onClose}:{clusterId:string;descriptor:DiscoveredResource;resources:DiscoveredResource[];resource:RawResource;definition?:CustomDefinition|null;schemaFailed?:boolean;activeTab?:'overview'|'yaml'|'events';onTabChange:(tab:'overview'|'yaml'|'events')=>void;onClose:()=>void}=$props();
 let loc=$derived($localeStore);
 let refs=$derived(Array.isArray(resource.metadata.ownerReferences)?(resource.metadata.ownerReferences.filter(r=>r&&typeof r==='object'&&!Array.isArray(r)) as OwnerRef[]):[]);
 let statusObj=$derived(resource.status&&typeof resource.status==='object'&&!Array.isArray(resource.status)?resource.status:null);
 let phase=$derived.by(()=>{const v=statusObj?.phase;return typeof v==='string'&&v.trim()?v:'';});
 let observedGen=$derived.by(()=>{const v=statusObj?.observedGeneration;return typeof v==='number'&&Number.isFinite(v)?String(v):'';});
 let conditions=$derived.by<ConditionRow[]>(()=>{const list=statusObj?.conditions;return Array.isArray(list)?list.filter((c):c is Record<string,unknown>=>Boolean(c&&typeof c==='object'&&!Array.isArray(c))).map(c=>({
  type:typeof c.type==='string'?c.type:'',
  status:typeof c.status==='string'?c.status:'',
  reason:typeof c.reason==='string'?c.reason:'',
  message:typeof c.message==='string'?c.message:'',
  lastTransitionTime:typeof c.lastTransitionTime==='string'?c.lastTransitionTime:'',
  observedGeneration:typeof c.observedGeneration==='number'&&Number.isFinite(c.observedGeneration)?String(c.observedGeneration):typeof c.observedGeneration==='string'?c.observedGeneration:''
 })):[];});
 let isDefinition=$derived(Boolean(definition&&((descriptor.group==='apiextensions.k8s.io'&&descriptor.resource==='customresourcedefinitions')||(resource.kind==='CustomResourceDefinition'&&resource.apiVersion.startsWith('apiextensions.k8s.io/')))));
 let crdTarget=$derived(resources.find(d=>d.group==='apiextensions.k8s.io'&&d.resource==='customresourcedefinitions'&&d.version==='v1')??resources.find(d=>d.group==='apiextensions.k8s.io'&&d.resource==='customresourcedefinitions')??{group:'apiextensions.k8s.io',version:'v1',resource:'customresourcedefinitions'});
 let definitionName=$derived(definition?.group&&definition?.resource?`${definition.resource}.${definition.group}`:'');
 let definitionHref=$derived(definition&&!isDefinition&&definitionName?`${genericPath(clusterId,crdTarget)}/_cluster/${encodeURIComponent(definitionName)}`:null);
 function phaseTone(v:string){return /^(active|ready|bound|running|established|succeeded|available|synced|healthy)$/i.test(v)?'status-running':/^(pending|progressing|terminating|updating|initializing)$/i.test(v)?'status-warn':/^(failed|error|degraded|invalid|notready|crashloopbackoff)$/i.test(v)?'status-error':'status-muted';}
 function condTone(type:string,v:string){if(v==='Unknown')return 'status-warn';const neg=/conflict|degrad|error|fail|pressure|stall|invalid|unavail/i.test(type);return v==='True'?(neg?'status-warn':'status-running'):v==='False'?(neg?'status-muted':'status-warn'):'status-muted';}
 const tabs=['overview','yaml','events'] as const;
 async function tabKey(event:KeyboardEvent,tab:typeof tabs[number]){let index=tabs.indexOf(tab);if(event.key==='ArrowRight')index=(index+1)%tabs.length;else if(event.key==='ArrowLeft')index=(index+tabs.length-1)%tabs.length;else if(event.key==='Home')index=0;else if(event.key==='End')index=tabs.length-1;else return;event.preventDefault();onTabChange(tabs[index]);await tick();document.getElementById(`generic-tab-${tabs[index]}`)?.focus();}
</script>
<div class="detail-page-view">
 <div class="detail-nav-header"><div class="detail-breadcrumb-bar"><button type="button" class="btn-back" onclick={onClose}>{tr(loc,'К списку','Back to list')}</button><span class="breadcrumb-sep">/</span><h1 class="breadcrumb-title">{resource.metadata.name}</h1></div><div class="detail-sub-meta">{descriptor.group||'core'}/{descriptor.version} · {descriptor.resource} · {descriptor.namespaced?resource.metadata.namespace:'Cluster'}</div>
 <div class="detail-tabs-row" role="tablist" aria-label={tr(loc,'Вкладки API ресурса','API resource tabs')}>{#each tabs as tab}<button type="button" class="tab-item" class:active={activeTab===tab} role="tab" id={`generic-tab-${tab}`} tabindex={activeTab===tab?0:-1} onkeydown={e=>tabKey(e,tab)} aria-selected={activeTab===tab} aria-controls={`generic-panel-${tab}`} onclick={()=>onTabChange(tab)}>{tab==='overview'?tr(loc,'Обзор','Overview'):tab==='yaml'?'YAML':'Events'}</button>{/each}</div></div>
 <div class="tab-panel" id={`generic-panel-${activeTab}`} role="tabpanel" aria-labelledby={`generic-tab-${activeTab}`}>
 {#if activeTab==='yaml'}
  <YamlTab {clusterId} name={resource.metadata.name} namespace={resource.metadata.namespace||'_cluster'} identity={`${targetKey(descriptor)}:${resource.metadata.uid||''}:${resource.metadata.resourceVersion||''}`} loader={signal=>getGenericYAML(clusterId,descriptor,resource.metadata.namespace||'_cluster',resource.metadata.name,signal)}/>
 {:else if activeTab==='events'}<EventsTab {clusterId} {resource} requireAPIVersion/>
 {:else}<div class="overview-scroll">
  {#if phase || observedGen || conditions.length}
   <section class="detail-section" aria-labelledby="generic-status-heading">
    <h2 id="generic-status-heading" class="section-title">{tr(loc,'Статус','Status')}</h2>
    {#if phase || observedGen}
     <dl class="status-strip">
      {#if phase}<div class="status-item"><dt>{tr(loc,'Фаза','Phase')}</dt><dd class={`status-val ${phaseTone(phase)}`}>{phase}</dd></div>{/if}
      {#if observedGen}<div class="status-item"><dt>{tr(loc,'Наблюд. поколение','Observed generation')}</dt><dd class="tabular-num">{observedGen}</dd></div>{/if}
     </dl>
    {/if}
    {#if conditions.length}
     <div class="table-wrap">
      <table class="cond-table" aria-label={tr(loc,'Условия статуса','Status conditions')}>
       <thead><tr><th scope="col">{tr(loc,'Тип','Type')}</th><th scope="col">{tr(loc,'Статус','Status')}</th><th scope="col">{tr(loc,'Причина','Reason')}</th><th scope="col">{tr(loc,'Сообщение','Message')}</th><th scope="col">{tr(loc,'Поколение','Observed gen.')}</th><th scope="col">{tr(loc,'Переход','Last transition')}</th></tr></thead>
       <tbody>
        {#each conditions as cond, i (`${cond.type}-${i}`)}
         <tr>
          <td class="mono">{cond.type||'—'}</td>
          <td class={cond.status?condTone(cond.type,cond.status):'cond-muted'}>{cond.status||'—'}</td>
          <td class="cond-muted">{cond.reason||'—'}</td>
          <td class="cond-msg">{cond.message||'—'}</td>
          <td class="tabular-num cond-muted">{cond.observedGeneration||'—'}</td>
          <td class="mono cond-time">{#if cond.lastTransitionTime}<time datetime={cond.lastTransitionTime}>{cond.lastTransitionTime}</time>{:else}—{/if}</td>
         </tr>
        {/each}
       </tbody>
      </table>
     </div>
    {/if}
   </section>
  {/if}
  <section class="detail-section"><h2 class="section-title">{tr(loc,'Метаданные','Metadata')}</h2><table class="kv-table"><tbody>{#each ['name','namespace','uid','resourceVersion','generation','creationTimestamp','deletionTimestamp'] as key}{#if resource.metadata[key]!==undefined&&resource.metadata[key]!==null&&resource.metadata[key]!==''}<tr><th scope="row" class="kv-key">{key}</th><td class="kv-val">{String(resource.metadata[key])}</td></tr>{/if}{/each}
  {#if definitionHref && definition}<tr><th scope="row" class="kv-key">{tr(loc,'Определение','Definition')}</th><td class="kv-val"><a class="detail-sub-link" href={definitionHref}>{definition.kind} ({definitionName})</a> <span class="meta-flag">{definition.namespaced?'Namespaced':'Cluster'}</span></td></tr>{/if}
  {#if resource.metadata.labels}<tr><th scope="row" class="kv-key">Labels</th><td class="kv-val">{JSON.stringify(resource.metadata.labels)}</td></tr>{/if}
  {#if refs.length}<tr><th scope="row" class="kv-key">{tr(loc,'Владельцы','Owners')}</th><td class="kv-val"><ul class="owner-list" aria-label={tr(loc,'Ссылки на владельцев','Owner references')}>{#each refs as ref}{@const href=discoveredReferencePath(clusterId,ref,resource.metadata.namespace,resources)}<li class="owner-item"><span class="owner-kind">{ref.kind||'—'}</span>{#if ref.apiVersion}<span class="owner-api">{ref.apiVersion}</span>{/if}{#if href && ref.name}<a class="detail-sub-link" {href} aria-label={tr(loc,`Открыть владельца ${ref.kind||''} ${ref.name}`.trim(),`Open owner ${ref.kind||''} ${ref.name}`.trim())}>{ref.name}</a>{:else}<span>{ref.name||'—'}</span>{/if}{#if ref.controller}<span class="meta-flag">{tr(loc,'контроллер','controller')}</span>{/if}</li>{/each}</ul></td></tr>{/if}
  </tbody></table></section>
  {#if isDefinition && definition}<CustomResourceSchema {clusterId} {definition}/>
  {:else if schemaFailed}<p class="generic-note" role="status">{tr(loc,'Не удалось загрузить версии и схему CRD. Проверьте права на чтение определения.','Could not load CRD versions and schema. Check read access to the definition.')}</p>{/if}
  <p class="generic-note">{tr(loc,'Полный объект доступен во вкладке YAML. Значения неизвестных типов не маскируются автоматически.','Full manifest is available in the YAML tab. Values of unknown resource types are not automatically masked.')}</p></div>{/if}
 </div>
</div>
<style>.detail-section{flex-shrink:0}.detail-section h2{margin:0}.generic-note{font-size:12px;color:var(--text-dim)}.kv-val,.detail-sub-meta,.breadcrumb-title{overflow-wrap:anywhere}.kv-table th.kv-key{padding:8px 12px;vertical-align:top;text-align:left;font-weight:400}
.status-strip{display:flex;flex-wrap:wrap;gap:8px 24px;margin:0;padding:8px 12px;border-bottom:1px solid var(--border-subtle)}.status-item{display:flex;align-items:baseline;gap:8px;font-size:12px}.status-item dt{color:var(--text-muted)}.status-item dd{margin:0;color:var(--text-bright)}.status-val{font-weight:500}
.table-wrap{overflow-x:auto}.cond-table{width:100%;border-collapse:collapse;font-size:12px;text-align:left}.cond-table th,.cond-table td{padding:6px 12px;border-bottom:1px solid var(--border-subtle);vertical-align:top}.cond-table tbody tr:last-child td{border-bottom:0}.cond-table th{font-size:11.5px;font-weight:500;color:var(--text-muted);background:var(--bg-subtle);white-space:nowrap}
.mono{font-family:var(--font-mono);color:var(--text-bright)}.cond-muted,.cond-time{color:var(--text-muted)}.cond-time{white-space:nowrap;font-size:11.5px}.cond-msg{min-width:180px;white-space:pre-wrap;overflow-wrap:anywhere;line-height:1.4}
.status-running{color:var(--status-running);font-weight:500}.status-warn{color:var(--status-warn);font-weight:500}.status-error{color:var(--status-error);font-weight:500}.status-muted{color:var(--status-muted)}
.owner-list{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:4px}.owner-item{display:flex;flex-wrap:wrap;align-items:baseline;gap:2px 6px}.owner-kind{color:var(--text-bright);font-weight:500}.owner-api,.meta-flag{font-size:11px;color:var(--text-muted)}.meta-flag{border:1px solid var(--border);border-radius:var(--radius-sm);padding:0 5px}</style>
