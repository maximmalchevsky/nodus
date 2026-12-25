<script lang="ts">
	import { onMount } from 'svelte';
	import { RefreshCw, Search, X } from '@lucide/svelte';
	import {
		auditErrorMessage,
		filterAuditEntries,
		formatAuditOutcome,
		formatAuditTarget,
		getClusterAudit,
		type AuditEntry,
		type AuditOutcome
	} from '../../api/audit';
	import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '../../stores/clusters';
	import { localeStore, tr } from '../../i18n';

	interface Props {
		clusterId: string;
	}

	let { clusterId }: Props = $props();
	let loc = $derived($localeStore);

	let entries = $state<AuditEntry[]>([]);
	let loading = $state(true);
	let loadedOnce = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? auditErrorMessage(rawError, loc) : '');

	let searchQuery = $state('');
	let outcomeFilter = $state<'all' | AuditOutcome>('all');

	let filteredEntries = $derived(
		filterAuditEntries(entries, { query: searchQuery, outcome: outcomeFilter })
	);
	let hasActiveFilters = $derived(Boolean(searchQuery.trim()) || outcomeFilter !== 'all');

	let controller: AbortController | undefined;
	let disposed = false;

	async function refresh() {
		if (disposed || !clusterId) return;
		controller?.abort();
		const req = new AbortController();
		controller = req;
		loading = true;
		rawError = null;
		try {
			const items = await getClusterAudit(clusterId, req.signal);
			if (!req.signal.aborted) {
				entries = items;
				loadedOnce = true;
			}
		} catch (err) {
			if (!req.signal.aborted) {
				rawError = err;
			}
		} finally {
			if (!req.signal.aborted) {
				loading = false;
			}
		}
	}

	function clearFilters() {
		searchQuery = '';
		outcomeFilter = 'all';
	}

	function formatTime(ms: number): string {
		if (!ms || !Number.isFinite(ms)) return '—';
		try {
			return new Date(ms).toLocaleString(loc === 'en' ? 'en-US' : 'ru-RU');
		} catch {
			return '—';
		}
	}

	function isoTime(ms: number): string | undefined {
		if (!ms || !Number.isFinite(ms)) return undefined;
		try {
			return new Date(ms).toISOString();
		} catch {
			return undefined;
		}
	}

	onMount(() => {
		activeClusterId.set(clusterId);
		activeResourceCount.set(null);
		isCurrentResourceClusterScoped.set(true);
		void refresh();
		return () => {
			disposed = true;
			controller?.abort();
		};
	});
</script>

