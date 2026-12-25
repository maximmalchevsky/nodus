<script lang="ts">
	import { onDestroy } from 'svelte';
	import { AlertTriangle, Check, Copy, FilePenLine, RefreshCw, Trash2 } from '@lucide/svelte';
	import { api } from '../../api/client';
	import {
		checkYamlDraft,
		DRAFT_MAX_BYTES,
		formatDraftCheckError,
		isDraftAllowedResource,
		utf8ByteLength
	} from '../../api/draftCheck';
	import type { ActionResource } from '../../api/resourceActions';
	import { getSchema } from '../../resources/schemaRegistry';
	import {
		deleteYamlDraft,
		getYamlDraft,
		saveYamlDraft,
		yamlDraftsStore,
		type YamlDraft
	} from '../../stores/yamlDrafts';
	import { localeStore, tr } from '../../i18n';

	type VerifyState = 'idle' | 'checking' | 'ok' | 'conflict' | 'error';

	interface Props {
		clusterId: string;
		resource: ActionResource;
		apiVersion?: string;
		kindName?: string;
		namespace: string;
		name: string;
		currentUid: string;
		currentResourceVersion: string;
		actionsEnabled?: boolean;
		clusterProtected?: boolean;
		onEditStart?: () => void;
		onOpenPreview?: (draft: { yaml: string; uid: string; resourceVersion: string }) => void;
	}

	let {
		clusterId,
		resource,
		apiVersion,
		kindName,
		namespace,
		name,
		currentUid,
		currentResourceVersion,
		actionsEnabled = false,
		clusterProtected = false,
		onEditStart,
		onOpenPreview
	}: Props = $props();

	let loc = $derived($localeStore);
	let allowed = $derived(
		isDraftAllowedResource(resource) &&
			Boolean(clusterId && namespace && namespace !== '*' && namespace !== '_cluster' && name)
	);
	let baseTargetKey = $derived(JSON.stringify([clusterId, resource, namespace, name]));
	let savedDraft = $derived(
		allowed ? getYamlDraft(clusterId, resource, namespace, name, $yamlDraftsStore) : null
	);

	let editorOpen = $state(false);
	let editorYaml = $state('');
	let editorBaseUid = $state('');
	let editorBaseRv = $state('');
	let checking = $state(false);
	let statusMessage = $state('');
	let errorMessage = $state('');
	let copied = $state(false);
	let copiedEdits = $state(false);

	let verifyState = $state<VerifyState>('idle');
	let verifiedUid = $state('');
	let verifiedRv = $state('');
	let verifiedJson = $state('');
	let verifyError = $state('');

	// A new unsaved editor needs a snapshot only once its base no longer matches the watch.
	let verificationBase = $derived(
		savedDraft ??
			(editorOpen && (editorBaseUid !== currentUid || editorBaseRv !== currentResourceVersion)
				? { uid: editorBaseUid, resourceVersion: editorBaseRv }
				: null)
	);
	let observation = $derived(JSON.stringify([currentUid, currentResourceVersion]));

	let latestObservedUid = $derived(
		verifyState === 'conflict' && verifiedUid ? verifiedUid : currentUid
	);
	let latestObservedRv = $derived(
		verifyState === 'conflict' && verifiedRv ? verifiedRv : currentResourceVersion
	);
	let identityMismatch = $derived(
		Boolean(
			savedDraft &&
				(savedDraft.uid !== currentUid ||
					savedDraft.resourceVersion !== currentResourceVersion ||
					verifyState === 'conflict')
		)
	);
	let editorIdentityMismatch = $derived(
		Boolean(
			editorOpen &&
				editorBaseUid &&
				editorBaseRv &&
				(editorBaseUid !== currentUid ||
					editorBaseRv !== currentResourceVersion ||
					(verifyState === 'conflict' &&
						(verifiedUid !== editorBaseUid || verifiedRv !== editorBaseRv)))
		)
	);
	let canEditExisting = $derived(
		Boolean(savedDraft && !identityMismatch && verifyState === 'ok')
	);
	let canPreview = $derived(
		Boolean(
			savedDraft &&
				!editorOpen &&
				!identityMismatch &&
				verifyState === 'ok' &&
				verifiedUid === savedDraft.uid &&
				verifiedRv === savedDraft.resourceVersion &&
				actionsEnabled &&
				!clusterProtected &&
				onOpenPreview
		)
	);

	let checkController: AbortController | null = null;
	let checkGen = 0;
	let verifyController: AbortController | null = null;
	let verifyGen = 0;
	let copyTimer: ReturnType<typeof setTimeout> | undefined;
	let copyEditsTimer: ReturnType<typeof setTimeout> | undefined;
	let lastBaseTarget = '';
	let lastVerifiedDraftStamp = '';
	let lastObservation = '';
	let freshlySavedStamp = '';
	let unmounted = false;

	let editorBytes = $derived(utf8ByteLength(editorYaml));

	function draftStamp(draft: YamlDraft | null): string {
		return draft ? `${draft.key}|${draft.uid}|${draft.resourceVersion}` : '';
	}

	function buildPatchTemplate(): string {
		const schema = getSchema(resource);
		const effectiveApiVersion = apiVersion?.trim() || schema.apiVersion;
		const effectiveKind = kindName?.trim() || schema.kind;
		return `apiVersion: ${effectiveApiVersion}\nkind: ${effectiveKind}\nmetadata:\n  name: ${JSON.stringify(name)}\n  namespace: ${JSON.stringify(namespace)}\n`;
	}

	function abortCheck() {
		checkGen += 1;
		checkController?.abort();
		checkController = null;
		checking = false;
	}

	function abortVerify() {
		verifyGen += 1;
		verifyController?.abort();
		verifyController = null;
		verifiedJson = '';
	}

	async function verifyDraft(draft: Pick<YamlDraft, 'uid' | 'resourceVersion'>) {
		const expectedTarget = baseTargetKey;
		const expectedStamp = draftStamp(savedDraft);
		const expectedObservation = observation;
		abortVerify();
		const gen = ++verifyGen;
		const ac = new AbortController();
		verifyController = ac;
		verifyState = 'checking';
		verifyError = '';
		verifiedUid = '';
		verifiedRv = '';

		const stillCurrent = () =>
			!unmounted &&
			gen === verifyGen &&
			!ac.signal.aborted &&
			baseTargetKey === expectedTarget &&
			observation === expectedObservation &&
			draftStamp(savedDraft) === expectedStamp;

		try {
			const fresh = await api.getResource(clusterId, resource, namespace, name, ac.signal);
			if (!stillCurrent()) return;
			const fUid = typeof fresh?.metadata?.uid === 'string' ? fresh.metadata.uid.trim() : '';
			const fRv =
				typeof fresh?.metadata?.resourceVersion === 'string'
					? fresh.metadata.resourceVersion.trim()
					: '';
			const fName = typeof fresh?.metadata?.name === 'string' ? fresh.metadata.name.trim() : '';
			const fNs =
				typeof fresh?.metadata?.namespace === 'string' ? fresh.metadata.namespace.trim() : '';
			const schema = getSchema(resource);
			if (
				!fUid ||
				!fRv ||
				fName !== name ||
				fNs !== namespace ||
				fresh.kind !== schema.kind ||
				fresh.apiVersion !== schema.apiVersion
			) {
				verifyState = 'error';
				verifyError = tr(
					loc,
					'В ответе сервера отсутствуют или не совпадают данные объекта. Повторите проверку.',
					'The server returned an incomplete or mismatched resource identity. Retry the check.'
				);
				return;
			}
			verifiedUid = fUid;
			verifiedRv = fRv;
			if (fUid !== draft.uid || fRv !== draft.resourceVersion) {
				verifiedJson = JSON.stringify(fresh, null, 2);
				verifyState = 'conflict';
				return;
			}
			if (fUid !== currentUid || fRv !== currentResourceVersion) {
				verifyState = 'error';
				verifyError = tr(
					loc,
					'Версии объекта в ответе сервера и в инспекторе не совпадают. Повторите проверку.',
					'The server and inspector report different resource versions. Retry the check.'
				);
				return;
			}
			verifyState = 'ok';
		} catch {
			if (!stillCurrent()) return;
			verifyState = 'error';
			verifyError = tr(
				loc,
				'Не удалось проверить актуальную версию объекта. Повторите проверку.',
				'Failed to verify the current resource version. Retry the check.'
			);
		} finally {
			if (verifyController === ac) {
				verifyController = null;
			}
		}
	}

	function openEditor() {
		if (!allowed) return;
		if (savedDraft) {
			if (!canEditExisting) return;
		} else if (!currentUid || !currentResourceVersion) {
			return;
		}
		abortCheck();
		onEditStart?.();
		statusMessage = '';
		errorMessage = '';
		editorBaseUid = savedDraft ? savedDraft.uid : currentUid;
		editorBaseRv = savedDraft ? savedDraft.resourceVersion : currentResourceVersion;
		editorYaml = savedDraft ? savedDraft.yaml : buildPatchTemplate();
		editorOpen = true;
	}

	function closeEditor() {
		abortCheck();
		editorOpen = false;
		editorBaseUid = '';
		editorBaseRv = '';
		errorMessage = '';
	}

	function handleEditorInput(event: Event) {
		if (editorIdentityMismatch) return;
		editorYaml = (event.currentTarget as HTMLTextAreaElement).value;
		if (checking) abortCheck();
		statusMessage = '';
		errorMessage = '';
	}

	async function validateAndSave() {
		if (
			!allowed ||
			!editorOpen ||
			!editorBaseUid ||
			!editorBaseRv ||
			editorIdentityMismatch ||
			checking
		) {
			return;
		}
		const submittedYaml = editorYaml;
		const submittedUid = editorBaseUid;
		const submittedRv = editorBaseRv;
		const submittedTarget = baseTargetKey;
		const submittedResource = resource;
		const submittedCluster = clusterId;
		const submittedNs = namespace;
		const submittedName = name;

		statusMessage = '';
		errorMessage = '';

		if (!submittedYaml.trim()) {
			errorMessage = tr(loc, 'Введите YAML черновика.', 'Enter draft YAML.');
			return;
		}
		if (utf8ByteLength(submittedYaml) > DRAFT_MAX_BYTES) {
			errorMessage = tr(
				loc,
				'Черновик превышает лимит 128 КиБ и не был сохранён.',
				'Draft exceeds the 128 KiB limit and was not saved.'
			);
			return;
		}

		abortCheck();
		const gen = ++checkGen;
		const ac = new AbortController();
		checkController = ac;
		checking = true;

		try {
			const res = await checkYamlDraft(
				submittedCluster,
				{
					resource: submittedResource,
					namespace: submittedNs,
					name: submittedName,
					yaml: submittedYaml
				},
				ac.signal
			);
			if (
				unmounted ||
				gen !== checkGen ||
				ac.signal.aborted ||
				baseTargetKey !== submittedTarget ||
				editorYaml !== submittedYaml ||
				editorBaseUid !== submittedUid ||
				editorBaseRv !== submittedRv
			) {
				return;
			}
			// Never silently rebase or save if the live object identity shifted during validation.
			if (
				currentUid !== submittedUid ||
				currentResourceVersion !== submittedRv ||
				(verifyState === 'conflict' &&
					(verifiedUid !== submittedUid || verifiedRv !== submittedRv))
			) {
				errorMessage = tr(
					loc,
					'Объект изменился во время проверки. Устаревший черновик не сохранён — скопируйте правки вручную.',
					'The resource changed during validation. The stale draft was not saved — copy your edits manually.'
				);
				return;
			}
			if (res.valid !== true) {
				errorMessage = tr(
					loc,
					'Черновик не прошёл проверку и не был сохранён.',
					'Draft failed validation and was not saved.'
				);
				return;
			}
			const nextStamp = `${JSON.stringify([submittedCluster, submittedResource, submittedNs, submittedName])}|${submittedUid}|${submittedRv}`;
			freshlySavedStamp = nextStamp;
			const saved = saveYamlDraft({
				clusterId: submittedCluster,
				resource: submittedResource,
				namespace: submittedNs,
				name: submittedName,
				uid: submittedUid,
				resourceVersion: submittedRv,
				yaml: submittedYaml
			});
			if (!saved.ok) {
				freshlySavedStamp = '';
				errorMessage = tr(
					loc,
					'Не удалось сохранить черновик в памяти вкладки.',
					'Unable to save draft in tab memory.'
				);
				return;
			}
			editorOpen = false;
			editorBaseUid = '';
			editorBaseRv = '';
			statusMessage = tr(
				loc,
				'Черновик проверен локально и сохранён в памяти вкладки.',
				'Draft validated locally and saved in tab memory.'
			);
		} catch (err) {
			if (
				unmounted ||
				gen !== checkGen ||
				ac.signal.aborted ||
				baseTargetKey !== submittedTarget ||
				editorYaml !== submittedYaml
			) {
				return;
			}
			if (err instanceof Error && err.name === 'AbortError') return;
			errorMessage = formatDraftCheckError(err, submittedNs, loc);
		} finally {
			if (checkController === ac) {
				checkController = null;
				checking = false;
			}
		}
	}

	function handleDiscard() {
		abortCheck();
		abortVerify();
		deleteYamlDraft(clusterId, resource, namespace, name);
		editorOpen = false;
		editorBaseUid = '';
		editorBaseRv = '';
		verifyState = 'idle';
		verifiedUid = '';
		verifiedRv = '';
		verifyError = '';
		freshlySavedStamp = '';
		lastVerifiedDraftStamp = '';
		errorMessage = '';
		statusMessage = tr(loc, 'Черновик удалён.', 'Draft discarded.');
	}

	async function handleCopyDraft() {
		if (!savedDraft) return;
		try {
			await navigator.clipboard.writeText(savedDraft.yaml);
			copied = true;
			if (copyTimer) clearTimeout(copyTimer);
			copyTimer = setTimeout(() => {
				copied = false;
			}, 2000);
		} catch {
			errorMessage = tr(loc, 'Не удалось скопировать черновик.', 'Failed to copy draft.');
		}
	}

	async function handleCopyEdits() {
		if (!editorYaml) return;
		try {
			await navigator.clipboard.writeText(editorYaml);
			copiedEdits = true;
			if (copyEditsTimer) clearTimeout(copyEditsTimer);
			copyEditsTimer = setTimeout(() => {
				copiedEdits = false;
			}, 2000);
		} catch {
			errorMessage = tr(loc, 'Не удалось скопировать правки.', 'Failed to copy edits.');
		}
	}

	function handleRetryVerify() {
		if (!verificationBase || verifyState === 'checking') return;
		void verifyDraft(verificationBase);
	}

	function handleOpenPreview() {
		if (
			!savedDraft ||
			editorOpen ||
			identityMismatch ||
			verifyState !== 'ok' ||
			verifiedUid !== savedDraft.uid ||
			verifiedRv !== savedDraft.resourceVersion ||
			!canPreview ||
			!onOpenPreview
		) {
			return;
		}
		onOpenPreview({
			yaml: savedDraft.yaml,
			uid: savedDraft.uid,
			resourceVersion: savedDraft.resourceVersion
		});
	}

	$effect(() => {
		const target = baseTargetKey;
		if (target !== lastBaseTarget) {
			lastBaseTarget = target;
			abortCheck();
			abortVerify();
			editorOpen = false;
			editorYaml = '';
			editorBaseUid = '';
			editorBaseRv = '';
			verifyState = 'idle';
			verifiedUid = '';
			verifiedRv = '';
			verifyError = '';
			freshlySavedStamp = '';
			lastVerifiedDraftStamp = '';
			lastObservation = '';
			statusMessage = '';
			errorMessage = '';
			copied = false;
			copiedEdits = false;
		}
	});

	$effect(() => {
		const draft = verificationBase;
		const stamp = draftStamp(savedDraft);
		if (!draft) {
			if (lastObservation !== '') {
				abortVerify();
				lastVerifiedDraftStamp = '';
				lastObservation = '';
				verifyState = 'idle';
				verifiedUid = '';
				verifiedRv = '';
				verifyError = '';
			}
			return;
		}
		if (stamp === lastVerifiedDraftStamp && observation === lastObservation) return;
		lastVerifiedDraftStamp = stamp;
		lastObservation = observation;
		if (stamp && stamp === freshlySavedStamp) {
			freshlySavedStamp = '';
			if (currentUid === draft.uid && currentResourceVersion === draft.resourceVersion) {
				verifyState = 'ok';
				verifiedUid = draft.uid;
				verifiedRv = draft.resourceVersion;
				verifyError = '';
				return;
			}
		}
		void verifyDraft(draft);
	});

	$effect(() => {
		if (editorOpen && editorIdentityMismatch && checking) {
			abortCheck();
			errorMessage = tr(
				loc,
				'Объект изменился во время проверки. Устаревший черновик не сохранён — скопируйте правки вручную.',
				'The resource changed during validation. The stale draft was not saved — copy your edits manually.'
			);
		}
	});

	onDestroy(() => {
		unmounted = true;
		abortCheck();
		abortVerify();
		if (copyTimer) clearTimeout(copyTimer);
		if (copyEditsTimer) clearTimeout(copyEditsTimer);
	});
