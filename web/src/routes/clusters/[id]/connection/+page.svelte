<script lang="ts">
	import { onDestroy } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { ArrowLeft, Lock, LockOpen, Trash2 } from '@lucide/svelte';
	import { api } from '$lib/api/client';
	import {
		clusterEnvironmentLabel,
		getClusterProtection,
		protectionErrorMessage,
		updateClusterProtection,
		type ClusterEnvironment,
		type ClusterProtection
	} from '$lib/api/protection';
	import type { ClusterSummary } from '$lib/api/types';
	import { activeClusterId, deleteCluster } from '$lib/stores/clusters';
	import { setClusterProtectionCache } from '$lib/stores/protection';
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
	let protection = $state<ClusterProtection>({ environment: '', protected: false });
	let protectionLoaded = $state(false);
	let protectionLoadedForId = $state('');
	let protectionLoading = $state(false);
	let protectionLoadError = $state('');
	let draftEnv = $state<ClusterEnvironment>('');
	let draftProtected = $state(false);
	let protectionSaving = $state(false);
	let protectionError = $state('');
	let protectionSuccess = $state('');
	let showUnlockModal = $state(false);
	let clusterLoadGen = 0;
	let protLoadGen = 0;
	let protSaveGen = 0;
	let protLoadCtrl: AbortController | null = null;
	let loadedClusterId = '';
	let unmounted = false;
	let canEditProtection = $derived(
		Boolean(
			clusterId &&
				protectionLoaded &&
				protectionLoadedForId === clusterId &&
				!protectionLoading &&
				!protectionSaving
		)
	);

	let statuses = $derived<Record<string, { label: string; className: string }>>({
		connected: { label: tr(loc, 'Подключён', 'Connected'), className: 'status-running' },
		unreachable: { label: tr(loc, 'Недоступен', 'Unreachable'), className: 'status-error' },
		'tls-error': { label: tr(loc, 'Ошибка TLS', 'TLS error'), className: 'status-error' },
		unauthorized: { label: tr(loc, 'Нет доступа', 'Unauthorized'), className: 'status-warn' },
		unknown: { label: tr(loc, 'Не проверен', 'Unverified'), className: 'status-muted' }
	});

	async function loadProtectionForCluster(targetId: string) {
		protLoadCtrl?.abort();
		const gen = ++protLoadGen;
		const ac = new AbortController();
		protLoadCtrl = ac;
		protectionLoading = true;
		protectionLoadError = '';
		protectionLoaded = false;
		protectionLoadedForId = '';
		try {
			const prot = await getClusterProtection(targetId, ac.signal);
			if (unmounted || ac.signal.aborted || gen !== protLoadGen || targetId !== clusterId) return;
			protection = prot;
			draftEnv = prot.environment;
			draftProtected = prot.protected;
			protectionLoaded = true;
			protectionLoadedForId = targetId;
			setClusterProtectionCache(targetId, prot);
		} catch (protErr) {
			if (unmounted || ac.signal.aborted || gen !== protLoadGen || targetId !== clusterId) return;
			if (protErr instanceof DOMException && protErr.name === 'AbortError') return;
			protectionLoadError = protectionErrorMessage(protErr, loc);
		} finally {
			if (protLoadCtrl === ac) {
				protLoadCtrl = null;
				protectionLoading = false;
			}
		}
	}

	async function loadClusterData(targetId: string) {
		if (!targetId) return;
		const gen = ++clusterLoadGen;
		loading = true;
		cluster = null;
		errorState = { hasError: false };
		protection = { environment: '', protected: false };
		draftEnv = '';
		draftProtected = false;
		protectionLoaded = false;
		protectionLoadedForId = '';
		protectionLoadError = '';
		protectionError = '';
		protectionSuccess = '';
		showUnlockModal = false;
		try {
			const res = await api.getCluster(targetId);
			if (unmounted || gen !== clusterLoadGen || targetId !== clusterId) return;
			cluster = res;
			activeClusterId.set(targetId);
			await loadProtectionForCluster(targetId);
		} catch (err: any) {
			if (unmounted || gen !== clusterLoadGen || targetId !== clusterId) return;
			errorState = { hasError: true, message: err?.message };
		} finally {
			if (gen === clusterLoadGen) loading = false;
		}
	}

	async function persistProtection(next: ClusterProtection) {
		const targetId = clusterId;
		if (!targetId || !canEditProtection) return;
		const gen = ++protSaveGen;
		// Invalidate any in-flight GET before saving so a slow read cannot revert local state.
		protLoadGen += 1;
		protLoadCtrl?.abort();
		protLoadCtrl = null;
		protectionLoading = false;
		protectionSaving = true;
		protectionError = '';
		protectionSuccess = '';
		try {
			const updated = await updateClusterProtection(targetId, next);
			setClusterProtectionCache(targetId, updated);
			if (unmounted || gen !== protSaveGen || targetId !== clusterId) return;
			protection = updated;
			draftEnv = updated.environment;
			draftProtected = updated.protected;
			protectionLoaded = true;
			protectionLoadedForId = targetId;
			showUnlockModal = false;
			protectionSuccess = tr(loc, 'Настройки защиты сохранены.', 'Protection settings saved.');
		} catch (err) {
			if (unmounted || gen !== protSaveGen || targetId !== clusterId) return;
			protectionError = protectionErrorMessage(err, loc);
		} finally {
			if (gen === protSaveGen) protectionSaving = false;
		}
	}

	function handleSaveProtection(event: SubmitEvent) {
		event.preventDefault();
		if (!canEditProtection) return;
		if (protection.protected && !draftProtected) {
			showUnlockModal = true;
			return;
		}
		void persistProtection({ environment: draftEnv, protected: draftProtected });
	}

	$effect(() => {
		const targetId = clusterId || '';
		if (targetId === loadedClusterId) return;
		loadedClusterId = targetId;
		protLoadGen += 1;
		protLoadCtrl?.abort();
		protLoadCtrl = null;
		protSaveGen += 1;
		protectionSaving = false;
		if (targetId) void loadClusterData(targetId);
	});

	onDestroy(() => {
		unmounted = true;
		clusterLoadGen += 1;
		protLoadGen += 1;
		protSaveGen += 1;
		protLoadCtrl?.abort();
		protLoadCtrl = null;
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

			<section class="conn-protection" aria-labelledby="conn-prot-title">
				<div class="conn-prot-head">
					<h2 id="conn-prot-title" class="conn-prot-title">
						{#if protection.protected}
							<Lock size={14} aria-hidden="true" />
						{:else}
							<LockOpen size={14} aria-hidden="true" />
						{/if}
						<span>{tr(loc, 'Среда и защита от изменений', 'Environment & protection')}</span>
					</h2>
					{#if protectionLoaded && protectionLoadedForId === clusterId && (protection.environment || protection.protected)}
						<span class={protection.protected ? 'status-warn' : 'conn-env-text'}>
							{protection.environment ? clusterEnvironmentLabel(protection.environment, loc) : ''}
							{protection.environment && protection.protected ? ' · ' : ''}
							{protection.protected ? tr(loc, 'ЗАЩИЩЁН', 'PROTECTED') : ''}
						</span>
					{/if}
				</div>
				{#if protectionLoading && !protectionLoaded}
					<p class="conn-prot-msg" role="status">
						{tr(loc, 'Загрузка настроек защиты…', 'Loading protection settings…')}
					</p>
				{:else if protectionLoadError}
					<p class="status-warn conn-prot-msg" role="alert">
						{protectionLoadError}
					</p>
					<div class="conn-prot-actions">
						<button
							type="button"
							class="btn btn-sm"
							onclick={() => clusterId && void loadProtectionForCluster(clusterId)}
						>
							{tr(loc, 'Повторить', 'Retry')}
						</button>
					</div>
				{:else}
					<form class="conn-prot-form" onsubmit={handleSaveProtection}>
						<label class="conn-prot-field">
							<span>{tr(loc, 'Среда', 'Environment')}</span>
							<select
								class="conn-prot-select"
								bind:value={draftEnv}
								disabled={!canEditProtection}
								aria-label={tr(loc, 'Среда кластера', 'Cluster environment')}
							>
								<option value="">{tr(loc, 'Не указана', 'Unset')}</option>
								<option value="development">Development</option>
								<option value="staging">Staging</option>
								<option value="production">Production</option>
							</select>
						</label>
						<label class="conn-prot-check">
							<input type="checkbox" bind:checked={draftProtected} disabled={!canEditProtection} />
							<span>{tr(loc, 'Блокировать операции изменения, терминал и новые port-forward', 'Block mutations, terminal, and new port-forward sessions')}</span>
						</label>
						<div class="conn-prot-actions">
							<button type="submit" class="btn btn-sm" disabled={!canEditProtection}>
								{protectionSaving ? tr(loc, 'Сохранение…', 'Saving…') : tr(loc, 'Сохранить защиту', 'Save protection')}
							</button>
						</div>
					</form>
				{/if}
				{#if protectionError}
					<p class="status-warn conn-prot-msg" role="alert">{protectionError}</p>
				{/if}
				{#if protectionSuccess}
					<p class="status-running conn-prot-msg" role="status">{protectionSuccess}</p>
				{/if}
			</section>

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
	open={showUnlockModal}
	title={tr(loc, 'Снять защиту с кластера?', 'Unlock protected cluster?')}
	onClose={() => { if (!protectionSaving) showUnlockModal = false; }}
>
	{#snippet children()}
		<p style="font-size: 13px; line-height: 1.5;">
			{tr(
				loc,
				`Кластер «${cluster?.displayName || clusterId}» сейчас защищён от изменений. После отключения защиты станут доступны операции записи, терминал и запуск port-forward.`,
				`Cluster "${cluster?.displayName || clusterId}" is currently protected. Unlocking re-enables mutations, terminal access, and starting port-forward sessions.`
			)}
		</p>
	{/snippet}
	{#snippet footer()}
		<button class="btn btn-ghost" onclick={() => (showUnlockModal = false)} disabled={protectionSaving}>
			{tr(loc, 'Отмена', 'Cancel')}
		</button>
		<button class="btn btn-danger" onclick={() => void persistProtection({ environment: draftEnv, protected: false })} disabled={protectionSaving}>
			{tr(loc, 'Снять защиту', 'Unlock cluster')}
		</button>
	{/snippet}
</Modal>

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

	.conn-protection {
		margin-top: 18px;
		padding: 12px 0;
		border-top: 1px solid var(--border);
		border-bottom: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.conn-prot-head { display: flex; align-items: baseline; justify-content: space-between; gap: 10px; flex-wrap: wrap; }
	.conn-prot-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); display: inline-flex; align-items: center; gap: 6px; }
	.conn-env-text { font-size: 12px; color: var(--text-muted); font-weight: 500; }
	.conn-prot-form { display: flex; flex-direction: column; gap: 8px; }
	.conn-prot-field { display: flex; align-items: center; gap: 10px; font-size: 12.5px; color: var(--text); }
	.conn-prot-select { height: 30px; padding: 0 8px; background: var(--bg-card); border: 1px solid var(--border); border-radius: var(--radius-sm); color: var(--text-bright); }
	.conn-prot-check { display: flex; align-items: center; gap: 8px; font-size: 12.5px; color: var(--text); cursor: pointer; }
	.conn-prot-actions { display: flex; justify-content: flex-start; }
	.conn-prot-msg { margin: 0; font-size: 12px; }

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
