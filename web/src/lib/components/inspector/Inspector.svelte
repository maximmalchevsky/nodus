<script lang="ts">
	import { tick, type Snippet } from 'svelte';
	import type { RawResource, ResourceKind } from '../../api/types';
	import OverviewTab from './OverviewTab.svelte';
	import PortForwardTarget from '../resources/PortForwardTarget.svelte';
	import EventsTab from './EventsTab.svelte';
	import YamlTab from './YamlTab.svelte';
	import PodLogsPanel from './PodLogsPanel.svelte';
	import DeploymentLogsTab from './DeploymentLogsTab.svelte';
	import DeploymentRolloutTab from './DeploymentRolloutTab.svelte';
	import { localeStore, t } from '../../i18n';
	import { formatAge } from '../../resources/schemaRegistry';
	import { ArrowLeft, Maximize2, Minimize2, PanelBottomOpen, Pin, PinOff, Star, X } from '@lucide/svelte';

	type InspectorTab = 'overview' | 'events' | 'yaml' | 'rollout' | 'logs';

	interface Props {
		clusterId: string;
		kind: ResourceKind;
		resource: RawResource;
		activeTab?: InspectorTab;
		currentContainer?: string;
		logMode?: 'current' | 'previous';
		isSidePane?: boolean;
		isFullscreen?: boolean;
		isFavorite?: boolean;
		isTabPinned?: boolean;
		onTabChange?: (tab: InspectorTab) => void;
		onContainerChange?: (container: string) => void;
		onLogModeChange?: (mode: 'current' | 'previous') => void;
		onOpenLogs?: (container: string, mode?: 'current' | 'previous') => void;
		onToggleFullscreen?: () => void;
		onToggleFavorite?: () => void;
		onToggleTabPin?: () => void;
		onOpenBottomLogs?: () => void;
		onOpenBottomEvents?: () => void;
		onClose?: () => void;
		onRefreshNeeded?: () => void;
		actions?: Snippet;
	}

	let {
		clusterId,
		kind,
		resource,
		activeTab = 'overview',
		currentContainer,
		logMode,
		isSidePane = false,
		isFullscreen = false,
		isFavorite = false,
		isTabPinned = false,
		onTabChange,
		onContainerChange,
		onLogModeChange,
		onOpenLogs,
		onToggleFullscreen,
		onToggleFavorite,
		onToggleTabPin,
		onOpenBottomLogs,
		onOpenBottomEvents,
		onClose,
		onRefreshNeeded,
		actions
	}: Props = $props();

	let tabList = $derived<InspectorTab[]>(
		kind === 'pods'
			? ['overview', 'events', 'yaml', 'logs']
			: kind === 'deployments'
				? ['overview', 'events', 'yaml', 'rollout', 'logs']
				: ['overview', 'events', 'yaml']
	);
	let loc = $derived($localeStore);

	let effectiveTab = $derived<InspectorTab>(
		tabList.includes(activeTab) ? activeTab : 'overview'
	);

	let pendingFocusTab: 'events' | 'logs' | 'rollout' | null = null;
	let lastIdentity = '';
	let lastActiveTab: InspectorTab | null = null;

	function currentIdentity(): string {
		return `${clusterId}:${kind}:${resource.metadata.namespace || ''}:${resource.metadata.name}:${resource.metadata.uid || ''}`;
	}

	$effect(() => {
		const identity = currentIdentity();
		const tab = activeTab;

		if (identity !== lastIdentity) {
			lastIdentity = identity;
			lastActiveTab = tab;
			pendingFocusTab = null;
			return;
		}

		if (tab !== lastActiveTab) {
			lastActiveTab = tab;
			const targetTab = pendingFocusTab;
			pendingFocusTab = null;
			if (targetTab && tab === targetTab) {
				void tick().then(() => {
					if (activeTab === targetTab && currentIdentity() === identity) {
						document.getElementById(`tab-${targetTab}`)?.focus({ preventScroll: true });
					}
				});
			}
		}
	});

	function handleOpenEvents() {
		pendingFocusTab = 'events';
		onTabChange?.('events');
	}

	function handleOpenLogs(container: string, mode?: 'current' | 'previous') {
		pendingFocusTab = 'logs';
		onOpenLogs?.(container, mode);
	}

	function handleTabClick(tab: InspectorTab) {
		pendingFocusTab = null;
		onTabChange?.(tab);
	}

	async function handleTabKeydown(e: KeyboardEvent, current: InspectorTab) {
		const idx = tabList.indexOf(current);
		if (idx === -1) return;
		let nextIdx = -1;
		if (e.key === 'ArrowRight') {
			nextIdx = (idx + 1) % tabList.length;
		} else if (e.key === 'ArrowLeft') {
			nextIdx = (idx - 1 + tabList.length) % tabList.length;
		} else if (e.key === 'Home') {
			nextIdx = 0;
		} else if (e.key === 'End') {
			nextIdx = tabList.length - 1;
		}
		if (nextIdx !== -1) {
			e.preventDefault();
			const nextTab = tabList[nextIdx];
			handleTabClick(nextTab);
			await tick();
			const el = document.getElementById(`tab-${nextTab}`);
			el?.focus({ preventScroll: true });
		}
	}