</script>

{#snippet currentObject()}
	<div class="draft-compare-col">
		<div class="draft-compare-label">
			{tr(loc, 'Текущий объект', 'Current object')}{verifiedJson ? ' (JSON)' : ''}
		</div>
		{#if verifiedJson}
			<pre class="draft-pre">{verifiedJson}</pre>
		{:else if verifyState === 'checking'}
			<span class="draft-meta">{tr(loc, 'Загрузка…', 'Loading…')}</span>
		{:else}
			<span class="draft-meta">{tr(loc, 'Текущий объект недоступен.', 'Current object unavailable.')}</span>
		{/if}
	</div>
{/snippet}

{#if allowed}
	<section class="draft-panel" data-testid="yaml-draft-panel" aria-label={tr(loc, 'Черновик YAML', 'YAML draft')}>
		<div class="draft-head">
			<div class="draft-head-info">
				<span class="draft-title">{tr(loc, 'Черновик правки', 'Edit draft')}</span>
				<span class="draft-meta">
					{tr(
						loc,
						'Только в памяти вкладки — сбрасывается при перезагрузке. Не запускает preview или apply автоматически.',
						'In tab memory only — cleared on reload. Never previews or applies automatically.'
					)}
				</span>
			</div>
			<div class="draft-actions">
				{#if !editorOpen && (!savedDraft ? Boolean(currentUid && currentResourceVersion) : canEditExisting)}
					<button type="button" class="hdr-btn" onclick={openEditor}>
						<FilePenLine size={13} aria-hidden="true" />
						<span>{savedDraft ? tr(loc, 'Изменить черновик', 'Edit draft') : tr(loc, 'Создать черновик', 'New draft')}</span>
					</button>
				{/if}
				{#if verificationBase && verifyState === 'error'}
					<button type="button" class="hdr-btn" onclick={handleRetryVerify}>
						<RefreshCw size={13} aria-hidden="true" />
						<span>{tr(loc, 'Повторить проверку', 'Retry check')}</span>
					</button>
				{/if}
				{#if savedDraft && !editorOpen}
					<button type="button" class="hdr-btn" onclick={handleCopyDraft}>
						{#if copied}
							<Check size={13} style="color: var(--status-running);" aria-hidden="true" />
							<span>{tr(loc, 'Скопировано', 'Copied')}</span>
						{:else}
							<Copy size={13} aria-hidden="true" />
							<span>{tr(loc, 'Копировать черновик', 'Copy draft')}</span>
						{/if}
					</button>
					{#if canPreview}
						<button type="button" class="hdr-btn" onclick={handleOpenPreview}>
							<span>{tr(loc, 'Предпросмотр правки', 'Preview edit')}</span>
						</button>
					{/if}
					<button type="button" class="hdr-btn" onclick={handleDiscard}>
						<Trash2 size={13} aria-hidden="true" />
						<span>{tr(loc, 'Удалить черновик', 'Discard draft')}</span>
					</button>
				{/if}
			</div>
		</div>

		{#if errorMessage}
			<p class="draft-alert draft-alert-error" role="alert">{errorMessage}</p>
		{/if}
		{#if statusMessage}
			<p class="draft-alert draft-alert-ok" role="status">{statusMessage}</p>
		{/if}

		{#if savedDraft && !editorOpen && verifyState === 'checking'}
			<p class="draft-saved-meta" role="status">
				{tr(loc, 'Проверка актуальной версии объекта…', 'Verifying current resource version…')}
			</p>
		{/if}
		{#if verificationBase && verifyState === 'error' && verifyError}
			<p class="draft-alert draft-alert-warn" role="alert" data-testid="yaml-draft-verify-error">
				{verifyError}
			</p>
		{/if}

		{#if savedDraft && identityMismatch && !editorOpen}
			<div class="draft-conflict" role="alert" data-testid="yaml-draft-conflict">
				<div class="draft-conflict-head">
					<AlertTriangle size={14} aria-hidden="true" />
					<span>
						{tr(
							loc,
							'Конфликт версий: объект изменился после сохранения черновика. Редактирование и предпросмотр заблокированы — сверьте изменения вручную, скопируйте черновик или удалите его.',
							'Version conflict: the resource changed after this draft was saved. Editing and preview are blocked — reconcile manually, copy the draft, or discard it.'
						)}
					</span>
				</div>
				<div class="draft-conflict-meta mono">
					<span>{tr(loc, 'Черновик:', 'Draft:')} uid={savedDraft.uid}, rv={savedDraft.resourceVersion}</span>
					<span>{tr(loc, 'Текущий:', 'Current:')} uid={latestObservedUid || '—'}, rv={latestObservedRv || '—'}</span>
				</div>
				<div class="draft-compare-grid">
					{@render currentObject()}
					<div class="draft-compare-col">
						<div class="draft-compare-label">{tr(loc, 'Сохранённый черновик', 'Saved draft')}</div>
						<pre class="draft-pre">{savedDraft.yaml}</pre>
					</div>
				</div>
			</div>
		{:else if savedDraft && !editorOpen}
			<p class="draft-saved-meta mono">
				{tr(loc, 'Сохранён для', 'Saved for')} uid={savedDraft.uid}, rv={savedDraft.resourceVersion}
			</p>
		{/if}

		{#if editorOpen}
			<div class="draft-editor">
				{#if editorIdentityMismatch}
					<div class="draft-conflict" role="alert" data-testid="yaml-draft-editor-conflict">
						<div class="draft-conflict-head">
							<AlertTriangle size={14} aria-hidden="true" />
							<span>
								{tr(
									loc,
									'Конфликт версий: объект изменился во время редактирования. Сохранение заблокировано — скопируйте ваши правки вручную и сверьте их с текущим объектом.',
									'Version conflict: the resource changed while editing. Saving is blocked — copy your edits manually and reconcile with the current object.'
								)}
							</span>
						</div>
						<div class="draft-conflict-meta mono">
							<span>{tr(loc, 'База редактора:', 'Editor base:')} uid={editorBaseUid}, rv={editorBaseRv}</span>
							<span>{tr(loc, 'Текущий:', 'Current:')} uid={latestObservedUid || '—'}, rv={latestObservedRv || '—'}</span>
						</div>
						<div class="draft-compare-grid">
							{@render currentObject()}
							<div class="draft-compare-col">
								<div class="draft-compare-label">{tr(loc, 'Ваши правки (не сохранены)', 'Your edits (unsaved)')}</div>
								<textarea
									class="draft-textarea mono"
									rows="10"
									spellcheck="false"
									readonly
									value={editorYaml}
									aria-label={tr(loc, 'YAML черновика', 'Draft YAML')}
								></textarea>
							</div>
						</div>
					</div>
				{:else}
					<p class="draft-meta draft-hint">
						{tr(
							loc,
							'Укажите только изменяемые поля (например, data или spec). Живой YAML доступен ниже.',
							'Specify only fields to update (for example, data or spec). Live YAML remains visible below.'
						)}
					</p>
					<textarea
						class="draft-textarea mono"
						rows="10"
						spellcheck="false"
						value={editorYaml}
						oninput={handleEditorInput}
						aria-label={tr(loc, 'YAML черновика', 'Draft YAML')}
					></textarea>
				{/if}
				<div class="draft-editor-foot">
					<span class="draft-meta tabular-num">
						{editorBytes} / {DRAFT_MAX_BYTES} B
					</span>
					<div class="draft-actions">
						<button type="button" class="hdr-btn" onclick={handleCopyEdits} disabled={!editorYaml}>
							{#if copiedEdits}
								<Check size={13} style="color: var(--status-running);" aria-hidden="true" />
								<span>{tr(loc, 'Скопировано', 'Copied')}</span>
							{:else}
								<Copy size={13} aria-hidden="true" />
								<span>{tr(loc, 'Копировать правки', 'Copy edits')}</span>
							{/if}
						</button>
						{#if savedDraft}
							<button type="button" class="hdr-btn" onclick={handleDiscard}>
								<Trash2 size={13} aria-hidden="true" />
								<span>{tr(loc, 'Удалить черновик', 'Discard draft')}</span>
							</button>
						{/if}
						<button type="button" class="hdr-btn" onclick={closeEditor} disabled={checking}>
							{tr(loc, 'Отмена', 'Cancel')}
						</button>
						<button
							type="button"
							class="hdr-btn draft-save-btn"
							onclick={validateAndSave}
							disabled={checking || editorIdentityMismatch || !editorBaseUid || !editorBaseRv}
						>
							{checking
								? tr(loc, 'Проверка…', 'Validating…')
								: tr(loc, 'Проверить и сохранить', 'Validate & save')}
						</button>
					</div>
				</div>
			</div>
		{/if}
	</section>
{/if}

<style>
	.draft-panel {
		display: flex;
		flex-direction: column;
		min-width: 0;
		flex-shrink: 0;
		overflow-wrap: anywhere;
		gap: 8px;
		padding: 10px 12px;
		border-bottom: 1px solid var(--border);
		background: var(--bg-subtle, var(--bg-card));
	}
	.draft-head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 10px;
		flex-wrap: wrap;
	}
	.draft-head-info {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.draft-title {
		font-size: 12px;
		font-weight: 600;
		color: var(--text-bright);
	}
	.draft-meta {
		font-size: 11px;
		color: var(--text-muted);
	}
	.draft-hint {
		margin: 0;
	}
	.draft-saved-meta {
		margin: 0;
		font-size: 11px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}
	.draft-actions {
		display: flex;
		min-width: 0;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}
	.draft-actions .hdr-btn {
		max-width: 100%;
		height: auto;
		min-height: 28px;
		white-space: normal;
	}
	.draft-alert {
		margin: 0;
		padding: 6px 10px;
		border-left: 2px solid var(--border);
		font-size: 12px;
	}
	.draft-alert-error {
		border-left-color: var(--status-error);
		color: var(--status-error);
	}
	.draft-alert-warn {
		border-left-color: var(--status-warn);
		color: var(--status-warn);
	}
	.draft-alert-ok {
		border-left-color: var(--status-running);
		color: var(--status-running);
	}
	.draft-conflict {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 8px 10px;
		border: 1px solid var(--status-warn);
		border-radius: var(--radius-sm);
	}
	.draft-conflict-head {
		display: flex;
		align-items: flex-start;
		gap: 6px;
		font-size: 12px;
		color: var(--status-warn);
	}
	.draft-conflict-meta {
		display: flex;
		flex-direction: column;
		gap: 2px;
		font-size: 11px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}
	.draft-compare-grid {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(220px, 100%), 1fr));
		gap: 8px;
	}
	.draft-compare-col {
		display: flex;
		flex-direction: column;
		gap: 4px;
		min-width: 0;
	}
	.draft-compare-label {
		font-size: 11px;
		font-weight: 600;
		color: var(--text-muted);
	}
	.draft-pre {
		margin: 0;
		padding: 8px;
		max-height: 240px;
		overflow: auto;
		font-family: var(--font-mono);
		font-size: 11px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		user-select: text;
	}
	.draft-editor {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.draft-textarea {
		width: 100%;
		min-height: 160px;
		padding: 8px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-bright);
		font-size: 11.5px;
		resize: vertical;
	}
	.draft-editor-foot {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
	}
	.draft-save-btn {
		border-color: var(--status-running);
		color: var(--text-bright);
	}
	.mono {
		font-family: var(--font-mono);
	}
</style>
