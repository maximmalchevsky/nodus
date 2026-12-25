<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { page } from '$app/state';
	import { activeClusterId } from '../../stores/clusters';
	import {
		sidebarCollapsed,
		sidebarWidth,
		setSidebarWidth,
		resetSidebarWidth,
		clampSidebarWidth,
		SIDEBAR_MIN_WIDTH,
		SIDEBAR_MAX_WIDTH,
		SIDEBAR_DEFAULT_WIDTH,
		toggleSidebarCollapsed,
		setSidebarCollapsed,
		clusterNavStore,
		toggleFavoriteItem,
		removeFavoriteItem,
		clearRecentForCluster,
		favoriteIdForSection,
		type NavItemEntry
	} from '../../stores/navigation';
	import LogoC from '../brand/LogoC.svelte';
	import CustomResourceNav from './CustomResourceNav.svelte';
	import { RESOURCE_GROUPS, getSchema } from '../../resources/schemaRegistry';
	import { RESOURCE_ICON_MAP, iconForNav } from '../../resources/resourceIcons';
	import type { ResourceKind } from '../../api/types';
	import { forwardPage, portForwardEnabled } from '../../api/portForward';
	import { lokiEnabled } from '../../stores/features';
	import { openCommandPalette } from '../../stores/commandPalette';
	import { localeStore, t, tr, translateGroupTitle } from '../../i18n';
	import {
		detectIsMac,
		formatShortcut,
		hasOpenModalOrMenu,
		isEditableTarget,
		isKeybindingCaptureActive,
		keybindingsStore,
		matchesShortcutEvent
	} from '../../stores/keybindings';
	import {
		Activity,
		AlertTriangle,
		CalendarClock,
		ChevronDown,
		Clock,
		BookOpen,
		Cpu,
		FileText,
		Gauge,
		GitBranch,
		HardDrive,
		HeartPulse,
		LayoutGrid,
		ListFilter,
		Lock,
		Package,
		GitPullRequest,
		Network,
		Search,
		Server,
		Settings,
		Shield,
		Star,
		X,
		PanelLeftClose,
		PanelLeftOpen,
		Trash2
	} from '@lucide/svelte';

	interface Props {
		mobileOpen?: boolean;
		onCloseMobile?: () => void;
		onOpenMobile?: () => void;
		activeResourceCount?: number | null;
	}

	let {
		mobileOpen = false,
		onCloseMobile,
		onOpenMobile,
		activeResourceCount = null
	}: Props = $props();

	let searchQuery = $state('');
	let searchInput = $state<HTMLInputElement | null>(null);
	let isMac = $state(false);
	let hasPortForward = $state(false);
	let isMobileViewport = $state(false);
	let viewportWidth = $state(1440);
	let sidebarEl = $state<HTMLElement | null>(null);
	let resizingSidebar = $state(false);
	let cleanupDragListeners: (() => void) | null = null;
	let loc = $derived($localeStore);
	let kb = $derived($keybindingsStore);
	let paletteShortcut = $derived(formatShortcut(kb.commandPalette, isMac));
	let collapseShortcut = $derived(formatShortcut(kb.toggleSidebar, isMac));

	// Non-clipping floating tooltip when desktop sidebar is collapsed
	let tooltipText = $state('');
	let tooltipTop = $state(0);
	let tooltipLeft = $state(64);

	onMount(() => {
		isMac = detectIsMac();
		viewportWidth = window.innerWidth || 1440;
		const mq = window.matchMedia('(max-width: 960px)');
		isMobileViewport = mq.matches;
		const onMqChange = (e: MediaQueryListEvent) => {
			isMobileViewport = e.matches;
			viewportWidth = window.innerWidth || 1440;
		};
		const onWindowResize = () => {
			viewportWidth = window.innerWidth || 1440;
		};
		if (typeof mq.addEventListener === 'function') {
			mq.addEventListener('change', onMqChange);
		} else if (typeof (mq as any).addListener === 'function') {
			(mq as any).addListener(onMqChange);
		}
		window.addEventListener('resize', onWindowResize);

		const controller = new AbortController();
		void portForwardEnabled(controller.signal)
			.then((value) => {
				if (!controller.signal.aborted) hasPortForward = value;
			})
			.catch(() => {});

		return () => {
			if (typeof mq.removeEventListener === 'function') {
				mq.removeEventListener('change', onMqChange);
			} else if (typeof (mq as any).removeListener === 'function') {
				(mq as any).removeListener(onMqChange);
			}
			window.removeEventListener('resize', onWindowResize);
			cleanupDragListeners?.();
			controller.abort();
		};
	});

	let collapsedGroups = $state<Record<string, boolean>>({});
	let collapsed = $derived($sidebarCollapsed && !mobileOpen && !isMobileViewport);
	let desktopSidebarWidth = $derived(
		!collapsed && !isMobileViewport ? clampSidebarWidth($sidebarWidth, viewportWidth) : null
	);
	let effectiveMaxSidebarWidth = $derived(clampSidebarWidth(SIDEBAR_MAX_WIDTH, viewportWidth));

	function handleSidebarResizePointerDown(e: PointerEvent) {
		if (collapsed || isMobileViewport) return;
		e.preventDefault();
		cleanupDragListeners?.();
		resizingSidebar = true;
		const startX = e.clientX;
		const measuredWidth = sidebarEl ? Math.round(sidebarEl.getBoundingClientRect().width) : 0;
		const startWidth = measuredWidth > 0 ? measuredWidth : $sidebarWidth;

		const onMove = (moveEvent: PointerEvent) => {
			const nextWidth = startWidth + (moveEvent.clientX - startX);
			setSidebarWidth(nextWidth, window.innerWidth || viewportWidth);
		};
		const onUp = () => {
			resizingSidebar = false;
			cleanupDragListeners?.();
			cleanupDragListeners = null;
		};
		window.addEventListener('pointermove', onMove);
		window.addEventListener('pointerup', onUp);
		window.addEventListener('pointercancel', onUp);
		cleanupDragListeners = () => {
			window.removeEventListener('pointermove', onMove);
			window.removeEventListener('pointerup', onUp);
			window.removeEventListener('pointercancel', onUp);
		};
	}

	function handleSidebarResizeKeydown(e: KeyboardEvent) {
		if (collapsed || isMobileViewport) return;
		const vp = typeof window !== 'undefined' ? window.innerWidth || viewportWidth : viewportWidth;
		if (e.key === 'ArrowLeft') {
			e.preventDefault();
			setSidebarWidth($sidebarWidth - 16, vp);
		} else if (e.key === 'ArrowRight') {
			e.preventDefault();
			setSidebarWidth($sidebarWidth + 16, vp);
		} else if (e.key === 'Home') {
			e.preventDefault();
			setSidebarWidth(SIDEBAR_MIN_WIDTH, vp);
		} else if (e.key === 'End') {
			e.preventDefault();
			setSidebarWidth(SIDEBAR_MAX_WIDTH, vp);
		}
	}

	function toggleGroup(groupId: string) {
		collapsedGroups[groupId] = !collapsedGroups[groupId];
	}

	function showTooltip(event: MouseEvent | FocusEvent, text: string) {
		if (!collapsed || !text) return;
		const el = event.currentTarget as HTMLElement | null;
		if (!el) return;
		const rect = el.getBoundingClientRect();
		tooltipText = text;
		tooltipTop = Math.round(rect.top + rect.height / 2);
		tooltipLeft = Math.round(rect.right + 8);
	}

	function hideTooltip() {
		tooltipText = '';
	}

	function openSearchFromCollapsed() {
		hideTooltip();
		openCommandPalette();
	}

	function handleKeydown(e: KeyboardEvent) {
		if (isKeybindingCaptureActive()) return;
		if (e.key === 'Escape') {
			hideTooltip();
			if (mobileOpen) onCloseMobile?.();
			return;
		}
		if (e.defaultPrevented || isEditableTarget(e.target) || hasOpenModalOrMenu()) return;
		if (matchesShortcutEvent(e, kb.toggleSidebar, isMac)) {
			e.preventDefault();
			hideTooltip();
			toggleSidebarCollapsed();
		}
	}

	let currentClusterId = $derived($activeClusterId || '');
	let currentResource = $derived(
		/^\/c\/[^/]+\/resources\//.test(page.url.pathname)
			? (page.params.resource as ResourceKind | undefined)
			: undefined
	);

	let clusterNav = $derived(
		currentClusterId ? ($clusterNavStore[currentClusterId] ?? { favorites: [], recent: [] }) : { favorites: [], recent: [] }
	);
	const RECENT_INITIAL_LIMIT = 3;
	let expandedRecentForCluster = $state<string | null>(null);
	let favoriteIds = $derived(new Set(clusterNav.favorites.map((item) => item.id)));
	let hasMoreRecent = $derived(clusterNav.recent.length > RECENT_INITIAL_LIMIT);
	let showAllRecent = $derived(hasMoreRecent && expandedRecentForCluster === currentClusterId);
	let visibleRecent = $derived(
		showAllRecent ? clusterNav.recent : clusterNav.recent.slice(0, RECENT_INITIAL_LIMIT)
	);

	function toggleShowAllRecent() {
		expandedRecentForCluster = showAllRecent ? null : currentClusterId;
	}

	let resourceFilter = $derived(collapsed ? '' : searchQuery.trim().toLowerCase());
	let crNavActive = $state(false);
	let filteredGroups = $derived.by(() => {
		const q = resourceFilter;
		if (!q) return RESOURCE_GROUPS;

		return RESOURCE_GROUPS.map((group) => {
			const matchingKinds = group.kinds.filter((k) => {
				const schema = getSchema(k);
				return (
					schema.displayName.toLowerCase().includes(q) ||
					schema.key.toLowerCase().includes(q)
				);
			});
			return {
				...group,
				kinds: matchingKinds
			};
		}).filter((g) => g.kinds.length > 0);
	});

	function isFavoriteHrefActive(entry: NavItemEntry): boolean {
		const targetPath = entry.href.split('?')[0];
		return page.url.pathname === targetPath;
	}

	function toggleKindFavorite(kind: ResourceKind) {
		if (!currentClusterId) return;
		const schema = getSchema(kind);
		toggleFavoriteItem(currentClusterId, {
			id: favoriteIdForSection(kind),
			kind: 'section',
			label: schema.displayName,
			resourceKind: kind,
			iconKey: kind,
			href: `/c/${encodeURIComponent(currentClusterId)}/resources/${kind}`
		});
	}

	function toggleUtilityFavorite(id: string, label: string, iconKey: string, href: string) {
		if (!currentClusterId) return;
		toggleFavoriteItem(currentClusterId, {
			id,
			kind: 'utility',
			label,
			iconKey,
			href
		});
	}
