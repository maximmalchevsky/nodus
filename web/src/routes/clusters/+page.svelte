<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { Plus, RefreshCw, Search, ShieldAlert, Trash2, X } from '@lucide/svelte';
	import {
		clustersStore,
		clustersLoading,
		clustersError,
		loadClusters,
		deleteCluster,
		activeClusterId
	} from '../../lib/stores/clusters';
	import type { ClusterSummary } from '../../lib/api/types';
	import ErrorState from '../../lib/components/common/ErrorState.svelte';
	import Modal from '../../lib/components/common/Modal.svelte';
	import { localeStore, t, tr } from '../../lib/i18n';

	let clusterToDelete = $state<ClusterSummary | null>(null);
	let isDeleting = $state(false);
	let deleteError = $state('');
	let filterQuery = $state('');
	let filterInput = $state<HTMLInputElement | null>(null);
	let loc = $derived($localeStore);

	let statuses = $derived<Record<string, { label: string; className: string }>>({
		connected: { label: t(loc, 'statusConnected'), className: 'status-running' },
		unreachable: { label: t(loc, 'statusUnreachable'), className: 'status-error' },
		'tls-error': { label: t(loc, 'statusTlsError'), className: 'status-error' },
		unauthorized: { label: t(loc, 'statusUnauthorized'), className: 'status-warn' },
		unknown: { label: tr(loc, 'Не проверен', 'Unverified'), className: 'status-muted' }
	});

	let insecureCount = $derived($clustersStore.filter((c) => c.insecureTLS).length);
	let normalizedFilter = $derived(filterQuery.trim().toLowerCase());
	let filteredClusters = $derived.by(() => {
		if (!normalizedFilter) return $clustersStore;
		const tokens = normalizedFilter.split(/\s+/).filter(Boolean);
		return $clustersStore.filter((c) => {
			const hay = [
				c.displayName,
				c.context,
				c.version,
				c.server,
				!c.displayName && !c.context ? c.id : ''
			]
				.filter(Boolean)
				.join(' ')
				.toLowerCase();
			return tokens.every((tok) => hay.includes(tok));
		});
	});

	onMount(() => {
		loadClusters();
		activeClusterId.set(null);
	});

	function clusterLabel(cluster: ClusterSummary): string {
		return cluster.displayName || cluster.context || cluster.id;
	}

	function clearFilter() {
		filterQuery = '';
		filterInput?.focus();
	}

	function handleFilterKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape' && filterQuery) {
			event.preventDefault();
			filterQuery = '';
		}
	}

	function requestDelete(cluster: ClusterSummary) {
		deleteError = '';
		clusterToDelete = cluster;
	}

	async function confirmDelete() {
		if (!clusterToDelete || isDeleting) return;
		isDeleting = true;
		deleteError = '';
		try {
			if (await deleteCluster(clusterToDelete.id)) {
				clusterToDelete = null;
			} else {
				deleteError = tr(loc, 'Не удалось удалить подключение.', 'Failed to delete connection.');
			}
		} finally {
			isDeleting = false;
		}
	}
</script>

