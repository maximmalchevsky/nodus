<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { api, ApiClientError } from '../../api/client';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { prepareRelatedEvents } from '../../resources/relatedEvents';
	import { formatAge } from '../../resources/schemaRegistry';
	import { eventContainer, currentLogAvailability, previousLogAvailability } from '../../resources/podDiagnostics';
	import { localeStore, tr } from '../../i18n';
	import { AlertTriangle, Bell, RefreshCw } from '@lucide/svelte';

	interface Props {
		clusterId: string;
		kind?: ResourceKind;
		resource: RawResource;
		onOpenLogs?: (container: string, mode?: 'current' | 'previous') => void;
		requireAPIVersion?: boolean;
	}

	let { clusterId, kind, resource, onOpenLogs, requireAPIVersion = false }: Props = $props();
	let loc = $derived($localeStore);
	let isPodView = $derived(
		kind === 'pods' || (kind === undefined && !requireAPIVersion && resource.kind === 'Pod')
	);

	let events = $state<RawResource[]>([]);
	let loading = $state(true);
	let errorState = $state<{ type: 'forbidden' | 'load'; message?: string } | null>(null);
	let error = $derived(
		errorState
			? errorState.type === 'forbidden'
				? tr(loc, 'Недостаточно прав (403 Forbidden) для чтения событий (Events).', 'Insufficient permissions (403 Forbidden) to read Events.')
				: errorState.message || tr(loc, 'Не удалось загрузить связанные события', 'Failed to load related events')
			: null
	);
	let abortController: AbortController | null = null;
	let requestGeneration = 0;
	let lastIdentity = '';

	let query = $state('');
	let eventType = $state('');
	let grouped = $state(true);
	let prepared = $derived(prepareRelatedEvents(events));
	let rows = $derived(grouped ? prepared.groups : prepared.rows);
	let matching = $derived.by(() => {
		const term = query.trim().toLowerCase();
		return term ? rows.filter((row) => row.search.includes(term)) : rows;
	});
	let visibleRows = $derived(eventType ? matching.filter((row) => row.type === eventType) : matching);

	function resetFilters() {
		query = '';
		eventType = '';
	}

	async function loadRelatedEvents() {
		const generation = ++requestGeneration;
		if (abortController) {
			abortController.abort();
		}
		abortController = new AbortController();
		loading = true;
		errorState = null;

		const targetUid = resource.metadata.uid;
		const targetKind = resource.kind;
		const targetVersion = resource.apiVersion;
		const strictVersion = requireAPIVersion;
		const targetNs = resource.metadata.namespace;
		const targetName = resource.metadata.name;

		try {
			// Events are namespaced in core/v1. If target resource is cluster-scoped, request all or query
			const queryNs = targetNs || '*';
			const res = await api.getAllResources(
				clusterId,
				'events',
				queryNs,
				abortController.signal
			);

			if (generation !== requestGeneration) return;

			// A reused object name must not admit events carrying a different UID.
			const related = res.items.filter((ev) => {
				const inv = (ev as any).involvedObject;
				if (!inv) return false;
				if (targetUid && inv.uid) return inv.uid === targetUid;
				return (!strictVersion || inv.apiVersion === targetVersion) && inv.kind === targetKind && inv.name === targetName &&
					(inv.namespace || '') === (targetNs || '');
			});

			events = related;
		} catch (err: any) {
			if (generation !== requestGeneration || err?.name === 'AbortError') return;
			if (err instanceof ApiClientError && err.status === 403) {
				errorState = { type: 'forbidden' };
			} else {
				errorState = { type: 'load', message: err?.message };
			}
		} finally {
			if (generation === requestGeneration) loading = false;
		}
	}

	$effect(() => {
		const identity = `${clusterId}:${resource.apiVersion}:${resource.kind}:${resource.metadata.namespace || ''}:${resource.metadata.name}:${resource.metadata.uid || ''}`;
		if (identity !== lastIdentity) {
			lastIdentity = identity;
			events = [];
			resetFilters();
			grouped = true;
			untrack(() => loadRelatedEvents());
		}
	});

	onDestroy(() => {
		requestGeneration++;
		if (abortController) {
			abortController.abort();
		}
	});
</script>

