<script module lang="ts">
	let nextEditorId = 0;
</script>

<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { AlertTriangle, RefreshCw, X } from '@lucide/svelte';
	import type { DiscoveredResource, RawResource, ResourceTarget } from '../../api/types';
	import { getGenericYAML } from '../../api/discovery';
	import { commitCustomResource, previewCustomResource, type CustomDefinition, type CustomIntent } from '../../api/customResources';
	import { computeYamlDiff, type YamlDiffLine, type YamlDiffResult } from '../../resources/yamlDiff';
	import { localeStore, tr } from '../../i18n';
	import { apiVersionOf, buildCreateDraftYaml, buildCreateManifest, extractSpecForm, formatActionError } from './customResourceForm';

	interface Props {
		clusterId: string;
		descriptor: DiscoveredResource;
		definition: CustomDefinition;
		action: 'create' | 'edit' | 'delete';
		resource?: RawResource;
		namespace: string;
		onClose: () => void;
		onDone: (namespace: string, name: string) => void;
	}

	const MAX_DIFF_LINES = 800;
	const editorId = `cr-editor-${++nextEditorId}`;
	const titleId = `${editorId}-title`;

	let { clusterId, descriptor, definition, action, resource, namespace, onClose, onDone }: Props = $props();
	let loc = $derived($localeStore);

	const modeAction = untrack(() => action);
	const namespaced = untrack(() => descriptor.namespaced);
	const apiVersion = untrack(() => apiVersionOf(descriptor));
	const target: ResourceTarget = untrack(() => ({ group: descriptor.group, version: descriptor.version, resource: descriptor.resource }));
	const origName = untrack(() => resource?.metadata.name ?? '');
	const origNs = untrack(() => !namespaced ? '_cluster' : resource?.metadata.namespace || (namespace && namespace !== '*' && namespace !== '_cluster' ? namespace : ''));
	const origUid = untrack(() => resource?.metadata.uid ?? '');
	const origRv = untrack(() => resource?.metadata.resourceVersion ?? '');
	const specForm = untrack(() => modeAction === 'create' ? extractSpecForm(definition, descriptor.version) : { fields: [], defaults: {}, complexRequired: [], hasSchema: false, omittedOptionalCount: 0 });
	const canUseForm = modeAction === 'create' && specForm.fields.length > 0;

	let dialog = $state<HTMLDialogElement>();
	let name = $state(modeAction === 'create' ? '' : origName);
	let ns = $state(origNs);
	let formValues = $state<Record<string, string>>({ ...specForm.defaults });
	let editorMode = $state<'form' | 'yaml'>(canUseForm ? 'form' : 'yaml');
	let yamlDirty = $state(false);
	let yamlText = $state(modeAction === 'create' && !canUseForm ? untrack(() => buildCreateDraftYaml(descriptor, '', origNs, specForm, specForm.defaults, $localeStore)) : '');
	let confirmName = $state('');
	let loadingYaml = $state(false), loadError = $state(''), previewing = $state(false), committing = $state(false), actionError = $state('');
	let preview = $state<{ previewId: string; before: string; after: string; signature: string } | null>(null);
	let loadCtrl: AbortController | undefined, previewCtrl: AbortController | undefined, commitCtrl: AbortController | undefined;
	let loadGen = 0, previewGen = 0, destroyed = false, closed = false;

	let effectiveTarget = $derived({ name: modeAction === 'create' ? name.trim() : origName, namespace: namespaced ? (modeAction === 'create' ? ns.trim() : origNs) : '_cluster' });
	let currentSignature = $derived(JSON.stringify([modeAction, effectiveTarget.namespace, effectiveTarget.name, origUid, origRv, modeAction === 'delete' ? '' : modeAction === 'create' && editorMode === 'form' ? formValues : yamlText]));
	let activePreview = $derived(preview && preview.signature === currentSignature ? preview : null);
	let diffResult = $derived<YamlDiffResult | null>(activePreview ? computeYamlDiff(activePreview.before, activePreview.after) : null);
	let displayedHunks = $derived.by(() => {
		if (!diffResult || diffResult.status !== 'changed') return { hunks: [] as { header: string; lines: YamlDiffLine[] }[], truncated: false, total: 0 };
		const hunks: { header: string; lines: YamlDiffLine[] }[] = [];
		let shown = 0, total = 0;
		for (const h of diffResult.hunks) {
			total += h.lines.length;
			if (shown < MAX_DIFF_LINES) { hunks.push({ header: `@@ -${h.leftStart},${h.leftCount} +${h.rightStart},${h.rightCount} @@`, lines: h.lines.slice(0, MAX_DIFF_LINES - shown) }); shown += Math.min(h.lines.length, MAX_DIFF_LINES - shown); }
		}
		return { hunks, truncated: total > MAX_DIFF_LINES, total };
	});
	let busy = $derived(loadingYaml || previewing || committing);
	let missingTarget = $derived(modeAction !== 'create' && (!origName || (namespaced && !origNs)));
	let canCommit = $derived(Boolean(activePreview?.previewId) && !busy && !missingTarget && (modeAction !== 'delete' || confirmName === origName));
	let title = $derived(modeAction === 'create' ? tr(loc, `Создать ${descriptor.kind}`, `Create ${descriptor.kind}`) : modeAction === 'edit' ? tr(loc, `Изменить ${descriptor.kind}`, `Edit ${descriptor.kind}`) : tr(loc, `Удалить ${descriptor.kind}`, `Delete ${descriptor.kind}`));
	let commitLabel = $derived(modeAction === 'create' ? tr(loc, 'Создать', 'Create') : modeAction === 'edit' ? tr(loc, 'Применить', 'Apply') : tr(loc, 'Удалить', 'Delete'));

	function resetPreview() { previewGen++; previewCtrl?.abort(); previewCtrl = undefined; previewing = false; preview = null; actionError = ''; }
	function abortAll() { loadGen++; previewGen++; loadCtrl?.abort(); previewCtrl?.abort(); commitCtrl?.abort(); }
	function syncMetaDraft() {
		if (modeAction === 'create' && editorMode === 'yaml' && !yamlDirty) yamlText = buildCreateDraftYaml(descriptor, name, ns, specForm, formValues, loc);
		resetPreview();
	}
	function requestClose() {
		if (committing) return;
		abortAll();
		if (dialog?.open) dialog.close();
		else if (!closed && !destroyed) { closed = true; onClose(); }
	}
	function handleDialogClose() { abortAll(); if (!closed && !destroyed) { closed = true; onClose(); } }
	function switchMode(next: 'form' | 'yaml') {
		if (next === editorMode || (next === 'form' && yamlDirty)) return;
		if (next === 'yaml' && !yamlDirty) yamlText = buildCreateDraftYaml(descriptor, name, ns, specForm, formValues, loc);
		editorMode = next;
		resetPreview();
	}

	async function loadEditYaml() {
		if (missingTarget) { loadError = tr(loc, 'Не указан целевой объект для редактирования.', 'Target resource is missing for edit.'); return; }
		const g = ++loadGen;
		loadCtrl?.abort(); loadCtrl = new AbortController(); loadingYaml = true; loadError = '';
		try {
			const text = await getGenericYAML(clusterId, descriptor, origNs, origName, loadCtrl.signal);
			if (g === loadGen && !destroyed) yamlText = text;
		} catch (err: unknown) {
			if (g === loadGen && !destroyed && !(err instanceof Error && err.name === 'AbortError')) loadError = formatActionError(err, tr(loc, 'Не удалось загрузить YAML.', 'Failed to load YAML.'));
		} finally {
			if (g === loadGen && !destroyed) loadingYaml = false;
		}
	}

	function buildIntent(): { ok: true; intent: CustomIntent } | { ok: false; error: string } {
		if (missingTarget) return { ok: false, error: tr(loc, 'Не указан целевой объект.', 'Target resource is missing.') };
		if (modeAction === 'delete') return { ok: true, intent: { action: 'delete', name: origName, namespace: origNs, yaml: '', uid: origUid, resourceVersion: origRv } };
		if (modeAction === 'create' && editorMode === 'form') {
			const built = buildCreateManifest(descriptor, name, ns, specForm, formValues, loc);
			return built.ok ? { ok: true, intent: { action: 'create', name: built.name, namespace: built.namespace, yaml: built.yaml, uid: '', resourceVersion: '' } } : built;
		}
		if (modeAction === 'create') {
			if (!effectiveTarget.name) return { ok: false, error: tr(loc, 'Укажите имя ресурса.', 'Enter a resource name.') };
			if (namespaced && (!effectiveTarget.namespace || effectiveTarget.namespace === '*' || effectiveTarget.namespace === '_cluster')) return { ok: false, error: tr(loc, 'Укажите конкретный namespace.', 'Enter a specific namespace.') };
		}
		if (!yamlText.trim()) return { ok: false, error: tr(loc, 'YAML манифест не может быть пустым.', 'YAML manifest cannot be empty.') };
		return { ok: true, intent: modeAction === 'edit' ? { action: 'edit', name: origName, namespace: origNs, yaml: yamlText, uid: origUid, resourceVersion: origRv } : { action: 'create', name: effectiveTarget.name, namespace: effectiveTarget.namespace, yaml: yamlText, uid: '', resourceVersion: '' } };
	}

	async function handlePreview() {
		if (busy) return;
		const built = buildIntent();
		if (!built.ok) { resetPreview(); actionError = built.error; return; }
		const sig = currentSignature, g = ++previewGen;
		previewCtrl?.abort(); previewCtrl = new AbortController(); previewing = true; preview = null; actionError = '';
		try {
			const res = await previewCustomResource(clusterId, target, built.intent, previewCtrl.signal);
			if (g === previewGen && !destroyed && sig === currentSignature) preview = { ...res, signature: sig };
		} catch (err: unknown) {
			if (g === previewGen && !destroyed && !(err instanceof Error && err.name === 'AbortError')) actionError = formatActionError(err, tr(loc, 'Не удалось проверить изменения.', 'Failed to run dry-run preview.'));
		} finally {
			if (g === previewGen && !destroyed) previewing = false;
		}
	}

	async function handleCommit() {
		const p = activePreview;
		if (!p || !canCommit) return;
		const built = buildIntent();
		if (!built.ok) { resetPreview(); actionError = built.error; return; }
		commitCtrl?.abort(); commitCtrl = new AbortController(); committing = true; actionError = '';
		try {
			await commitCustomResource(clusterId, target, built.intent, p.previewId, commitCtrl.signal, modeAction === 'delete' ? confirmName : undefined);
		} catch (err: unknown) {
			if (destroyed || (err instanceof Error && err.name === 'AbortError')) return;
			preview = null;
			actionError = formatActionError(err, tr(loc, 'Не удалось применить изменения.', 'Failed to commit changes.'));
			return;
		} finally {
			if (!destroyed) committing = false;
		}
		if (destroyed) return;
		onDone(built.intent.namespace, built.intent.name);
		requestClose();
	}

	onMount(() => {
		if (dialog && !dialog.open && typeof dialog.showModal === 'function') dialog.showModal();
		if (modeAction === 'edit') void loadEditYaml();
		return () => { destroyed = true; abortAll(); if (dialog?.open) dialog.close(); };
	});
