<script lang="ts">
	import { untrack } from 'svelte';
	import { Copy, Download } from '@lucide/svelte';
	import { localeStore, tr } from '../../i18n';
	import { tokenizeYaml } from '../../resources/yamlDiff';
	import { buildRBAC, newRBACDraft, type BuilderDraft } from './rbacBuilder';
	import RBACRuleEditor from './RBACRuleEditor.svelte';
	import RBACSubjects from './RBACSubjects.svelte';

	let { namespace = '', nsSuggestions = [] }: { namespace?: string; nsSuggestions?: string[] } = $props();
	const uid = $props.id();
	let loc = $derived($localeStore);
	let draft = $state(newRBACDraft(untrack(() => namespace)));
	let confirmReset = $state(false);
	let copyStatus = $state<'idle' | 'copied' | 'failed'>('idle');
	let copyGeneration = 0;
	let hasBinding = $derived(draft.mode !== 'role');
	let namespaced = $derived(draft.scope === 'namespace' || (hasBinding && draft.scope === 'reusable'));
	let roleKind = $derived(draft.scope === 'namespace' ? 'Role' : 'ClusterRole');
	let bindingKind = $derived(draft.scope === 'cluster' ? 'ClusterRoleBinding' : 'RoleBinding');
	let output = $derived(buildRBAC(draft, loc));
	let tokens = $derived(tokenizeYaml(output.yaml));
	let modes = $derived([
		{ id: 'both', title: tr(loc, 'Роль и привязка', 'Role and binding') },
		{ id: 'role', title: tr(loc, 'Только роль', 'Role only') },
		{ id: 'binding', title: tr(loc, 'Только привязка', 'Binding only') }
	] as const);

	$effect(() => {
		// Copy success applies only to the exact preview the user copied.
		void output;
		copyGeneration++;
		copyStatus = 'idle';
		confirmReset = false;
	});

	function setNamespace(value: string) {
		draft.namespace = value;
		for (const subject of draft.subjects) {
			if (subject.followBindingNamespace) subject.namespace = value;
		}
	}

	function selectMode(mode: BuilderDraft['mode']) {
		if (draft.mode === mode) return;
		// A standalone ClusterRole should never imply a cluster-wide grant.
		if (draft.scope === 'cluster' && (mode === 'role' || draft.mode === 'role')) {
			draft.scope = 'reusable';
		}
		draft.mode = mode;
	}

	async function copyYaml() {
		if (!output.yaml) return;
		const generation = ++copyGeneration;
		try {
			await navigator.clipboard.writeText(output.yaml);
			if (generation === copyGeneration) copyStatus = 'copied';
		} catch {
			if (generation === copyGeneration) copyStatus = 'failed';
		}
	}

	function download() {
		if (!output.yaml) return;
		const name = draft.mode === 'binding' ? draft.bindingName || draft.roleName : draft.roleName;
		const file = new Blob([output.yaml], { type: 'application/yaml;charset=utf-8' });
		const url = URL.createObjectURL(file);
		const link = document.createElement('a');
		link.href = url;
		link.download = 'rbac-' + name.replace(/[^\w.-]+/g, '-').slice(0, 100) + '.yaml';
		link.click();
		setTimeout(() => URL.revokeObjectURL(url), 1000);
	}
</script>

