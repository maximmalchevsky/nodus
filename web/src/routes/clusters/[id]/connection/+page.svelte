<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { ArrowLeft, Trash2 } from '@lucide/svelte';
	import { api } from '$lib/api/client';
	import type { ClusterSummary } from '$lib/api/types';
	import { activeClusterId, deleteCluster } from '$lib/stores/clusters';
	import { localeStore, tr } from '$lib/i18n';
	import ErrorState from '$lib/components/common/ErrorState.svelte';
	import Modal from '$lib/components/common/Modal.svelte';

	let loc = $derived($localeStore);
	let clusterId = $derived(page.params.id);
	let cluster = $state<ClusterSummary | null>(null);
	let loading = $state(true);
	let errorState = $state<{ hasError: boolean; message?: string }>({ hasError: false });
	let error = $derived(
		errorState.hasError
			? errorState.message || tr(loc, 'Не удалось загрузить параметры подключения', 'Failed to load connection settings')
			: null
	);
	let showDeleteModal = $state(false);
	let isDeleting = $state(false);

	let statuses = $derived<Record<string, { label: string; className: string }>>({
		connected: { label: tr(loc, 'Подключён', 'Connected'), className: 'status-running' },
		unreachable: { label: tr(loc, 'Недоступен', 'Unreachable'), className: 'status-error' },
		'tls-error': { label: tr(loc, 'Ошибка TLS', 'TLS error'), className: 'status-error' },
		unauthorized: { label: tr(loc, 'Нет доступа', 'Unauthorized'), className: 'status-warn' },
		unknown: { label: tr(loc, 'Не проверен', 'Unverified'), className: 'status-muted' }
	});

	async function loadClusterData() {
		if (!clusterId) return;
		loading = true;
		errorState = { hasError: false };
		try {
			const res = await api.getCluster(clusterId);
			cluster = res;
			activeClusterId.set(clusterId);
		} catch (err: any) {
			errorState = { hasError: true, message: err?.message };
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

<div class="conn-scroll">
	<div class="conn-content">
		<header class="page-header-row conn-header">
			<div>
				<h1 class="page-title">{cluster?.displayName || cluster?.context || clusterId}</h1>
				<p class="page-subtitle">{tr(loc, 'Параметры подключения к Kubernetes API', 'Kubernetes API connection details')}</p>
			</div>
			<div class="conn-header-actions">
				<a href="/clusters" class="hdr-btn hdr-btn-quiet">
					<ArrowLeft size={14} aria-hidden="true" />{tr(loc, 'Все подключения', 'All connections')}
				</a>
				{#if cluster}
					<a href={`/c/${encodeURIComponent(cluster.id)}/resources/pods`} class="btn btn-primary">
						{tr(loc, 'Открыть Pods', 'Open Pods')}
					</a>
				{/if}
			</div>
		</header>

		{#if loading}
			<div class="conn-state" role="status">{tr(loc, 'Загрузка параметров подключения…', 'Loading connection details…')}</div>
		{:else if error || !cluster}
			<ErrorState
				type="error"
				title={tr(loc, 'Подключение не найдено', 'Connection not found')}
				message={error || tr(loc, 'Указанный кластер отсутствует в локальной базе данных.', 'Specified cluster does not exist in local storage.')}
				actionLabel={tr(loc, 'Вернуться к списку', 'Back to list')}
				onAction={() => goto('/clusters')}
			/>
		{:else}
			{@const statusInfo = statuses[cluster.status] || statuses.unknown}
			<dl class="conn-dl">
				<div class="conn-row">
					<dt>{tr(loc, 'Статус соединения', 'Connection status')}</dt>
					<dd><span class="conn-status {statusInfo.className}">{statusInfo.label}</span></dd>
				</div>
				<div class="conn-row">
					<dt>{tr(loc, 'ID подключения', 'Connection ID')}</dt>
					<dd class="mono">{cluster.id}</dd>
				</div>
				<div class="conn-row">
					<dt>{tr(loc, 'Отображаемое имя', 'Display name')}</dt>
					<dd>{cluster.displayName}</dd>
				</div>
				<div class="conn-row">
					<dt>{tr(loc, 'Контекст', 'Context')}</dt>
					<dd class="mono">{cluster.context}</dd>
				</div>
				<div class="conn-row">
					<dt>Kubernetes API</dt>
					<dd class="mono">{cluster.server}</dd>
				</div>
				<div class="conn-row">
					<dt>{tr(loc, 'Источник', 'Source')}</dt>
					<dd>{cluster.source}</dd>
				</div>
				<div class="conn-row">
					<dt>{tr(loc, 'TLS проверка', 'TLS verification')}</dt>
					<dd>
						{#if cluster.insecureTLS}
							<span class="status-warn">{tr(loc, 'insecure-skip-tls-verify (проверка CA отключена)', 'insecure-skip-tls-verify (CA verification disabled)')}</span>
						{:else}
							<span>{tr(loc, 'Проверка CA включена', 'CA verification enabled')}</span>
						{/if}
					</dd>
				</div>
			</dl>

			<p class="conn-note">
				{tr(
					loc,
					'Учётные данные и параметры подключения доступны только для чтения. Чтобы обновить ключи или контекст, импортируйте kubeconfig заново.',
					'Credentials and connection settings are read-only. Re-import kubeconfig to update tokens or context.'
				)}
			</p>

			<div class="conn-actions">
				<button type="button" class="btn btn-danger" onclick={() => (showDeleteModal = true)}>
					<Trash2 size={14} aria-hidden="true" />{tr(loc, 'Удалить локальное подключение', 'Delete local connection')}
				</button>
			</div>
		{/if}
	</div>
</div>

<Modal
	open={showDeleteModal}
	title={tr(loc, 'Удалить локальное подключение?', 'Delete local connection?')}
	onClose={() => (showDeleteModal = false)}
>
	{#snippet children()}
		<p style="font-size: 13px; line-height: 1.5;">
			{#if loc === 'en'}
				Delete connection <strong>{cluster?.displayName}</strong>?
			{:else}
				Удалить подключение <strong>{cluster?.displayName}</strong>?
			{/if}
		</p>
		<p style="font-size: 12px; color: var(--text-muted);">
			{tr(
				loc,
				'Локальная запись и учётные данные будут удалены. В кластере Kubernetes изменения не производятся.',
				'Local entry and credentials will be deleted. No changes will be made inside the Kubernetes cluster.'
			)}
		</p>
	{/snippet}

	{#snippet footer()}
		<button class="btn btn-ghost" onclick={() => (showDeleteModal = false)} disabled={isDeleting}>
			{tr(loc, 'Отмена', 'Cancel')}
		</button>
		<button class="btn btn-danger" onclick={handleDelete} disabled={isDeleting}>
			{isDeleting ? tr(loc, 'Удаление…', 'Deleting…') : tr(loc, 'Удалить', 'Delete')}
		</button>
	{/snippet}
</Modal>

<style>
	.conn-scroll {
		flex: 1;
		min-height: 0;
		overflow-y: auto;
		padding: 16px 20px 32px;
	}

	.conn-content {
		max-width: 720px;
	}

	.conn-header {
		padding-bottom: 12px;
		border-bottom: 1px solid var(--border);
	}

	.conn-header-actions {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}

	.conn-state {
		padding: 24px 0;
		color: var(--text-muted);
		font-size: 12.5px;
	}

	.conn-dl {
		margin: 0;
	}

	.conn-row {
		display: grid;
		grid-template-columns: 200px minmax(0, 1fr);
		gap: 8px 16px;
		padding: 12px 0;
		border-bottom: 1px solid var(--border-subtle);
		align-items: baseline;
	}

	.conn-row dt {
		font-size: 12px;
		font-weight: 500;
		color: var(--text-muted);
	}

	.conn-row dd {
		margin: 0;
		font-size: 12.5px;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.mono {
		font-family: var(--font-mono);
	}

	.conn-status.status-running { color: var(--status-running); font-weight: 500; }
	.conn-status.status-error { color: var(--status-error); font-weight: 500; }
	.conn-status.status-warn, .status-warn { color: var(--status-warn); font-weight: 500; }
	.conn-status.status-muted { color: var(--text-muted); }

	.conn-note {
		margin-top: 16px;
		font-size: 12px;
		color: var(--text-muted);
		line-height: 1.5;
	}

	.conn-actions {
		display: flex;
		justify-content: flex-end;
		padding-top: 16px;
	}

	@media (max-width: 768px) {
		.conn-scroll { padding: 12px 16px 24px; }
	}

	@media (max-width: 560px) {
		.conn-row {
			grid-template-columns: 1fr;
			gap: 4px;
		}
	}
</style>
