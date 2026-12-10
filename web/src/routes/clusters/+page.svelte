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

	let clusterToDelete = $state<ClusterSummary | null>(null);
	let isDeleting = $state(false);
	let deleteError = $state('');

	const statuses: Record<string, { label: string; className: string }> = {
		connected: { label: 'Подключён', className: 'status-running' },
		unreachable: { label: 'Недоступен', className: 'status-error' },
		'tls-error': { label: 'Ошибка TLS', className: 'status-error' },
		unauthorized: { label: 'Нет доступа', className: 'status-warn' },
		unknown: { label: 'Не проверен', className: 'status-muted' }
	};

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
				deleteError = 'Не удалось удалить подключение.';
			}
		} finally {
			isDeleting = false;
		}
	}
</script>

<div class="clusters-scroll">
	<div class="page-header-row connections-header">
		<h1 class="page-title">Подключения</h1>
		<a href="/clusters/add" class="btn"><Plus size={14} />Добавить</a>
	</div>

	{#if $clustersLoading && $clustersStore.length === 0}
		<div class="empty-state">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">Загрузка…</p>
		</div>
	{:else if $clustersError && $clustersStore.length === 0}
		<ErrorState type="error" title="Ошибка загрузки" message={$clustersError} actionLabel="Повторить" onAction={loadClusters} />
	{:else if $clustersStore.length === 0}
		<ErrorState type="empty" title="Нет подключений" message="Добавьте kubeconfig." actionLabel="Добавить" onAction={() => goto('/clusters/add')} />
	{:else}
		<div class="connections-list">
			{#each $clustersStore as cluster (cluster.id)}
				{@const status = statuses[cluster.status] || statuses.unknown}
				<article class="connection-row">
					<div class="connection-info">
						<h2 class="connection-name" title={cluster.displayName || cluster.context || cluster.id}>{cluster.displayName || cluster.context || cluster.id}</h2>
						<span class="connection-endpoint" title={cluster.server}>{cluster.server}</span>
						{#if cluster.insecureTLS}<span class="connection-warning">TLS без проверки</span>{/if}
					</div>
					<span class="connection-status {status.className}">{status.label}</span>
					<div class="connection-actions">
						<a href={`/c/${encodeURIComponent(cluster.id)}/resources/pods`} class="btn">Открыть</a>
						<a href={`/clusters/${encodeURIComponent(cluster.id)}/connection`} class="btn btn-ghost">Параметры</a>
						<button class="btn btn-ghost connection-delete" onclick={() => requestDelete(cluster)} title="Удалить подключение" aria-label={`Удалить подключение ${cluster.displayName || cluster.context || cluster.id}`}>
							<Trash2 size={14} />
						</button>
					</div>
				</article>
			{/each}
		</div>
	{/if}
</div>

<Modal open={clusterToDelete !== null} title="Удалить подключение?" onClose={() => { if (!isDeleting) clusterToDelete = null; }}>
	{#snippet children()}
		<p>{clusterToDelete?.displayName || clusterToDelete?.context}</p>
		<p class="muted">Кластер не будет изменён.</p>
		{#if deleteError}<p class="connection-error" role="alert">{deleteError}</p>{/if}
	{/snippet}
	{#snippet footer()}
		<button class="btn btn-ghost" onclick={() => (clusterToDelete = null)} disabled={isDeleting}>Отмена</button>
		<button class="btn btn-danger" onclick={confirmDelete} disabled={isDeleting}>{isDeleting ? 'Удаление…' : 'Удалить'}</button>
	{/snippet}
</Modal>
