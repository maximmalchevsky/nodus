import type { RawResource, ResourceKind } from '../api/types';
import type { AppLocale } from '../i18n';
import { ALL_RESOURCE_KINDS, getSchema } from './schemaRegistry';

/**
 * Searchable Kubernetes resource kinds for Command Palette.
 * Strictly EXCLUDES 'secrets' so secret contents or keys are never pre-fetched for search.
 */
export const SEARCHABLE_RESOURCE_KINDS: ResourceKind[] = [
	'pods',
	'deployments',
	'services',
	'ingresses',
	'nodes',
	'statefulsets',
	'daemonsets',
	'replicasets',
	'jobs',
	'cronjobs',
	'configmaps',
	'namespaces',
	'persistentvolumeclaims',
	'events'
];

export type PaletteCategory = 'section' | 'resource' | 'action';

export interface PaletteEntry {
	id: string;
	category: PaletteCategory;
	title: string;
	subtitle: string;
	href?: string;
	keywords: string;
	iconKey?: string;
	resourceKind?: ResourceKind;
	onExecute?: () => void;
}

export function buildSectionEntries(
	clusterId: string | null,
	hasPortForward: boolean,
	loc: AppLocale = 'ru'
): PaletteEntry[] {
	const en = loc === 'en';
	const entries: PaletteEntry[] = [
		{
			id: 'global:clusters',
			category: 'section',
			title: en ? 'Cluster Connections' : 'Подключения к кластерам',
			subtitle: en ? 'Cluster list and kubeconfig import' : 'Список кластеров и импорт kubeconfig',
			href: '/clusters',
			keywords: 'clusters подключения kubeconfig список кластеров connections',
			iconKey: 'clusters'
		},
		{
			id: 'global:settings',
			category: 'section',
			title: en ? 'Interface Settings' : 'Настройки интерфейса',
			subtitle: en ? 'Language, shortcuts, theme, and table density' : 'Тема, язык, горячие клавиши и плотность таблиц',
			href: '/settings',
			keywords: 'settings настройки тема язык клавиши theme density locale shortcuts',
			iconKey: 'settings'
		}
	];

	if (!clusterId) return entries;

	const cSeg = encodeURIComponent(clusterId);
	const clusterSections: PaletteEntry[] = [
		{
			id: `section:${clusterId}:overview`,
			category: 'section',
			title: en ? 'Cluster Overview' : 'Обзор кластера',
			subtitle: en ? 'CPU, RAM, nodes, warnings, and certificates' : 'CPU, RAM, узлы, warnings и сертификаты',
			href: `/c/${cSeg}`,
			keywords: 'overview обзор кластера summary metrics nodes certificates',
			iconKey: 'overview'
		},
		{
			id: `section:${clusterId}:topology`,
			category: 'section',
			title: en ? 'Network Topology' : 'Карта связей (Топология)',
			subtitle: en ? 'Ingress → Service → EndpointSlice → Pod and Workloads' : 'Ingress → Service → EndpointSlice → Pod и Workloads',
			href: `/c/${cSeg}/topology`,
			keywords: 'topology map карта связей схема ingress service pod deployment replicaset',
			iconKey: 'topology'
		},
		{
			id: `section:${clusterId}:api`,
			category: 'section',
			title: en ? 'API Catalog (Discovery)' : 'Каталог API (Discovery)',
			subtitle: en ? 'All cluster API types and CRDs' : 'Все типы API и CRD в кластере',
			href: `/c/${cSeg}/api`,
			keywords: 'api catalog discovery crd каталог ресурсов',
			iconKey: 'api'
		},
		{
			id: `section:${clusterId}:certificates`,
			category: 'section',
			title: en ? 'TLS Certificates Calendar' : 'Календарь TLS-сертификатов',
			subtitle: en ? 'cert-manager and Ingress expiration dates' : 'Сроки истечения cert-manager и Ingress',
			href: `/c/${cSeg}/certificates`,
			keywords: 'certificates tls cert-manager сертификаты календарь',
			iconKey: 'certificates'
		}
	];

	if (hasPortForward) {
		clusterSections.push({
			id: `section:${clusterId}:port-forward`,
			category: 'section',
			title: en ? 'Port-forward Sessions' : 'Сессии port-forward',
			subtitle: en ? 'Local TCP port tunnels' : 'Локальные TCP-пробросы портов',
			href: `/c/${cSeg}/port-forward`,
			keywords: 'port-forward forward туннели проброс портов',
			iconKey: 'port-forward'
		});
	}

	const resourceSections: PaletteEntry[] = ALL_RESOURCE_KINDS.map((k) => {
		const schema = getSchema(k);
		return {
			id: `section:${clusterId}:${k}`,
			category: 'section',
			title: schema.displayName,
			subtitle: `${schema.kind} · ${schema.scope === 'Cluster' ? (en ? 'cluster-scoped' : 'весь кластер') : 'namespaced'}`,
			href: `/c/${cSeg}/resources/${encodeURIComponent(k)}`,
			keywords: `${schema.displayName} ${schema.kind} ${k}`,
			iconKey: k,
			resourceKind: k
		};
	});

	return [...clusterSections, ...resourceSections, ...entries];
}

