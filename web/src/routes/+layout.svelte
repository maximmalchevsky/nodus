<script lang="ts">
	import { onMount, tick } from 'svelte';
	import type { LayoutProps } from './$types';
	import Header from '$lib/components/shell/Header.svelte';
	import Sidebar from '$lib/components/shell/Sidebar.svelte';
	import { initSettings } from '$lib/stores/settings';
	import { loadClusters, activeResourceCount } from '$lib/stores/clusters';
	import { ensureSession } from '$lib/api/client';
	import '$lib/styles/nodus.css';

	let { children }: LayoutProps = $props();

	let mobileNavOpen = $state(false);

	onMount(() => {
		initSettings();
		ensureSession().catch(() => {});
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
</script>

<svelte:head>
	<meta charset="utf-8" />
	<meta name="viewport" content="width=device-width, initial-scale=1.0" />
	<title>Nodus · Kubernetes Console</title>
	<link rel="icon" href="/favicon.svg" />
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
		<main style="flex: 1; display: flex; flex-direction: column; min-height: 0; min-width: 0; overflow: hidden;">
			{@render children()}
		</main>
	</div>
</div>
