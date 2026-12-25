<script lang="ts">
	import { onMount, tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiClientError } from '../../api/client';
	import { portForwardEnabled } from '../../api/portForward';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { activeCluster, activeClusterId, clustersStore } from '../../stores/clusters';
	import { lokiEnabled } from '../../stores/features';
	import { buildSavedViewHref, bumpSavedViewApplySeq, savedViewsStore } from '../../stores/savedViews';
	import { saveSessionTableView } from '../../stores/navHistory';
	import { clusterNavStore, toggleSidebarCollapsed, sidebarCollapsed } from '../../stores/navigation';
	import {
		activeClusterResourceTabs,
		openPinnedResourceTab,
		togglePinResourceTab
	} from '../../stores/resourceTabs';
	import {
		openBottomDeploymentLogsTab,
		openBottomEventsTab,
		openBottomPodLogsTab
	} from '../../stores/bottomDock';
	import { localeStore, t, tr } from '../../i18n';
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
		buildClusterEntries,
		buildCurrentPodActionEntries,
		buildRecentEntries,
		buildResourceEntries,
		buildSectionEntries,
		dedupePaletteEntries,
		matchPaletteEntries,
		resolvePaletteHref,
		type CurrentPodTarget,
		type PaletteEntry
	} from '../../resources/commandPaletteItems';
	import { getSchema, isValidResourceKind } from '../../resources/schemaRegistry';
	import { iconForNav } from '../../resources/resourceIcons';
	import {
		Bell,
		FileCode,
		PanelLeftClose,
		PanelLeftOpen,
		Pin,
		RefreshCw,
		Search,
		Server,
		Settings,
		ShieldAlert,
		Terminal,
		X
	} from '@lucide/svelte';

	const PAGE_JUMP_SIZE = 8;
	const PALETTE_RESULT_LIMIT = 50;

	let isMac = $state(false);
	let hasPortForward = $state(false);
	let query = $state('');
	let activeIndex = $state(0);
	let dialogEl = $state<HTMLDivElement | null>(null);
	let inputEl = $state<HTMLInputElement | null>(null);
	let previousFocus: HTMLElement | null = null;

	let loadingResources = $state(false);
	let resourceEntries = $state<PaletteEntry[]>([]);
	let loadedRawPods = $state<RawResource[]>([]);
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
	let showGroupHeaders = $derived(!query.trim());

	let activeClusterLabel = $derived(
		$activeCluster
			? $activeCluster.displayName || $activeCluster.context || $activeCluster.id
			: clusterId || ''
	);
	let activeScopeLabel = $derived.by(() => {
		if (!clusterId) return '';
		return namespace === '*'
			? `${activeClusterLabel} · ${tr(loc, 'все ns', 'all ns')}`
			: `${activeClusterLabel} · ${namespace}`;
	});

	async function loadClusterIndex(force = false) {
		if (!clusterId) {
			resourceEntries = [];
			loadedRawPods = [];
			deniedKinds = [];
			truncatedKinds = [];
			failedKinds = [];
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
		const collectedPods: RawResource[] = [];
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
					if (kind === 'pods') {
						collectedPods.push(...pageRes.items);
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
			loadedRawPods = collectedPods;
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
		const tab = bucket.tabs.find((t) => t.id === bucket.activeTabId) || null;
		if (!tab || !clusterId || tab.clusterId !== clusterId) return null;
		return tab;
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

	let currentPodTarget = $derived.by<CurrentPodTarget | null>(() => {
		if (!clusterId) return null;
		if (
			activeResourceTab &&
			activeResourceTab.resourceKind === 'pods' &&
			activeResourceTab.namespace &&
			activeResourceTab.namespace !== '_cluster'
		) {
			return {
				resourceKind: 'pods',
				namespace: activeResourceTab.namespace,
				name: activeResourceTab.name,
				activeTab: activeResourceTab.tab
			};
		}
		if (
			routeResourceTarget &&
			routeResourceTarget.resourceKind === 'pods' &&
			routeResourceTarget.namespace &&
			routeResourceTarget.namespace !== '_cluster'
		) {
			return {
				resourceKind: 'pods',
				namespace: routeResourceTarget.namespace,
				name: routeResourceTarget.name,
				activeTab: page.url.searchParams.get('tab') || 'overview'
			};
		}
		return null;
	});

	let matchedRawCurrentPod = $derived.by<RawResource | null>(() => {
		const target = currentPodTarget;
		if (!target) return null;
		return (
			loadedRawPods.find(
				(item) =>
					item.metadata?.name === target.name &&
					item.metadata?.namespace === target.namespace
			) || null
		);
	});

	let currentPodActions = $derived.by<PaletteEntry[]>(() => {
		if (!clusterId || !currentPodTarget) return [];
		const cId = clusterId;
		return buildCurrentPodActionEntries(
			cId,
			currentPodTarget,
			{
				currentNamespace: namespace,
				rawPod: matchedRawCurrentPod,
				onOpenBottomLogs: (pod) => openBottomPodLogsTab(cId, pod),
				onOpenBottomEvents: (pod) => openBottomEventsTab(cId, 'pods', pod)
			},
			loc
		);
	});

	let quickActions = $derived.by<PaletteEntry[]>(() => {
		const toggleHint = formatShortcut(kb.toggleSidebar, isMac);
		const pinHint = formatShortcut(kb.pinResourceTab, isMac);
		const actions: PaletteEntry[] = [...currentPodActions];

		if (clusterId && (activeResourceTab || routeResourceTarget)) {
			const cId = clusterId;
			const targetTab = activeResourceTab;
			const targetRoute = routeResourceTarget;
			const isPinned = Boolean(targetTab?.pinned);
			actions.push({
				id: 'cmd:toggle-pin-tab',
				category: 'action',
				title: isPinned ? t(loc, 'unpinTab') : t(loc, 'pinTab'),
				subtitle: targetTab
					? `${targetTab.resourceKind}: ${targetTab.name}`
					: `${targetRoute!.resourceKind}: ${targetRoute!.name}`,
				keywords: 'pin unpin tab закрепить открепить вкладку сравнить',
				iconKey: 'action-pin',
				resourceKind: (targetTab?.resourceKind || targetRoute!.resourceKind) as ResourceKind,
				shortcut: pinHint,
				dedupeKey: 'cmd:toggle-pin-tab',
				onExecute: () => {
					if (targetTab) {
						togglePinResourceTab(cId, targetTab.id);
					} else if (targetRoute) {
						openPinnedResourceTab(cId, targetRoute);
					}
				}
			});
		}

		actions.push({
			id: 'cmd:toggle-sidebar',
			category: 'action',
			title: $sidebarCollapsed ? t(loc, 'cmdToggleSidebarTitleExpand') : t(loc, 'cmdToggleSidebarTitleCollapse'),
			subtitle: t(loc, 'cmdToggleSidebarSub'),
			keywords: 'sidebar collapse expand панель навигации иконки toggle',
			iconKey: $sidebarCollapsed ? 'sidebar-expand' : 'sidebar-collapse',
			shortcut: toggleHint,
			dedupeKey: 'cmd:toggle-sidebar',
			onExecute: () => toggleSidebarCollapsed()
		});

		return actions;
	});

	let recentEntries = $derived.by<PaletteEntry[]>(() => {
		if (!clusterId) return [];
		const items = $clusterNavStore[clusterId]?.recent ?? [];
		return buildRecentEntries(clusterId, items, loc);
	});

	let clusterEntries = $derived.by<PaletteEntry[]>(() =>
		buildClusterEntries($clustersStore, clusterId, loc)
	);

	let savedViewEntries = $derived.by<PaletteEntry[]>(() =>
		$savedViewsStore.map((v) => ({
			id: `saved-view:${v.id}`,
			category: 'section',
			title: v.name,
			subtitle: `${v.resource}${v.namespace && v.namespace !== '*' && v.namespace !== '_cluster' ? ` · ${v.namespace}` : ''}${v.searchQuery ? ` · "${v.searchQuery}"` : ''}`,
			href: buildSavedViewHref(v),
			keywords: `saved view вид ${v.name} ${v.resource} ${v.namespace} ${v.searchQuery}`,
			iconKey: 'saved-view',
			preserveNamespace: false,
			dedupeKey: `saved-view:${v.id}`,
			onExecute: () => {
				const targetScope = JSON.stringify([v.clusterId, v.resource, v.namespace]);
				const seq = bumpSavedViewApplySeq();
				saveSessionTableView(targetScope, {
					searchQuery: v.searchQuery,
					sortColumn: v.sortColumn,
					sortDirection: v.sortDirection,
					hiddenColumns: {},
					statusFilter: v.statusFilter,
					scrollTop: 0,
					scrollLeft: 0,
					focusedRow: '',
					capturedSeq: Date.now() + seq
				});
				void goto(buildSavedViewHref(v));
			}
		}))
	);

	let allEntries = $derived.by<PaletteEntry[]>(() =>
		dedupePaletteEntries([
			...quickActions,
			...recentEntries,
			...savedViewEntries,
			...clusterEntries,
			...buildSectionEntries(clusterId, hasPortForward, loc, $lokiEnabled),
			...resourceEntries
		])
	);

	let filteredEntries = $derived(matchPaletteEntries(allEntries, query, PALETTE_RESULT_LIMIT));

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
				loadedRawPods = [];
				deniedKinds = [];
				truncatedKinds = [];
				failedKinds = [];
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
			loadedRawPods = [];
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

	function clearQuery() {
		query = '';
		activeIndex = 0;
		inputEl?.focus({ preventScroll: true });
	}

	function executeEntry(entry: PaletteEntry) {
		if (entry.onExecute) {
			entry.onExecute();
			closeAndRestore();
			return;
		}
		if (entry.href) {
			const resolved = resolvePaletteHref(entry, clusterId, page.url.searchParams.get('ns'));
			closeCommandPalette();
			previousFocus = null;
			if (resolved) {
				void goto(resolved);
			}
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
			// Keep the results navigable with arrows, without a Tab stop per row.
			const controls = dialogEl.querySelectorAll<HTMLElement>('.cmd-palette-input-row input, .cmd-palette-input-row button:not(:disabled)');
			const first = controls[0];
			const last = controls[controls.length - 1];
			const options = dialogEl.querySelectorAll<HTMLElement>('.cmd-palette-option');
			const cur = document.activeElement;
			if (e.shiftKey && (cur === first || !dialogEl.contains(cur))) {
				e.preventDefault();
				(options[options.length - 1] ?? last)?.focus();
			} else if (!e.shiftKey && (cur === last || cur?.matches('.cmd-palette-option') || !dialogEl.contains(cur))) {
				e.preventDefault();
				first?.focus();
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
		} else if (e.key === 'PageDown') {
			e.preventDefault();
			activeIndex = Math.min(filteredEntries.length - 1, activeIndex + PAGE_JUMP_SIZE);
		} else if (e.key === 'PageUp') {
			e.preventDefault();
			activeIndex = Math.max(0, activeIndex - PAGE_JUMP_SIZE);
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
		if (cat === 'recent') return tr(loc, 'Недавние', 'Recent');
		if (cat === 'cluster') return tr(loc, 'Кластер', 'Cluster');
		if (cat === 'section') return t(loc, 'cmdCatSection');
		if (cat === 'resource') return t(loc, 'cmdCatResource');
		return t(loc, 'cmdCatAction');
	}

	function groupHeaderLabel(cat: PaletteEntry['category']): string {
		if (cat === 'action') return tr(loc, 'Действия', 'Actions');
		if (cat === 'recent') return tr(loc, 'Недавние', 'Recent');
		if (cat === 'cluster') return tr(loc, 'Кластеры', 'Clusters');
		if (cat === 'section') return tr(loc, 'Разделы', 'Sections');
		return tr(loc, 'Объекты', 'Resources');
	}

	function iconForEntry(entry: PaletteEntry): any {
		switch (entry.iconKey) {
			case 'clusters':
				return Server;
			case 'settings':
				return Settings;
			case 'action-logs':
				return Terminal;
			case 'action-events':
				return Bell;
			case 'action-yaml':
				return FileCode;
			case 'action-pin':
				return Pin;
			case 'sidebar-expand':
				return PanelLeftOpen;
			case 'sidebar-collapse':
				return PanelLeftClose;
			default:
				return iconForNav(entry.iconKey, entry.resourceKind);
		}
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
					role="combobox"
					aria-expanded="true"
					aria-autocomplete="list"
					aria-controls="cmd-palette-results-list"
					class="cmd-palette-input"
					placeholder={t(loc, 'cmdPalettePlaceholder')}
					aria-label={t(loc, 'cmdPaletteSearchAria')}
					aria-activedescendant={filteredEntries[activeIndex] ? `cmd-opt-${filteredEntries[activeIndex].id}` : undefined}
					bind:value={query}
					oninput={() => (activeIndex = 0)}
				/>
				{#if activeScopeLabel}
					<span class="cmd-palette-scope-pill" title={activeScopeLabel}>
						{activeScopeLabel}
					</span>
				{/if}
				{#if query}
					<button
						type="button"
						class="cmd-palette-clear-btn"
						aria-label={t(loc, 'clearSearch')}
						onclick={clearQuery}
					>
						{t(loc, 'clear')}
					</button>
				{/if}
				{#if clusterId}
					<button
						type="button"
						class="tool-icon-btn cmd-palette-icon-btn"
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
					class="tool-icon-btn cmd-palette-icon-btn"
					aria-label={t(loc, 'cmdPaletteClose')}
					onclick={closeAndRestore}
				>
					<X size={14} aria-hidden="true" />
				</button>
			</div>

			{#if deniedKinds.length > 0 || truncatedKinds.length > 0 || failedKinds.length > 0}
				<div class="cmd-palette-notice" role="status">
					<ShieldAlert size={13} style="flex-shrink: 0;" aria-hidden="true" />
					<span>
						{#if deniedKinds.length > 0}
							{tr(loc, 'Нет прав (403) для поиска:', 'Access denied (403) for:')} {deniedKinds.map((k) => getSchema(k).displayName).join(', ')}.
						{/if}
						{#if truncatedKinds.length > 0}
							{tr(loc, 'Индекс неполный (1-я страница):', 'Partial index (1st page):')} {truncatedKinds.map((k) => getSchema(k).displayName).join(', ')}.
						{/if}
						{#if failedKinds.length > 0}
							{tr(loc, 'Ошибки загрузки:', 'Load errors:')} {failedKinds.map((k) => getSchema(k).displayName).join(', ')}.
						{/if}
					</span>
				</div>
			{/if}

			<div
				id="cmd-palette-results-list"
				class="cmd-palette-results"
				role="listbox"
				aria-label={tr(loc, 'Результаты поиска', 'Search results')}
				aria-busy={loadingResources}
			>
				{#if filteredEntries.length === 0}
					<div class="cmd-palette-empty">
						{#if loadingResources}
							{tr(loc, 'Загрузка доступных ресурсов кластера…', 'Loading cluster resources…')}
						{:else}
							{t(loc, 'cmdPaletteEmpty')}
						{/if}
					</div>
				{:else}
					{#each filteredEntries as entry, i (entry.id)}
						{@const Icon = iconForEntry(entry)}
						{@const startsGroup = showGroupHeaders && (i === 0 || filteredEntries[i - 1].category !== entry.category)}
						{#if startsGroup}
							<div
								class="cmd-palette-group-label"
								class:with-sep={i > 0}
								role="presentation"
								aria-hidden="true"
							>
								{groupHeaderLabel(entry.category)}
							</div>
						{/if}
						<button
							type="button"
							id={`cmd-opt-${entry.id}`}
							role="option"
							tabindex="-1"
							aria-selected={i === activeIndex}
							aria-posinset={i + 1}
							aria-setsize={filteredEntries.length}
							class="cmd-palette-option"
							class:active={i === activeIndex}
							onmouseenter={() => (activeIndex = i)}
							onclick={() => executeEntry(entry)}
						>
							<span class="cmd-palette-opt-left">
								{#if entry.statusTone}
									<span
										class="cmd-cluster-dot"
										class:running={entry.statusTone === 'running'}
										class:warn={entry.statusTone === 'warn'}
										class:error={entry.statusTone === 'error'}
										aria-hidden="true"
									></span>
								{/if}
								<Icon size={14} class="nav-icon" aria-hidden="true" />
								<span class="cmd-palette-opt-text">
									<span class="cmd-palette-opt-title-row">
										<span class="cmd-palette-opt-title">{entry.title}</span>
										{#if entry.badge}
											<span class="cmd-palette-opt-badge">{entry.badge}</span>
										{/if}
									</span>
									<span class="cmd-palette-opt-sub">{entry.subtitle}</span>
								</span>
							</span>
							<span class="cmd-palette-opt-meta">
								{#if entry.shortcut}
									<kbd class="cmd-palette-opt-kbd">{entry.shortcut}</kbd>
								{/if}
								{#if !showGroupHeaders}
									<span class="cmd-palette-opt-kind">{categoryLabel(entry.category)}</span>
								{/if}
							</span>
						</button>
					{/each}
				{/if}
			</div>

			<div class="cmd-palette-footer">
				<span class="cmd-palette-footer-hints">{t(loc, 'cmdPaletteHintNav')}</span>
				<span class="cmd-palette-footer-status">
					{#if loadingResources}
						{tr(loc, 'Индексация ресурсов…', 'Indexing resources…')}
					{:else}
						{tr(loc, 'Поиск не загружает содержимое Secrets', 'Search never preloads Secret data')}
					{/if}
				</span>
			</div>
		</div>
	</div>
{/if}

<style>
	.cmd-palette-dialog {
		width: min(660px, 100%);
		max-height: min(76vh, 560px);
		background: var(--bg-card);
		border: 1px solid var(--border-hover);
		border-radius: var(--radius-md);
		box-shadow: var(--shadow-popover);
	}

	.cmd-palette-input-row {
		padding: 9px 12px;
		gap: 8px;
		border-bottom: 1px solid var(--border);
		background: var(--bg-card);
	}

	.cmd-palette-input {
		font-size: 13px;
		color: var(--text-bright);
	}

	.cmd-palette-scope-pill {
		max-width: 170px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-family: var(--font-mono);
		font-size: 10.5px;
		line-height: 1.2;
		padding: 3px 6px;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
		color: var(--text-muted);
		flex-shrink: 0;
	}

	.cmd-palette-clear-btn {
		height: 24px;
		padding: 0 7px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 11px;
		line-height: 1;
		cursor: pointer;
		flex-shrink: 0;
	}

	.cmd-palette-clear-btn:hover {
		background: var(--bg-hover);
		border-color: var(--border-hover);
		color: var(--text-bright);
	}

	.cmd-palette-icon-btn {
		width: 26px;
		height: 26px;
	}

	.cmd-palette-notice {
		padding: 6px 12px;
		border-bottom: 1px solid var(--border);
		background: var(--badge-warning-bg);
		color: var(--status-warn);
		font-size: 11.5px;
		line-height: 1.35;
	}

	.cmd-palette-results {
		padding: 4px 6px 6px;
		gap: 1px;
	}

	.cmd-palette-group-label {
		padding: 6px 10px 4px;
		font-size: 10.5px;
		font-weight: 600;
		letter-spacing: 0.03em;
		text-transform: uppercase;
		color: var(--text-dim);
		user-select: none;
	}

	.cmd-palette-group-label.with-sep {
		margin-top: 4px;
		padding-top: 8px;
		border-top: 1px solid var(--border-subtle);
	}

	.cmd-palette-option {
		position: relative;
		padding: 6px 10px;
		border-radius: var(--radius-sm);
		gap: 10px;
	}

	.cmd-palette-option.active {
		background: var(--bg-selected);
		color: var(--text-bright);
	}

	.cmd-palette-option.active::before {
		content: '';
		position: absolute;
		left: 0;
		top: 6px;
		bottom: 6px;
		width: 2px;
		border-radius: 1px;
		background: var(--accent);
	}

	.cmd-palette-opt-left {
		gap: 9px;
		flex: 1;
	}

	.cmd-palette-opt-title-row {
		display: flex;
		align-items: center;
		gap: 6px;
		min-width: 0;
	}

	.cmd-palette-opt-title {
		font-size: 12.5px;
		line-height: 1.3;
	}

	.cmd-palette-opt-badge {
		padding: 1px 5px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 10px;
		font-weight: 500;
		line-height: 1.2;
		flex-shrink: 0;
	}

	.cmd-palette-opt-sub {
		font-size: 11px;
		line-height: 1.3;
		color: var(--text-dim);
	}

	.cmd-palette-opt-meta {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.cmd-palette-opt-kbd {
		padding: 1px 5px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-family: var(--font-mono);
		font-size: 10px;
		line-height: 1.25;
		white-space: nowrap;
	}

	.cmd-palette-opt-kind {
		font-size: 10.5px;
		color: var(--text-dim);
		white-space: nowrap;
	}

	.cmd-cluster-dot {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		flex-shrink: 0;
		background: var(--status-muted);
	}

	.cmd-cluster-dot.running {
		background: var(--status-running);
	}

	.cmd-cluster-dot.warn {
		background: var(--status-warn);
	}

	.cmd-cluster-dot.error {
		background: var(--status-error);
	}

	.cmd-palette-footer {
		padding: 6px 12px;
		border-top: 1px solid var(--border);
		background: var(--bg-subtle);
		font-size: 11px;
		color: var(--text-dim);
	}

	.cmd-palette-footer-status {
		text-align: right;
		font-variant-numeric: tabular-nums;
	}

	@media (max-width: 640px) {
		.cmd-palette-backdrop {
			padding: 12px 10px 16px;
		}

		.cmd-palette-dialog {
			max-height: min(84vh, 560px);
		}

		.cmd-palette-scope-pill,
		.cmd-palette-opt-kbd {
			display: none;
		}

		.cmd-palette-option {
			min-height: 40px;
			padding: 7px 10px;
		}

		.cmd-palette-icon-btn {
			width: 32px;
			height: 32px;
			min-height: 32px;
		}

		.cmd-palette-clear-btn {
			min-height: 28px;
		}

		.cmd-palette-footer {
			flex-wrap: wrap;
			gap: 4px 10px;
		}

		.cmd-palette-footer-hints {
			display: none;
		}

		.cmd-palette-footer-status {
			text-align: left;
		}
	}
</style>
