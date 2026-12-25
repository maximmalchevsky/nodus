<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { AlertTriangle, ArrowDownWideNarrow, ArrowUpNarrowWide, Clock, Info, RefreshCw } from '@lucide/svelte';
	import type { RawResource } from '../../api/types';
	import {
		fetchBoundedNamespaceResources,
		formatRelationError,
		type BoundedResourceResult,
		type RelationError
	} from '../../resources/deploymentRelations';
	import {
		buildResourceTimeline,
		type TimelineCategory,
		type TimelineResourceKind
	} from '../../resources/resourceTimeline';
	import { currentLogAvailability, previousLogAvailability } from '../../resources/podDiagnostics';
	import { formatAge } from '../../resources/schemaRegistry';
	import type { InspectorTabName } from '../../stores/resourceTabs';
	import { localeStore, tr, type AppLocale } from '../../i18n';

	interface Props {
		clusterId: string;
		kind: TimelineResourceKind;
		resource: RawResource;
		onOpenTab?: (tab: InspectorTabName) => void;
		onOpenLogs?: (container: string, mode?: 'current' | 'previous') => void;
	}

	let { clusterId, kind, resource, onOpenTab, onOpenLogs }: Props = $props();
	let loc = $derived($localeStore);

	let loading = $state(true);
	let eventsData = $state<BoundedResourceResult | null>(null);
	let eventsError = $state<RelationError | undefined>(undefined);
	let replicaSetsData = $state<BoundedResourceResult | null>(null);
	let replicaSetsError = $state<RelationError | undefined>(undefined);
	let fetchedAt = $state('');

	let categoryFilter = $state<'all' | TimelineCategory>('all');
	let sortOrder = $state<'desc' | 'asc'>('desc');

	let requestGeneration = 0;
	let abortController: AbortController | null = null;
	let lastIdentity = '';

	function isAbortError(err: unknown): boolean {
		return (
			(err instanceof DOMException && err.name === 'AbortError') ||
			(err instanceof Error && err.name === 'AbortError')
		);
	}

	function formatExactTimestamp(iso: string, locale: AppLocale): string {
		try {
			return new Date(iso).toLocaleString(locale === 'en' ? 'en-US' : 'ru-RU', {
				year: 'numeric',
				month: '2-digit',
				day: '2-digit',
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit'
			});
		} catch {
			return iso;
		}
	}

	function categoryLabel(cat: TimelineCategory, locale: AppLocale): string {
		switch (cat) {
			case 'creation':
				return tr(locale, 'Создание', 'Creation');
			case 'condition':
				return tr(locale, 'Условие', 'Condition');
			case 'container':
				return tr(locale, 'Контейнер', 'Container');
			case 'rollout':
				return tr(locale, 'Rollout', 'Rollout');
			case 'event':
				return 'Event';
		}
	}

	async function loadTimelineSources() {
		const gen = ++requestGeneration;
		if (abortController) {
			abortController.abort();
		}
		const controller = new AbortController();
		abortController = controller;

		loading = true;
		eventsError = undefined;
		replicaSetsError = undefined;

		const ns = resource.metadata?.namespace?.trim() || '';
		const targetCluster = clusterId.trim();
		const targetKind = kind;

		if (!targetCluster || !ns) {
			loading = false;
			fetchedAt = new Date().toISOString();
			return;
		}

		try {
			if (targetKind === 'deployments') {
				const [eventsSettled, rsSettled] = await Promise.allSettled([
					fetchBoundedNamespaceResources(targetCluster, 'events', ns, controller.signal, loc),
					fetchBoundedNamespaceResources(targetCluster, 'replicasets', ns, controller.signal, loc)
				]);
				if (gen !== requestGeneration || controller.signal.aborted) return;

				if (eventsSettled.status === 'fulfilled') {
					eventsData = eventsSettled.value;
					eventsError = undefined;
				} else if (!isAbortError(eventsSettled.reason)) {
					eventsData = null;
					eventsError = formatRelationError(eventsSettled.reason, 'Events', loc);
				}

				if (rsSettled.status === 'fulfilled') {
					replicaSetsData = rsSettled.value;
					replicaSetsError = undefined;
				} else if (!isAbortError(rsSettled.reason)) {
					replicaSetsData = null;
					replicaSetsError = formatRelationError(rsSettled.reason, 'ReplicaSets', loc);
				}
			} else {
				try {
					const ev = await fetchBoundedNamespaceResources(
						targetCluster,
						'events',
						ns,
						controller.signal,
						loc
					);
					if (gen !== requestGeneration || controller.signal.aborted) return;
					eventsData = ev;
					eventsError = undefined;
				} catch (err) {
					if (gen !== requestGeneration || isAbortError(err)) return;
					eventsData = null;
					eventsError = formatRelationError(err, 'Events', loc);
				}
				replicaSetsData = null;
				replicaSetsError = undefined;
			}
			fetchedAt = new Date().toISOString();
		} finally {
			if (gen === requestGeneration) {
				loading = false;
			}
		}
	}

	$effect(() => {
		const identity = `${clusterId}:${kind}:${resource.metadata?.namespace || ''}:${resource.metadata?.name || ''}:${resource.metadata?.uid || ''}`;
		if (identity !== lastIdentity) {
			lastIdentity = identity;
			eventsData = null;
			eventsError = undefined;
			replicaSetsData = null;
			replicaSetsError = undefined;
			categoryFilter = 'all';
			untrack(() => {
				void loadTimelineSources();
			});
		}
	});

	onDestroy(() => {
		requestGeneration++;
		if (abortController) {
			abortController.abort();
			abortController = null;
		}
	});

	let model = $derived(
		buildResourceTimeline({
			clusterId,
			kind,
			resource,
			events: eventsData,
			eventsError,
			replicaSets: kind === 'deployments' ? replicaSetsData : null,
			replicaSetsError: kind === 'deployments' ? replicaSetsError : undefined,
			sortOrder,
			locale: loc
		})
	);

	let visibleEntries = $derived(
		categoryFilter === 'all'
			? model.entries
			: model.entries.filter((e) => e.category === categoryFilter)
	);

	let visibleUndated = $derived(
		categoryFilter === 'all'
			? model.undated
			: model.undated.filter((u) => u.category === categoryFilter)
	);

	let filterOptions = $derived.by<{ id: 'all' | TimelineCategory; label: string; count: number }[]>(() => {
		const opts: { id: 'all' | TimelineCategory; label: string; count: number }[] = [
			{ id: 'all', label: tr(loc, 'Все', 'All'), count: model.stats.total },
			{ id: 'creation', label: tr(loc, 'Создание', 'Creation'), count: model.stats.creation },
			{ id: 'condition', label: tr(loc, 'Условия', 'Conditions'), count: model.stats.conditions }
		];
		if (kind === 'pods') {
			opts.push({
				id: 'container',
				label: tr(loc, 'Контейнеры', 'Containers'),
				count: model.stats.containers
			});
		}
		if (kind === 'deployments') {
			opts.push({
				id: 'rollout',
				label: 'Rollout',
				count: model.stats.rollout
			});
		}
		opts.push({ id: 'event', label: 'Events', count: model.stats.events });
		return opts;
	});

	let hasForbidden = $derived(
		model.notices.some((n) => n.code === 'events-forbidden' || n.code === 'replicasets-forbidden')
	);
