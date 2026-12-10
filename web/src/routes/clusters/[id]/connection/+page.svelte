<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api } from '$lib/api/client';
	import type { ClusterSummary } from '$lib/api/types';
	import { activeClusterId, deleteCluster } from '$lib/stores/clusters';
	import ResourceBadge from '$lib/components/common/ResourceBadge.svelte';
	import ErrorState from '$lib/components/common/ErrorState.svelte';
	import Modal from '$lib/components/common/Modal.svelte';

	let clusterId = $derived(page.params.id);
	let cluster = $state<ClusterSummary | null>(null);
	let loading = $state(true);
	let error = $state<string | null>(null);
	let showDeleteModal = $state(false);
	let isDeleting = $state(false);

	async function loadClusterData() {
		if (!clusterId) return;
		loading = true;
		error = null;
		try {
			const res = await api.getCluster(clusterId);
			cluster = res;
			activeClusterId.set(clusterId);
		} catch (err: any) {
			error = err?.message || 'Не удалось загрузить параметры подключения';
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		loadClusterData();
	});

	async function handleDelete() {
		if (!cluster) return;
		isDeleting = true;
		try {
			await deleteCluster(cluster.id);
			goto('/clusters');
		} finally {
			isDeleting = false;
		}
	}
</script>

<div class="clusters-scroll">
	<div class="page-header">
		<div>
			<h1 class="page-title">
				Параметры подключения: {cluster?.displayName || cluster?.context || clusterId}
			</h1>
			<p class="page-subtitle">
				Точка доступа, настройки безопасности и локальное хранилище
			</p>
		</div>
		<div class="page-header-actions">
			<a href="/clusters" class="btn btn-ghost">
				&larr; Все подключения
			</a>
			{#if cluster}
				<a
					href={`/c/${encodeURIComponent(cluster.id)}/resources/pods`}
					class="btn btn-primary"
				>
					Открыть Pods
				</a>
			{/if}
		</div>
	</div>

	{#if loading}
		<div class="empty-state">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc" style="margin-top: 12px;">Загрузка параметров подключения...</p>
		</div>
	{:else if error || !cluster}
		<ErrorState
			type="error"
			title="Подключение не найдено"
			message={error || 'Указанный кластер отсутствует в локальной базе данных.'}
			actionLabel="Вернуться к списку"
			onAction={() => goto('/clusters')}
		/>
	{:else}
		<div class="panel" style="max-width: 720px; margin: 0 auto;">
			<div class="panel-header">
				<span>Сведения о конфигурации</span>
				<ResourceBadge status={cluster.status} kind="cluster" />
			</div>
			<div class="panel-body">
				<div class="detail-grid">
					<div class="detail-label">ID подключения:</div>
					<div class="detail-value mono">{cluster.id}</div>

					<div class="detail-label">Отображаемое имя:</div>
					<div class="detail-value">{cluster.displayName}</div>

					<div class="detail-label">Имя контекста:</div>
					<div class="detail-value mono">{cluster.context}</div>

					<div class="detail-label">Kubernetes API:</div>
					<div class="detail-value mono">{cluster.server}</div>

					<div class="detail-label">Источник конфигурации:</div>
					<div class="detail-value">{cluster.source}</div>

					<div class="detail-label">TLS проверка:</div>
					<div class="detail-value">
						{#if cluster.insecureTLS}
							<span style="color: var(--color-warning);">
								insecure-skip-tls-verify (проверка CA отключена пользователем)
							</span>
						{:else}
							<span>Защищённое TLS-соединение с проверкой CA</span>
						{/if}
					</div>

					<div class="detail-label">Статус соединения:</div>
					<div class="detail-value">
						<ResourceBadge status={cluster.status} kind="cluster" />
					</div>
				</div>

				<div class="divider" style="margin: 20px 0;"></div>

				<div class="alert alert-warning">
					Параметры и учетные данные подключения в текущем срезе доступны только для чтения. Изменение ключей или контекста выполняется через повторный импорт.
				</div>

				<div class="inline-actions" style="margin-top: 18px; justify-content: flex-end;">
					<button
						class="btn btn-danger"
						onclick={() => (showDeleteModal = true)}
					>
						Удалить локальное подключение
					</button>
				</div>
			</div>
		</div>
	{/if}
</div>

<Modal
	open={showDeleteModal}
	title="Удалить локальное подключение?"
	onClose={() => (showDeleteModal = false)}
>
	{#snippet children()}
		<p style="font-size: 13.5px; line-height: 1.5; margin-bottom: 12px;">
			Вы уверены, что хотите удалить подключение <strong>{cluster?.displayName}</strong>?
		</p>
		<p class="muted" style="font-size: 12.5px;">
			Локальная запись и учетные данные будут удалены. В кластере Kubernetes никакие изменения не производятся.
		</p>
	{/snippet}

	{#snippet footer()}
		<button
			class="btn btn-sm btn-ghost"
			onclick={() => (showDeleteModal = false)}
			disabled={isDeleting}
		>
			Отмена
		</button>
		<button
			class="btn btn-sm btn-danger"
			onclick={handleDelete}
			disabled={isDeleting}
		>
			{isDeleting ? 'Удаление...' : 'Удалить'}
		</button>
	{/snippet}
</Modal>
