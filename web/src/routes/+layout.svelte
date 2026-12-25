<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { afterNavigate } from '$app/navigation';
	import { page } from '$app/state';
	import { get } from 'svelte/store';
	import type { LayoutProps } from './$types';
	import Header from '$lib/components/shell/Header.svelte';
	import Sidebar from '$lib/components/shell/Sidebar.svelte';
	import ResourceTabsBar from '$lib/components/shell/ResourceTabsBar.svelte';
	import BottomPanel from '$lib/components/shell/BottomPanel.svelte';
	import CommandPalette from '$lib/components/shell/CommandPalette.svelte';
	import { activeBottomDock, bottomDockUi } from '$lib/stores/bottomDock';
	import { initSettings } from '$lib/stores/settings';
	import { applyDocumentLocale, localeStore, t } from '$lib/i18n';
	import { loadClusters, activeClusterId, activeResourceCount } from '$lib/stores/clusters';
	import {
		navHistoryStore,
		recordHistoryNavigation,
		setHistoryRouterActive
	} from '$lib/stores/navHistory';
	import { setActiveResourceTabId } from '$lib/stores/resourceTabs';
	import { capabilitiesLoaded, execEnabled, lokiEnabled, prometheusEnabled } from '$lib/stores/features';
	import { ensureSession, request } from '$lib/api/client';
	import '$lib/styles/nodus.css';

	let { children }: LayoutProps = $props();

	let mobileNavOpen = $state(false);

	setHistoryRouterActive(true);
	afterNavigate((nav) => {
		if (!nav.to?.url) return;
		const clusterMatch = nav.to.url.pathname.match(/^\/c\/([^/]+)/);
		const detailMatch = nav.to.url.pathname.match(/^\/c\/([^/]+)\/resources\/[^/]+\/[^/]+\/[^/]+\/?$/);
		if (clusterMatch && !detailMatch) {
			setActiveResourceTabId(decodeURIComponent(clusterMatch[1]), null);
		}
		if (nav.type === 'popstate') {
			recordHistoryNavigation(nav.to.url, 'popstate', nav.delta);
			return;
		}
		if (nav.type === 'enter') {
			recordHistoryNavigation(nav.to.url, 'push');
			return;
		}
		const fromUrl = nav.from?.url;
		const toUrl = nav.to.url;
		const onlyInspectorQueryChanged =
			Boolean(fromUrl) &&
			fromUrl!.pathname === toUrl.pathname &&
			(fromUrl!.searchParams.get('ns') || '*') === (toUrl.searchParams.get('ns') || '*') &&
			fromUrl!.search !== toUrl.search;
		recordHistoryNavigation(toUrl, onlyInspectorQueryChanged ? 'replace' : 'push');
	});

	onMount(() => {
		initSettings();
		applyDocumentLocale($localeStore);
		if (get(navHistoryStore).entries.length === 0) {
			recordHistoryNavigation(page.url.href, 'push');
		}
		ensureSession().catch(() => {});
		void request<{ exec?: boolean; prometheus?: boolean; loki?: boolean }>('/api/v1/capabilities')
			.then(features => {
				execEnabled.set(features.exec === true);
				prometheusEnabled.set(features.prometheus === true);
				lokiEnabled.set(features.loki === true);
				capabilitiesLoaded.set(true);
			})
			.catch(() => {
				execEnabled.set(false);
				prometheusEnabled.set(false);
				lokiEnabled.set(false);
				capabilitiesLoaded.set(true);
			});
		loadClusters();
		const compactWorkspace = window.matchMedia('(max-width: 960px)');
		function onWorkspaceResize(event: MediaQueryListEvent) {
			if (!event.matches) mobileNavOpen = false;
		}
		compactWorkspace.addEventListener('change', onWorkspaceResize);
		return () => compactWorkspace.removeEventListener('change', onWorkspaceResize);
	});

	async function toggleMobileNav() {
		if (mobileNavOpen) {
			closeMobileNav();
			return;
		}
		mobileNavOpen = true;
		await tick();
		if (mobileNavOpen) document.querySelector<HTMLElement>('.sidebar-close-btn')?.focus();
	}

	async function closeMobileNav() {
		if (!mobileNavOpen) return;
		mobileNavOpen = false;
		await tick();
		if (!mobileNavOpen) document.getElementById('mobile-burger-btn')?.focus({ preventScroll: true });
	}
	let dockExpanded = $derived(
		Boolean($activeClusterId) &&
			$activeBottomDock.tabs.length > 0 &&
			$bottomDockUi.expanded &&
			!$bottomDockUi.collapsed
	);
	$effect(() => {
		applyDocumentLocale($localeStore);
	});
</script>

<svelte:head>
	<meta charset="utf-8" />
	<meta name="viewport" content="width=device-width, initial-scale=1.0" />
	<title>{t($localeStore, 'appTitle')}</title>
</svelte:head>

<div class="sidebar-backdrop" class:open={mobileNavOpen} onclick={closeMobileNav} aria-hidden="true"></div>

<div id="app-layout" class="app-container">
	<Sidebar
		mobileOpen={mobileNavOpen}
		onCloseMobile={closeMobileNav}
		onOpenMobile={() => (mobileNavOpen = true)}
		activeResourceCount={$activeResourceCount}
	/>

	<div class="main-content-wrapper" inert={mobileNavOpen}>
		<Header sidebarMobileOpen={mobileNavOpen} onToggleSidebarMobile={toggleMobileNav} />
		<main
			style={dockExpanded
				? 'display: none;'
				: 'flex: 1; display: flex; flex-direction: column; min-height: 0; min-width: 0; overflow: hidden;'}
		>
			<ResourceTabsBar />
			{@render children()}
		</main>
		<BottomPanel />
	</div>
</div>

<CommandPalette />
