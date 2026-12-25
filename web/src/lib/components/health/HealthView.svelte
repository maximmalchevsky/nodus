<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import HealthChanges from './HealthChanges.svelte';
	import type { HealthFilters } from './healthNavigation';
	import { AlertTriangle, CheckCircle2, ExternalLink, RefreshCw, Search, X } from '@lucide/svelte';
	import {
		getClusterHealth,
		healthErrorMessage,
		type HealthResource,
		type HealthSeverity,
		type HealthSnapshot
	} from '$lib/api/clusterHealth';
	import {
		HEALTH_RESOURCES,
		buildRestartMap,
		degradedHealthSources,
		filterHealthIssues,
		formatHealthTimestamp,
		hasAnyReadableHealthSource,
		healthReasonDescription,
		healthResourceLabel,
		healthSeverityLabel,
		healthSourceStatusLabel,
		issueHref,
		issueKey,
		restartHref,
		restartPodKey,
		sanitizeDisplayReason
	} from './healthModel';
	import {
		activeClusterId,
		activeResourceCount,
		isCurrentResourceClusterScoped
	} from '$lib/stores/clusters';
	import { localeStore, t, tr } from '$lib/i18n';

	interface Props {
		clusterId: string;
	}

	let { clusterId }: Props = $props();
	let loc = $derived($localeStore);

	let snapshot = $state.raw<HealthSnapshot | null>(null);
	let previous = $state.raw<HealthSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? healthErrorMessage(rawError, loc) : '');

	let query = $state('');
	let namespaceFilter = $state('');
	let severityFilter = $state<'all' | HealthSeverity>('all');
	let resourceFilter = $state<'all' | HealthResource>('all');
	const pageSize = 100;
	let issueStart = $state(0);
	let restartStart = $state(0);
	let focusedRowIndex = $state(0);
	let searchInputEl = $state<HTMLInputElement | null>(null);
	let tableWrapEl = $state<HTMLElement | null>(null);

	let reqController: AbortController | null = null;
	let reqGen = 0;
	let loadedClusterId = '';
	let unmounted = false;

	let filtersActive = $derived(
		!!namespaceFilter || !!query || severityFilter !== 'all' || resourceFilter !== 'all'
	);
	let namespaces = $derived.by(() => {
		const names = new Set<string>();
		if (namespaceFilter && namespaceFilter !== '_cluster') names.add(namespaceFilter);
		for (const issue of snapshot?.issues ?? []) {
			if (issue.namespace) names.add(issue.namespace);
		}
		// Keep namespaces with only disappeared issues available for this comparison.
		for (const issue of previous?.issues ?? []) {
			if (issue.namespace && previous?.sources[issue.resource] === 'ok' &&
				snapshot?.sources[issue.resource] === 'ok') names.add(issue.namespace);
		}
		if (snapshot?.sources.pods === 'ok') {
			for (const pod of snapshot.restarts) names.add(pod.namespace);
		}
		return [...names].sort();
	});
	let scopedIssues = $derived(
		(snapshot?.issues ?? []).filter((issue) =>
			!namespaceFilter || (namespaceFilter === '_cluster'
				? issue.resource === 'nodes'
				: issue.namespace === namespaceFilter)
		)
	);
	let matchingIssues = $derived(
		filterHealthIssues(scopedIssues, query, severityFilter, resourceFilter)
	);
	let visibleIssues = $derived(matchingIssues.slice(issueStart, issueStart + pageSize));
	let degraded = $derived(snapshot ? degradedHealthSources(snapshot.sources) : []);
	let anyReadable = $derived(snapshot ? hasAnyReadableHealthSource(snapshot.sources) : false);
	let restartMap = $derived(
		snapshot && snapshot.sources.pods === 'ok'
			? buildRestartMap(snapshot.restarts)
			: new Map<string, number>()
	);
	let sortedRestarts = $derived.by(() => {
		if (!snapshot || snapshot.sources.pods !== 'ok') return [];
		return [...snapshot.restarts].sort((a, b) => {
			if (b.count !== a.count) return b.count - a.count;
			const ns = a.namespace.localeCompare(b.namespace);
			if (ns !== 0) return ns;
			return a.name.localeCompare(b.name);
		});
	});
	let matchingRestarts = $derived.by(() => {
		if (namespaceFilter === '_cluster') return [];
		const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
		return sortedRestarts.filter((pod) => {
			if (namespaceFilter && pod.namespace !== namespaceFilter) return false;
			const haystack = `pods ${pod.namespace} ${pod.name} ${pod.uid}`.toLowerCase();
			return tokens.every((token) => haystack.includes(token));
		});
	});
	let visibleRestarts = $derived(matchingRestarts.slice(restartStart, restartStart + pageSize));
	let criticalCount = $derived(scopedIssues.filter((i) => i.severity === 'critical').length);
	let warningCount = $derived(scopedIssues.length - criticalCount);

	function abortFetch() {
		reqGen += 1;
		reqController?.abort();
		reqController = null;
		loading = false;
	}

	async function fetchHealth(targetClusterId: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;

		try {
			const data = await getClusterHealth(targetClusterId, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || targetClusterId !== clusterId) return;
			previous = snapshot;
			snapshot = data;
			focusedRowIndex = 0;
		} catch (err: unknown) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || targetClusterId !== clusterId) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			rawError = err;
			previous = null;
			snapshot = null;
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	$effect(() => {
		if (!clusterId) return;
		activeClusterId.set(clusterId);
		isCurrentResourceClusterScoped.set(true);
		if (loadedClusterId !== clusterId) {
			loadedClusterId = clusterId;
			untrack(() => {
				clearFilters();
				previous = null;
				snapshot = null;
				rawError = null;
				void fetchHealth(clusterId);
			});
		}
	});

	$effect(() => {
		activeResourceCount.set(snapshot ? matchingIssues.length : null);
		issueStart = 0;
		focusedRowIndex = 0;
	});

	$effect(() => {
		// Alert-specific filters must not move the separate list of Pod restarts.
		void matchingRestarts;
		restartStart = 0;
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		activeResourceCount.set(null);
		isCurrentResourceClusterScoped.set(false);
	});

	export function captureFilters(): HealthFilters {
		return { query, namespaceFilter, severityFilter, resourceFilter };
	}

	export function restoreFilters(filters: HealthFilters) {
		({ query, namespaceFilter, severityFilter, resourceFilter } = filters);
	}

	function clearFilters() {
		query = '';
		namespaceFilter = '';
		severityFilter = 'all';
		resourceFilter = 'all';
		focusedRowIndex = 0;
	}

	function handleSearchKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && query) {
			e.preventDefault();
			query = '';
		}
	}

	function handleRowKeydown(e: KeyboardEvent, idx: number) {
		const len = visibleIssues.length;
		if (len === 0) return;
		let next = idx;
		if (e.key === 'ArrowDown') {
			next = Math.min(len - 1, idx + 1);
		} else if (e.key === 'ArrowUp') {
			next = Math.max(0, idx - 1);
		} else if (e.key === 'Home') {
			next = 0;
		} else if (e.key === 'End') {
			next = len - 1;
		} else {
			return;
		}
		e.preventDefault();
		focusedRowIndex = next;
		const el = tableWrapEl?.querySelector<HTMLAnchorElement>(`[data-health-link="${next}"]`);
		el?.focus();
	}

	function handleViewKeydown(e: KeyboardEvent) {
		if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
		const target = e.target as HTMLElement | null;
		if (
			target &&
			(target.tagName === 'INPUT' ||
				target.tagName === 'TEXTAREA' ||
				target.tagName === 'SELECT' ||
				target.isContentEditable)
		) {
			return;
		}
		if (e.key === '/') {
			e.preventDefault();
			searchInputEl?.focus();
		} else if (e.key === 'r') {
			e.preventDefault();
			if (!loading && clusterId) void fetchHealth(clusterId);
		}
	}
