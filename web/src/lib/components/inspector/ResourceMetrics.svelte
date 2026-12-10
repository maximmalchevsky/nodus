<script lang="ts">
	import { onMount } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { ApiClientError } from '../../api/client';
	import { getMetrics, telemetryMessage, type MetricsSample, type MetricValue } from '../../api/telemetry';

	let { clusterId, kind, resource }: { clusterId: string; kind: 'pods' | 'nodes'; resource: RawResource } = $props();
	let sample = $state<MetricsSample | null>(null);
	let error = $state('');
	let isMissingSample = $state(false);
	let loading = $state(false);
	let now = $state(Date.now());
	let controller: AbortController | undefined;
	let timer: ReturnType<typeof setInterval> | undefined;
	let stale = $derived(Boolean(sample && (error || now - Date.parse(sample.timestamp) > 120000)));

	function trimDecimal(n: number, maxDecimals: number): string {
		return String(Number(n.toFixed(maxDecimals)));
	}

	function formatCpu(v: MetricValue | undefined): string {
		if (v === undefined) return '—';
		if (v.value === 0) return '0m';
		if (v.value < 1) {
			const m = v.value * 1000;
			if (m < 0.1) return '<1m';
			if (m < 1) return `${trimDecimal(m, 1)}m`;
			return `${Math.round(m)}m`;
		}
		return `${trimDecimal(v.value, 2)} CPU`;
	}

	function formatMemory(v: MetricValue | undefined): string {
		if (v === undefined) return '—';
		if (v.value === 0) return '0 MiB';
		if (v.value < 1024) {
			if (v.value < 0.1) return '<1 MiB';
			if (v.value < 1) return `${trimDecimal(v.value, 1)} MiB`;
			return `${Math.round(v.value)} MiB`;
		}
		if (v.value < 1024 * 1024) {
			return `${trimDecimal(v.value / 1024, 2)} GiB`;
		}
		return `${trimDecimal(v.value / (1024 * 1024), 2)} TiB`;
	}

	function formatPercent(percent: number): string {
		return `${trimDecimal(percent, 1)}%`;
	}

	function formatShortTime(ts: string): string {
		const d = new Date(ts);
		return Number.isNaN(d.getTime()) ? ts : d.toLocaleTimeString('ru-RU');
	}

	function formatTooltipMeta(ts: string, windowStr: string): string {
		const d = new Date(ts);
		const full = Number.isNaN(d.getTime()) ? ts : d.toLocaleString('ru-RU');
		const roundedWindow = /^\d+\.\d+s$/.test(windowStr)
			? `${Math.round(parseFloat(windowStr))}s`
			: windowStr;
		return roundedWindow ? `${full} · ${roundedWindow}` : full;
	}

	async function refresh() {
		if (controller || document.hidden || !resource.metadata.uid) return;
		const request = new AbortController();
		controller = request;
		loading = true;
		now = Date.now();
		try {
			const next = await getMetrics(
				clusterId,
				kind,
				resource.metadata.namespace,
				resource.metadata.name,
				resource.metadata.uid,
				request.signal
			);
			if (!request.signal.aborted) {
				sample = next;
				error = '';
				isMissingSample = false;
				now = Date.now();
			}
		} catch (e) {
			if (!request.signal.aborted) {
				error = telemetryMessage(e);
				isMissingSample = e instanceof ApiClientError && e.code === 'METRICS_SAMPLE_MISSING';
			}
		} finally {
			if (controller === request) {
				controller = undefined;
				loading = false;
			}
		}
	}

	function stop() {
		if (timer !== undefined) {
			clearInterval(timer);
			timer = undefined;
		}
		controller?.abort();
		controller = undefined;
		loading = false;
	}

	function visibility() {
		stop();
		if (!document.hidden) {
			void refresh();
			timer = setInterval(() => void refresh(), 30000);
		}
	}

	onMount(() => {
		document.addEventListener('visibilitychange', visibility);
		visibility();
		return () => {
			document.removeEventListener('visibilitychange', visibility);
			stop();
		};
	});
</script>

