<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { get } from 'svelte/store';
	import { AlertTriangle, RefreshCw, Search } from '@lucide/svelte';
	import {
		capacityErrorMessage,
		getCapacity,
		type CapacitySnapshot
	} from '$lib/api/capacity';
	import {
		computeCapacitySummary,
		filterAndSortNamespaces,
		filterAndSortNodes,
		formatCapacityValue,
		formatPercentUnclamped,
		formatSignedCapacity,
		rowHeadroom,
		rowRequestPercent,
		rowUsagePercent,
		type CapacityMetric,
		type CapacityNamespaceSortKey,
		type CapacityNodeFilter,
		type CapacityNodeSortKey,
		type SortDir
	} from '$lib/resources/capacityModel';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '$lib/stores/clusters';
	import { localeStore, tr, type AppLocale } from '$lib/i18n';

	interface Props {
		clusterId: string;
	}

	let { clusterId }: Props = $props();
	let loc = $derived($localeStore);

	let snapshot = $state<CapacitySnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? capacityErrorMessage(rawError, loc) : '');

	let tab = $state<'nodes' | 'namespaces'>('nodes');
	let metric = $state<CapacityMetric>('cpu');
	let nodeQuery = $state('');
	let nsQuery = $state('');
	let nodeFilter = $state<CapacityNodeFilter>('all');
	let nodeSortKey = $state<CapacityNodeSortKey>('headroom');
	let nodeSortDir = $state<SortDir>('asc');
	let nsSortKey = $state<CapacityNamespaceSortKey>('requests');
	let nsSortDir = $state<SortDir>('desc');

	let nodesTabEl = $state<HTMLButtonElement | undefined>(undefined);
	let nsTabEl = $state<HTMLButtonElement | undefined>(undefined);

	let controller: AbortController | null = null;
	let requestGen = 0;

	let summary = $derived(snapshot ? computeCapacitySummary(snapshot, metric) : null);
	let visibleNodes = $derived(
		snapshot
			? filterAndSortNodes(snapshot.nodes, metric, nodeQuery, nodeFilter, nodeSortKey, nodeSortDir)
			: []
	);
	let visibleNamespaces = $derived(
		snapshot
			? filterAndSortNamespaces(snapshot.namespaces, metric, nsQuery, nsSortKey, nsSortDir)
			: []
	);
	let excludedNote = $derived.by(() => {
		if (!summary) return '';
		const parts: string[] = [];
		if (summary.notReadyNodes > 0) parts.push(`NotReady: ${summary.notReadyNodes}`);
		if (summary.cordonedNodes > 0) parts.push(`cordoned: ${summary.cordonedNodes}`);
		return parts.join(' · ');
	});

	function abortFetch() {
		requestGen++;
		controller?.abort();
		controller = null;
		loading = false;
	}

	async function load(cId: string, clearExisting: boolean) {
		if (!cId) return;
		abortFetch();
		if (clearExisting) {
			snapshot = null;
		}
		rawError = null;
		const myGen = requestGen;
		const ac = new AbortController();
		controller = ac;
		loading = true;
		try {
			const next = await getCapacity(cId, ac.signal);
			if (ac.signal.aborted || myGen !== requestGen) return;
			snapshot = next;
		} catch (e) {
			if (ac.signal.aborted || myGen !== requestGen) return;
			rawError = e;
			if (clearExisting) snapshot = null;
		} finally {
			if (controller === ac && myGen === requestGen) {
				controller = null;
				loading = false;
			}
		}
	}

	function toggleNodeSort(key: CapacityNodeSortKey) {
		if (nodeSortKey === key) {
			nodeSortDir = nodeSortDir === 'asc' ? 'desc' : 'asc';
		} else {
			nodeSortKey = key;
			nodeSortDir = key === 'name' || key === 'headroom' ? 'asc' : 'desc';
		}
	}

	function toggleNsSort(key: CapacityNamespaceSortKey) {
		if (nsSortKey === key) {
			nsSortDir = nsSortDir === 'asc' ? 'desc' : 'asc';
		} else {
			nsSortKey = key;
			nsSortDir = key === 'name' ? 'asc' : 'desc';
		}
	}

	function ariaSortValue(active: boolean, dir: SortDir): 'ascending' | 'descending' | 'none' {
		if (!active) return 'none';
		return dir === 'asc' ? 'ascending' : 'descending';
	}

	function sortIndicator(active: boolean, dir: SortDir): string {
		if (!active) return '';
		return dir === 'asc' ? ' ▲' : ' ▼';
	}

	async function onTabKeyDown(event: KeyboardEvent) {
		let next: 'nodes' | 'namespaces' | null = null;
		if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
			next = tab === 'nodes' ? 'namespaces' : 'nodes';
		} else if (event.key === 'Home') {
			next = 'nodes';
		} else if (event.key === 'End') {
			next = 'namespaces';
		}
		if (!next) return;
		event.preventDefault();
		tab = next;
		await tick();
		(next === 'nodes' ? nodesTabEl : nsTabEl)?.focus();
	}

	function formatAsOf(ms: number, locale: AppLocale): string {
		const d = new Date(ms);
		return Number.isNaN(d.getTime())
			? '—'
			: d.toLocaleTimeString(locale === 'en' ? 'en-US' : 'ru-RU');
	}

	function metricsNotice(status: CapacitySnapshot['metrics'], locale: AppLocale): string {
		switch (status) {
			case 'available':
				return '';
			case 'partial':
				if (summary && summary.totalNodes > 0) {
					if (summary.totalUsageReporting < summary.totalNodes) {
						return tr(
							locale,
							`Метрики есть у ${summary.totalUsageReporting} из ${summary.totalNodes} узлов`,
							`Metrics on ${summary.totalUsageReporting} of ${summary.totalNodes} nodes`
						);
					}
					if (summary.otherMetricUsageReporting < summary.totalNodes) {
						const missingCount = summary.totalNodes - summary.otherMetricUsageReporting;
						const otherLabelRu = metric === 'cpu' ? 'памяти' : 'CPU';
						const otherLabelEn = metric === 'cpu' ? 'memory' : 'CPU';
						return tr(
							locale,
							`Нет метрик ${otherLabelRu} у ${missingCount} из ${summary.totalNodes} узлов`,
							`Missing ${otherLabelEn} metrics on ${missingCount} of ${summary.totalNodes} nodes`
						);
					}
				}
				return tr(locale, 'Метрики узлов частичные', 'Node metrics partial');
			case 'forbidden':
				return tr(locale, 'Нет прав на метрики узлов', 'Node metrics forbidden');
			case 'unavailable':
				return tr(locale, 'Метрики узлов недоступны', 'Node metrics unavailable');
		}
	}

	$effect(() => {
		const cId = clusterId;
		if (!cId) {
			abortFetch();
			snapshot = null;
			rawError = null;
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
			activeResourceCount.set(null);
			return;
		}
		const switchedCluster = get(activeClusterId) !== cId;
		if (switchedCluster) {
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
		}
		activeClusterId.set(cId);
		isCurrentResourceClusterScoped.set(true);
		activeResourceCount.set(null);
		untrack(() => {
			if (switchedCluster) {
				nodeQuery = '';
				nsQuery = '';
				nodeFilter = 'all';
			}
			void load(cId, true);
		});
		return () => {
			abortFetch();
		};
	});

	onDestroy(() => {
		abortFetch();
	});