<div class="overview-scroll" class:events-console={isPodView}>
	<div class="events-header" style={isPodView ? undefined : 'display: flex; justify-content: space-between; align-items: center;'}>
		{#if isPodView}
			<h2 class="events-heading">{tr(loc, 'События объекта', 'Object events')} ({events.length})</h2>
		{:else}
			<span style="font-size: 13px; font-weight: 500; color: var(--text-bright);">
				{tr(loc, 'События объекта', 'Object events')} ({events.length})
			</span>
		{/if}
		<button
			type="button"
			class={isPodView ? 'hdr-btn events-refresh' : 'hdr-btn'}
			onclick={loadRelatedEvents}
			disabled={loading}
			title={tr(loc, 'Обновить события', 'Refresh events')}
		>
			<RefreshCw size={13} class={loading ? 'spinning' : ''} />
			<span>{tr(loc, 'Обновить', 'Refresh')}</span>
		</button>
	</div>

	{#if loading}
		<div
			role="status"
			class={isPodView ? 'events-loading' : ''}
			style={isPodView ? undefined : 'padding: 32px; text-align: center; color: var(--text-muted); font-size: 12px;'}
		>
			{tr(loc, 'Загрузка событий...', 'Loading events...')}
		</div>
	{:else if error}
		<div class="alert alert-danger" class:events-error={isPodView} role="alert">
			<div style="display: flex; align-items: center; gap: 8px;">
				<AlertTriangle size={15} style="flex-shrink: 0;" />
				<span style="overflow-wrap: anywhere;">{error}</span>
			</div>
		</div>
	{:else if events.length === 0}
		<div class="empty-state" class:events-empty={isPodView} style={isPodView ? undefined : 'padding: 32px 0;'}>
			<Bell size={24} style="color: var(--text-dim); margin-bottom: 8px;" />
			<div class="empty-state-title" style="font-size: 13px;">{tr(loc, 'События отсутствуют', 'No events')}</div>
			<div class="empty-state-desc">
				{tr(
					loc,
					'В доступном ответе Kubernetes API нет связанных событий. Это не подтверждает отсутствие прошлых ошибок.',
					'No related events in the available Kubernetes API response. This does not rule out past errors.'
				)}
			</div>
		</div>
	{:else}
		<div class="events-toolbar">
			<div class="status-filter-bar" role="group" aria-label={tr(loc, 'Тип события', 'Event type')}>
				{#each ['', 'Warning', 'Normal'] as type}
					<button type="button" class="status-filter-btn" aria-pressed={eventType === type}
						onclick={() => (eventType = type)}>
						{type || tr(loc, 'Все', 'All')}
						<span class="status-filter-count tabular-num">
							{type ? matching.filter((row) => row.type === type).length : matching.length}
						</span>
					</button>
				{/each}
			</div>
			<input type="search" class="events-search" bind:value={query}
				aria-label={tr(loc, 'Поиск по событиям', 'Search events')}
				placeholder={tr(loc, 'Причина, источник, сообщение', 'Reason, source, message')} />
			{#if prepared.groups.length < events.length}
				<label class="events-group">
					<input type="checkbox" bind:checked={grouped} />
					{tr(loc, 'Объединять повторы', 'Group repeats')}
				</label>
			{/if}
		</div>
		{#if visibleRows.length === 0}
			<div class="events-no-results">
				<span role="status">{tr(loc, 'Нет совпадений', 'No matching events')}</span>
				<button type="button" class="hdr-btn" onclick={resetFilters}>{tr(loc, 'Сбросить фильтры', 'Clear filters')}</button>
			</div>
		{:else if isPodView}
			<ul class="pod-events-list" aria-label={tr(loc, 'События Pod', 'Pod events')}>
				{#each visibleRows as row (row.event.metadata.uid || row.event.metadata.name)}
					{@const ev = row.event}
					{@const evType = row.type}
					{@const isWarn = evType === 'Warning'}
					{@const container = eventContainer(resource, ev)}
					<li class="pod-event-row" class:pod-event-warning={isWarn}>
						<div class="pod-event-meta">
							<div class="pod-event-head">
								<span class="pod-event-type" class:status-warn={isWarn} class:status-muted={!isWarn}>{evType}</span>
								<span class="pod-event-sep" aria-hidden="true">·</span>
								<span class="pod-event-reason" class:pod-event-reason-warn={isWarn}>{row.reason}</span>
							</div>
							<div class="pod-event-sub">
								<span class="pod-event-age tabular-num" title={row.timestamp}>{formatAge(row.timestamp)}</span>
								<span class="pod-event-sep" aria-hidden="true">·</span>
								<span class="pod-event-source" title={row.instance}>{row.source}</span>
								{#if row.count > 1}
									<span class="pod-event-sep" aria-hidden="true">·</span>
									<span class="pod-event-count tabular-num" title={tr(loc, `Повторов: ${row.count}`, `Count: ${row.count}`)}>×{row.count}</span>
								{/if}
							</div>
						</div>
						<div class="pod-event-body">
							<p class="pod-event-message">{row.message}</p>
							{#if container && onOpenLogs}
								{@const availability = currentLogAvailability(resource, container, loc)}
								{@const prevAvailability = previousLogAvailability(resource, container, loc)}
								<div class="pod-event-actions">
									<button
										type="button"
										class="hdr-btn"
										disabled={!availability.available}
										title={availability.reason || tr(loc, `Текущие логи ${container}`, `Current logs ${container}`)}
										onclick={() => onOpenLogs?.(container)}
									>{tr(loc, 'Логи', 'Logs')}: {container}</button>
									{#if prevAvailability.available}
										<button
											type="button"
											class="hdr-btn"
											title={tr(loc, `Предыдущие логи ${container}: ${prevAvailability.reason}`, `Previous logs ${container}: ${prevAvailability.reason}`)}
											onclick={() => onOpenLogs?.(container, 'previous')}
										>{tr(loc, 'Предыдущие логи', 'Previous logs')}: {container}</button>
									{/if}
								</div>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
		{:else}
			<div class="detail-section events-table">
				<table class="res-table">
					<thead>
						<tr>
							<th style="width: 80px;">{tr(loc, 'Тип', 'Type')}</th>
							<th style="width: 140px;">{tr(loc, 'Причина', 'Reason')}</th>
							<th>{tr(loc, 'Число', 'Count')}</th>
							<th style="width: 90px;">{tr(loc, 'Возраст', 'Age')}</th>
							<th style="width: 130px;">{tr(loc, 'Источник', 'Source')}</th>
							<th>{tr(loc, 'Сообщение', 'Message')}</th>
						</tr>
					</thead>
					<tbody>
						{#each visibleRows as row (row.event.metadata.uid || row.event.metadata.name)}
							{@const ev = row.event}
							{@const isWarn = row.type === 'Warning'}
							{@const container = eventContainer(resource, ev)}
							<tr class="res-row">
								<td class={isWarn ? 'status-warn' : 'status-muted'} style="font-weight: 500;">
									{row.type}
								</td>
								<td style="font-weight: 500; color: var(--text-bright);">
									{row.reason}
								</td>
								<td class="tabular-num">{row.count}</td>
								<td class="tabular-num" title={row.timestamp}>
									{formatAge(row.timestamp)}
								</td>
								<td title={row.instance} style="color: var(--text-dim); font-size: 11.5px;">
									{row.source}
								</td>
								<td style="white-space: normal; line-height: 1.4; color: var(--text-bright);">
									{row.message}
									{#if container && onOpenLogs}
										{@const availability = currentLogAvailability(resource, container, loc)}
										{@const prevAvailability = previousLogAvailability(resource, container, loc)}
										<div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:4px;">
											<button type="button" class="hdr-btn" disabled={!availability.available} title={availability.reason || tr(loc, `Текущие логи ${container}`, `Current logs ${container}`)} onclick={() => onOpenLogs?.(container)}>{tr(loc, 'Логи', 'Logs')}: {container}</button>
											{#if prevAvailability.available}
												<button type="button" class="hdr-btn" title={tr(loc, `Предыдущие логи ${container}: ${prevAvailability.reason}`, `Previous logs ${container}: ${prevAvailability.reason}`)} onclick={() => onOpenLogs?.(container, 'previous')}>{tr(loc, 'Предыдущие логи', 'Previous logs')}: {container}</button>
											{/if}
										</div>
									{/if}
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	{/if}
</div>

<style>
	.events-toolbar,
	.events-no-results {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px 12px;
		padding-block: 8px;
		color: var(--text-muted);
		font-size: 12px;
	}

	.events-toolbar {
		border-bottom: 1px solid var(--border-subtle);
	}

	.events-search {
		flex: 1 1 200px;
		min-width: 0;
		max-width: 340px;
		height: 28px;
		padding: 0 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text);
		background: var(--bg-card);
	}

	.events-group {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		cursor: pointer;
	}

	.events-toolbar :is(input, button):focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.events-table { overflow-x: auto; }
	.events-table table { min-width: 680px; }

	.events-console {
		padding: 16px 16px 24px;
		gap: 0;
		min-width: 0;
		overflow-x: hidden;
	}

	.events-console .events-header {
		flex-shrink: 0;
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
		flex-wrap: wrap;
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.events-heading {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
		text-transform: none;
		letter-spacing: normal;
	}

	.events-refresh {
		background: transparent;
		border-color: transparent;
		color: var(--text-muted);
		padding: 0 8px;
		transition: background-color 0.12s ease, border-color 0.12s ease, color 0.12s ease;
	}

	.events-refresh:hover:not(:disabled) {
		background: var(--bg-hover);
		border-color: var(--border-subtle);
		color: var(--text-bright);
	}

	.events-console .hdr-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.events-refresh:focus-visible {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.events-console .hdr-btn:disabled {
		opacity: 0.45;
		cursor: not-allowed;
	}

	.events-refresh:disabled {
		cursor: default;
	}

	.events-refresh:disabled:hover {
		background: transparent;
		border-color: transparent;
		color: var(--text-muted);
	}

	.events-console .events-loading {
		flex-shrink: 0;
		padding: 28px 0;
		text-align: center;
		color: var(--text-muted);
		font-size: 12.5px;
	}

	.events-console .events-error {
		flex-shrink: 0;
		margin-top: 12px;
		border: 0;
		border-left: 3px solid var(--status-error);
		border-radius: var(--radius-sm);
	}

	.events-console .events-empty {
		flex-shrink: 0;
		padding: 32px 0;
	}

	.pod-events-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		flex-shrink: 0;
		min-width: 0;
	}

	.pod-event-row {
		display: grid;
		grid-template-columns: minmax(170px, 220px) minmax(0, 1fr);
		gap: 6px 20px;
		align-items: start;
		padding: 12px 0 12px 10px;
		border-bottom: 1px solid var(--border-subtle);
		border-left: 2px solid transparent;
		min-width: 0;
	}

	.pod-event-row.pod-event-warning {
		border-left-color: var(--status-warn);
	}

	.pod-event-row:last-child {
		border-bottom: 0;
	}

	.pod-event-meta {
		display: flex;
		flex-direction: column;
		gap: 3px;
		min-width: 0;
	}

	.pod-event-head,
	.pod-event-sub {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 2px 6px;
		min-width: 0;
	}

	.pod-event-type {
		font-size: 12px;
		font-weight: 500;
		white-space: nowrap;
	}

	.pod-event-type.status-warn {
		color: var(--status-warn);
		font-weight: 600;
	}

	.pod-event-type.status-muted {
		color: var(--text-muted);
	}

	.pod-event-sep {
		color: var(--text-dim);
		font-size: 11.5px;
		user-select: none;
	}

	.pod-event-reason {
		font-size: 12.5px;
		font-weight: 500;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.pod-event-reason-warn {
		font-weight: 600;
	}

	.pod-event-sub {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.pod-event-source {
		font-family: var(--font-mono);
		color: var(--text-dim);
		overflow-wrap: anywhere;
	}

	.pod-event-count {
		color: var(--text-muted);
		font-weight: 500;
	}

	.pod-event-body {
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.pod-event-message {
		margin: 0;
		font-size: 13px;
		line-height: 1.45;
		color: var(--text-bright);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		user-select: text;
	}

	.pod-event-actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}

	.pod-event-actions .hdr-btn:disabled:hover {
		background: var(--bg-card);
		color: var(--text);
	}

	@media (max-width: 680px) {
		.pod-event-row {
			grid-template-columns: minmax(0, 1fr);
			gap: 6px;
		}

		.pod-event-meta {
			flex-direction: row;
			flex-wrap: wrap;
			align-items: baseline;
			gap: 4px 10px;
		}
	}
</style>
