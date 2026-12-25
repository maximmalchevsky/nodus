import type { ClusterSummary, RawResource, ResourceKind } from '../api/types';
import { tr, type AppLocale } from '../i18n';
import type { NavItemEntry } from '../stores/navigation';
import { ALL_RESOURCE_KINDS, getSchema, isValidResourceKind } from './schemaRegistry';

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

export type PaletteCategory = 'section' | 'resource' | 'action' | 'recent' | 'cluster';

export interface PaletteEntry {
	id: string;
	category: PaletteCategory;
	title: string;
	subtitle: string;
	href?: string;
	keywords: string;
	iconKey?: string;
	resourceKind?: ResourceKind;
	preserveNamespace?: boolean;
	badge?: string;
	shortcut?: string;
	statusTone?: 'running' | 'warn' | 'error' | 'muted';
	dedupeKey?: string;
	priority?: number;
	onExecute?: () => void;
}

export interface CurrentPodTarget {
	resourceKind: 'pods';
	namespace: string;
	name: string;
	activeTab?: string | null;
}

function parseLocalUrl(rawHref: string): URL | null {
	if (!rawHref || !rawHref.startsWith('/') || rawHref.startsWith('//')) {
		return null;
	}
	try {
		const url = new URL(rawHref, 'http://localhost');
		if (url.origin !== 'http://localhost' || !url.pathname.startsWith('/')) {
			return null;
		}
		return url;
	} catch {
		return null;
	}
}

function extractClusterIdFromPath(pathname: string): string | null {
	const match = pathname.match(/^\/c\/([^/]+)(?:\/|$)/);
	if (!match) return null;
	try {
		return decodeURIComponent(match[1]);
	} catch {
		return null;
	}
}

function parseResourceHrefIdentity(
	pathname: string
): { clusterId: string; kind: ResourceKind; namespace: string; name: string } | null {
	const match = pathname.match(/^\/c\/([^/]+)\/resources\/([^/]+)\/([^/]+)\/([^/]+)\/?$/);
	if (!match) return null;
	try {
		const clusterId = decodeURIComponent(match[1]);
		const kind = decodeURIComponent(match[2]);
		const namespace = decodeURIComponent(match[3]);
		const name = decodeURIComponent(match[4]);
		if (!clusterId || !name || !isValidResourceKind(kind)) return null;
		return { clusterId, kind, namespace: namespace || '_cluster', name };
	} catch {
		return null;
	}
}

function normalizeHrefForDedupe(rawHref: string): string | null {
	const url = parseLocalUrl(rawHref);
	if (!url) return null;
	const pathname = url.pathname.length > 1 ? url.pathname.replace(/\/+$/, '') : url.pathname;
	const params = new URLSearchParams(url.search);
	params.sort();
	const qs = params.toString();
	return qs ? `${pathname}?${qs}` : pathname;
}

function extractServerHost(server: string): string {
	if (!server) return '';
	try {
		return new URL(server).host || server;
	} catch {
		return server;
	}
}

function describeClusterStatus(
	status: ClusterSummary['status'],
	loc: AppLocale
): { label: string; tone: 'running' | 'warn' | 'error' | 'muted' } {
	switch (status) {
		case 'connected':
			return { label: tr(loc, 'Подключён', 'Connected'), tone: 'running' };
		case 'unreachable':
			return { label: tr(loc, 'Недоступен', 'Unreachable'), tone: 'error' };
		case 'tls-error':
			return { label: tr(loc, 'Ошибка TLS', 'TLS error'), tone: 'error' };
		case 'unauthorized':
			return { label: tr(loc, 'Ошибка доступа', 'Unauthorized'), tone: 'warn' };
		default:
			return { label: tr(loc, 'Неизвестно', 'Unknown'), tone: 'muted' };
	}
}

