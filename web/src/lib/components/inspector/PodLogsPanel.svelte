<script lang="ts">
	import { untrack } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { getPreviousLogs, telemetryMessage, type LogDepth, type LogSnapshot } from '../../api/telemetry';
	import { getPodContainers, previousLogAvailability } from '../../resources/podDiagnostics';
	import { localeStore, tr } from '../../i18n';
	import { RefreshCw, AlertTriangle } from '@lucide/svelte';
	import LogsTab from './LogsTab.svelte';

	interface Props {
		clusterId: string;
		pod: RawResource;
		currentContainer?: string;
		logMode?: 'current' | 'previous';
		onContainerChange?: (name: string) => void;
		onLogModeChange?: (mode: 'current' | 'previous') => void;
	}

	let {
		clusterId,
		pod,
		currentContainer,
		logMode,
		onContainerChange,
		onLogModeChange
	}: Props = $props();

	let loc = $derived($localeStore);
	let localMode = $state<'current' | 'previous'>('current');
	let mode = $derived<'current' | 'previous'>(logMode ?? localMode);
	let localContainer = $state('');
	let containers = $derived(getPodContainers(pod));
	let lastPropContainer: string | undefined = undefined;

	$effect(() => {
		const current = untrack(() => localContainer);
		const propValid = Boolean(currentContainer && containers.some(c => c.name === currentContainer));
		if (propValid && currentContainer !== lastPropContainer) {
			lastPropContainer = currentContainer;
			localContainer = currentContainer!;
		} else if (!containers.some(c => c.name === current)) {
			localContainer = propValid ? currentContainer! : (containers[0]?.name ?? '');
		}
	});

	let container = $derived(localContainer);
	let previousEvidence = $derived(container ? previousLogAvailability(pod, container, loc) : null);
	let depth = $state<LogDepth>(500);
	let revision = $state(0);
	let loading = $state(false);
	let snapshot = $state<LogSnapshot | null>(null);
	let rawError = $state<unknown>(null);
	let error = $derived(rawError ? telemetryMessage(rawError, loc) : '');

	function choose(name: string) {
		localContainer = name;
		onContainerChange?.(name);
	}

	function selectMode(next: 'current' | 'previous') {
		if (logMode === undefined) {
			localMode = next;
		}
		onLogModeChange?.(next);
	}

	$effect(() => {
		const previous = mode === 'previous';
		const id = clusterId;
		const name = pod.metadata.name;
		const ns = pod.metadata.namespace;
		const uid = pod.metadata.uid;
		const selected = container;
		const lines = depth;
		void revision;
		snapshot = null;
		rawError = null;
		loading = false;
		if (!previous || !ns || !uid || !selected) return;
		const controller = new AbortController();
		untrack(() => {
			loading = true;
			getPreviousLogs(id, ns, name, uid, selected, lines, controller.signal)
				.then(result => {
					if (!controller.signal.aborted) snapshot = result;
				})
				.catch(e => {
					if (!controller.signal.aborted) rawError = e;
				})
				.finally(() => {
					if (!controller.signal.aborted) loading = false;
				});
		});
		return () => controller.abort();
	});
</script>

