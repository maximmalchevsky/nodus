<script lang="ts">
	import { onMount, onDestroy } from 'svelte';
	import { ApiClientError } from '../../api/client';
	import { actionLabels, previewResourceAction, commitResourceAction, type ActionKind, type ActionResource, type ResourceActionIntent, type ResourceActionPreview } from '../../api/resourceActions';

	interface Props {
		clusterId: string;
		clusterLabel?: string;
		resource: ActionResource;
		kind: string;
		apiVersion: string;
		action: ActionKind;
		target?: {namespace: string; name: string; uid: string; replicas?: number};
		onClose: () => void;
		onAccepted: () => void;
		onReload: () => void;
	}
	let {clusterId, clusterLabel, resource, kind, apiVersion, action, target, onClose, onAccepted, onReload}: Props = $props();
	let modal: HTMLDialogElement;
	let namespace = $state('');
	let name = $state('');
	let yaml = $state('');
	let replicas = $state<number | undefined>();
	let typedName = $state('');
	let pending = $state<'preview' | 'commit' | null>(null);
	let preview = $state<ResourceActionPreview | null>(null);
	let intent = $state<ResourceActionIntent | null>(null);
	let error = $state('');
	let uncertain = $state(false);
	let previewRequest: AbortController | undefined;
	let disposed = false;
	let title = $derived(actionLabels[action]);
	let manifestAction = $derived(action === 'create' || action === 'edit');
	let currentNamespace = $derived(target?.namespace ?? namespace.trim());
	let currentName = $derived(target?.name ?? name.trim());
	let changes = $derived(preview && action === 'edit' ? compare(preview.before, preview.after) : []);

	onMount(() => {
		if (action === 'edit') yaml = manifestTemplate();
		if (action === 'scale') replicas = target?.replicas;
		modal.showModal();
	});
	onDestroy(() => {disposed = true; previewRequest?.abort();});

	function close() {
		if (pending === 'commit') return;
		previewRequest?.abort();
		onClose();
	}

	function manifestTemplate() {
		return `apiVersion: ${apiVersion}\nkind: ${kind}\nmetadata:\n  name: ${JSON.stringify(currentName)}\n  namespace: ${JSON.stringify(currentNamespace)}\n`;
	}

	function makeIntent(): ResourceActionIntent | null {
		if (!currentNamespace || currentNamespace === '*' || !currentName || (action !== 'create' && !target?.uid)) {
			error = 'Нужны конкретный namespace и имя ресурса.';
			return null;
		}
		const next: ResourceActionIntent = {action, resource, namespace: currentNamespace, name: currentName};
		if (target?.uid) next.expectedUid = target.uid;
		if (manifestAction) {
			if (!yaml.trim() || new TextEncoder().encode(yaml).length > 128 * 1024) {
				error = 'Введите один YAML-документ размером до 128 КиБ.';
				return null;
			}
			next.yaml = yaml;
		}
		if (action === 'scale') {
			if (replicas === undefined || !Number.isInteger(replicas) || replicas < 0 || replicas > 2147483647) {
				error = 'Укажите целое число реплик от 0 до 2 147 483 647.';
				return null;
			}
			next.replicas = replicas;
		}
		return next;
	}

	async function prepare(event: SubmitEvent) {
		event.preventDefault();
		if (pending || uncertain) return;
		error = '';
		const next = makeIntent();
		if (!next) return;
		pending = 'preview';
		previewRequest = new AbortController();
		try {
			const result = await previewResourceAction(clusterId, next, previewRequest.signal);
			if (disposed) return;
			if (result.target.clusterId !== clusterId || result.target.resource !== resource || result.target.name !== next.name || result.target.namespace !== next.namespace || result.target.kind !== kind || !result.previewId || !Number.isFinite(Date.parse(result.expiresAt))) {
				error = 'Сервер вернул предпросмотр для другой цели или без подтверждения.';
				return;
			}
			intent = next;
			preview = result;
		} catch (e) {
			if (!disposed) error = actionError(e, 'Не удалось получить предпросмотр.');
		} finally {
			if (!disposed) pending = null;
		}
	}

	function resetPreview() {
		preview = null;
		intent = null;
		typedName = '';
	}

	async function confirm(event: SubmitEvent) {
		event.preventDefault();
		if (pending || uncertain || !preview || !intent || (action === 'delete' && typedName !== intent.name) || (action === 'edit' && changes.length === 0)) return;
		if (Date.parse(preview.expiresAt) <= Date.now()) {
			resetPreview();
			error = 'Срок подтверждения истёк. Запросите новый предпросмотр.';
			return;
		}
		error = '';
		pending = 'commit';
		const id = preview.previewId;
		const next = intent;
		const name = action === 'delete' ? typedName : undefined;
		resetPreview();
		try {
			const result = await commitResourceAction(clusterId, id, next, name);
			if (disposed) return;
			if (result.accepted !== true) throw new Error('Missing acceptance');
			onAccepted();
		} catch (e) {
			if (disposed) return;
			if (!(e instanceof ApiClientError) || e.status >= 500 || e.code === 'OUTCOME_UNKNOWN') {
				uncertain = true;
				error = 'Результат записи неизвестен. Перечитайте данные перед новой операцией.';
			} else error = actionError(e, 'Запрос отклонён. Перед повтором нужен новый предпросмотр.');
		} finally {
			if (!disposed) pending = null;
		}
	}

	function actionError(e: unknown, fallback: string): string {
		if (!(e instanceof ApiClientError)) return fallback;
		if (e.status === 409) return 'Ресурс изменился или подтверждение больше не действует. Перечитайте данные и получите новый предпросмотр.';
		if (e.status === 403) return 'Операция запрещена. Проверьте режим Nodus, сессию и права Kubernetes.';
		return e.message || fallback;
	}

	function compare(before: unknown, after: unknown, path = '$'): {path: string; before: unknown; after: unknown}[] {
		if (JSON.stringify(before) === JSON.stringify(after)) return [];
		const object = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v);
		if (object(before) && object(after)) {
			return [...new Set([...Object.keys(before), ...Object.keys(after)])].sort()
				.flatMap(key => compare(before[key], after[key], `${path}[${JSON.stringify(key)}]`));
		}
		return [{path, before, after}];
	}
	const display = (v: unknown) => v === undefined ? 'Не задано' : JSON.stringify(v, null, 2);