export function resolvePaletteHref(
	entry: PaletteEntry,
	activeClusterId: string | null,
	currentNs: string | null
): string | null {
	if (!entry.href) return null;
	const target = parseLocalUrl(entry.href);
	if (!target) return null;

	if (entry.preserveNamespace === false) {
		return target.pathname + target.search;
	}

	const ns = currentNs?.trim();
	if (ns && ns !== '*' && ns !== '_cluster' && !target.searchParams.has('ns')) {
		const targetClusterId = extractClusterIdFromPath(target.pathname);
		if (targetClusterId && (!activeClusterId || targetClusterId === activeClusterId)) {
			target.searchParams.set('ns', ns);
		}
	}

	return target.pathname + target.search;
}

export function buildClusterEntries(
	clusters: ClusterSummary[],
	activeClusterId: string | null,
	loc: AppLocale = 'ru'
): PaletteEntry[] {
	const out: PaletteEntry[] = [];
	const hasActiveCluster = Boolean(activeClusterId);

	for (const cluster of clusters) {
		if (!cluster?.id) continue;
		if (activeClusterId && cluster.id === activeClusterId) continue;

		const display = cluster.displayName || cluster.context || cluster.id;
		const host = extractServerHost(cluster.server);
		const status = describeClusterStatus(cluster.status, loc);
		const subtitleParts = [
			cluster.context && cluster.context !== display ? cluster.context : '',
			host,
			status.label
		].filter(Boolean);

		out.push({
			id: `cluster-switch:${cluster.id}`,
			category: 'cluster',
			title: hasActiveCluster
				? tr(loc, `Переключить на ${display}`, `Switch to ${display}`)
				: tr(loc, `Открыть ${display}`, `Open ${display}`),
			subtitle: subtitleParts.join(' · ') || cluster.id,
			href: `/c/${encodeURIComponent(cluster.id)}/resources/pods`,
			keywords: `${display} ${cluster.context || ''} ${host} ${cluster.id} ${status.label} cluster switch open кластер переключить`,
			iconKey: 'clusters',
			preserveNamespace: false,
			statusTone: status.tone,
			dedupeKey: `cluster-switch:${cluster.id}`
		});
	}

	return out;
}

export function buildRecentEntries(
	clusterId: string | null,
	recentItems: NavItemEntry[],
	loc: AppLocale = 'ru'
): PaletteEntry[] {
	if (!clusterId || !Array.isArray(recentItems) || recentItems.length === 0) return [];

	const sorted = recentItems
		.filter((item) => item && item.clusterId === clusterId && item.kind === 'resource')
		.slice()
		.sort((a, b) => (b.updatedAt || 0) - (a.updatedAt || 0));

	const out: PaletteEntry[] = [];
	for (const item of sorted) {
		if (!item.id || !item.label || !item.href) continue;
		const parsed = parseLocalUrl(item.href);
		if (!parsed) continue;
		if (extractClusterIdFromPath(parsed.pathname) !== clusterId) continue;

		const hrefIdentity = parseResourceHrefIdentity(parsed.pathname);
		const kind =
			item.resourceKind && isValidResourceKind(item.resourceKind)
				? item.resourceKind
				: hrefIdentity?.kind;
		if (item.resourceKind && !isValidResourceKind(item.resourceKind)) continue;

		const schema = kind ? getSchema(kind) : null;
		const nsFromHref = hrefIdentity?.namespace;
		const rawNs =
			schema?.scope === 'Cluster'
				? undefined
				: nsFromHref && nsFromHref !== '_cluster'
					? nsFromHref
					: item.sublabel && item.sublabel !== schema?.displayName
						? item.sublabel
						: undefined;

		const subtitle = schema
			? rawNs
				? `${schema.kind} · ${rawNs}`
				: `${schema.kind} · ${schema.scope === 'Cluster' ? 'cluster' : tr(loc, 'недавний', 'recent')}`
			: item.sublabel || tr(loc, 'Недавний объект', 'Recent resource');

		const nsKey = schema?.scope === 'Cluster' ? '_cluster' : rawNs || nsFromHref || '_cluster';
		const dedupeKey =
			kind && hrefIdentity
				? `resource:${clusterId}:${kind}:${hrefIdentity.namespace}:${hrefIdentity.name}`
				: kind
					? `resource:${clusterId}:${kind}:${nsKey}:${item.label}`
					: `recent:${clusterId}:${item.id}`;

		out.push({
			id: `recent:${clusterId}:${item.id}`,
			category: 'recent',
			title: item.label,
			subtitle,
			href: parsed.pathname + parsed.search,
			keywords: `${item.label} ${rawNs || ''} ${schema?.kind || ''} ${kind || ''} recent недавний недавние`,
			iconKey: kind || item.iconKey,
			resourceKind: kind,
			preserveNamespace: false,
			dedupeKey
		});
	}

	return out;
}