</script>

<div class="overview-scroll timeline-scroll" data-testid="timeline-tab">
	<div class="timeline-header">
		<div class="timeline-heading-group">
			<h2 class="timeline-heading">{tr(loc, 'Таймлайн объекта', 'Resource timeline')}</h2>
			{#if loading}
				<span class="timeline-badge timeline-badge-warn">
					{tr(loc, 'Загрузка источников…', 'Loading sources…')}
				</span>
			{:else if model.incomplete}
				<span
					class="timeline-badge"
					class:timeline-badge-error={hasForbidden}
					class:timeline-badge-warn={!hasForbidden}
				>
					{hasForbidden
						? tr(loc, 'Неполная история (403)', 'Incomplete history (403)')
						: tr(loc, 'Неполная история', 'Incomplete history')}
				</span>
			{:else}
				<span class="timeline-badge timeline-badge-ok">
					{tr(loc, 'Доступные источники загружены', 'Loaded available sources')}
				</span>
			{/if}
			{#if fetchedAt}
				<span class="timeline-meta tabular-num">
					{tr(loc, 'обновлено', 'updated')} {formatAge(fetchedAt)}
				</span>
			{/if}
		</div>

		<div class="timeline-actions">
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				onclick={() => (sortOrder = sortOrder === 'desc' ? 'asc' : 'desc')}
				aria-pressed={sortOrder === 'asc'}
				title={sortOrder === 'desc'
					? tr(loc, 'Сначала новые (нажмите для хронологического порядка)', 'Newest first (click for oldest first)')
					: tr(loc, 'Сначала старые (нажмите для обратного порядка)', 'Oldest first (click for newest first)')}
			>
				{#if sortOrder === 'desc'}
					<ArrowDownWideNarrow size={13} aria-hidden="true" />
					<span>{tr(loc, 'Сначала новые', 'Newest first')}</span>
				{:else}
					<ArrowUpNarrowWide size={13} aria-hidden="true" />
					<span>{tr(loc, 'Сначала старые', 'Oldest first')}</span>
				{/if}
			</button>
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				onclick={loadTimelineSources}
				disabled={loading}
				title={tr(loc, 'Обновить таймлайн', 'Refresh timeline')}
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{tr(loc, 'Обновить', 'Refresh')}</span>
			</button>
		</div>
	</div>

	{#if model.statefulSetRevisions}
		<div class="timeline-sts-revs" aria-label={tr(loc, 'Ревизии StatefulSet', 'StatefulSet revisions')}>
			<span class="timeline-rev-label">{tr(loc, 'Ревизии StatefulSet (без дат):', 'StatefulSet revisions (undated):')}</span>
			{#if model.statefulSetRevisions.current}
				<code class="k8s-tag">current: {model.statefulSetRevisions.current}</code>
			{/if}
			{#if model.statefulSetRevisions.update}
				<code class="k8s-tag">update: {model.statefulSetRevisions.update}</code>
			{/if}
			{#if model.statefulSetRevisions.differs}
				<span class="status-warn">{tr(loc, 'идёт обновление ревизии', 'revision update in progress')}</span>
			{/if}
		</div>
	{/if}

	{#if model.notices.length > 0}
		<div class="timeline-notices">
			{#each model.notices as notice (notice.id)}
				<div
					class="alert timeline-notice"
					class:alert-danger={notice.tone === 'error'}
					class:alert-warning={notice.tone === 'warn'}
					class:alert-info={notice.tone === 'info'}
					role={notice.tone === 'error' ? 'alert' : 'status'}
				>
					{#if notice.tone === 'info'}
						<Info size={14} style="flex-shrink: 0;" aria-hidden="true" />
					{:else}
						<AlertTriangle size={14} style="flex-shrink: 0;" aria-hidden="true" />
					{/if}
					<span>{notice.message}</span>
				</div>
			{/each}
		</div>
	{/if}

	<div class="status-filter-bar" role="group" aria-label={tr(loc, 'Фильтр категорий таймлайна', 'Timeline category filter')}>
		{#each filterOptions as opt (opt.id)}
			<button
				type="button"
				class="status-filter-btn"
				aria-pressed={categoryFilter === opt.id}
				onclick={() => (categoryFilter = opt.id)}
			>
				{opt.label}
				<span class="status-filter-count tabular-num">{opt.count}</span>
			</button>
		{/each}
	</div>

	{#if loading && model.entries.length === 0}
		<div class="timeline-loading" role="status">
			{tr(loc, 'Загрузка данных таймлайна...', 'Loading timeline data...')}
		</div>
	{:else if loading}
		<div class="timeline-loading-inline" role="status">
			{tr(loc, 'Загрузка Events / ReplicaSets...', 'Loading Events / ReplicaSets...')}
		</div>
	{/if}

	{#if visibleEntries.length === 0 && !loading}
		<div class="empty-state timeline-empty">
			<Clock size={22} style="color: var(--text-dim); margin-bottom: 6px;" aria-hidden="true" />
			<div class="empty-state-title" style="font-size: 13px;">
				{tr(loc, 'Нет записей с подтверждённым временем', 'No timestamped entries')}
			</div>
			<div class="empty-state-desc">
				{tr(
					loc,
					'В доступных данных отсутствуют записи с валидными временными метками для выбранного фильтра.',
					'No records with valid timestamps are available for the selected filter.'
				)}
			</div>
		</div>
	{:else if visibleEntries.length > 0}
		<ol class="timeline-list" aria-label={tr(loc, 'Хронология событий и переходов', 'Chronology of events and transitions')}>
			{#each visibleEntries as entry (entry.id)}
				<li class={`timeline-row tone-${entry.tone}`}>
					<div class="timeline-time-col">
						<time datetime={entry.timestamp} class="timeline-ts tabular-num" title={entry.timestamp}>
							{formatExactTimestamp(entry.timestamp, loc)}
						</time>
						<span class="timeline-age tabular-num">{formatAge(entry.timestamp)}</span>
					</div>
					<div class="timeline-dot-col" aria-hidden="true">
						<span class="timeline-dot"></span>
					</div>
					<div class="timeline-body-col">
						<div class="timeline-row-head">
							<span class={`timeline-cat cat-${entry.category}`}>{categoryLabel(entry.category, loc)}</span>
							<span class="timeline-row-title">{entry.title}</span>
							{#if entry.transition}
								<span class="timeline-transition">{entry.transition}</span>
							{/if}
							{#if entry.count && entry.count > 1}
								<span class="timeline-count tabular-num">×{entry.count}</span>
							{/if}
						</div>
						{#if entry.detail}
							<p class="timeline-detail">{entry.detail}</p>
						{/if}
						<div class="timeline-source-row">
							<span class="timeline-source">{entry.source}</span>
							{#if entry.resourceLink}
								<a class="detail-sub-link timeline-inline-link" href={entry.resourceLink.href}>
									{entry.resourceLink.label}
								</a>
							{/if}
							{#if entry.category === 'event' && onOpenTab}
								<button
									type="button"
									class="timeline-inline-btn"
									onclick={() => onOpenTab('events')}
								>
									Events
								</button>
							{/if}
							{#if entry.category === 'rollout' && kind === 'deployments' && onOpenTab}
								<button
									type="button"
									class="timeline-inline-btn"
									onclick={() => onOpenTab('rollout')}
								>
									Rollout
								</button>
							{/if}
							{#if entry.container && onOpenLogs}
								{@const prevAvail = previousLogAvailability(resource, entry.container, loc)}
								{@const currAvail = currentLogAvailability(resource, entry.container, loc)}
								{#if prevAvail.available}
									<button
										type="button"
										class="timeline-inline-btn"
										onclick={() => onOpenLogs?.(entry.container!, 'previous')}
									>
										{tr(loc, 'Предыдущие логи', 'Previous logs')}
									</button>
								{:else if currAvail.available}
									<button
										type="button"
										class="timeline-inline-btn"
										onclick={() => onOpenLogs?.(entry.container!, 'current')}
									>
										{tr(loc, 'Логи', 'Logs')}
									</button>
								{/if}
							{/if}
						</div>
					</div>
				</li>
			{/each}
		</ol>
	{/if}

	{#if visibleUndated.length > 0}
		<section class="detail-section timeline-undated-section" aria-label={tr(loc, 'Записи без временных меток', 'Items without timestamps')}>
			<div class="section-title">
				<span>{tr(loc, 'Без точного времени', 'Without reported timestamp')} ({visibleUndated.length})</span>
			</div>
			<ul class="timeline-undated-list">
				{#each visibleUndated as item (item.id)}
					<li class={`timeline-undated-row tone-${item.tone}`}>
						<div class="timeline-row-head">
							<span class={`timeline-cat cat-${item.category}`}>{categoryLabel(item.category, loc)}</span>
							<span class="timeline-row-title">{item.title}</span>
						</div>
						{#if item.detail}
							<p class="timeline-detail">{item.detail}</p>
						{/if}
						<div class="timeline-source-row">
							<span class="timeline-undated-reason">{item.reason}</span>
							<span class="timeline-source">{item.source}</span>
						</div>
					</li>
				{/each}
			</ul>
		</section>
	{/if}
</div>

<style>
	.timeline-scroll {
		gap: 10px;
	}

	.timeline-header {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
	}

	.timeline-heading-group {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 10px;
		min-width: 0;
	}

	.timeline-heading {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
		text-transform: none;
		letter-spacing: normal;
	}

	.timeline-badge {
		display: inline-flex;
		align-items: center;
		padding: 1px 7px;
		border-radius: var(--radius-xs);
		font-size: 11px;
		font-weight: 500;
	}

	.timeline-badge-ok {
		background: var(--badge-success-bg);
		color: var(--status-running);
	}

	.timeline-badge-warn {
		background: var(--badge-warning-bg);
		color: var(--status-warn);
	}

	.timeline-badge-error {
		background: var(--badge-danger-bg);
		color: var(--status-error);
	}

	.timeline-meta {
		font-size: 11.5px;
		color: var(--text-dim);
	}

	.timeline-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.timeline-sts-revs {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.timeline-rev-label {
		color: var(--text-dim);
	}

	.timeline-notices {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.timeline-notice {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		font-size: 12px;
		margin: 0;
	}

	.timeline-loading {
		padding: 28px 0;
		text-align: center;
		color: var(--text-muted);
		font-size: 12.5px;
	}

	.timeline-loading-inline {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.timeline-empty {
		padding: 28px 0;
	}

	.timeline-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		background: var(--bg-card);
		overflow: hidden;
	}

	.timeline-row {
		display: grid;
		grid-template-columns: minmax(140px, 165px) 16px minmax(0, 1fr);
		gap: 8px;
		padding: 8px 12px;
		border-bottom: 1px solid var(--border-subtle);
		align-items: start;
	}

	.timeline-row:last-child {
		border-bottom: 0;
	}

	.timeline-time-col {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}

	.timeline-ts {
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--text-bright);
		white-space: nowrap;
	}

	.timeline-age {
		font-size: 11px;
		color: var(--text-dim);
	}

	.timeline-dot-col {
		display: flex;
		justify-content: center;
		padding-top: 5px;
	}

	.timeline-dot {
		width: 8px;
		height: 8px;
		border-radius: 50%;
		background: var(--text-dim);
	}

	.tone-ok .timeline-dot { background: var(--status-running); }
	.tone-warn .timeline-dot { background: var(--status-warn); }
	.tone-error .timeline-dot { background: var(--status-error); }
	.tone-info .timeline-dot { background: var(--accent); }
	.tone-muted .timeline-dot { background: var(--text-dim); }

	.timeline-body-col {
		display: flex;
		flex-direction: column;
		gap: 3px;
		min-width: 0;
	}

	.timeline-row-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 8px;
		min-width: 0;
	}

	.timeline-cat {
		font-size: 10.5px;
		font-weight: 500;
		text-transform: uppercase;
		letter-spacing: 0.03em;
		color: var(--text-dim);
		background: transparent;
		padding: 0;
	}

	.timeline-row-title {
		font-size: 12.5px;
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.timeline-transition {
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.timeline-count {
		font-size: 11px;
		color: var(--text-muted);
		font-weight: 500;
	}

	.timeline-detail {
		margin: 0;
		font-size: 12px;
		line-height: 1.4;
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.timeline-source-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px 10px;
		font-size: 11px;
		color: var(--text-dim);
	}

	.timeline-source {
		font-family: var(--font-mono);
		overflow-wrap: anywhere;
	}

	.timeline-inline-link {
		font-family: var(--font-mono);
		font-size: 11px;
	}

	.timeline-inline-btn {
		background: transparent;
		border: 0;
		padding: 0;
		font-size: 11px;
		color: var(--link);
		cursor: pointer;
		text-decoration: none;
	}

	.timeline-inline-btn:hover {
		text-decoration: underline;
	}

	.timeline-inline-btn:focus-visible,
	.timeline-inline-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: 2px;
	}

	.timeline-undated-section {
		margin-top: 4px;
	}

	.timeline-undated-list {
		list-style: none;
		margin: 0;
		padding: 0;
	}

	.timeline-undated-row {
		padding: 8px 12px;
		border-bottom: 1px solid var(--border-subtle);
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.timeline-undated-row:last-child {
		border-bottom: 0;
	}

	.timeline-undated-reason {
		color: var(--text-muted);
	}

	@media (max-width: 640px) {
		.timeline-row {
			grid-template-columns: 10px minmax(0, 1fr);
		}
		.timeline-time-col {
			grid-column: 1 / -1;
			flex-direction: row;
			align-items: baseline;
			gap: 8px;
		}
		.timeline-dot-col {
			padding-top: 6px;
		}
	}
</style>