<section class="audit-page" aria-labelledby="audit-title">
	<header class="page-header">
		<div class="page-header-row">
			<div class="page-title-wrap">
				<h1 id="audit-title" class="page-title">
					{tr(loc, 'Журнал действий Nodus', 'Nodus action journal')}
				</h1>
				{#if loadedOnce && !errorMessage}
					<span class="page-count-badge tabular-num">
						{hasActiveFilters ? `${filteredEntries.length}/${entries.length}` : entries.length}
					</span>
				{/if}
			</div>
			<button class="hdr-btn hdr-btn-quiet" type="button" onclick={refresh} disabled={loading}>
				<RefreshCw size={14} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{tr(loc, 'Обновить', 'Refresh')}</span>
			</button>
		</div>
		<p class="hint">
			{tr(
				loc,
				'Локальная история действий, отправленных через этот экземпляр Nodus (последние 500 записей на кластер). Изменения, выполненные вне Nodus (kubectl, CI/CD, контроллеры), здесь не отображаются.',
				'Local history of actions submitted through this Nodus instance (last 500 entries per cluster). External Kubernetes changes (kubectl, CI/CD, controllers) are not shown here.'
			)}
		</p>
		<p class="hint subtle">
			{tr(
				loc,
				'Сохраняются только время, действие, тип, namespace, имя и исход. Dry-run, YAML, секреты и тексты ошибок не записываются.',
				'Only time, action, resource, namespace, name, and outcome are stored. Dry-runs, YAML, secrets, and raw errors are never recorded.'
			)}
		</p>
	</header>

	<div class="audit-toolbar" role="search" aria-label={tr(loc, 'Фильтр журнала действий', 'Filter action journal')}>
		<label class="audit-search-field">
			<Search size={13} class="audit-search-icon" aria-hidden="true" />
			<span class="sr-only">{tr(loc, 'Поиск по журналу', 'Search journal')}</span>
			<input
				type="text"
				bind:value={searchQuery}
				placeholder={tr(loc, 'Фильтр по действию, ресурсу, namespace, имени…', 'Filter by action, resource, namespace, name…')}
				aria-label={tr(loc, 'Фильтр по действию, ресурсу, namespace, имени', 'Filter by action, resource, namespace, name')}
			/>
			{#if searchQuery}
				<button
					type="button"
					class="audit-clear-input"
					onclick={() => (searchQuery = '')}
					aria-label={tr(loc, 'Очистить фильтр', 'Clear filter')}
				>
					<X size={12} aria-hidden="true" />
				</button>
			{/if}
		</label>

		<label class="audit-outcome-field">
			<span class="audit-filter-label">{tr(loc, 'Исход', 'Outcome')}</span>
			<select
				value={outcomeFilter}
				onchange={(e) => {
					const val = (e.currentTarget as HTMLSelectElement).value;
					outcomeFilter = val === 'accepted' || val === 'failed' || val === 'unknown' ? val : 'all';
				}}
				aria-label={tr(loc, 'Фильтр по исходу', 'Filter by outcome')}
			>
				<option value="all">{tr(loc, 'Все', 'All')}</option>
				<option value="accepted">{tr(loc, 'Принято', 'Accepted')}</option>
				<option value="failed">{tr(loc, 'Ошибка', 'Failed')}</option>
				<option value="unknown">{tr(loc, 'Неизвестно', 'Unknown')}</option>
			</select>
		</label>

		{#if hasActiveFilters}
			<button type="button" class="hdr-btn hdr-btn-quiet" onclick={clearFilters}>
				{tr(loc, 'Сбросить', 'Reset')}
			</button>
		{/if}
	</div>

	{#if errorMessage}
		<p class="message error" role="alert">{errorMessage}</p>
	{/if}

	{#if loading && !loadedOnce}
		<p class="message" role="status">{tr(loc, 'Загружаем журнал действий…', 'Loading action journal…')}</p>
	{:else if !errorMessage && entries.length === 0}
		<p class="message" role="status">
			{tr(
				loc,
				'Локальный журнал пока пуст. Записи появятся после выполнения действий изменения ресурсов в Nodus.',
				'The local journal is empty. Entries will appear after running resource-changing actions in Nodus.'
			)}
		</p>
	{:else if !errorMessage && filteredEntries.length === 0}
		<p class="message" role="status">
			{tr(loc, 'По текущему фильтру записи не найдены.', 'No entries match the current filter.')}
		</p>
	{/if}

	{#if filteredEntries.length > 0}
		<div class="table-container">
			<table class="res-table audit-table" aria-label={tr(loc, 'Локальный журнал действий Nodus', 'Local Nodus action journal')}>
				<thead>
					<tr>
						<th scope="col">{tr(loc, 'Время', 'Time')}</th>
						<th scope="col">{tr(loc, 'Действие', 'Action')}</th>
						<th scope="col">{tr(loc, 'Ресурс', 'Resource')}</th>
						<th scope="col">{tr(loc, 'Цель', 'Target')}</th>
						<th scope="col">{tr(loc, 'Исход', 'Outcome')}</th>
						<th scope="col">{tr(loc, 'HTTP', 'HTTP')}</th>
					</tr>
				</thead>
				<tbody>
					{#each filteredEntries as entry, idx (`${entry.timestamp}-${entry.action}-${entry.resource}-${entry.namespace}-${entry.name}-${entry.status}-${idx}`)}
						<tr>
							<td class="tabular-num audit-time">
								<time datetime={isoTime(entry.timestamp)}>{formatTime(entry.timestamp)}</time>
							</td>
							<td class="mono audit-action">{entry.action}</td>
							<td class="mono">{entry.resource || '—'}</td>
							<td class="mono audit-target">{formatAuditTarget(entry)}</td>
							<td>
								<span class="outcome-badge outcome-{entry.outcome}">
									{formatAuditOutcome(entry.outcome, loc)}
								</span>
							</td>
							<td class="tabular-num mono">{entry.status > 0 ? entry.status : '—'}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</section>

<style>
	.audit-page {
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 14px 16px 20px;
		min-width: 0;
	}

	.page-header {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.page-header-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}

	.page-title-wrap {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}

	.page-title {
		margin: 0;
		font-size: 15px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.page-count-badge {
		display: inline-flex;
		align-items: center;
		padding: 1px 6px;
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
		border: 1px solid var(--border-subtle);
		font-family: var(--font-mono);
		font-size: 11px;
		color: var(--text-muted);
	}

	.hint {
		margin: 0;
		font-size: 12px;
		line-height: 1.4;
		color: var(--text-muted);
	}

	.hint.subtle {
		font-size: 11.5px;
		color: var(--text-dim);
	}

	.audit-toolbar {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}

	.audit-search-field {
		position: relative;
		display: inline-flex;
		align-items: center;
		flex: 1 1 240px;
		max-width: 420px;
		height: 30px;
		padding: 0 6px 0 8px;
		gap: 6px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-muted);
	}

	.audit-search-field:focus-within {
		border-color: var(--focus-color);
		box-shadow: 0 0 0 2px var(--focus-ring);
	}

	.audit-search-field input {
		flex: 1;
		min-width: 0;
		border: 0;
		background: transparent;
		color: var(--text-bright);
		font-size: 12px;
		outline: none;
	}

	.audit-clear-input {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 18px;
		height: 18px;
		padding: 0;
		border: 0;
		border-radius: var(--radius-xs);
		background: transparent;
		color: var(--text-dim);
		cursor: pointer;
	}

	.audit-clear-input:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.audit-outcome-field {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		height: 30px;
		padding: 0 8px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
	}

	.audit-filter-label {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.audit-outcome-field select {
		border: 0;
		background: transparent;
		color: var(--text-bright);
		font-size: 12px;
		outline: none;
		cursor: pointer;
	}

	.audit-outcome-field:focus-within {
		border-color: var(--focus-color);
		box-shadow: 0 0 0 2px var(--focus-ring);
	}

	.message {
		margin: 0;
		padding: 10px 12px;
		border-radius: var(--radius-sm);
		border: 1px solid var(--border-subtle);
		background: var(--bg-subtle);
		font-size: 12.5px;
		color: var(--text-muted);
	}

	.message.error {
		border-color: var(--color-danger);
		background: var(--badge-danger-bg);
		color: var(--color-danger);
	}

	.table-container {
		overflow-x: auto;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-sm);
		background: var(--bg-card);
	}

	.audit-table {
		width: 100%;
		border-collapse: collapse;
		font-size: 12px;
	}

	.audit-table th,
	.audit-table td {
		padding: 6px 10px;
		text-align: left;
		border-bottom: 1px solid var(--border-subtle);
		vertical-align: middle;
	}

	.audit-table th {
		font-size: 11px;
		font-weight: 600;
		color: var(--text-muted);
		background: var(--bg-subtle);
		white-space: nowrap;
	}

	.audit-table tbody tr:last-child td {
		border-bottom: 0;
	}

	.audit-table tbody tr:hover td {
		background: var(--bg-hover);
	}

	.audit-time,
	.audit-action {
		white-space: nowrap;
	}

	.audit-target {
		max-width: 340px;
		overflow-wrap: anywhere;
	}

	.outcome-badge {
		display: inline-flex;
		align-items: center;
		padding: 1px 7px;
		border-radius: var(--radius-xs);
		font-size: 11px;
		font-weight: 600;
		white-space: nowrap;
	}

	.outcome-accepted {
		background: var(--badge-success-bg);
		color: var(--color-success);
	}

	.outcome-failed {
		background: var(--badge-danger-bg);
		color: var(--color-danger);
	}

	.outcome-unknown {
		background: var(--badge-warning-bg);
		color: var(--color-warning);
	}

	.mono {
		font-family: var(--font-mono);
	}

	.tabular-num {
		font-variant-numeric: tabular-nums;
	}

	:global(.spinning) {
		animation: audit-spin 0.9s linear infinite;
	}

	@keyframes audit-spin {
		to {
			transform: rotate(360deg);
		}
	}
</style>
