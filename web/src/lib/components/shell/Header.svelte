<script module lang="ts">
	import type { ClusterSummary } from '../../api/types';
	import { isValidResourceKind } from '../../resources/schemaRegistry';

	const SAFE_API_SEGMENT_RE = /^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$/i;

	function safeDecodeSegment(raw: string): string | null {
		try {
			const decoded = decodeURIComponent(raw);
			if (
				!decoded ||
				decoded === '.' ||
				decoded === '..' ||
				decoded.includes('/') ||
				decoded.includes('\\') ||
				/[\u0000-\u001f\u007f]/.test(decoded)
			) {
				return null;
			}
			return decoded;
		} catch {
			return null;
		}
	}

	function isSafeApiSegment(seg: string): boolean {
		return seg.length > 0 && seg.length <= 253 && !seg.includes('..') && SAFE_API_SEGMENT_RE.test(seg);
	}

	export function resolveClusterSwitchPath(nextClusterId: string, currentPathname: string): string {
		if (!nextClusterId || nextClusterId === '__all__' || nextClusterId === '.' || nextClusterId === '..') {
			return '/clusters';
		}
		const cSeg = encodeURIComponent(nextClusterId);
		const fallback = `/c/${cSeg}/resources/pods`;

		const pathOnly = (currentPathname || '').split(/[?#]/, 1)[0] ?? '';
		if (
			!pathOnly.startsWith('/') ||
			pathOnly.startsWith('//') ||
			pathOnly.includes('\\') ||
			/[\u0000-\u001f\u007f]/.test(pathOnly)
		) {
			return fallback;
		}

		const clusterMatch = pathOnly.match(/^\/c\/([^/]+)(\/.*)?$/);
		if (!clusterMatch) return fallback;
		if (!safeDecodeSegment(clusterMatch[1])) return fallback;

		const rest = clusterMatch[2] || '';
		if (rest === '' || rest === '/') {
			return `/c/${cSeg}`;
		}
		if (rest === '/topology' || rest === '/topology/') {
			return `/c/${cSeg}/topology`;
		}
		if (rest === '/capacity' || rest === '/capacity/') {
			return `/c/${cSeg}/capacity`;
		}
		if (rest === '/access' || rest === '/access/') {
			return `/c/${cSeg}/access`;
		}
		if (rest === '/health' || rest === '/health/') {
			return `/c/${cSeg}/health`;
		}
		if (rest === '/incidents' || rest === '/incidents/') {
			return `/c/${cSeg}/incidents`;
		}
		if (rest === '/storage' || rest === '/storage/') {
			return `/c/${cSeg}/storage`;
		}
		if (rest === '/budget' || rest === '/budget/') {
			return `/c/${cSeg}/budget`;
		}
		if (rest === '/usage' || rest === '/usage/') {
			return `/c/${cSeg}/usage`;
		}
		if (rest === '/schedules' || rest === '/schedules/') {
			return `/c/${cSeg}/schedules`;
		}
		if (rest === '/hpa' || rest === '/hpa/') {
			return `/c/${cSeg}/hpa`;
		}
		if (rest === '/yaml-check' || rest === '/yaml-check/') {
			return `/c/${cSeg}/yaml-check`;
		}
		if (rest === '/resilience' || rest === '/resilience/') {
			return `/c/${cSeg}/resilience`;
		}
		if (rest === '/maintenance' || rest === '/maintenance/') {
			return `/c/${cSeg}/maintenance`;
		}
		if (rest === '/policy-trace' || rest === '/policy-trace/') {
			return `/c/${cSeg}/policy-trace`;
		}
		if (rest === '/gitops' || rest === '/gitops/') return `/c/${cSeg}/gitops`;
		if (/^\/helm(?:\/[^/]+\/[^/]+)?\/?$/.test(rest)) return `/c/${cSeg}/helm`;
		if (rest === '/certificates' || rest === '/certificates/') {
			return `/c/${cSeg}/certificates`;
		}
		if (rest === '/audit' || rest === '/audit/') {
			return `/c/${cSeg}/audit`;
		}
		if (rest === '/port-forward' || rest === '/port-forward/') {
			return `/c/${cSeg}/port-forward`;
		}
		if (rest === '/logs' || rest === '/logs/') {
			return `/c/${cSeg}/logs`;
		}
		if (rest === '/api' || rest === '/api/') {
			return `/c/${cSeg}/api`;
		}

		const apiMatch = rest.match(/^\/api\/([^/]+)\/([^/]+)\/([^/]+)(?:\/[^/]+\/[^/]+)?\/?$/);
		if (apiMatch) {
			const group = safeDecodeSegment(apiMatch[1]);
			const version = safeDecodeSegment(apiMatch[2]);
			const resource = safeDecodeSegment(apiMatch[3]);
			if (
				group &&
				version &&
				resource &&
				(group === '_core' || isSafeApiSegment(group)) &&
				isSafeApiSegment(version) &&
				isSafeApiSegment(resource)
			) {
				return `/c/${cSeg}/api/${encodeURIComponent(group)}/${encodeURIComponent(version)}/${encodeURIComponent(resource)}`;
			}
			return fallback;
		}

		const resMatch = rest.match(/^\/resources\/([^/]+)(?:\/[^/]+\/[^/]+)?\/?$/);
		if (resMatch) {
			const resKind = safeDecodeSegment(resMatch[1]);
			if (resKind && isValidResourceKind(resKind)) {
				return `/c/${cSeg}/resources/${encodeURIComponent(resKind)}`;
			}
			return fallback;
		}

		return fallback;
	}

	export function resolveNamespaceChangePath(currentHref: string, newNs: string): string {
		const url = new URL(currentHref);
		if (newNs === '*') {
			url.searchParams.delete('ns');
		} else {
			url.searchParams.set('ns', newNs);
		}
		if (/^\/c\/[^/]+\/logs\/?$/.test(url.pathname)) {
			url.searchParams.delete('pod');
			url.searchParams.delete('container');
		}
		if (/^\/c\/[^/]+\/access\/?$/.test(url.pathname)) {
			url.searchParams.delete('pod');
		}
		if (/^\/c\/[^/]+\/storage\/?$/.test(url.pathname)) {
			url.searchParams.delete('claim');
		}
		if (/^\/c\/[^/]+\/usage\/?$/.test(url.pathname)) {
			url.searchParams.delete('kind');
			url.searchParams.delete('name');
		}
		return url.pathname + url.search;
	}

	function parseServerParts(server: string): { host: string; endpoint: string } {
		const trimmed = (server || '').trim();
		if (!trimmed) return { host: '', endpoint: '' };
		if (/^https?:\/\//i.test(trimmed)) {
			try {
				const u = new URL(trimmed);
				const host = u.host || '';
				const path = u.pathname && u.pathname !== '/' ? u.pathname.replace(/\/+$/, '') : '';
				return { host, endpoint: `${host}${path}` };
			} catch {
				// Fall through to stripped raw server string
			}
		}
		const stripped = trimmed.replace(/^https?:\/\//i, '').replace(/\/+$/, '');
		return { host: stripped, endpoint: stripped };
	}

	export function formatClusterOptionLabels(clusters: ClusterSummary[]): Map<string, string> {
		type LabelMeta = {
			base: string;
			host: string;
			endpoint: string;
			ctx: string;
			shortId: string;
			id: string;
		};

		const labels = new Map<string, string>();
		const meta = new Map<string, LabelMeta>();

		for (const cluster of clusters) {
			const base = (cluster.displayName || '').trim() || (cluster.context || '').trim() || cluster.id;
			const { host, endpoint } = parseServerParts(cluster.server);
			const rawCtx = (cluster.context || '').trim();
			const ctx = rawCtx && rawCtx !== base ? rawCtx : '';
			const shortId = cluster.id.length > 8 ? cluster.id.slice(0, 8) : cluster.id;
			meta.set(cluster.id, { base, host, endpoint, ctx, shortId, id: cluster.id });
			labels.set(cluster.id, base);
		}

		const formatLevel = (m: LabelMeta, level: number): string => {
			if (level === 1) {
				const detail = m.host || m.ctx || m.endpoint || m.shortId;
				return detail ? `${m.base} (${detail})` : m.base;
			}
			if (level === 2) {
				const parts = [m.ctx, m.endpoint || m.host].filter(Boolean);
				return parts.length > 0 ? `${m.base} (${parts.join(' · ')})` : `${m.base} (${m.shortId})`;
			}
			if (level === 3) {
				const parts = [m.ctx, m.endpoint || m.host, m.shortId].filter(Boolean);
				return `${m.base} (${parts.join(' · ')})`;
			}
			const parts = [m.ctx, m.endpoint || m.host, m.id].filter(Boolean);
			return `${m.base} (${parts.join(' · ')})`;
		};

		for (let level = 1; level <= 4; level++) {
			const counts = new Map<string, number>();
			for (const cluster of clusters) {
				const key = (labels.get(cluster.id) || '').trim().toLowerCase();
				counts.set(key, (counts.get(key) || 0) + 1);
			}
			let hasCollision = false;
			for (const cluster of clusters) {
				const key = (labels.get(cluster.id) || '').trim().toLowerCase();
				if ((counts.get(key) || 0) > 1) {
					hasCollision = true;
					labels.set(cluster.id, formatLevel(meta.get(cluster.id)!, level));
				}
			}
			if (!hasCollision) break;
		}

		return labels;
	}
</script>

<script lang="ts">
	import { ChevronLeft, ChevronRight, Lock, Menu, X } from '@lucide/svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import NotificationBell from '../notifications/NotificationBell.svelte';
	import { clusterEnvironmentLabel } from '../../api/protection';
	import { activeClusterProtection, loadClusterProtection } from '../../stores/protection';
	import {
		clustersStore,
		activeClusterId,
		activeCluster,
		availableNamespacesStore,
		namespacesForbiddenStore,
		isCurrentResourceClusterScoped
	} from '../../stores/clusters';
	import {
		backHistoryTarget,
		canGoBack,
		canGoForward,
		describeHistoryUrl,
		forwardHistoryTarget,
		stepHistory
	} from '../../stores/navHistory';
	import { localeStore, t, tr } from '../../i18n';
	import { getSchema } from '../../resources/schemaRegistry';

	interface Props {
		sidebarMobileOpen?: boolean;
		onToggleSidebarMobile?: () => void;
	}

	interface Crumb {
		label: string;
		href?: string;
	}

	let { sidebarMobileOpen = false, onToggleSidebarMobile }: Props = $props();

	let manualNsInput = $state(false);
	let manualNsValue = $state('');

	let loc = $derived($localeStore);
	let currentNamespace = $derived(page.url.searchParams.get('ns') || '*');

	$effect(() => {
		const cid = $activeClusterId;
		manualNsInput = false;
		if (cid) void loadClusterProtection(cid);
	});

	let clusterOptionLabels = $derived(formatClusterOptionLabels($clustersStore));
	let activeClusterOptionLabel = $derived(
		$activeClusterId ? clusterOptionLabels.get($activeClusterId) || '' : ''
	);

	function handleClusterSelect(e: Event) {
		const target = e.target as HTMLSelectElement;
		const val = target.value;
		if (val === '__all__') {
			goto('/clusters');
		} else if (val) {
			goto(resolveClusterSwitchPath(val, page.url.pathname));
		}
	}

	function handleNamespaceChange(newNs: string) {
		goto(resolveNamespaceChangePath(page.url.href, newNs));
	}

	function handleStepHistory(direction: -1 | 1) {
		stepHistory(direction, (targetUrl) => goto(targetUrl));
	}

	function handleNsSelect(e: Event) {
		const target = e.target as HTMLSelectElement;
		const val = target.value;
		if (val === '__manual__') {
			manualNsInput = true;
			manualNsValue = currentNamespace !== '*' ? currentNamespace : '';
			return;
		}
		handleNamespaceChange(val);
	}

	function submitManualNs() {
		const trimmed = manualNsValue.trim();
		manualNsInput = false;
		if (trimmed) {
			handleNamespaceChange(trimmed);
		}
	}

	let clusterStatusClass = $derived.by(() => {
		const status = $activeCluster?.status;
		if (status === 'connected') return 'running';
		if (status === 'unreachable' || status === 'tls-error') return 'error';
		if (status === 'unauthorized') return 'warn';
		return 'unknown';
	});

	let contextLabel = $derived.by(() => {
		if (!$activeCluster) return '';
		const parts: string[] = [];
		if ($activeCluster.context) parts.push($activeCluster.context);
		else if ($activeCluster.displayName) parts.push($activeCluster.displayName);
		if ($activeCluster.server) {
			try {
				const u = new URL($activeCluster.server);
				parts.push(u.host);
			} catch {
				parts.push($activeCluster.server);
			}
		}
		return parts.join(' · ') || $activeCluster.id;
	});

	let breadcrumbs = $derived.by<Crumb[]>(() => {
		const pathname = page.url.pathname;
		if (pathname === '/rbac') {
			return [{ label: tr(loc, 'Конструктор RBAC', 'RBAC builder') }];
		}
		if (pathname === '/settings') {
			return [{ label: t(loc, 'settings') }];
		}
		if (pathname === '/clusters') {
			return [{ label: t(loc, 'connections') }];
		}
		if (pathname === '/fleet') {
			return [{ label: tr(loc, 'Все кластеры', 'Fleet overview') }];
		}
		if (pathname === '/clusters/add') {
			return [{ label: t(loc, 'connections'), href: '/clusters' }, { label: t(loc, 'importKubeconfig') }];
		}
		const connMatch = pathname.match(/^\/clusters\/([^/]+)\/connection\/?$/);
		if (connMatch) {
			const cId = decodeURIComponent(connMatch[1]);
			const found = $clustersStore.find((c) => c.id === cId);
			return [
				{ label: t(loc, 'connections'), href: '/clusters' },
				{ label: found?.displayName || found?.context || cId }
			];
		}

		const cId = $activeClusterId || page.params.id;
		if (!cId) return [];

		const overviewHref = `/c/${encodeURIComponent(cId)}`;

		if (/^\/c\/[^/]+\/?$/.test(pathname)) {
			return [{ label: t(loc, 'clusterOverview') }];
		}
		if (/^\/c\/[^/]+\/topology\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: t(loc, 'topology') }];
		}
		if (/^\/c\/[^/]+\/capacity\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Ёмкость', 'Capacity') }];
		}
		if (/^\/c\/[^/]+\/access\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Доступ и политики', 'Access & policies') }];
		}
		if (/^\/c\/[^/]+\/health\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Состояние кластера', 'Cluster health') }];
		}
		if (/^\/c\/[^/]+\/incidents\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Проблемы', 'Issues') }];
		}
		if (/^\/c\/[^/]+\/storage\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Связи томов', 'Storage map') }];
		}
		if (/^\/c\/[^/]+\/budget\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Квоты и лимиты', 'Budget') }];
		}
		if (/^\/c\/[^/]+\/usage\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Где используется', 'Used by') }];
		}
		if (/^\/c\/[^/]+\/schedules\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Расписания', 'Schedules') }];
		}
		if (/^\/c\/[^/]+\/hpa\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: 'HPA' }];
		}
		if (/^\/c\/[^/]+\/yaml-check\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Проверка YAML API', 'YAML API check') }];
		}
		if (/^\/c\/[^/]+\/resilience\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Устойчивость', 'Resilience') }];
		}
		if (/^\/c\/[^/]+\/maintenance\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Обслуживание узла', 'Node maintenance') }];
		}
		if (/^\/c\/[^/]+\/policy-trace\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Разбор NetworkPolicy', 'Policy trace') }];
		}
		if (/^\/c\/[^/]+\/certificates\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: t(loc, 'certificates') }];
		}
		if (/^\/c\/[^/]+\/audit\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: tr(loc, 'Журнал действий', 'Action journal') }];
		}
		if (/^\/c\/[^/]+\/port-forward\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: t(loc, 'portForward') }];
		}
		if (/^\/c\/[^/]+\/api\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: t(loc, 'apiCatalog') }];
		}

		if (/^\/c\/[^/]+\/gitops\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: 'GitOps' }];
		}
		const helm = pathname.match(/^\/c\/[^/]+\/helm(?:\/([^/]+)\/([^/]+))?\/?$/);
		if (helm) {
			return helm[2] ? [{label:'Helm', href: overviewHref + '/helm' + page.url.search},
				{label: (safeDecodeSegment(helm[1]) || '') + '/' + (safeDecodeSegment(helm[2]) || '')}]
				: [{label:t(loc, 'overview'), href:overviewHref}, {label:'Helm'}];
		}

		const apiParts = pathname.match(/^\/c\/[^/]+\/api\/([^/]+)\/([^/]+)\/([^/]+)(?:\/([^/]+)\/([^/]+))?\/?$/);
		if (apiParts) {
			const [, group, version, resource, ns, name] = apiParts.map(part => part ? decodeURIComponent(part) : '');
			const listHref = `/c/${encodeURIComponent(cId)}/api/${encodeURIComponent(group)}/${encodeURIComponent(version)}/${encodeURIComponent(resource)}`;
			const crumbs: Crumb[] = [
				{ label: t(loc, 'apiCatalog'), href: `/c/${encodeURIComponent(cId)}/api` },
				name ? { label: resource, href: listHref } : { label: resource }
			];
			if (name) {
				crumbs.push({ label: ns && ns !== '_cluster' ? `${ns}/${name}` : name });
			}
			return crumbs;
		}

		const resParam = page.params.resource;
		if (resParam && isValidResourceKind(resParam)) {
			const schema = getSchema(resParam);
			const listUrl = new URL(page.url.href);
			listUrl.pathname = `/c/${encodeURIComponent(cId)}/resources/${encodeURIComponent(resParam)}`;
			for (const k of ['tab', 'container', 'logMode']) listUrl.searchParams.delete(k);
			const itemName = page.params.name;
			const itemNs = page.params.namespace;
			const crumbs: Crumb[] = [
				itemName ? { label: schema.displayName, href: listUrl.pathname + listUrl.search } : { label: schema.displayName }
			];
			if (itemName) {
				crumbs.push({
					label: itemNs && itemNs !== '_cluster' ? `${itemNs}/${itemName}` : itemName
				});
			}
			return crumbs;
		}

		return [];
	});
