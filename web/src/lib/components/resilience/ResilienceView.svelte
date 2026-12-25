<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, RefreshCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		getResilience,
		isValidReliabilityNamespace,
		reliabilityErrorMessage,
		RESILIENCE_SOURCE_KEYS,
		type ReliabilitySource,
		type ResilienceItem,
		type ResilienceSnapshot
	} from '$lib/api/resilience';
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
	let hasConcreteNs = $derived(isValidReliabilityNamespace(trimmedNs));
	let scopeKey = $derived(JSON.stringify([clusterId, trimmedNs]));

	let snapshot = $state<ResilienceSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(
		rawError ? reliabilityErrorMessage(rawError, { ru: 'устойчивость', en: 'resilience' }, loc) : ''
	);

	let query = $state('');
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
	let degraded = $derived.by(() => {
		if (!snapshot) return [];
		return RESILIENCE_SOURCE_KEYS.filter((k) => snapshot!.sources[k] !== 'ok').map((k) => ({
			key: k,
			status: snapshot!.sources[k]
		}));
	});
	let allUnreadable = $derived(
		Boolean(snapshot && snapshot.sources.deployments !== 'ok' && snapshot.sources.statefulsets !== 'ok')
	);
	let duplicateKeys = $derived.by(() => {
		const counts = new Map<string, number>();
		if (snapshot) {
			for (const item of snapshot.items) {
				const k = `${item.kind}\0${item.name}`;
				counts.set(k, (counts.get(k) ?? 0) + 1);
			}
		}
		const dups = new Set<string>();
		for (const [k, n] of counts) if (n > 1) dups.add(k);
		return dups;
	});
	let visibleItems = $derived.by(() => {
		if (!snapshot) return [];
		const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
		const filtered = snapshot.items.filter((item) => {
			if (tokens.length === 0) return true;
			const hay = [
				item.kind,
				item.name,
				...item.missingReadiness,
				...item.pods.map((p) => `${p.name} ${p.nodeName}`)
			]
				.join(' ')
				.toLowerCase();
			return tokens.every((tok) => hay.includes(tok));
		});
		return [...filtered].sort((a, b) => {
			const k = a.kind.localeCompare(b.kind);
			return k !== 0 ? k : a.name.localeCompare(b.name);
		});
	});

	function colocatedNodes(item: ResilienceItem): string[] {
		const counts = new Map<string, number>();
		for (const p of item.pods) {
			if (!p.nodeName) continue;
			counts.set(p.nodeName, (counts.get(p.nodeName) ?? 0) + 1);
		}
		return [...counts.entries()].filter(([, n]) => n >= 2).map(([node]) => node);
	}

	function unscheduledCount(item: ResilienceItem): number {
		return item.pods.filter((p) => !p.nodeName).length;
	}

	function scheduledCount(item: ResilienceItem): number {
		return item.pods.filter((p) => Boolean(p.nodeName)).length;
	}

	function observedReadyCount(item: ResilienceItem): number {
		return item.pods.filter((p) => p.ready).length;
	}

	function placementUnknownSources(item: ResilienceItem, snap: ResilienceSnapshot): string[] {
		const reasons: string[] = [];
		if (snap.sources.pods !== 'ok') {
			reasons.push(`pods: ${sourceStatusLabel(snap.sources.pods)}`);
		}
		if (item.kind === 'Deployment' && snap.sources.replicasets !== 'ok') {
			reasons.push(`replicaSets: ${sourceStatusLabel(snap.sources.replicasets)}`);
		}
		return reasons;
	}

	function sourceStatusLabel(status: ReliabilitySource): string {
		if (status === 'forbidden') return tr(loc, 'нет прав', 'forbidden');
		if (status === 'unavailable') return tr(loc, 'недоступно', 'unavailable');
		if (status === 'limit') return tr(loc, 'лимит', 'limit');
		return 'ok';
	}

	function formatTime(ms: number): string {
		if (!Number.isFinite(ms) || ms <= 0) return '—';
		try {
			return new Date(ms).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit',
				hour12: false
			});
		} catch {
			return '—';
		}
	}

	function abortFetch() {
		reqGen += 1;
		reqController?.abort();
		reqController = null;
		loading = false;
	}

	async function loadNamespaces(cId: string) {
		const gen = ++nsGen;
		nsController?.abort();
		const ac = new AbortController();
		nsController = ac;
		try {
			const res = await api.getAllResources(cId, 'namespaces', '_cluster', ac.signal);
			if (unmounted || gen !== nsGen || ac.signal.aborted) return;
			availableNamespacesStore.set(
				Array.from(new Set(res.items.map((i) => i.metadata?.name?.trim() || '').filter(Boolean))).sort((a, b) =>
					a.localeCompare(b)
				)
			);
			namespacesForbiddenStore.set(false);
		} catch (err) {
			if (unmounted || gen !== nsGen || ac.signal.aborted) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(err instanceof ApiClientError && err.status === 403);
		} finally {
			if (nsController === ac) nsController = null;
		}
	}

	async function fetchData(cId: string, ns: string, expectedScope: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;
		try {
			const data = await getResilience(cId, ns, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			snapshot = data;
		} catch (err) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (err instanceof ApiClientError && (err.status === 401 || err.status === 403)) {
				snapshot = null;
			}
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function navigateNs(nextNs: string) {
		if (!clusterId || !isValidReliabilityNamespace(nextNs)) {
			manualNsError = tr(loc, 'Введите корректное DNS-1123 имя namespace.', 'Enter a valid DNS-1123 namespace name.');
			return;
		}
		manualNsError = '';
		void goto(`/c/${encodeURIComponent(clusterId)}/resilience?ns=${encodeURIComponent(nextNs)}`, {
			replace: false,
			reset: false
		});
	}

	function refresh() {
		if (!clusterId || !hasConcreteNs || loading) return;
		void fetchData(clusterId, trimmedNs, scopeKey);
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
		void fetchData(cId, ns, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nsGen += 1;
		nsController?.abort();
		nsController = null;
	});
</script>

<div class="clusters-scroll rl-page">
	<header class="page-header-row rl-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Устойчивость', 'Resilience')}</h1>
			{#if snapshot}
				<span class="page-count-badge tabular-num">
					{#if allUnreadable && snapshot.items.length === 0}—{:else}{visibleItems.length}/{snapshot.items.length}{/if}
				</span>
			{/if}
			{#if hasConcreteNs}<span class="muted mono">{trimmedNs}</span>{/if}
			{#if snapshot}<span class="muted tabular-num">{formatTime(snapshot.asOf)}</span>{/if}
		</div>
		<button type="button" class="hdr-btn hdr-btn-quiet" disabled={loading || !hasConcreteNs} aria-label={tr(loc, 'Обновить устойчивость', 'Refresh resilience')} onclick={refresh}>
			<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
			<span>{t(loc, 'refresh')}</span>
		</button>
	</header>

	{#if !hasConcreteNs}
		<section class="rl-picker">
			<h2 class="rl-section-title">{tr(loc, 'Выберите один namespace', 'Select a single namespace')}</h2>
			<p class="muted rl-note">
				{tr(loc, 'Анализируются Deployment и StatefulSet: desired=1, колокация реплик на узле и отсутствие readinessProbe.', 'Checks Deployments and StatefulSets for desired=1, colocated replicas, and missing readinessProbe.')}
			</p>
			<form class="rl-form" onsubmit={(e) => { e.preventDefault(); navigateNs(manualNs.trim()); }}>
				<input type="text" class="rl-input mono" list="resilience-ns-list" bind:value={manualNs} placeholder={tr(loc, 'Например, apps', 'e.g. apps')} aria-label="Namespace" />
				<datalist id="resilience-ns-list">
					{#each nsSuggestions as item (item)}<option value={item}></option>{/each}
				</datalist>
				<button type="submit" class="btn btn-sm">{tr(loc, 'Открыть', 'Open')}</button>
			</form>
			{#if manualNsError}<p class="tone-error rl-note" role="alert">{manualNsError}</p>{/if}
		</section>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status"><div class="loading-spinner"></div><p class="empty-state-desc">{tr(loc, 'Загрузка…', 'Loading…')}</p></div>
	{:else if errorMessage && !snapshot}
		<div class="rl-notice rl-notice-error" role="alert"><p>{errorMessage}</p><button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button></div>
	{:else if snapshot}
		{#if errorMessage}<div class="rl-notice rl-notice-error" role="alert">{errorMessage}</div>{/if}
		{#if degraded.length > 0}
			<div class="rl-notice rl-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>{tr(loc, 'Неполные источники:', 'Incomplete sources:')} {degraded.map((d) => `${d.key} (${sourceStatusLabel(d.status)})`).join(', ')}.</span>
			</div>
		{/if}

		{#if snapshot.items.length === 0}
			<div class="rl-empty" role="status">
				{#if allUnreadable || degraded.length > 0}
					<p class="rl-section-title">{tr(loc, 'Полная проверка недоступна', 'Full check unavailable')}</p>
					<p class="muted">{tr(loc, 'Часть источников недоступна — отсутствие рисков не подтверждено.', 'Some sources are unreadable — absence of risks is not confirmed.')}</p>
				{:else}
					<p class="rl-section-title">{tr(loc, 'Deployment и StatefulSet не найдены', 'No Deployments or StatefulSets found')}</p>
				{/if}
			</div>
		{:else}
			<div class="search-filter-box rl-search">
				<span class="rl-search-icon" aria-hidden="true"><Search size={13} /></span>
				<input bind:this={searchInputEl} type="search" placeholder={tr(loc, 'Имя, контейнер или узел…', 'Name, container, or node…')} aria-label={tr(loc, 'Фильтр нагрузок', 'Filter workloads')} bind:value={query} />
				{#if query}
					<button type="button" class="btn-ghost rl-search-clear" aria-label={t(loc, 'clearFilter')} onclick={() => { query = ''; searchInputEl?.focus(); }}><X size={12} aria-hidden="true" /></button>
				{/if}
			</div>

			{#if visibleItems.length === 0}
				<p class="muted rl-note">{tr(loc, 'Совпадений не найдено.', 'No matching workloads.')}</p>
			{:else}
				<div class="rl-table-wrap">
					<table class="res-table rl-table">
						<thead>
							<tr>
								<th scope="col">{tr(loc, 'Нагрузка', 'Workload')}</th>
								<th scope="col">{tr(loc, 'Готовность', 'Ready')}</th>
								<th scope="col">{tr(loc, 'Факторы риска', 'Risk factors')}</th>
								<th scope="col">Pods</th>
							</tr>
						</thead>
						<tbody>
							{#each visibleItems as item, idx (`${item.kind}:${item.name}:${idx}`)}
								{@const dup = duplicateKeys.has(`${item.kind}\0${item.name}`)}
								{@const plural = item.kind === 'Deployment' ? 'deployments' : 'statefulsets'}
								{@const colocs = colocatedNodes(item)}
								{@const unsched = unscheduledCount(item)}
								{@const sched = scheduledCount(item)}
								{@const obsReady = observedReadyCount(item)}
								{@const unknownReasons = placementUnknownSources(item, snapshot)}
								{@const incompletePods = unknownReasons.length === 0 && item.pods.length < item.desired}
								<tr>
									<td>
										<span class="rl-kind">{item.kind}</span>
										{#if dup}
											<span class="mono">{item.name}</span>
										{:else}
											<a href={`/c/${encodeURIComponent(clusterId)}/resources/${plural}/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(item.name)}`} class="rl-link mono">{item.name}</a>
										{/if}
									</td>
									<td class="mono tabular-num" class:tone-error={item.desired > 0 && item.ready < item.desired} class:muted={item.desired === 0}>
										{item.ready}/{item.desired}
									</td>
									<td class="rl-risks">
										{#if item.desired === 0}
											<span class="muted">{tr(loc, 'Масштабирован до 0', 'Scaled to 0')}</span>
										{:else}
											{#if item.desired === 1}<span class="tone-warn">{tr(loc, 'Одна реплика (desired=1)', 'Single replica (desired=1)')}</span>{/if}
											{#if item.ready < item.desired}<span class="tone-error">{tr(loc, 'Не все реплики готовы', 'Degraded readiness')}</span>{/if}
											{#if unknownReasons.length > 0}
												<span class="tone-warn">{tr(loc, `Размещение неизвестно (${unknownReasons.join(', ')})`, `Placement unknown (${unknownReasons.join(', ')})`)}</span>
											{:else}
												{#if incompletePods}
													<span class="tone-warn">{tr(loc, `Неполные наблюдения: ${item.pods.length} из ${item.desired} Pod`, `Incomplete observations: observed ${item.pods.length} of ${item.desired} Pods`)}</span>
												{:else if obsReady < item.desired && item.ready >= item.desired}
													<span class="tone-warn">{tr(loc, `Наблюдается готовых Pod меньше desired (${obsReady}/${item.desired})`, `Observed ready Pods below desired (${obsReady}/${item.desired})`)}</span>
												{/if}
												{#if colocs.length > 0}<span class="tone-warn">{tr(loc, `Реплики на одном узле: ${colocs.join(', ')}`, `Colocated: ${colocs.join(', ')}`)}</span>{/if}
												{#if unsched > 0}<span class="tone-warn">{tr(loc, `Без узла: ${unsched}`, `Unscheduled: ${unsched}`)}</span>{/if}
											{/if}
											{#if item.missingReadiness.length > 0}
												<span class="tone-warn mono">{tr(loc, `Нет readinessProbe: ${item.missingReadiness.join(', ')}`, `No readinessProbe: ${item.missingReadiness.join(', ')}`)}</span>
											{/if}
											{#if item.desired > 1 && item.ready >= item.desired && unknownReasons.length === 0 && item.pods.length >= item.desired && sched >= item.desired && obsReady >= item.desired && colocs.length === 0 && unsched === 0 && item.missingReadiness.length === 0 && degraded.length === 0}
												<span class="tone-running">{tr(loc, 'Явных рисков не найдено', 'No listed risks')}</span>
											{/if}
										{/if}
									</td>
									<td>
										{#if unknownReasons.length > 0}
											<span class="muted">—</span>
										{:else if item.pods.length === 0}
											<span class="muted">0</span>
										{:else}
											<ul class="rl-pods mono">
												{#each item.pods as pod (pod.name)}
													<li>
														<a href={`/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(pod.name)}`} class="rl-link" class:tone-warn={!pod.ready}>{pod.name}</a>
														{#if pod.nodeName}
															<span class="muted"> @ </span><a href={`/c/${encodeURIComponent(clusterId)}/resources/nodes/_cluster/${encodeURIComponent(pod.nodeName)}`} class="rl-link muted">{pod.nodeName}</a>
														{:else}
															<span class="tone-warn"> ({tr(loc, 'без узла', 'unscheduled')})</span>
														{/if}
													</li>
												{/each}
											</ul>
										{/if}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{/if}
	{/if}
</div>

<style>
	.rl-page { padding: 14px 16px 28px; gap: 12px; }
	.rl-header { padding-bottom: 10px; border-bottom: 1px solid var(--border); }
	.rl-notice { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; padding: 5px 0 5px 10px; font-size: 12px; border-left: 2px solid var(--border); }
	.rl-notice p { margin: 0; }
	.rl-notice-warn { border-left-color: var(--status-warn); color: var(--status-warn); }
	.rl-notice-error { border-left-color: var(--status-error); color: var(--status-error); }
	.rl-picker { display: flex; flex-direction: column; gap: 8px; max-width: 540px; }
	.rl-form { display: flex; gap: 8px; flex-wrap: wrap; }
	.rl-input { height: 30px; padding: 0 8px; background: var(--bg-card); border: 1px solid var(--border); border-radius: var(--radius-sm); color: var(--text-bright); min-width: 200px; }
	.rl-section-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.rl-note { margin: 0; font-size: 12px; line-height: 1.4; }
	.rl-empty { padding: 16px 0; border-top: 1px solid var(--border-subtle); display: flex; flex-direction: column; gap: 4px; }
	.rl-search { max-width: 340px; gap: 6px; }
	.rl-search-icon { display: inline-flex; color: var(--text-dim); flex-shrink: 0; }
	.rl-search-clear { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; padding: 0; cursor: pointer; }
	.rl-table-wrap { width: 100%; overflow-x: auto; }
	.rl-table { width: 100%; border-collapse: collapse; }
	.rl-table th { position: static; background: transparent; color: var(--text-muted); border-top: 1px solid var(--border); border-bottom: 1px solid var(--border); padding: 6px 8px; text-align: left; font-weight: 500; white-space: nowrap; }
	.rl-table td { padding: 6px 8px; border-bottom: 1px solid var(--border-subtle); vertical-align: top; }
	.rl-kind { font-size: 11px; color: var(--text-dim); margin-right: 5px; }
	.rl-risks { display: flex; flex-direction: column; gap: 2px; font-size: 12px; }
	.rl-pods { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 2px; font-size: 11.5px; }
	.rl-link { color: var(--text-bright); text-decoration: none; overflow-wrap: anywhere; }
	.rl-link:hover { text-decoration: underline; }
	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.tone-running { color: var(--status-running); }
	.tone-warn { color: var(--status-warn); }
	.tone-error { color: var(--status-error); }
</style>
