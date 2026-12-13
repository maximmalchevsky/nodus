<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { activeClusterId } from '../../stores/clusters';
	import {
		activeClusterResourceTabs,
		closeResourceTab,
		resourceTabHref,
		setActiveResourceTabId,
		togglePinResourceTab,
		type ResourceTab
	} from '../../stores/resourceTabs';
	import { localeStore, t } from '../../i18n';
	import {
		detectIsMac,
		formatShortcut,
		hasOpenModalOrMenu,
		isEditableTarget,
		keybindingsStore,
		matchesShortcutEvent
	} from '../../stores/keybindings';
	import { getSchema } from '../../resources/schemaRegistry';
	import { iconForNav } from '../../resources/resourceIcons';
	import { Pin, PinOff, X } from '@lucide/svelte';

	let loc = $derived($localeStore);
	let kb = $derived($keybindingsStore);
	let isMac = $state(false);
	let pinShortcutHint = $derived(formatShortcut(kb.pinResourceTab, isMac));
	let closeShortcutHint = $derived(formatShortcut(kb.closeResourceTab, isMac));

	onMount(() => {
		isMac = detectIsMac();
	});

	let clusterId = $derived($activeClusterId || page.params.id || '');
	let isClusterWorkspace = $derived(Boolean(clusterId) && page.url.pathname.startsWith('/c/'));
	let bucket = $derived($activeClusterResourceTabs);
	let tabs = $derived<ResourceTab[]>(isClusterWorkspace ? bucket.tabs : []);
	let activeTabId = $derived<string | null>(
		isClusterWorkspace ? bucket.activeTabId : null
	);

	let activeIdx = $derived(tabs.findIndex((t) => t.id === activeTabId));
	let tabListEl = $state<HTMLDivElement | null>(null);

	function tabHrefForCurrentContext(tab: ResourceTab): string {
		return resourceTabHref(tab);
	}

	function shortKindLabel(tab: ResourceTab): string {
		try {
			return getSchema(tab.resourceKind).displayName;
		} catch {
			return tab.resourceKind;
		}
	}

	function tabTooltip(tab: ResourceTab): string {
		const kindLabel = shortKindLabel(tab);
		const nsPart = tab.namespace !== '_cluster' ? `${tab.namespace}/` : '';
		const tabPart = tab.tab && tab.tab !== 'overview' ? ` · ${tab.tab}` : '';
		return `${kindLabel}: ${nsPart}${tab.name}${tabPart}`;
	}

	function currentDetailListUrl(fallbackKind?: string): string {
		const kind = page.params.resource || fallbackKind || 'pods';
		const url = new URL(`/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(kind)}`, 'http://localhost');
		const currentNs = page.url.searchParams.get('ns');
		if (currentNs && currentNs !== '*') {
			url.searchParams.set('ns', currentNs);
		}
		return `${url.pathname}${url.search}`;
	}

	function activateTab(tab: ResourceTab, opts: { keepFocus?: boolean } = {}) {
		if (!clusterId) return;
		setActiveResourceTabId(clusterId, tab.id);
		const href = tabHrefForCurrentContext(tab);
		const currentRel = `${page.url.pathname}${page.url.search}`;
		if (href !== currentRel) {
			void goto(href, opts.keepFocus ? { reset: false } : undefined);
		}
	}

	function handleTogglePin(tab: ResourceTab, event: MouseEvent) {
		event.stopPropagation();
		if (!clusterId) return;
		togglePinResourceTab(clusterId, tab.id);
	}

	function handleCloseTab(tab: ResourceTab, event?: Event) {
		event?.stopPropagation();
		if (!clusterId) return;
		const idx = tabs.findIndex((t) => t.id === tab.id);
		const matchesRoute =
			Boolean(page.params.name) &&
			page.params.resource === tab.resourceKind &&
			(page.params.namespace || '_cluster') === tab.namespace &&
			page.params.name === tab.name;

		if (activeTabId !== tab.id && matchesRoute) {
			setActiveResourceTabId(clusterId, tab.id);
		}

		const result = closeResourceTab(clusterId, tab.id);
		const wasActiveRoute = result.closedActive || matchesRoute;
		if (wasActiveRoute) {
			if (result.nextTab) {
				void goto(tabHrefForCurrentContext(result.nextTab));
			} else if (page.params.name) {
				void goto(currentDetailListUrl(tab.resourceKind));
			}
		} else if (idx >= 0) {
			void tick().then(() => {
				const buttons = tabListEl?.querySelectorAll<HTMLButtonElement>('[role="tab"]');
				if (!buttons || buttons.length === 0) return;
				const nextFocusIdx = Math.min(idx, buttons.length - 1);
				buttons[nextFocusIdx]?.focus({ preventScroll: true });
			});
		}
	}

	async function handleTabKeydown(tab: ResourceTab, idx: number, event: KeyboardEvent) {
		if (tabs.length === 0) return;
		let nextIdx = -1;
		if (event.key === 'ArrowRight') {
			nextIdx = (idx + 1) % tabs.length;
		} else if (event.key === 'ArrowLeft') {
			nextIdx = (idx - 1 + tabs.length) % tabs.length;
		} else if (event.key === 'Home') {
			nextIdx = 0;
		} else if (event.key === 'End') {
			nextIdx = tabs.length - 1;
		} else if (event.key === 'Delete') {
			event.preventDefault();
			handleCloseTab(tab);
			return;
		}
		if (nextIdx !== -1) {
			event.preventDefault();
			const nextTab = tabs[nextIdx];
			activateTab(nextTab, { keepFocus: true });
			const immediateEl = document.getElementById(`resource-tab-btn-${nextIdx}`);
			immediateEl?.focus({ preventScroll: true });
			await tick();
			const el = document.getElementById(`resource-tab-btn-${nextIdx}`);
			el?.focus({ preventScroll: true });
			el?.closest<HTMLElement>('.resource-tab-item')?.scrollIntoView?.({
				block: 'nearest',
				inline: 'nearest'
			});
		}
	}

	function handleGlobalTabShortcuts(event: KeyboardEvent) {
		if (!isClusterWorkspace || tabs.length === 0) return;
		if (event.defaultPrevented || isEditableTarget(event.target) || hasOpenModalOrMenu()) return;

		if (matchesShortcutEvent(event, kb.prevResourceTab, isMac)) {
			event.preventDefault();
			const baseIdx = activeIdx >= 0 ? activeIdx : 0;
			const targetTab = tabs[(baseIdx - 1 + tabs.length) % tabs.length];
			if (targetTab) activateTab(targetTab);
			return;
		}
		if (matchesShortcutEvent(event, kb.nextResourceTab, isMac)) {
			event.preventDefault();
			const baseIdx = activeIdx >= 0 ? activeIdx : tabs.length - 1;
			const targetTab = tabs[(baseIdx + 1) % tabs.length];
			if (targetTab) activateTab(targetTab);
			return;
		}
		const target = tabs[activeIdx >= 0 ? activeIdx : -1];
		if (!target) return;
		if (matchesShortcutEvent(event, kb.pinResourceTab, isMac)) {
			event.preventDefault();
			togglePinResourceTab(clusterId, target.id);
			return;
		}
		if (matchesShortcutEvent(event, kb.closeResourceTab, isMac)) {
			event.preventDefault();
			handleCloseTab(target);
		}
	}

	$effect(() => {
		const targetId = activeTabId;
		if (!targetId || !tabListEl) return;
		void tick().then(() => {
			if (!tabListEl?.isConnected) return;
			const items = Array.from(tabListEl.querySelectorAll<HTMLElement>('.resource-tab-item'));
			const activeEl = items.find((el) => el.dataset.tabId === targetId);
			activeEl?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
		});
	});
