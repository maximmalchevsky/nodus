<script lang="ts">
	import { untrack } from 'svelte';
	import { appendMetric, metricTrend, type MetricPoint } from '../../resources/metricHistory';
	import type { RawResource } from '../../api/types';
	import { ApiClientError } from '../../api/client';
	import { localeStore, tr, type AppLocale } from '../../i18n';
	import {
		formatCpu,
		formatMemory,
		formatPercent,
		getMetrics,
		telemetryMessage,
		type MetricsSample,
		type MetricValue
	} from '../../api/telemetry';
	import {
		getPrometheusHistory,
		PROMETHEUS_RANGES,
		prometheusErrorMessage,
		type PrometheusHistory,
		type PrometheusRange
	} from '../../api/prometheus';
	import { prometheusEnabled } from '../../stores/features';
	import PrometheusHistoryChart from './PrometheusHistoryChart.svelte';

	let { clusterId, kind, resource }: { clusterId: string; kind: 'pods' | 'nodes'; resource: RawResource } = $props();
	let loc = $derived($localeStore);
	let sample = $state<MetricsSample | null>(null);
	let history = $state.raw<MetricPoint[]>([]);
	let cpuTrend = $derived(metricTrend(history, 'cpu'));
	let memoryTrend = $derived(metricTrend(history, 'memory'));
	let identity = $derived(JSON.stringify([clusterId, kind, resource.metadata.namespace, resource.metadata.name, resource.metadata.uid]));
	let rawError = $state<unknown>(null);
	let error = $derived(rawError ? telemetryMessage(rawError, loc) : '');
	let isMissingSample = $state(false);
	let loading = $state(false);
	let now = $state(Date.now());
	let controller: AbortController | undefined;
	let timer: ReturnType<typeof setInterval> | undefined;
	let stale = $derived(Boolean(sample && (error || now - Date.parse(sample.timestamp) > 120000)));
	let viewMode = $state<'live' | 'history'>('live');
	let historyRange = $state<PrometheusRange>('1h');
	let historyData = $state<PrometheusHistory | null>(null);
	let historyRawError = $state<unknown>(null);
	let historyError = $derived(historyRawError ? prometheusErrorMessage(historyRawError, loc) : '');
	let historyLoading = $state(false);
	let historyController: AbortController | undefined;
	let historyGen = 0;

	function formatShortTime(ts: string, locale: AppLocale): string {
		const d = new Date(ts);
		return Number.isNaN(d.getTime()) ? ts : d.toLocaleTimeString(locale === 'en' ? 'en-US' : 'ru-RU');
	}

	function formatTooltipMeta(ts: string, windowStr: string, locale: AppLocale): string {
		const d = new Date(ts);
		const full = Number.isNaN(d.getTime()) ? ts : d.toLocaleString(locale === 'en' ? 'en-US' : 'ru-RU');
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
				const updated = appendMetric(history, next);
				if (updated !== history) {
					history = updated;
					sample = next;
				}
				rawError = null;
				isMissingSample = false;
				now = Date.now();
			}
		} catch (e) {
			if (!request.signal.aborted) {
				rawError = e;
				isMissingSample = e instanceof ApiClientError && e.code === 'METRICS_SAMPLE_MISSING';
			}
		} finally {
			if (controller === request) {
				controller = undefined;
				loading = false;
			}
		}
	}

	function stopHistory() {
		historyGen++;
		historyController?.abort();
		historyController = undefined;
		historyLoading = false;
	}

	function clearHistory() {
		stopHistory();
		historyData = null;
		historyRawError = null;
	}

	async function loadHistory(range: PrometheusRange = historyRange) {
		if (!$prometheusEnabled) return;
		stopHistory();
		historyData = null;
		historyRawError = null;
		if (!resource.metadata.uid) {
			historyRawError = new ApiClientError(409, 'RESOURCE_CHANGED', 'Missing resource UID');
			return;
		}
		const myGen = historyGen;
		const req = new AbortController();
		historyController = req;
		historyLoading = true;
		try {
			const next = await getPrometheusHistory(
				clusterId,
				kind,
				resource.metadata.namespace,
				resource.metadata.name,
				resource.metadata.uid,
				range,
				req.signal
			);
			if (!req.signal.aborted && historyGen === myGen) {
				historyData = next;
				historyRawError = null;
			}
		} catch (e) {
			if (!req.signal.aborted && historyGen === myGen) {
				historyRawError = e;
			}
		} finally {
			if (historyController === req && historyGen === myGen) {
				historyController = undefined;
				historyLoading = false;
			}
		}
	}

	function enterHistory() {
		if (!$prometheusEnabled) return;
		stop();
		viewMode = 'history';
		void loadHistory(historyRange);
	}

	function selectHistoryRange(range: PrometheusRange) {
		if (viewMode !== 'history' || !$prometheusEnabled) return;
		if (historyRange === range && (historyLoading || historyData)) return;
		historyRange = range;
		void loadHistory(range);
	}

	function returnToLive() {
		clearHistory();
		viewMode = 'live';
		visibility();
	}

	function formatHistoryWindow(startMs: number, endMs: number, locale: AppLocale): string {
		const fmt = (ms: number) => {
			const d = new Date(ms);
			return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString(locale === 'en' ? 'en-US' : 'ru-RU');
		};
		return `${fmt(startMs)} – ${fmt(endMs)}`;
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
		if (viewMode === 'live' && !document.hidden) {
			void refresh();
			timer = setInterval(() => void refresh(), 30000);
		}
	}

	$effect(() => {
		if (!$prometheusEnabled && viewMode === 'history') {
			clearHistory();
			viewMode = 'live';
			untrack(visibility);
		}
	});

	$effect(() => {
		// Watch resource identity only. A metadata update from watch must not restart polling.
		void identity;
		sample = null;
		rawError = null;
		isMissingSample = false;
		history = [];
		clearHistory();
		viewMode = 'live';
		document.addEventListener('visibilitychange', visibility);
		untrack(visibility);
		return () => {
			document.removeEventListener('visibilitychange', visibility);
			stop();
			clearHistory();
		};
	});
