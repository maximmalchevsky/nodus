<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '$lib/api/client';
	import type { ImportContext, ImportPreview, MountItem } from '$lib/api/types';
	import { loadClusters } from '$lib/stores/clusters';

	let step = $state<'source' | 'preview'>('source');
	let importSource = $state<'upload' | 'mount'>('upload');

	// Upload state
	let selectedFile = $state<File | null>(null);
	let uploadLoading = $state(false);

	// Mount state
	let mounts = $state<MountItem[]>([]);
	let selectedMountId = $state<string>('');
	let mountsLoading = $state(false);

	// Preview state
	let preview = $state<ImportPreview | null>(null);
	let selectedContextName = $state<string>('');
	let displayName = $state<string>('');
	let confirmInsecureTLS = $state<boolean>(false);
	let commitLoading = $state(false);

	// Error state
	let errorMessage = $state<string | null>(null);

	onMount(async () => {
		mountsLoading = true;
		try {
			const items = await api.getMounts();
			mounts = items;
			if (items.length > 0) {
				selectedMountId = items[0].id;
			}
		} catch {
			// mounts might be empty
		} finally {
			mountsLoading = false;
		}
	});

	function handleFileChange(e: Event) {
		const input = e.target as HTMLInputElement;
		const file = input.files?.[0] ?? null;
		if (file && file.size > 2 * 1024 * 1024) {
			errorMessage = 'Размер файла превышает лимит 2 МиБ';
			selectedFile = null;
			input.value = '';
			return;
		}
		errorMessage = null;
		selectedFile = file;
	}

	async function handleUploadSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!selectedFile) return;

		uploadLoading = true;
		errorMessage = null;

		try {
			const res = await api.uploadKubeconfig(selectedFile);
			handlePreviewReceived(res);
			selectedFile = null;
		} catch (err: any) {
			errorMessage = err?.message || 'Не удалось обработать файл kubeconfig';
		} finally {
			uploadLoading = false;
		}
	}

	async function handleMountSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!selectedMountId) return;

		uploadLoading = true;
		errorMessage = null;

		try {
			const res = await api.mountKubeconfig(selectedMountId);
			handlePreviewReceived(res);
		} catch (err: any) {
			errorMessage = err?.message || 'Не удалось подключить смонтированный kubeconfig';
		} finally {
			uploadLoading = false;
		}
	}

	function handlePreviewReceived(p: ImportPreview) {
		preview = p;
		step = 'preview';

		// Select first supported context by default
		const supported = p.contexts.find((c: ImportContext) => c.supported);
		if (supported) {
			selectedContextName = supported.name;
			displayName = supported.name;
			confirmInsecureTLS = false;
		} else {
			selectedContextName = '';
			displayName = '';
		}
	}

	let selectedContext = $derived.by(() => {
		if (!preview || !selectedContextName) return null;
		return preview.contexts.find((c: ImportContext) => c.name === selectedContextName) || null;
	});

	async function handleCommit(e: SubmitEvent) {
		e.preventDefault();
		if (!preview || !selectedContext) return;

		if (selectedContext.insecureTLS && !confirmInsecureTLS) {
			errorMessage = 'Для продолжения необходимо подтвердить небезопасный TLS без проверки сертификата';
			return;
		}

		commitLoading = true;
		errorMessage = null;

		try {
			const cluster = await api.commitImport(preview.id, {
				context: selectedContext.name,
				displayName: displayName.trim() || selectedContext.name,
				confirmInsecureTLS: selectedContext.insecureTLS ? confirmInsecureTLS : false
			});

			await loadClusters();
			goto(`/c/${encodeURIComponent(cluster.id)}/resources/pods`);
		} catch (err: any) {
			errorMessage = err?.message || 'Не удалось зафиксировать подключение к кластеру';
		} finally {
			commitLoading = false;
		}
	}
</script>