<div class="log-modes" aria-label={tr(loc, 'Режим логов', 'Log mode')}>
	<button type="button" class="hdr-btn" aria-pressed={mode === 'current'} onclick={() => selectMode('current')}>{tr(loc, 'Текущие', 'Current')}</button>
	<button
		type="button"
		class="hdr-btn"
		aria-pressed={mode === 'previous'}
		disabled={!pod.metadata.uid || !pod.metadata.namespace || !containers.length}
		onclick={() => selectMode('previous')}
	>
		{tr(loc, 'Предыдущие', 'Previous')}
	</button>
	{#if mode === 'previous'}
		<span class="mode-note">{tr(loc, 'Снимок предыдущего запуска · без live-потока', 'Previous container run snapshot · not live-streaming')}</span>
	{/if}
</div>

{#if mode === 'current'}
	<LogsTab {clusterId} {pod} initialContainer={container} onContainerChange={choose} />
{:else}
	<section class="previous" aria-label={tr(loc, 'Логи предыдущего запуска', 'Previous container run logs')}>
		<div class="previous-controls">
			<label class="prev-field">
				<span>{tr(loc, 'Контейнер', 'Container')}</span>
				<select class="log-container-picker" value={container} onchange={e => choose(e.currentTarget.value)}>
					{#each containers as c (c.name)}
						<option value={c.name}>{c.name}</option>
					{/each}
				</select>
			</label>
			<label class="prev-field">
				<span>{tr(loc, 'Строк', 'Lines')}</span>
				<select
					class="log-container-picker"
					value={String(depth)}
					onchange={e => {
						const n = Number(e.currentTarget.value);
						if (n === 200 || n === 500 || n === 1000) depth = n;
					}}
				>
					<option>200</option>
					<option>500</option>
					<option>1000</option>
				</select>
			</label>
			<button type="button" class="hdr-btn hdr-btn-quiet" disabled={loading || !pod.metadata.namespace || !pod.metadata.uid || !container} onclick={() => revision++}>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} />
				<span>{tr(loc, 'Обновить снимок', 'Refresh snapshot')}</span>
			</button>
			{#if previousEvidence?.available}
				<span class="prev-evidence">
					lastState.terminated: {previousEvidence.reason} · exit {previousEvidence.exitCode ?? tr(loc, 'не указан', 'not reported')}
				</span>
			{/if}
		</div>
		{#if !pod.metadata.namespace || !pod.metadata.uid || !container}
			<div class="log-panel-state log-panel-state-warn" role="status">
				{tr(loc, 'Поток недоступен: недостаточно данных Pod или контейнера для чтения предыдущих логов.', 'Logs unavailable: insufficient Pod or container metadata to read previous logs.')}
			</div>
		{:else if loading}
			<div class="log-panel-state" role="status">{tr(loc, 'Загрузка предыдущих логов…', 'Loading previous logs…')}</div>
		{:else if error}
			<div class="log-inline-notice log-inline-notice-error" role="status">
				<div style="display:flex; align-items:center; gap:8px;">
					<AlertTriangle size={14} style="flex-shrink:0;" />
					<span>{error}</span>
				</div>
			</div>
		{:else if snapshot}
			{#if snapshot.truncated}
				<div class="log-inline-notice log-inline-notice-info" role="status">
					{tr(loc, 'Часть логов обрезана из-за ограничения размера или числа строк.', 'Logs output was truncated due to size or line limit.')}
				</div>
			{/if}
			{#if snapshot.text}
				<div class="logs-viewport previous-viewport">
					<pre class="previous-pre">{snapshot.text}</pre>
				</div>
			{:else}
				<div class="log-panel-state" role="status">{tr(loc, 'Снимок пуст.', 'Snapshot is empty.')}</div>
			{/if}
		{/if}
	</section>
{/if}

<style>
	.log-modes {
		display: flex;
		gap: 6px 14px;
		flex-wrap: wrap;
		padding: 4px 14px 0;
		min-height: 32px;
		background: var(--bg-sidebar);
		align-items: center;
		flex-shrink: 0;
	}
	.log-modes button {
		border: 0;
		padding: 0;
		color: var(--text-muted);
		background: transparent;
	}
	.log-modes button:hover:not(:disabled) {
		background: transparent;
		text-decoration: underline;
	}
	.log-modes button[aria-pressed='true'] {
		color: var(--text-bright);
		font-weight: 600;
	}
	.log-modes button[aria-pressed='true']::before {
		content: '';
		width: 5px;
		height: 5px;
		background: currentColor;
		border-radius: 50%;
	}
	.mode-note {
		margin-left: auto;
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}
	.previous {
		display: flex;
		flex-direction: column;
		flex: 1;
		min-height: 0;
		min-width: 0;
		overflow: hidden;
	}
	.previous-controls {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px 12px;
		padding: 6px 16px;
		min-height: 40px;
		border-bottom: 1px solid var(--border);
		background: var(--bg-sidebar);
		flex-shrink: 0;
	}
	.prev-field {
		display: inline-flex;
		gap: 6px;
		align-items: center;
		font-size: 12px;
		color: var(--text-muted);
		white-space: nowrap;
	}
	.prev-evidence {
		margin-left: auto;
		font-size: 11.5px;
		color: var(--text-muted);
		font-family: var(--font-mono);
		overflow-wrap: anywhere;
		min-width: 0;
	}
	.previous-viewport {
		padding: 12px 16px 16px;
	}
	.previous-pre {
		margin: 0;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		font-size: 12.5px;
		line-height: 1.5;
		font-family: var(--font-mono);
		color: var(--logs-text);
		user-select: text;
	}
	@media (max-width: 680px) {
		.mode-note,
		.prev-evidence {
			margin-left: 0;
			flex-basis: 100%;
		}
	}
</style>
