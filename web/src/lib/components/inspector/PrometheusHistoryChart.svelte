<script lang="ts">
	import type { PrometheusHistory } from '../../api/prometheus';
	import { formatCpu, formatMemory } from '../../api/telemetry';
	import type { AppLocale } from '../../i18n';
	import { tr } from '../../i18n';
	import {
		buildPrometheusSeries,
		CHART_HEIGHT,
		CHART_PAD_BOTTOM,
		CHART_PAD_TOP,
		CHART_PAD_X,
		CHART_WIDTH,
		findNearestPointIndex,
		timeToX,
		type PrometheusSeries
	} from '../../resources/prometheusChart';

	let {
		history,
		loc
	}: {
		history: PrometheusHistory;
		loc: AppLocale;
	} = $props();

	let activeIndex = $state<number | null>(null);
	let cpuSeries = $derived(buildPrometheusSeries(history, 'cpu'));
	let memorySeries = $derived(buildPrometheusSeries(history, 'memory'));
	let hasMissingSeries = $derived(!cpuSeries || !memorySeries);
	let activePoint = $derived(
		activeIndex !== null && activeIndex >= 0 && activeIndex < history.points.length
			? history.points[activeIndex]
			: null
	);
	let activeX = $derived(activePoint ? timeToX(activePoint.time, history.start, history.end) : null);

	$effect(() => {
		// Reset selection whenever a new history dataset arrives.
		void history;
		activeIndex = null;
	});

	function formatAxisTime(ms: number, range: PrometheusHistory['range'], locale: AppLocale): string {
		const d = new Date(ms);
		if (Number.isNaN(d.getTime())) return '—';
		const tag = locale === 'en' ? 'en-US' : 'ru-RU';
		if (range === '24h') {
			return d.toLocaleString(tag, {
				month: 'short',
				day: 'numeric',
				hour: '2-digit',
				minute: '2-digit'
			});
		}
		return d.toLocaleTimeString(tag, { hour: '2-digit', minute: '2-digit' });
	}

	function formatFullTime(ms: number, locale: AppLocale): string {
		const d = new Date(ms);
		return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString(locale === 'en' ? 'en-US' : 'ru-RU');
	}

	function formatStep(stepMs: number, locale: AppLocale): string {
		const sec = Math.round(stepMs / 1000);
		if (sec >= 60 && sec % 60 === 0) {
			const min = sec / 60;
			return locale === 'en' ? `${min}m step` : `шаг ${min} мин`;
		}
		return locale === 'en' ? `${sec}s step` : `шаг ${sec} с`;
	}

	function formatRangeLabel(series: PrometheusSeries, format: typeof formatCpu): string {
		return series.min === series.max
			? format({ value: series.max })
			: `${format({ value: series.min })} – ${format({ value: series.max })}`;
	}

	function onPointerMove(event: PointerEvent) {
		const el = event.currentTarget as HTMLElement;
		const rect = el.getBoundingClientRect();
		if (rect.width <= 0) return;
		const ratio = (event.clientX - rect.left) / rect.width;
		activeIndex = findNearestPointIndex(history, ratio);
	}

	function onPointerLeave() {
		activeIndex = null;
	}

	function onKeyDown(event: KeyboardEvent) {
		const len = history.points.length;
		if (len === 0) return;
		if (event.key === 'ArrowRight') {
			event.preventDefault();
			activeIndex = activeIndex === null ? 0 : Math.min(len - 1, activeIndex + 1);
		} else if (event.key === 'ArrowLeft') {
			event.preventDefault();
			activeIndex = activeIndex === null ? len - 1 : Math.max(0, activeIndex - 1);
		} else if (event.key === 'Home') {
			event.preventDefault();
			activeIndex = 0;
		} else if (event.key === 'End') {
			event.preventDefault();
			activeIndex = len - 1;
		} else if (event.key === 'Escape') {
			if (activeIndex !== null) {
				event.preventDefault();
				activeIndex = null;
			}
		}
	}
</script>

