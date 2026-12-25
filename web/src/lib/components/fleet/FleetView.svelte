<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, RefreshCw, RotateCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '../../api/client';
	import {
		fleetErrorMessage,
		getFleet,
		type FleetKind,
		type FleetSnapshot,
		type FleetSource
	} from '../../api/fleet';
	import type { ClusterSummary } from '../../api/types';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		clustersStore,
		isCurrentResourceClusterScoped,
		loadClustersWithError,
		namespacesForbiddenStore
	} from '../../stores/clusters';
	import {
		clusterDisambiguatorMap,
		clusterDisplayLabel,
		FLEET_CONCURRENCY,
		FLEET_KINDS,
		fleetItemStatusTone,
		fleetKindLabel,
		fleetKindSingular,
		fleetSourceLabel,
		fleetSourceTone,
		formatFleetTime,
		MAX_FLEET_MATCHES,
		runWithConcurrency,
		searchFleetItems,
		summarizeClusterFleet,
		type ClusterFleetSummary
	} from '../../resources/fleetModel';
	import ErrorState from '../common/ErrorState.svelte';
	import FleetCompare from './FleetCompare.svelte';
	import { localeStore, t, tr } from '../../i18n';

	type FleetTab = 'overview' | 'compare';
	type ClusterLoadState = { phase: 'queued' | 'loading' | 'idle'; error: string | null };

	let loc = $derived($localeStore);

	let clusters = $state<ClusterSummary[]>([]);
	let clustersLoading = $state(true);
	let clustersError = $state('');
	let inventories = $state<Record<string, FleetSnapshot>>({});
	let clusterStates = $state<Record<string, ClusterLoadState>>({});

	let activeTab = $state<FleetTab>('overview');
	let searchQuery = $state('');
	let kindFilter = $state<'all' | FleetKind>('all');
	let searchInputEl = $state<HTMLInputElement | null>(null);
	let overviewTabEl = $state<HTMLButtonElement | null>(null);
	let compareTabEl = $state<HTMLButtonElement | null>(null);

	let unmounted = false;
	let refreshGen = 0;
	let globalController: AbortController | null = null;
	const clusterControllers = new Map<string, AbortController>();
	const clusterGens = new Map<string, number>();

	let disambiguators = $derived(clusterDisambiguatorMap(clusters));
	let summaries = $derived.by(() => {
		const map: Record<string, ClusterFleetSummary> = {};
		for (const cluster of clusters) {
			const snap = inventories[cluster.id];
			if (snap) map[cluster.id] = summarizeClusterFleet(snap);
		}
		return map;
	});

	let loadedCount = $derived(clusters.filter((c) => Boolean(inventories[c.id])).length);
	let inFlightCount = $derived(clusters.filter((c) => clusterStates[c.id]?.phase === 'loading').length);
	let loadingClusterCount = $derived(
		clusters.filter((c) => clusterStates[c.id]?.phase === 'loading' || clusterStates[c.id]?.phase === 'queued').length
	);
	let failedClusterCount = $derived(
		clusters.filter((c) => clusterStates[c.id]?.phase === 'idle' && Boolean(clusterStates[c.id]?.error)).length
	);
	let degradedClusterCount = $derived(
		clusters.filter((c) => {
			const s = summaries[c.id];
			return Boolean(s && s.degradedKinds.length > 0);
		}).length
	);
	let retrySlotBlocked = $derived(inFlightCount >= FLEET_CONCURRENCY);
	let isAnyLoading = $derived(clustersLoading || loadingClusterCount > 0);

	let searchResult = $derived(
		searchFleetItems(clusters, inventories, searchQuery, kindFilter, MAX_FLEET_MATCHES)
	);
	let hasActiveSearch = $derived(searchQuery.trim().length > 0 || kindFilter !== 'all');
	let hasIncompleteSearchScope = $derived(
		failedClusterCount > 0 || degradedClusterCount > 0 || loadingClusterCount > 0
	);

	function abortAll() {
		globalController?.abort();
		globalController = null;
		for (const ctrl of clusterControllers.values()) {
			ctrl.abort();
		}
		clusterControllers.clear();
	}

	async function fetchSingleCluster(clusterId: string, parentSignal?: AbortSignal): Promise<void> {
		const prevCtrl = clusterControllers.get(clusterId);
		prevCtrl?.abort();

		const nextGen = (clusterGens.get(clusterId) ?? 0) + 1;
		clusterGens.set(clusterId, nextGen);

		const ctrl = new AbortController();
		clusterControllers.set(clusterId, ctrl);

		const onParentAbort = () => ctrl.abort();
		if (parentSignal) {
			if (parentSignal.aborted) {
				ctrl.abort();
				return;
			}
			parentSignal.addEventListener('abort', onParentAbort, { once: true });
		}

		clusterStates = {
			...clusterStates,
			[clusterId]: { phase: 'loading', error: null }
		};

		try {
			const snapshot = await getFleet(clusterId, ctrl.signal);
			if (unmounted || ctrl.signal.aborted || clusterGens.get(clusterId) !== nextGen) return;
			inventories = { ...inventories, [clusterId]: snapshot };
			clusterStates = {
				...clusterStates,
				[clusterId]: { phase: 'idle', error: null }
			};
		} catch (err) {
			if (unmounted || ctrl.signal.aborted || clusterGens.get(clusterId) !== nextGen) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			if (clusterId in inventories) {
				const nextInv = { ...inventories };
				delete nextInv[clusterId];
				inventories = nextInv;
			}
			clusterStates = {
				...clusterStates,
				[clusterId]: { phase: 'idle', error: fleetErrorMessage(err, loc) }
			};
		} finally {
			parentSignal?.removeEventListener('abort', onParentAbort);
			if (clusterControllers.get(clusterId) === ctrl) {
				clusterControllers.delete(clusterId);
			}
		}
	}

	function isAuthError(err: unknown): boolean {
		return (
			err instanceof ApiClientError &&
			(err.status === 401 ||
				err.status === 403 ||
				err.code === 'UNAUTHORIZED' ||
				err.code === 'FORBIDDEN')
		);
	}

	async function loadAll(reuseInFlight = false) {
		abortAll();
		const gen = ++refreshGen;
		const ctrl = new AbortController();
		globalController = ctrl;

		clustersLoading = true;
		clustersError = '';

		let list: ClusterSummary[];
		try {
			list = reuseInFlight
				? await loadClustersWithError()
				: await api.getClusters(ctrl.signal);
		} catch (err) {
			if (unmounted || ctrl.signal.aborted || gen !== refreshGen) return;
			clustersLoading = false;
			if (isAuthError(err)) {
				clusters = [];
				clustersStore.set([]);
				inventories = {};
				clusterStates = {};
			}
			clustersError = fleetErrorMessage(err, loc);
			return;
		}

		if (unmounted || ctrl.signal.aborted || gen !== refreshGen) return;
		clusters = list;
		clustersStore.set(list);
		clustersLoading = false;

		const liveIds = new Set(list.map((c) => c.id));
		const nextInventories: Record<string, FleetSnapshot> = {};
		const nextStates: Record<string, ClusterLoadState> = {};
		for (const cluster of list) {
			if (inventories[cluster.id]) {
				nextInventories[cluster.id] = inventories[cluster.id];
			}
			nextStates[cluster.id] = { phase: 'queued', error: null };
		}
		for (const id of [...clusterGens.keys()]) {
			if (!liveIds.has(id)) clusterGens.delete(id);
		}
		inventories = nextInventories;
		clusterStates = nextStates;

		if (list.length === 0) return;

		await runWithConcurrency(list, FLEET_CONCURRENCY, ctrl.signal, (cluster, signal) =>
			fetchSingleCluster(cluster.id, signal)
		);
	}

	function retryCluster(clusterId: string) {
		const st = clusterStates[clusterId];
		if (
			unmounted ||
			st?.phase === 'loading' ||
			st?.phase === 'queued' ||
			clusterControllers.size >= FLEET_CONCURRENCY
		) {
			return;
		}
		void fetchSingleCluster(clusterId);
	}

	function selectTab(next: FleetTab, focusButton = false) {
		activeTab = next;
		if (focusButton) {
			if (next === 'overview') overviewTabEl?.focus();
			else compareTabEl?.focus();
		}
	}

	function handleTabKeydown(event: KeyboardEvent) {
		if (
			event.key === 'ArrowRight' ||
			event.key === 'ArrowLeft' ||
			event.key === 'Home' ||
			event.key === 'End'
		) {
			event.preventDefault();
			if (event.key === 'Home') {
				selectTab('overview', true);
			} else if (event.key === 'End') {
				selectTab('compare', true);
			} else {
				selectTab(activeTab === 'overview' ? 'compare' : 'overview', true);
			}
		}
	}

	function clearSearch() {
		searchQuery = '';
		kindFilter = 'all';
		searchInputEl?.focus();
	}

	function handleSearchKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape' && searchQuery) {
			event.preventDefault();
			searchQuery = '';
		}
	}

	function sourceStatusTitle(kind: FleetKind, source: FleetSource): string {
		const base = `${fleetKindLabel(kind, loc)}: ${fleetSourceLabel(source, loc)}`;
		if (source === 'limit') {
			return `${base} (${tr(loc, 'лимит выборки, список не загружен', 'item limit exceeded, list omitted')})`;
		}
		return base;
	}

	function podPhaseBreakdownTitle(s: ClusterFleetSummary['pods']): string {
		if (s.total === null) return '';
		const parts = [`Running: ${s.running}`];
		if (s.pending) parts.push(`Pending: ${s.pending}`);
		if (s.failed) parts.push(`Failed: ${s.failed}`);
		if (s.succeeded) parts.push(`Succeeded: ${s.succeeded}`);
		if (s.other) parts.push(`${tr(loc, 'Прочие', 'Other')}: ${s.other}`);
		return parts.join(', ');
	}

	onMount(() => {
		unmounted = false;
		activeClusterId.set(null);
		isCurrentResourceClusterScoped.set(true);
		activeResourceCount.set(null);
		availableNamespacesStore.set([]);
		namespacesForbiddenStore.set(false);
		void loadAll(true);
		return () => {
			unmounted = true;
			refreshGen += 1;
			abortAll();
		};
	});
