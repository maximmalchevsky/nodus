<script lang="ts">
	import { ChevronLeft, ChevronRight, Menu, X } from '@lucide/svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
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
	import { getSchema, isValidResourceKind } from '../../resources/schemaRegistry';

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
		void $activeClusterId;
		manualNsInput = false;
	});

	function handleClusterSelect(e: Event) {
		const target = e.target as HTMLSelectElement;
		const val = target.value;
		if (val === '__all__') {
			goto('/clusters');
		} else if (val) {
			goto(`/c/${encodeURIComponent(val)}/resources/pods`);
		}
	}

	function handleNamespaceChange(newNs: string) {
		const url = new URL(page.url.href);
		if (newNs === '*') {
			url.searchParams.delete('ns');
		} else {
			url.searchParams.set('ns', newNs);
		}
		goto(url.pathname + url.search);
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
		if (pathname === '/settings') {
			return [{ label: t(loc, 'settings') }];
		}
		if (pathname === '/clusters') {
			return [{ label: t(loc, 'connections') }];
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
		if (/^\/c\/[^/]+\/certificates\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: t(loc, 'certificates') }];
		}
		if (/^\/c\/[^/]+\/port-forward\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: t(loc, 'portForward') }];
		}
		if (/^\/c\/[^/]+\/api\/?$/.test(pathname)) {
			return [{ label: t(loc, 'overview'), href: overviewHref }, { label: t(loc, 'apiCatalog') }];
		}

		const apiParts = pathname.match(/^\/c\/[^/]+\/api\/([^/]+)\/([^/]+)\/([^/]+)(?:\/([^/]+)\/([^/]+))?\/?$/);
		if (apiParts) {
			const [, group, version, resource, ns, name] = apiParts.map(decodeURIComponent);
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
			value={$activeClusterId || '__all__'}
			onchange={handleClusterSelect}
		>
			<option value="__all__">{t(loc, 'allConnections')}</option>
			{#each $clustersStore as cluster (cluster.id)}
				<option value={cluster.id}>
					{cluster.displayName || cluster.context || cluster.id}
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
		{#if $activeCluster}
			<div class="context-tag" id="context-tag" title={contextLabel}>
				<span class="context-dot {clusterStatusClass}" aria-hidden="true"></span>
				<span id="context-name-label" class="context-name-label">{contextLabel}</span>
			</div>
		{/if}
	</div>
</header>