</script>

<svelte:window onkeydown={handleKeydown} />

<aside
	bind:this={sidebarEl}
	class="sidebar"
	class:mobile-open={mobileOpen}
	class:collapsed={collapsed}
	class:resizing={resizingSidebar}
	id="sidebar"
	aria-label={t(loc, 'navAria')}
	style={desktopSidebarWidth !== null ? `--sidebar-width: ${desktopSidebarWidth}px;` : undefined}
>
	<div class="sidebar-header">
		<div class="sidebar-brand-row">
			<a
				href="/clusters"
				class="brand-line"
				title={t(loc, 'allConnectionsTitle')}
				aria-label={t(loc, 'allConnectionsTitle')}
				onclick={onCloseMobile}
				onmouseenter={(e) => showTooltip(e, t(loc, 'allConnectionsTitle'))}
				onmouseleave={hideTooltip}
				onfocus={(e) => showTooltip(e, t(loc, 'allConnectionsTitle'))}
				onblur={hideTooltip}
			>
				<LogoC size={30} class="brand-mark" />
				<span class:sr-only={collapsed}>Nodus</span>
			</a>
			<button
				type="button"
				class="sidebar-collapse-btn"
				aria-label={collapsed ? t(loc, 'expandSidebarHint') : t(loc, 'collapseSidebarHint')}
				aria-expanded={!collapsed}
				title={`${collapsed ? t(loc, 'expandSidebar') : t(loc, 'collapseSidebar')} (${collapseShortcut})`}
				onclick={() => {
					hideTooltip();
					toggleSidebarCollapsed();
				}}
				onmouseenter={(e) => showTooltip(e, `${collapsed ? t(loc, 'expandSidebar') : t(loc, 'collapseSidebar')} (${collapseShortcut})`)}
				onmouseleave={hideTooltip}
				onfocus={(e) => showTooltip(e, `${collapsed ? t(loc, 'expandSidebar') : t(loc, 'collapseSidebar')} (${collapseShortcut})`)}
				onblur={hideTooltip}
			>
				{#if collapsed}
					<PanelLeftOpen size={15} aria-hidden="true" />
				{:else}
					<PanelLeftClose size={15} aria-hidden="true" />
				{/if}
			</button>
			<button
				type="button"
				class="sidebar-close-btn"
				aria-label={t(loc, 'closeNav')}
				onclick={onCloseMobile}
			>
				<X size={15} />
			</button>
		</div>

		{#if collapsed}
			<button
				type="button"
				class="nav-btn nav-btn-icon-only"
				aria-label={`${t(loc, 'cmdPaletteAria')} (${paletteShortcut})`}
				title={`${t(loc, 'cmdPaletteAria')} (${paletteShortcut})`}
				onclick={openSearchFromCollapsed}
				onmouseenter={(e) => showTooltip(e, `${t(loc, 'cmdPaletteAria')} (${paletteShortcut})`)}
				onmouseleave={hideTooltip}
				onfocus={(e) => showTooltip(e, `${t(loc, 'cmdPaletteAria')} (${paletteShortcut})`)}
				onblur={hideTooltip}
			>
				<Search size={16} class="nav-icon" aria-hidden="true" />
				<span class="sr-only">{t(loc, 'cmdPaletteAria')}</span>
			</button>
		{:else}
			<button
				type="button"
				class="cmd-trigger-btn"
				title={t(loc, 'cmdPaletteAria')}
				aria-label={t(loc, 'cmdPaletteAria')}
				onclick={() => openCommandPalette()}
			>
				<span class="cmd-trigger-left">
					<Search size={13} class="sidebar-control-icon" aria-hidden="true" />
					<span>{t(loc, 'quickGo')}</span>
				</span>
				<span class="kbd">{paletteShortcut}</span>
			</button>
			<div class="sidebar-search">
				<ListFilter size={13} class="sidebar-control-icon" aria-hidden="true" />
				<input
					type="text"
					placeholder={t(loc, 'searchResources')}
					aria-label={t(loc, 'filterSectionsAria')}
					bind:this={searchInput}
					bind:value={searchQuery}
				/>
				{#if searchQuery}
					<button
						type="button"
						class="btn-ghost sidebar-search-clear"
						onclick={() => {
							searchQuery = '';
							searchInput?.focus();
						}}
						aria-label={t(loc, 'clearSearch')}
					>
						<X size={12} aria-hidden="true" />
					</button>
				{/if}
			</div>
		{/if}
	</div>

	<nav class="nav-tree" id="nav-tree" aria-label={t(loc, 'navAria')}>
		<div class="nav-utility-section">
			{#if currentClusterId}
				{@const ovHref = `/c/${encodeURIComponent(currentClusterId)}`}
				{@const ovActive = /^\/c\/[^/]+\/?$/.test(page.url.pathname)}
				{@const ovFav = favoriteIds.has('utility:overview')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={ovActive}
						aria-current={ovActive ? 'page' : undefined}
						aria-label={t(loc, 'clusterOverview')}
						title={t(loc, 'clusterOverview')}
						href={ovHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, t(loc, 'clusterOverview'))}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, t(loc, 'clusterOverview'))}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<Activity size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{t(loc, 'clusterOverview')}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={ovFav}
							aria-label={ovFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={ovFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:overview', t(loc, 'clusterOverview'), 'overview', ovHref)}
						>
							<Star size={12} fill={ovFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{@const topoHref = `/c/${encodeURIComponent(currentClusterId)}/topology`}
				{@const topoActive = /^\/c\/[^/]+\/topology\/?$/.test(page.url.pathname)}
				{@const topoFav = favoriteIds.has('utility:topology')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={topoActive}
						aria-current={topoActive ? 'page' : undefined}
						aria-label={t(loc, 'topology')}
						title={t(loc, 'topology')}
						href={topoHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, t(loc, 'topology'))}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, t(loc, 'topology'))}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<GitBranch size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{t(loc, 'topology')}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={topoFav}
							aria-label={topoFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={topoFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:topology', t(loc, 'topology'), 'topology', topoHref)}
						>
							<Star size={12} fill={topoFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{@const apiHref = `/c/${encodeURIComponent(currentClusterId)}/api`}
				{@const apiActive = page.url.pathname === apiHref || page.url.pathname === apiHref + '/'}
				{@const apiFav = favoriteIds.has('utility:api')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={apiActive}
						aria-current={apiActive ? 'page' : undefined}
						aria-label={t(loc, 'apiCatalog')}
						title={t(loc, 'apiCatalog')}
						href={apiHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, t(loc, 'apiCatalog'))}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, t(loc, 'apiCatalog'))}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<BookOpen size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{t(loc, 'apiCatalog')}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={apiFav}
							aria-label={apiFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={apiFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:api', t(loc, 'apiCatalog'), 'api', apiHref)}
						>
							<Star size={12} fill={apiFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{@const helmHref = `/c/${encodeURIComponent(currentClusterId)}/helm`}
				{@const helmActive = /^\/c\/[^/]+\/helm(?:\/|$)/.test(page.url.pathname)}
				{@const helmFav = favoriteIds.has('utility:helm')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={helmActive}
						aria-current={helmActive ? 'page' : undefined}
						aria-label={'Helm'}
						title={'Helm'}
						href={helmHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, 'Helm')}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, 'Helm')}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<Package size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{'Helm'}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={helmFav}
							aria-label={helmFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={helmFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:helm', 'Helm', 'helm', helmHref)}
						>
							<Star size={12} fill={helmFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{@const gitopsHref = `/c/${encodeURIComponent(currentClusterId)}/gitops`}
				{@const gitopsActive = /^\/c\/[^/]+\/gitops(?:\/|$)/.test(page.url.pathname)}
				{@const gitopsFav = favoriteIds.has('utility:gitops')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={gitopsActive}
						aria-current={gitopsActive ? 'page' : undefined}
						aria-label={'GitOps'}
						title={'GitOps'}
						href={gitopsHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, 'GitOps')}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, 'GitOps')}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<GitPullRequest size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{'GitOps'}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={gitopsFav}
							aria-label={gitopsFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={gitopsFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:gitops', 'GitOps', 'gitops', gitopsHref)}
						>
							<Star size={12} fill={gitopsFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{@const healthHref = `/c/${encodeURIComponent(currentClusterId)}/health`}
				{@const healthActive = /^\/c\/[^/]+\/health\/?$/.test(page.url.pathname)}
				{@const healthLabel = tr(loc, 'Состояние', 'Health')}
				{@const healthTitle = tr(loc, 'Состояние кластера', 'Cluster health')}
				{@const healthFav = favoriteIds.has('utility:health')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={healthActive}
						aria-current={healthActive ? 'page' : undefined}
						aria-label={healthTitle}
						title={healthTitle}
						id="nav-health"
						href={healthHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, healthTitle)}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, healthTitle)}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<HeartPulse size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{healthLabel}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={healthFav}
							aria-label={healthFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={healthFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:health', healthTitle, 'health', healthHref)}
						>
							<Star size={12} fill={healthFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{@const incNsParam = page.url.searchParams.get('ns')?.trim() || ''}
				{@const incHref = incNsParam && incNsParam !== '*' && incNsParam !== '_cluster'
					? `/c/${encodeURIComponent(currentClusterId)}/incidents?ns=${encodeURIComponent(incNsParam)}`
					: `/c/${encodeURIComponent(currentClusterId)}/incidents`}
				{@const incActive = /^\/c\/[^/]+\/incidents\/?$/.test(page.url.pathname)}
				{@const incLabel = tr(loc, 'Проблемы', 'Issues')}
				<div class="nav-row">
					<a
						class="nav-btn"
						class:active={incActive}
						aria-current={incActive ? 'page' : undefined}
						aria-label={incLabel}
						title={incLabel}
						href={incHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, incLabel)}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, incLabel)}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<AlertTriangle size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{incLabel}</span>
						</span>
					</a>
				</div>

				{@const capHref = `/c/${encodeURIComponent(currentClusterId)}/capacity`}
				{@const capActive = /^\/c\/[^/]+\/capacity\/?$/.test(page.url.pathname)}
				{@const capLabel = tr(loc, 'Ёмкость', 'Capacity')}
				<div class="nav-row">
					<a
						class="nav-btn"
						class:active={capActive}
						aria-current={capActive ? 'page' : undefined}
						aria-label={capLabel}
						title={capLabel}
						href={capHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, capLabel)}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, capLabel)}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<Cpu size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{capLabel}</span>
						</span>
					</a>
				</div>

				{@const accessNsParam = page.url.searchParams.get('ns')?.trim() || ''}
				{@const accessHref = accessNsParam && accessNsParam !== '*' && accessNsParam !== '_cluster'
					? `/c/${encodeURIComponent(currentClusterId)}/access?ns=${encodeURIComponent(accessNsParam)}`
					: `/c/${encodeURIComponent(currentClusterId)}/access`}
				{@const accessActive = /^\/c\/[^/]+\/access\/?$/.test(page.url.pathname)}
				{@const accessLabel = tr(loc, 'Доступ и политики', 'Access & policies')}
				<div class="nav-row">
					<a
						class="nav-btn"
						class:active={accessActive}
						aria-current={accessActive ? 'page' : undefined}
						aria-label={accessLabel}
						title={accessLabel}
						href={accessHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, accessLabel)}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, accessLabel)}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<Shield size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{accessLabel}</span>
						</span>
					</a>
				</div>

				{@const certHref = `/c/${encodeURIComponent(currentClusterId)}/certificates`}
				{@const certActive = /^\/c\/[^/]+\/certificates\/?$/.test(page.url.pathname)}
				{@const certFav = favoriteIds.has('utility:certificates')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={certActive}
						aria-current={certActive ? 'page' : undefined}
						aria-label={t(loc, 'certificates')}
						title={t(loc, 'certificates')}
						href={certHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, t(loc, 'certificates'))}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, t(loc, 'certificates'))}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<Lock size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{t(loc, 'certificates')}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={certFav}
							aria-label={certFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={certFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:certificates', t(loc, 'certificates'), 'certificates', certHref)}
						>
							<Star size={12} fill={certFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{@const auditHref = `/c/${encodeURIComponent(currentClusterId)}/audit`}
				{@const auditActive = /^\/c\/[^/]+\/audit\/?$/.test(page.url.pathname)}
				{@const auditLabel = tr(loc, 'Журнал действий', 'Action journal')}
				{@const auditFav = favoriteIds.has('utility:audit')}
				<div class="nav-row" class:has-fav-slot={!collapsed}>
					<a
						class="nav-btn"
						class:active={auditActive}
						aria-current={auditActive ? 'page' : undefined}
						aria-label={auditLabel}
						title={auditLabel}
						id="nav-audit"
						href={auditHref}
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, auditLabel)}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, auditLabel)}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<Clock size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{auditLabel}</span>
						</span>
					</a>
					{#if !collapsed}
						<button
							type="button"
							class="nav-fav-btn"
							class:active={auditFav}
							aria-label={auditFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={auditFav ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={() => toggleUtilityFavorite('utility:audit', auditLabel, 'audit', auditHref)}
						>
							<Star size={12} fill={auditFav ? 'currentColor' : 'none'} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{#if $lokiEnabled}
					{@const currentNsParam = page.url.searchParams.get('ns')?.trim() || ''}
					{@const logsHref = currentNsParam && currentNsParam !== '*' && currentNsParam !== '_cluster'
						? `/c/${encodeURIComponent(currentClusterId)}/logs?ns=${encodeURIComponent(currentNsParam)}`
						: `/c/${encodeURIComponent(currentClusterId)}/logs`}
					{@const logsActive = /^\/c\/[^/]+\/logs(?:\/|$)/.test(page.url.pathname)}
					{@const logsLabel = tr(loc, 'Поиск по логам (Loki)', 'Log search (Loki)')}
					<div class="nav-row">
						<a
							class="nav-btn"
							class:active={logsActive}
							aria-current={logsActive ? 'page' : undefined}
							aria-label={logsLabel}
							title={logsLabel}
							href={logsHref}
							onclick={onCloseMobile}
							onmouseenter={(e) => showTooltip(e, logsLabel)}
							onmouseleave={hideTooltip}
							onfocus={(e) => showTooltip(e, logsLabel)}
							onblur={hideTooltip}
						>
							<span class="nav-item-left">
								<FileText size={16} class="nav-icon" aria-hidden="true" />
								<span class="nav-label" class:sr-only={collapsed}>{logsLabel}</span>
							</span>
						</a>
					</div>
				{/if}

				{#if hasPortForward}
					{@const pfHref = forwardPage(currentClusterId)}
					{@const pfActive = /^\/c\/[^/]+\/port-forward\/?$/.test(page.url.pathname)}
					<div class="nav-row">
						<a
							class="nav-btn"
							class:active={pfActive}
							aria-current={pfActive ? 'page' : undefined}
							aria-label={t(loc, 'portForward')}
							title={t(loc, 'portForward')}
							href={pfHref}
							onclick={onCloseMobile}
							onmouseenter={(e) => showTooltip(e, t(loc, 'portForward'))}
							onmouseleave={hideTooltip}
							onfocus={(e) => showTooltip(e, t(loc, 'portForward'))}
							onblur={hideTooltip}
						>
							<span class="nav-item-left">
								<Network size={16} class="nav-icon" aria-hidden="true" />
								<span class="nav-label" class:sr-only={collapsed}>{t(loc, 'portForward')}</span>
							</span>
						</a>
					</div>
				{/if}
			{:else}
				<div class="nav-row">
					<a
						class="nav-btn"
						aria-label={t(loc, 'apiCatalog')}
						title={t(loc, 'apiCatalog')}
						href="/clusters"
						onclick={onCloseMobile}
						onmouseenter={(e) => showTooltip(e, t(loc, 'apiCatalog'))}
						onmouseleave={hideTooltip}
						onfocus={(e) => showTooltip(e, t(loc, 'apiCatalog'))}
						onblur={hideTooltip}
					>
						<span class="nav-item-left">
							<BookOpen size={16} class="nav-icon" aria-hidden="true" />
							<span class="nav-label" class:sr-only={collapsed}>{t(loc, 'apiCatalog')}</span>
						</span>
					</a>
				</div>
			{/if}
		</div>

		{#if currentClusterId && !resourceFilter && (clusterNav.favorites.length > 0 || (!collapsed && clusterNav.recent.length > 0))}
			<div class="nav-personal-section">
				{#if clusterNav.favorites.length > 0}
					<div class="nav-group" class:collapsed={!collapsed && collapsedGroups['__favorites__']}>
						{#if !collapsed}
							<div class="nav-group-header-row">
								<button
									type="button"
									class="nav-group-header"
									aria-expanded={!collapsedGroups['__favorites__']}
									onclick={() => toggleGroup('__favorites__')}
								>
									<ChevronDown size={13} class="nav-group-arrow" aria-hidden="true" />
									<span class="nav-group-title">{t(loc, 'favorites')}</span>
								</button>
								<span class="nav-group-count" aria-hidden="true">{clusterNav.favorites.length}</span>
							</div>
						{:else}
							<div class="nav-rail-divider" aria-hidden="true"></div>
						{/if}
						<div class="nav-group-items">
							{#each clusterNav.favorites as fav (fav.id)}
								{@const IconComponent = iconForNav(fav.iconKey, fav.resourceKind)}
								{@const isActive = isFavoriteHrefActive(fav)}
								{@const tip = fav.sublabel ? `${fav.label} (${fav.sublabel})` : fav.label}
								<div class="nav-row" class:has-fav-slot={!collapsed}>
									<a
										href={fav.href}
										class="nav-btn"
										class:active={isActive}
										aria-current={isActive ? 'page' : undefined}
										aria-label={tip}
										title={tip}
										onclick={onCloseMobile}
										onmouseenter={(e) => showTooltip(e, tip)}
										onmouseleave={hideTooltip}
										onfocus={(e) => showTooltip(e, tip)}
										onblur={hideTooltip}
									>
										<span class="nav-item-left">
											<IconComponent size={16} class="nav-icon" aria-hidden="true" />
											<span class="nav-item-text" class:sr-only={collapsed}>
												<span class="nav-label">{fav.label}</span>{#if fav.sublabel}<span class="nav-sublabel">{fav.sublabel}</span>{/if}
											</span>
										</span>
									</a>
									{#if !collapsed}
										<button
											type="button"
											class="nav-fav-btn active"
											aria-label={tr(loc, `Убрать ${fav.label} из избранного`, `Remove ${fav.label} from favorites`)}
											title={tr(loc, 'Убрать из избранного', 'Remove from favorites')}
											onclick={() => removeFavoriteItem(currentClusterId, fav.id)}
										>
											<Star size={12} fill="currentColor" aria-hidden="true" />
										</button>
									{/if}
								</div>
							{/each}
						</div>
					</div>
				{/if}

				{#if clusterNav.recent.length > 0 && !collapsed}
					<div class="nav-group" class:collapsed={collapsedGroups['__recent__']}>
						<div class="nav-group-header-row">
							<button
								type="button"
								class="nav-group-header"
								aria-expanded={!collapsedGroups['__recent__']}
								onclick={() => toggleGroup('__recent__')}
							>
								<ChevronDown size={13} class="nav-group-arrow" aria-hidden="true" />
								<span class="nav-group-title">{t(loc, 'recent')}</span>
							</button>
							<div class="nav-group-meta">
								<span class="nav-group-count" aria-hidden="true">{clusterNav.recent.length}</span>
								<button
									type="button"
									class="nav-group-clear"
									aria-label={t(loc, 'clearRecent')}
									title={t(loc, 'clearRecent')}
									onclick={() => {
										expandedRecentForCluster = null;
										clearRecentForCluster(currentClusterId);
									}}
								>
									<Trash2 size={12} aria-hidden="true" />
								</button>
							</div>
						</div>
						<div class="nav-group-items" id="nav-recent-items">
							{#each visibleRecent as rec (rec.id)}
								{@const IconComponent = iconForNav(rec.iconKey, rec.resourceKind)}
								{@const isActive = isFavoriteHrefActive(rec)}
								{@const tip = rec.sublabel ? `${rec.label} (${rec.sublabel})` : rec.label}
								<div class="nav-row">
									<a
										href={rec.href}
										class="nav-btn"
										class:active={isActive}
										aria-current={isActive ? 'page' : undefined}
										title={tip}
										onclick={onCloseMobile}
									>
										<span class="nav-item-left">
											<IconComponent size={16} class="nav-icon" aria-hidden="true" />
											<span class="nav-item-text">
												<span class="nav-label">{rec.label}</span>{#if rec.sublabel}<span class="nav-sublabel">{rec.sublabel}</span>{/if}
											</span>
										</span>
									</a>
								</div>
							{/each}
						</div>
						{#if hasMoreRecent}
							<button
								type="button"
								class="nav-recent-toggle"
								aria-expanded={showAllRecent}
								aria-controls="nav-recent-items"
								onclick={toggleShowAllRecent}
							>
								{showAllRecent
									? tr(loc, 'Свернуть', 'Show less')
									: tr(loc, `Показать все (${clusterNav.recent.length})`, `Show all (${clusterNav.recent.length})`)}
							</button>
						{/if}
					</div>
				{/if}
			</div>
		{/if}

		{#if !collapsed && currentClusterId}
			<CustomResourceNav
				clusterId={currentClusterId}
				filter={resourceFilter}
				currentNs={page.url.searchParams.get('ns')}
				hasStandardMatches={filteredGroups.length > 0}
				{onCloseMobile}
				onMatchChange={(active) => (crNavActive = active)}
			/>
		{/if}

		{#if resourceFilter && filteredGroups.length === 0 && !crNavActive}
			<p class="nav-empty" role="status">{t(loc, 'noSectionsFound')}</p>
		{/if}

		{#each filteredGroups as group (group.id)}
			{@const groupTitle = translateGroupTitle(group.id, group.title, loc)}
			<div class="nav-group" class:collapsed={!collapsed && !resourceFilter && collapsedGroups[group.id]}>
				{#if resourceFilter}
					<div class="nav-group-header"><span class="nav-group-title">{groupTitle}</span></div>
				{:else if !collapsed}
					<button
						type="button"
						class="nav-group-header"
						aria-expanded={!collapsedGroups[group.id]}
						onclick={() => toggleGroup(group.id)}
					>
						<ChevronDown size={13} class="nav-group-arrow" aria-hidden="true" />
						<span class="nav-group-title">{groupTitle}</span>
					</button>
				{:else}
					<div class="nav-rail-divider" aria-hidden="true"></div>
				{/if}
				<div class="nav-group-items">
					{#each group.kinds as kind (kind)}
						{@const schema = getSchema(kind)}
						{@const IconComponent = RESOURCE_ICON_MAP[kind]}
						{@const isActive = currentResource === kind}
						{@const href = currentClusterId
							? `/c/${encodeURIComponent(currentClusterId)}/resources/${kind}`
							: `/clusters`}
						{@const isFav = Boolean(currentClusterId && favoriteIds.has(favoriteIdForSection(kind)))}
						<div class="nav-row" class:has-fav-slot={!collapsed && Boolean(currentClusterId)}>
							<a
								{href}
								class="nav-btn"
								class:active={isActive}
								aria-current={isActive ? 'page' : undefined}
								aria-label={schema.displayName}
								title={schema.displayName}
								id={`nav-${kind}`}
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, schema.displayName)}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, schema.displayName)}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									{#if IconComponent}
										<IconComponent size={16} class="nav-icon" aria-hidden="true" />
									{/if}
									<span class="nav-label" class:sr-only={collapsed}>{schema.displayName}</span>
								</span>
								{#if !collapsed && isActive && activeResourceCount !== null}
									<span class="nav-count">{activeResourceCount}</span>
								{/if}
							</a>
							{#if !collapsed && currentClusterId}
								<button
									type="button"
									class="nav-fav-btn"
									class:active={isFav}
									aria-label={isFav
										? tr(loc, `Убрать ${schema.displayName} из избранного`, `Remove ${schema.displayName} from favorites`)
										: tr(loc, `Добавить ${schema.displayName} в избранное`, `Add ${schema.displayName} to favorites`)}
									title={isFav ? tr(loc, 'Убрать из избранного', 'Remove from favorites') : tr(loc, 'В избранное', 'Add to favorites')}
									onclick={() => toggleKindFavorite(kind)}
								>
									<Star size={12} fill={isFav ? 'currentColor' : 'none'} aria-hidden="true" />
								</button>
							{/if}
						</div>
					{/each}
					{#if group.id === 'cluster' && currentClusterId}
						{@const ycHref = `/c/${encodeURIComponent(currentClusterId)}/yaml-check`}
						{@const ycActive = /^\/c\/[^/]+\/yaml-check\/?$/.test(page.url.pathname)}
						{@const ycLabel = tr(loc, 'Проверка YAML', 'YAML check')}
						<div class="nav-row">
							<a
								href={ycHref}
								class="nav-btn"
								class:active={ycActive}
								aria-current={ycActive ? 'page' : undefined}
								aria-label={ycLabel}
								title={ycLabel}
								id="nav-yaml-check"
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, ycLabel)}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, ycLabel)}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									<FileText size={16} class="nav-icon" aria-hidden="true" />
									<span class="nav-label" class:sr-only={collapsed}>{ycLabel}</span>
								</span>
							</a>
						</div>
						{@const bgNsParam = page.url.searchParams.get('ns')?.trim() || ''}
						{@const bgHref = bgNsParam && bgNsParam !== '*' && bgNsParam !== '_cluster'
							? `/c/${encodeURIComponent(currentClusterId)}/budget?ns=${encodeURIComponent(bgNsParam)}`
							: `/c/${encodeURIComponent(currentClusterId)}/budget`}
						{@const bgActive = /^\/c\/[^/]+\/budget\/?$/.test(page.url.pathname)}
						{@const bgLabel = tr(loc, 'Квоты и лимиты', 'Budget')}
						<div class="nav-row">
							<a
								href={bgHref}
								class="nav-btn"
								class:active={bgActive}
								aria-current={bgActive ? 'page' : undefined}
								aria-label={bgLabel}
								title={bgLabel}
								id="nav-budget"
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, bgLabel)}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, bgLabel)}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									<Gauge size={16} class="nav-icon" aria-hidden="true" />
									<span class="nav-label" class:sr-only={collapsed}>{bgLabel}</span>
								</span>
							</a>
						</div>
					{/if}
					{#if group.id === 'workloads' && currentClusterId}
						{@const rlNsParam = page.url.searchParams.get('ns')?.trim() || ''}
						{@const rlHref = rlNsParam && rlNsParam !== '*' && rlNsParam !== '_cluster'
							? `/c/${encodeURIComponent(currentClusterId)}/resilience?ns=${encodeURIComponent(rlNsParam)}`
							: `/c/${encodeURIComponent(currentClusterId)}/resilience`}
						{@const rlActive = /^\/c\/[^/]+\/resilience\/?$/.test(page.url.pathname)}
						{@const rlLabel = tr(loc, 'Устойчивость', 'Resilience')}
						<div class="nav-row">
							<a
								href={rlHref}
								class="nav-btn"
								class:active={rlActive}
								aria-current={rlActive ? 'page' : undefined}
								aria-label={rlLabel}
								title={rlLabel}
								id="nav-resilience"
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, rlLabel)}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, rlLabel)}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									<Shield size={16} class="nav-icon" aria-hidden="true" />
									<span class="nav-label" class:sr-only={collapsed}>{rlLabel}</span>
								</span>
							</a>
						</div>
						{@const hpaNsParam = page.url.searchParams.get('ns')?.trim() || ''}
						{@const hpaHref = hpaNsParam && hpaNsParam !== '*' && hpaNsParam !== '_cluster'
							? `/c/${encodeURIComponent(currentClusterId)}/hpa?ns=${encodeURIComponent(hpaNsParam)}`
							: `/c/${encodeURIComponent(currentClusterId)}/hpa`}
						{@const hpaActive = /^\/c\/[^/]+\/hpa\/?$/.test(page.url.pathname)}
						<div class="nav-row">
							<a
								href={hpaHref}
								class="nav-btn"
								class:active={hpaActive}
								aria-current={hpaActive ? 'page' : undefined}
								aria-label="HPA"
								title="HPA"
								id="nav-hpa"
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, 'HPA')}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, 'HPA')}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									<Activity size={16} class="nav-icon" aria-hidden="true" />
									<span class="nav-label" class:sr-only={collapsed}>HPA</span>
								</span>
							</a>
						</div>
						{@const scNsParam = page.url.searchParams.get('ns')?.trim() || ''}
						{@const scHref = scNsParam && scNsParam !== '*' && scNsParam !== '_cluster'
							? `/c/${encodeURIComponent(currentClusterId)}/schedules?ns=${encodeURIComponent(scNsParam)}`
							: `/c/${encodeURIComponent(currentClusterId)}/schedules`}
						{@const scActive = /^\/c\/[^/]+\/schedules\/?$/.test(page.url.pathname)}
						{@const scLabel = tr(loc, 'Расписания', 'Schedules')}
						<div class="nav-row">
							<a
								href={scHref}
								class="nav-btn"
								class:active={scActive}
								aria-current={scActive ? 'page' : undefined}
								aria-label={scLabel}
								title={scLabel}
								id="nav-schedules"
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, scLabel)}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, scLabel)}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									<CalendarClock size={16} class="nav-icon" aria-hidden="true" />
									<span class="nav-label" class:sr-only={collapsed}>{scLabel}</span>
								</span>
							</a>
						</div>
					{/if}
					{#if group.id === 'network' && currentClusterId}
						{@const ptHref = `/c/${encodeURIComponent(currentClusterId)}/policy-trace`}
						{@const ptActive = /^\/c\/[^/]+\/policy-trace\/?$/.test(page.url.pathname)}
						{@const ptLabel = tr(loc, 'Разбор политик', 'Policy trace')}
						<div class="nav-row">
							<a
								href={ptHref}
								class="nav-btn"
								class:active={ptActive}
								aria-current={ptActive ? 'page' : undefined}
								aria-label={ptLabel}
								title={ptLabel}
								id="nav-policy-trace"
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, ptLabel)}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, ptLabel)}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									<Network size={16} class="nav-icon" aria-hidden="true" />
									<span class="nav-label" class:sr-only={collapsed}>{ptLabel}</span>
								</span>
							</a>
						</div>
					{/if}
					{#if group.id === 'storage' && currentClusterId}
						{@const stNsParam = page.url.searchParams.get('ns')?.trim() || ''}
						{@const stHref = stNsParam && stNsParam !== '*' && stNsParam !== '_cluster'
							? `/c/${encodeURIComponent(currentClusterId)}/storage?ns=${encodeURIComponent(stNsParam)}`
							: `/c/${encodeURIComponent(currentClusterId)}/storage`}
						{@const stActive = /^\/c\/[^/]+\/storage\/?$/.test(page.url.pathname)}
						{@const stLabel = tr(loc, 'Связи томов', 'Storage map')}
						<div class="nav-row">
							<a
								href={stHref}
								class="nav-btn"
								class:active={stActive}
								aria-current={stActive ? 'page' : undefined}
								aria-label={stLabel}
								title={stLabel}
								id="nav-storage-map"
								onclick={onCloseMobile}
								onmouseenter={(e) => showTooltip(e, stLabel)}
								onmouseleave={hideTooltip}
								onfocus={(e) => showTooltip(e, stLabel)}
								onblur={hideTooltip}
							>
								<span class="nav-item-left">
									<HardDrive size={16} class="nav-icon" aria-hidden="true" />
									<span class="nav-label" class:sr-only={collapsed}>{stLabel}</span>
								</span>
							</a>
						</div>
					{/if}
				</div>
			</div>
		{/each}
	</nav>

	<div class="sidebar-footer">
		<a
			href="/fleet"
			class="footer-action-btn"
			id="btn-open-fleet"
			aria-current={page.url.pathname.startsWith('/fleet') ? 'page' : undefined}
			aria-label={tr(loc, 'Все кластеры', 'Fleet')}
			title={tr(loc, 'Все кластеры', 'Fleet')}
			onclick={onCloseMobile}
			onmouseenter={(e) => showTooltip(e, tr(loc, 'Все кластеры', 'Fleet'))}
			onmouseleave={hideTooltip}
			onfocus={(e) => showTooltip(e, tr(loc, 'Все кластеры', 'Fleet'))}
			onblur={hideTooltip}
		>
			<LayoutGrid size={16} aria-hidden="true" />
			<span class:sr-only={collapsed}>{tr(loc, 'Все кластеры', 'Fleet')}</span>
		</a>
		<a
			href="/clusters"
			class="footer-action-btn"
			id="btn-open-connections"
			aria-current={page.url.pathname.startsWith('/clusters') ? 'page' : undefined}
			aria-label={t(loc, 'connections')}
			title={t(loc, 'connections')}
			onclick={onCloseMobile}
			onmouseenter={(e) => showTooltip(e, t(loc, 'connections'))}
			onmouseleave={hideTooltip}
			onfocus={(e) => showTooltip(e, t(loc, 'connections'))}
			onblur={hideTooltip}
		>
			<Server size={16} aria-hidden="true" />
			<span class:sr-only={collapsed}>{t(loc, 'connections')}</span>
		</a>
		<a
			href="/settings"
			class="footer-action-btn"
			id="btn-open-settings"
			aria-current={page.url.pathname === '/settings' ? 'page' : undefined}
			aria-label={t(loc, 'settings')}
			title={t(loc, 'settings')}
			onclick={onCloseMobile}
			onmouseenter={(e) => showTooltip(e, t(loc, 'settings'))}
			onmouseleave={hideTooltip}
			onfocus={(e) => showTooltip(e, t(loc, 'settings'))}
			onblur={hideTooltip}
		>
			<Settings size={16} aria-hidden="true" />
			<span class:sr-only={collapsed}>{t(loc, 'settings')}</span>
		</a>
	</div>

	{#if collapsed && tooltipText}
		<div
			class="sidebar-floating-tooltip"
			role="tooltip"
			style={`top: ${tooltipTop}px; left: ${tooltipLeft}px;`}
		>
			{tooltipText}
		</div>
	{/if}

	{#if !collapsed && !isMobileViewport}
		<button
			type="button"
			class="sidebar-resizer"
			class:dragging={resizingSidebar}
			aria-label={`${t(loc, 'resizeSidebarAria')} (${desktopSidebarWidth ?? SIDEBAR_DEFAULT_WIDTH}px)`}
			title={t(loc, 'resizeSidebarTitle')}
			onpointerdown={handleSidebarResizePointerDown}
			onkeydown={handleSidebarResizeKeydown}
			ondblclick={() => resetSidebarWidth()}
		></button>
	{/if}
</aside>

<style>
	.sidebar .sidebar-header {
		padding: 0 8px 0;
		gap: 4px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.sidebar .cmd-trigger-btn {
		height: 30px;
		padding: 0 7px 0 8px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text);
		font-size: 12px;
		font-weight: 500;
	}

	.sidebar .cmd-trigger-btn:hover {
		background: var(--bg-hover);
		border-color: var(--border-hover);
		color: var(--text-bright);
	}

	.sidebar .cmd-trigger-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -1px;
	}

	.sidebar .kbd {
		font-family: var(--font-mono);
		font-size: 10px;
		line-height: 1.2;
		padding: 1px 4px;
		background: var(--bg-subtle);
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-xs);
		color: var(--text-muted);
	}

	.sidebar .sidebar-search {
		height: 27px;
		gap: 6px;
		padding: 0 4px 0 6px;
		margin-bottom: -1px;
		background: transparent;
		border: 0;
		border-bottom: 1px solid transparent;
		border-radius: 0;
		color: var(--text-muted);
		transition: border-color 0.12s ease, box-shadow 0.12s ease;
	}

	.sidebar .sidebar-search:focus-within {
		border-color: transparent;
		border-bottom-color: var(--focus-color);
		box-shadow: inset 0 -1px 0 var(--focus-color);
	}

	.sidebar .sidebar-search input {
		font-size: 12px;
		color: var(--text);
	}

	.sidebar .sidebar-search-clear {
		width: 20px;
		height: 20px;
		padding: 0;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius-xs);
		color: var(--text-dim);
		cursor: pointer;
		flex-shrink: 0;
	}

	.sidebar .sidebar-search-clear:hover {
		color: var(--text-bright);
		background: var(--bg-hover);
	}

	.sidebar :global(.sidebar-control-icon) {
		width: 13px;
		height: 13px;
		stroke-width: 1.7;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.sidebar .nav-tree {
		padding: 6px 8px 8px;
	}

	.sidebar .nav-utility-section {
		padding: 0 0 6px;
		margin-bottom: 2px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.sidebar .nav-personal-section {
		padding: 2px 0 6px;
		margin-bottom: 2px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.sidebar .nav-group {
		padding-top: 6px;
	}

	.sidebar .nav-group-header-row {
		padding-right: 4px;
		gap: 4px;
	}

	.sidebar .nav-group-header {
		justify-content: flex-start;
		gap: 6px;
		padding: 4px 6px 3px 8px;
		font-size: 11.5px;
		font-weight: 600;
		letter-spacing: 0.01em;
		line-height: 1.25;
		color: var(--text-muted);
		border-radius: var(--radius-sm);
		flex: 1;
		min-width: 0;
	}

	.sidebar .nav-group-header:hover {
		color: var(--text-bright);
	}

	.sidebar .nav-group-title {
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.sidebar :global(.nav-group-arrow) {
		width: 13px;
		height: 13px;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.sidebar .nav-group-meta {
		display: inline-flex;
		align-items: center;
		gap: 2px;
		flex-shrink: 0;
	}

	.sidebar .nav-group-count {
		font-family: var(--font-mono);
		font-size: 11px;
		line-height: 1;
		font-variant-numeric: tabular-nums;
		color: var(--text-dim);
		padding: 0 4px;
		flex-shrink: 0;
	}

	.sidebar .nav-group-clear {
		width: 22px;
		height: 22px;
		margin-top: 0;
		padding: 0;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius-xs);
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.sidebar .nav-group-clear:hover {
		color: var(--text-bright);
		background: var(--bg-hover);
	}

	.sidebar .nav-group-clear:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
	}

	.sidebar .nav-row {
		position: relative;
		gap: 0;
	}

	.sidebar .nav-btn,
	.sidebar .footer-action-btn {
		position: relative;
		height: 30px;
		padding: 0 8px;
		border-radius: var(--radius-sm);
		font-size: 12.5px;
		line-height: 1.3;
	}

	.sidebar .nav-row.has-fav-slot .nav-btn {
		padding-right: 28px;
	}

	.sidebar .nav-btn.active,
	.sidebar .footer-action-btn[aria-current='page'] {
		background: var(--badge-info-bg);
		color: var(--text-bright);
		font-weight: 500;
	}

	.sidebar .nav-btn.active::before,
	.sidebar .footer-action-btn[aria-current='page']::before {
		content: '';
		position: absolute;
		left: 0;
		top: 5px;
		bottom: 5px;
		width: 2px;
		border-radius: 1px;
		background: var(--accent);
	}

	.sidebar .nav-count {
		font-family: var(--font-mono);
		font-size: 11px;
		font-weight: 500;
		line-height: 1;
		font-variant-numeric: tabular-nums;
		color: var(--text-muted);
	}

	.sidebar .nav-btn.active .nav-count {
		color: var(--text-bright);
	}

	.sidebar .nav-sublabel {
		font-variant-numeric: tabular-nums;
		max-width: 76px;
	}

	.sidebar .nav-fav-btn {
		position: absolute;
		right: 4px;
		top: 50%;
		transform: translateY(-50%);
		width: 22px;
		height: 22px;
		border-radius: var(--radius-xs);
	}

	.sidebar .nav-fav-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
	}

	.sidebar .nav-recent-toggle {
		width: 100%;
		height: 26px;
		padding: 0 8px 0 32px;
		margin-top: 1px;
		border-radius: var(--radius-sm);
		font-size: 11.5px;
		font-variant-numeric: tabular-nums;
		color: var(--text-muted);
		text-align: left;
		cursor: pointer;
	}

	.sidebar .nav-recent-toggle:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.sidebar .nav-recent-toggle:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
	}

	.sidebar .nav-group.collapsed .nav-recent-toggle {
		display: none;
	}

	.sidebar .nav-empty {
		padding: 12px 8px;
		font-size: 12px;
		color: var(--text-dim);
	}

	.sidebar.collapsed .sidebar-header {
		padding: 0 6px 8px;
		gap: 4px;
		align-items: center;
	}

	.sidebar.collapsed .nav-tree {
		padding: 4px 6px 8px;
	}

	.sidebar.collapsed .nav-utility-section,
	.sidebar.collapsed .nav-personal-section {
		padding: 0;
		margin: 0;
		border-bottom: 0;
	}

	.sidebar.collapsed .nav-group {
		padding-top: 0;
	}

	.sidebar.collapsed .nav-btn,
	.sidebar.collapsed .footer-action-btn {
		justify-content: center;
		padding: 0;
	}

	.sidebar.collapsed .nav-btn-icon-only {
		width: 34px;
		height: 32px;
		padding: 0;
		justify-content: center;
	}

	.sidebar.collapsed .nav-btn.active::before,
	.sidebar.collapsed .footer-action-btn[aria-current='page']::before {
		top: 6px;
		bottom: 6px;
	}

	.sidebar.collapsed .sidebar-footer {
		padding: 6px;
		align-items: center;
	}

	@media (max-width: 960px) {
		.sidebar-collapse-btn { display: none; }
	}

	@media (max-width: 768px) {
		.sidebar .cmd-trigger-btn {
			min-height: 36px;
		}

		.sidebar .sidebar-search {
			min-height: 32px;
		}

		.sidebar .sidebar-search-clear {
			width: 24px;
			height: 24px;
			min-height: 0;
		}

		.sidebar .nav-btn,
		.sidebar .footer-action-btn {
			height: 38px;
			min-height: 40px;
			font-size: 13.5px;
		}

		.sidebar .nav-row.has-fav-slot .nav-btn {
			padding-right: 34px;
		}

		.sidebar .nav-fav-btn,
		.sidebar .nav-group-clear {
			width: 28px;
			height: 28px;
			min-height: 28px;
		}

		.sidebar .nav-recent-toggle {
			min-height: 34px;
			font-size: 12.5px;
		}
	}
</style>
