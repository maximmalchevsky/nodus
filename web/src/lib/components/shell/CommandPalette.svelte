<script lang="ts">
	import { onMount, tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiClientError } from '../../api/client';
	import { portForwardEnabled } from '../../api/portForward';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { activeClusterId } from '../../stores/clusters';
	import { toggleSidebarCollapsed, sidebarCollapsed } from '../../stores/navigation';
	import {
		activeClusterResourceTabs,
		openPinnedResourceTab,
		togglePinResourceTab
	} from '../../stores/resourceTabs';
	import { openBottomDeploymentLogsTab, openBottomPodLogsTab } from '../../stores/bottomDock';
	import { localeStore, t } from '../../i18n';
	import {
		detectIsMac,
		formatShortcut,
		hasOpenModalOrMenu,
		isEditableFieldNavigationOrEditShortcut,
		isEditableTarget,
		isKeybindingCaptureActive,
		keybindingsStore,
		matchesShortcutEvent
	} from '../../stores/keybindings';
	import {
		commandPaletteStore,
		closeCommandPalette,
		openCommandPalette
	} from '../../stores/commandPalette';
	import {
		SEARCHABLE_RESOURCE_KINDS,
		buildResourceEntries,
		buildSectionEntries,
		matchPaletteEntries,
		type PaletteEntry
	} from '../../resources/commandPaletteItems';
	import { getSchema, isValidResourceKind } from '../../resources/schemaRegistry';
	import { iconForNav } from '../../resources/resourceIcons';
	import { RefreshCw, Search, ShieldAlert, X } from '@lucide/svelte';

	let isMac = $state(false);
	let hasPortForward = $state(false);
	let query = $state('');
	let activeIndex = $state(0);
	let dialogEl = $state<HTMLDivElement | null>(null);
	let inputEl = $state<HTMLInputElement | null>(null);
	let previousFocus: HTMLElement | null = null;

	let loadingResources = $state(false);
	let resourceEntries = $state<PaletteEntry[]>([]);
	let deniedKinds = $state<ResourceKind[]>([]);
	let truncatedKinds = $state<ResourceKind[]>([]);
	let failedKinds = $state<ResourceKind[]>([]);
	let cacheKeyLoaded = '';
	let cacheTime = 0;
	let indexGen = 0;
	let abortController: AbortController | null = null;

	let paletteState = $derived($commandPaletteStore);
	let clusterId = $derived($activeClusterId);
	let namespace = $derived(page.url.searchParams.get('ns') || '*');
	let loc = $derived($localeStore);
	let kb = $derived($keybindingsStore);

	async function loadClusterIndex(force = false) {
		if (!clusterId) {
			resourceEntries = [];
			deniedKinds = [];
			loadingResources = false;
			return;
		}
		const key = `${clusterId}:${namespace}`;
		if (!force && cacheKeyLoaded === key && Date.now() - cacheTime < 30_000 && resourceEntries.length > 0) {
			return;
		}
		const gen = ++indexGen;
		if (abortController) abortController.abort();
		abortController = new AbortController();
		const signal = abortController.signal;

		loadingResources = true;
		deniedKinds = [];
		truncatedKinds = [];
		failedKinds = [];
		const collected: PaletteEntry[] = [];
		const denied: ResourceKind[] = [];
		const truncated: ResourceKind[] = [];
		const failed: ResourceKind[] = [];
		const queue = [...SEARCHABLE_RESOURCE_KINDS];
		const cId = clusterId;

		async function worker() {
			while (queue.length > 0 && !signal.aborted) {
				const kind = queue.shift();
				if (!kind) break;
				const schema = getSchema(kind);
				const nsArg = schema.scope === 'Cluster' ? '_cluster' : namespace;
				try {
					const pageRes = await api.getResourcesPage(cId, kind, nsArg, '', signal);
					if (signal.aborted || gen !== indexGen) return;
					if (pageRes.continue) {
						truncated.push(kind);
					}
					const built = buildResourceEntries(
						cId,
						kind,
						pageRes.items,
						(targetKind, item) => {
							if (targetKind === 'pods') {
								openBottomPodLogsTab(cId, item);
							} else {
								openBottomDeploymentLogsTab(cId, item);
							}
						},
						loc
					);
					collected.push(...built);
				} catch (err) {
					if (signal.aborted || gen !== indexGen) return;
					if (err instanceof ApiClientError && err.status === 403) {
						denied.push(kind);
					} else if (!(err instanceof ApiClientError && err.status === 404)) {
						failed.push(kind);
					}
				}
			}
		}

		try {
			await Promise.all([worker(), worker(), worker(), worker()]);
			if (signal.aborted || gen !== indexGen) return;
			resourceEntries = collected;
			deniedKinds = denied;
			truncatedKinds = truncated;
			failedKinds = failed;
			cacheKeyLoaded = key;
			cacheTime = Date.now();
		} finally {
			if (!signal.aborted && gen === indexGen) {
				loadingResources = false;
			}
		}
	}

	let activeResourceTab = $derived.by(() => {
		const bucket = $activeClusterResourceTabs;
		if (!bucket.activeTabId) return null;
		return bucket.tabs.find((t) => t.id === bucket.activeTabId) || null;
	});

	let routeResourceTarget = $derived.by(() => {
		const res = page.params.resource;
		const name = page.params.name;
		if (!clusterId || !name || !res || !isValidResourceKind(res)) return null;
		return {
			resourceKind: res,
			namespace: page.params.namespace || '_cluster',
			name
		};
	});

	let quickActions = $derived.by<PaletteEntry[]>(() => {
		const toggleHint = formatShortcut(kb.toggleSidebar, isMac);
		const pinHint = formatShortcut(kb.pinResourceTab, isMac);
		const actions: PaletteEntry[] = [
			{
				id: 'cmd:toggle-sidebar',
				category: 'action',
				title: $sidebarCollapsed ? t(loc, 'cmdToggleSidebarTitleExpand') : t(loc, 'cmdToggleSidebarTitleCollapse'),
				subtitle: `${t(loc, 'cmdToggleSidebarSub')} (${toggleHint})`,
				keywords: 'sidebar collapse expand панель навигации иконки toggle',
				iconKey: 'overview',
				onExecute: () => toggleSidebarCollapsed()
			}
		];
		if (clusterId && (activeResourceTab || routeResourceTarget)) {
			const targetTab = activeResourceTab;
			const isPinned = Boolean(targetTab?.pinned);
			actions.push({
				id: 'cmd:toggle-pin-tab',
				category: 'action',
				title: isPinned ? t(loc, 'unpinTab') : t(loc, 'pinTab'),
				subtitle: targetTab
					? `${targetTab.resourceKind}: ${targetTab.name} (${pinHint})`
					: `${routeResourceTarget!.resourceKind}: ${routeResourceTarget!.name} (${pinHint})`,
				keywords: 'pin unpin tab закрепить открепить вкладку сравнить',
				iconKey: (targetTab?.resourceKind || routeResourceTarget!.resourceKind) as ResourceKind,
				onExecute: () => {
					if (targetTab) {
						togglePinResourceTab(clusterId, targetTab.id);
					} else if (routeResourceTarget) {
						openPinnedResourceTab(clusterId, routeResourceTarget);
					}
				}
			});
		}
		return actions;
	});

	let allEntries = $derived.by<PaletteEntry[]>(() => [
		...buildSectionEntries(clusterId, hasPortForward, loc),
		...resourceEntries,
		...quickActions
	]);

	let filteredEntries = $derived(matchPaletteEntries(allEntries, query, 40));

	$effect(() => {
		if (activeIndex >= filteredEntries.length) {
			activeIndex = Math.max(0, filteredEntries.length - 1);
		}
	});

	$effect(() => {
		if (!paletteState.open) {
			if (abortController) {
				abortController.abort();
				abortController = null;
			}
			return;
		}
		untrack(() => {
			previousFocus =
				typeof document !== 'undefined' ? (document.activeElement as HTMLElement | null) : null;
			query = paletteState.initialQuery || '';
			activeIndex = 0;
			void tick().then(() => {
				inputEl?.focus({ preventScroll: true });
				inputEl?.select();
			});
			if (clusterId) {
				void loadClusterIndex(false);
			} else {
				resourceEntries = [];
				deniedKinds = [];
			}
		});
	});

	$effect(() => {
		if (!paletteState.open) return;
		const targetOpt = filteredEntries[activeIndex];
		if (!targetOpt) return;
		void tick().then(() => {
			if (!paletteState.open) return;
			const el = document.getElementById(`cmd-opt-${targetOpt.id}`);
			el?.scrollIntoView?.({ block: 'nearest' });
		});
	});

	let lastScopeKey = '';

	$effect(() => {
		const nextScope = `${clusterId || ''}:${namespace}`;
		if (nextScope === lastScopeKey) return;
		lastScopeKey = nextScope;
		untrack(() => {
			indexGen++;
			abortController?.abort();
			abortController = null;
			loadingResources = false;
			resourceEntries = [];
			deniedKinds = [];
			truncatedKinds = [];
			failedKinds = [];
			cacheKeyLoaded = '';
			cacheTime = 0;
			if (paletteState.open && clusterId) {
				void loadClusterIndex(true);
			}
		});
	});

	function closeAndRestore() {
		closeCommandPalette();
		void tick().then(() => {
			if (previousFocus && previousFocus.isConnected) {
				previousFocus.focus({ preventScroll: true });
			}
			previousFocus = null;
		});
	}

	function executeEntry(entry: PaletteEntry) {
		if (entry.onExecute) {
			entry.onExecute();
			closeAndRestore();
			return;
		}
		if (entry.href) {
			const currentNs = page.url.searchParams.get('ns');
			const target = new URL(entry.href, 'http://localhost');
			if (
				currentNs &&
				currentNs !== '*' &&
				target.pathname.startsWith('/c/') &&
				!target.searchParams.has('ns')
			) {
				target.searchParams.set('ns', currentNs);
			}
			closeCommandPalette();
			previousFocus = null;
			void goto(target.pathname + target.search);
		}
	}

	function handleDialogKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			e.preventDefault();
			e.stopPropagation();
			closeAndRestore();
			return;
		}
		if (e.key === 'Tab' && dialogEl) {
			const focusables = Array.from(
				dialogEl.querySelectorAll<HTMLElement>(
					'input:not([disabled]), button:not([disabled]), [tabindex]:not([tabindex="-1"])'
				)
			);
			if (focusables.length > 0) {
				const first = focusables[0];
				const last = focusables[focusables.length - 1];
				const cur = document.activeElement as HTMLElement | null;
				if (e.shiftKey && (cur === first || !dialogEl.contains(cur))) {
					e.preventDefault();
					last.focus();
				} else if (!e.shiftKey && (cur === last || !dialogEl.contains(cur))) {
					e.preventDefault();
					first.focus();
				}
			}
			return;
		}
		if (document.activeElement !== inputEl) {
			return;
		}
		if (!filteredEntries.length) return;
		if (e.key === 'ArrowDown') {
			e.preventDefault();
			activeIndex = (activeIndex + 1) % filteredEntries.length;
		} else if (e.key === 'ArrowUp') {
			e.preventDefault();
			activeIndex = (activeIndex - 1 + filteredEntries.length) % filteredEntries.length;
		} else if (e.key === 'Home') {
			e.preventDefault();
			activeIndex = 0;
		} else if (e.key === 'End') {
			e.preventDefault();
			activeIndex = filteredEntries.length - 1;
		} else if (e.key === 'Enter') {
			e.preventDefault();
			const picked = filteredEntries[activeIndex];
			if (picked) executeEntry(picked);
		}
	}

	onMount(() => {
		isMac = detectIsMac();

		const pfCtrl = new AbortController();
		void portForwardEnabled(pfCtrl.signal)
			.then((val) => {
				if (!pfCtrl.signal.aborted) hasPortForward = val;
			})
			.catch(() => {});

		function onGlobalKeydown(e: KeyboardEvent) {
			if (e.defaultPrevented || isKeybindingCaptureActive()) return;
			if (!matchesShortcutEvent(e, kb.commandPalette, isMac)) return;
			if (
				!paletteState.open &&
				isEditableTarget(e.target) &&
				isEditableFieldNavigationOrEditShortcut(kb.commandPalette)
			) {
				return;
			}

			if (!paletteState.open && hasOpenModalOrMenu('.cmd-palette-dialog')) {
				return;
			}
			e.preventDefault();
			if (paletteState.open) {
				closeAndRestore();
			} else {
				openCommandPalette('');
			}
		}

		window.addEventListener('keydown', onGlobalKeydown);
		return () => {
			pfCtrl.abort();
			abortController?.abort();
			window.removeEventListener('keydown', onGlobalKeydown);
		};
	});

	function categoryLabel(cat: PaletteEntry['category']): string {
		if (cat === 'section') return t(loc, 'cmdCatSection');
		if (cat === 'resource') return t(loc, 'cmdCatResource');
		return t(loc, 'cmdCatAction');
	}
