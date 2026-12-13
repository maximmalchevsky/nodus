import { get } from 'svelte/store';
import { request, ApiClientError } from './client';
import { localeStore, tr } from '../i18n';
import type { ResourceTarget, DiscoveryResponse, GenericCollectionResponse, GenericDetailResponse } from './types';
export const targetKey = (t: ResourceTarget) => JSON.stringify([t.group,t.version,t.resource]);
export const targetPath = (t: ResourceTarget) => [t.group || '_core',t.version,t.resource].map(encodeURIComponent).join('/');
export const catalogPath = (id: string) => `/c/${encodeURIComponent(id)}/api`;
export const genericPath = (id: string,t: ResourceTarget) => `${catalogPath(id)}/${targetPath(t)}`;
const endpoint = (id: string,t: ResourceTarget) => `/api/v1/clusters/${encodeURIComponent(id)}/api-resources/${targetPath(t)}`;
export function getDiscovery(id: string, signal?: AbortSignal, refresh = false) { return request<DiscoveryResponse>(`/api/v1/clusters/${encodeURIComponent(id)}/discovery${refresh?'?refresh=1':''}`,{signal}); }
export function getGenericPage(id: string,t: ResourceTarget,ns: string,token = '',signal?: AbortSignal) {const q=new URLSearchParams({namespace:ns,view:'table'});if(token)q.set('continue',token);return request<GenericCollectionResponse>(`${endpoint(id,t)}?${q}`,{signal});}
export async function getAllGeneric(id: string,t: ResourceTarget,ns: string,signal?: AbortSignal): Promise<GenericCollectionResponse> {
 const loc = get(localeStore);
 for(let attempt=0;attempt<2;attempt++) {
  try {
   let result: GenericCollectionResponse | undefined; let token='';let schema='';const tokens=new Set<string>();const identities=new Set<string>();
   do {
    const page=await getGenericPage(id,t,ns,token,signal);
    if(targetKey(page.target)!==targetKey(t)||!Array.isArray(page.rows)||!Array.isArray(page.columns))throw new ApiClientError(502,'INVALID_UPSTREAM_RESPONSE',tr(loc,'Некорректный ответ таблицы','Invalid table response'));
    const current=JSON.stringify([page.view,page.columns.map(c=>[c.name,c.type,c.format,c.priority,c.description])]);
    if(result && (result.resourceVersion!==page.resourceVersion||schema!==current))throw new ApiClientError(410,'SNAPSHOT_CHANGED',tr(loc,'Снимок таблицы изменился','Table snapshot changed'));
    if(!result){schema=current;result={...page,columns:page.columns,rows:[]};}
    for(const row of page.rows) {const key=row.metadata.uid||JSON.stringify([row.metadata.namespace,row.metadata.name]);if(identities.has(key))throw new ApiClientError(502,'INVALID_UPSTREAM_RESPONSE',tr(loc,'Повтор объекта между страницами','Duplicate object across pages'));identities.add(key);result.rows.push(row);}
    token=page.continue||'';if(token&&tokens.has(token))throw new ApiClientError(502,'INVALID_UPSTREAM_RESPONSE',tr(loc,'Повтор continuation token','Duplicate continuation token'));tokens.add(token);
   } while(token);
   return {...result!,continue:undefined};
  } catch(error) {if(attempt===0 && error instanceof ApiClientError && error.status===410)continue;throw error;}
 }
 throw new Error(tr(loc,'Не удалось получить согласованный снимок','Failed to load a consistent snapshot'));
}
export function getGeneric(id:string,t:ResourceTarget,ns:string,name:string,signal?:AbortSignal) {return request<GenericDetailResponse>(`${endpoint(id,t)}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`,{signal});}
export function getGenericYAML(id:string,t:ResourceTarget,ns:string,name:string,signal?:AbortSignal) {return request<string>(`${endpoint(id,t)}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/yaml`,{signal});}