export function buildCurrentPodActionEntries(
	clusterId: string | null,
	target: CurrentPodTarget | null,
	options: {
		currentNamespace?: string | null;
		rawPod?: RawResource | null;
		onOpenBottomLogs?: (pod: RawResource) => void;
		onOpenBottomEvents?: (pod: RawResource) => void;
	} = {},
	loc: AppLocale = 'ru'
): PaletteEntry[] {
	if (
		!clusterId ||
		!target ||
		target.resourceKind !== 'pods' ||
		!target.name ||
		!target.namespace ||
		target.namespace === '_cluster'
	) {
		return [];
	}

	const cSeg = encodeURIComponent(clusterId);
	const nsSeg = encodeURIComponent(target.namespace);
	const nameSeg = encodeURIComponent(target.name);
	const baseHref = `/c/${cSeg}/resources/pods/${nsSeg}/${nameSeg}`;
	const currentPodSub = `${tr(loc, 'Текущий Pod', 'Current Pod')} · ${target.namespace}`;
	const nsMatch =
		!options.currentNamespace ||
		options.currentNamespace === '*' ||
		options.currentNamespace === target.namespace;
	const activeLabel = tr(loc, 'Открыто', 'Active');
	const activeTab = target.activeTab || 'overview';
	const keyPrefix = `action:${clusterId}:pods:${target.namespace}:${target.name}`;

	const out: PaletteEntry[] = [
		{
			id: `current-pod:${target.namespace}:${target.name}:logs`,
			category: 'action',
			title: tr(loc, `${target.name} — Логи`, `${target.name} — Logs`),
			subtitle: `${tr(loc, 'Открыть логи', 'Open logs')} · ${currentPodSub}`,
			href: `${baseHref}?tab=logs`,
			keywords: `${target.name} ${target.namespace} Pod pods logs логи текущий current`,
			iconKey: 'action-logs',
			resourceKind: 'pods',
			preserveNamespace: nsMatch,
			badge: activeTab === 'logs' ? activeLabel : undefined,
			dedupeKey: `${keyPrefix}:logs`,
			priority: 8
		},
		{
			id: `current-pod:${target.namespace}:${target.name}:events`,
			category: 'action',
			title: tr(loc, `${target.name} — Events`, `${target.name} — Events`),
			subtitle: `${tr(loc, 'Открыть события', 'Open events')} · ${currentPodSub}`,
			href: `${baseHref}?tab=events`,
			keywords: `${target.name} ${target.namespace} Pod pods events события текущий current`,
			iconKey: 'action-events',
			resourceKind: 'pods',
			preserveNamespace: nsMatch,
			badge: activeTab === 'events' ? activeLabel : undefined,
			dedupeKey: `${keyPrefix}:events`,
			priority: 8
		},
		{
			id: `current-pod:${target.namespace}:${target.name}:yaml`,
			category: 'action',
			title: `${target.name} — YAML`,
			subtitle: `${tr(loc, 'Открыть манифест', 'Open manifest')} · ${currentPodSub}`,
			href: `${baseHref}?tab=yaml`,
			keywords: `${target.name} ${target.namespace} Pod pods yaml манифест текущий current`,
			iconKey: 'action-yaml',
			resourceKind: 'pods',
			preserveNamespace: nsMatch,
			badge: activeTab === 'yaml' ? activeLabel : undefined,
			dedupeKey: `${keyPrefix}:yaml`,
			priority: 8
		}
	];

	const rawPod = options.rawPod;
	if (
		rawPod &&
		rawPod.metadata?.name === target.name &&
		rawPod.metadata?.namespace === target.namespace
	) {
		const matchedPod: RawResource = rawPod;
		if (options.onOpenBottomLogs) {
			const onOpenBottomLogs = options.onOpenBottomLogs;
			out.push({
				id: `current-pod:${target.namespace}:${target.name}:bottom-logs`,
				category: 'action',
				title: tr(loc, `${target.name} — Логи в нижней панели`, `${target.name} — Logs in bottom panel`),
				subtitle: `${tr(loc, 'Закрепить логи внизу', 'Pin logs to bottom dock')} · ${currentPodSub}`,
				keywords: `${target.name} ${target.namespace} Pod pods bottom dock логи панель текущий current`,
				iconKey: 'action-logs',
				resourceKind: 'pods',
				dedupeKey: `${keyPrefix}:bottom-logs`,
				priority: 7,
				onExecute: () => onOpenBottomLogs(matchedPod)
			});
		}

		if (options.onOpenBottomEvents) {
			const onOpenBottomEvents = options.onOpenBottomEvents;
			out.push({
				id: `current-pod:${target.namespace}:${target.name}:bottom-events`,
				category: 'action',
				title: tr(loc, `${target.name} — Events в нижней панели`, `${target.name} — Events in bottom panel`),
				subtitle: `${tr(loc, 'Закрепить события внизу', 'Pin events to bottom dock')} · ${currentPodSub}`,
				keywords: `${target.name} ${target.namespace} Pod pods bottom dock events события панель текущий current`,
				iconKey: 'action-events',
				resourceKind: 'pods',
				dedupeKey: `${keyPrefix}:bottom-events`,
				priority: 6,
				onExecute: () => onOpenBottomEvents(matchedPod)
			});
		}
	}

	return out;
}

