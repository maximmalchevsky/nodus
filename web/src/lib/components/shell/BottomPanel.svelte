<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { activeClusterId, clustersLoading, clustersStore } from '../../stores/clusters';
	import {
		activeBottomDock,
		bottomDockBuckets,
		bottomDockUi,
		closeAllBottomTabs,
		closeBottomTab,
		selectBottomTab,
		setBottomHeight,
		toggleBottomCollapsed,
		toggleBottomExpanded,
		updateBottomPodTabOptions
	} from '../../stores/bottomDock';
	import { clearOtherClusterLogStreams } from '../../stores/logStreams';
	import PodLogsPanel from '../inspector/PodLogsPanel.svelte';
	import DeploymentLogsTab from '../inspector/DeploymentLogsTab.svelte';
	import EventsTab from '../inspector/EventsTab.svelte';
	import { localeStore, tr } from '../../i18n';
	import { Activity, ChevronDown, ChevronUp, Maximize2, Minimize2, Terminal, X } from '@lucide/svelte';

	let loc = $derived($localeStore);
	let clusterId = $derived($activeClusterId);
	let dock = $derived($activeBottomDock);
	let ui = $derived($bottomDockUi);
	let draggingResize = $state(false);

	let activeTab = $derived.by(() => {
		if (!dock.tabs.length) return null;
		return dock.tabs.find((t) => t.id === dock.activeTabId) || dock.tabs[0];
	});

	let previousClusterId: string | null = null;

	$effect(() => {
		const next = clusterId;
		if (next !== previousClusterId) {
			previousClusterId = next;
			untrack(() => {
				clearOtherClusterLogStreams(next || '');
			});
		}
	});

	$effect(() => {
		if ($clustersLoading || $clustersStore.length === 0) return;
		const validIds = new Set($clustersStore.map((c) => c.id));
		untrack(() => {
			bottomDockBuckets.update((all) => {
				let changed = false;
				const next: typeof all = {};
				for (const [id, bucket] of Object.entries(all)) {
					if (validIds.has(id)) {
						next[id] = bucket;
					} else {
						changed = true;
					}
				}
				return changed ? next : all;
			});
		});
	});

	onMount(() => {
		function clampOnResize() {
			if (typeof window === 'undefined' || ui.expanded || ui.collapsed) return;
			const maxAllowed = Math.max(160, Math.min(640, window.innerHeight - 140));
			if (ui.height > maxAllowed) {
				setBottomHeight(maxAllowed);
			}
		}
		clampOnResize();
		window.addEventListener('resize', clampOnResize);
		return () => window.removeEventListener('resize', clampOnResize);
	});

	function handleResizePointerDown(e: PointerEvent) {
		e.preventDefault();
		draggingResize = true;
		const startY = e.clientY;
		const startHeight = ui.height;
		const maxAvailable =
			typeof window !== 'undefined' ? Math.max(220, Math.min(640, window.innerHeight - 140)) : 640;

		function onMove(moveEvent: PointerEvent) {
			const delta = startY - moveEvent.clientY;
			const next = Math.max(160, Math.min(maxAvailable, Math.round(startHeight + delta)));
			setBottomHeight(next);
		}

		function onUp() {
			draggingResize = false;
			window.removeEventListener('pointermove', onMove);
			window.removeEventListener('pointerup', onUp);
			window.removeEventListener('pointercancel', onUp);
		}

		window.addEventListener('pointermove', onMove);
		window.addEventListener('pointerup', onUp);
		window.addEventListener('pointercancel', onUp);
	}

	function handleResizeKeydown(e: KeyboardEvent) {
		if (e.key === 'ArrowUp') {
			e.preventDefault();
			setBottomHeight(ui.height + 24);
		} else if (e.key === 'ArrowDown') {
			e.preventDefault();
			setBottomHeight(ui.height - 24);
		} else if (e.key === 'Home') {
			e.preventDefault();
			setBottomHeight(160);
		} else if (e.key === 'End') {
			e.preventDefault();
			setBottomHeight(640);
		}
	}
</script>