<div class="clusters-scroll">
	<div class="page-header">
		<div>
			<h1 class="page-title">Импорт подключения к кластеру</h1>
			<p class="page-subtitle">
				Загрузка kubeconfig с сертификатом или токеном доступа
			</p>
		</div>
		<div class="page-header-actions">
			<a href="/clusters" class="btn btn-ghost">
				Отмена
			</a>
		</div>
	</div>

	{#if errorMessage}
		<div class="alert alert-danger" style="margin-bottom: 16px;">
			{errorMessage}
		</div>
	{/if}

	{#if step === 'source'}
		<div class="panel" style="max-width: 640px; margin: 0 auto;">
			<div class="panel-header">Шаг 1: Выберите источник kubeconfig</div>
			<div class="panel-body">
				<div class="field" style="margin-bottom: 16px;">
					<span class="field-label">Способ подключения:</span>
					<div class="inline-actions">
						<label class="checkbox">
							<input
								type="radio"
								name="importSource"
								value="upload"
								checked={importSource === 'upload'}
								onchange={() => (importSource = 'upload')}
							/>
							<span>Загрузить локальный файл</span>
						</label>
						{#if mounts.length > 0}
							<label class="checkbox" style="margin-left: 16px;">
								<input
									type="radio"
									name="importSource"
									value="mount"
									checked={importSource === 'mount'}
									onchange={() => {
										importSource = 'mount';
										selectedFile = null;
										errorMessage = null;
									}}
								/>
								<span>Смонтированная конфигурация (mount)</span>
							</label>
						{/if}
					</div>
				</div>

				{#if importSource === 'upload'}
					<form onsubmit={handleUploadSubmit}>
						<div class="field">
							<label class="field-label" for="kubeconfig-file">
								Файл kubeconfig (YAML, до 2 МиБ):
							</label>
							<input
								id="kubeconfig-file"
								type="file"
								accept=".yaml,.yml,application/yaml,application/octet-stream,text/plain"
								onchange={handleFileChange}
								class="input kubeconfig-input"
								aria-describedby="kubeconfig-hint"
								disabled={uploadLoading}
								required
							/>
							<p id="kubeconfig-hint" class="muted" style="font-size: 11.5px; margin-top: 4px;">
								Поддерживаются контексты с inline токенами и сертификатами. Exec-плагины и внешние auth-providers запрещены.
							</p>
						</div>

						<div class="inline-actions" style="margin-top: 18px;">
							<button
								type="submit"
								class="btn btn-primary"
								disabled={!selectedFile || uploadLoading}
							>
								{uploadLoading ? 'Обработка файла...' : 'Продолжить'}
							</button>
						</div>
					</form>
				{:else if importSource === 'mount'}
					<form onsubmit={handleMountSubmit}>
						<div class="field">
							<label class="field-label" for="mount-select">
								Выберите смонтированную конфигурацию:
							</label>
							<select
								id="mount-select"
								class="select"
								bind:value={selectedMountId}
								required
							>
								{#each mounts as m (m.id)}
									<option value={m.id}>{m.label || m.id}</option>
								{/each}
							</select>
						</div>

						<div class="inline-actions" style="margin-top: 18px;">
							<button
								type="submit"
								class="btn btn-primary"
								disabled={!selectedMountId || uploadLoading}
							>
								{uploadLoading ? 'Чтение конфигурации...' : 'Продолжить'}
							</button>
						</div>
					</form>
				{/if}
			</div>
		</div>
	{:else if step === 'preview' && preview}
		<form onsubmit={handleCommit} style="max-width: 720px; margin: 0 auto;">
			<div class="panel">
				<div class="panel-header">Шаг 2: Выберите контекст и подтвердите параметры</div>
				<div class="panel-body">
					<div class="field-label" style="margin-bottom: 10px;">
						Доступные контексты в файле ({preview.contexts.length}):
					</div>

					<div class="stack" style="margin-bottom: 20px;">
						{#each preview.contexts as ctx (ctx.name)}
							<label
								class="context-card"
								class:is-selected={selectedContextName === ctx.name}
								class:is-unsupported={!ctx.supported}
							>
								<div class="inline-actions" style="align-items: flex-start; gap: 10px;">
									<input
										type="radio"
										name="contextName"
										value={ctx.name}
										disabled={!ctx.supported}
										checked={selectedContextName === ctx.name}
										onchange={() => {
											selectedContextName = ctx.name;
											if (!displayName) displayName = ctx.name;
										}}
									/>
									<div style="flex: 1; min-width: 0;">
										<div class="context-title mono">
											<strong>{ctx.name}</strong>
											{#if !ctx.supported}
												<span class="badge badge-danger" style="margin-left: 8px;">Не поддерживается</span>
											{:else}
												<span class="badge badge-success" style="margin-left: 8px;">Готов к импорту</span>
											{/if}
										</div>

										<div class="context-desc muted mono" style="font-size: 12px; margin-top: 4px;">
											Сервер: {ctx.server} · Авторизация: {ctx.authType}
										</div>

										{#if ctx.insecureTLS}
											<div class="muted" style="font-size: 12px; color: var(--color-warning); margin-top: 2px;">
												Требуется insecure-skip-tls-verify (без проверки CA)
											</div>
										{/if}

										{#if !ctx.supported && ctx.reason}
											<div class="muted" style="font-size: 12px; color: var(--color-danger); margin-top: 4px;">
												Причина: {ctx.reason}
											</div>
										{/if}
									</div>
								</div>
							</label>
						{/each}
					</div>

					{#if selectedContext}
						<div class="divider"></div>

						<div class="field">
							<label class="field-label" for="display-name">
								Отображаемое имя подключения:
							</label>
							<input
								id="display-name"
								type="text"
								class="input"
								bind:value={displayName}
								placeholder={selectedContext.name}
								required
							/>
						</div>

						{#if selectedContext.insecureTLS}
							<div class="alert alert-warning" style="margin-top: 14px;">
								<label class="checkbox">
									<input
										type="checkbox"
										bind:checked={confirmInsecureTLS}
										required
									/>
									<span style="font-weight: 500;">
										Я подтверждаю использование небезопасного TLS-соединения (insecure-skip-tls-verify) для контекста {selectedContext.name}
									</span>
								</label>
							</div>
						{/if}
					{/if}

					<div class="inline-actions" style="margin-top: 20px; justify-content: space-between;">
						<button
							type="button"
							class="btn btn-ghost"
							onclick={() => {
								step = 'source';
								preview = null;
							}}
						>
							&larr; Назад к выбору файла
						</button>

						<button
							type="submit"
							class="btn btn-primary"
							disabled={!selectedContext || (selectedContext.insecureTLS && !confirmInsecureTLS) || commitLoading}
						>
							{commitLoading ? 'Сохранение...' : 'Завершить импорт'}
						</button>
					</div>
				</div>
			</div>
		</form>
	{/if}
</div>

<style>
	.kubeconfig-input {
		height: auto;
		min-width: 0;
		width: 100%;
		padding: 4px 8px 4px 4px;
		cursor: pointer;
	}
	.kubeconfig-input::file-selector-button {
		min-height: 34px;
		margin-inline-end: 10px;
		padding: 0 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		color: var(--text-bright);
		font: inherit;
		font-weight: 500;
		cursor: inherit;
	}
	.kubeconfig-input:not(:disabled):hover::file-selector-button {
		border-color: var(--border-focus);
	}
	.kubeconfig-input:focus-visible {
		outline: 2px solid var(--link);
		outline-offset: 2px;
	}
	.kubeconfig-input:disabled {
		cursor: wait;
	}
	.context-card {
		display: block;
		padding: 12px 14px;
		background: var(--bg-surface);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		cursor: pointer;
		transition: border-color var(--transition-fast), background var(--transition-fast);
	}
	.context-card:hover:not(.is-unsupported) {
		border-color: var(--border-focus);
	}
	.context-card.is-selected {
		border-color: var(--border-focus);
		background: var(--bg-selected);
	}
	.context-card.is-unsupported {
		opacity: 0.6;
		cursor: not-allowed;
		background: var(--bg-subtle);
	}
	.context-title {
		font-size: 13.5px;
	}
</style>
