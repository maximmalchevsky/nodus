<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { ArrowLeft, FolderOpen, Upload } from '@lucide/svelte';
	import { api } from '$lib/api/client';
	import type { ImportContext, ImportPreview, MountItem } from '$lib/api/types';
	import { loadClusters } from '$lib/stores/clusters';
	import { localeStore, tr } from '$lib/i18n';

	let loc = $derived($localeStore);
	let step = $state<'source' | 'preview'>('source');
	let importSource = $state<'upload' | 'mount'>('upload');

	let selectedFile = $state<File | null>(null);
	let uploadLoading = $state(false);

	let mounts = $state<MountItem[]>([]);
	let selectedMountId = $state<string>('');
	let mountsLoading = $state(false);

	let preview = $state<ImportPreview | null>(null);
	let selectedContextName = $state<string>('');
	let displayName = $state<string>('');
	let confirmInsecureTLS = $state<boolean>(false);
	let commitLoading = $state(false);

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
			errorMessage = tr(loc, 'Размер файла превышает лимит 2 МиБ', 'File size exceeds the 2 MiB limit');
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
			errorMessage = err?.message || tr(loc, 'Не удалось обработать файл kubeconfig', 'Failed to parse kubeconfig file');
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
			errorMessage = err?.message || tr(loc, 'Не удалось подключить смонтированный kubeconfig', 'Failed to mount kubeconfig');
		} finally {
			uploadLoading = false;
		}
	}

	function handlePreviewReceived(p: ImportPreview) {
		preview = p;
		step = 'preview';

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
			errorMessage = tr(
				loc,
				'Для продолжения необходимо подтвердить небезопасный TLS без проверки сертификата',
				'Confirm insecure TLS without certificate verification to continue'
			);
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
			errorMessage = err?.message || tr(loc, 'Не удалось зафиксировать подключение к кластеру', 'Failed to save cluster connection');
		} finally {
			commitLoading = false;
		}
	}
</script>

