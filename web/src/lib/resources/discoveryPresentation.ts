import { get } from 'svelte/store';
import type { DiscoveredResource, GenericCollectionResponse, RawResource } from '../api/types';
import type { ColumnDefinition } from './schemaRegistry';
import { formatAge } from './schemaRegistry';
import { genericPath } from '../api/discovery';
import { resourceReferencePath } from './resourceLinks';
import { localeStore, tr, type AppLocale } from '../i18n';
export interface TablePresentation {displayName:string;scope:'Cluster'|'Namespaced';columns:ColumnDefinition[];getSummary:(items:RawResource[])=>{text:string}}
export function collectionPresentation(d:DiscoveredResource,page:GenericCollectionResponse,loc:AppLocale=get(localeStore)):{schema:TablePresentation;items:RawResource[]} {
 const columns:ColumnDefinition[]=[{id:'name',header:tr(loc,'Имя','Name'),accessor:r=>r.metadata.name}];
 if(d.namespaced)columns.push({id:'namespace',header:'Namespace',accessor:r=>r.metadata.namespace||'—'});
 if(page.view==='table')page.columns.forEach((c,index)=>{if(c.format==='name')return;const isNumeric=c.type==='integer'||c.type==='number'||c.name.toLowerCase()==='age';columns.push({id:`cell-${index}-${c.name}`,header:c.name,align:isNumeric?'right':undefined,defaultVisible:!c.priority,accessor:r=>{const value=(r.tableCells as unknown[])[index];return typeof value==='number'?value:value===null||value===undefined?'—':typeof value==='string'?value:JSON.stringify(value);}});});
 else columns.push({id:'age',header:tr(loc,'Возраст','Age'),align:'right',accessor:r=>formatAge(r.metadata.creationTimestamp)});
 const items=page.rows.map(row=>({apiVersion:d.group?`${d.group}/${d.version}`:d.version,kind:d.kind,metadata:row.metadata,tableCells:row.cells}));
 return {items,schema:{displayName:`${d.kind} · ${d.group||'core'}/${d.version}`,scope:d.namespaced?'Namespaced':'Cluster',columns,getSummary:()=>({text:page.view==='table'?tr(loc,'колонки Kubernetes','Kubernetes columns'):'metadata'})}};
}
export function discoveredReferencePath(id:string,ref:{apiVersion?:string;kind?:string;name?:string},ns:string|undefined,resources:DiscoveredResource[]):string|null {
 const known=resourceReferencePath(id,ref,ns);if(known)return known;
 if(!ref.apiVersion||!ref.kind||!ref.name)return null;
 const matches=resources.filter(d=>(d.group?`${d.group}/${d.version}`:d.version)===ref.apiVersion&&d.kind===ref.kind&&!d.canonicalResource);
 if(matches.length!==1)return null;const d=matches[0];if(d.namespaced&&(!ns||ns==='*'||ns==='_cluster'))return null;
 return `${genericPath(id,d)}/${encodeURIComponent(d.namespaced?ns!:'_cluster')}/${encodeURIComponent(ref.name)}`;
}