</script>

<header class="workspace-top-bar" aria-label={t(loc, 'topBarAria')}>
	<div class="ws-left">
		<button
			type="button"
			class="mobile-burger-btn"
			id="mobile-burger-btn"
			aria-controls="sidebar"
			aria-expanded={sidebarMobileOpen}
			aria-label={t(loc, 'openNav')}
			title={t(loc, 'openNav')}
			onclick={onToggleSidebarMobile}
		>
			<Menu size={16} aria-hidden="true" />
		</button>

		<div class="ws-history-nav" role="group" aria-label={tr(loc, 'История переходов', 'Navigation history')}>
			<button
				type="button"
				class="ws-history-btn"
				id="btn-history-back"
				disabled={!$canGoBack}
				aria-label={t(loc, 'historyBack')}
				title={$backHistoryTarget ? `${t(loc, 'historyBack')}: ${describeHistoryUrl($backHistoryTarget.url, loc)}` : t(loc, 'historyBack')}
				onclick={() => handleStepHistory(-1)}
			>
				<ChevronLeft size={14} aria-hidden="true" />
			</button>
			<button
				type="button"
				class="ws-history-btn"
				id="btn-history-forward"
				disabled={!$canGoForward}
				aria-label={t(loc, 'historyForward')}
				title={$forwardHistoryTarget ? `${t(loc, 'historyForward')}: ${describeHistoryUrl($forwardHistoryTarget.url, loc)}` : t(loc, 'historyForward')}
				onclick={() => handleStepHistory(1)}
			>
				<ChevronRight size={14} aria-hidden="true" />
			</button>
		</div>

		<select
			class="cluster-select"
			id="cluster-select"
			aria-label={t(loc, 'clusterSelectAria')}
			title={activeClusterOptionLabel || t(loc, 'clusterSelectAria')}
			value={$activeClusterId || '__all__'}
			onchange={handleClusterSelect}
		>
			<option value="__all__">{t(loc, 'allConnections')}</option>
			{#each $clustersStore as cluster (cluster.id)}
				{@const optLabel = clusterOptionLabels.get(cluster.id) || cluster.displayName || cluster.context || cluster.id}
				<option value={cluster.id} title={cluster.server ? `${optLabel} — ${cluster.server}` : optLabel}>
					{optLabel}
				</option>
			{/each}
		</select>

		{#if $activeClusterId && !$isCurrentResourceClusterScoped}
			{#if manualNsInput}
				<div class="ws-manual-ns">
					<input
						type="text"
						class="ns-input ws-manual-ns-input"
						aria-label={t(loc, 'nsSelectAria')}
						placeholder={t(loc, 'enterNsPlaceholder')}
						bind:value={manualNsValue}
						onkeydown={(e) => {
							if (e.key === 'Enter') submitManualNs();
							if (e.key === 'Escape') manualNsInput = false;
						}}
					/>
					<button type="button" class="btn btn-sm btn-primary" onclick={submitManualNs}>OK</button>
					<button type="button" class="btn btn-sm btn-ghost" aria-label={t(loc, 'cancelNsManual')} onclick={() => (manualNsInput = false)}><X size={16} /></button>
				</div>
			{:else}
				<select
					class="ns-select"
					id="global-ns-select"
					aria-label={t(loc, 'nsSelectAria')}
					value={currentNamespace}
					onchange={handleNsSelect}
				>
					<option value="*">{t(loc, 'allNamespaces')}</option>
					{#if $availableNamespacesStore.length > 0}
						{#each $availableNamespacesStore as ns}
							<option value={ns}>{ns}</option>
						{/each}
					{:else if currentNamespace !== '*'}
						<option value={currentNamespace}>{currentNamespace}</option>
					{/if}
					<option value="__manual__">
						{$namespacesForbiddenStore ? t(loc, 'enterNsForbidden') : t(loc, 'enterNsManual')}
					</option>
				</select>
			{/if}
		{/if}

		{#if breadcrumbs.length > 0}
			<nav class="ws-breadcrumbs" aria-label={t(loc, 'breadcrumbsAria')}>
				{#each breadcrumbs as crumb, idx (idx)}
					{#if idx > 0}
						<ChevronRight size={12} class="ws-breadcrumb-sep" aria-hidden="true" />
					{/if}
					{#if crumb.href && idx < breadcrumbs.length - 1}
						<a class="ws-breadcrumb-link" href={crumb.href} title={crumb.label}>{crumb.label}</a>
					{:else}
						<span class="ws-breadcrumb-current" title={crumb.label} aria-current={idx === breadcrumbs.length - 1 ? 'page' : undefined}>
							{crumb.label}
						</span>
					{/if}
				{/each}
			</nav>
		{/if}
	</div>

	<div class="ws-right">
		{#if $activeCluster && $activeClusterProtection && ($activeClusterProtection.environment || $activeClusterProtection.protected)}
			{@const prot = $activeClusterProtection}
			<span
				class="ws-env-badge"
				class:is-protected={prot.protected}
				class:is-prod={prot.environment === 'production'}
				title={prot.protected
					? tr(loc, 'Кластер защищён: изменения, терминал и запуск port-forward заблокированы', 'Cluster protected: mutations, terminal, and new port-forwards blocked')
					: undefined}
			>
				{#if prot.protected}<Lock size={12} aria-hidden="true" />{/if}
				{#if prot.environment}<span>{clusterEnvironmentLabel(prot.environment, loc).toUpperCase()}</span>{/if}
				{#if prot.environment && prot.protected}<span aria-hidden="true">·</span>{/if}
				{#if prot.protected}<span>{tr(loc, 'ЗАЩИЩЁН', 'PROTECTED')}</span>{/if}
			</span>
		{/if}
		{#if page.params.id && /^\/c\/[^/]+(?:\/|$)/.test(page.url.pathname)}
			{#key page.params.id}
				<NotificationBell clusterId={page.params.id} />
			{/key}
		{/if}
		{#if $activeCluster}
			<div class="context-tag" id="context-tag" title={contextLabel}>
				<span class="context-dot {clusterStatusClass}" aria-hidden="true"></span>
				<span id="context-name-label" class="context-name-label">{contextLabel}</span>
			</div>
		{/if}
	</div>
</header>

<style>
	.ws-env-badge {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		padding: 2px 7px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		font-size: 10.5px;
		font-weight: 600;
		letter-spacing: 0.03em;
		color: var(--text-muted);
		white-space: nowrap;
	}
	.ws-env-badge.is-prod {
		color: var(--status-error);
		border-color: var(--status-error);
	}
	.ws-env-badge.is-protected {
		color: var(--status-warn);
		border-color: var(--status-warn);
	}
	.ws-env-badge.is-prod.is-protected {
		color: var(--status-error);
		border-color: var(--status-error);
	}
</style>