</script>

{#if paletteState.open}
	<div
		class="cmd-palette-backdrop"
		role="presentation"
		onpointerdown={(e) => {
			if (e.target === e.currentTarget) closeAndRestore();
		}}
	>
		<div
			bind:this={dialogEl}
			class="cmd-palette-dialog"
			role="dialog"
			aria-modal="true"
			aria-label={t(loc, 'cmdPaletteAria')}
			tabindex="-1"
			onkeydown={handleDialogKeydown}
		>
			<div class="cmd-palette-input-row">
				<Search size={15} style="color: var(--text-muted); flex-shrink: 0;" aria-hidden="true" />
				<input
					bind:this={inputEl}
					type="search"
					class="cmd-palette-input"
					placeholder={t(loc, 'cmdPalettePlaceholder')}
					aria-label={t(loc, 'cmdPaletteSearchAria')}
					aria-activedescendant={filteredEntries[activeIndex] ? `cmd-opt-${filteredEntries[activeIndex].id}` : undefined}
					bind:value={query}
					oninput={() => (activeIndex = 0)}
				/>
				{#if clusterId}
					<button
						type="button"
						class="tool-icon-btn"
						aria-label={t(loc, 'cmdPaletteRefreshIndex')}
						title={t(loc, 'cmdPaletteRefreshIndex')}
						disabled={loadingResources}
						onclick={() => void loadClusterIndex(true)}
					>
						<RefreshCw size={13} class={loadingResources ? 'spinning' : ''} aria-hidden="true" />
					</button>
				{/if}
				<button
					type="button"
					class="tool-icon-btn"
					aria-label={t(loc, 'cmdPaletteClose')}
					onclick={closeAndRestore}
				>
					<X size={14} aria-hidden="true" />
				</button>
			</div>

			{#if deniedKinds.length > 0 || truncatedKinds.length > 0 || failedKinds.length > 0}
				<div class="cmd-palette-notice" role="status">
					<ShieldAlert size={13} aria-hidden="true" />
					<span>
						{#if deniedKinds.length > 0}
							{loc === 'en' ? 'Access denied (403) for:' : 'Нет прав (403) для поиска:'} {deniedKinds.map((k) => getSchema(k).displayName).join(', ')}.
						{/if}
						{#if truncatedKinds.length > 0}
							{loc === 'en' ? 'Partial index (1st page):' : 'Индекс неполный (1-я страница):'} {truncatedKinds.map((k) => getSchema(k).displayName).join(', ')}.
						{/if}
						{#if failedKinds.length > 0}
							{loc === 'en' ? 'Load errors:' : 'Ошибки загрузки:'} {failedKinds.map((k) => getSchema(k).displayName).join(', ')}.
						{/if}
					</span>
				</div>
			{/if}

			<div class="cmd-palette-results" role="listbox" aria-label={loc === 'en' ? 'Search results' : 'Результаты поиска'}>
				{#if filteredEntries.length === 0}
					<div class="cmd-palette-empty">
						{#if loadingResources}
							{loc === 'en' ? 'Loading cluster resources…' : 'Загрузка доступных ресурсов кластера…'}
						{:else}
							{t(loc, 'cmdPaletteEmpty')}
						{/if}
					</div>
				{:else}
					{#each filteredEntries as entry, i (entry.id)}
						{@const Icon = iconForNav(entry.iconKey, entry.resourceKind)}
						<button
							type="button"
							id={`cmd-opt-${entry.id}`}
							role="option"
							aria-selected={i === activeIndex}
							class="cmd-palette-option"
							class:active={i === activeIndex}
							onmouseenter={() => (activeIndex = i)}
							onclick={() => executeEntry(entry)}
						>
							<span class="cmd-palette-opt-left">
								<Icon size={14} class="nav-icon" aria-hidden="true" />
								<span class="cmd-palette-opt-text">
									<span class="cmd-palette-opt-title">{entry.title}</span>
									<span class="cmd-palette-opt-sub">{entry.subtitle}</span>
								</span>
							</span>
							<span class="cmd-palette-opt-kind">{categoryLabel(entry.category)}</span>
						</button>
					{/each}
				{/if}
			</div>

			<div class="cmd-palette-footer">
				<span>{t(loc, 'cmdPaletteHintNav')}</span>
				<span>{loc === 'en' ? 'Search never preloads Secret data' : 'Поиск не загружает содержимое Secrets'}</span>
			</div>
		</div>
	</div>
{/if}