<div class="clusters-scroll clusters-page">
	<header class="page-header-row connections-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{t(loc, 'connections')}</h1>
			{#if $clustersStore.length > 0}
				<span class="page-count-badge tabular-num">
					{normalizedFilter ? `${filteredClusters.length} / ${$clustersStore.length}` : $clustersStore.length}
				</span>
				{#if insecureCount > 0}
					<span class="page-summary-sep" aria-hidden="true">·</span>
					<span
						class="clusters-insecure-summary tabular-num"
						title={tr(
							loc,
							'Есть подключения с отключённой проверкой CA-сертификата',
							'Some connections disable CA certificate verification'
						)}
					>
						<ShieldAlert size={12} aria-hidden="true" />
						<span>{insecureCount} {tr(loc, 'без TLS-проверки', 'insecure TLS')}</span>
					</span>
				{/if}
			{/if}
		</div>
		<div class="clusters-header-actions">
			<a href="/rbac" class="hdr-btn hdr-btn-quiet">{tr(loc, 'Конструктор RBAC', 'RBAC builder')}</a>
			{#if $clustersStore.length > 0}
				<a href="/fleet" class="hdr-btn hdr-btn-quiet">{tr(loc, 'Все кластеры', 'Fleet')}</a>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					disabled={$clustersLoading}
					aria-label={t(loc, 'refreshList')}
					title={t(loc, 'refreshList')}
					onclick={() => void loadClusters()}
				>
					<RefreshCw size={13} class={$clustersLoading ? 'spinning' : ''} aria-hidden="true" />
					<span>{t(loc, 'refresh')}</span>
				</button>
			{/if}
			<a href="/clusters/add" class="btn"><Plus size={14} aria-hidden="true" />{t(loc, 'addCluster')}</a>
		</div>
	</header>

	{#if $clustersLoading && $clustersStore.length === 0}
		<div class="empty-state">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Загрузка…', 'Loading…')}</p>
		</div>
	{:else if $clustersError && $clustersStore.length === 0}
		<ErrorState type="error" title={tr(loc, 'Ошибка загрузки', 'Load error')} message={$clustersError} actionLabel={t(loc, 'retryShort')} onAction={loadClusters} />
	{:else if $clustersStore.length === 0}
		<ErrorState type="empty" title={t(loc, 'noConnectionsTitle')} message={t(loc, 'noConnectionsDesc')} actionLabel={t(loc, 'addCluster')} onAction={() => goto('/clusters/add')} />
	{:else}
		<div class="clusters-toolbar">
			<div class="search-filter-box clusters-filter">
				<span class="clusters-filter-icon" aria-hidden="true"><Search size={13} /></span>
				<input
					bind:this={filterInput}
					type="search"
					placeholder={tr(loc, 'Имя, контекст или сервер…', 'Name, context, or server…')}
					aria-label={tr(loc, 'Фильтр подключений', 'Filter connections')}
					bind:value={filterQuery}
					onkeydown={handleFilterKeydown}
				/>
				{#if filterQuery}
					<button
						type="button"
						class="btn-ghost clusters-filter-clear"
						aria-label={t(loc, 'clearFilter')}
						title={t(loc, 'clearFilter')}
						onclick={clearFilter}
					>
						<X size={12} aria-hidden="true" />
					</button>
				{/if}
			</div>
		</div>

		{#if $clustersError}
			<p class="clusters-inline-error" role="alert">{$clustersError}</p>
		{/if}

		{#if filteredClusters.length === 0}
			<div class="res-table-state clusters-no-matches" role="status">
				<div class="res-state-title">{tr(loc, 'Совпадений не найдено', 'No matching connections')}</div>
				<p class="res-state-desc">
					{#if loc === 'en'}
						No connections match <span class="res-state-query">"{filterQuery.trim()}"</span>.
					{:else}
						Нет подключений по запросу <span class="res-state-query">«{filterQuery.trim()}»</span>.
					{/if}
				</p>
				<div class="res-state-actions">
					<button type="button" class="btn btn-sm" onclick={clearFilter}>{t(loc, 'clearFilter')}</button>
				</div>
			</div>
		{:else}
			<div class="clusters-table-wrap" aria-busy={$clustersLoading}>
				<table class="res-table clusters-table" aria-label={t(loc, 'connections')}>
					<thead>
						<tr>
							<th scope="col" class="col-name">{tr(loc, 'Имя', 'Name')}</th>
							<th scope="col" class="col-context">{tr(loc, 'Контекст', 'Context')}</th>
							<th scope="col" class="col-server">{tr(loc, 'Сервер', 'Server')}</th>
							<th scope="col" class="col-version">Kubernetes</th>
							<th scope="col" class="col-tls">TLS</th>
							<th scope="col" class="col-status">{tr(loc, 'Статус', 'Status')}</th>
							<th scope="col" class="col-actions">{t(loc, 'actions')}</th>
						</tr>
					</thead>
					<tbody>
						{#each filteredClusters as cluster (cluster.id)}
							{@const status = statuses[cluster.status] || statuses.unknown}
							{@const name = clusterLabel(cluster)}
							<tr class="conn-tr" class:is-insecure={cluster.insecureTLS}>
								<td class="cell-name" data-label={tr(loc, 'Имя', 'Name')}>
									<a
										href={`/c/${encodeURIComponent(cluster.id)}`}
										class="connection-name res-link mono cell-ellipsis"
										title={name}
									>{name}</a>
								</td>
								<td class="cell-context mono col-muted" data-label={tr(loc, 'Контекст', 'Context')}>
									<span class="cell-ellipsis" title={cluster.context || undefined}>{cluster.context || '—'}</span>
								</td>
								<td class="cell-server mono col-muted" data-label={tr(loc, 'Сервер', 'Server')}>
									<span class="connection-endpoint cell-ellipsis" title={cluster.server || undefined}>{cluster.server || '—'}</span>
								</td>
								<td class="cell-version mono col-muted" data-label="Kubernetes">
									<span class="cell-ellipsis" title={cluster.version}>{cluster.version || '—'}</span>
								</td>
								<td class="cell-tls" data-label="TLS">
									{#if !cluster.server.startsWith('https://')}
										<span class="status-warn">{tr(loc, 'Без TLS', 'No TLS')}</span>
									{:else if cluster.insecureTLS}
										<span
											class="tls-risk-badge"
											title={tr(
												loc,
												'insecure-skip-tls-verify: проверка CA-сертификата отключена (риск MITM)',
												'insecure-skip-tls-verify: CA certificate verification disabled (MITM risk)'
											)}
										>
											<ShieldAlert size={12} aria-hidden="true" />
											<span class="connection-warning">{t(loc, 'tlsInsecureBadge')}</span>
										</span>
									{:else}
										<span
											class="tls-ok"
											title={tr(loc, 'Проверка CA-сертификата включена', 'CA certificate verification enabled')}
										>{tr(loc, 'CA вкл.', 'CA on')}</span>
									{/if}
								</td>
								<td class="cell-status" data-label={tr(loc, 'Статус', 'Status')}>
									<span class="connection-status resource-status-value {status.className}">{status.label}</span>
								</td>
								<td class="cell-actions">
									<div class="conn-actions">
										<a href={`/c/${encodeURIComponent(cluster.id)}/resources/pods`} class="btn btn-sm">{t(loc, 'open')}</a>
										<a href={`/clusters/${encodeURIComponent(cluster.id)}/connection`} class="btn btn-sm btn-ghost">{t(loc, 'params')}</a>
										<button
											type="button"
											class="btn btn-sm btn-ghost connection-delete conn-delete"
											onclick={() => requestDelete(cluster)}
											title={t(loc, 'deleteClusterTitle')}
											aria-label={`${t(loc, 'deleteBtn')} ${name}`}
										>
											<Trash2 size={14} aria-hidden="true" />
										</button>
									</div>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	{/if}
</div>

<Modal open={clusterToDelete !== null} title={t(loc, 'deleteClusterTitle')} onClose={() => { if (!isDeleting) clusterToDelete = null; }}>
	{#snippet children()}
		{#if clusterToDelete}
			<p class="modal-cluster-name">{clusterLabel(clusterToDelete)}</p>
			{#if clusterToDelete.server || (clusterToDelete.context && clusterToDelete.context !== clusterLabel(clusterToDelete))}
				<p class="modal-cluster-meta mono">
					{[
						clusterToDelete.context && clusterToDelete.context !== clusterLabel(clusterToDelete)
							? clusterToDelete.context
							: '',
						clusterToDelete.server
					]
						.filter(Boolean)
						.join(' · ')}
				</p>
			{/if}
		{/if}
		<p class="muted">{t(loc, 'deleteClusterHint')}</p>
		{#if deleteError}<p class="connection-error" role="alert">{deleteError}</p>{/if}
	{/snippet}
	{#snippet footer()}
		<button type="button" class="btn btn-ghost" onclick={() => (clusterToDelete = null)} disabled={isDeleting}>{t(loc, 'shortcutCancel')}</button>
		<button type="button" class="btn btn-danger" onclick={confirmDelete} disabled={isDeleting}>{isDeleting ? tr(loc, 'Удаление…', 'Deleting…') : t(loc, 'deleteBtn')}</button>
	{/snippet}
</Modal>

<style>
	.clusters-page {
		padding: 14px 16px 24px;
		gap: 10px;
	}

	.connections-header {
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border);
	}

	.clusters-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.clusters-insecure-summary {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		font-size: 12px;
		font-weight: 500;
		color: var(--status-warn);
	}

	.clusters-toolbar {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}

	.clusters-filter {
		width: min(320px, 100%);
		gap: 6px;
	}

	.clusters-filter-icon {
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.clusters-filter-clear {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		min-height: 0;
		padding: 0;
		flex-shrink: 0;
		cursor: pointer;
	}

	.clusters-inline-error {
		border-left: 2px solid var(--status-error);
		padding: 4px 10px;
		font-size: 12px;
		color: var(--status-error);
		background: var(--badge-danger-bg);
		overflow-wrap: anywhere;
	}

	.clusters-no-matches {
		border-top: 1px solid var(--border);
	}

	.clusters-table-wrap {
		width: 100%;
		min-width: 0;
		overflow-x: auto;
	}

	.clusters-table {
		table-layout: fixed;
		width: 100%;
		min-width: 960px;
	}

	.clusters-table th {
		position: static;
		background: var(--bg-subtle);
		color: var(--text-muted);
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border);
		padding: var(--table-padding-y) 10px;
		cursor: default;
	}

	.clusters-table th:hover {
		color: var(--text-muted);
	}

	.clusters-table td {
		padding: 0 10px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.clusters-table .conn-tr:hover td {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.clusters-table .conn-tr.is-insecure td:first-child {
		box-shadow: inset 2px 0 0 var(--status-warn);
	}

	.clusters-table .conn-tr:hover td.col-muted {
		color: var(--text);
	}

	.clusters-table .res-link {
		color: var(--text-bright);
		font-weight: 500;
	}

	.clusters-table .res-link:hover {
		color: var(--text-bright);
		text-decoration: underline;
		text-underline-offset: 2px;
	}

	.clusters-table .res-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: var(--radius-xs);
	}

	.col-name {
		width: 15%;
	}

	.col-context {
		width: 13%;
	}

	.col-server {
		width: auto;
	}

	.cell-ellipsis, .connection-warning { margin-top: 0; }
	.col-version { width: 96px; }
	.connection-endpoint { font-size: 12px; }
	.col-tls {
		width: 120px;
	}

	.col-status {
		width: 120px;
	}

	.col-actions {
		width: 208px;
		text-align: right;
	}

	.mono {
		font-family: var(--font-mono);
		font-size: 12px;
	}

	.col-muted {
		color: var(--text-muted);
	}

	.cell-ellipsis {
		display: block;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.tls-risk-badge {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		padding: 2px 0;
		color: var(--status-warn);
		font-size: 11px;
		font-weight: 500;
		line-height: 1.2;
		white-space: nowrap;
		max-width: 100%;
	}

	.tls-ok {
		font-size: 11.5px;
		color: var(--text-dim);
		white-space: nowrap;
	}

	.cell-status {
		font-size: 12px;
		white-space: nowrap;
	}

	.conn-actions {
		display: inline-flex;
		align-items: center;
		justify-content: flex-end;
		gap: 4px;
		width: 100%;
	}

	.conn-delete {
		width: 24px;
		padding: 0;
		color: var(--text-muted);
	}

	.conn-delete:hover {
		color: var(--status-error);
	}

	.modal-cluster-name {
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.modal-cluster-meta {
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.muted {
		color: var(--text-muted);
		font-size: 12px;
	}

	@media (max-width: 768px) {
		.clusters-page {
			padding: 12px 12px 20px;
		}

		.clusters-header-actions .btn,
		.clusters-header-actions .hdr-btn,
		.conn-actions .btn {
			min-height: 40px;
		}

		.clusters-filter {
			width: 100%;
			height: 40px;
		}

		.clusters-filter-clear {
			width: 28px;
			height: 28px;
		}

		.conn-delete {
			width: 40px;
		}

		.clusters-table-wrap {
			overflow-x: visible;
		}

		.clusters-table {
			min-width: 0;
			display: block;
		}

		.clusters-table thead {
			position: absolute;
			width: 1px;
			height: 1px;
			overflow: hidden;
			clip: rect(0, 0, 0, 0);
			white-space: nowrap;
		}

		.clusters-table tbody {
			display: block;
			border-top: 1px solid var(--border);
		}

		.clusters-table .conn-tr {
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			gap: 4px 12px;
			padding: 10px 0;
			border-bottom: 1px solid var(--border-subtle);
		}

		.clusters-table .conn-tr:hover td {
			background: transparent;
		}

		.clusters-table .conn-tr.is-insecure {
			padding-left: 10px;
			box-shadow: inset 2px 0 0 var(--status-warn);
		}

		.clusters-table .conn-tr.is-insecure td:first-child {
			box-shadow: none;
		}

		.clusters-table td {
			display: flex;
			align-items: baseline;
			gap: 6px;
			height: auto;
			padding: 0;
			border: 0;
			white-space: normal;
			min-width: 0;
		}

		.cell-name {
			grid-column: 1;
			grid-row: 1;
		}

		.cell-status {
			grid-column: 2;
			grid-row: 1;
			justify-content: flex-end;
		}

		.cell-context,
		.cell-server,
		.cell-version,
		.cell-tls,
		.cell-actions {
			grid-column: 1 / -1;
		}

		.cell-context::before,
		.cell-server::before,
		.cell-version::before,
		.cell-tls::before {
			content: attr(data-label) ':';
			color: var(--text-dim);
			font-family: var(--font-sans);
			font-size: 11px;
			flex-shrink: 0;
		}

		.cell-ellipsis {
			white-space: normal;
			overflow-wrap: anywhere;
		}

		.conn-actions {
			justify-content: flex-start;
			padding-top: 4px;
			gap: 6px;
		}
	}
</style>