</script>

<section class="cap-page" aria-label={tr(loc, 'Планирование ёмкости', 'Capacity planning')}>
	<header class="cap-head">
		<div class="cap-head-info">
			<h1 class="cap-title">{tr(loc, 'Планирование ёмкости', 'Capacity planning')}</h1>
			<span class="cap-sep" aria-hidden="true">·</span>
			<span class="cap-scope">{tr(loc, 'весь кластер', 'cluster-wide')}</span>
			{#if snapshot}
				<span class="cap-sep" aria-hidden="true">·</span>
				<span class="cap-time tabular-num">{formatAsOf(snapshot.asOf, loc)}</span>
				{#if snapshot.metrics !== 'available'}
					<span class="cap-sep" aria-hidden="true">·</span>
					<span class="cap-warn-inline">{metricsNotice(snapshot.metrics, loc)}</span>
				{/if}
			{/if}
		</div>
		<button
			type="button"
			class="hdr-btn hdr-btn-quiet"
			disabled={loading}
			onclick={() => void load(clusterId, false)}
		>
			<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
			<span>{tr(loc, 'Обновить', 'Refresh')}</span>
		</button>
	</header>

	{#if errorMessage}
		<div class="alert alert-danger cap-alert" role="alert">
			<AlertTriangle size={14} aria-hidden="true" />
			<span>{errorMessage}</span>
		</div>
	{/if}

	{#if loading && !snapshot}
		<div class="cap-state" role="status">
			{tr(loc, 'Загрузка снимка ёмкости…', 'Loading capacity snapshot…')}
		</div>
	{:else if snapshot && summary}
		<section class="cap-summary-sec" aria-label={tr(loc, 'Узлы, доступные для размещения', 'Eligible nodes')}>
			<h2 class="cap-summary-title">
				{tr(loc, 'Узлы, доступные для размещения', 'Schedulable nodes (Ready, uncordoned)')}
			</h2>
			<div class="cap-strip tabular-num">
				<div class="cap-stat">
					<span class="cap-stat-label">{tr(loc, 'Узлы', 'Nodes')}</span>
					<span class="cap-stat-val">{summary.eligibleNodes} / {summary.totalNodes}</span>
					{#if excludedNote}
						<span class="cap-stat-sub">{excludedNote}</span>
					{/if}
				</div>

				<div class="cap-stat">
					<span class="cap-stat-label">Pods</span>
					<span class="cap-stat-val">{summary.eligiblePods}</span>
					{#if summary.assignedPods !== summary.eligiblePods}
						<span class="cap-stat-sub">
							{tr(loc, `всего назначено ${summary.assignedPods}`, `${summary.assignedPods} assigned total`)}
						</span>
					{/if}
				</div>

				<div class="cap-stat">
					<span class="cap-stat-label">Requests</span>
					<span class="cap-stat-val">
						{formatCapacityValue(summary.eligibleRequests, metric)}
						{#if summary.eligibleRequestPercent !== undefined}
							<span class="cap-pct" class:cap-deficit={summary.eligibleRequestPercent > 100}>
								({formatPercentUnclamped(summary.eligibleRequestPercent)})
							</span>
						{/if}
					</span>
					{#if summary.eligibleMissingRequests > 0}
						<span class="cap-stat-sub cap-warn-text">
							{tr(loc, 'без req', 'missing req')}: {summary.eligibleMissingRequests}
						</span>
					{/if}
				</div>

				<div class="cap-stat">
					<span class="cap-stat-label">{tr(loc, 'Запас', 'Headroom')}</span>
					<span class="cap-stat-val" class:cap-deficit={summary.eligibleHeadroom !== undefined && summary.eligibleHeadroom < 0}>
						{formatSignedCapacity(summary.eligibleHeadroom, metric)}
					</span>
					<span class="cap-stat-sub">
						{#if summary.eligibleAllocatable !== undefined}
							alloc: {formatCapacityValue(summary.eligibleAllocatable, metric)}
						{:else if summary.eligibleAllocatableMissing > 0}
							{tr(loc, `нет alloc: ${summary.eligibleAllocatableMissing}`, `no alloc: ${summary.eligibleAllocatableMissing}`)}
						{:else}
							—
						{/if}
					</span>
				</div>

				<div class="cap-stat">
					<span class="cap-stat-label">Limits</span>
					<span class="cap-stat-val">
						{formatCapacityValue(summary.eligibleLimits, metric)}
						{#if summary.eligibleMissingLimits > 0}
							<span class="cap-partial">{tr(loc, 'част.', 'part.')}</span>
						{/if}
					</span>
					{#if summary.eligibleMissingLimits > 0}
						<span class="cap-stat-sub cap-warn-text">
							{tr(loc, 'без lim', 'missing lim')}: {summary.eligibleMissingLimits}
						</span>
					{/if}
				</div>

				<div class="cap-stat">
					<span class="cap-stat-label">{tr(loc, 'Потребление', 'Usage')}</span>
					<span class="cap-stat-val">
						{formatCapacityValue(summary.eligibleUsage, metric)}
						{#if summary.eligibleUsagePercent !== undefined}
							<span class="cap-pct" class:cap-deficit={summary.eligibleUsagePercent > 100}>
								({formatPercentUnclamped(summary.eligibleUsagePercent)})
							</span>
						{/if}
					</span>
					{#if summary.eligibleUsage === undefined && summary.eligibleNodes > 0}
						<span class="cap-stat-sub">
							{summary.eligibleUsageReporting}/{summary.eligibleNodes} {tr(loc, 'узл.', 'nodes')}
						</span>
					{/if}
				</div>
			</div>

			<div class="cap-meta-row tabular-num">
				<span role="status">
					<strong>{tr(loc, 'Неназначенные Pods', 'Unassigned Pods')}: {summary.unassignedPods}</strong>
					{#if summary.unassignedPods > 0 || summary.unassignedRequests > 0 || summary.unassignedLimits > 0}
						{' · '}Requests: {formatCapacityValue(summary.unassignedRequests, metric)}
						{' · '}Limits: {formatCapacityValue(summary.unassignedLimits, metric)}{summary.unassignedMissingLimits > 0 ? ` (${tr(loc, 'част.', 'part.')})` : ''}
						{#if summary.unassignedMissingRequests > 0 || summary.unassignedMissingLimits > 0}
							{' · '}<span class="cap-warn-text">{tr(loc, 'без req/lim', 'missing req/lim')}: {summary.unassignedMissingRequests}/{summary.unassignedMissingLimits}</span>
						{/if}
					{/if}
				</span>
				<span class="cap-caveat">
					{tr(
						loc,
						'Запас равен allocatable за вычетом requests на узлах Ready без cordon. Ограничения размещения не учтены.',
						'Headroom is allocatable minus requests on Ready, uncordoned nodes. Placement constraints are not factored in.'
					)}
				</span>
			</div>
		</section>

		<div class="cap-controls">
			<div class="cap-tabs" role="tablist" aria-label={tr(loc, 'Разбивка', 'Breakdown')}>
				<button
					bind:this={nodesTabEl}
					id="cap-tab-nodes"
					type="button"
					role="tab"
					class="cap-tab"
					class:active={tab === 'nodes'}
					aria-selected={tab === 'nodes'}
					aria-controls="cap-panel"
					tabindex={tab === 'nodes' ? 0 : -1}
					onclick={() => (tab = 'nodes')}
					onkeydown={onTabKeyDown}
				>
					{tr(loc, 'Узлы', 'Nodes')} ({snapshot.nodes.length})
				</button>
				<button
					bind:this={nsTabEl}
					id="cap-tab-namespaces"
					type="button"
					role="tab"
					class="cap-tab"
					class:active={tab === 'namespaces'}
					aria-selected={tab === 'namespaces'}
					aria-controls="cap-panel"
					tabindex={tab === 'namespaces' ? 0 : -1}
					onclick={() => (tab = 'namespaces')}
					onkeydown={onTabKeyDown}
				>
					Namespace ({snapshot.namespaces.length})
				</button>
			</div>

			<div class="cap-right-controls">
				<div class="cap-metric-toggle" role="group" aria-label={tr(loc, 'Метрика', 'Metric')}>
					<button
						type="button"
						class="cap-seg"
						class:active={metric === 'cpu'}
						aria-pressed={metric === 'cpu'}
						onclick={() => (metric = 'cpu')}
					>
						CPU
					</button>
					<button
						type="button"
						class="cap-seg"
						class:active={metric === 'memory'}
						aria-pressed={metric === 'memory'}
						onclick={() => (metric = 'memory')}
					>
						{tr(loc, 'Память', 'Memory')}
					</button>
				</div>

				{#if tab === 'nodes'}
					<select
						class="input cap-select"
						aria-label={tr(loc, 'Фильтр узлов', 'Filter nodes')}
						bind:value={nodeFilter}
					>
						<option value="all">{tr(loc, 'Все узлы', 'All nodes')}</option>
						<option value="eligible">{tr(loc, 'Доступные', 'Eligible')}</option>
						<option value="attention">{tr(loc, 'Внимание', 'Attention')}</option>
					</select>
					<label class="cap-search">
						<Search size={13} aria-hidden="true" />
						<input
							type="search"
							name="search"
							class="input cap-search-input"
							placeholder={tr(loc, 'Фильтр по узлу…', 'Filter node…')}
							bind:value={nodeQuery}
						/>
					</label>
				{:else}
					<label class="cap-search">
						<Search size={13} aria-hidden="true" />
						<input
							type="search"
							name="search"
							class="input cap-search-input"
							placeholder={tr(loc, 'Фильтр по namespace…', 'Filter namespace…')}
							bind:value={nsQuery}
						/>
					</label>
				{/if}
			</div>
		</div>

		<div
			id="cap-panel"
			role="tabpanel"
			aria-labelledby={tab === 'nodes' ? 'cap-tab-nodes' : 'cap-tab-namespaces'}
			class="cap-table-wrap"
		>
			{#if tab === 'nodes'}
				<table class="res-table cap-table tabular-num">
					<thead>
						<tr>
							<th aria-sort={ariaSortValue(nodeSortKey === 'name', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('name')}>{tr(loc, 'Узел', 'Node')}{sortIndicator(nodeSortKey === 'name', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'pods', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('pods')}>Pods{sortIndicator(nodeSortKey === 'pods', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'allocatable', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('allocatable')}>Allocatable{sortIndicator(nodeSortKey === 'allocatable', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'requests', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('requests')}>Requests{sortIndicator(nodeSortKey === 'requests', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'headroom', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('headroom')}>{tr(loc, 'Запас', 'Headroom')}{sortIndicator(nodeSortKey === 'headroom', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'requestPct', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('requestPct')}>Req %{sortIndicator(nodeSortKey === 'requestPct', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'limits', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('limits')}>Limits{sortIndicator(nodeSortKey === 'limits', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'usage', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('usage')}>{tr(loc, 'Потребление', 'Usage')}{sortIndicator(nodeSortKey === 'usage', nodeSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nodeSortKey === 'usagePct', nodeSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNodeSort('usagePct')}>Usage %{sortIndicator(nodeSortKey === 'usagePct', nodeSortDir)}</button></th>
							<th>{tr(loc, 'Без req/lim', 'Missing req/lim')}</th>
						</tr>
					</thead>
					<tbody>
						{#if visibleNodes.length === 0}
							<tr><td colspan="10" class="cap-empty">{tr(loc, 'Нет узлов, подходящих под фильтр.', 'No nodes match the current filter.')}</td></tr>
						{:else}
							{#each visibleNodes as node (node.name)}
								{@const b = node[metric]}
								{@const headroom = rowHeadroom(node, metric)}
								{@const reqPct = rowRequestPercent(node, metric)}
								{@const usagePct = rowUsagePercent(node, metric)}
								<tr>
									<td>
										<div class="cap-name-inner">
											<a class="cap-link mono" href={`/c/${encodeURIComponent(clusterId)}/resources/nodes/_cluster/${encodeURIComponent(node.name)}`}>
												{node.name}
											</a>
											{#if !node.ready}
												<span class="cap-tag cap-tag-err">NotReady</span>
											{/if}
											{#if node.unschedulable}
												<span class="cap-tag cap-tag-warn">Cordoned</span>
											{/if}
										</div>
									</td>
									<td>{node.pods}</td>
									<td>{formatCapacityValue(b.allocatable, metric)}</td>
									<td>{formatCapacityValue(b.requests, metric)}</td>
									<td class:cap-deficit={headroom !== undefined && headroom < 0}>
										{formatSignedCapacity(headroom, metric)}
									</td>
									<td class:cap-deficit={reqPct !== undefined && reqPct > 100}>
										{formatPercentUnclamped(reqPct)}
									</td>
									<td>
										{formatCapacityValue(b.limits, metric)}{#if b.missingLimits > 0}{' '}<span class="cap-partial">{tr(loc, 'част.', 'part.')}</span>{/if}
									</td>
									<td>{formatCapacityValue(b.usage, metric)}</td>
									<td class:cap-deficit={usagePct !== undefined && usagePct > 100}>
										{formatPercentUnclamped(usagePct)}
									</td>
									<td class:cap-warn-text={b.missingRequests > 0 || b.missingLimits > 0}>
										{b.missingRequests > 0 || b.missingLimits > 0 ? `${b.missingRequests}/${b.missingLimits}` : '—'}
									</td>
								</tr>
							{/each}
						{/if}
					</tbody>
				</table>
			{:else}
				<table class="res-table cap-table tabular-num">
					<thead>
						<tr>
							<th aria-sort={ariaSortValue(nsSortKey === 'name', nsSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNsSort('name')}>Namespace{sortIndicator(nsSortKey === 'name', nsSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nsSortKey === 'pods', nsSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNsSort('pods')}>Pods{sortIndicator(nsSortKey === 'pods', nsSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nsSortKey === 'requests', nsSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNsSort('requests')}>Requests{sortIndicator(nsSortKey === 'requests', nsSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nsSortKey === 'limits', nsSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNsSort('limits')}>Limits{sortIndicator(nsSortKey === 'limits', nsSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nsSortKey === 'missingRequests', nsSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNsSort('missingRequests')}>{tr(loc, 'Без req', 'Missing req')}{sortIndicator(nsSortKey === 'missingRequests', nsSortDir)}</button></th>
							<th aria-sort={ariaSortValue(nsSortKey === 'missingLimits', nsSortDir)}><button type="button" class="cap-sort" onclick={() => toggleNsSort('missingLimits')}>{tr(loc, 'Без lim', 'Missing lim')}{sortIndicator(nsSortKey === 'missingLimits', nsSortDir)}</button></th>
						</tr>
					</thead>
					<tbody>
						{#if visibleNamespaces.length === 0}
							<tr><td colspan="6" class="cap-empty">{tr(loc, 'Нет namespace, подходящих под фильтр.', 'No namespaces match the current filter.')}</td></tr>
						{:else}
							{#each visibleNamespaces as ns (ns.name)}
								{@const b = ns[metric]}
								<tr>
									<td>
										<a class="cap-link mono" href={`/c/${encodeURIComponent(clusterId)}/resources/pods?ns=${encodeURIComponent(ns.name)}`}>
											{ns.name}
										</a>
									</td>
									<td>{ns.pods}</td>
									<td>{formatCapacityValue(b.requests, metric)}</td>
									<td>
										{formatCapacityValue(b.limits, metric)}{#if b.missingLimits > 0}{' '}<span class="cap-partial">{tr(loc, 'част.', 'part.')}</span>{/if}
									</td>
									<td class:cap-warn-text={b.missingRequests > 0}>{b.missingRequests}</td>
									<td class:cap-warn-text={b.missingLimits > 0}>{b.missingLimits}</td>
								</tr>
							{/each}
						{/if}
					</tbody>
				</table>
			{/if}
		</div>
	{/if}
</section>

<style>
	.cap-page {
		container-type: inline-size;
		container-name: cap-page;
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 12px 16px;
		min-height: 0;
		flex: 1;
		overflow-y: auto;
		overflow-x: hidden;
		background: var(--bg-main);
		color: var(--text);
	}

	.cap-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 8px;
		flex-shrink: 0;
	}

	.cap-head-info {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 6px;
		min-width: 0;
	}

	.cap-title {
		margin: 0;
		font-size: 16px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.cap-scope,
	.cap-time {
		font-size: 12px;
		color: var(--text-muted);
	}

	.cap-sep {
		color: var(--text-dim);
		font-size: 12px;
	}

	.cap-warn-inline,
	.cap-warn-text {
		color: var(--status-warn);
	}

	.cap-deficit {
		color: var(--status-error);
		font-weight: 600;
	}

	.cap-alert {
		display: flex;
		align-items: center;
		gap: 8px;
		margin: 0;
		flex-shrink: 0;
	}

	.cap-state {
		padding: 14px 0;
		border-top: 1px solid var(--border-subtle);
		color: var(--text-muted);
		font-size: 12.5px;
	}

	.cap-summary-sec {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 8px 0 10px;
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border-subtle);
		flex-shrink: 0;
	}

	.cap-summary-title {
		margin: 0;
		font-size: 11.5px;
		font-weight: 500;
		color: var(--text-muted);
	}

	.cap-strip {
		display: grid;
		grid-template-columns: repeat(6, minmax(0, 1fr));
		gap: 8px 14px;
	}

	.cap-stat {
		display: flex;
		flex-direction: column;
		gap: 1px;
		min-width: 0;
	}

	.cap-stat-label {
		font-size: 11px;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.cap-stat-val {
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.cap-stat-sub {
		font-size: 11px;
		color: var(--text-dim);
		overflow-wrap: anywhere;
	}

	.cap-pct {
		font-size: 11.5px;
		font-weight: 500;
		color: var(--text-muted);
	}

	.cap-partial {
		font-size: 10.5px;
		font-weight: 500;
		color: var(--status-warn);
	}

	.cap-meta-row {
		display: flex;
		flex-direction: column;
		gap: 2px;
		padding-top: 6px;
		border-top: 1px solid var(--border-subtle);
		font-size: 11.5px;
		color: var(--text);
		line-height: 1.35;
	}

	.cap-caveat {
		color: var(--text-dim);
	}

	.cap-controls {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 8px;
		flex-shrink: 0;
	}

	.cap-tabs {
		display: inline-flex;
		border-bottom: 1px solid var(--border);
		gap: 2px;
	}

	.cap-tab {
		height: 28px;
		padding: 0 10px;
		border: 0;
		border-bottom: 2px solid transparent;
		background: transparent;
		color: var(--text-muted);
		font-size: 12.5px;
		cursor: pointer;
		white-space: nowrap;
	}

	.cap-tab.active {
		border-bottom-color: var(--accent);
		color: var(--text-bright);
		font-weight: 500;
	}

	.cap-tab:focus-visible,
	.cap-seg:focus-visible,
	.cap-sort:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -1px;
	}

	.cap-right-controls {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 6px;
	}

	.cap-metric-toggle {
		display: inline-flex;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.cap-seg {
		height: 26px;
		padding: 0 9px;
		border: 0;
		background: transparent;
		color: var(--text-muted);
		font-size: 12px;
		cursor: pointer;
	}

	.cap-seg.active {
		background: var(--bg-selected);
		color: var(--text-bright);
		font-weight: 500;
	}

	.cap-select {
		height: 28px;
		font-size: 12px;
		width: auto;
	}

	.cap-search {
		position: relative;
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
	}

	.cap-search :global(svg) {
		position: absolute;
		left: 7px;
		pointer-events: none;
	}

	.cap-search-input {
		height: 28px;
		padding-left: 24px;
		width: 170px;
		font-size: 12px;
	}

	.cap-table-wrap {
		flex: 1 0 auto;
		min-height: 160px;
		overflow-x: auto;
		border-top: 1px solid var(--border-subtle);
	}

	.cap-table th,
	.cap-table td {
		padding: 5px 10px 5px 6px;
		white-space: nowrap;
		font-size: 12px;
	}

	.cap-table th {
		position: static;
		background: transparent;
		border-bottom: 1px solid var(--border);
	}

	.cap-sort {
		border: 0;
		padding: 0;
		background: transparent;
		color: inherit;
		font: inherit;
		cursor: pointer;
		white-space: nowrap;
	}

	.cap-sort:hover {
		color: var(--text-bright);
	}

	.cap-name-inner {
		display: flex;
		align-items: center;
		gap: 6px;
	}

	.cap-link {
		color: var(--link);
		text-decoration: none;
	}

	.cap-link:hover {
		text-decoration: underline;
	}

	.cap-tag {
		font-size: 10.5px;
		padding: 0 5px;
		border-radius: var(--radius-xs);
		font-weight: 500;
	}

	.cap-tag-err {
		background: var(--badge-danger-bg);
		color: var(--status-error);
	}

	.cap-tag-warn {
		background: var(--badge-warning-bg);
		color: var(--status-warn);
	}

	.cap-empty {
		text-align: center;
		color: var(--text-muted);
		padding: 16px;
	}

	@container cap-page (max-width: 760px) {
		.cap-strip {
			grid-template-columns: repeat(3, minmax(0, 1fr));
		}
	}

	@container cap-page (max-width: 460px) {
		.cap-page {
			padding: 10px 12px;
		}
		.cap-strip {
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}
		.cap-search-input {
			width: 140px;
		}
	}
</style>