</script>

<div class="detail-page-view" class:detail-console={kind === 'pods' || kind === 'nodes'} id="detail-view">
	<!-- Full-width detail navigation header -->
	<div class="detail-nav-header">
		<div class="detail-breadcrumb-bar">
			<button
				type="button"
				class="btn-back"
				onclick={onClose}
				title={isSidePane && !isFullscreen ? t(loc, 'closePanelEsc') : t(loc, 'backToListEsc')}
			>
				{#if isSidePane && !isFullscreen}
					<X size={13} aria-hidden="true" />
					<span>{t(loc, 'close')}</span>
				{:else}
					<ArrowLeft size={13} aria-hidden="true" />
					<span>{t(loc, 'backToList')}</span>
				{/if}
			</button>
			<span class="breadcrumb-sep">/</span>
			<span class="breadcrumb-kind">{resource.kind || kind}</span>
			<span class="breadcrumb-sep">/</span>
			<h1 class="breadcrumb-title" title={resource.metadata.name}>
				{resource.metadata.name}
			</h1>
			{#if onOpenBottomLogs || onOpenBottomEvents || onToggleTabPin || onToggleFavorite || onToggleFullscreen}
				<div class="detail-nav-actions">
					{#if (kind === 'pods' || kind === 'deployments') && onOpenBottomLogs}
						<button
							type="button"
							class="hdr-btn hdr-btn-quiet"
							onclick={onOpenBottomLogs}
							title={t(loc, 'openLogsBottom')}
							aria-label={t(loc, 'openLogsBottom')}
						>
							<PanelBottomOpen size={13} aria-hidden="true" />
							<span>{t(loc, 'logs')}</span>
						</button>
					{/if}
					{#if effectiveTab === 'events' && onOpenBottomEvents}
						<button
							type="button"
							class="hdr-btn hdr-btn-quiet"
							onclick={onOpenBottomEvents}
							title={t(loc, 'openEventsBottom')}
							aria-label={t(loc, 'openEventsBottom')}
						>
							<PanelBottomOpen size={13} aria-hidden="true" />
							<span>{t(loc, 'eventsDown')}</span>
						</button>
					{/if}
					{#if onToggleTabPin}
						<button
							type="button"
							class="hdr-btn hdr-btn-quiet"
							aria-pressed={isTabPinned}
							aria-label={isTabPinned ? t(loc, 'unpinTab') : t(loc, 'pinTab')}
							title={isTabPinned ? t(loc, 'unpinTab') : t(loc, 'pinTab')}
							onclick={onToggleTabPin}
						>
							{#if isTabPinned}
								<PinOff size={13} aria-hidden="true" />
							{:else}
								<Pin size={13} aria-hidden="true" />
							{/if}
						</button>
					{/if}
					{#if onToggleFavorite}
						<button
							type="button"
							class="hdr-btn hdr-btn-quiet"
							aria-pressed={isFavorite}
							aria-label={isFavorite ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							title={isFavorite ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}
							onclick={onToggleFavorite}
						>
							<Star
								size={13}
								fill={isFavorite ? 'currentColor' : 'none'}
								style={isFavorite ? 'color: var(--status-warn);' : ''}
								aria-hidden="true"
							/>
						</button>
					{/if}
					{#if onToggleFullscreen}
						<button
							type="button"
							class="hdr-btn hdr-btn-quiet"
							aria-pressed={isFullscreen}
							aria-label={isFullscreen ? t(loc, 'restoreSidePane') : t(loc, 'expandFullscreen')}
							title={isFullscreen ? t(loc, 'restoreSidePane') : t(loc, 'expandFullscreen')}
							onclick={onToggleFullscreen}
						>
							{#if isFullscreen}
								<Minimize2 size={13} aria-hidden="true" />
							{:else}
								<Maximize2 size={13} aria-hidden="true" />
							{/if}
						</button>
					{/if}
				</div>
			{/if}
		</div>

		<div class="detail-sub-meta">
			{#if resource.metadata.namespace}
				<div class="detail-sub-item">
					<span style="color: var(--text-dim);">namespace:</span>
					<span class="k8s-tag">{resource.metadata.namespace}</span>
				</div>
			{/if}
			{#if kind !== 'pods' && kind !== 'nodes' && resource.metadata.uid}
				<div class="detail-sub-item">
					<span style="color: var(--text-dim);">uid:</span>
					<span style="font-family: var(--font-mono); font-size: 11.5px;">{resource.metadata.uid}</span>
				</div>
			{/if}
			<div class="detail-sub-item">
				<span style="color: var(--text-dim);">{t(loc, 'age')}:</span>
				<span class="tabular-num">{formatAge(resource.metadata.creationTimestamp)}</span>
			</div>
		</div>

		{#if !(kind === 'deployments' && effectiveTab === 'rollout')}
			{@render actions?.()}
		{/if}

		<!-- Detail Tabs Row -->
		<div class="detail-tabs-row" role="tablist" aria-label={loc === 'en' ? 'Resource tabs' : 'Вкладки ресурса'}>
			<button
				id="tab-overview"
				class="tab-item"
				class:active={effectiveTab === 'overview'}
				role="tab"
				aria-selected={effectiveTab === 'overview'}
				aria-controls="panel-overview"
				tabindex={effectiveTab === 'overview' ? 0 : -1}
				onclick={() => handleTabClick('overview')}
				onkeydown={(e) => handleTabKeydown(e, 'overview')}
			>
				{t(loc, 'tabOverview')}
			</button>
			<button
				id="tab-events"
				class="tab-item"
				class:active={effectiveTab === 'events'}
				role="tab"
				aria-selected={effectiveTab === 'events'}
				aria-controls="panel-events"
				tabindex={effectiveTab === 'events' ? 0 : -1}
				onclick={() => handleTabClick('events')}
				onkeydown={(e) => handleTabKeydown(e, 'events')}
			>
				{t(loc, 'tabEvents')}
			</button>
			<button
				id="tab-yaml"
				class="tab-item"
				class:active={effectiveTab === 'yaml'}
				role="tab"
				aria-selected={effectiveTab === 'yaml'}
				aria-controls="panel-yaml"
				tabindex={effectiveTab === 'yaml' ? 0 : -1}
				onclick={() => handleTabClick('yaml')}
				onkeydown={(e) => handleTabKeydown(e, 'yaml')}
			>
				{t(loc, 'tabYaml')}
			</button>
			{#if kind === 'deployments'}
				<button
					id="tab-rollout"
					class="tab-item"
					class:active={effectiveTab === 'rollout'}
					role="tab"
					aria-selected={effectiveTab === 'rollout'}
					aria-controls="panel-rollout"
					tabindex={effectiveTab === 'rollout' ? 0 : -1}
					onclick={() => handleTabClick('rollout')}
					onkeydown={(e) => handleTabKeydown(e, 'rollout')}
				>
					{t(loc, 'tabRollout')}
				</button>
			{/if}
			{#if kind === 'pods' || kind === 'deployments'}
				<button
					id="tab-logs"
					class="tab-item"
					class:active={effectiveTab === 'logs'}
					role="tab"
					aria-selected={effectiveTab === 'logs'}
					aria-controls="panel-logs"
					tabindex={effectiveTab === 'logs' ? 0 : -1}
					onclick={() => handleTabClick('logs')}
					onkeydown={(e) => handleTabKeydown(e, 'logs')}
				>
					{t(loc, 'tabLogs')}
				</button>
			{/if}
		</div>
	</div>

	<!-- Tab Panels -->
	<div
		role="tabpanel"
		id={`panel-${effectiveTab}`}
		aria-labelledby={`tab-${effectiveTab}`}
		class="tab-panel"
	>
		{#if effectiveTab === 'overview'}
			{#if kind === 'pods' || kind === 'services'}
				{#key JSON.stringify([clusterId,kind,resource.metadata.namespace,resource.metadata.name,resource.metadata.uid])}
					<PortForwardTarget {clusterId} {kind} {resource} />
				{/key}
			{/if}
			<OverviewTab
				{clusterId}
				{resource}
				{kind}
				{onRefreshNeeded}
				onOpenLogs={onOpenLogs ? handleOpenLogs : undefined}
				onOpenEvents={onTabChange ? handleOpenEvents : undefined}
			/>
		{:else if effectiveTab === 'events'}
			<EventsTab
				{clusterId}
				{kind}
				{resource}
				onOpenLogs={onOpenLogs ? handleOpenLogs : undefined}
			/>
		{:else if effectiveTab === 'yaml'}
			<YamlTab
				{clusterId}
				{kind}
				namespace={resource.metadata.namespace}
				name={resource.metadata.name}
			/>
		{:else if effectiveTab === 'rollout' && kind === 'deployments'}
			<DeploymentRolloutTab
				{clusterId}
				deployment={resource}
				onOpenDeploymentLogs={onTabChange ? () => handleTabClick('logs') : undefined}
			/>
		{:else if effectiveTab === 'logs' && kind === 'pods'}
			{#key JSON.stringify([clusterId,resource.metadata.namespace,resource.metadata.name,resource.metadata.uid])}
				<PodLogsPanel {clusterId} pod={resource} {currentContainer} {logMode} {onContainerChange} {onLogModeChange} />
			{/key}
		{:else if effectiveTab === 'logs' && kind === 'deployments'}
			<DeploymentLogsTab {clusterId} deployment={resource} />
		{/if}
	</div>
</div>

<style>
	.detail-console .btn-back {
		background: transparent;
		border-color: transparent;
		padding: 3px 8px 3px 4px;
		margin-left: -4px;
		color: var(--text-muted);
		transition: background-color 0.12s ease, color 0.12s ease;
	}

	.detail-console .btn-back:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.detail-console .btn-back:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
		background: var(--bg-hover);
		color: var(--text-bright);
	}
</style>