<section class="builder">
	<header>
		<h1>{tr(loc, 'Конструктор RBAC', 'RBAC builder')}</h1>
		<div class="actions">
			{#if confirmReset}
				<span>{tr(loc, 'Очистить форму?', 'Clear form?')}</span>
				<button type="button" class="btn" onclick={() => confirmReset = false}>{tr(loc, 'Отмена', 'Cancel')}</button>
				<button type="button" class="btn" onclick={() => draft = newRBACDraft(namespace)}>{tr(loc, 'Очистить', 'Clear')}</button>
			{:else}
				<button type="button" class="hdr-btn hdr-btn-quiet" onclick={() => confirmReset = true}>{tr(loc, 'Сбросить', 'Reset')}</button>
			{/if}
		</div>
	</header>
	<p class="intro">{tr(loc, 'Скопируйте или скачайте YAML и примените его самостоятельно. Черновик хранится до ухода со страницы.', 'Copy or download the YAML to apply it yourself. The draft lasts until you leave this page.')}</p>
	<div class="workspace">
		<div class="editor">
			<div class="modes" role="group" aria-label={tr(loc, 'Состав манифеста', 'Manifest contents')}>
				{#each modes as mode (mode.id)}
					<button type="button" class="hdr-btn" data-mode={mode.id} aria-pressed={draft.mode === mode.id}
						onclick={() => selectMode(mode.id)}>{mode.title}</button>
				{/each}
			</div>
			<div class="fields">
				<label>
					{tr(loc, 'Область действия', 'Scope')}
					<select class="input" name="scope" value={draft.scope} onchange={(e) => draft.scope = e.currentTarget.value as BuilderDraft['scope']}>
						<option value="namespace">{hasBinding ? 'Role → RoleBinding' : 'Role'}</option>
						<option value="reusable">{hasBinding ? 'ClusterRole → RoleBinding' : 'ClusterRole'}</option>
						{#if hasBinding}<option value="cluster">ClusterRole → ClusterRoleBinding</option>{/if}
					</select>
				</label>
				{#if namespaced}
					<label>
						Namespace
						<input class="input mono" name="namespace" value={draft.namespace} oninput={(e) => setNamespace(e.currentTarget.value)} list={uid} placeholder="apps" autocomplete="off" spellcheck="false" />
					</label>
					<datalist id={uid}>{#each nsSuggestions as ns}<option value={ns}></option>{/each}</datalist>
				{/if}
				<label>
					{draft.mode === 'binding' ? tr(loc, 'Существующая роль', 'Existing role') : tr(loc, 'Имя роли', 'Role name')}
					<input class="input mono" name="roleName" bind:value={draft.roleName} placeholder="pod-reader" autocomplete="off" spellcheck="false" />
				</label>
				{#if hasBinding}
					<label>
						{tr(loc, 'Имя привязки', 'Binding name')}
						<input class="input mono" name="bindingName" bind:value={draft.bindingName}
							placeholder={draft.roleName || tr(loc, 'Как у роли', 'Same as role')} autocomplete="off" spellcheck="false" />
					</label>
				{/if}
			</div>
			{#if hasBinding && draft.scope === 'reusable'}
				<p class="hint">{tr(loc, 'RoleBinding даёт права из ClusterRole только в выбранном namespace.', 'RoleBinding grants the ClusterRole permissions only in the selected namespace.')}</p>
			{/if}
			{#key draft}
			{#if draft.mode !== 'binding'}
				<div class="block">
					<RBACRuleEditor bind:rules={draft.rules} scope={!hasBinding && draft.scope === 'reusable' ? 'cluster' : draft.scope} />
				</div>
			{/if}
			{#if hasBinding}
				<div class="block">
					<RBACSubjects bind:subjects={draft.subjects} namespace={namespaced ? draft.namespace : ''} {nsSuggestions} />
				</div>
			{/if}
			{/key}
		</div>
		<aside aria-label={tr(loc, 'Предпросмотр YAML', 'YAML preview')}>
			<div class="preview-head">
				<h2>YAML</h2>
				<div class="actions">
					<button type="button" class="btn" data-testid="copy-yaml" disabled={!output.yaml} onclick={copyYaml}>
						<Copy size={13} aria-hidden="true" />
						{copyStatus === 'copied' ? tr(loc, 'Скопировано', 'Copied') : tr(loc, 'Копировать', 'Copy')}
					</button>
					<button type="button" class="btn btn-primary" data-testid="download-yaml" disabled={!output.yaml} onclick={download}>
						<Download size={13} aria-hidden="true" />{tr(loc, 'Скачать', 'Download')}
					</button>
				</div>
			</div>
			<div class="preview-body">
				<div class="kinds mono">{draft.mode === 'role' ? roleKind : draft.mode === 'binding' ? bindingKind : roleKind + ' + ' + bindingKind}</div>
				{#if copyStatus === 'failed'}
					<p class="warning" role="alert">{tr(loc, 'Буфер обмена недоступен. Выделите текст или скачайте файл.', 'Clipboard unavailable. Select the text or download the file.')}</p>
				{/if}
				{#if output.warnings.length}
					<ul class="warning">{#each output.warnings as warning}<li>{warning}</li>{/each}</ul>
				{/if}
				{#if output.errors.length}
					<div class="missing" role="status">
						{tr(loc, 'Чтобы получить YAML', 'To generate YAML')}
						<ul>{#each output.errors as error}<li>{error}</li>{/each}</ul>
					</div>
				{:else}
					<pre><code>{#each tokens as token}<span class:key={token.kind === 'key'}>{token.text}</span>{/each}</code></pre>
				{/if}
			</div>
		</aside>
	</div>
</section>

<style>
	.builder {
		container: builder / inline-size;
		flex: 1;
		min-height: 0;
		overflow: auto;
		color: var(--text);
		background: var(--bg-main);
		font-size: 12.5px;
		padding: 16px 20px 24px;
	}
	header, .preview-head, .actions, .modes {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
	}
	header, .preview-head { justify-content: space-between; }
	h1, h2 { color: var(--text-bright); font-weight: 600; margin: 0; }
	h1 { font-size: 16px; }
	h2 { font-size: 13px; }
	.intro, .hint { margin: 4px 0 0; line-height: 1.5; color: var(--text-muted); }
	.workspace {
		display: grid;
		grid-template-columns: minmax(500px, 1.3fr) minmax(340px, 1fr);
		gap: 20px;
		align-items: start;
		border-top: 1px solid var(--border);
		padding-top: 16px;
		margin-top: 14px;
	}
	.editor, aside { min-width: 0; }
	.fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; margin: 16px 0 8px; }
	label { display: grid; gap: 5px; font-size: 12px; color: var(--text-muted); }
	.input { min-width: 0; width: 100%; }
	.block { margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--border); }
	aside {
		position: sticky;
		top: 0;
		display: flex;
		flex-direction: column;
		max-height: 75vh;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		overflow: hidden;
	}
	.preview-head { padding: 9px 12px; border-bottom: 1px solid var(--border); }
	.preview-body { overflow: auto; background: var(--bg-subtle); }
	.kinds { font-size: 12px; color: var(--text-muted); padding: 12px 14px 0; }
	.missing { padding: 14px; }
	ul { margin: 6px 0 0; padding-left: 18px; line-height: 1.65; }
	.missing ul { color: var(--text-muted); }
	.warning { padding: 8px 14px 0 30px; color: var(--status-warn); line-height: 1.5; }
	p.warning { padding-left: 14px; }
	pre { font-size: 12px; line-height: 1.55; margin: 0; padding: 12px 14px; white-space: pre-wrap; overflow-wrap: anywhere; user-select: text; }
	.key { color: var(--accent); font-weight: 500; }
	@container builder (max-width: 865px) {
		.workspace { grid-template-columns: minmax(0, 1fr); }
		aside { position: static; max-height: none; }
	}
	@container builder (max-width: 530px) {
		.fields { grid-template-columns: minmax(0, 1fr); }
	}
</style>