</script>

<svelte:window onkeydown={handleGlobalTabShortcuts} />

{#if tabs.length > 0}
	<div class="resource-tabs-bar" aria-label={t(loc, 'resourceTabsAria')}>
		<div
			bind:this={tabListEl}
			class="resource-tabs-list"
			role="tablist"
			aria-label={t(loc, 'openedResourcesAria')}
		>
			{#each tabs as tab, idx (tab.id)}
				{@const isActive = activeTabId === tab.id}
				{@const KindIcon = iconForNav(tab.resourceKind)}
				<div
					class="resource-tab-item"
					class:active={isActive}
					class:preview={!tab.pinned}
					class:pinned={tab.pinned}
					data-tab-id={tab.id}
					data-kind={tab.resourceKind}
					data-namespace={tab.namespace}
				>
					<button
						type="button"
						role="tab"
						id={`resource-tab-btn-${idx}`}
						class="resource-tab-trigger"
						aria-selected={isActive}
						tabindex={isActive || (activeIdx === -1 && idx === 0) ? 0 : -1}
						title={tabTooltip(tab)}
						onclick={() => activateTab(tab)}
						ondblclick={() => !tab.pinned && togglePinResourceTab(clusterId, tab.id)}
						onkeydown={(e) => handleTabKeydown(tab, idx, e)}
					>
						<KindIcon size={12} class="resource-tab-icon" aria-hidden="true" />
						<span class="resource-tab-kind">{tab.resourceKind}</span>
						{#if tab.namespace !== '_cluster'}
							<span class="resource-tab-ns">{tab.namespace}/</span>
						{/if}
						<span class="resource-tab-name">{tab.name}</span>
					</button>
					<button
						type="button"
						class="resource-tab-action resource-tab-pin"
						class:active={tab.pinned}
						aria-label={tab.pinned ? `${t(loc, 'unpinTab')} ${tab.name}` : `${t(loc, 'pinTab')} ${tab.name}`}
						aria-pressed={tab.pinned}
						title={`${tab.pinned ? t(loc, 'unpinTab') : t(loc, 'pinTab')} (${pinShortcutHint})`}
						onclick={(e) => handleTogglePin(tab, e)}
					>
						{#if tab.pinned}
							<Pin size={11} aria-hidden="true" />
						{:else}
							<PinOff size={11} aria-hidden="true" />
						{/if}
					</button>
					<button
						type="button"
						class="resource-tab-action resource-tab-close"
						aria-label={`${t(loc, 'closeTab')} ${tab.name}`}
						title={`${t(loc, 'closeTab')} (${closeShortcutHint})`}
						onclick={(e) => handleCloseTab(tab, e)}
					>
						<X size={11} aria-hidden="true" />
					</button>
				</div>
			{/each}
		</div>
	</div>
{/if}
