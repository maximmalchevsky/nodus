<script lang="ts">
 import { onDestroy, untrack } from 'svelte';
 import { page } from '$app/state';
 import { goto } from '$app/navigation';
 import type { DiscoveredResource, ResourceTarget, GenericCollectionResponse, RawResource } from '../../api/types';
 import { api } from '../../api/client';
 import { getDiscovery, getAllGeneric, getGeneric, targetKey, genericPath, catalogPath } from '../../api/discovery';
 import { getSharedWebSocket } from '../../api/websocket';
 import { collectionPresentation } from '../../resources/discoveryPresentation';
 import { activeClusterId,activeResourceCount,isCurrentResourceClusterScoped,availableNamespacesStore,namespacesForbiddenStore } from '../../stores/clusters';
 import { localeStore, tr } from '../../i18n';
 import ResourceTable from './ResourceTable.svelte';
 import GenericResourceInspector from '../inspector/GenericResourceInspector.svelte';
 import ErrorState from '../common/ErrorState.svelte';
 let {clusterId,target,selectedNamespace,selectedName}:{clusterId:string;target:ResourceTarget;selectedNamespace?:string;selectedName?:string}=$props();
 let loc=$derived($localeStore);
 let descriptor=$state<DiscoveredResource|null>(null);let catalog=$state<DiscoveredResource[]>([]);let collection=$state<GenericCollectionResponse|null>(null);let selected=$state<RawResource|null>(null);let loading=$state(false);let error=$state('');let streamStatus=$state('');
 let lastIdentity='';let generation=0;let controller:AbortController|undefined;let subscription:string|undefined;let timer:ReturnType<typeof setTimeout>|undefined;let fetching=false;let dirty=false;let lastLoad=0;
 let activeTab=$derived<'overview'|'yaml'|'events'>(page.url.searchParams.get('tab')==='yaml'?'yaml':page.url.searchParams.get('tab')==='events'?'events':'overview');
 let presentation=$derived(descriptor&&collection?collectionPresentation(descriptor,collection,loc):null);
 function stopWatch(){if(subscription){getSharedWebSocket().unsubscribe(subscription);subscription=undefined;}}
 function reset(){controller?.abort();stopWatch();if(timer)clearTimeout(timer);timer=undefined;fetching=false;dirty=false;}
 function schedule(g:number){if(g!==generation)return;dirty=true;if(fetching||timer)return;timer=setTimeout(()=>{timer=undefined;if(g===generation){dirty=false;void refresh(g);}},Math.max(0,1000-(Date.now()-lastLoad)));}
 function watch(g:number,d:DiscoveredResource,ns:string,rv:string){
  if(!d.verbs.includes('watch')){streamStatus=tr(loc,'API не поддерживает watch','API does not support watch');return;}
  if(!rv){streamStatus=tr(loc,'API не сообщил resourceVersion для watch','API did not provide resourceVersion for watch');return;}
  streamStatus='Live watch';
  subscription=getSharedWebSocket().subscribeAPIResources({clusterId,target:{group:d.group,version:d.version,resource:d.resource},namespace:ns,resourceVersion:rv,
   onEvent:event=>{if(g!==generation||event.eventType==='BOOKMARK')return;const obj=event.object;if(selectedName){if(obj.metadata.name!==selectedName||((obj.metadata.namespace||'_cluster')!==selectedNamespace))return;if(event.eventType==='DELETED'){error=tr(loc,'Объект удалён','Resource deleted');stopWatch();return;}if(selected?.metadata.uid===obj.metadata.uid&&selected?.metadata.resourceVersion===obj.metadata.resourceVersion)return;}else{const row=collection?.rows.find(row=>obj.metadata.uid?row.metadata.uid===obj.metadata.uid:row.metadata.name===obj.metadata.name&&row.metadata.namespace===obj.metadata.namespace);if(event.eventType!=='DELETED'&&row&&row.metadata.resourceVersion===obj.metadata.resourceVersion)return;}streamStatus=tr(loc,'Данные изменились, обновление…','Data changed, refreshing…');schedule(g);},
   onResync:()=>{if(g===generation){streamStatus=tr(loc,'Повторная синхронизация…','Resynchronizing…');schedule(g);}},
   onError:(e:any)=>{if(g===generation)streamStatus=`Watch: ${e?.message||tr(loc,'недоступен','unavailable')}`;}
  });
 }
 async function refresh(g=generation){if(g!==generation||!descriptor)return;if(fetching){dirty=true;return;}fetching=true;loading=true;error='';lastLoad=Date.now();stopWatch();const d=descriptor;const ns=d.namespaced?(page.url.searchParams.get('ns')||'*'):'_cluster';
  try{if(selectedName){if(!d.verbs.includes('get'))throw new Error(tr(loc,'API не поддерживает чтение отдельного объекта','API does not support reading individual objects'));const result=await getGeneric(clusterId,d,selectedNamespace||'_cluster',selectedName,controller?.signal);if(g!==generation)return;selected=result.item;watch(g,d,d.namespaced?(selectedNamespace||ns):'_cluster',String(selected.metadata.resourceVersion||''));}
   else{const result=await getAllGeneric(clusterId,d,ns,controller?.signal);if(g!==generation)return;collection=result;activeResourceCount.set(result.rows.length);watch(g,d,ns,result.resourceVersion);}
  }catch(e:any){if(g===generation&&e?.name!=='AbortError'){error=e?.message||tr(loc,'Не удалось прочитать API ресурс','Failed to read API resource');streamStatus='';}}
  finally{if(g===generation){loading=false;fetching=false;if(dirty)schedule(g);}}
 }
 async function bootstrap(g:number){loading=true;try{const found=await getDiscovery(clusterId,controller?.signal);if(g!==generation)return;catalog=found.resources;const d=found.resources.find(d=>targetKey(d)===targetKey(target));if(!d)throw new Error(found.failures.some(f=>f.group===target.group&&f.version===target.version)?tr(loc,'API group недоступна: тип не удалось подтвердить','API group unavailable: resource type could not be verified'):tr(loc,'Тип отсутствует в текущем discovery','Resource type missing from current discovery'));if(d.canonicalResource)throw new Error(tr(loc,'Для этого типа используйте специализированный экран из каталога','Use the built-in section from the catalog for this resource type'));descriptor=d;isCurrentResourceClusterScoped.set(!d.namespaced);
   if(d.namespaced){void api.getAllResources(clusterId,'namespaces','_cluster',controller?.signal).then(result=>{if(g===generation){availableNamespacesStore.set(result.items.map(r=>r.metadata.name));namespacesForbiddenStore.set(false);}}).catch((e:any)=>{if(g===generation){availableNamespacesStore.set([]);namespacesForbiddenStore.set(e?.status===403);}});}
   await refresh(g);
  }catch(e:any){if(g===generation&&e?.name!=='AbortError'){error=e?.message||tr(loc,'Не удалось прочитать discovery','Failed to read discovery');loading=false;}}
 }
 $effect(()=>{const identity=JSON.stringify([clusterId,targetKey(target),page.url.searchParams.get('ns')||'*',selectedNamespace,selectedName]);if(identity!==lastIdentity){lastIdentity=identity;generation++;reset();controller=new AbortController();descriptor=null;collection=null;selected=null;error='';streamStatus='';activeClusterId.set(clusterId);activeResourceCount.set(null);availableNamespacesStore.set([]);namespacesForbiddenStore.set(false);isCurrentResourceClusterScoped.set(true);const g=generation;untrack(()=>{void bootstrap(g);});}});
 onDestroy(()=>{generation++;reset();activeResourceCount.set(null);});
 function tab(next:'overview'|'yaml'|'events'){const url=new URL(page.url.href);url.searchParams.set('tab',next);goto(url.pathname+url.search,{replace:true,reset:false});}
 function select(item:RawResource){if(!descriptor?.verbs.includes('get'))return;goto(`${genericPath(clusterId,target)}/${encodeURIComponent(item.metadata.namespace||'_cluster')}/${encodeURIComponent(item.metadata.name)}${page.url.search}`);}