</script>

<div class="clusters-scroll fleet-page">
	<header class="page-header-row fleet-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Все кластеры', 'Fleet overview')}</h1>
			{#if clusters.length > 0}
				<span class="page-count-badge tabular-num" title={tr(loc, 'Загружено кластеров', 'Loaded clusters')}>
					{loadedCount}/{clusters.length}
				</span>
				{#if failedClusterCount > 0}
					<span class="fleet-header-note tone-error tabular-num">
						{tr(loc, `ошибок: ${failedClusterCount}`, `${failedClusterCount} failed`)}
					</span>
				{/if}
				{#if degradedClusterCount > 0}
					<span class="fleet-header-note tone-warn tabular-num">
						{tr(loc, `частично: ${degradedClusterCount}`, `${degradedClusterCount} partial`)}
					</span>
				{/if}
			{/if}
		</div>
		<div class="fleet-header-actions">
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={isAnyLoading}
				aria-label={tr(loc, 'Обновить обзор всех кластеров', 'Refresh fleet overview')}
				onclick={() => void loadAll()}
			>
				<RefreshCw size={13} class={isAnyLoading ? 'spinning' : ''} aria-hidden="true" />
				<span>{t(loc, 'refresh')}</span>
			</button>
			<a href="/clusters" class="hdr-btn hdr-btn-quiet">{t(loc, 'connections')}</a>
		</div>
	</header>

	{#if clustersLoading && clusters.length === 0}
		<div class="empty-state" role="status">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Загрузка списка кластеров…', 'Loading cluster connections…')}</p>
		</div>
	{:else if clustersError && clusters.length === 0}
		<ErrorState
			type="error"
			title={tr(loc, 'Ошибка загрузки', 'Load error')}
			message={clustersError}
			actionLabel={t(loc, 'retryShort')}
			onAction={() => void loadAll()}
		/>
	{:else if clusters.length === 0}
		<ErrorState
			type="empty"
			title={t(loc, 'noConnectionsTitle')}
			message={t(loc, 'noConnectionsDesc')}
			actionLabel={t(loc, 'addCluster')}
			onAction={() => goto('/clusters/add')}
		/>
	{:else}
		{#if clustersError}
			<p class="fleet-inline-error" role="alert">{clustersError}</p>
		{/if}

		<div
			class="fleet-tabs"
			role="tablist"
			aria-label={tr(loc, 'Разделы обзора кластеров', 'Fleet sections')}
		>
			<button
				bind:this={overviewTabEl}
				type="button"
				role="tab"
				id="fleet-tab-overview"
				aria-selected={activeTab === 'overview'}
				aria-controls="fleet-panel-overview"
				tabindex={activeTab === 'overview' ? 0 : -1}
				class="fleet-tab"
				class:active={activeTab === 'overview'}
				onclick={() => selectTab('overview')}
				onkeydown={handleTabKeydown}
			>
				{tr(loc, 'Обзор и поиск', 'Overview & search')}
			</button>
			<button
				bind:this={compareTabEl}
				type="button"
				role="tab"
				id="fleet-tab-compare"
				aria-selected={activeTab === 'compare'}
				aria-controls="fleet-panel-compare"
				tabindex={activeTab === 'compare' ? 0 : -1}
				class="fleet-tab"
				class:active={activeTab === 'compare'}
				onclick={() => selectTab('compare')}
				onkeydown={handleTabKeydown}
			>
				{tr(loc, 'Сравнение', 'Compare')}
			</button>
		</div>

		{#if activeTab === 'overview'}
			<div
				role="tabpanel"
				id="fleet-panel-overview"
				aria-labelledby="fleet-tab-overview"
				class="fleet-panel"
			>
				<section class="fleet-section" aria-labelledby="fleet-summary-heading">
					<h2 id="fleet-summary-heading" class="fleet-section-title">
						{tr(loc, 'Сводка по кластерам', 'Cluster summary')}
					</h2>
					<div class="fleet-table-wrap" aria-busy={isAnyLoading}>
						<table class="res-table fleet-table" aria-label={tr(loc, 'Сводка по кластерам', 'Cluster summary')}>
							<thead>
								<tr>
									<th scope="col" class="col-cluster">{tr(loc, 'Кластер', 'Cluster')}</th>
									<th scope="col" class="col-metric" title={tr(loc, 'Узлы Ready / всего узлов', 'Ready Nodes / total Nodes')}>
										<span>{tr(loc, 'Узлы', 'Nodes')}</span>
										<span class="th-sub">{tr(loc, 'Ready / всего', 'Ready / total')}</span>
									</th>
									<th scope="col" class="col-metric" title={tr(loc, 'Pod Running / всего Pod', 'Running Pods / total Pods')}>
										<span>Pods</span>
										<span class="th-sub">{tr(loc, 'Running / всего', 'Running / total')}</span>
									</th>
									<th scope="col" class="col-metric" title={tr(loc, 'Готовые Deployment / всего Deployment (не реплики)', 'Ready Deployments / total Deployments (not replicas)')}>
										<span>Deployments</span>
										<span class="th-sub">{tr(loc, 'готовые / всего', 'ready / total')}</span>
									</th>
									<th scope="col" class="col-metric-sm" title={tr(loc, 'Всего Service', 'Total Services')}>
										<span>Services</span>
										<span class="th-sub">{tr(loc, 'всего', 'total')}</span>
									</th>
									<th scope="col" class="col-updated">{tr(loc, 'Обновлено', 'Updated')}</th>
									<th scope="col" class="col-actions"><span class="sr-only">{t(loc, 'actions')}</span></th>
								</tr>
							</thead>
							<tbody>
								{#each clusters as cluster (cluster.id)}
									{@const label = clusterDisplayLabel(cluster)}
									{@const disambig = disambiguators.get(cluster.id) || ''}
									{@const st = clusterStates[cluster.id]}
									{@const rowBusy = st?.phase === 'loading' || st?.phase === 'queued'}
									{@const rowRetryDisabled = rowBusy || retrySlotBlocked}
									{@const rowRetryHint = rowBusy
										? tr(loc, 'Загрузка уже выполняется', 'Already loading')
										: retrySlotBlocked
											? tr(loc, `Одновременно выполняется максимум ${FLEET_CONCURRENCY} запроса`, `Maximum ${FLEET_CONCURRENCY} concurrent cluster requests`)
											: ''}
									{@const snap = inventories[cluster.id]}
									{@const sum = summaries[cluster.id]}
									<tr class="fleet-tr" class:is-error={!rowBusy && Boolean(st?.error) && !snap}>
										<td class="cell-cluster" data-label={tr(loc, 'Кластер', 'Cluster')}>
											<a
												href={`/c/${encodeURIComponent(cluster.id)}`}
												class="fleet-cluster-link mono"
												title={disambig ? `${label} (${disambig})` : label}
											>{label}</a>
											{#if disambig}
												<span class="fleet-cluster-sub mono">{disambig}</span>
											{:else if cluster.context && cluster.context !== label}
												<span class="fleet-cluster-sub mono">{cluster.context}</span>
											{/if}
										</td>

										{#if rowBusy && !snap}
											<td colspan="5" class="cell-loading">
												<span class="muted">
													{st?.phase === 'queued'
														? tr(loc, 'В очереди…', 'Queued…')
														: tr(loc, 'Загрузка…', 'Loading…')}
												</span>
											</td>
										{:else if st?.error && !snap}
											<td colspan="5" class="cell-row-error">
												<span class="tone-error">{st.error}</span>
											</td>
										{:else if sum && snap}
											<td class="cell-metric tabular-num" data-label={tr(loc, 'Узлы', 'Nodes')}>
												{#if sum.nodes.source !== 'ok'}
													<span
														class="fleet-source-label tone-{fleetSourceTone(sum.nodes.source)}"
														title={sourceStatusTitle('nodes', sum.nodes.source)}
													>
														{fleetSourceLabel(sum.nodes.source, loc)}
													</span>
												{:else}
													<span
														class="fleet-count-main"
														title={tr(loc, `Ready: ${sum.nodes.ready} из ${sum.nodes.total}`, `Ready: ${sum.nodes.ready} of ${sum.nodes.total}`)}
													>
														<span class={sum.nodes.notReady ? 'tone-error' : sum.nodes.total ? 'tone-running' : ''}>{sum.nodes.ready}</span><span class="muted">/{sum.nodes.total}</span>
													</span>
													{#if sum.nodes.notReady}
														<span class="fleet-count-sub tone-error">
															{tr(loc, `${sum.nodes.notReady} не Ready`, `${sum.nodes.notReady} NotReady`)}
														</span>
													{:else if sum.nodes.unknown}
														<span class="fleet-count-sub muted">{sum.nodes.unknown} Unknown</span>
													{/if}
												{/if}
											</td>

											<td class="cell-metric tabular-num" data-label="Pods">
												{#if sum.pods.source !== 'ok'}
													<span
														class="fleet-source-label tone-{fleetSourceTone(sum.pods.source)}"
														title={sourceStatusTitle('pods', sum.pods.source)}
													>
														{fleetSourceLabel(sum.pods.source, loc)}
													</span>
												{:else}
													<span class="fleet-count-main" title={podPhaseBreakdownTitle(sum.pods)}>
														<span class={sum.pods.failed ? 'tone-error' : sum.pods.running ? 'tone-running' : ''}>{sum.pods.running}</span><span class="muted">/{sum.pods.total}</span>
													</span>
													{#if sum.pods.pending || sum.pods.failed}
														<span class="fleet-count-sub">
															{#if sum.pods.pending}<span class="tone-warn">P:{sum.pods.pending}</span>{/if}
															{#if sum.pods.failed}<span class="tone-error">F:{sum.pods.failed}</span>{/if}
														</span>
													{/if}
												{/if}
											</td>

											<td class="cell-metric tabular-num" data-label="Deployments">
												{#if sum.deployments.source !== 'ok'}
													<span
														class="fleet-source-label tone-{fleetSourceTone(sum.deployments.source)}"
														title={sourceStatusTitle('deployments', sum.deployments.source)}
													>
														{fleetSourceLabel(sum.deployments.source, loc)}
													</span>
												{:else}
													<span
														class="fleet-count-main"
														title={tr(
															loc,
															`Готовые Deployment: ${sum.deployments.ready} из ${sum.deployments.total} (не реплики). Не готовы: ${sum.deployments.degraded}, 0 реплик: ${sum.deployments.zero}`,
															`Ready Deployments: ${sum.deployments.ready} of ${sum.deployments.total} (not replicas). Not ready: ${sum.deployments.degraded}, scaled to 0: ${sum.deployments.zero}`
														)}
													>
														<span class={sum.deployments.degraded ? 'tone-warn' : sum.deployments.ready ? 'tone-running' : ''}>{sum.deployments.ready}</span><span class="muted">/{sum.deployments.total}</span>
													</span>
													{#if sum.deployments.degraded}
														<span class="fleet-count-sub tone-warn">
															{tr(loc, `Не готовы: ${sum.deployments.degraded}`, `Not ready: ${sum.deployments.degraded}`)}
														</span>
													{/if}
												{/if}
											</td>

											<td class="cell-metric-sm tabular-num" data-label="Services">
												{#if sum.services.source !== 'ok'}
													<span
														class="fleet-source-label tone-{fleetSourceTone(sum.services.source)}"
														title={sourceStatusTitle('services', sum.services.source)}
													>
														{fleetSourceLabel(sum.services.source, loc)}
													</span>
												{:else}
													<span class="fleet-count-main">{sum.services.total}</span>
												{/if}
											</td>

											<td class="cell-updated tabular-num" data-label={tr(loc, 'Обновлено', 'Updated')}>
												<span class="mono muted">{formatFleetTime(snap.asOf, loc)}</span>
												{#if sum.degradedKinds.length > 0}
													<span
														class="fleet-partial-flag tone-warn"
														title={sum.degradedKinds
															.map((k) => `${fleetKindLabel(k, loc)}: ${fleetSourceLabel(snap.sources[k], loc)}`)
															.join(', ')}
													>
														{tr(loc, 'частично', 'partial')}
													</span>
												{/if}
											</td>
										{:else}
											<td colspan="5" class="cell-loading"><span class="muted">—</span></td>
										{/if}

										<td class="cell-actions">
											{#if st?.error && !rowBusy}
												<button
													type="button"
													class="btn btn-sm"
													disabled={rowRetryDisabled}
													title={rowRetryHint || undefined}
													aria-label={tr(loc, `Повторить загрузку ${label}`, `Retry ${label}`)}
													onclick={() => retryCluster(cluster.id)}
												>
													{tr(loc, 'Повторить', 'Retry')}
												</button>
											{:else}
												<button
													type="button"
													class="btn btn-sm btn-ghost fleet-row-refresh"
													disabled={rowRetryDisabled}
													title={rowRetryHint || tr(loc, `Обновить ${label}`, `Refresh ${label}`)}
													aria-label={tr(loc, `Обновить ${label}`, `Refresh ${label}`)}
													onclick={() => retryCluster(cluster.id)}
												>
													<RotateCw size={13} class={st?.phase === 'loading' ? 'spinning' : ''} aria-hidden="true" />
												</button>
											{/if}
										</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				</section>

				<section class="fleet-section" aria-labelledby="fleet-search-heading">
					<div class="fleet-search-head">
						<h2 id="fleet-search-heading" class="fleet-section-title">
							{tr(loc, 'Поиск по всем кластерам', 'Fleet search')}
						</h2>
						<span class="muted tabular-num">
							{tr(
								loc,
								`Ресурсов: ${searchResult.totalIndexed}`,
								`Resources: ${searchResult.totalIndexed}`
							)}
						</span>
					</div>

					<div class="fleet-search-controls">
						<div class="search-filter-box fleet-search-box">
							<span class="fleet-search-icon" aria-hidden="true"><Search size={13} /></span>
							<input
								bind:this={searchInputEl}
								type="search"
								placeholder={tr(loc, 'Имя, namespace, тип, статус или кластер…', 'Name, namespace, kind, status, or cluster…')}
								aria-label={tr(loc, 'Поиск ресурсов по всем кластерам', 'Search resources across all clusters')}
								bind:value={searchQuery}
								onkeydown={handleSearchKeydown}
							/>
							{#if searchQuery}
								<button
									type="button"
									class="btn-ghost fleet-search-clear"
									aria-label={t(loc, 'clearFilter')}
									onclick={() => {
										searchQuery = '';
										searchInputEl?.focus();
									}}
								>
									<X size={12} aria-hidden="true" />
								</button>
							{/if}
						</div>

						<div class="fleet-kind-filters" role="group" aria-label={tr(loc, 'Фильтр по типу', 'Filter by kind')}>
							<button
								type="button"
								class="fleet-kind-btn"
								class:active={kindFilter === 'all'}
								aria-pressed={kindFilter === 'all'}
								onclick={() => (kindFilter = 'all')}
							>
								{tr(loc, 'Все', 'All')}
							</button>
							{#each FLEET_KINDS as kind (kind)}
								<button
									type="button"
									class="fleet-kind-btn"
									class:active={kindFilter === kind}
									aria-pressed={kindFilter === kind}
									onclick={() => (kindFilter = kind)}
								>
									{fleetKindLabel(kind, loc)}
								</button>
							{/each}
						</div>
					</div>

					{#if hasIncompleteSearchScope}
						<p class="fleet-scope-note" role="status">
							<AlertTriangle size={12} aria-hidden="true" />
							<span>
								{#if loadingClusterCount > 0}
									{tr(
										loc,
										`Загружаются кластеры (${loadingClusterCount}). Результаты дополняются по мере ответа.`,
										`Loading clusters (${loadingClusterCount}). Results appear as each cluster responds.`
									)}
								{:else}
									{tr(
										loc,
										'Часть источников недоступна, ограничена лимитом или не загрузилась — поиск может быть неполным.',
										'Some sources are unavailable, limited, or failed — search results may be incomplete.'
									)}
								{/if}
							</span>
						</p>
					{/if}

					{#if loadedCount === 0 && loadingClusterCount > 0}
						<div class="fleet-search-state" role="status">
							{tr(loc, 'Загрузка данных кластеров…', 'Loading cluster inventories…')}
						</div>
					{:else if loadedCount === 0 && failedClusterCount > 0}
						<div class="fleet-search-state tone-error" role="status">
							{tr(loc, 'Нет загруженных кластеров для поиска.', 'No loaded clusters available to search.')}
						</div>
					{:else if !hasActiveSearch}
						<div class="fleet-search-state muted">
							{tr(
								loc,
								'Введите запрос или выберите тип ресурса, чтобы найти объекты во всех загруженных кластерах.',
								'Enter a query or pick a resource kind to search across loaded clusters.'
							)}
						</div>
					{:else if searchResult.matches.length === 0}
						<div class="fleet-search-state">
							<p>
								{tr(loc, 'Совпадений не найдено.', 'No matching resources found.')}
								{#if hasIncompleteSearchScope}
									<span class="muted">
										{tr(
											loc,
											' Некоторые кластеры или источники неполные.',
											' Some clusters or sources are incomplete.'
										)}
									</span>
								{/if}
							</p>
							<button type="button" class="btn btn-sm" onclick={clearSearch}>
								{t(loc, 'clearFilter')}
							</button>
						</div>
					{:else}
						{#if searchResult.truncated}
							<p class="fleet-trunc-note tabular-num" role="status">
								{tr(
									loc,
									`Показаны первые ${searchResult.matches.length} из ${searchResult.totalMatches} совпадений. Уточните запрос.`,
									`Showing first ${searchResult.matches.length} of ${searchResult.totalMatches} matches. Narrow your query.`
								)}
							</p>
						{:else}
							<p class="fleet-match-count muted tabular-num">
								{tr(loc, `Найдено: ${searchResult.totalMatches}`, `Matches: ${searchResult.totalMatches}`)}
							</p>
						{/if}

						<div class="fleet-table-wrap">
							<table class="res-table fleet-results-table" aria-label={tr(loc, 'Результаты поиска по кластерам', 'Fleet search results')}>
								<thead>
									<tr>
										<th scope="col" class="col-res-cluster">{tr(loc, 'Кластер', 'Cluster')}</th>
										<th scope="col" class="col-res-kind">{tr(loc, 'Тип', 'Kind')}</th>
										<th scope="col" class="col-res-ns">Namespace</th>
										<th scope="col" class="col-res-name">{tr(loc, 'Имя', 'Name')}</th>
										<th scope="col" class="col-res-status">{tr(loc, 'Статус', 'Status')}</th>
									</tr>
								</thead>
								<tbody>
									{#each searchResult.matches as match (match.key)}
										{@const tone = fleetItemStatusTone(match.item)}
										<tr>
											<td class="cell-cluster" data-label={tr(loc, 'Кластер', 'Cluster')}>
												<span class="mono fleet-res-cluster-name">{match.clusterLabel}</span>
												{#if match.clusterDisambiguator}
													<span class="fleet-cluster-sub mono">{match.clusterDisambiguator}</span>
												{/if}
											</td>
											<td class="col-muted" data-label={tr(loc, 'Тип', 'Kind')}>
												<span>{fleetKindSingular(match.item.kind, loc)}</span>
											</td>
											<td class="mono col-muted" data-label="Namespace">
												{match.item.kind === 'nodes' ? '—' : match.item.namespace}
											</td>
											<td class="mono" data-label={tr(loc, 'Имя', 'Name')}>
												<a href={match.href} class="fleet-cluster-link">{match.item.name}</a>
											</td>
											<td class="mono" data-label={tr(loc, 'Статус', 'Status')}>
												<span class="tone-{tone}">{match.item.status || '—'}</span>
											</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					{/if}
				</section>
			</div>
		{:else}
			<div
				role="tabpanel"
				id="fleet-panel-compare"
				aria-labelledby="fleet-tab-compare"
				class="fleet-panel"
			>
				<FleetCompare {clusters} {inventories} />
			</div>
		{/if}
	{/if}
</div>

<style>
	.fleet-page {
		container-type: inline-size;
		container-name: fleet;
		padding: 14px 16px 28px;
		gap: 12px;
	}

	.fleet-header {
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border);
	}

	.fleet-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.fleet-header-note {
		font-size: 12px;
		font-weight: 500;
	}

	.fleet-inline-error {
		border-left: 2px solid var(--status-error);
		padding: 4px 10px;
		font-size: 12px;
		color: var(--status-error);
		background: var(--badge-danger-bg);
		overflow-wrap: anywhere;
	}

	.fleet-tabs {
		display: flex;
		align-items: center;
		gap: 2px;
		border-bottom: 1px solid var(--border);
	}

	.fleet-tab {
		position: relative;
		padding: 7px 12px;
		background: transparent;
		border: 0;
		border-bottom: 2px solid transparent;
		margin-bottom: -1px;
		color: var(--text-muted);
		font-size: 12.5px;
		font-weight: 500;
		cursor: pointer;
	}

	.fleet-tab:hover {
		color: var(--text-bright);
	}

	.fleet-tab.active {
		color: var(--text-bright);
		border-bottom-color: var(--accent);
	}

	.fleet-tab:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
		border-radius: var(--radius-xs);
	}

	.fleet-panel {
		display: flex;
		flex-direction: column;
		gap: 18px;
		min-width: 0;
	}

	.fleet-section {
		display: flex;
		flex-direction: column;
		gap: 8px;
		min-width: 0;
	}

	.fleet-section-title {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.fleet-table-wrap {
		width: 100%;
		min-width: 0;
		overflow-x: auto;
	}

	.fleet-table,
	.fleet-results-table {
		width: 100%;
		border-collapse: collapse;
	}

	.fleet-table th,
	.fleet-results-table th {
		position: static;
		background: var(--bg-subtle);
		color: var(--text-muted);
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border);
		padding: var(--table-padding-y) 10px;
		text-align: left;
		cursor: default;
		white-space: nowrap;
	}

	.fleet-table td,
	.fleet-results-table td {
		padding: 6px 10px;
		border-bottom: 1px solid var(--border-subtle);
		vertical-align: middle;
	}

	.fleet-table tr:hover td,
	.fleet-results-table tr:hover td {
		background: var(--bg-hover);
	}

	.fleet-tr.is-error td:first-child {
		box-shadow: inset 2px 0 0 var(--status-error);
	}

	.col-cluster {
		min-width: 150px;
	}

	.col-metric {
		width: 112px;
	}

	.col-metric-sm {
		width: 86px;
	}

	.col-updated {
		width: 118px;
	}

	.col-actions {
		width: 88px;
		text-align: right;
	}

	.col-res-cluster {
		width: 18%;
	}

	.col-res-kind {
		width: 108px;
	}

	.col-res-ns {
		width: 18%;
	}

	.col-res-status {
		width: 120px;
	}

	.cell-cluster {
		display: table-cell;
	}

	.fleet-cluster-link {
		color: var(--text-bright);
		font-weight: 500;
		text-decoration: none;
		overflow-wrap: anywhere;
	}

	.fleet-cluster-link:hover {
		text-decoration: underline;
		text-underline-offset: 2px;
	}

	.fleet-cluster-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: var(--radius-xs);
	}

	.fleet-cluster-sub {
		display: block;
		font-size: 11px;
		color: var(--text-dim);
		overflow-wrap: anywhere;
	}

	.fleet-res-cluster-name {
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.fleet-count-main {
		display: inline-block;
		font-family: var(--font-mono);
		font-size: 12px;
		font-weight: 500;
	}

	.fleet-count-sub {
		display: flex;
		gap: 5px;
		font-size: 11px;
		line-height: 1.2;
		white-space: nowrap;
	}

	.fleet-source-label {
		font-size: 11.5px;
		font-weight: 500;
		white-space: nowrap;
	}

	.fleet-partial-flag {
		display: block;
		font-size: 11px;
		line-height: 1.2;
	}

	.th-sub {
		display: block;
		font-size: 10px;
		font-weight: 400;
		line-height: 1.2;
		color: var(--text-dim);
		text-transform: none;
		letter-spacing: 0;
	}

	.cell-loading,
	.cell-row-error {
		font-size: 12px;
	}

	.cell-actions {
		text-align: right;
		white-space: nowrap;
	}

	.fleet-row-refresh {
		width: 26px;
		height: 26px;
		padding: 0;
		display: inline-flex;
		align-items: center;
		justify-content: center;
	}

	.fleet-search-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
	}

	.fleet-search-controls {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		min-width: 0;
	}

	.fleet-search-box {
		flex: 1 1 260px;
		max-width: 420px;
		min-width: 0;
		gap: 6px;
	}

	.fleet-search-icon {
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.fleet-search-clear {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		min-height: 0;
		padding: 0;
		flex-shrink: 0;
		cursor: pointer;
	}

	.fleet-kind-filters {
		display: flex;
		align-items: center;
		gap: 4px;
		flex-wrap: wrap;
	}

	.fleet-kind-btn {
		height: 28px;
		padding: 0 9px;
		background: transparent;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		font-size: 12px;
		cursor: pointer;
	}

	.fleet-kind-btn:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.fleet-kind-btn.active {
		background: var(--bg-selected);
		border-color: var(--border-hover);
		color: var(--text-bright);
		font-weight: 500;
	}

	.fleet-kind-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.fleet-scope-note {
		margin: 0;
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 12px;
		color: var(--status-warn);
	}

	.fleet-trunc-note {
		margin: 0;
		font-size: 12px;
		color: var(--status-warn);
	}

	.fleet-match-count {
		margin: 0;
		font-size: 12px;
	}

	.fleet-search-state {
		padding: 14px 0;
		border-top: 1px solid var(--border-subtle);
		font-size: 12.5px;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 8px;
	}

	.fleet-search-state p {
		margin: 0;
	}

	.mono {
		font-family: var(--font-mono);
		font-size: 12px;
	}

	.muted {
		color: var(--text-muted);
		font-size: 12px;
	}

	.col-muted {
		color: var(--text-muted);
	}

	.tone-running {
		color: var(--status-running);
	}

	.tone-warn {
		color: var(--status-warn);
	}

	.tone-error {
		color: var(--status-error);
	}

	.tone-muted {
		color: var(--text-muted);
	}

	@container fleet (max-width: 720px) {
		.fleet-table-wrap {
			overflow-x: visible;
		}

		.fleet-table,
		.fleet-results-table {
			display: block;
		}

		.fleet-table thead,
		.fleet-results-table thead {
			position: absolute;
			width: 1px;
			height: 1px;
			overflow: hidden;
			clip: rect(0, 0, 0, 0);
			white-space: nowrap;
		}

		.fleet-table tbody,
		.fleet-results-table tbody {
			display: block;
			border-top: 1px solid var(--border);
		}

		.fleet-table tr,
		.fleet-results-table tr {
			display: grid;
			grid-template-columns: repeat(2, minmax(0, 1fr));
			gap: 4px 12px;
			padding: 10px 0;
			border-bottom: 1px solid var(--border-subtle);
		}

		.fleet-table tr:hover td,
		.fleet-results-table tr:hover td {
			background: transparent;
		}

		.fleet-table td,
		.fleet-results-table td {
			display: flex;
			flex-wrap: wrap;
			align-items: baseline;
			gap: 4px 6px;
			padding: 0;
			border: 0;
			min-width: 0;
			text-align: left;
		}

		.fleet-table td.cell-cluster,
		.fleet-table td.cell-loading,
		.fleet-table td.cell-row-error,
		.fleet-table td.cell-actions,
		.fleet-results-table td[data-label='Имя'],
		.fleet-results-table td[data-label='Name'] {
			grid-column: 1 / -1;
		}

		.fleet-table td[data-label]:not(.cell-cluster)::before,
		.fleet-results-table td[data-label]::before {
			content: attr(data-label) ':';
			color: var(--text-dim);
			font-family: var(--font-sans);
			font-size: 11px;
			flex-shrink: 0;
		}

		.cell-actions {
			justify-content: flex-start;
			padding-top: 4px;
		}

		.fleet-search-box {
			max-width: none;
			flex-basis: 100%;
		}
	}

	@media (max-width: 768px) {
		.fleet-page {
			padding: 12px 12px 24px;
		}

		.fleet-header-actions .hdr-btn,
		.fleet-kind-btn,
		.fleet-row-refresh {
			min-height: 36px;
		}
	}
</style>