<div class="form-scroll">
	<div class="form-content">
		<header class="page-header-row form-header">
			<div>
				<h1 class="page-title">{tr(loc, 'Импорт kubeconfig', 'Import kubeconfig')}</h1>
				<p class="page-subtitle">{tr(loc, 'Локальный файл или смонтированная конфигурация (токен или сертификат)', 'Local file or mounted configuration (token or client certificate)')}</p>
			</div>
			<a href="/clusters" class="hdr-btn hdr-btn-quiet">
				<ArrowLeft size={14} aria-hidden="true" />{tr(loc, 'К подключениям', 'Connections')}
			</a>
		</header>

		{#if errorMessage}
			<p class="form-error" role="alert">{errorMessage}</p>
		{/if}

		{#if step === 'source'}
			<form onsubmit={importSource === 'upload' ? handleUploadSubmit : handleMountSubmit}>
				{#if mounts.length > 0}
					<fieldset class="form-row-fieldset" disabled={uploadLoading}>
						<legend>{tr(loc, 'Источник', 'Source')}</legend>
						<div class="segmented-options">
							<label class="seg-option">
								<input
									type="radio"
									name="importSource"
									value="upload"
									checked={importSource === 'upload'}
									onchange={() => {
										importSource = 'upload';
										errorMessage = null;
									}}
								/>
								<span><Upload size={14} aria-hidden="true" />{tr(loc, 'Файл kubeconfig', 'Kubeconfig file')}</span>
							</label>
							<label class="seg-option">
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
								<span><FolderOpen size={14} aria-hidden="true" />{tr(loc, 'Mount-каталог', 'Mount directory')}</span>
							</label>
						</div>
					</fieldset>
				{/if}

				{#if importSource === 'upload'}
					<div class="form-row-field">
						<div class="form-field-meta">
							<label class="form-label" for="kubeconfig-file">{tr(loc, 'Файл kubeconfig', 'Kubeconfig file')}</label>
							<p id="kubeconfig-hint" class="form-hint">{tr(loc, 'YAML до 2 МиБ · inline токены и сертификаты, без exec-плагинов.', 'YAML up to 2 MiB · inline tokens and certs, no exec plugins.')}</p>
						</div>
						<div class="form-field-control">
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
						</div>
					</div>

					<div class="form-actions">
						<button type="submit" class="btn btn-primary" disabled={!selectedFile || uploadLoading}>
							{uploadLoading ? tr(loc, 'Обработка…', 'Parsing…') : tr(loc, 'Продолжить', 'Continue')}
						</button>
					</div>
				{:else}
					<div class="form-row-field">
						<div class="form-field-meta">
							<label class="form-label" for="mount-select">{tr(loc, 'Смонтированная конфигурация', 'Mounted configuration')}</label>
							<p class="form-hint">{tr(loc, 'Только чтение из каталога монтирования.', 'Read-only access from the mount directory.')}</p>
						</div>
						<div class="form-field-control">
							<select
								id="mount-select"
								class="select"
								bind:value={selectedMountId}
								disabled={mountsLoading || uploadLoading}
								required
							>
								{#each mounts as m (m.id)}
									<option value={m.id}>{m.label || m.id}</option>
								{/each}
							</select>
						</div>
					</div>

					<div class="form-actions">
						<button type="submit" class="btn btn-primary" disabled={!selectedMountId || uploadLoading}>
							{uploadLoading ? tr(loc, 'Чтение…', 'Reading…') : tr(loc, 'Продолжить', 'Continue')}
						</button>
					</div>
				{/if}
			</form>
		{:else if step === 'preview' && preview}
			<form onsubmit={handleCommit}>
				<div class="form-section-head">
					<h2 class="form-section-title">{tr(loc, 'Контексты', 'Contexts')} ({preview.contexts.length})</h2>
					<button
						type="button"
						class="hdr-btn hdr-btn-quiet"
						onclick={() => {
							step = 'source';
							preview = null;
							errorMessage = null;
						}}
					>
						<ArrowLeft size={13} aria-hidden="true" />{tr(loc, 'Назад к источнику', 'Back to source')}
					</button>
				</div>

				<div class="context-list" role="radiogroup" aria-label={tr(loc, 'Доступные контексты', 'Available contexts')}>
					{#each preview.contexts as ctx (ctx.name)}
						<label
							class="context-row"
							class:is-selected={selectedContextName === ctx.name}
							class:is-unsupported={!ctx.supported}
						>
							<input
								type="radio"
								name="contextName"
								value={ctx.name}
								disabled={!ctx.supported}
								checked={selectedContextName === ctx.name}
								onchange={() => {
									selectedContextName = ctx.name;
									displayName = ctx.name;
									confirmInsecureTLS = false;
								}}
							/>
							<div class="context-row-body">
								<div class="context-row-head">
									<span class="context-row-name">{ctx.name}</span>
									<span class={ctx.supported ? 'status-running' : 'status-error'}>
										{ctx.supported ? tr(loc, 'Доступен', 'Available') : tr(loc, 'Не поддерживается', 'Unsupported')}
									</span>
								</div>
								<div class="context-row-meta">
									{ctx.server} · auth: {ctx.authType}
								</div>
								{#if ctx.insecureTLS}
									<div class="context-row-warn">{tr(loc, 'insecure-skip-tls-verify (без проверки CA)', 'insecure-skip-tls-verify (CA check skipped)')}</div>
								{/if}
								{#if !ctx.supported && ctx.reason}
									<div class="context-row-err">{ctx.reason}</div>
								{/if}
							</div>
						</label>
					{/each}
				</div>

				{#if selectedContext}
					<div class="form-row-field">
						<div class="form-field-meta">
							<label class="form-label" for="display-name">{tr(loc, 'Отображаемое имя', 'Display name')}</label>
							<p class="form-hint">{tr(loc, 'Используется в шапке и списке подключений.', 'Shown in the header and connections list.')}</p>
						</div>
						<div class="form-field-control">
							<input
								id="display-name"
								type="text"
								class="input"
								bind:value={displayName}
								placeholder={selectedContext.name}
								required
							/>
						</div>
					</div>

					{#if selectedContext.insecureTLS}
						<div class="form-tls-confirm">
							<label class="tls-check-label">
								<input type="checkbox" bind:checked={confirmInsecureTLS} required />
								<span>
									{tr(
										loc,
										`Подтверждаю подключение без проверки TLS-сертификата (insecure-skip-tls-verify) для контекста ${selectedContext.name}`,
										`Confirm connecting without TLS certificate verification (insecure-skip-tls-verify) for context ${selectedContext.name}`
									)}
								</span>
							</label>
						</div>
					{/if}
				{/if}

				<div class="form-actions">
					<button
						type="submit"
						class="btn btn-primary"
						disabled={!selectedContext || (selectedContext.insecureTLS && !confirmInsecureTLS) || commitLoading}
					>
						{commitLoading ? tr(loc, 'Сохранение…', 'Saving…') : tr(loc, 'Подключить', 'Connect')}
					</button>
				</div>
			</form>
		{/if}
	</div>
</div>

<style>
	.form-scroll {
		flex: 1;
		min-height: 0;
		overflow-y: auto;
		padding: 16px 20px 32px;
	}

	.form-content {
		max-width: 720px;
	}

	.form-header {
		padding-bottom: 12px;
		border-bottom: 1px solid var(--border);
	}

	.form-error {
		margin-top: 12px;
		padding: 8px 12px;
		border-left: 3px solid var(--status-error);
		background: var(--badge-danger-bg);
		color: var(--status-error);
		font-size: 12px;
		overflow-wrap: anywhere;
	}

	.form-row-fieldset,
	.form-row-field {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px 20px;
		min-width: 0;
		padding: 16px 0;
		border: 0;
		border-bottom: 1px solid var(--border-subtle);
	}

	legend,
	.form-label {
		font-weight: 500;
		color: var(--text-bright);
		font-size: 13px;
	}

	.form-field-meta {
		flex: 1 1 220px;
		min-width: 0;
	}

	.form-hint {
		margin-top: 2px;
		font-size: 12px;
		color: var(--text-muted);
	}

	.form-field-control {
		flex: 1 1 280px;
		min-width: 0;
		display: flex;
		justify-content: flex-end;
	}

	.form-field-control .input,
	.form-field-control .select {
		width: 100%;
		max-width: 340px;
	}

	.segmented-options {
		display: flex;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		padding: 2px;
		gap: 2px;
	}

	.seg-option {
		position: relative;
		flex: 1;
	}

	.seg-option input {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		opacity: 0;
		cursor: pointer;
	}

	.seg-option span {
		display: flex;
		align-items: center;
		justify-content: center;
		gap: 6px;
		padding: 0 12px;
		min-height: 28px;
		border-radius: var(--radius-sm);
		font-size: 12px;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.seg-option input:hover + span {
		background: var(--bg-hover);
	}

	.seg-option input:checked + span {
		background: var(--bg-selected);
		color: var(--text-bright);
		font-weight: 500;
	}

	.seg-option input:focus-visible + span {
		outline: 2px solid var(--focus-color);
	}

	.kubeconfig-input {
		height: auto;
		min-width: 0;
		padding: 4px 8px 4px 4px;
		cursor: pointer;
	}

	.kubeconfig-input::file-selector-button {
		min-height: 28px;
		margin-inline-end: 10px;
		padding: 0 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		color: var(--text-bright);
		font: inherit;
		font-size: 12px;
		font-weight: 500;
		cursor: inherit;
	}

	.form-section-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 16px 0 8px;
	}

	.form-section-title {
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.context-list {
		border-top: 1px solid var(--border);
	}

	.context-row {
		display: flex;
		align-items: flex-start;
		gap: 10px;
		padding: 12px 8px;
		border-bottom: 1px solid var(--border-subtle);
		cursor: pointer;
	}

	.context-row:hover:not(.is-unsupported) {
		background: var(--bg-hover);
	}

	.context-row.is-selected {
		background: var(--bg-selected);
	}

	.context-row.is-unsupported {
		opacity: 0.6;
		cursor: not-allowed;
	}

	.context-row input[type='radio'] {
		margin-top: 3px;
		accent-color: var(--accent);
	}

	.context-row-body {
		flex: 1;
		min-width: 0;
	}

	.context-row-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}

	.context-row-name {
		font-family: var(--font-mono);
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.context-row-meta {
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--text-muted);
		margin-top: 2px;
		overflow-wrap: anywhere;
	}

	.context-row-warn {
		font-size: 12px;
		color: var(--status-warn);
		margin-top: 4px;
	}

	.context-row-err {
		font-size: 12px;
		color: var(--status-error);
		margin-top: 4px;
	}

	.status-running { color: var(--status-running); font-size: 12px; font-weight: 500; }
	.status-error { color: var(--status-error); font-size: 12px; font-weight: 500; }

	.form-tls-confirm {
		padding: 12px 0;
		border-bottom: 1px solid var(--border-subtle);
	}

	.tls-check-label {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		font-size: 12px;
		color: var(--status-warn);
		cursor: pointer;
	}

	.tls-check-label input {
		margin-top: 2px;
		accent-color: var(--accent);
	}

	.form-actions {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: 12px;
		padding: 16px 0;
	}

	@media (max-width: 768px) {
		.form-scroll { padding: 12px 16px 24px; }
		.seg-option span { min-height: 40px; }
	}

	@media (max-width: 560px) {
		.form-row-fieldset,
		.form-row-field {
			flex-direction: column;
			align-items: stretch;
			gap: 8px;
		}
		.form-field-control {
			justify-content: stretch;
		}
		.form-field-control .input,
		.form-field-control .select {
			max-width: 100%;
		}
	}
</style>