</script>

<svelte:window onkeydown={handleViewKeydown} />

{#snippet pager(total: number, start: number, label: string, move: (offset: number) => void)}
	{#if total > pageSize}
		<nav class="health-pager" aria-label={label}>
			<span class="muted tabular-num" aria-live="polite">
				{start + 1}–{Math.min(start + pageSize, total)} {tr(loc, 'из', 'of')} {total}
			</span>
			<button class="btn btn-sm" type="button" disabled={start === 0} onclick={() => move(start - pageSize)}>
				{tr(loc, 'Назад', 'Previous')}
			</button>
			<button class="btn btn-sm" type="button" disabled={start + pageSize >= total} onclick={() => move(start + pageSize)}>
				{tr(loc, 'Далее', 'Next')}
			</button>
		</nav>
	{/if}
{/snippet}

<div class="health-view">
	<header class="health-header">
		<div class="health-title-group">
			<h1 class="health-title">{tr(loc, 'Состояние кластера', 'Cluster health')}</h1>
			{#if snapshot}
				<select
					class="health-resource-select health-namespace"
					aria-label={tr(loc, 'Фильтр по namespace', 'Filter by namespace')}
					value={namespaceFilter}
					onchange={(e) => (namespaceFilter = e.currentTarget.value)}
				>
					<option value="">{tr(loc, 'Все namespace', 'All namespaces')}</option>
					<option value="_cluster">{tr(loc, 'Только узлы', 'Nodes only')}</option>
					{#each namespaces as ns (ns)}
						<option value={ns}>{ns}</option>
					{/each}
				</select>
				<span class="health-asof muted mono">{formatHealthTimestamp(snapshot.asOf, loc)}</span>
			{/if}
		</div>

		<div class="health-header-actions">
			{#if snapshot}
				<div class="health-summary-counts" aria-label={tr(loc, 'Сводка проблем', 'Issue counts')}>
					<span class="health-count health-count-critical" class:zero={criticalCount === 0}>
						<span class="sev-dot" aria-hidden="true"></span>
						<span class="tabular-num">{criticalCount}</span>
						<span>{healthSeverityLabel('critical', loc)}</span>
					</span>
					<span class="health-count health-count-warning" class:zero={warningCount === 0}>
						<span class="sev-dot" aria-hidden="true"></span>
						<span class="tabular-num">{warningCount}</span>
						<span>{healthSeverityLabel('warning', loc)}</span>
					</span>
				</div>
			{/if}

			<button
				type="button"
				class="btn btn-sm"
				disabled={loading}
				aria-label={tr(loc, 'Обновить сводку состояния', 'Refresh health summary')}
				onclick={() => void fetchHealth(clusterId)}
			>
				<RefreshCw size={13} class={loading ? 'spin' : undefined} aria-hidden="true" />
				<span>{tr(loc, 'Обновить', 'Refresh')}</span>
			</button>
		</div>
	</header>

	{#if snapshot}
		<section
			class="health-sources"
			aria-label={tr(loc, 'Покрытие источников', 'Source coverage')}
		>
			<span class="health-sources-label muted">
				{tr(loc, 'Источники:', 'Sources:')}
			</span>
			<ul class="health-source-list">
				{#each HEALTH_RESOURCES as key (key)}
					{@const st = snapshot.sources[key]}
					<li class="health-source-item source-{st}">
						<span class="source-dot" aria-hidden="true"></span>
						<span class="source-name">{healthResourceLabel(key, loc)}</span>
						<span class="source-state">{healthSourceStatusLabel(st, loc)}</span>
					</li>
				{/each}
			</ul>
		</section>
	{/if}

	{#if errorMessage}
		<div class="health-notice health-notice-error" role="alert">
			<AlertTriangle size={14} aria-hidden="true" />
			<p>{errorMessage}</p>
			<button type="button" class="btn btn-sm" onclick={() => void fetchHealth(clusterId)}>
				{tr(loc, 'Повторить', 'Retry')}
			</button>
		</div>
	{:else if snapshot && degraded.length > 0}
		<div class="health-notice health-notice-warn" role="status">
			<AlertTriangle size={14} aria-hidden="true" />
			<p>
				{tr(
					loc,
					'Неполный снимок: часть источников недоступна, ограничена лимитом или запрещена. Отсутствие проблем для них не подтверждено.',
					'Partial snapshot: some sources are unavailable, limited, or forbidden. Health is not confirmed for those sources.'
				)}
			</p>
		</div>
	{/if}

	{#if loading && !snapshot}
		<div class="health-empty" role="status">
			<p class="muted">
				{tr(loc, 'Загрузка сводки состояния кластера…', 'Loading cluster health summary…')}
			</p>
		</div>
	{:else if snapshot && !errorMessage}
		<div class="health-toolbar">
			<div class="search-filter-box health-search">
				<span class="health-search-icon" aria-hidden="true"><Search size={13} /></span>
				<input
					bind:this={searchInputEl}
					type="search"
					placeholder={tr(loc, 'Ресурс, namespace, имя, причина…', 'Resource, namespace, name, reason…')}
					aria-label={tr(loc, 'Поиск по проблемам и перезапускам Pod', 'Search issues and Pod restarts')}
					bind:value={query}
					onkeydown={handleSearchKeydown}
				/>
				{#if query}
					<button
						type="button"
						class="btn-ghost health-search-clear"
						aria-label={t(loc, 'clearFilter')}
						onclick={() => {
							query = '';
							searchInputEl?.focus();
						}}
					>
						<X size={12} aria-hidden="true" />
					</button>
				{/if}
			</div>

			<div class="health-filters" role="group" aria-label={tr(loc, 'Критичность проблем', 'Issue severity')}>
				{#each [
					{ value: 'all', label: tr(loc, 'Все', 'All') },
					{ value: 'critical', label: healthSeverityLabel('critical', loc) },
					{ value: 'warning', label: healthSeverityLabel('warning', loc) }
				] as opt (opt.value)}
					<button
						type="button"
						class="health-filter-btn"
						class:active={severityFilter === opt.value}
						aria-pressed={severityFilter === opt.value}
						onclick={() => {
							severityFilter = opt.value as 'all' | HealthSeverity;
							focusedRowIndex = 0;
						}}
					>
						{opt.label}
					</button>
				{/each}
			</div>

			<select
				class="health-resource-select"
				aria-label={tr(loc, 'Тип ресурса с проблемой', 'Issue resource type')}
				value={resourceFilter}
				onchange={(e) => (resourceFilter = e.currentTarget.value as 'all' | HealthResource)}
			>
				<option value="all">{tr(loc, 'Все ресурсы', 'All resources')}</option>
				{#each HEALTH_RESOURCES as res (res)}
					<option value={res}>{healthResourceLabel(res, loc)}</option>
				{/each}
			</select>
			{#if filtersActive}
				<button type="button" class="btn btn-sm" onclick={clearFilters}>
					{tr(loc, 'Сбросить', 'Reset')}
				</button>
			{/if}
		</div>

		{#if previous}
			<HealthChanges {previous} current={snapshot} {clusterId} namespace={namespaceFilter} />
		{/if}

		{#if snapshot.issues.length === 0 && !filtersActive}
			{#if !anyReadable}
				<div class="health-empty health-empty-warn" role="status">
					<p class="health-empty-title">
						{tr(loc, 'Не удалось проверить состояние кластера', 'Unable to verify cluster health')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Ни один источник не вернул полный снимок.',
							'No source returned a complete snapshot.'
						)}
					</p>
				</div>
			{:else if degraded.length > 0}
				<div class="health-empty health-empty-warn" role="status">
					<p class="health-empty-title">
						{tr(loc, 'Проблем в доступных источниках не найдено', 'No issues in readable sources')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Поскольку часть источников неполна, общее состояние кластера не подтверждено.',
							'Because some sources are incomplete, overall cluster health is not confirmed.'
						)}
					</p>
				</div>
			{:else}
				<div class="health-empty health-empty-ok" role="status">
					<p class="health-empty-title health-ok-title">
						<CheckCircle2 size={15} aria-hidden="true" />
						<span>{tr(loc, 'Активных проблем не обнаружено', 'No active issues detected')}</span>
					</p>
					<p class="muted">
						{tr(
							loc,
							'Все 6 источников проверены: узлы, Pods, Deployments, StatefulSets, Jobs и PVCs.',
							'All 6 sources checked: nodes, Pods, Deployments, StatefulSets, Jobs, and PVCs.'
						)}
					</p>
				</div>
			{/if}
		{:else if matchingIssues.length === 0}
			<div class="health-empty" role="status">
				<p class="health-empty-title">
					{tr(loc, 'По этим фильтрам проблем не найдено', 'No matching issues')}
				</p>
			</div>
		{:else}
			{@render pager(matchingIssues.length, issueStart, tr(loc, 'Проблемы', 'Issues'), (offset) => {
				issueStart = offset;
				focusedRowIndex = 0;
			})}
			<div bind:this={tableWrapEl} class="health-table-wrap" aria-busy={loading}>
				<table class="res-table health-table">
					<thead>
						<tr>
							<th scope="col" class="col-sev">{tr(loc, 'Уровень', 'Severity')}</th>
							<th scope="col" class="col-res">{tr(loc, 'Ресурс', 'Resource')}</th>
							<th scope="col" class="col-ns">Namespace</th>
							<th scope="col" class="col-name">{tr(loc, 'Объект', 'Object')}</th>
							<th scope="col" class="col-reason">{tr(loc, 'Причина', 'Reason')}</th>
							<th scope="col" class="col-link">{tr(loc, 'Диагностика', 'Diagnostics')}</th>
						</tr>
					</thead>
					<tbody>
						{#each visibleIssues as issue, idx (issueKey(issue))}
							{@const safeReason = sanitizeDisplayReason(issue.reason)}
							{@const href = issueHref(clusterId, issue)}
							{@const restartCount =
								issue.resource === 'pods' && snapshot.sources.pods === 'ok'
									? restartMap.get(restartPodKey(issue)) ?? 0
									: 0}
							<tr class="health-tr">
								<td class="cell-sev">
									<span class="sev-text sev-{issue.severity}">
										<span class="sev-dot" aria-hidden="true"></span>
										{healthSeverityLabel(issue.severity, loc)}
									</span>
								</td>
								<td class="cell-res">{healthResourceLabel(issue.resource, loc)}</td>
								<td class="mono muted cell-ns">{issue.namespace || '—'}</td>
								<td class="cell-name">
									<a
										{href}
										class="mono health-obj-link"
										data-health-link={idx}
										tabindex={idx === Math.min(focusedRowIndex, visibleIssues.length - 1) ? 0 : -1}
										onfocus={() => (focusedRowIndex = idx)}
										onkeydown={(e) => handleRowKeydown(e, idx)}
									>
										{issue.name}
									</a>
									{#if restartCount > 0}
										<span class="health-restart-chip mono tabular-num">
											{restartCount} {tr(loc, 'перезап.', 'restarts')}
										</span>
									{/if}
								</td>
								<td class="cell-reason">
									<span class="mono health-reason-code">{safeReason}</span>
									<span class="health-reason-desc muted">{healthReasonDescription(safeReason, loc)}</span>
								</td>
								<td class="cell-link">
									<a
										{href}
										class="health-diag-link"
										aria-label={tr(
											loc,
											`Открыть ${healthResourceLabel(issue.resource, loc)} ${issue.namespace ? `${issue.namespace}/` : ''}${issue.name}`,
											`Open ${healthResourceLabel(issue.resource, loc)} ${issue.namespace ? `${issue.namespace}/` : ''}${issue.name}`
										)}
									>
										<span>{tr(loc, 'Открыть', 'Open')}</span>
										<ExternalLink size={12} aria-hidden="true" />
									</a>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}

		{#if namespaceFilter !== '_cluster' && sortedRestarts.length > 0}
			<section class="health-restarts" aria-label={tr(loc, 'Активные перезапуски Pod', 'Active pod restarts')}>
				<div class="health-section-head">
					<h2 class="health-section-title">
						{tr(loc, 'Активные Pods с перезапусками', 'Active pods with restarts')}
					</h2>
					<span class="muted tabular-num">{matchingRestarts.length}</span>
					{@render pager(matchingRestarts.length, restartStart, tr(loc, 'Перезапуски', 'Restarts'), (offset) => {
						restartStart = offset;
					})}
				</div>
				{#if matchingRestarts.length === 0}
					<p class="muted health-no-restarts" role="status">
						{tr(loc, 'Нет совпадений среди Pod с перезапусками', 'No matching pods with restarts')}
					</p>
				{:else}
					<div class="health-table-wrap">
						<table class="res-table health-table">
							<thead>
								<tr>
									<th scope="col">Namespace</th>
									<th scope="col">Pod</th>
									<th scope="col" class="col-num">{tr(loc, 'Перезапуски', 'Restarts')}</th>
								</tr>
							</thead>
							<tbody>
								{#each visibleRestarts as r (restartPodKey(r))}
									<tr>
										<td class="mono muted">{r.namespace}</td>
										<td>
											<a href={restartHref(clusterId, r)} class="mono health-obj-link">{r.name}</a>
										</td>
										<td class="mono tabular-num col-num">{r.count}</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
			</section>
		{/if}
	{/if}
</div>

<style>
	.health-view {
		display: flex;
		flex-direction: column;
		gap: 12px;
		padding: 14px 18px 24px;
		min-width: 0;
	}

	.health-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}

	.health-title-group {
		display: flex;
		align-items: baseline;
		gap: 10px;
		flex-wrap: wrap;
		min-width: 0;
	}

	.health-title {
		margin: 0;
		font-size: 16px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.health-namespace {
		max-width: min(230px, 100%);
	}

	.health-pager {
		display: flex;
		align-items: center;
		gap: 6px;
		margin-left: auto;
		font-size: 12px;
	}

	.health-asof {
		font-size: 11.5px;
	}

	.health-header-actions {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
	}

	.health-summary-counts {
		display: inline-flex;
		align-items: center;
		gap: 10px;
		font-size: 12px;
	}

	.health-count {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		font-weight: 500;
		white-space: nowrap;
	}

	.health-count-critical {
		color: var(--status-error);
	}

	.health-count-warning {
		color: var(--status-warn);
	}

	.health-count.zero {
		color: var(--text-dim);
		font-weight: 400;
	}

	.health-sources {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		padding: 6px 10px;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-sm);
		font-size: 11.5px;
	}

	.health-sources-label {
		font-weight: 500;
	}

	.health-source-list {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
		list-style: none;
		margin: 0;
		padding: 0;
	}

	.health-source-item {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		white-space: nowrap;
	}

	.source-dot {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: currentColor;
	}

	.source-ok {
		color: var(--status-running, #2e9f63);
	}

	.source-forbidden,
	.source-unavailable {
		color: var(--status-error);
	}

	.source-limit {
		color: var(--status-warn);
	}

	.source-name {
		color: var(--text-bright);
		font-weight: 500;
	}

	.source-state {
		color: var(--text-muted);
	}

	.health-notice {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		padding: 6px 10px;
		font-size: 12px;
		border-left: 2px solid var(--border);
		overflow-wrap: anywhere;
	}

	.health-notice p {
		margin: 0;
		flex: 1 1 auto;
	}

	.health-notice-warn {
		border-left-color: var(--status-warn);
		color: var(--status-warn);
	}

	.health-notice-error {
		border-left-color: var(--status-error);
		color: var(--status-error);
	}

	.health-empty {
		padding: 18px 0;
		border-top: 1px solid var(--border-subtle);
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 6px;
	}

	.health-empty p {
		margin: 0;
		font-size: 12.5px;
	}

	.health-empty-title {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.health-ok-title {
		color: var(--status-running, #2e9f63);
	}

	.health-toolbar {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		min-width: 0;
	}

	.health-search {
		flex: 1 1 220px;
		max-width: 340px;
		min-width: 0;
		gap: 6px;
	}

	.health-search-icon {
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.health-search-clear {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		min-height: 0;
		padding: 0;
		cursor: pointer;
	}

	.health-filters {
		display: flex;
		align-items: center;
		gap: 4px;
		flex-wrap: wrap;
	}

	.health-filter-btn,
	.health-resource-select {
		height: 28px;
		padding: 0 9px;
		background: transparent;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		font-size: 12px;
	}

	.health-filter-btn {
		cursor: pointer;
	}

	.health-filter-btn:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.health-filter-btn.active {
		border-color: var(--accent);
		color: var(--text-bright);
		font-weight: 500;
	}

	.health-resource-select {
		color: var(--text-bright);
		background: var(--bg-surface, transparent);
	}

	.health-filter-btn:focus-visible,
	.health-resource-select:focus-visible,
	.health-obj-link:focus-visible,
	.health-diag-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
		border-radius: var(--radius-xs);
	}

	.health-table-wrap {
		width: 100%;
		overflow-x: auto;
	}

	.health-table {
		width: 100%;
		border-collapse: collapse;
	}

	.health-table th {
		position: static;
		background: transparent;
		color: var(--text-muted);
		border-top: 1px solid var(--border);
		border-bottom: 1px solid var(--border);
		padding: 6px 8px;
		text-align: left;
		white-space: nowrap;
		font-weight: 500;
		cursor: default;
	}

	.health-table td {
		padding: 6px 8px;
		border-bottom: 1px solid var(--border-subtle);
		vertical-align: middle;
	}

	.health-tr:hover td {
		background: var(--bg-hover);
	}

	.sev-text {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		font-size: 12px;
		font-weight: 500;
		white-space: nowrap;
	}

	.sev-dot {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: currentColor;
	}

	.sev-critical {
		color: var(--status-error);
	}

	.sev-warning {
		color: var(--status-warn);
	}

	.health-tr td {
		height: auto;
	}

	.health-tr .cell-ns,
	.health-tr .cell-name,
	.health-tr .cell-reason {
		white-space: normal;
		overflow-wrap: anywhere;
	}

	.cell-name {
		min-width: 144px;
	}

	.health-obj-link {
		color: var(--text-bright);
		font-weight: 500;
		text-decoration: none;
	}

	.health-obj-link:hover {
		text-decoration: underline;
		color: var(--accent);
	}

	.health-restart-chip {
		display: inline-block;
		margin-left: 6px;
		padding: 1px 5px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		font-size: 10.5px;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.cell-reason {
		min-width: 210px;
	}

	.health-reason-code {
		color: var(--text-bright);
		margin-right: 6px;
	}

	.health-reason-desc {
		font-size: 11.5px;
	}

	.col-link,
	.cell-link {
		white-space: nowrap;
	}

	.col-num {
		text-align: right;
	}

	.health-diag-link {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		color: var(--accent);
		font-size: 12px;
		text-decoration: none;
		white-space: nowrap;
	}

	.health-diag-link:hover {
		text-decoration: underline;
	}

	.health-restarts {
		margin-top: 8px;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.health-section-head {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 8px;
	}

	.health-no-restarts {
		margin: 0;
		font-size: 12px;
	}

	.health-section-title {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	:global(.spin) {
		animation: health-spin 0.9s linear infinite;
	}

	@keyframes health-spin {
		to {
			transform: rotate(360deg);
		}
	}

	@media (prefers-reduced-motion: reduce) {
		:global(.spin) {
			animation: none;
		}
	}
</style>