export function buildSectionEntries(
	clusterId: string | null,
	hasPortForward: boolean,
	loc: AppLocale = 'ru',
	hasLoki = false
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
			iconKey: 'clusters',
			preserveNamespace: false,
			dedupeKey: 'global:clusters'
		},
		{
			id: 'global:fleet',
			category: 'section',
			title: en ? 'Fleet Overview' : 'Обзор всех кластеров',
			subtitle: en ? 'Multi-cluster inventory, search, and compare' : 'Сводка, поиск и сравнение кластеров',
			href: '/fleet',
			keywords: 'fleet multi-cluster compare overview search все кластеры сравнение флот',
			iconKey: 'fleet',
			preserveNamespace: false,
			dedupeKey: 'global:fleet'
		},
		{
			id: 'global:rbac-builder',
			category: 'section',
			title: en ? 'RBAC builder' : 'Конструктор RBAC',
			subtitle: en ? 'Export roles and bindings as YAML' : 'Манифесты ролей и привязок в YAML',
			href: '/rbac',
			keywords: 'yaml manifest rbac role rolebinding clusterrole clusterrolebinding serviceaccount права роли привязки ямл',
			iconKey: 'access',
			preserveNamespace: false,
			dedupeKey: 'global:rbac-builder'
		},
		{
			id: 'global:settings',
			category: 'section',
			title: en ? 'Interface Settings' : 'Настройки интерфейса',
			subtitle: en ? 'Language, shortcuts, theme, and table density' : 'Тема, язык, горячие клавиши и плотность таблиц',
			href: '/settings',
			keywords: 'settings настройки тема язык клавиши theme density locale shortcuts',
			iconKey: 'settings',
			preserveNamespace: false,
			dedupeKey: 'global:settings'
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
			iconKey: 'overview',
			dedupeKey: `section:${clusterId}:overview`
		},
		{
			id: `section:${clusterId}:topology`,
			category: 'section',
			title: en ? 'Network Topology' : 'Карта связей (Топология)',
			subtitle: en ? 'Ingress → Service → EndpointSlice → Pod and Workloads' : 'Ingress → Service → EndpointSlice → Pod и Workloads',
			href: `/c/${cSeg}/topology`,
			keywords: 'topology map карта связей схема ingress service pod deployment replicaset',
			iconKey: 'topology',
			dedupeKey: `section:${clusterId}:topology`
		},
		{
			id: `section:${clusterId}:api`,
			category: 'section',
			title: en ? 'API Catalog (Discovery)' : 'Каталог API (Discovery)',
			subtitle: en ? 'All cluster API types and CRDs' : 'Все типы API и CRD в кластере',
			href: `/c/${cSeg}/api`,
			keywords: 'api catalog discovery crd каталог ресурсов',
			iconKey: 'api',
			dedupeKey: `section:${clusterId}:api`
		},
		{
			id: `section:${clusterId}:gitops`,
			category: 'section',
			title: 'GitOps',
			subtitle: en ? 'Argo CD and Flux deployments' : 'Развёртывания Argo CD и Flux',
			href: `/c/${cSeg}/gitops`,
			keywords: 'gitops argocd argo cd flux kustomization helmrelease gitrepository sync reconcile синхронизация',
			iconKey: 'gitops',
			dedupeKey: `section:${clusterId}:gitops`
		},
		{
			id: `section:${clusterId}:helm`,
			category: 'section',
			title: 'Helm',
			subtitle: en ? 'Releases and revision history' : 'Релизы и история ревизий',
			href: `/c/${cSeg}/helm`,
			keywords: 'helm chart releases values manifest релизы история ревизии чарт',
			iconKey: 'helm',
			dedupeKey: `section:${clusterId}:helm`
		},
		{
			id: `section:${clusterId}:health`,
			category: 'section',
			title: tr(loc, 'Состояние кластера', 'Cluster health'),
			subtitle: tr(loc, 'Сводка проблем по узлам, Pod, Deployment, StatefulSet, Job и PVC', 'Health summary across nodes, Pods, Deployments, StatefulSets, Jobs, and PVCs'),
			href: `/c/${cSeg}/health`,
			keywords: 'health summary status cluster nodes pods deployments statefulsets jobs pvc состояние здоровье кластера сводка',
			iconKey: 'health',
			preserveNamespace: false,
			dedupeKey: `section:${clusterId}:health`
		},
		{
			id: `section:${clusterId}:incidents`,
			category: 'section',
			title: tr(loc, 'Проблемы', 'Issues'),
			subtitle: tr(loc, 'Диагностика сбоев Pod, Deployment, Job и PVC', 'Diagnostics for failing Pods, Deployments, Jobs, and PVCs'),
			href: `/c/${cSeg}/incidents`,
			keywords: 'incidents issues diagnostics проблемы сбои диагностика pending unscheduled crashloop failed pvc',
			iconKey: 'incidents',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:incidents`
		},
		{
			id: `section:${clusterId}:budget`,
			category: 'section',
			title: tr(loc, 'Квоты и лимиты', 'Budget'),
			subtitle: tr(loc, 'ResourceQuota, LimitRange и requests по нагрузкам', 'ResourceQuota, LimitRange, and workload requests'),
			href: `/c/${cSeg}/budget`,
			keywords: 'budget quota resourcequota limitrange requests квоты лимиты бюджет',
			iconKey: 'budget',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:budget`
		},
		{
			id: `section:${clusterId}:usage`,
			category: 'section',
			title: tr(loc, 'Где используется', 'Used by'),
			subtitle: tr(loc, 'Поиск ссылок на ConfigMap, Secret и PVC в Pod-спецификациях', 'Find ConfigMap, Secret, and PVC references in Pod specs'),
			href: `/c/${cSeg}/usage`,
			keywords: 'usage references used by configmap secret pvc где используется ссылки',
			iconKey: 'usage',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:usage`
		},
		{
			id: `section:${clusterId}:hpa`,
			category: 'section',
			title: 'HPA',
			subtitle: tr(loc, 'HorizontalPodAutoscaler (autoscaling/v2): метрики и условия', 'HorizontalPodAutoscaler (autoscaling/v2) metrics and conditions'),
			href: `/c/${cSeg}/hpa`,
			keywords: 'hpa autoscaler horizontalpodautoscaler scaling replicas метрики автоскейлинг',
			iconKey: 'hpa',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:hpa`
		},
		{
			id: `section:${clusterId}:resilience`,
			category: 'section',
			title: tr(loc, 'Устойчивость', 'Resilience'),
			subtitle: tr(loc, 'desired=1, колокация реплик и отсутствие readinessProbe', 'desired=1, colocated replicas, and missing readinessProbes'),
			href: `/c/${cSeg}/resilience`,
			keywords: 'resilience reliability ha single replica colocation readiness устойчивость колокация',
			iconKey: 'resilience',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:resilience`
		},
		{
			id: `section:${clusterId}:maintenance`,
			category: 'section',
			title: tr(loc, 'Обслуживание узла', 'Node maintenance'),
			subtitle: tr(loc, 'PDB, владельцы и локальные тома на узле (без drain)', 'PDBs, owners, and local volumes on a node (read-only)'),
			href: `/c/${cSeg}/maintenance`,
			keywords: 'maintenance node drain pdb local volume обслуживание узел',
			iconKey: 'maintenance',
			preserveNamespace: false,
			dedupeKey: `section:${clusterId}:maintenance`
		},
		{
			id: `section:${clusterId}:policy-trace`,
			category: 'section',
			title: tr(loc, 'Разбор NetworkPolicy', 'Policy trace'),
			subtitle: tr(loc, 'Статическая проверка объявленных TCP правил между Pod', 'Static evaluation of declared TCP rules between Pods'),
			href: `/c/${cSeg}/policy-trace`,
			keywords: 'policy trace networkpolicy tcp ingress egress разбор трассировка политики',
			iconKey: 'policy-trace',
			preserveNamespace: false,
			dedupeKey: `section:${clusterId}:policy-trace`
		},
		{
			id: `section:${clusterId}:yaml-check`,
			category: 'section',
			title: tr(loc, 'Проверка YAML API', 'YAML API check'),
			subtitle: tr(loc, 'Проверка apiVersion и kind по discovery кластера', 'Check apiVersion and kind against cluster discovery'),
			href: `/c/${cSeg}/yaml-check`,
			keywords: 'yaml check manifest apiVersion kind discovery проверка манифест',
			iconKey: 'yaml-check',
			preserveNamespace: false,
			dedupeKey: `section:${clusterId}:yaml-check`
		},
		{
			id: `section:${clusterId}:schedules`,
			category: 'section',
			title: tr(loc, 'Расписания', 'Schedules'),
			subtitle: tr(loc, 'CronJob расписания, следующий запуск и история Job/Pod', 'CronJob schedules, next run estimate, and Job/Pod history'),
			href: `/c/${cSeg}/schedules`,
			keywords: 'schedules cronjob cron next run history jobs расписания крон история',
			iconKey: 'schedules',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:schedules`
		},
		{
			id: `section:${clusterId}:capacity`,
			category: 'section',
			title: en ? 'Capacity Planning' : 'Планирование ёмкости',
			subtitle: en ? 'Node allocatable, requests, limits, headroom, and usage' : 'Allocatable, requests, limits, запас и usage узлов',
			href: `/c/${cSeg}/capacity`,
			keywords: 'capacity planning ёмкость requests limits headroom allocatable usage nodes namespaces запас ресурсы',
			iconKey: 'capacity',
			preserveNamespace: false,
			dedupeKey: `section:${clusterId}:capacity`
		},
		{
			id: `section:${clusterId}:storage`,
			category: 'section',
			title: tr(loc, 'Связи томов', 'Storage map'),
			subtitle: tr(loc, 'StorageClass → PV → PVC → Pods и события монтирования', 'StorageClass → PV → PVC → Pods and mount events'),
			href: `/c/${cSeg}/storage`,
			keywords: 'storage map pvc pv storageclass volume mount связи томов диски хранилище',
			iconKey: 'storage',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:storage`
		},
		{
			id: `section:${clusterId}:access`,
			category: 'section',
			title: en ? 'Access & Policies' : 'Доступ и политики',
			subtitle: en ? 'NetworkPolicy selection and RBAC role rules per Pod' : 'NetworkPolicy и объявленные правила RBAC по Pod',
			href: `/c/${cSeg}/access`,
			keywords: 'access networkpolicy rbac rolebinding clusterrolebinding role clusterrole serviceaccount доступ политики права',
			iconKey: 'access',
			dedupeKey: `section:${clusterId}:access`
		},
		{
			id: `section:${clusterId}:certificates`,
			category: 'section',
			title: en ? 'TLS Certificates Calendar' : 'Календарь TLS-сертификатов',
			subtitle: en ? 'cert-manager and Ingress expiration dates' : 'Сроки истечения cert-manager и Ingress',
			href: `/c/${cSeg}/certificates`,
			keywords: 'certificates tls cert-manager сертификаты календарь',
			iconKey: 'certificates',
			dedupeKey: `section:${clusterId}:certificates`
		},
		{
			id: `section:${clusterId}:audit`,
			category: 'section',
			title: tr(loc, 'Журнал действий Nodus', 'Nodus action journal'),
			subtitle: tr(loc, 'Локальная история действий этого экземпляра Nodus', 'Local history of actions sent through this Nodus instance'),
			href: `/c/${cSeg}/audit`,
			keywords: 'audit journal history actions local журнал действий история аудит',
			iconKey: 'audit',
			preserveNamespace: false,
			dedupeKey: `section:${clusterId}:audit`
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
			iconKey: 'port-forward',
			dedupeKey: `section:${clusterId}:port-forward`
		});
	}

	if (hasLoki) {
		clusterSections.push({
			id: `section:${clusterId}:logs`,
			category: 'section',
			title: tr(loc, 'Поиск по логам (Loki)', 'Log search (Loki)'),
			subtitle: tr(loc, 'Внешний архив логов контейнеров', 'External container log archive'),
			href: `/c/${cSeg}/logs`,
			keywords: 'loki logs search history archive поиск логи архив история контейнеры',
			iconKey: 'action-logs',
			preserveNamespace: true,
			dedupeKey: `section:${clusterId}:logs`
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
			resourceKind: k,
			preserveNamespace: schema.scope !== 'Cluster',
			dedupeKey: `section:${clusterId}:${k}`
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
	const isClusterScoped = schema.scope === 'Cluster';
	const cSeg = encodeURIComponent(clusterId);
	const rSeg = encodeURIComponent(kind);
	const out: PaletteEntry[] = [];

	for (const item of items) {
		const name = item.metadata?.name;
		if (!name) continue;
		const ns = item.metadata?.namespace;
		const nsKey = isClusterScoped ? '_cluster' : ns || '_cluster';
		const nsSeg = encodeURIComponent(nsKey);
		const baseHref = `/c/${cSeg}/resources/${rSeg}/${nsSeg}/${encodeURIComponent(name)}`;
		const sub = ns && !isClusterScoped ? `${schema.kind} · ${ns}` : `${schema.kind} · cluster`;
		const actionKeyPrefix = `action:${clusterId}:${kind}:${nsKey}:${name}`;

		out.push({
			id: `res:${kind}:${nsKey}:${name}:overview`,
			category: 'resource',
			title: name,
			subtitle: sub,
			href: baseHref,
			keywords: `${name} ${ns || ''} ${schema.kind} ${kind}`,
			iconKey: kind,
			resourceKind: kind,
			preserveNamespace: !isClusterScoped,
			dedupeKey: `resource:${clusterId}:${kind}:${nsKey}:${name}`
		});

		out.push({
			id: `res:${kind}:${nsKey}:${name}:yaml`,
			category: 'action',
			title: `${name} — YAML`,
			subtitle: `${en ? 'Open manifest' : 'Открыть манифест'} · ${sub}`,
			href: `${baseHref}?tab=yaml`,
			keywords: `${name} ${ns || ''} yaml манифест ${schema.kind}`,
			iconKey: 'action-yaml',
			resourceKind: kind,
			preserveNamespace: !isClusterScoped,
			dedupeKey: `${actionKeyPrefix}:yaml`
		});

		if (kind === 'pods' || kind === 'deployments') {
			out.push({
				id: `res:${kind}:${nsKey}:${name}:logs`,
				category: 'action',
				title: en ? `${name} — Logs` : `${name} — Логи`,
				subtitle: `${en ? 'Open logs' : 'Открыть логи'} · ${sub}`,
				href: `${baseHref}?tab=logs`,
				keywords: `${name} ${ns || ''} logs логи ${schema.kind}`,
				iconKey: 'action-logs',
				resourceKind: kind,
				preserveNamespace: !isClusterScoped,
				dedupeKey: `${actionKeyPrefix}:logs`
			});

			if (onOpenBottomLogs) {
				out.push({
					id: `res:${kind}:${nsKey}:${name}:bottom-logs`,
					category: 'action',
					title: en ? `${name} — Logs in bottom panel` : `${name} — Логи в нижней панели`,
					subtitle: `${en ? 'Pin logs to bottom dock' : 'Закрепить логи внизу'} · ${sub}`,
					keywords: `${name} ${ns || ''} bottom dock логи панель ${schema.kind}`,
					iconKey: 'action-logs',
					resourceKind: kind,
					dedupeKey: `${actionKeyPrefix}:bottom-logs`,
					onExecute: () => onOpenBottomLogs(kind, item)
				});
			}
		}
	}
	return out;
}

export function dedupePaletteEntries(entries: PaletteEntry[]): PaletteEntry[] {
	const seenIds = new Set<string>();
	const seenKeys = new Set<string>();
	const seenHrefs = new Set<string>();
	const out: PaletteEntry[] = [];

	for (const entry of entries) {
		if (seenIds.has(entry.id)) continue;
		if (entry.dedupeKey && seenKeys.has(entry.dedupeKey)) continue;

		const normHref = entry.href && !entry.onExecute ? normalizeHrefForDedupe(entry.href) : null;
		if (normHref && seenHrefs.has(normHref)) continue;

		seenIds.add(entry.id);
		if (entry.dedupeKey) seenKeys.add(entry.dedupeKey);
		if (normHref) seenHrefs.add(normHref);
		out.push(entry);
	}

	return out;
}

export function matchPaletteEntries(entries: PaletteEntry[], rawQuery: string, limit = 40): PaletteEntry[] {
	const deduped = dedupePaletteEntries(entries);
	const q = rawQuery.trim().toLowerCase();
	if (!q) {
		return deduped.slice(0, limit);
	}
	const tokens = q.split(/\s+/).filter(Boolean);
	const scored: { entry: PaletteEntry; score: number }[] = [];

	for (const entry of deduped) {
		const titleLower = entry.title.toLowerCase();
		const hay = `${entry.title} ${entry.subtitle} ${entry.keywords}`.toLowerCase();
		if (!tokens.every((t) => hay.includes(t))) continue;

		let score = 0;
		if (titleLower === q) score += 100;
		else if (titleLower.startsWith(q)) score += 60;
		else if (titleLower.includes(q)) score += 30;
		if (entry.category === 'recent') score += 12;
		else if (entry.category === 'resource') score += 10;
		else if (entry.category === 'section' || entry.category === 'cluster') score += 5;
		if (entry.priority) score += entry.priority;

		scored.push({ entry, score });
	}

	scored.sort((a, b) => b.score - a.score || a.entry.title.localeCompare(b.entry.title));
	return scored.slice(0, limit).map((s) => s.entry);
}