</script>

<dialog bind:this={dialog} onclose={handleDialogClose} oncancel={(e) => { if (committing) e.preventDefault(); }} aria-modal="true" aria-labelledby={titleId}>
	<header class="cr-head">
		<div class="cr-head-meta">
			<h2 id={titleId}>{title}</h2>
			<p class="cr-sub">{apiVersion} · {descriptor.resource} · {namespaced ? (effectiveTarget.namespace || tr(loc, 'namespace не указан', 'namespace required')) : 'Cluster'}{#if modeAction !== 'create' && origName} · {origName}{/if}</p>
		</div>
		<button type="button" class="hdr-btn hdr-btn-quiet" disabled={committing} aria-label={tr(loc, 'Закрыть', 'Close')} onclick={requestClose}><X size={15} aria-hidden="true" /></button>
	</header>

	<div class="cr-body">
		{#if modeAction !== 'create'}
			<div class="cr-meta-strip"><span>uid: {origUid || '—'}</span><span>resourceVersion: {origRv || '—'}</span></div>
		{/if}
		{#if loadingYaml}
			<div class="cr-state" role="status"><RefreshCw size={14} class="spinning" aria-hidden="true" /> {tr(loc, 'Загрузка YAML манифеста…', 'Loading YAML manifest…')}</div>
		{:else if loadError}
			<div class="alert alert-danger cr-alert" role="alert"><AlertTriangle size={14} aria-hidden="true" /><span>{loadError}</span>{#if !missingTarget}<button type="button" class="btn btn-sm" onclick={() => void loadEditYaml()}>{tr(loc, 'Повторить', 'Retry')}</button>{/if}</div>
		{:else if modeAction === 'delete'}
			<div class="alert alert-warning cr-alert" role="status"><AlertTriangle size={14} aria-hidden="true" /><span>{tr(loc, 'Объект будет удалён после предпросмотра и подтверждения имени.', 'The resource will be deleted after preview and name confirmation.')}</span></div>
			<div class="field">
				<label class="field-label" for={`${editorId}-confirm`}>{tr(loc, `Введите имя «${origName}» для подтверждения`, `Type "${origName}" to confirm deletion`)}</label>
				<input id={`${editorId}-confirm`} class="input cr-mono" type="text" autocomplete="off" spellcheck="false" bind:value={confirmName} disabled={committing || missingTarget} placeholder={origName} />
			</div>
		{:else}
			{#if modeAction === 'create'}
				<div class="cr-grid">
					<div class="field"><label class="field-label" for={`${editorId}-name`}>{tr(loc, 'Имя', 'Name')} *</label><input id={`${editorId}-name`} class="input cr-mono" type="text" autocomplete="off" spellcheck="false" bind:value={name} oninput={syncMetaDraft} disabled={committing} /></div>
					{#if namespaced}<div class="field"><label class="field-label" for={`${editorId}-ns`}>Namespace *</label><input id={`${editorId}-ns`} class="input cr-mono" type="text" autocomplete="off" spellcheck="false" bind:value={ns} oninput={syncMetaDraft} disabled={committing} /></div>{/if}
				</div>
				{#if canUseForm}
					<div class="cr-mode-bar" role="group" aria-label={tr(loc, 'Режим ввода', 'Editor mode')}>
						<button type="button" class="hdr-btn" class:active={editorMode === 'form'} aria-pressed={editorMode === 'form'} disabled={yamlDirty || committing} onclick={() => switchMode('form')}>{tr(loc, 'Форма spec', 'Spec form')}</button>
						<button type="button" class="hdr-btn" class:active={editorMode === 'yaml'} aria-pressed={editorMode === 'yaml'} disabled={committing} onclick={() => switchMode('yaml')}>YAML</button>
						{#if yamlDirty}<span class="cr-hint">{tr(loc, 'YAML изменён вручную — правки сохраняются.', 'YAML edited manually — edits are preserved.')}</span>{/if}
					</div>
				{:else if yamlDirty}
					<span class="cr-hint">{tr(loc, 'YAML изменён вручную — проверьте совпадение metadata.name/namespace.', 'YAML edited manually — ensure metadata.name/namespace match.')}</span>
				{/if}
			{/if}
			{#if modeAction === 'create' && editorMode === 'form'}
				<div class="cr-grid">
					{#each specForm.fields as field (field.key)}
						{@const fid = `${editorId}-f-${field.key}`}
						<div class="field">
							<label class="field-label" for={fid}>spec.{field.key}{field.required ? ' *' : ''}</label>
							{#if field.kind === 'enum'}
								<select id={fid} class="select cr-mono" bind:value={formValues[field.key]} onchange={resetPreview} disabled={committing}><option value="">{tr(loc, '— не задано —', '— unset —')}</option>{#each field.enumValues ?? [] as val, i (i)}<option value={String(i)}>{String(val)}</option>{/each}</select>
							{:else if field.kind === 'boolean'}
								<select id={fid} class="select cr-mono" bind:value={formValues[field.key]} onchange={resetPreview} disabled={committing}><option value="">{tr(loc, '— не задано —', '— unset —')}</option><option value="true">true</option><option value="false">false</option></select>
							{:else}
								<input id={fid} class="input cr-mono" type={field.kind === 'string' ? 'text' : 'number'} step={field.kind === 'integer' ? '1' : field.kind === 'number' ? 'any' : undefined} autocomplete="off" spellcheck="false" value={formValues[field.key]} oninput={e => { formValues[field.key] = e.currentTarget.value; resetPreview(); }} disabled={committing} />
							{/if}
							{#if field.description}<span class="cr-hint">{field.description}</span>{/if}
						</div>
					{/each}
				</div>
				{#if specForm.complexRequired.length > 0 || specForm.omittedOptionalCount > 0}
					<p class="cr-hint">{#if specForm.complexRequired.length > 0}{tr(loc, `Обязательные сложные поля (${specForm.complexRequired.join(', ')}) — заполните в YAML. `, `Required complex fields (${specForm.complexRequired.join(', ')}) — complete in YAML. `)}{/if}{#if specForm.omittedOptionalCount > 0}{tr(loc, `Доп. поля (${specForm.omittedOptionalCount}) доступны в YAML.`, `Extra fields (${specForm.omittedOptionalCount}) are available in YAML.`)}{/if}</p>
				{/if}
			{:else}
				<div class="field cr-yaml-field">
					<label class="field-label" for={`${editorId}-yaml`}>YAML / JSON</label>
					<textarea id={`${editorId}-yaml`} class="cr-textarea" spellcheck="false" autocomplete="off" autocapitalize="off" bind:value={yamlText} oninput={() => { yamlDirty = true; resetPreview(); }} disabled={committing}></textarea>
				</div>
			{/if}
		{/if}
		{#if actionError}<div class="alert alert-danger cr-alert" role="alert"><AlertTriangle size={14} aria-hidden="true" /><span>{actionError}</span></div>{/if}
		{#if activePreview && diffResult}
			<section class="cr-diff" aria-label={tr(loc, 'Результат проверки', 'Dry-run preview result')}>
				<div class="cr-diff-head" role="status" aria-live="polite">
					<span>{tr(loc, 'Предпросмотр', 'Dry-run preview')}</span>
					{#if diffResult.status !== 'too-large'}<span class="cr-diff-stats tabular-num"><span class="cr-add">+{diffResult.addedCount}</span><span class="cr-rem">-{diffResult.removedCount}</span></span>{/if}
				</div>
				{#if diffResult.status === 'equal'}<p class="cr-diff-note">{tr(loc, 'Изменений не обнаружено.', 'No changes detected.')}</p>
				{:else if diffResult.status === 'too-large'}<p class="cr-diff-note cr-warn">{tr(loc, `Diff превышает безопасный лимит браузера (${diffResult.limit}).`, `Diff exceeds safe browser limit (${diffResult.limit}).`)}</p>
				{:else}
					<div class="cr-diff-scroll">
						<table class="cr-diff-table">
							<thead class="sr-only"><tr><th scope="col">-</th><th scope="col">+</th><th scope="col">{tr(loc, 'Тип', 'Type')}</th><th scope="col">{tr(loc, 'Строка', 'Line')}</th></tr></thead>
							<tbody>
								{#each displayedHunks.hunks as hunk, hi (hi)}
									<tr class="cr-diff-hunk"><td colspan="4">{hunk.header}</td></tr>
									{#each hunk.lines as line, li (li)}
										<tr class:cr-row-add={line.type === 'added'} class:cr-row-rem={line.type === 'removed'}>
											<td class="cr-ln">{line.leftLine ?? ''}</td><td class="cr-ln">{line.rightLine ?? ''}</td>
											<td class="cr-mark">{#if line.type === 'added'}<span aria-hidden="true">+</span><span class="sr-only">{tr(loc, 'добавлено', 'added')}</span>{:else if line.type === 'removed'}<span aria-hidden="true">-</span><span class="sr-only">{tr(loc, 'удалено', 'removed')}</span>{/if}</td>
											<td class="cr-code">{line.text}</td>
										</tr>
									{/each}
								{/each}
							</tbody>
						</table>
					</div>
					{#if displayedHunks.truncated}<p class="cr-diff-note">{tr(loc, `Показаны первые ${MAX_DIFF_LINES} из ${displayedHunks.total} строк.`, `Showing first ${MAX_DIFF_LINES} of ${displayedHunks.total} lines.`)}</p>{/if}
				{/if}
			</section>
		{/if}
	</div>

	<footer class="cr-foot">
		<span class="cr-hint">{!activePreview ? tr(loc, 'Перед сохранением проверьте изменения.', 'Preview changes before confirming.') : tr(loc, 'Изменения проверены.', 'Preview is up to date.')}</span>
		<div class="cr-actions">
			<button type="button" class="btn" disabled={committing} onclick={requestClose}>{tr(loc, 'Отмена', 'Cancel')}</button>
			<button type="button" class="btn" disabled={busy || Boolean(loadError) || missingTarget} onclick={() => void handlePreview()}>{#if previewing}<RefreshCw size={13} class="spinning" aria-hidden="true" />{/if}<span>{tr(loc, 'Предпросмотр', 'Preview (dry-run)')}</span></button>
			<button type="button" class={modeAction === 'delete' ? 'btn btn-danger' : 'btn btn-primary'} disabled={!canCommit} onclick={() => void handleCommit()}>{#if committing}<RefreshCw size={13} class="spinning" aria-hidden="true" />{/if}<span>{commitLabel}</span></button>
		</div>
	</footer>
</dialog>

<style>
	dialog { width: min(860px, 96vw); max-height: 90dvh; padding: 0; margin: auto; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--bg-main); color: var(--text); overflow: hidden; }
	dialog[open] { display: flex; flex-direction: column; }
	dialog::backdrop { background: rgb(0 0 0 / 50%); }
	.cr-head, .cr-foot { display: flex; align-items: center; justify-content: space-between; gap: 10px; padding: 8px 12px 8px 16px; background: var(--bg-sidebar); flex-shrink: 0; }
	.cr-head { border-bottom: 1px solid var(--border); }
	.cr-foot { border-top: 1px solid var(--border); flex-wrap: wrap; }
	.cr-head-meta { min-width: 0; }
	h2 { font-size: 13.5px; font-weight: 600; color: var(--text-bright); margin: 0; }
	.cr-sub, .cr-meta-strip, .cr-hint { font-size: 11.5px; color: var(--text-muted); overflow-wrap: anywhere; }
	.cr-sub { font-family: var(--font-mono); margin-top: 2px; }
	.cr-meta-strip { display: flex; flex-wrap: wrap; gap: 4px 14px; font-family: var(--font-mono); padding-bottom: 8px; border-bottom: 1px solid var(--border-subtle); }
	.cr-body { flex: 1; min-height: 0; overflow-y: auto; padding: 12px 16px; display: flex; flex-direction: column; gap: 12px; }
	.cr-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 10px 12px; }
	.cr-mode-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; padding-bottom: 8px; border-bottom: 1px solid var(--border-subtle); }
	.cr-mono { font-family: var(--font-mono); }
	.cr-yaml-field { flex: 1; min-height: 0; }
	.cr-textarea { width: 100%; min-height: 220px; resize: vertical; padding: 10px 12px; border: 1px solid var(--logs-border); border-radius: var(--radius-sm); background: var(--bg-logs); color: var(--logs-text); font-family: var(--font-mono); font-size: 12px; line-height: 1.45; outline: none; }
	.cr-textarea:focus-visible { border-color: var(--focus-color); box-shadow: 0 0 0 2px var(--focus-ring); }
	.cr-state { display: flex; align-items: center; gap: 8px; color: var(--text-muted); padding: 16px 0; font-size: 12.5px; }
	.cr-alert { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; overflow-wrap: anywhere; }
	.cr-diff { border: 1px solid var(--border); border-radius: var(--radius-sm); overflow: hidden; display: flex; flex-direction: column; min-height: 0; }
	.cr-diff-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 6px 10px; background: var(--bg-subtle); border-bottom: 1px solid var(--border-subtle); font-size: 11.5px; font-weight: 500; color: var(--text-bright); }
	.cr-diff-stats { display: inline-flex; gap: 8px; font-family: var(--font-mono); }
	.cr-add { color: var(--status-running); }
	.cr-rem { color: var(--status-error); }
	.cr-warn { color: var(--status-warn); }
	.cr-diff-note { padding: 8px 10px; font-size: 12px; color: var(--text-muted); }
	.cr-diff-scroll { max-height: 260px; overflow: auto; background: var(--bg-main); }
	.cr-diff-table { width: 100%; border-collapse: collapse; font-family: var(--font-mono); font-size: 12px; line-height: 1.4; }
	.cr-diff-hunk td { padding: 2px 8px; background: var(--bg-subtle); color: var(--text-muted); font-size: 11px; border-block: 1px solid var(--border-subtle); }
	.cr-row-add { background: var(--badge-success-bg); color: var(--text-bright); }
	.cr-row-add .cr-mark { color: var(--status-running); }
	.cr-row-rem { background: var(--badge-danger-bg); color: var(--text-bright); }
	.cr-row-rem .cr-mark { color: var(--status-error); }
	.cr-ln { width: 1%; min-width: 34px; padding: 0 5px; text-align: right; color: var(--text-dim); background: var(--bg-subtle); border-right: 1px solid var(--border-subtle); user-select: none; font-variant-numeric: tabular-nums; vertical-align: top; }
	.cr-mark { width: 1%; min-width: 18px; padding: 0 4px; text-align: center; font-weight: 600; user-select: none; vertical-align: top; }
	.cr-code { padding: 0 8px 0 4px; white-space: pre-wrap; overflow-wrap: anywhere; vertical-align: top; }
	.cr-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
	@media (max-width: 640px) { .cr-foot { align-items: stretch; flex-direction: column; } .cr-actions { justify-content: flex-end; } .cr-actions .btn, .cr-mode-bar .hdr-btn { min-height: 36px; } }
</style>
