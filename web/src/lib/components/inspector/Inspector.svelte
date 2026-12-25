<script lang="ts">
	import { tick, type Snippet } from 'svelte';
	import type { RawResource, ResourceKind } from '../../api/types';
	import PodTerminal from './PodTerminal.svelte';
	import OverviewTab from './OverviewTab.svelte';
	import PortForwardTarget from '../resources/PortForwardTarget.svelte';
	import EventsTab from './EventsTab.svelte';
	import TimelineTab from './TimelineTab.svelte';
	import YamlTab from './YamlTab.svelte';
	import EnvironmentSwitch from './EnvironmentSwitch.svelte';
	import PodLogsPanel from './PodLogsPanel.svelte';
	import DeploymentLogsTab from './DeploymentLogsTab.svelte';
	import DeploymentRolloutTab from './DeploymentRolloutTab.svelte';
	import { isValidAccessNamespace } from '../../api/access';
	import { isConcreteStorageNamespace } from '../../api/storage';
	import { isValidUsageKind, isValidUsageNamespace } from '../../api/usage';
	import { isValidNodeName } from '../../api/maintenance';
	import { isTimelineKind } from '../../resources/resourceTimeline';
	import type { InspectorTabName } from '../../stores/resourceTabs';
	import { localeStore, t, tr } from '../../i18n';
	import { formatAge } from '../../resources/schemaRegistry';
	import { ArrowLeft, Bell, Maximize2, Minimize2, PanelBottomOpen, Pin, PinOff, Star, X } from '@lucide/svelte';

	type InspectorTab = InspectorTabName;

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
		actionsEnabled?: boolean;
		clusterProtected?: boolean;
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
		onOpenDraftPreview?: (draft: { yaml: string; uid: string; resourceVersion: string }) => void;
		onClearDraftPreview?: () => void;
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
		actionsEnabled = false,
		clusterProtected = false,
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
		onOpenDraftPreview,
		onClearDraftPreview,
		actions
	}: Props = $props();

	let tabList = $derived<InspectorTab[]>(
		kind === 'pods'
			? ['overview', 'events', 'timeline', 'yaml', 'logs']
			: kind === 'deployments'
				? ['overview', 'events', 'timeline', 'yaml', 'rollout', 'logs']
				: kind === 'statefulsets'
					? ['overview', 'events', 'timeline', 'yaml']
					: ['overview', 'events', 'yaml']
	);
	let loc = $derived($localeStore);
	let podAccessHref = $derived.by<string | null>(() => {
		if (kind !== 'pods') return null;
		const cid = clusterId.trim();
		const ns = resource.metadata.namespace?.trim() || '';
		const name = resource.metadata.name?.trim() || '';
		if (!cid || !name || !isValidAccessNamespace(ns)) return null;
		return `/c/${encodeURIComponent(cid)}/access?ns=${encodeURIComponent(ns)}&pod=${encodeURIComponent(name)}`;
	});
	let pvcStorageHref = $derived.by<string | null>(() => {
		if (kind !== 'persistentvolumeclaims') return null;
		const cid = clusterId.trim();
		const ns = resource.metadata.namespace?.trim() || '';
		const name = resource.metadata.name?.trim() || '';
		if (!cid || !name || !isConcreteStorageNamespace(ns)) return null;
		return `/c/${encodeURIComponent(cid)}/storage?ns=${encodeURIComponent(ns)}&claim=${encodeURIComponent(name)}`;
	});
	let usageHref = $derived.by<string | null>(() => {
		if (!isValidUsageKind(kind)) return null;
		const cid = clusterId.trim();
		const ns = resource.metadata.namespace?.trim() || '';
		const name = resource.metadata.name?.trim() || '';
		if (!cid || !name || !isValidUsageNamespace(ns)) return null;
		return `/c/${encodeURIComponent(cid)}/usage?ns=${encodeURIComponent(ns)}&kind=${encodeURIComponent(kind)}&name=${encodeURIComponent(name)}`;
	});
	let nodeMaintenanceHref = $derived.by<string | null>(() => {
		if (kind !== 'nodes') return null;
		const cid = clusterId.trim();
		const name = resource.metadata.name?.trim() || '';
		if (!cid || !isValidNodeName(name)) return null;
		return `/c/${encodeURIComponent(cid)}/maintenance?node=${encodeURIComponent(name)}`;
	});

	let effectiveTab = $derived<InspectorTab>(
		tabList.includes(activeTab) ? activeTab : 'overview'
	);

	let pendingFocusTab: InspectorTab | null = null;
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

	function handleOpenTab(tab: InspectorTab) {
		if (!tabList.includes(tab)) return;
		pendingFocusTab = tab;
		onTabChange?.(tab);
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
	<div class="detail-nav-header">
		<div class="detail-breadcrumb-bar">
			{#if !isSidePane || isFullscreen}
				<button type="button" class="btn-back" onclick={onClose}
					title={t(loc, 'backToListEsc')} aria-label={t(loc, 'backToList')}>
					<ArrowLeft size={15} aria-hidden="true" />
				</button>
			{/if}
			<h1 class="breadcrumb-title" title={resource.metadata.name}>
				{resource.metadata.name}
			</h1>
			{#if kind === 'pods' || onOpenBottomLogs || onOpenBottomEvents || onToggleTabPin || onToggleFavorite || onToggleFullscreen}
				<div class="detail-nav-actions">
					{#if kind === 'pods' && resource.metadata.uid}
						{#key JSON.stringify([clusterId, resource.metadata.uid])}
							<PodTerminal {clusterId} {resource} />
						{/key}
					{/if}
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
							<Bell size={13} aria-hidden="true" />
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
			{#if isSidePane && !isFullscreen}
				<button type="button" class="btn-back" onclick={onClose}
					title={t(loc, 'closePanelEsc')} aria-label={t(loc, 'close')}>
					<X size={15} aria-hidden="true" />
				</button>
			{/if}
		</div>

		<div class="detail-sub-meta">
			<span>{resource.kind || kind}</span>
			{#if resource.metadata.namespace}
				<div class="detail-sub-item">
					<span>Namespace</span>
					<span class="k8s-tag">{resource.metadata.namespace}</span>
				</div>
			{/if}
			{#if kind !== 'pods' && kind !== 'nodes' && resource.metadata.uid}
				<div class="detail-sub-item">
					<span>UID</span>
					<code>{resource.metadata.uid}</code>
				</div>
			{/if}
			<div class="detail-sub-item">
				<span>{t(loc, 'age')}</span>
				<span class="tabular-num">{formatAge(resource.metadata.creationTimestamp)}</span>
			</div>
			{#if podAccessHref}
				<a class="detail-sub-item detail-sub-link" href={podAccessHref}>
					{tr(loc, 'Доступ и политики', 'Access & policies')}
				</a>
			{/if}
			{#if pvcStorageHref}
				<a class="detail-sub-item detail-sub-link" href={pvcStorageHref}>
					{tr(loc, 'Связи томов', 'Storage map')}
				</a>
			{/if}
			{#if usageHref}
				<a class="detail-sub-item detail-sub-link" href={usageHref}>
					{tr(loc, 'Где используется', 'Used by')}
				</a>
			{/if}
			{#if nodeMaintenanceHref}
				<a class="detail-sub-item detail-sub-link" href={nodeMaintenanceHref}>
					{tr(loc, 'Обслуживание узла', 'Node maintenance')}
				</a>
			{/if}
			{#if kind !== 'secrets' && resource.metadata.namespace && resource.metadata.namespace !== '_cluster'}
				<EnvironmentSwitch
					{clusterId}
					{kind}
					namespace={resource.metadata.namespace}
					name={resource.metadata.name}
				/>
			{/if}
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
			{#if isTimelineKind(kind)}
				<button
					id="tab-timeline"
					class="tab-item"
					class:active={effectiveTab === 'timeline'}
					role="tab"
					aria-selected={effectiveTab === 'timeline'}
					aria-controls="panel-timeline"
					tabindex={effectiveTab === 'timeline' ? 0 : -1}
					onclick={() => handleTabClick('timeline')}
					onkeydown={(e) => handleTabKeydown(e, 'timeline')}
				>
					{t(loc, 'tabTimeline')}
				</button>
			{/if}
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
		{:else if effectiveTab === 'timeline' && isTimelineKind(kind)}
			<TimelineTab
				{clusterId}
				{kind}
				{resource}
				onOpenTab={onTabChange ? handleOpenTab : undefined}
				onOpenLogs={onOpenLogs ? handleOpenLogs : undefined}
			/>
		{:else if effectiveTab === 'yaml'}
			<YamlTab
				{clusterId}
				{kind}
				apiVersion={resource.apiVersion}
				resourceKindName={resource.kind}
				namespace={resource.metadata.namespace}
				name={resource.metadata.name}
				resourceUid={resource.metadata.uid}
				resourceVersion={resource.metadata.resourceVersion}
				{actionsEnabled}
				{clusterProtected}
				{onOpenDraftPreview}
				{onClearDraftPreview}
			/>
		{:else if effectiveTab === 'rollout' && kind === 'deployments'}
			<DeploymentRolloutTab
				{clusterId}
				deployment={resource}
				{actionsEnabled}
				onOpenDeploymentLogs={onTabChange ? () => handleTabClick('logs') : undefined}
				onRefreshDeployment={onRefreshNeeded}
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
	.detail-page-view {
		container-type: inline-size;
	}

	.detail-breadcrumb-bar {
		flex-wrap: nowrap;
		gap: 4px;
	}

	.breadcrumb-title {
		flex: 1;
		font-size: 15px;
		line-height: 1.4;
	}

	.detail-nav-actions {
		gap: 2px;
	}

	.detail-nav-actions .hdr-btn, .btn-back {
		min-width: 28px;
		height: 28px;
		justify-content: center;
		padding: 0 6px;
	}

	.btn-back {
		background: transparent;
		border-color: transparent;
		flex-shrink: 0;
	}

	.btn-back:focus-visible {
		outline: 2px solid var(--focus-color);
	}

	.detail-sub-meta {
		gap: 4px 14px;
	}

	.detail-sub-item > :last-child {
		color: var(--text);
		min-width: 0;
	}

	.detail-sub-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: 2px;
		text-decoration: underline;
	}

	@container (max-width: 540px) {
		.detail-nav-actions span { display: none; }
		.detail-tabs-row { gap: 14px; }
	}

	@container (max-width: 410px) {
		.detail-nav-header { padding: 8px 12px 0; }
		.breadcrumb-title { font-size: 13px; }
		.detail-nav-actions { gap: 0; }
		.detail-sub-meta { gap: 4px 10px; }
	}
</style>
