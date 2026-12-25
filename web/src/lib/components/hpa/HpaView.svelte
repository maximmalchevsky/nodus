<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, RefreshCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import { getHpa, hpaErrorMessage, isValidHpaNamespace, type HpaItem, type HpaSnapshot } from '$lib/api/hpa';
	import type { ResourceKind } from '$lib/api/types';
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
	let hasConcreteNs = $derived(isValidHpaNamespace(trimmedNs));
	let scopeKey = $derived(JSON.stringify([clusterId, trimmedNs]));

	let snapshot = $state<HpaSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? hpaErrorMessage(rawError, loc) : '');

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

	const TARGET_MAP: Record<string, ResourceKind> = {
		Deployment: 'deployments',
		StatefulSet: 'statefulsets',
		ReplicaSet: 'replicasets',
		ReplicationController: 'pods'
	};

	let nsSuggestions = $derived($availableNamespacesStore);
	let hpasReadable = $derived(Boolean(snapshot && snapshot.sources.hpas === 'ok'));
	let visibleItems = $derived.by(() => {
		if (!snapshot) return [];
		const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
		const list = snapshot.items.filter((item) => {
			if (tokens.length === 0) return true;
			const hay = [
				item.name,
				item.targetKind,
				item.targetName,
				...item.metrics.map((m) => `${m.type} ${m.name} ${m.container}`),
				...item.conditions.map((c) => `${c.type} ${c.reason}`)
			]
				.join(' ')
				.toLowerCase();
			return tokens.every((tok) => hay.includes(tok));
		});
		return [...list].sort((a, b) => a.name.localeCompare(b.name));
	});

	function targetHref(item: HpaItem, ns: string): string | null {
		const mapped = TARGET_MAP[item.targetKind];
		if (!mapped || mapped === 'pods' || !item.targetName) return null;
		return `/c/${encodeURIComponent(clusterId)}/resources/${mapped}/${encodeURIComponent(ns)}/${encodeURIComponent(item.targetName)}`;
	}

	function sourceStatusLabel(status: string): string {
		if (status === 'forbidden') return tr(loc, 'нет прав', 'forbidden');
		if (status === 'unavailable') return tr(loc, 'недоступно', 'unavailable');
		if (status === 'limit') return tr(loc, 'лимит', 'limit');
		return 'ok';
	}

	function formatTime(ms: number): string {
		if (!Number.isFinite(ms) || ms <= 0) return '—';
		try {
			return new Date(ms).toLocaleString(loc === 'en' ? 'en-US' : 'ru-RU', {
				month: '2-digit',
				day: '2-digit',
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit',
				hour12: false
			});
		} catch {
			return '—';
		}
	}

	function hasMissingMetric(item: HpaItem): boolean {
		return (
			item.metrics.length === 0 ||
			item.metrics.some((m) => m.current.trim() === '') ||
			item.conditions.some(
				(c) =>
					c.type === 'ScalingActive' &&
					c.status === 'False' &&
					/(Metric|FailedGet)/i.test(c.reason)
			)
		);
	}

	function isScalingInactive(item: HpaItem): boolean {
		return (
			!hasMissingMetric(item) &&
			item.conditions.some((c) => c.type === 'ScalingActive' && c.status === 'False')
		);
	}

	function isScalingLimited(item: HpaItem): boolean {
		return item.conditions.some((c) => c.type === 'ScalingLimited' && c.status === 'True');
	}

	function isAtMaxReplicas(item: HpaItem): boolean {
		return (
			!isScalingLimited(item) &&
			item.max > 0 &&
			item.current >= item.max &&
			item.desired >= item.max
		);
	}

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

	async function fetchHpa(cId: string, ns: string, expectedScope: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;
		try {
			const data = await getHpa(cId, ns, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			snapshot = data;
		} catch (err: unknown) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (isAuthError(err)) snapshot = null;
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function navigateNs(nextNs: string) {
		if (!clusterId || !isValidHpaNamespace(nextNs)) {
			manualNsError = tr(loc, 'Введите корректное DNS-1123 имя namespace.', 'Enter a valid DNS-1123 namespace name.');
			return;
		}
		manualNsError = '';
		void goto(`/c/${encodeURIComponent(clusterId)}/hpa?ns=${encodeURIComponent(nextNs)}`, {
			replace: false,
			reset: false
		});
	}

	function refresh() {
		if (!clusterId || !hasConcreteNs || loading) return;
		void fetchHpa(clusterId, trimmedNs, scopeKey);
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
		void fetchHpa(cId, ns, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nsGen += 1;
		nsController?.abort();
		nsController = null;
	});
</script>

<div class="clusters-scroll hpa-page">
	<header class="page-header-row hpa-header">
		<div class="page-title-wrap">
			<h1 class="page-title">HPA</h1>
			{#if snapshot}
				<span class="page-count-badge tabular-num">
					{#if !hpasReadable && snapshot.items.length === 0}
						—
					{:else}
						{query.trim() ? `${visibleItems.length}/${snapshot.items.length}` : snapshot.items.length}
					{/if}
				</span>
			{/if}
			{#if hasConcreteNs}
				<span class="hpa-scope mono">{trimmedNs}</span>
			{/if}
			{#if snapshot}
				<span class="muted tabular-num">{formatTime(snapshot.asOf)}</span>
			{/if}
		</div>
		<button
			type="button"
			class="hdr-btn hdr-btn-quiet"
			disabled={loading || !hasConcreteNs}
			aria-label={tr(loc, 'Обновить HPA', 'Refresh HPA')}
			onclick={refresh}
		>
			<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
			<span>{t(loc, 'refresh')}</span>
		</button>
	</header>

	{#if !hasConcreteNs}
		<section class="hpa-picker" aria-label={tr(loc, 'Выбор namespace', 'Select namespace')}>
			<h2 class="hpa-section-title">{tr(loc, 'Выберите один namespace', 'Select a single namespace')}</h2>
			<p class="muted hpa-note">
				{tr(
					loc,
					'Показываются только фактические параметры и состояния HorizontalPodAutoscaler (autoscaling/v2).',
					'Shows observed HorizontalPodAutoscaler (autoscaling/v2) facts and conditions only.'
				)}
			</p>
			<form class="hpa-form" onsubmit={(e) => { e.preventDefault(); navigateNs(manualNs.trim()); }}>
				<input
					type="text"
					class="hpa-input mono"
					list="hpa-ns-list"
					bind:value={manualNs}
					placeholder={tr(loc, 'Например, apps', 'e.g. apps')}
					aria-label="Namespace"
				/>
				<datalist id="hpa-ns-list">
					{#each nsSuggestions as item (item)}<option value={item}></option>{/each}
				</datalist>
				<button type="submit" class="btn btn-sm">{tr(loc, 'Открыть', 'Open')}</button>
			</form>
			{#if manualNsError}
				<p class="tone-error hpa-note" role="alert">{manualNsError}</p>
			{/if}
		</section>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Загрузка HPA…', 'Loading HPAs…')}</p>
		</div>
	{:else if errorMessage && !snapshot}
		<div class="hpa-notice hpa-notice-error" role="alert">
			<p>{errorMessage}</p>
			<button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button>
		</div>
	{:else if snapshot}
		{#if errorMessage}
			<div class="hpa-notice hpa-notice-error" role="alert">{errorMessage}</div>
		{/if}

		{#if !hpasReadable}
			<div class="hpa-notice hpa-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>
					{tr(
						loc,
						`Источник HPA: ${sourceStatusLabel(snapshot.sources.hpas)}. Данные неизвестны.`,
						`HPA source: ${sourceStatusLabel(snapshot.sources.hpas)}. Autoscaler status is unknown.`
					)}
				</span>
			</div>
		{:else if snapshot.items.length === 0}
			<div class="hpa-empty" role="status">
				<p class="hpa-section-title">{tr(loc, 'HPA в этом namespace не найдены', 'No HPAs found in this namespace')}</p>
			</div>
		{:else}
			<p class="muted hpa-note">
				{tr(
					loc,
					'Факты autoscaling/v2: отсутствие метрик отделено от ScalingLimited и числа реплик.',
					'Observed autoscaling/v2 facts: missing metrics are distinct from ScalingLimited and replica counts.'
				)}
			</p>
			<div class="search-filter-box hpa-search">
				<span class="hpa-search-icon" aria-hidden="true"><Search size={13} /></span>
				<input
					bind:this={searchInputEl}
					type="search"
					placeholder={tr(loc, 'Имя HPA, цель или метрика…', 'HPA name, target, or metric…')}
					aria-label={tr(loc, 'Фильтр HPA', 'Filter HPAs')}
					bind:value={query}
				/>
				{#if query}
					<button
						type="button"
						class="btn-ghost hpa-search-clear"
						aria-label={t(loc, 'clearFilter')}
						onclick={() => { query = ''; searchInputEl?.focus(); }}
					>
						<X size={12} aria-hidden="true" />
					</button>
				{/if}
			</div>

			{#if visibleItems.length === 0}
				<p class="muted hpa-note">{tr(loc, 'Совпадений не найдено.', 'No matching HPAs.')}</p>
			{:else}
				<div class="hpa-list">
					{#each visibleItems as item (item.name)}
						{@const tHref = targetHref(item, snapshot.namespace)}
						{@const noMetric = hasMissingMetric(item)}
						{@const inactive = isScalingInactive(item)}
						{@const limited = isScalingLimited(item)}
						{@const atMax = isAtMaxReplicas(item)}
						<article class="hpa-item">
							<div class="hpa-item-head">
								<div class="hpa-item-title">
									<span class="mono hpa-name">{item.name}</span>
									<span class="muted">→</span>
									<span class="hpa-target-kind">{item.targetKind || '—'}</span>
									{#if tHref}
										<a href={tHref} class="hpa-link mono">{item.targetName}</a>
									{:else}
										<span class="mono">{item.targetName || '—'}</span>
									{/if}
								</div>
								<div class="hpa-flags">
									{#if noMetric}
										<span class="tone-warn">{tr(loc, 'Нет данных метрики', 'No observed metric')}</span>
									{:else if inactive}
										<span class="muted">{tr(loc, 'Масштабирование выключено', 'Scaling inactive')}</span>
									{/if}
									{#if limited}
										<span class="tone-error">{tr(loc, 'Ограничено (ScalingLimited)', 'Scaling limited')}</span>
									{:else if atMax}
										<span class="muted">{tr(loc, 'На максимуме (max)', 'At max replicas')}</span>
									{/if}
								</div>
							</div>

							<dl class="hpa-kv mono tabular-num">
								<div>
									<dt>{tr(loc, 'Реплики (тек. / жел.)', 'Replicas (cur / des)')}</dt>
									<dd>{item.current} / {item.desired}</dd>
								</div>
								<div>
									<dt>Min / Max</dt>
									<dd>{item.min} / {item.max}</dd>
								</div>
								<div>
									<dt>{tr(loc, 'Последнее изменение', 'Last scale')}</dt>
									<dd>{formatTime(item.lastScaleAt)}</dd>
								</div>
							</dl>

							{#if item.metrics.length > 0}
								<div class="hpa-table-wrap">
									<table class="res-table hpa-table">
										<thead>
											<tr>
												<th scope="col">{tr(loc, 'Тип', 'Type')}</th>
												<th scope="col">{tr(loc, 'Метрика', 'Metric')}</th>
												<th scope="col">{tr(loc, 'Контейнер', 'Container')}</th>
												<th scope="col">{tr(loc, 'Единица', 'Unit')}</th>
												<th scope="col">{tr(loc, 'Текущее', 'Current')}</th>
												<th scope="col">{tr(loc, 'Цель', 'Target')}</th>
											</tr>
										</thead>
										<tbody>
											{#each item.metrics as m, idx (`${m.type}:${m.name}:${m.container}:${idx}`)}
												<tr>
													<td class="mono col-muted">{m.type || '—'}</td>
													<td class="mono">{m.name || '—'}</td>
													<td class="mono col-muted">{m.container || '—'}</td>
													<td class="mono col-muted">{m.unit || '—'}</td>
													<td class="mono tabular-num" class:tone-warn={!m.current}>
														{m.current || tr(loc, 'нет данных', 'no data')}
													</td>
													<td class="mono tabular-num">{m.target || '—'}</td>
												</tr>
											{/each}
										</tbody>
									</table>
								</div>
							{/if}

							{#if item.conditions.length > 0}
								<ul class="hpa-conds">
									{#each item.conditions as c (`${c.type}:${c.status}:${c.reason}`)}
										<li class="mono">
											<span>{c.type}</span>=<span class={c.status === 'False' && c.type === 'ScalingActive' ? 'tone-warn' : c.status === 'True' && c.type === 'ScalingLimited' ? 'tone-error' : ''}>{c.status}</span>
											{#if c.reason}<span class="muted"> ({c.reason})</span>{/if}
										</li>
									{/each}
								</ul>
							{/if}
						</article>
					{/each}
				</div>
			{/if}
		{/if}
	{/if}
</div>

<style>
	.hpa-page { padding: 14px 16px 28px; gap: 12px; }
	.hpa-header { padding-bottom: 10px; border-bottom: 1px solid var(--border); }
	.hpa-scope { font-size: 12px; color: var(--text-muted); }
	.hpa-notice { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; padding: 5px 0 5px 10px; font-size: 12px; border-left: 2px solid var(--border); }
	.hpa-notice p { margin: 0; }
	.hpa-notice-warn { border-left-color: var(--status-warn); color: var(--status-warn); }
	.hpa-notice-error { border-left-color: var(--status-error); color: var(--status-error); }
	.hpa-picker { display: flex; flex-direction: column; gap: 8px; max-width: 520px; }
	.hpa-form { display: flex; gap: 8px; flex-wrap: wrap; }
	.hpa-input { height: 30px; padding: 0 8px; background: var(--bg-card); border: 1px solid var(--border); border-radius: var(--radius-sm); color: var(--text-bright); min-width: 200px; }
	.hpa-section-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.hpa-note { margin: 0; font-size: 12px; line-height: 1.4; }
	.hpa-empty { padding: 16px 0; border-top: 1px solid var(--border-subtle); }
	.hpa-search { max-width: 340px; gap: 6px; }
	.hpa-search-icon { display: inline-flex; color: var(--text-dim); flex-shrink: 0; }
	.hpa-search-clear { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; padding: 0; cursor: pointer; }
	.hpa-list { display: flex; flex-direction: column; gap: 12px; }
	.hpa-item { border-top: 1px solid var(--border); padding-top: 10px; display: flex; flex-direction: column; gap: 8px; }
	.hpa-item-head { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
	.hpa-item-title { display: flex; align-items: baseline; gap: 6px; flex-wrap: wrap; }
	.hpa-name { font-weight: 600; color: var(--text-bright); }
	.hpa-target-kind { font-size: 11px; color: var(--text-dim); }
	.hpa-flags { display: flex; gap: 10px; font-size: 12px; font-weight: 500; flex-wrap: wrap; }
	.hpa-kv { margin: 0; display: flex; gap: 18px; flex-wrap: wrap; font-size: 12px; }
	.hpa-kv dt { font-family: var(--font-sans); font-size: 11px; color: var(--text-dim); }
	.hpa-kv dd { margin: 0; color: var(--text-bright); }
	.hpa-table-wrap { width: 100%; overflow-x: auto; }
	.hpa-table { width: 100%; border-collapse: collapse; }
	.hpa-table th { position: static; background: transparent; color: var(--text-muted); border-top: 1px solid var(--border-subtle); border-bottom: 1px solid var(--border); padding: 5px 8px; text-align: left; font-weight: 500; }
	.hpa-table td { padding: 4px 8px; border-bottom: 1px solid var(--border-subtle); }
	.hpa-conds { margin: 0; padding: 0; list-style: none; display: flex; gap: 12px; flex-wrap: wrap; font-size: 12px; }
	.hpa-link { color: var(--text-bright); text-decoration: none; }
	.hpa-link:hover { text-decoration: underline; }
	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.col-muted { color: var(--text-muted); }
	.tone-warn { color: var(--status-warn); }
	.tone-error { color: var(--status-error); }
</style>
