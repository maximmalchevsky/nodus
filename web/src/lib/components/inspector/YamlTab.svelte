<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { api, ApiClientError } from '../../api/client';
	import type { ResourceKind } from '../../api/types';
	import ErrorState from '../common/ErrorState.svelte';
	import { Copy, Check, RefreshCw, Lock, AlertTriangle } from '@lucide/svelte';

	interface Props {
		clusterId: string;
		kind?: ResourceKind;
		loader?: (signal: AbortSignal) => Promise<string>;
		identity?: string;
		namespace?: string;
		name: string;
	}

	let { clusterId, kind, namespace = '_cluster', name, loader, identity = '' }: Props = $props();
	let generation = 0;
	let controller: AbortController | undefined;

	let yamlContent = $state<string>('');
	let loading = $state<boolean>(true);
	let error = $state<string | null>(null);
	let errorType = $state<'forbidden' | 'error'>('error');
	let isPodView = $derived(kind === 'pods');
	let copied = $state<boolean>(false);
	let isWrap = $state<boolean>(true);

	async function loadYaml() {
		const current = ++generation;
		controller?.abort();
		controller = new AbortController();
		yamlContent = '';
		copied = false;
		loading = true;
		error = null;
		try {
			const text = loader ? await loader(controller.signal) : await api.getResourceYaml(clusterId, kind!, namespace, name, controller.signal);
			if (current !== generation) return;
			yamlContent = text;
		} catch (err: any) {
			if (current !== generation || err?.name === 'AbortError') return;
			if (err instanceof ApiClientError && err.status === 403) {
				errorType = 'forbidden';
				error = err.message || '403: Недостаточно прав для чтения YAML манифеста';
			} else {
				errorType = 'error';
				error = err?.message || 'Не удалось загрузить YAML';
			}
		} finally {
			if (current === generation) loading = false;
		}
	}

	$effect(() => {
		const targetIdentity = JSON.stringify([clusterId, kind, namespace, name, identity]);
		if (targetIdentity) untrack(() => loadYaml());
	});
	onDestroy(() => { generation++; controller?.abort(); yamlContent = ''; });

	async function handleCopy() {
		try {
			await navigator.clipboard.writeText(yamlContent);
			copied = true;
			setTimeout(() => {
				copied = false;
			}, 2000);
		} catch {
			// Clipboard API might be restricted in some environments
		}
	}
</script>

<div class="yaml-content" class:yaml-console={isPodView}>
	{#if kind === 'secrets'}
		<div class="alert alert-warning" style="margin-bottom: 12px; display:flex; align-items:center; gap:8px;">
			<Lock size={14} />
			<span>
				Безопасная проекция: значения секретов (data / stringData) исключены из YAML манифеста.
			</span>
		</div>
	{/if}

	<div class="yaml-toolbar">
		<div class="yaml-toolbar-title">
			Kubernetes YAML (read-only)
		</div>
		<div class="yaml-toolbar-actions">
			<button
				type="button"
				class="hdr-btn"
				class:active={isWrap}
				aria-pressed={isWrap}
				data-testid="yaml-wrap-toggle"
				onclick={() => (isWrap = !isWrap)}
				title="Переключить перенос строк"
			>
				<span>{isWrap ? 'Без переноса' : 'С переносом'}</span>
			</button>
			<button
				type="button"
				class="hdr-btn"
				onclick={handleCopy}
				disabled={loading || !!error || !yamlContent}
				title="Скопировать YAML"
			>
				{#if copied}
					<Check size={13} style="color: var(--status-running);" />
					<span>Скопировано</span>
				{:else}
					<Copy size={13} />
					<span>Копировать</span>
				{/if}
			</button>
			<button
				type="button"
				class={isPodView ? 'hdr-btn hdr-btn-quiet' : 'hdr-btn'}
				onclick={loadYaml}
				disabled={loading}
				title="Обновить"
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} />
				<span>Обновить</span>
			</button>
		</div>
	</div>

	{#if loading}
		<div
			role="status"
			class={isPodView ? 'yaml-state' : ''}
			style={isPodView ? undefined : 'padding: 32px; text-align: center; color: var(--text-muted); font-size: 12px;'}
		>
			Загрузка YAML манифеста...
		</div>
	{:else if error}
		{#if isPodView}
			<div class="yaml-error-banner" role="alert">
				<div class="yaml-error-head">
					<AlertTriangle size={15} style="flex-shrink: 0;" />
					<span>{errorType === 'forbidden' ? '403 · Недостаточно прав' : 'Не удалось загрузить YAML'}</span>
				</div>
				<div class="yaml-error-msg">{error}</div>
				<button type="button" class="hdr-btn" onclick={loadYaml}>
					Повторить
				</button>
			</div>
		{:else}
			<ErrorState
				type={errorType}
				message={error}
				actionLabel="Повторить"
				onAction={loadYaml}
			/>
		{/if}
	{:else if !yamlContent.trim()}
		<div class="yaml-state" role="status">
			YAML манифест пуст.
		</div>
	{:else}
		<pre class="yaml-pre" style={isWrap ? 'white-space: pre-wrap; overflow-wrap: anywhere;' : 'white-space: pre;'}>{yamlContent}</pre>
	{/if}
</div>
