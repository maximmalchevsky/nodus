<script module lang="ts">
	export interface ResourceTableView {
		searchQuery: string;
		sortColumn: string;
		sortDirection: 'asc' | 'desc';
		hiddenColumns: Record<string, boolean>;
		scrollTop: number;
		scrollLeft: number;
		focusedRow: string;
	}
</script>

<script lang="ts">
	import { tick, untrack } from 'svelte';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { calculatePodReason, getSchema, type ResourceSummary } from '../../resources/schemaRegistry';
	import { SlidersHorizontal, RefreshCw, Search, X } from '@lucide/svelte';

	interface Props {
		items: RawResource[];
		kind?: ResourceKind;
		presentation?: Pick<import('../../resources/schemaRegistry').ResourceSchema, 'displayName' | 'scope' | 'columns' | 'getSummary'>;
		loading?: boolean;
		selectionEnabled?: boolean;
		initialView?: ResourceTableView;
		onSelect: (item: RawResource, view: ResourceTableView) => void;
		onRefresh?: () => void;
		onCreate?: () => void;
	}

	let {
		items = [],
		kind,
		presentation,
		loading = false,
		selectionEnabled = true,
		initialView,
		onSelect,
		onRefresh,
		onCreate
	}: Props = $props();

	let schema = $derived(presentation || getSchema(kind!));
	let podsTable = $derived(kind === 'pods' && !presentation);

	const savedView = untrack(() => initialView);
	let searchQuery = $state(savedView?.searchQuery ?? '');
	let sortColId = $state(savedView?.sortColumn ?? 'name');
	let sortDirection = $state<'asc' | 'desc'>(savedView?.sortDirection ?? 'asc');
	let colSettingsOpen = $state(false);
	let tableContainer = $state<HTMLDivElement>();
	let searchInput = $state<HTMLInputElement>();
	let restoredView = false;
	let hadActiveSearch = false;
	let searchAnnouncement = $state('');

	const MONO_MUTED_COLS = new Set(['node', 'version', 'storageClass', 'volume', 'claim', 'schedule', 'roles']);
	const MONO_COLS = new Set(['clusterIP', 'externalIP', 'address', 'hosts', 'ports', 'podSelector', 'capacity']);
	const TIME_COLS = new Set(['age', 'lastRestart', 'lastSeen', 'lastSchedule', 'duration']);
	const TABULAR_COLS = new Set(['age', 'ready', 'lastRestart', 'lastSeen', 'lastSchedule', 'duration', 'completions', 'capacity']);

	let hiddenCols = $state<Record<string, boolean>>({
		...Object.fromEntries(untrack(() => schema.columns.map(c => [c.id, c.defaultVisible === false]))),
		...savedView?.hiddenColumns
	});
	let presentationColumns = '';
	$effect(() => {
		if (!presentation) return;
		const signature = JSON.stringify(presentation.columns.map(c => [c.id, c.defaultVisible]));
		if (signature !== presentationColumns) {
			presentationColumns = signature;
			hiddenCols = Object.fromEntries(presentation.columns.map(c => [c.id, c.defaultVisible === false]));
			sortColId = 'name';
			colSettingsOpen = false;
		}
	});

	$effect(() => {
		if (!savedView || restoredView || loading) return;
		restoredView = true;
		void tick().then(() => {
			if (!tableContainer?.isConnected) return;
			tableContainer.scrollTop = savedView.scrollTop;
			tableContainer.scrollLeft = savedView.scrollLeft;
			const row = Array.from(tableContainer.querySelectorAll<HTMLTableRowElement>('tr[data-resource-row]'))
				.find(row => row.dataset.resourceRow === savedView.focusedRow);
			(row ?? searchInput)?.focus({ preventScroll: true });
		});
	});

	function rowKey(item: RawResource) {
		return item.metadata.uid || `${item.metadata.namespace}/${item.metadata.name}`;
	}

	function isEmptyCell(val: string | number): boolean {
		return val === '—' || val === '<none>';
	}

	function resourceCellClass(colId: string, val: string | number): string {
		if (colId === 'name' || colId === 'status') return '';
		const empty = isEmptyCell(val);
		if (colId === 'namespace' || MONO_MUTED_COLS.has(colId)) {
			return empty ? 'res-col-mono res-col-muted res-cell-empty' : 'res-col-mono res-col-muted';
		}
		if (MONO_COLS.has(colId)) {
			return empty ? 'res-col-mono res-cell-empty' : 'res-col-mono';
		}
		if (colId === 'restarts') {
			return typeof val === 'number' && val > 0 ? 'res-col-emphasis' : 'res-col-muted';
		}
		if (TIME_COLS.has(colId)) {
			return empty ? 'res-col-muted res-cell-empty' : 'res-col-muted';
		}
		if (colId === 'reason') {
			return empty || val === 'Completed' ? 'res-cell-empty' : 'res-col-emphasis';
		}
		return empty ? 'res-cell-empty' : '';
	}

	function clearSearch() {
		searchQuery = '';
		searchInput?.focus({ preventScroll: true });
	}

	function handleSearchKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && searchQuery) {
			e.preventDefault();
			e.stopPropagation();
			clearSearch();
		}
	}

	function selectRow(item: RawResource) {
		if (!selectionEnabled) return;
		onSelect(item, {
			searchQuery,
			sortColumn: sortColId,
			sortDirection,
			hiddenColumns: { ...hiddenCols },
			scrollTop: tableContainer?.scrollTop ?? 0,
			scrollLeft: tableContainer?.scrollLeft ?? 0,
			focusedRow: rowKey(item)
		});
	}

	function toggleColVisibility(colId: string) {
		hiddenCols = {
			...hiddenCols,
			[colId]: !hiddenCols[colId]
		};
	}

	function handleSort(colId: string) {
		if (sortColId === colId) {
			sortDirection = sortDirection === 'asc' ? 'desc' : 'asc';
		} else {
			sortColId = colId;
			sortDirection = 'asc';
		}
	}

	let summary = $derived.by<ResourceSummary>(() => {
		try {
			return schema.getSummary(items);
		} catch {
			return { text: `${items.length} items` };
		}
	});

	let trimmedSearch = $derived(searchQuery.trim());
	let hasSearch = $derived(trimmedSearch.length > 0);

	let filteredItems = $derived.by(() => {
		let list = items;
		if (trimmedSearch) {
			const q = trimmedSearch.toLowerCase();
			list = list.filter((item) => {
				const name = (item.metadata.name || '').toLowerCase();
				const ns = (item.metadata.namespace || '').toLowerCase();
				return name.includes(q) || ns.includes(q);
			});
		}

		const activeCol = schema.columns.find((c) => c.id === sortColId) || schema.columns[0];

		return [...list].sort((a, b) => {
			let valA = activeCol ? activeCol.accessor(a) : '';
			let valB = activeCol ? activeCol.accessor(b) : '';

			if (typeof valA === 'string') valA = valA.toLowerCase();
			if (typeof valB === 'string') valB = valB.toLowerCase();

			if (valA < valB) return sortDirection === 'asc' ? -1 : 1;
			if (valA > valB) return sortDirection === 'asc' ? 1 : -1;
			return 0;
		});
	});

	$effect(() => {
		if (trimmedSearch) {
			hadActiveSearch = true;
			searchAnnouncement =
				filteredItems.length === 0
					? `Нет совпадений по фильтру «${trimmedSearch}»`
					: `Показано ${filteredItems.length} из ${items.length}`;
		} else if (hadActiveSearch) {
			hadActiveSearch = false;
			searchAnnouncement = `Фильтр сброшен, показано ${items.length}`;
		} else {
			searchAnnouncement = '';
		}
	});
