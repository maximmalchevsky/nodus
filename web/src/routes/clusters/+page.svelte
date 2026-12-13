<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { Plus, Trash2 } from '@lucide/svelte';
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
	import { localeStore, t } from '../../lib/i18n';

	let clusterToDelete = $state<ClusterSummary | null>(null);
	let isDeleting = $state(false);
	let deleteError = $state('');
	let loc = $derived($localeStore);

	let statuses = $derived<Record<string, { label: string; className: string }>>({
		connected: { label: t(loc, 'statusConnected'), className: 'status-running' },
		unreachable: { label: t(loc, 'statusUnreachable'), className: 'status-error' },
		'tls-error': { label: t(loc, 'statusTlsError'), className: 'status-error' },
		unauthorized: { label: t(loc, 'statusUnauthorized'), className: 'status-warn' },
		unknown: { label: loc === 'en' ? 'Unverified' : 'Не проверен', className: 'status-muted' }
	});

	onMount(() => {
		loadClusters();
		activeClusterId.set(null);
	});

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
				deleteError = loc === 'en' ? 'Failed to delete connection.' : 'Не удалось удалить подключение.';
			}
		} finally {
			isDeleting = false;
		}
	}
</script>

<div class="clusters-scroll">
	<div class="page-header-row connections-header">
		<h1 class="page-title">{t(loc, 'connections')}</h1>
		<a href="/clusters/add" class="btn"><Plus size={14} />{t(loc, 'addCluster')}</a>
	</div>

	{#if $clustersLoading && $clustersStore.length === 0}
		<div class="empty-state">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{loc === 'en' ? 'Loading…' : 'Загрузка…'}</p>
		</div>
	{:else if $clustersError && $clustersStore.length === 0}
		<ErrorState type="error" title={loc === 'en' ? 'Load error' : 'Ошибка загрузки'} message={$clustersError} actionLabel={t(loc, 'retryShort')} onAction={loadClusters} />
	{:else if $clustersStore.length === 0}
		<ErrorState type="empty" title={t(loc, 'noConnectionsTitle')} message={t(loc, 'noConnectionsDesc')} actionLabel={t(loc, 'addCluster')} onAction={() => goto('/clusters/add')} />
	{:else}
		<div class="connections-list">
			{#each $clustersStore as cluster (cluster.id)}
				{@const status = statuses[cluster.status] || statuses.unknown}
				<article class="connection-row">
					<div class="connection-info">
						<h2 class="connection-name" title={cluster.displayName || cluster.context || cluster.id}>{cluster.displayName || cluster.context || cluster.id}</h2>
						<span class="connection-endpoint" title={cluster.server}>{cluster.server}</span>
						{#if cluster.insecureTLS}<span class="connection-warning">{t(loc, 'tlsInsecureBadge')}</span>{/if}
					</div>
					<span class="connection-status {status.className}">{status.label}</span>
					<div class="connection-actions">
						<a href={`/c/${encodeURIComponent(cluster.id)}/resources/pods`} class="btn">{t(loc, 'open')}</a>
						<a href={`/clusters/${encodeURIComponent(cluster.id)}/connection`} class="btn btn-ghost">{t(loc, 'params')}</a>
						<button class="btn btn-ghost connection-delete" onclick={() => requestDelete(cluster)} title={t(loc, 'deleteClusterTitle')} aria-label={`${t(loc, 'deleteBtn')} ${cluster.displayName || cluster.context || cluster.id}`}>
							<Trash2 size={14} />
						</button>
					</div>
				</article>
			{/each}
		</div>
	{/if}
</div>

<Modal open={clusterToDelete !== null} title={t(loc, 'deleteClusterTitle')} onClose={() => { if (!isDeleting) clusterToDelete = null; }}>
	{#snippet children()}
		<p>{clusterToDelete?.displayName || clusterToDelete?.context}</p>
		<p class="muted">{t(loc, 'deleteClusterHint')}</p>
		{#if deleteError}<p class="connection-error" role="alert">{deleteError}</p>{/if}
	{/snippet}
	{#snippet footer()}
		<button class="btn btn-ghost" onclick={() => (clusterToDelete = null)} disabled={isDeleting}>{t(loc, 'shortcutCancel')}</button>
		<button class="btn btn-danger" onclick={confirmDelete} disabled={isDeleting}>{isDeleting ? (loc === 'en' ? 'Deleting…' : 'Удаление…') : t(loc, 'deleteBtn')}</button>
	{/snippet}
</Modal>