</script>

<dialog bind:this={modal} class="modal-dialog action-dialog" aria-labelledby="resource-action-title" oncancel={(event) => {event.preventDefault(); close();}}>
	<div class="modal-header">
		<h2 class="modal-title" id="resource-action-title">{title}</h2>
		<button type="button" class="modal-close" aria-label="Закрыть" onclick={close} disabled={pending === 'commit'}>×</button>
	</div>
	<form onsubmit={preview ? confirm : prepare}>
		<div class="modal-body">
			<dl class="action-target">
				<dt>Кластер</dt><dd>{clusterLabel && clusterLabel !== clusterId ? `${clusterLabel} (${clusterId})` : clusterId}</dd>
				<dt>Тип</dt><dd>{kind}</dd>
				<dt>Namespace / имя</dt><dd>{currentNamespace || '…'} / {currentName || '…'}</dd>
			</dl>
			{#if error}<p class="alert alert-danger" role="alert">{error}</p>{/if}
			{#if pending === 'commit'}
				<p role="status">Запрос отправляется. Не повторяйте действие до ответа.</p>
			{:else if !uncertain && !preview}
				{#if action === 'create'}
					<label class="field">Namespace<input class="input" name="namespace" bind:value={namespace} placeholder="Например, apps" required /></label>
					<label class="field">Имя ресурса<input class="input" name="name" bind:value={name} required /></label>
					<button type="button" class="btn btn-ghost" onclick={() => yaml = manifestTemplate()} disabled={!currentNamespace || !currentName || !!yaml}>Вставить шаблон YAML</button>
				{/if}
				{#if manifestAction}
					{#if action === 'edit'}<p class="action-note">Укажите только изменяемые поля. Массив заменяется целиком, а значение null удаляет ключ.</p>{/if}
					<label class="field">Манифест YAML<textarea class="input action-yaml" name="yaml" bind:value={yaml} rows="8" spellcheck="false" required disabled={pending === 'preview'}></textarea></label>
				{/if}
				{#if action === 'scale'}
					<label class="field">Желаемое число реплик<input class="input" name="replicas" type="number" min="0" max="2147483647" step="1" bind:value={replicas} required /></label>
					{#if replicas === 0}<p class="alert alert-warning">Масштабирование до нуля остановит все желаемые реплики.</p>{/if}
				{/if}
			{:else if preview && intent}
				<p class="action-note">Проверка Kubernetes прошла без записи. Применение требует отдельного подтверждения.</p>
				{#if action === 'delete'}
					<p class="alert alert-warning">Удаление каскадное. Зависимые объекты также могут быть удалены. Финализаторы могут задержать завершение.</p>
					<label class="field">Введите точное имя: <strong>{intent.name}</strong><input class="input" name="typedName" bind:value={typedName} autocomplete="off" required /></label>
				{:else if action === 'edit'}
					{#if changes.length === 0}<p>В допустимых полях нет изменений после проверки Kubernetes.</p>{/if}
					{#each changes as change (change.path)}
						<div class="change"><code>{change.path}</code><div class="diff"><div><strong>До</strong><pre>{display(change.before)}</pre></div><div><strong>После</strong><pre>{display(change.after)}</pre></div></div></div>
					{/each}
				{:else if action === 'create'}
					<div><strong>Что будет создано</strong><pre>{display(preview.after)}</pre></div>
				{:else if action === 'scale'}
					<p>Реплики: <strong>{display(preview.before)} → {display(preview.after)}</strong></p>
					{#if intent.replicas === 0}<p class="alert alert-warning">Желаемых реплик не останется.</p>{/if}
				{:else}
					<p>Запросить последовательный перезапуск. Принятие запроса не означает, что все реплики уже готовы.</p>
				{/if}
			{/if}
		</div>
		<div class="modal-footer">
			<button type="button" class="btn btn-ghost" onclick={close} disabled={pending === 'commit'}>Отмена</button>
			{#if uncertain}
				<button type="button" class="btn btn-primary" onclick={onReload}>Перечитать данные</button>
			{:else if preview}
				<button type="button" class="btn btn-ghost" onclick={resetPreview}>Назад</button>
				<button type="submit" class={action === 'delete' ? 'btn btn-danger' : 'btn btn-primary'} disabled={pending !== null || (action === 'delete' && typedName !== intent?.name) || (action === 'edit' && changes.length === 0)}>{action === 'delete' ? 'Подтвердить удаление' : 'Применить'}</button>
			{:else}
				<button type="submit" class="btn btn-primary" disabled={pending !== null}>{pending === 'preview' ? 'Проверка…' : pending === 'commit' ? 'Отправка…' : 'Предпросмотр'}</button>
			{/if}
		</div>
	</form>
</dialog>

<style>
	.action-dialog {width:680px; max-height:90dvh; padding:0; color:var(--text-bright); margin:auto;}
	.action-dialog:not([open]) {display:none;}
	.action-dialog::backdrop {background:rgb(0 0 0 / 65%);}
	form {display:flex; flex-direction:column; overflow:hidden; min-height:0;}
	.modal-body {overflow:auto;}
	.modal-footer {flex-wrap:wrap;}
	.action-target {display:grid; grid-template-columns:auto minmax(0,1fr); gap:4px 12px; margin:0; font-size:12px;}
	.action-target dt,.action-note {color:var(--text-muted);}
	.action-target dd {margin:0; overflow-wrap:anywhere;}
	.action-yaml {height:auto; min-height:120px; padding:8px; resize:vertical; font-family:var(--font-mono);}
	.change code {overflow-wrap:anywhere;}
	.diff {display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:8px;}
	pre {white-space:pre-wrap; overflow-wrap:anywhere; border:1px solid var(--border); border-radius:var(--radius-sm); padding:8px; margin:4px 0; font-size:12px;}
	button:disabled {opacity:.55; cursor:not-allowed;}
	@media (max-width:520px) {.diff {grid-template-columns:1fr;} .modal-body,.modal-footer {padding:12px;}}
</style>