</script>

<section aria-label={viewMode === 'history' ? tr(loc, 'История метрик', 'Metrics history') : tr(loc, 'Текущие метрики', 'Current metrics')} class="metrics-section" class:metrics-compact={!sample && viewMode === 'live'}>
	{#if viewMode === 'history' && $prometheusEnabled}
		<header class="metrics-header">
			<div class="metrics-header-info">
				<h2 class="metrics-heading">{tr(loc, 'CPU и память', 'CPU & Memory')}</h2>
				<span class="metrics-sep" aria-hidden="true">·</span>
				<span class="metrics-time">{tr(loc, 'История', 'History')}</span>
			</div>
			<div class="metrics-controls">
				<div class="metrics-ranges" role="group" aria-label={tr(loc, 'Период истории', 'History range')}>
					{#each PROMETHEUS_RANGES as r (r)}
						<button
							type="button"
							class="metrics-refresh"
							class:metrics-range-active={historyRange === r}
							aria-pressed={historyRange === r}
							onclick={() => selectHistoryRange(r)}
						>
							{r}
						</button>
					{/each}
				</div>
				<button type="button" class="metrics-refresh" onclick={returnToLive}>{tr(loc, 'Текущие', 'Live')}</button>
				<button type="button" class="metrics-refresh" onclick={() => void loadHistory(historyRange)} disabled={historyLoading}>{tr(loc, 'Обновить', 'Refresh')}</button>
			</div>
		</header>
		<div class="metrics-body">
			{#if historyLoading}
				<div role="status" class="metrics-status metrics-history-state">{tr(loc, 'Загрузка истории Prometheus…', 'Loading Prometheus history…')}</div>
			{:else if historyError}
				<div role="alert" class="metrics-status metrics-error metrics-history-state">{historyError}</div>
			{:else if historyData && historyData.points.length === 0}
				<div role="status" class="metrics-status metrics-history-state">
					<span>{tr(loc, 'За выбранный период данных Prometheus нет.', 'No Prometheus data for the selected range.')}</span>
					<span class="metrics-sep" aria-hidden="true">·</span>
					<span class="tabular-num">{formatHistoryWindow(historyData.start, historyData.end, loc)}</span>
				</div>
			{:else if historyData}
				<PrometheusHistoryChart history={historyData} {loc} />
			{/if}
		</div>
	{:else if !sample}
		<div class="metrics-compact-row">
			<div class="metrics-compact-info">
				<h2 class="metrics-heading">{tr(loc, 'CPU и память', 'CPU & Memory')}</h2>
				<span class="metrics-sep" aria-hidden="true">·</span>
				{#if loading}
					<span role="status" class="metrics-status">{tr(loc, 'Загрузка метрик…', 'Loading metrics…')}</span>
				{:else if error}
					<span role="status" class="metrics-status" class:metrics-error={!isMissingSample}>{error}</span>
				{:else}
					<span role="status" class="metrics-status">{tr(loc, 'Замер метрик пока не получен.', 'No metrics sample yet.')}</span>
				{/if}
			</div>
			<div class="metrics-controls">
				{#if $prometheusEnabled}
					<button type="button" class="metrics-refresh" onclick={enterHistory}>{tr(loc, 'История', 'History')}</button>
				{/if}
				<button type="button" class="metrics-refresh" onclick={refresh} disabled={loading}>{tr(loc, 'Обновить', 'Refresh')}</button>
			</div>
		</div>
	{:else}
		<header class="metrics-header">
			<div class="metrics-header-info">
				<h2 class="metrics-heading">{tr(loc, 'CPU и память', 'CPU & Memory')}</h2>
				<span class="metrics-sep" aria-hidden="true">·</span>
				<span class="metrics-time tabular-num" title={formatTooltipMeta(sample.timestamp, sample.window, loc)}>
					{formatShortTime(sample.timestamp, loc)}
				</span>
				{#if stale}<span class="metrics-stale">{tr(loc, '· предыдущие данные', '· stale data')}</span>{/if}
			</div>
			<div class="metrics-controls">
				{#if $prometheusEnabled}
					<button type="button" class="metrics-refresh" onclick={enterHistory}>{tr(loc, 'История', 'History')}</button>
				{/if}
				<button type="button" class="metrics-refresh" onclick={refresh} disabled={loading}>{tr(loc, 'Обновить', 'Refresh')}</button>
			</div>
		</header>
		<div class="metrics-body">
			{#if error}
				<div role="status" class="metrics-status" class:metrics-error={!isMissingSample}>{error}</div>
			{/if}
			{#snippet trend(label: string, series: NonNullable<ReturnType<typeof metricTrend>>, format: typeof formatCpu)}
				{@const range = series.min === series.max ? format({ value: series.max }) : `${format({ value: series.min })} – ${format({ value: series.max })}`}
				<div class="metric-trend">
					<div class="trend-legend"><span>{label}</span><span>{range}</span></div>
					<svg viewBox="0 0 240 36" preserveAspectRatio="none" role="img" aria-label={`${label} · ${range}`}>
						<path d="M0,33H240" stroke="var(--border)" vector-effect="non-scaling-stroke" />
						<path d={series.path} stroke="var(--accent)" fill="none" stroke-width="1.5" vector-effect="non-scaling-stroke" />
						{#each series.dots as point (point.time)}
							<circle cx={point.x} cy={point.y} r="1.7" fill="var(--accent)">
								<title>{formatShortTime(new Date(point.time).toISOString(), loc)} · {format(point)}</title>
							</circle>
						{/each}
					</svg>
				</div>
			{/snippet}
			{#if cpuTrend || memoryTrend}
				<div class="metric-trends tabular-num">
					{#if cpuTrend}{@render trend('CPU', cpuTrend, formatCpu)}{/if}
					{#if memoryTrend}{@render trend(tr(loc, 'Память', 'Memory'), memoryTrend, formatMemory)}{/if}
				</div>
				<div class="trend-interval tabular-num">
					{tr(loc, 'Полные замеры', 'Complete samples')} ·
					{formatShortTime(new Date(history[0].time).toISOString(), loc)} – {formatShortTime(sample.timestamp, loc)}
				</div>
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
							<th>{kind === 'pods' ? tr(loc, 'Контейнер', 'Container') : tr(loc, 'Ресурс', 'Resource')}</th>
							<th title={kind === 'nodes' ? tr(loc, 'CPU (1000m = 1 CPU) · % от allocatable', 'CPU (1000m = 1 CPU) · % of allocatable') : tr(loc, 'CPU (1000m = 1 CPU) · % от limit контейнера', 'CPU (1000m = 1 CPU) · % of container limit')}>CPU</th>
							<th title={kind === 'nodes' ? tr(loc, 'Memory working set · % от allocatable', 'Memory working set · % of allocatable') : tr(loc, 'Memory working set · % от limit контейнера', 'Memory working set · % of container limit')}>{tr(loc, 'Память', 'Memory')}</th>
						</tr>
					</thead>
					<tbody>
						<tr>
							<td>{kind === 'nodes' ? 'Node' : tr(loc, 'Pod, сумма', 'Pod total')}{sample.partial ? tr(loc, ' · неполный замер', ' · partial sample') : ''}</td>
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

	.metrics-controls {
		display: flex;
		align-items: center;
		gap: 2px;
		flex-wrap: wrap;
	}

	.metrics-ranges {
		display: inline-flex;
		align-items: center;
		gap: 1px;
		margin-right: 4px;
	}

	.metrics-range-active {
		background: var(--bg-selected);
		border-color: var(--border-subtle);
		color: var(--text-bright);
		font-weight: 500;
	}

	.metrics-history-state {
		padding-top: 6px;
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 4px 6px;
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

	.metric-trends {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(100%, 190px), 1fr));
		gap: 8px 20px;
		padding-top: 6px;
	}

	.trend-legend,
	.trend-interval {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.trend-legend {
		display: flex;
		justify-content: space-between;
		gap: 6px;
		flex-wrap: wrap;
	}

	.metric-trend svg {
		display: block;
		margin-top: 4px;
		width: 100%;
		height: 36px;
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