</script>

<div class="res-view" style="display:flex; flex-direction:column; flex:1; height:100%; min-height:0; overflow:hidden;">
	<!-- Page Header with Aptakube toolbar -->
	<div class="page-header">
		<div class="page-header-row">
			<div class="page-title-wrap">
				<h1 class="page-title">{schema.displayName}</h1>
				<span
					class="page-count-badge tabular-num"
					aria-label={hasSearch
						? `Показано ${filteredItems.length} из ${items.length}`
						: `Всего объектов: ${items.length}`}
					title={hasSearch
						? `Показано ${filteredItems.length} из ${items.length}`
						: `Всего объектов: ${items.length}`}
				>
					{hasSearch ? `${filteredItems.length}/${items.length}` : items.length}
				</span>
			</div>

			<div class="page-actions-bar">
				{#if onCreate}
					<button class="hdr-btn" type="button" onclick={onCreate}>Создать из YAML</button>
				{/if}
				<!-- Search filter -->
				<div class="search-filter-box">
					<Search size={14} style="color:var(--text-muted); margin-right:6px; flex-shrink:0;" aria-hidden="true" />
					<input
						type="search"
						id="res-search-input"
						placeholder={schema.scope === 'Namespaced' ? 'Имя или namespace' : 'Фильтр по имени...'}
						aria-label="Фильтр таблицы"
						bind:this={searchInput}
						bind:value={searchQuery}
						onkeydown={handleSearchKeydown}
					/>
					{#if searchQuery}
						<button
							class="btn-ghost"
							type="button"
							aria-label="Очистить фильтр"
							title="Очистить фильтр"
							style="padding:0 2px; cursor:pointer;"
							onclick={clearSearch}
						>
							<X size={12} />
						</button>
					{/if}
				</div>

				<!-- Columns config popover -->
				<div style="position:relative;">
					<button
						class="hdr-btn hdr-btn-quiet"
						type="button"
						id="btn-col-settings"
						aria-label="Настройки колонок"
						aria-haspopup="true"
						aria-expanded={colSettingsOpen}
						onclick={() => (colSettingsOpen = !colSettingsOpen)}
					>
						<SlidersHorizontal size={13} />
						<span>Колонки</span>
					</button>

					{#if colSettingsOpen}
						<div class="popover-menu open">
							<div class="popover-header">Отображение колонок</div>
							{#each schema.columns as col (col.id)}
								<label class="pop-col-item">
									<input
										type="checkbox"
										checked={!hiddenCols[col.id]}
										onchange={() => toggleColVisibility(col.id)}
									/>
									<span>{col.header}</span>
								</label>
							{/each}
						</div>
					{/if}
				</div>

				<!-- Refresh button -->
				{#if onRefresh}
					<button
						class="hdr-btn hdr-btn-quiet"
						type="button"
						onclick={onRefresh}
						disabled={loading}
						title="Обновить список"
					>
						<RefreshCw size={13} class={loading ? 'spinning' : ''} />
						<span>Обновить</span>
					</button>
				{/if}
			</div>
		</div>

		<!-- Summary line -->
		{#if summary.text || summary.attention || schema.scope === 'Cluster'}
			<div class="page-summary-line">
				{#if summary.text}
					<span class:page-summary-alert={summary.alert}>{summary.text}</span>
				{/if}
				{#if summary.attention}
					{#if summary.text}<span class="page-summary-sep" aria-hidden="true">·</span>{/if}
					<span class="resource-summary-attention" class:status-warn={summary.attentionTone === 'warn'}>{summary.attention}</span>
				{/if}
				{#if schema.scope === 'Cluster'}
					{#if summary.text || summary.attention}<span class="page-summary-sep" aria-hidden="true">·</span>{/if}
					<span class="page-summary-scope">Cluster-scoped</span>
				{/if}
			</div>
		{/if}
	</div>

	<div class="sr-only" role="status" aria-live="polite">{searchAnnouncement}</div>

	<!-- Table content -->
	<div class="table-container" bind:this={tableContainer}>
		{#if loading && items.length === 0}
			<div class="res-table-state res-table-loading" role="status" aria-live="polite">
				<RefreshCw size={13} class="spinning res-state-icon" aria-hidden="true" />
				<span>Загрузка {schema.displayName}...</span>
			</div>
		{:else if items.length === 0}
			<div class="res-table-state res-table-empty">
				<div class="res-state-title">Нет объектов {schema.displayName}</div>
				<div class="res-state-desc">
					{schema.scope === 'Cluster'
						? 'В кластере нет ресурсов этого типа.'
						: 'В выбранной области видимости нет ресурсов.'}
				</div>
			</div>
		{:else if filteredItems.length === 0}
			<div class="res-table-state res-table-no-match">
				<div class="res-state-desc">
					Нет совпадений по фильтру «<span class="res-state-query">{trimmedSearch}</span>».
				</div>
				<div class="res-state-actions">
					<button
						type="button"
						class="hdr-btn res-state-reset"
						onclick={clearSearch}
					>
						Сбросить фильтр
					</button>
				</div>
			</div>
		{:else}
			<table class="res-table" aria-label={`Таблица ${schema.displayName}`}>
				<thead>
					<tr>
						{#each schema.columns as col (col.id)}
							{#if !hiddenCols[col.id]}
								<th
									class:sorted-asc={sortColId === col.id && sortDirection === 'asc'}
									class:sorted-desc={sortColId === col.id && sortDirection === 'desc'}
									aria-sort={sortColId === col.id ? sortDirection === 'asc' ? 'ascending' : 'descending' : undefined}
									scope="col"
									style={col.align === 'right' ? 'text-align: right;' : ''}
								>
									<button class="column-sort" type="button" onclick={() => handleSort(col.id)}>{col.header}</button>
								</th>
							{/if}
						{/each}
					</tr>
				</thead>
				<tbody>
					{#each filteredItems as item (rowKey(item))}
						<tr class="res-row" data-resource-row={rowKey(item)} style={selectionEnabled ? '' : 'cursor:default;'} tabindex={selectionEnabled ? 0 : -1} onclick={() => selectRow(item)} onkeydown={e => { if (selectionEnabled && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); selectRow(item); } }}>
							{#each schema.columns as col (col.id)}
								{#if !hiddenCols[col.id]}
									{@const val = col.accessor(item)}
									{@const cellClass = [col.renderClass ? col.renderClass(item) : '', resourceCellClass(col.id, val)].filter(Boolean).join(' ')}
									<td
										class={cellClass}
										style={col.align === 'right' ? 'text-align: right;' : ''}
									>
										{#if col.id === 'name'}
											<span class:res-link={selectionEnabled}>{val}</span>
										{:else if podsTable && col.id === 'status'}
											{@const reason = hiddenCols.reason ? calculatePodReason(item) : '—'}
											<span class="resource-status-value">{val}</span>
											{#if reason !== '—' && reason !== val && reason !== 'Completed' && reason !== 'Error'}
												<span class="resource-status-reason" title={reason}>{reason}</span>
											{/if}
										{:else}
											<span class:tabular-num={typeof val === 'number' || TABULAR_COLS.has(col.id)}>
												{val}
											</span>
										{/if}
									</td>
								{/if}
							{/each}
						</tr>
					{/each}
				</tbody>
			</table>
		{/if}
	</div>
</div>

<style>
	.column-sort {
		background: none;
		border: 0;
		padding: 0;
		color: inherit;
		font: inherit;
		cursor: pointer;
	}
</style>
