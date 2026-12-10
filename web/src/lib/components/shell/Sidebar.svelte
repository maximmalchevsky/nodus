<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { page } from '$app/state';
	import { activeClusterId, activeCluster } from '../../stores/clusters';
	import LogoC from '../brand/LogoC.svelte';
	import {
		RESOURCE_GROUPS,
		getSchema
	} from '../../resources/schemaRegistry';
	import type { ResourceKind } from '../../api/types';
	import { forwardPage, portForwardEnabled } from '../../api/portForward';
	import {
		Server,
		Folder,
		Bell,
		Box,
		Layers,
		Copy,
		Database,
		Cpu,
		FileText,
		Clock,
		Network,
		Globe,
		Shield,
		FileCode,
		Lock,
		HardDrive,
		Disc,
		ChevronDown,
		ChevronRight,
		Search,
		Settings,
		X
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

	onMount(() => {
		const platform = (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform || navigator.platform;
		isMac = /mac/i.test(platform);
		const controller = new AbortController();
		void portForwardEnabled(controller.signal).then(value=>{if(!controller.signal.aborted)hasPortForward=value;}).catch(()=>{});
		return ()=>controller.abort();
	});

	let collapsedGroups = $state<Record<string, boolean>>({});

	function toggleGroup(groupId: string) {
		collapsedGroups[groupId] = !collapsedGroups[groupId];
	}

	async function handleKeydown(e: KeyboardEvent) {
		if (isMac && !e.defaultPrevented && !e.isComposing && e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey &&
			(e.code === 'KeyK' || e.key.toLowerCase() === 'k')) {
			e.preventDefault();
			if (!mobileOpen && window.matchMedia('(max-width: 960px)').matches) onOpenMobile?.();
			await tick();
			searchInput?.focus({ preventScroll: true });
			searchInput?.select();
			return;
		}
		if (e.key === 'Escape' && mobileOpen) {
			onCloseMobile?.();
		}
	}

	// Map icon component for each resource kind
	const ICON_MAP: Record<ResourceKind, any> = {
		nodes: Server,
		namespaces: Folder,
		events: Bell,
		pods: Box,
		deployments: Layers,
		replicasets: Copy,
		statefulsets: Database,
		daemonsets: Cpu,
		jobs: FileText,
		cronjobs: Clock,
		services: Network,
		ingresses: Globe,
		networkpolicies: Shield,
		configmaps: FileCode,
		secrets: Lock,
		persistentvolumeclaims: HardDrive,
		persistentvolumes: Disc
	};

	let currentClusterId = $derived($activeClusterId || '');
	let currentResource = $derived(/^\/c\/[^/]+\/resources\//.test(page.url.pathname) ? page.params.resource as ResourceKind | undefined : undefined);

	// Filter groups and kinds based on search query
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
</script>

<svelte:window onkeydown={handleKeydown} />

<aside
	class="sidebar"
	class:mobile-open={mobileOpen}
	id="sidebar"
	aria-label="Навигация по кластеру"
>
	<div class="sidebar-header">
		<div class="sidebar-brand-row">
			<a href="/clusters" class="brand-line" onclick={onCloseMobile}>
				<LogoC size={18} class="brand-mark" />
				<span>Nodus</span>
			</a>
			<button
				type="button"
				class="sidebar-close-btn"
				aria-label="Закрыть навигацию"
				onclick={onCloseMobile}
			>
				<X size={15} />
			</button>
		</div>
		<div class="sidebar-search">
			<Search size={14} class="nav-icon" style="margin-right: 6px;" />
			<input
				type="text"
				placeholder="Поиск ресурсов"
				aria-label="Поиск по меню ресурсов"
				aria-keyshortcuts={isMac ? 'Meta+K' : undefined}
				bind:this={searchInput}
				bind:value={searchQuery}
			/>
			{#if searchQuery}
				<button
					type="button"
					class="btn-ghost sidebar-search-clear"
					style="padding:0 2px; font-size:12px; cursor:pointer;"
					onclick={() => (searchQuery = '')}
					aria-label="Очистить"
				>
					<X size={12} />
				</button>
			{:else if isMac}
				<span class="kbd">⌘K</span>
			{/if}
		</div>
	</div>

	<nav class="nav-tree" id="nav-tree" aria-label="Ресурсы Kubernetes">
		<div class="nav-utility-section">
			<a class="nav-btn" class:active={/^\/c\/[^/]+\/api(?:\/|$)/.test(page.url.pathname)} href={currentClusterId ? `/c/${encodeURIComponent(currentClusterId)}/api` : '/clusters'} onclick={onCloseMobile}><span class="nav-item-left"><Search size={14} class="nav-icon"/><span class="nav-label">Каталог API</span></span></a>
			{#if currentClusterId}
				<a class="nav-btn" class:active={/^\/c\/[^/]+\/certificates\/?$/.test(page.url.pathname)} href={`/c/${encodeURIComponent(currentClusterId)}/certificates`} onclick={onCloseMobile}><span class="nav-item-left"><Lock size={14} class="nav-icon"/><span class="nav-label">TLS-сертификаты</span></span></a>
			{/if}
			{#if currentClusterId && hasPortForward}
				<a class="nav-btn" class:active={/^\/c\/[^/]+\/port-forward\/?$/.test(page.url.pathname)} href={forwardPage(currentClusterId)} onclick={onCloseMobile}><span class="nav-item-left"><Network size={14} class="nav-icon"/><span class="nav-label">Port-forward</span></span></a>
			{/if}
		</div>
		{#each filteredGroups as group (group.id)}
			<div class="nav-group" class:collapsed={collapsedGroups[group.id]}>
				<button
					type="button"
					class="nav-group-header"
					aria-expanded={!collapsedGroups[group.id]}
					onclick={() => toggleGroup(group.id)}
				>
					<span class="nav-group-title">
						{#if collapsedGroups[group.id]}
							<ChevronRight size={12} class="nav-group-arrow" />
						{:else}
							<ChevronDown size={12} class="nav-group-arrow" />
						{/if}
						{group.title}
					</span>
				</button>
				<div class="nav-group-items">
					{#each group.kinds as kind (kind)}
						{@const schema = getSchema(kind)}
						{@const IconComponent = ICON_MAP[kind]}
						{@const isActive = currentResource === kind}
						{@const href = currentClusterId
							? `/c/${encodeURIComponent(currentClusterId)}/resources/${kind}`
							: `/clusters`}
						<a
							{href}
							class="nav-btn"
							class:active={isActive}
							id={`nav-${kind}`}
							onclick={onCloseMobile}
						>
							<span class="nav-item-left">
								{#if IconComponent}
									<IconComponent size={14} class="nav-icon" />
								{/if}
								<span class="nav-label">{schema.displayName}</span>
							</span>
							{#if isActive && activeResourceCount !== null}
								<span class="nav-count">{activeResourceCount}</span>
							{/if}
						</a>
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
			title="Кластеры и подключения"
			onclick={onCloseMobile}
		>
			<Server size={14} />
			<span>Подключения</span>
		</a>
		<a
			href="/settings"
			class="footer-action-btn"
			id="btn-open-settings"
			title="Настройки консоли"
			onclick={onCloseMobile}
		>
			<Settings size={14} />
			<span>Настройки</span>
		</a>	</div>
</aside>
