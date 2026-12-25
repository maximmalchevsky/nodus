import { ApiClientError } from '../../api/client';
import { genericPath, targetKey } from '../../api/discovery';
import type { DiscoveredResource, DiscoveryResponse, GenericRow } from '../../api/types';

import { definitionsTarget as CRD_TARGET } from '../../api/customResources';
export { CRD_TARGET };
export interface CustomResourceItem { resource: DiscoveredResource; showVersion: boolean }
export interface CustomResourceGroup { group: string; items: CustomResourceItem[] }
export type CustomResourceLoadStatus = 'idle' | 'loading' | 'ready' | 'forbidden' | 'error';

const DEF_TERMS = ['definitions', 'определения', 'crd', 'crds', 'customresourcedefinitions', 'apiextensions.k8s.io', 'custom resources', 'кастомные ресурсы', 'пользовательские ресурсы', 'ресурсы crd'];

export function isForbiddenError(err: unknown): boolean {
	if (err instanceof ApiClientError) return err.status === 403 || err.code === 'FORBIDDEN';
	const rec = err && typeof err === 'object' ? (err as { status?: unknown; code?: unknown }) : null;
	return Boolean(rec && (rec.status === 403 || rec.code === 'FORBIDDEN'));
}

export const isApiPathActive = (pathname: string, basePath: string): boolean =>
	pathname === basePath || pathname.startsWith(`${basePath}/`);

export function buildCustomResourceHref(clusterId: string, target: Pick<DiscoveredResource, 'group' | 'version' | 'resource' | 'namespaced'>, currentNs?: string | null): string {
	const base = genericPath(clusterId, target);
	const ns = currentNs?.trim();
	return target.namespaced && ns && ns !== '*' && ns !== '_cluster' ? `${base}?ns=${encodeURIComponent(ns)}` : base;
}

export const definitionsMatchFilter = (rawQuery: string): boolean => {
	const q = rawQuery.trim().toLowerCase();
	return !q || DEF_TERMS.some((term) => term.includes(q));
};

export function matchCustomResourceGroups(discovery: DiscoveryResponse, crdRows: GenericRow[]): { groups: CustomResourceGroup[]; partial: boolean } {
	const crdNames = new Set(crdRows.map((row) => row.metadata?.name).filter((n): n is string => typeof n === 'string' && n.length > 0));
	const seen = new Set<string>();
	const versions = new Map<string, number>();
	const matched: DiscoveredResource[] = [];
	for (const d of discovery.resources || []) {
		if (!d.group || d.canonicalResource || (d.group === CRD_TARGET.group && d.resource === CRD_TARGET.resource)) continue;
		const pair = `${d.resource}.${d.group}`;
		if (!crdNames.has(pair)) continue;
		const key = targetKey(d);
		if (seen.has(key)) continue;
		seen.add(key);
		matched.push(d);
		versions.set(pair, (versions.get(pair) || 0) + 1);
	}
	const byGroup = new Map<string, CustomResourceItem[]>();
	for (const d of matched) {
		const list = byGroup.get(d.group) ?? [];
		list.push({ resource: d, showVersion: (versions.get(`${d.resource}.${d.group}`) || 0) > 1 });
		byGroup.set(d.group, list);
	}
	const groups = [...byGroup.entries()]
		.sort(([a], [b]) => a.localeCompare(b))
		.map(([group, items]) => ({ group, items: items.sort((a, b) => a.resource.kind.localeCompare(b.resource.kind) || a.resource.version.localeCompare(b.resource.version)) }));
	return { groups, partial: Boolean(discovery.partial) };
}

export function filterCustomResourceGroups(groups: CustomResourceGroup[], rawQuery: string): CustomResourceGroup[] {
	const q = rawQuery.trim().toLowerCase();
	if (!q) return groups;
	return groups
		.map((g) => ({ group: g.group, items: g.items.filter(({ resource: d }) => `${d.kind} ${d.resource} ${d.group} ${d.version}`.toLowerCase().includes(q)) }))
		.filter((g) => g.items.length > 0);
}