<div class="prom-wrap">
	<div class="prom-meta-row tabular-num">
		<span class="prom-source">{tr(loc, 'Источник: Prometheus', 'Source: Prometheus')}</span>
		<span class="prom-sep" aria-hidden="true">·</span>
		<span>{formatStep(history.step, loc)}</span>
		{#if history.partial || hasMissingSeries}
			<span class="prom-sep" aria-hidden="true">·</span>
			<span class="prom-partial" role="status">{tr(loc, 'неполные данные', 'partial data')}</span>
		{/if}
	</div>

	{#snippet plot(label: string, key: 'cpu' | 'memory', series: PrometheusSeries | null, format: typeof formatCpu)}
		{@const activeVal = activePoint ? activePoint[key] : undefined}
		{@const activeDot = activeIndex !== null && series ? series.dots.find((d) => d.index === activeIndex) : undefined}
		{@const rangeText = series ? formatRangeLabel(series, format) : tr(loc, 'нет данных', 'no data')}
		<div class="prom-chart">
			<div class="prom-legend tabular-num">
				<span class="prom-label">{label}</span>
				<span class="prom-range">
					{#if activePoint}
						{activeVal !== undefined ? format({ value: activeVal }) : '—'}
						<span class="prom-min-max">· {rangeText}</span>
					{:else}
						{rangeText}
					{/if}
				</span>
			</div>
			{#if series}
				<div
					class="prom-plot-hit"
					role="slider"
					tabindex="0"
					aria-label={`${label} · Prometheus · ${rangeText}`}
					aria-valuemin={0}
					aria-valuemax={Math.max(0, history.points.length - 1)}
					aria-valuenow={activeIndex ?? 0}
					aria-valuetext={activePoint
						? `${formatFullTime(activePoint.time, loc)}, ${label} ${activeVal !== undefined ? format({ value: activeVal }) : tr(loc, 'нет данных', 'no data')}`
						: rangeText}
					onpointermove={onPointerMove}
					onpointerleave={onPointerLeave}
					onkeydown={onKeyDown}
					onblur={() => (activeIndex = null)}
				>
					<svg
						class="prom-svg"
						viewBox={`0 0 ${CHART_WIDTH} ${CHART_HEIGHT}`}
						preserveAspectRatio="none"
						aria-hidden="true"
					>
						<line
							x1={CHART_PAD_X}
							y1={CHART_PAD_TOP}
							x2={CHART_WIDTH - CHART_PAD_X}
							y2={CHART_PAD_TOP}
							stroke="var(--border-subtle)"
							stroke-width="1"
							vector-effect="non-scaling-stroke"
						/>
						<line
							x1={CHART_PAD_X}
							y1={CHART_HEIGHT - CHART_PAD_BOTTOM}
							x2={CHART_WIDTH - CHART_PAD_X}
							y2={CHART_HEIGHT - CHART_PAD_BOTTOM}
							stroke="var(--border)"
							stroke-width="1"
							vector-effect="non-scaling-stroke"
						/>
						{#if series.path}
							<path
								d={series.path}
								fill="none"
								stroke="var(--accent)"
								stroke-width="1.6"
								stroke-linejoin="round"
								vector-effect="non-scaling-stroke"
							/>
						{/if}
						{#each series.dots as dot (dot.time)}
							{#if series.dots.length <= 24 || dot.isolated}
								<circle cx={dot.x} cy={dot.y} r="1.8" fill="var(--accent)" />
							{/if}
						{/each}
						{#if activeX !== null}
							<line
								x1={activeX}
								y1={CHART_PAD_TOP - 2}
								x2={activeX}
								y2={CHART_HEIGHT - CHART_PAD_BOTTOM + 2}
								stroke="var(--text-dim)"
								stroke-width="1"
								stroke-dasharray="2 2"
								vector-effect="non-scaling-stroke"
							/>
						{/if}
						{#if activeDot}
							<circle
								cx={activeDot.x}
								cy={activeDot.y}
								r="3.2"
								fill="var(--bg-card)"
								stroke="var(--accent)"
								stroke-width="1.8"
								vector-effect="non-scaling-stroke"
							/>
						{/if}
					</svg>
				</div>
				<div class="prom-axis tabular-num">
					<span>{formatAxisTime(history.start, history.range, loc)}</span>
					<span>{formatAxisTime(history.end, history.range, loc)}</span>
				</div>
			{:else}
				<div class="prom-empty-plot">{tr(loc, 'Серия отсутствует', 'Series unavailable')}</div>
			{/if}
		</div>
	{/snippet}

	<div class="prom-charts">
		{@render plot('CPU', 'cpu', cpuSeries, formatCpu)}
		{@render plot(tr(loc, 'Память', 'Memory'), 'memory', memorySeries, formatMemory)}
	</div>

	<div class="prom-readout tabular-num" role="status" aria-live="polite">
		{#if activePoint}
			<span>{formatFullTime(activePoint.time, loc)}</span>
			<span class="prom-sep" aria-hidden="true">·</span>
			<span>CPU {activePoint.cpu !== undefined ? formatCpu({ value: activePoint.cpu }) : '—'}</span>
			<span class="prom-sep" aria-hidden="true">·</span>
			<span>{tr(loc, 'Память', 'Memory')} {activePoint.memory !== undefined ? formatMemory({ value: activePoint.memory }) : '—'}</span>
		{:else}
			<span class="prom-hint">
				{tr(
					loc,
					'Наведите курсор или используйте стрелки ← → для проверки значений.',
					'Hover or use ← → keys to inspect values.'
				)}
			</span>
		{/if}
	</div>
</div>

<style>
	.prom-wrap {
		display: flex;
		flex-direction: column;
		gap: 6px;
		padding-top: 6px;
	}

	.prom-meta-row,
	.prom-axis,
	.prom-readout {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 4px 6px;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.prom-axis {
		justify-content: space-between;
		gap: 2px 10px;
		font-size: 10.5px;
		line-height: 1.25;
		margin-top: 1px;
		color: var(--text-dim);
	}

	.prom-axis span {
		white-space: nowrap;
	}

	.prom-source {
		color: var(--text);
		font-weight: 500;
	}

	.prom-sep {
		color: var(--text-dim);
	}

	.prom-partial {
		color: var(--status-warn);
	}

	.prom-charts {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr));
		gap: 10px 18px;
	}

	.prom-chart {
		display: flex;
		flex-direction: column;
		gap: 3px;
		min-width: 0;
	}

	.prom-legend {
		display: flex;
		justify-content: space-between;
		align-items: baseline;
		gap: 8px;
		font-size: 11.5px;
	}

	.prom-label {
		color: var(--text-bright);
		font-weight: 500;
	}

	.prom-range {
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.prom-min-max {
		color: var(--text-dim);
	}

	.prom-plot-hit {
		border-radius: var(--radius-xs);
		cursor: crosshair;
	}

	.prom-plot-hit:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.prom-svg {
		display: block;
		width: 100%;
		height: 72px;
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
	}

	.prom-empty-plot {
		height: 72px;
		display: flex;
		align-items: center;
		justify-content: center;
		font-size: 11.5px;
		color: var(--text-dim);
		background: var(--bg-subtle);
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border);
	}

	.prom-readout {
		min-height: 16px;
		color: var(--text);
	}

	.prom-hint {
		color: var(--text-dim);
	}
</style>