export function buildResourceEntries(
	clusterId: string,
	kind: ResourceKind,
	items: RawResource[],
	onOpenBottomLogs?: (kind: 'pods' | 'deployments', item: RawResource) => void,
	loc: AppLocale = 'ru'
): PaletteEntry[] {
	const en = loc === 'en';
	if ((kind as string) === 'secrets') return [];
	const schema = getSchema(kind);
	const cSeg = encodeURIComponent(clusterId);
	const rSeg = encodeURIComponent(kind);
	const out: PaletteEntry[] = [];

	for (const item of items) {
		const name = item.metadata?.name;
		if (!name) continue;
		const ns = item.metadata?.namespace;
		const nsSeg = encodeURIComponent(ns || '_cluster');
		const baseHref = `/c/${cSeg}/resources/${rSeg}/${nsSeg}/${encodeURIComponent(name)}`;
		const sub = ns ? `${schema.kind} · ${ns}` : `${schema.kind} · cluster`;

		out.push({
			id: `res:${kind}:${ns || '_cluster'}:${name}:overview`,
			category: 'resource',
			title: name,
			subtitle: sub,
			href: baseHref,
			keywords: `${name} ${ns || ''} ${schema.kind} ${kind}`,
			iconKey: kind,
			resourceKind: kind
		});

		out.push({
			id: `res:${kind}:${ns || '_cluster'}:${name}:yaml`,
			category: 'action',
			title: `${name} — YAML`,
			subtitle: `${en ? 'Open manifest' : 'Открыть манифест'} · ${sub}`,
			href: `${baseHref}?tab=yaml`,
			keywords: `${name} ${ns || ''} yaml манифест ${schema.kind}`,
			iconKey: kind,
			resourceKind: kind
		});

		if (kind === 'pods' || kind === 'deployments') {
			out.push({
				id: `res:${kind}:${ns || '_cluster'}:${name}:logs`,
				category: 'action',
				title: en ? `${name} — Logs` : `${name} — Логи`,
				subtitle: `${en ? 'Open logs' : 'Открыть логи'} · ${sub}`,
				href: `${baseHref}?tab=logs`,
				keywords: `${name} ${ns || ''} logs логи ${schema.kind}`,
				iconKey: kind,
				resourceKind: kind
			});

			if (onOpenBottomLogs) {
				out.push({
					id: `res:${kind}:${ns || '_cluster'}:${name}:bottom-logs`,
					category: 'action',
					title: en ? `${name} — Logs in bottom panel` : `${name} — Логи в нижней панели`,
					subtitle: `${en ? 'Pin logs to bottom dock' : 'Закрепить логи внизу'} · ${sub}`,
					keywords: `${name} ${ns || ''} bottom dock логи панель ${schema.kind}`,
					iconKey: kind,
					resourceKind: kind,
					onExecute: () => onOpenBottomLogs(kind, item)
				});
			}
		}
	}
	return out;
}

export function matchPaletteEntries(entries: PaletteEntry[], rawQuery: string, limit = 40): PaletteEntry[] {
	const q = rawQuery.trim().toLowerCase();
	if (!q) {
		return entries.slice(0, limit);
	}
	const tokens = q.split(/\s+/).filter(Boolean);
	const scored: { entry: PaletteEntry; score: number }[] = [];

	for (const entry of entries) {
		const titleLower = entry.title.toLowerCase();
		const hay = `${entry.title} ${entry.subtitle} ${entry.keywords}`.toLowerCase();
		if (!tokens.every((t) => hay.includes(t))) continue;

		let score = 0;
		if (titleLower === q) score += 100;
		else if (titleLower.startsWith(q)) score += 60;
		else if (titleLower.includes(q)) score += 30;
		if (entry.category === 'resource') score += 10;
		else if (entry.category === 'section') score += 5;

		scored.push({ entry, score });
	}

	scored.sort((a, b) => b.score - a.score || a.entry.title.localeCompare(b.entry.title));
	return scored.slice(0, limit).map((s) => s.entry);
}
