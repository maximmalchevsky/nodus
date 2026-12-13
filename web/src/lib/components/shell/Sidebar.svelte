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
	import { RESOURCE_GROUPS, getSchema } from '../../resources/schemaRegistry';
	import { RESOURCE_ICON_MAP, iconForNav } from '../../resources/resourceIcons';
	import type { ResourceKind } from '../../api/types';
	import { forwardPage, portForwardEnabled } from '../../api/portForward';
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
		ChevronDown,
		BookOpen,
		GitBranch,
		Lock,
		Network,
		Search,
		Server,
		Settings,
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
	let favoriteIds = $derived(new Set(clusterNav.favorites.map((item) => item.id)));

	let filteredGroups = $derived.by(() => {
		const q = searchQuery.trim().toLowerCase();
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
				<LogoC size={18} class="brand-mark" />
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
					<Search size={14} class="nav-icon" aria-hidden="true" />
					<span>{t(loc, 'quickGo')}</span>
				</span>
				<span class="kbd">{paletteShortcut}</span>
			</button>
			<div class="sidebar-search">
				<Search size={14} class="nav-icon" style="margin-right: 6px;" aria-hidden="true" />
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
						style="padding:0 2px; font-size:12px; cursor:pointer;"
						onclick={() => (searchQuery = '')}
						aria-label={t(loc, 'clearSearch')}
					>
						<X size={12} />
					</button>
				{/if}
			</div>
		{/if}
	</div>

	<nav class="nav-tree" id="nav-tree" aria-label={t(loc, 'navAria')}>
		{#if currentClusterId && !searchQuery.trim() && (clusterNav.favorites.length > 0 || clusterNav.recent.length > 0)}
			{#if clusterNav.favorites.length > 0}
				<div class="nav-group" class:collapsed={!collapsed && collapsedGroups['__favorites__']}>
					{#if !collapsed}
						<button
							type="button"
							class="nav-group-header"
							aria-expanded={!collapsedGroups['__favorites__']}
							onclick={() => toggleGroup('__favorites__')}
						>
							{t(loc, 'favorites')}
							<ChevronDown size={14} class="nav-group-arrow" aria-hidden="true" />
						</button>
					{:else}
						<div class="nav-rail-divider" aria-hidden="true"></div>
					{/if}
					<div class="nav-group-items">
						{#each clusterNav.favorites as fav (fav.id)}
							{@const IconComponent = iconForNav(fav.iconKey, fav.resourceKind)}
							{@const isActive = isFavoriteHrefActive(fav)}
							{@const tip = fav.sublabel ? `${fav.label} (${fav.sublabel})` : fav.label}
							<div class="nav-row">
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
							{t(loc, 'recent')}
							<ChevronDown size={14} class="nav-group-arrow" aria-hidden="true" />
						</button>
						<button
							type="button"
							class="nav-group-clear"
							aria-label={t(loc, 'clearRecent')}
							title={t(loc, 'clearRecent')}
							onclick={() => clearRecentForCluster(currentClusterId)}
						>
							<Trash2 size={12} aria-hidden="true" />
						</button>
					</div>
					<div class="nav-group-items">
						{#each clusterNav.recent as rec (rec.id)}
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
				</div>
			{/if}
		{/if}

		<div class="nav-utility-section">
			{#if currentClusterId}
				{@const ovHref = `/c/${encodeURIComponent(currentClusterId)}`}
				{@const ovActive = /^\/c\/[^/]+\/?$/.test(page.url.pathname)}
				{@const ovFav = favoriteIds.has('utility:overview')}
				<div class="nav-row">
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
				<div class="nav-row">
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
				{@const apiActive = /^\/c\/[^/]+\/api(?:\/|$)/.test(page.url.pathname)}
				{@const apiFav = favoriteIds.has('utility:api')}
				<div class="nav-row">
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

				{@const certHref = `/c/${encodeURIComponent(currentClusterId)}/certificates`}
				{@const certActive = /^\/c\/[^/]+\/certificates\/?$/.test(page.url.pathname)}
				{@const certFav = favoriteIds.has('utility:certificates')}
				<div class="nav-row">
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

				{#if hasPortForward}
					{@const pfHref = forwardPage(currentClusterId)}
					{@const pfActive = /^\/c\/[^/]+\/port-forward\/?$/.test(page.url.pathname)}
					<div class="nav-row">
						<a
							class="nav-btn"
							class:active={pfActive}
							aria-current={pfActive ? 'page' : undefined}
							aria-label="Port-forward"
							title="Port-forward"
							href={pfHref}
							onclick={onCloseMobile}
							onmouseenter={(e) => showTooltip(e, 'Port-forward')}
							onmouseleave={hideTooltip}
							onfocus={(e) => showTooltip(e, 'Port-forward')}
							onblur={hideTooltip}
						>
							<span class="nav-item-left">
								<Network size={16} class="nav-icon" aria-hidden="true" />
								<span class="nav-label" class:sr-only={collapsed}>Port-forward</span>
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

		{#each filteredGroups as group (group.id)}
			{@const groupTitle = translateGroupTitle(group.id, group.title, loc)}
			<div class="nav-group" class:collapsed={!collapsed && collapsedGroups[group.id]}>
				{#if !collapsed}
					<button
						type="button"
						class="nav-group-header"
						aria-expanded={!collapsedGroups[group.id]}
						onclick={() => toggleGroup(group.id)}
					>
						{groupTitle}
						<ChevronDown size={14} class="nav-group-arrow" aria-hidden="true" />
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
						<div class="nav-row">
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
				</div>
			</div>
		{/each}
	</nav>

	<div class="sidebar-footer">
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