<section aria-label="Текущие метрики" class="metrics-section" class:metrics-compact={!sample}>
	{#if !sample}
		<div class="metrics-compact-row">
			<div class="metrics-compact-info">
				<h2 class="metrics-heading">CPU и память</h2>
				<span class="metrics-sep" aria-hidden="true">·</span>
				{#if loading}
					<span role="status" class="metrics-status">Загрузка метрик…</span>
				{:else if error}
					<span role="status" class="metrics-status" class:metrics-error={!isMissingSample}>{error}</span>
				{:else}
					<span role="status" class="metrics-status">Замер метрик пока не получен.</span>
				{/if}
			</div>
			<button type="button" class="metrics-refresh" onclick={refresh} disabled={loading}>Обновить</button>
		</div>
	{:else}
		<header class="metrics-header">
			<div class="metrics-header-info">
				<h2 class="metrics-heading">CPU и память</h2>
				<span class="metrics-sep" aria-hidden="true">·</span>
				<span class="metrics-time tabular-num" title={formatTooltipMeta(sample.timestamp, sample.window)}>
					{formatShortTime(sample.timestamp)}
				</span>
				{#if stale}<span class="metrics-stale">· предыдущие данные</span>{/if}
			</div>
			<button type="button" class="metrics-refresh" onclick={refresh} disabled={loading}>Обновить</button>
		</header>
		<div class="metrics-body">
			{#if error}
				<div role="status" class="metrics-status" class:metrics-error={!isMissingSample}>{error}</div>
			{/if}
			{#snippet metricCell(v: MetricValue | undefined, formatter: (value: MetricValue | undefined) => string)}
				<td class="tabular-num">
					{#if v === undefined}
						—
					{:else}
						<span>{formatter(v)}</span>{#if v.percent !== undefined}{' '}<span class="metrics-pct">({formatPercent(v.percent)})</span>{/if}
					{/if}
				</td>
			{/snippet}
			<div class="metrics-table">
				<table class="res-table">
					<thead>
						<tr>
							<th>{kind === 'pods' ? 'Контейнер' : 'Ресурс'}</th>
							<th title={kind === 'nodes' ? 'CPU (1000m = 1 CPU) · % от allocatable' : 'CPU (1000m = 1 CPU) · % от limit контейнера'}>CPU</th>
							<th title={kind === 'nodes' ? 'Memory working set · % от allocatable' : 'Memory working set · % от limit контейнера'}>Память</th>
						</tr>
					</thead>
					<tbody>
						<tr>
							<td>{kind === 'nodes' ? 'Node' : 'Pod, сумма'}{sample.partial ? ' · неполный замер' : ''}</td>
							{@render metricCell(sample.usage.cpu, formatCpu)}
							{@render metricCell(sample.usage.memory, formatMemory)}
						</tr>
						{#each sample.containers ?? [] as row (row.name)}
							<tr>
								<td>{row.name}</td>
								{@render metricCell(row.cpu, formatCpu)}
								{@render metricCell(row.memory, formatMemory)}
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		</div>
	{/if}
</section>

<style>
	.metrics-section {
		flex-shrink: 0;
		padding-bottom: 12px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.metrics-section:last-child {
		padding-bottom: 0;
		border-bottom: 0;
	}

	.metrics-compact-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
		flex-wrap: wrap;
	}

	.metrics-compact-info {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 4px 8px;
		min-width: 0;
	}

	.metrics-heading {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
		letter-spacing: normal;
		text-transform: none;
	}

	.metrics-sep {
		color: var(--text-dim);
		font-size: 12px;
	}

	.metrics-status {
		color: var(--text-muted);
		font-size: 12px;
	}

	.metrics-status.metrics-error {
		color: var(--status-error);
	}

	.metrics-header-info {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 4px 8px;
		min-width: 0;
	}

	.metrics-time,
	.metrics-stale {
		font-size: 12px;
	}

	.metrics-time {
		color: var(--text-muted);
	}

	.metrics-stale {
		color: var(--status-warn);
	}

	.metrics-refresh {
		height: 26px;
		padding: 0 8px;
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		background: transparent;
		color: var(--text-muted);
		font-size: 12px;
		cursor: pointer;
		display: inline-flex;
		align-items: center;
		white-space: nowrap;
		transition: background-color 0.12s ease, color 0.12s ease, border-color 0.12s ease;
	}

	.metrics-refresh:hover:not(:disabled) {
		background: var(--bg-hover);
		border-color: var(--border-subtle);
		color: var(--text-bright);
	}

	.metrics-refresh:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.metrics-refresh:disabled {
		opacity: 0.5;
		cursor: default;
	}

	.metrics-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding-bottom: 8px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.metrics-body {
		padding-top: 4px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.metrics-pct {
		margin-left: 6px;
		color: var(--text-muted);
		font-size: 11.5px;
	}

	.metrics-table {
		overflow-x: auto;
	}

	.metrics-table .res-table th {
		position: static;
		background: transparent;
		padding: 6px 12px 6px 0;
		cursor: default;
		border-bottom: 1px solid var(--border-subtle);
	}

	.metrics-table .res-table th:hover {
		color: var(--text-muted);
	}

	.metrics-table .res-table td {
		padding: 6px 12px 6px 0;
		height: auto;
	}

	.metrics-table .res-table td:first-child {
		overflow-wrap: anywhere;
	}

	.metrics-table .res-table tbody tr:last-child td {
		border-bottom: 0;
	}
</style>
