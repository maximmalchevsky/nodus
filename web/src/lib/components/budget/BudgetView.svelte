<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, ArrowDown, ArrowUp, RefreshCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		budgetErrorMessage,
		getBudget,
		isValidBudgetNamespace,
		type BudgetSnapshot
	} from '$lib/api/budget';
	import {
		budgetSourceKeyLabel,
		budgetSourceStatusLabel,
		budgetWorkloadHref,
		degradedBudgetSources,
		filterAndSortWorkloads,
		formatBudgetTime,
		formatCpuMilli,
		formatMemoryBytes,
		isNegativeQuantity,
		type BudgetSortKey
	} from '$lib/resources/budgetModel';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '$lib/stores/clusters';
	import { localeStore, t, tr } from '$lib/i18n';

	interface Props {
		clusterId: string;
		namespace: string;
	}

	let { clusterId, namespace }: Props = $props();
	let loc = $derived($localeStore);

	let trimmedNs = $derived(namespace.trim());
	let hasConcreteNs = $derived(isValidBudgetNamespace(trimmedNs));
	let scopeKey = $derived(JSON.stringify([clusterId, trimmedNs]));

	let snapshot = $state<BudgetSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? budgetErrorMessage(rawError, loc) : '');

	let query = $state('');
	let sortKey = $state<BudgetSortKey>('cpu');
	let sortDir = $state<'asc' | 'desc'>('desc');
	let manualNs = $state('');
	let manualNsError = $state('');
	let searchInputEl = $state<HTMLInputElement | null>(null);

	let reqController: AbortController | null = null;
	let reqGen = 0;
	let nsController: AbortController | null = null;
	let nsGen = 0;
	let loadedNsClusterId = '';
	let loadedScopeKey = '';
	let unmounted = false;

	let nsSuggestions = $derived($availableNamespacesStore);
	let degraded = $derived(snapshot ? degradedBudgetSources(snapshot.sources) : []);
	let visibleWorkloads = $derived(
		snapshot ? filterAndSortWorkloads(snapshot.workloads, query, sortKey, sortDir) : []
	);
	let duplicateWorkloadKeys = $derived.by(() => {
		const counts = new Map<string, number>();
		if (snapshot) {
			for (const w of snapshot.workloads) {
				const key = `${w.kind}\0${w.name}`;
				counts.set(key, (counts.get(key) ?? 0) + 1);
			}
		}
		const dups = new Set<string>();
		for (const [k, n] of counts) {
			if (n > 1) dups.add(k);
		}
		return dups;
	});
	let hasAnyReadable = $derived(
		Boolean(
			snapshot &&
				(snapshot.sources.quotas === 'ok' ||
					snapshot.sources.limits === 'ok' ||
					snapshot.sources.pods === 'ok')
		)
	);

	function abortFetch() {
		reqGen += 1;
		reqController?.abort();
		reqController = null;
		loading = false;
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

	async function loadNamespaces(cId: string) {
		const gen = ++nsGen;
		nsController?.abort();
		const ac = new AbortController();
		nsController = ac;
		try {
			const res = await api.getAllResources(cId, 'namespaces', '_cluster', ac.signal);
			if (unmounted || gen !== nsGen || ac.signal.aborted) return;
			const names = Array.from(
				new Set(res.items.map((item) => item.metadata?.name?.trim() || '').filter(Boolean))
			).sort((a, b) => a.localeCompare(b));
			availableNamespacesStore.set(names);
			namespacesForbiddenStore.set(false);
		} catch (err: unknown) {
			if (unmounted || gen !== nsGen || ac.signal.aborted) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(err instanceof ApiClientError && err.status === 403);
		} finally {
			if (nsController === ac) nsController = null;
		}
	}

	async function fetchBudget(cId: string, ns: string, expectedScope: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;
		try {
			const data = await getBudget(cId, ns, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			snapshot = data;
		} catch (err: unknown) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (isAuthError(err)) {
				snapshot = null;
			}
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function toggleSort(nextKey: BudgetSortKey) {
		if (sortKey === nextKey) {
			sortDir = sortDir === 'desc' ? 'asc' : 'desc';
		} else {
			sortKey = nextKey;
			sortDir = nextKey === 'name' ? 'asc' : 'desc';
		}
	}

	function ariaSort(key: BudgetSortKey): 'ascending' | 'descending' | 'none' {
		if (sortKey !== key) return 'none';
		return sortDir === 'asc' ? 'ascending' : 'descending';
	}

	function navigateNs(nextNs: string) {
		if (!clusterId || !isValidBudgetNamespace(nextNs)) {
			manualNsError = tr(
				loc,
				'Введите корректное DNS-1123 имя namespace.',
				'Enter a valid DNS-1123 namespace name.'
			);
			return;
		}
		manualNsError = '';
		void goto(`/c/${encodeURIComponent(clusterId)}/budget?ns=${encodeURIComponent(nextNs)}`, {
			replace: false,
			reset: false
		});
	}

	function submitManualNs(event: SubmitEvent) {
		event.preventDefault();
		navigateNs(manualNs.trim());
	}

	function refresh() {
		if (!clusterId || !hasConcreteNs || loading) return;
		void fetchBudget(clusterId, trimmedNs, scopeKey);
	}

	$effect(() => {
		const currentScope = scopeKey;
		const cId = clusterId;
		const ns = trimmedNs;
		const valid = hasConcreteNs;

		activeClusterId.set(cId || null);
		isCurrentResourceClusterScoped.set(false);
		activeResourceCount.set(null);

		if (cId !== loadedNsClusterId) {
			loadedNsClusterId = cId;
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
			if (cId) void loadNamespaces(cId);
		}

		if (currentScope === loadedScopeKey) return;
		loadedScopeKey = currentScope;

		abortFetch();
		snapshot = null;
		rawError = null;
		query = '';
		manualNsError = '';
		if (!valid) {
			manualNs = untrack(() => (ns === '*' ? '' : ns));
			return;
		}
		void fetchBudget(cId, ns, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nsGen += 1;
		nsController?.abort();
		nsController = null;
	});
</script>

<div class="clusters-scroll bg-page">
	<header class="page-header-row bg-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Квоты и лимиты', 'Budget')}</h1>
			{#if hasConcreteNs}
				<span class="bg-scope mono">{trimmedNs}</span>
			{/if}
			{#if snapshot}
				<span class="muted tabular-num">{formatBudgetTime(snapshot.asOf, loc)}</span>
			{/if}
		</div>
		<div class="bg-header-actions">
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={loading || !hasConcreteNs}
				aria-label={tr(loc, 'Обновить квоты и лимиты', 'Refresh budget')}
				onclick={refresh}
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{t(loc, 'refresh')}</span>
			</button>
		</div>
	</header>

	{#if !hasConcreteNs}
		<section class="bg-picker" aria-label={tr(loc, 'Выбор namespace', 'Select namespace')}>
			<h2 class="bg-section-title">
				{tr(loc, 'Выберите один namespace', 'Select a single namespace')}
			</h2>
			<p class="muted">
				{tr(
					loc,
					'Квоты ResourceQuota и LimitRange считаются в пределах конкретного namespace.',
					'ResourceQuotas and LimitRanges are scoped to a single namespace.'
				)}
			</p>
			<form class="bg-picker-form" onsubmit={submitManualNs}>
				<input
					type="text"
					class="bg-ns-input mono"
					list="budget-ns-list"
					bind:value={manualNs}
					placeholder={tr(loc, 'Например, apps', 'e.g. apps')}
					aria-label="Namespace"
				/>
				<datalist id="budget-ns-list">
					{#each nsSuggestions as item (item)}
						<option value={item}></option>
					{/each}
				</datalist>
				<button type="submit" class="btn btn-sm">{tr(loc, 'Открыть', 'Open')}</button>
			</form>
			{#if manualNsError}
				<p class="tone-error bg-inline-note" role="alert">{manualNsError}</p>
			{/if}
			{#if nsSuggestions.length > 0}
				<div class="bg-ns-chips">
					{#each nsSuggestions.slice(0, 12) as item (item)}
						<button type="button" class="bg-ns-chip mono" onclick={() => navigateNs(item)}>
							{item}
						</button>
					{/each}
				</div>
			{/if}
		</section>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Загрузка квот и запросов…', 'Loading quotas and requests…')}</p>
		</div>
	{:else if errorMessage && !snapshot}
		<div class="bg-notice bg-notice-error" role="alert">
			<p>{errorMessage}</p>
			<button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button>
		</div>
	{:else if snapshot}
		{#if errorMessage}
			<div class="bg-notice bg-notice-error" role="alert">{errorMessage}</div>
		{/if}

		{#if degraded.length > 0}
			<div class="bg-notice bg-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>
					{tr(loc, 'Неполные источники:', 'Incomplete sources:')}
					{degraded
						.map((d) => `${budgetSourceKeyLabel(d.key, loc)} (${budgetSourceStatusLabel(d.status, loc)})`)
						.join(', ')}.
				</span>
			</div>
		{/if}

		{#if !hasAnyReadable}
			<p class="muted bg-inline-note" role="status">
				{tr(
					loc,
					'Ни один из источников (ResourceQuotas, LimitRanges, Pods) недоступен.',
					'None of the primary budget sources (ResourceQuotas, LimitRanges, Pods) are readable.'
				)}
			</p>
		{/if}

		<!-- ResourceQuotas -->
		<section class="bg-section" aria-labelledby="bg-quotas-title">
			<div class="bg-section-head">
				<h2 id="bg-quotas-title" class="bg-section-title">ResourceQuotas</h2>
				{#if snapshot.sources.quotas === 'ok'}
					<span class="muted tabular-num">{snapshot.quotas.length}</span>
				{:else}
					<span class="tone-warn bg-status-text">
						{budgetSourceStatusLabel(snapshot.sources.quotas, loc)}
					</span>
				{/if}
			</div>
			{#if snapshot.sources.quotas !== 'ok'}
				<p class="muted bg-inline-note">
					{tr(loc, 'Квоты не загружены — данные недоступны или запрещены.', 'Quotas were not loaded — source unavailable or forbidden.')}
				</p>
			{:else if snapshot.quotas.length === 0}
				<p class="muted bg-inline-note">
					{tr(loc, 'ResourceQuota в этом namespace не заданы.', 'No ResourceQuotas defined in this namespace.')}
				</p>
			{:else}
				<div class="bg-quota-list">
					{#each snapshot.quotas as quota (quota.name)}
						<article class="bg-quota-card">
							<div class="bg-quota-head">
								<span class="mono bg-quota-name">{quota.name}</span>
								<span class="muted bg-quota-scopes">
									{quota.scopes.length > 0
										? `${tr(loc, 'Область:', 'Scopes:')} ${quota.scopes.join(', ')}`
										: tr(loc, 'Все объекты namespace', 'All namespace objects')}
								</span>
							</div>
							{#if quota.resources.length === 0}
								<p class="muted bg-inline-note">{tr(loc, 'Нет ограничений ресурсов.', 'No resource entries.')}</p>
							{:else}
								<div class="bg-table-wrap">
									<table class="res-table bg-table">
										<thead>
											<tr>
												<th scope="col">{tr(loc, 'Ресурс', 'Resource')}</th>
												<th scope="col">{tr(loc, 'Использовано', 'Used')}</th>
												<th scope="col">{tr(loc, 'Лимит (hard)', 'Hard')}</th>
												<th scope="col">{tr(loc, 'Остаток', 'Remaining')}</th>
											</tr>
										</thead>
										<tbody>
											{#each quota.resources as r (r.name)}
												<tr>
													<td class="mono">{r.name}</td>
													<td class="mono tabular-num">{r.used || '—'}</td>
													<td class="mono tabular-num">{r.hard || '—'}</td>
													<td class="mono tabular-num" class:tone-error={isNegativeQuantity(r.remaining)}>
														{r.remaining || '—'}
													</td>
												</tr>
											{/each}
										</tbody>
									</table>
								</div>
							{/if}
						</article>
					{/each}
				</div>
			{/if}
		</section>

		<!-- LimitRanges -->
		<section class="bg-section" aria-labelledby="bg-limits-title">
			<div class="bg-section-head">
				<h2 id="bg-limits-title" class="bg-section-title">LimitRanges</h2>
				{#if snapshot.sources.limits === 'ok'}
					<span class="muted tabular-num">{snapshot.limits.length}</span>
				{:else}
					<span class="tone-warn bg-status-text">
						{budgetSourceStatusLabel(snapshot.sources.limits, loc)}
					</span>
				{/if}
			</div>
			{#if snapshot.sources.limits !== 'ok'}
				<p class="muted bg-inline-note">
					{tr(loc, 'LimitRange не загружены — данные недоступны или запрещены.', 'LimitRanges were not loaded — source unavailable or forbidden.')}
				</p>
			{:else if snapshot.limits.length === 0}
				<p class="muted bg-inline-note">
					{tr(loc, 'LimitRange в этом namespace не заданы.', 'No LimitRanges defined in this namespace.')}
				</p>
			{:else}
				<div class="bg-table-wrap">
					<table class="res-table bg-table">
						<thead>
							<tr>
								<th scope="col">LimitRange</th>
								<th scope="col">{tr(loc, 'Тип', 'Type')}</th>
								<th scope="col">{tr(loc, 'Ресурс', 'Resource')}</th>
								<th scope="col">Min</th>
								<th scope="col">Max</th>
								<th scope="col">Default req</th>
								<th scope="col">Default lim</th>
								<th scope="col">Max ratio</th>
							</tr>
						</thead>
						<tbody>
							{#each snapshot.limits as lim, idx (`${lim.name}:${lim.type}:${lim.resource}:${idx}`)}
								<tr>
									<td class="mono">{lim.name}</td>
									<td class="mono col-muted">{lim.type || '—'}</td>
									<td class="mono">{lim.resource || '—'}</td>
									<td class="mono tabular-num">{lim.min || '—'}</td>
									<td class="mono tabular-num">{lim.max || '—'}</td>
									<td class="mono tabular-num">{lim.defaultRequest || '—'}</td>
									<td class="mono tabular-num">{lim.defaultLimit || '—'}</td>
									<td class="mono tabular-num">{lim.maxRatio || '—'}</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		</section>

		<!-- Workload Requests -->
		<section class="bg-section" aria-labelledby="bg-workloads-title">
			<div class="bg-section-head">
				<h2 id="bg-workloads-title" class="bg-section-title">
					{tr(loc, 'Requests по нагрузкам', 'Workload requests')}
				</h2>
				{#if snapshot.sources.pods === 'ok'}
					<span class="muted tabular-num">{visibleWorkloads.length}/{snapshot.workloads.length}</span>
				{:else}
					<span class="tone-warn bg-status-text">
						{budgetSourceStatusLabel(snapshot.sources.pods, loc)}
					</span>
				{/if}
			</div>
			<p class="muted bg-inline-note">
				{tr(
					loc,
					'Суммируются только requests активных Pod (включая init-контейнеры и overhead), без limits и фактического потребления.',
					'Sums effective requests of active Pods only (including init containers and overhead), excluding limits and live usage.'
				)}
				{#if snapshot.sources.replicaSets !== 'ok'}
					<span class="tone-warn">
						{' '}
						{tr(
							loc,
							`ReplicaSets (${budgetSourceStatusLabel(snapshot.sources.replicaSets, loc)}): часть групп может не быть привязана к Deployment.`,
							`ReplicaSets (${budgetSourceStatusLabel(snapshot.sources.replicaSets, loc)}): some groups may remain under ReplicaSet.`
						)}
					</span>
				{/if}
			</p>

			{#if snapshot.sources.pods !== 'ok'}
				<p class="muted bg-inline-note">
					{tr(loc, 'Активные Pod не загружены — распределение requests неизвестно.', 'Active Pods not loaded — request breakdown is unknown.')}
				</p>
			{:else if snapshot.workloads.length === 0}
				<p class="muted bg-inline-note">
					{tr(loc, 'Активных Pod в этом namespace нет.', 'No active Pods in this namespace.')}
				</p>
			{:else}
				<div class="search-filter-box bg-search">
					<span class="bg-search-icon" aria-hidden="true"><Search size={13} /></span>
					<input
						bind:this={searchInputEl}
						type="search"
						placeholder={tr(loc, 'Фильтр нагрузок…', 'Filter workloads…')}
						aria-label={tr(loc, 'Фильтр нагрузок', 'Filter workloads')}
						bind:value={query}
					/>
					{#if query}
						<button
							type="button"
							class="btn-ghost bg-search-clear"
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

				{#if visibleWorkloads.length === 0}
					<p class="muted bg-inline-note">{tr(loc, 'Совпадений не найдено.', 'No matching workloads.')}</p>
				{:else}
					<div class="bg-table-wrap">
						<table class="res-table bg-table">
							<thead>
								<tr>
									<th scope="col" aria-sort={ariaSort('name')}>
										<button type="button" class="sort-btn" onclick={() => toggleSort('name')}>
											{tr(loc, 'Нагрузка', 'Workload')}
											{#if sortKey === 'name'}
												{#if sortDir === 'asc'}<ArrowUp size={11} aria-hidden="true" />{:else}<ArrowDown size={11} aria-hidden="true" />{/if}
											{/if}
										</button>
									</th>
									<th scope="col" aria-sort={ariaSort('pods')}>
										<button type="button" class="sort-btn" onclick={() => toggleSort('pods')}>
											Pods
											{#if sortKey === 'pods'}
												{#if sortDir === 'asc'}<ArrowUp size={11} aria-hidden="true" />{:else}<ArrowDown size={11} aria-hidden="true" />{/if}
											{/if}
										</button>
									</th>
									<th scope="col" aria-sort={ariaSort('cpu')}>
										<button type="button" class="sort-btn" onclick={() => toggleSort('cpu')}>
											CPU req
											{#if sortKey === 'cpu'}
												{#if sortDir === 'asc'}<ArrowUp size={11} aria-hidden="true" />{:else}<ArrowDown size={11} aria-hidden="true" />{/if}
											{/if}
										</button>
									</th>
									<th scope="col" aria-sort={ariaSort('memory')}>
										<button type="button" class="sort-btn" onclick={() => toggleSort('memory')}>
											{tr(loc, 'Память req', 'Memory req')}
											{#if sortKey === 'memory'}
												{#if sortDir === 'asc'}<ArrowUp size={11} aria-hidden="true" />{:else}<ArrowDown size={11} aria-hidden="true" />{/if}
											{/if}
										</button>
									</th>
									<th scope="col" aria-sort={ariaSort('missing')}>
										<button type="button" class="sort-btn" onclick={() => toggleSort('missing')}>
											{tr(loc, 'Без req (CPU/RAM)', 'Missing (CPU/RAM)')}
											{#if sortKey === 'missing'}
												{#if sortDir === 'asc'}<ArrowUp size={11} aria-hidden="true" />{:else}<ArrowDown size={11} aria-hidden="true" />{/if}
											{/if}
										</button>
									</th>
								</tr>
							</thead>
							<tbody>
								{#each visibleWorkloads as w, idx (`${w.kind}:${w.name}:${idx}`)}
									{@const dup = duplicateWorkloadKeys.has(`${w.kind}\0${w.name}`)}
									{@const href = dup ? null : budgetWorkloadHref(clusterId, trimmedNs, w)}
									<tr>
										<td>
											<span class="bg-wl-kind">{w.kind}</span>
											{#if href}
												<a {href} class="bg-link mono">{w.name}</a>
											{:else}
												<span class="mono">{w.name}</span>
												{#if dup}
													<span class="bg-dup-note muted">
														{tr(loc, 'несколько владельцев', 'multiple owners')}
													</span>
												{/if}
											{/if}
										</td>
										<td class="mono tabular-num">{w.pods}</td>
										<td class="mono tabular-num">{formatCpuMilli(w.cpuMilli)}</td>
										<td class="mono tabular-num">{formatMemoryBytes(w.memoryBytes)}</td>
										<td class="mono tabular-num" class:tone-warn={w.missingCPU > 0 || w.missingMemory > 0}>
											{w.missingCPU} / {w.missingMemory}
										</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
			{/if}
		</section>
	{/if}
</div>

<style>
	.bg-page {
		container-type: inline-size;
		container-name: budget;
		padding: 14px 16px 28px;
		gap: 14px;
	}

	.bg-header {
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border);
	}

	.bg-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.bg-scope {
		font-size: 12px;
		color: var(--text-muted);
	}

	.bg-notice {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		padding: 5px 0 5px 10px;
		font-size: 12px;
		border-left: 2px solid var(--border);
		overflow-wrap: anywhere;
	}

	.bg-notice p { margin: 0; }
	.bg-notice-warn { border-left-color: var(--status-warn); color: var(--status-warn); }
	.bg-notice-error { border-left-color: var(--status-error); color: var(--status-error); }

	.bg-picker {
		display: flex;
		flex-direction: column;
		gap: 8px;
		max-width: 520px;
	}

	.bg-picker-form {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}

	.bg-ns-input {
		height: 30px;
		padding: 0 8px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-bright);
		min-width: 200px;
	}

	.bg-ns-chips {
		display: flex;
		gap: 4px;
		flex-wrap: wrap;
	}

	.bg-ns-chip {
		padding: 3px 8px;
		background: transparent;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		font-size: 11.5px;
		cursor: pointer;
	}

	.bg-ns-chip:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.bg-section {
		display: flex;
		flex-direction: column;
		gap: 6px;
		min-width: 0;
		border-top: 1px solid var(--border-subtle);
		padding-top: 10px;
	}

	.bg-section:first-of-type {
		border-top: 0;
		padding-top: 0;
	}

	.bg-section-head {
		display: flex;
		align-items: baseline;
		gap: 8px;
		flex-wrap: wrap;
	}

	.bg-section-title {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.bg-status-text {
		font-size: 11.5px;
	}

	.bg-inline-note {
		margin: 0;
		font-size: 12px;
		line-height: 1.4;
	}

	.bg-quota-list {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.bg-quota-card {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.bg-quota-head {
		display: flex;
		align-items: baseline;
		gap: 10px;
		flex-wrap: wrap;
	}

	.bg-quota-name {
		font-weight: 600;
		color: var(--text-bright);
	}

	.bg-quota-scopes {
		font-size: 11.5px;
	}

	.bg-search {
		max-width: 320px;
		gap: 6px;
	}

	.bg-search-icon {
		display: inline-flex;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.bg-search-clear {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		padding: 0;
		cursor: pointer;
	}

	.bg-table-wrap {
		width: 100%;
		overflow-x: auto;
	}

	.bg-table {
		width: 100%;
		border-collapse: collapse;
	}

	.bg-table th {
		position: static;
		background: transparent;
		color: var(--text-muted);
		border-top: 1px solid var(--border);
		border-bottom: 1px solid var(--border);
		padding: 6px 8px;
		text-align: left;
		white-space: nowrap;
		font-weight: 500;
	}

	.bg-table td {
		padding: 5px 8px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.sort-btn {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		padding: 0;
		background: transparent;
		border: 0;
		color: inherit;
		font: inherit;
		cursor: pointer;
	}

	.sort-btn:hover { color: var(--text-bright); }
	.sort-btn:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 2px; border-radius: var(--radius-xs); }

	.bg-wl-kind {
		font-size: 11px;
		color: var(--text-dim);
		margin-right: 5px;
	}

	.bg-dup-note {
		margin-left: 6px;
		font-size: 11px;
	}

	.bg-link {
		color: var(--text-bright);
		text-decoration: none;
		overflow-wrap: anywhere;
	}

	.bg-link:hover { text-decoration: underline; text-underline-offset: 2px; }
	.bg-link:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 2px; border-radius: var(--radius-xs); }

	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.col-muted { color: var(--text-muted); }
	.tone-warn { color: var(--status-warn); }
	.tone-error { color: var(--status-error); }
</style>