{#if clusterId && dock.tabs.length > 0 && activeTab}
	<aside
		class="bottom-dock"
		class:collapsed={ui.collapsed}
		class:expanded={!ui.collapsed && ui.expanded}
		style={!ui.collapsed && !ui.expanded ? `height: ${ui.height}px;` : undefined}
		aria-label={tr(loc, 'Нижняя панель логов и событий', 'Bottom logs and events panel')}
	>
		{#if !ui.collapsed}
			<button
				type="button"
				class="bottom-dock-resizer"
				class:dragging={draggingResize}
				aria-label={tr(loc, 'Изменить высоту нижней панели', 'Resize bottom panel')}
				title={tr(loc, 'Потяните или нажмите ↑/↓', 'Drag or press ↑/↓')}
				onpointerdown={handleResizePointerDown}
				onkeydown={handleResizeKeydown}
			></button>
		{/if}

		<div class="bottom-dock-header">
			<div class="bottom-dock-tabs" role="tablist" aria-label={tr(loc, 'Вкладки нижней панели', 'Bottom panel tabs')}>
				{#each dock.tabs as tab (tab.id)}
					{@const isActive = tab.id === activeTab.id}
					<div class="bottom-dock-tab" class:active={isActive}>
						<button
							type="button"
							class="bottom-dock-tab-trigger"
							role="tab"
							aria-selected={isActive}
							onclick={() => selectBottomTab(clusterId, tab.id)}
							title={tab.subtitle ? `${tab.subtitle}/${tab.title}` : tab.title}
						>
							{#if tab.kind === 'events'}
								<Activity size={12} aria-hidden="true" />
							{:else}
								<Terminal size={12} aria-hidden="true" />
							{/if}
							<span class="bottom-dock-tab-title">{tab.title}</span>
							{#if tab.kind === 'pod-logs' && tab.logMode === 'previous'}
								<span class="bottom-dock-tab-mode">prev</span>
							{/if}
						</button>
						<button
							type="button"
							class="bottom-dock-tab-close"
							aria-label={tr(loc, `Закрыть вкладку ${tab.title}`, `Close tab ${tab.title}`)}
							title={tr(loc, 'Закрыть вкладку', 'Close tab')}
							onclick={() => closeBottomTab(clusterId, tab.id)}
						>
							<X size={11} aria-hidden="true" />
						</button>
					</div>
				{/each}
			</div>

			<div class="bottom-dock-actions">
				<button
					type="button"
					class="tool-icon-btn"
					onclick={toggleBottomCollapsed}
					aria-expanded={!ui.collapsed}
					aria-label={ui.collapsed ? tr(loc, 'Развернуть нижнюю панель', 'Expand bottom panel') : tr(loc, 'Свернуть нижнюю панель', 'Collapse bottom panel')}
					title={ui.collapsed ? tr(loc, 'Развернуть', 'Expand') : tr(loc, 'Свернуть', 'Collapse')}
				>
					{#if ui.collapsed}
						<ChevronUp size={13} aria-hidden="true" />
					{:else}
						<ChevronDown size={13} aria-hidden="true" />
					{/if}
				</button>

				<button
					type="button"
					class="tool-icon-btn"
					aria-pressed={!ui.collapsed && ui.expanded}
					onclick={toggleBottomExpanded}
					aria-label={ui.expanded ? tr(loc, 'Обычная высота нижней панели', 'Restore bottom panel height') : tr(loc, 'Развернуть панель по высоте', 'Maximize bottom panel height')}
					title={ui.expanded ? tr(loc, 'Обычная высота', 'Normal height') : tr(loc, 'Увеличить высоту', 'Maximize height')}
				>
					{#if ui.expanded && !ui.collapsed}
						<Minimize2 size={13} aria-hidden="true" />
					{:else}
						<Maximize2 size={13} aria-hidden="true" />
					{/if}
				</button>

				<button
					type="button"
					class="tool-icon-btn"
					onclick={() => closeAllBottomTabs(clusterId)}
					aria-label={tr(loc, 'Закрыть нижнюю панель', 'Close bottom panel')}
					title={tr(loc, 'Закрыть нижнюю панель', 'Close bottom panel')}
				>
					<X size={13} aria-hidden="true" />
				</button>
			</div>
		</div>

		<div class="bottom-dock-body" style={ui.collapsed ? 'display: none;' : undefined}>
			{#key `${clusterId}:${activeTab.id}`}
				{#if activeTab.kind === 'pod-logs'}
					<PodLogsPanel
						clusterId={activeTab.clusterId}
						pod={activeTab.pod}
						currentContainer={activeTab.container}
						logMode={activeTab.logMode}
						onContainerChange={(container) =>
							updateBottomPodTabOptions(activeTab.clusterId, activeTab.id, { container })
						}
						onLogModeChange={(logMode) =>
							updateBottomPodTabOptions(activeTab.clusterId, activeTab.id, { logMode })
						}
					/>
				{:else if activeTab.kind === 'deployment-logs'}
					<DeploymentLogsTab
						clusterId={activeTab.clusterId}
						deployment={activeTab.deployment}
						persistKey={activeTab.id}
					/>
				{:else if activeTab.kind === 'events'}
					<EventsTab
						clusterId={activeTab.clusterId}
						kind={activeTab.resourceKind}
						resource={activeTab.resource}
					/>
				{/if}
			{/key}
		</div>
	</aside>
{/if}

<style>
	.bottom-dock-tab-trigger {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		height: 100%;
		color: inherit;
		font: inherit;
		cursor: pointer;
	}

	.bottom-dock-tab-mode {
		font-size: 10.5px;
		font-family: var(--font-mono);
		color: var(--text-dim);
	}
</style>