</script>
{#if error}<div class="clusters-scroll"><a class="detail-sub-link" href={catalogPath(clusterId)}>{tr(loc,'Каталог API','API Catalog')}</a><ErrorState type="error" message={error} actionLabel={tr(loc,'Обновить','Refresh')} onAction={()=>descriptor?refresh():bootstrap(generation)}/></div>
{:else if selected&&descriptor}<GenericResourceInspector {clusterId} {descriptor} resources={catalog} resource={selected} {activeTab} onTabChange={tab} onClose={()=>goto(genericPath(clusterId,target)+page.url.search)}/>
{:else if presentation&&descriptor}<div class="generic-status"><a class="detail-sub-link" href={catalogPath(clusterId)}>{tr(loc,'Каталог API','API Catalog')}</a><span>{descriptor.group||'core'}/{descriptor.version} · {streamStatus}{loading?tr(loc,' · Обновление…',' · Refreshing…'):''}</span></div><ResourceTable presentation={presentation.schema} items={presentation.items} selectionEnabled={descriptor.verbs.includes('get')} {loading} onSelect={select} onRefresh={()=>refresh()}/>
{:else}<div class="clusters-scroll">{tr(loc,'Загрузка API ресурса…','Loading API resource…')}</div>{/if}
<style>.generic-status{display:flex;gap:16px;flex-wrap:wrap;padding:8px 20px;font-size:12px;color:var(--text-muted);overflow-wrap:anywhere}</style>
