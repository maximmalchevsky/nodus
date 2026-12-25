<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, RefreshCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		getUsage,
		isValidUsageKind,
		isValidUsageNamespace,
		USAGE_SOURCE_KEYS,
		USAGE_TARGET_KINDS,
		usageErrorMessage,
		type UsageSnapshot,
		type UsageTargetKind
	} from '$lib/api/usage';
	import {
		degradedUsageSources,
		filterUsageEntries,
		formatUsageTime,
		usageEntryHref,
		usageSourceKeyLabel,
		usageSourceStatusLabel,
		usageTargetHref,
		usageTargetKindLabel
	} from '$lib/resources/usageModel';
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
		kind: string;
		name: string;
	}

	let { clusterId, namespace, kind, name }: Props = $props();
	let loc = $derived($localeStore);

	let trimmedNs = $derived(namespace.trim());
	let trimmedKind = $derived(kind.trim());
	let trimmedName = $derived(name.trim());
	let hasValidTarget = $derived(
		isValidUsageNamespace(trimmedNs) && isValidUsageKind(trimmedKind) && trimmedName.length > 0
	);
	let scopeKey = $derived(JSON.stringify([clusterId, trimmedNs, trimmedKind, trimmedName]));

	let snapshot = $state<UsageSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? usageErrorMessage(rawError, loc) : '');

	let query = $state('');
	let formNs = $state('');
	let formKind = $state<UsageTargetKind>('configmaps');
	let formName = $state('');
	let formError = $state('');
	let searchInputEl = $state<HTMLInputElement | null>(null);

	let reqController: AbortController | null = null;
	let reqGen = 0;
	let nsController: AbortController | null = null;
	let nsGen = 0;
	let loadedNsClusterId = '';
	let loadedScopeKey = '';
	let unmounted = false;

	let nsSuggestions = $derived($availableNamespacesStore);
	let degraded = $derived(snapshot ? degradedUsageSources(snapshot.sources) : []);
	let allSourcesUnreadable = $derived(
		Boolean(snapshot && USAGE_SOURCE_KEYS.every((k) => snapshot!.sources[k] !== 'ok'))
	);
	let visibleUsages = $derived(snapshot ? filterUsageEntries(snapshot.usages, query) : []);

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

	async function fetchUsage(
		cId: string,
		ns: string,
		tKind: string,
		tName: string,
		expectedScope: string
	) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;
		try {
			const data = await getUsage(cId, ns, tKind, tName, ac.signal);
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

	function submitTarget(event: SubmitEvent) {
		event.preventDefault();
		const ns = formNs.trim();
		const tName = formName.trim();
		if (!isValidUsageNamespace(ns) || !tName) {
			formError = tr(
				loc,
				'Укажите корректный namespace (DNS-1123) и имя ресурса.',
				'Enter a valid DNS-1123 namespace and resource name.'
			);
			return;
		}
		formError = '';
		const params = new URLSearchParams({ ns, kind: formKind, name: tName });
		void goto(`/c/${encodeURIComponent(clusterId)}/usage?${params.toString()}`, {
			replace: false,
			reset: false
		});
	}

	function refresh() {
		if (!clusterId || !hasValidTarget || loading) return;
		void fetchUsage(clusterId, trimmedNs, trimmedKind, trimmedName, scopeKey);
	}

	$effect(() => {
		const currentScope = scopeKey;
		const cId = clusterId;
		const ns = trimmedNs;
		const tKind = trimmedKind;
		const tName = trimmedName;
		const valid = hasValidTarget;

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
		formError = '';
		if (!valid) {
			formNs = untrack(() => (ns === '*' ? '' : ns));
			if (isValidUsageKind(tKind)) formKind = tKind;
			formName = untrack(() => tName);
			return;
		}
		void fetchUsage(cId, ns, tKind, tName, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nsGen += 1;
		nsController?.abort();
		nsController = null;
	});
</script>

<div class="clusters-scroll us-page">
	<header class="page-header-row us-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Где используется', 'Used by')}</h1>
			{#if snapshot}
				<span class="page-count-badge tabular-num">
					{#if allSourcesUnreadable && snapshot.usages.length === 0}
						—
					{:else}
						{query.trim() ? `${visibleUsages.length}/${snapshot.usages.length}` : snapshot.usages.length}
					{/if}
				</span>
			{/if}
			{#if hasValidTarget}
				<span class="us-scope mono">{trimmedNs}</span>
				<span class="muted tabular-num">{snapshot ? formatUsageTime(snapshot.asOf, loc) : ''}</span>
			{/if}
		</div>
		<div class="us-header-actions">
			{#if hasValidTarget && isValidUsageKind(trimmedKind)}
				<a
					href={usageTargetHref(clusterId, trimmedNs, trimmedKind, trimmedName)}
					class="hdr-btn hdr-btn-quiet"
				>
					{tr(loc, 'Открыть ресурс', 'Open target')}
				</a>
				{#if trimmedKind === 'persistentvolumeclaims'}
					<a
						href={`/c/${encodeURIComponent(clusterId)}/storage?ns=${encodeURIComponent(trimmedNs)}&claim=${encodeURIComponent(trimmedName)}`}
						class="hdr-btn hdr-btn-quiet"
					>
						{tr(loc, 'Связи томов', 'Storage map')}
					</a>
				{/if}
			{/if}
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={loading || !hasValidTarget}
				aria-label={tr(loc, 'Обновить список использований', 'Refresh usage')}
				onclick={refresh}
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{t(loc, 'refresh')}</span>
			</button>
		</div>
	</header>

	{#if !hasValidTarget}
		<section class="us-picker" aria-label={tr(loc, 'Выбор ресурса', 'Select target resource')}>
			<h2 class="us-section-title">
				{tr(loc, 'Выберите ConfigMap, Secret или PVC', 'Select a ConfigMap, Secret, or PVC')}
			</h2>
			<p class="muted us-note">
				{tr(
					loc,
					'Проверяются только спецификации Pod в выбранном namespace. Содержимое Secret и значения env не читаются.',
					'Inspects Pod specs in the selected namespace only. Secret contents and env values are never read.'
				)}
			</p>
			<form class="us-form" onsubmit={submitTarget}>
				<input
					type="text"
					class="us-input mono"
					list="usage-ns-list"
					bind:value={formNs}
					placeholder={tr(loc, 'Namespace (напр. apps)', 'Namespace (e.g. apps)')}
					aria-label="Namespace"
				/>
				<datalist id="usage-ns-list">
					{#each nsSuggestions as item (item)}
						<option value={item}></option>
					{/each}
				</datalist>
				<select class="us-select" bind:value={formKind} aria-label={tr(loc, 'Тип ресурса', 'Resource kind')}>
					{#each USAGE_TARGET_KINDS as opt (opt)}
						<option value={opt}>{usageTargetKindLabel(opt)}</option>
					{/each}
				</select>
				<input
					type="text"
					class="us-input mono"
					bind:value={formName}
					placeholder={tr(loc, 'Имя ресурса', 'Resource name')}
					aria-label={tr(loc, 'Имя ресурса', 'Resource name')}
				/>
				<button type="submit" class="btn btn-sm">{tr(loc, 'Проверить', 'Inspect')}</button>
			</form>
			{#if formError}
				<p class="tone-error us-note" role="alert">{formError}</p>
			{/if}
		</section>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Поиск ссылок в нагрузках…', 'Scanning workload specs…')}</p>
		</div>
	{:else if errorMessage && !snapshot}
		<div class="us-notice us-notice-error" role="alert">
			<p>{errorMessage}</p>
			<button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button>
		</div>
	{:else if snapshot}
		{#if errorMessage}
			<div class="us-notice us-notice-error" role="alert">{errorMessage}</div>
		{/if}

		<div class="us-target-bar">
			<span class="us-target-kind">{usageTargetKindLabel(snapshot.kind)}</span>
			<a
				href={usageTargetHref(clusterId, snapshot.namespace, snapshot.kind, snapshot.name)}
				class="us-link mono us-target-name"
			>
				{snapshot.name}
			</a>
			<span class="muted">
				{tr(
					loc,
					'Только ссылки в Pod-спецификациях; содержимое цели и значения env не читаются.',
					'Pod-spec references only; target contents and env values are never read.'
				)}
			</span>
		</div>

		{#if degraded.length > 0}
			<div class="us-notice us-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>
					{tr(loc, 'Неполные источники:', 'Incomplete sources:')}
					{degraded
						.map((d) => `${usageSourceKeyLabel(d.key)} (${usageSourceStatusLabel(d.status, loc)})`)
						.join(', ')}.
				</span>
			</div>
		{/if}

		{#if snapshot.usages.length === 0}
			<div class="us-empty" role="status">
				{#if allSourcesUnreadable}
					<p class="us-empty-title">
						{tr(loc, 'Не удалось проверить нагрузки', 'Unable to inspect workloads')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Ни один из источников нагрузок недоступен. Наличие ссылок неизвестно.',
							'No workload sources are readable. Usage status is unknown.'
						)}
					</p>
				{:else if degraded.length > 0}
					<p class="us-empty-title">
						{tr(loc, 'В доступных нагрузках ссылок не найдено', 'No references found in readable workloads')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Часть источников недоступна, ограничена лимитом или запрещена — ресурс нельзя считать неиспользуемым.',
							'Some workload sources are unavailable, limited, or forbidden — target cannot be confirmed unused.'
						)}
					</p>
				{:else}
					<p class="us-empty-title">
						{tr(loc, 'Ссылок в спецификациях Pod не найдено', 'No references found in Pod specs')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Проверены Pods, Deployments, ReplicaSets, StatefulSets, DaemonSets, Jobs и CronJobs в этом namespace.',
							'Checked Pods, Deployments, ReplicaSets, StatefulSets, DaemonSets, Jobs, and CronJobs in this namespace.'
						)}
					</p>
				{/if}
			</div>
		{:else}
			<div class="search-filter-box us-search">
				<span class="us-search-icon" aria-hidden="true"><Search size={13} /></span>
				<input
					bind:this={searchInputEl}
					type="search"
					placeholder={tr(loc, 'Тип, нагрузка или место ссылки…', 'Kind, workload, or location…')}
					aria-label={tr(loc, 'Фильтр использований', 'Filter usages')}
					bind:value={query}
				/>
				{#if query}
					<button
						type="button"
						class="btn-ghost us-search-clear"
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

			{#if visibleUsages.length === 0}
				<p class="muted us-note">{tr(loc, 'Совпадений не найдено.', 'No matching references.')}</p>
			{:else}
				<div class="us-table-wrap">
					<table class="res-table us-table">
						<thead>
							<tr>
								<th scope="col">{tr(loc, 'Тип', 'Kind')}</th>
								<th scope="col">{tr(loc, 'Нагрузка', 'Workload')}</th>
								<th scope="col">{tr(loc, 'Где указано', 'Locations')}</th>
							</tr>
						</thead>
						<tbody>
							{#each visibleUsages as entry (`${entry.kind}:${entry.name}`)}
								{@const href = usageEntryHref(clusterId, snapshot.namespace, entry)}
								<tr>
									<td class="mono col-muted">{entry.kind}</td>
									<td class="mono">
										{#if href}
											<a {href} class="us-link">{entry.name}</a>
										{:else}
											{entry.name}
										{/if}
									</td>
									<td class="mono col-locations">
										{entry.locations.length > 0 ? entry.locations.join(', ') : '—'}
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
	.us-page {
		padding: 14px 16px 28px;
		gap: 12px;
	}

	.us-header {
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border);
	}

	.us-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.us-scope { font-size: 12px; color: var(--text-muted); }

	.us-target-bar {
		display: flex;
		align-items: baseline;
		gap: 8px;
		flex-wrap: wrap;
		font-size: 12.5px;
	}

	.us-target-kind { font-size: 11px; color: var(--text-dim); }
	.us-target-name { font-weight: 600; }

	.us-notice {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		padding: 5px 0 5px 10px;
		font-size: 12px;
		border-left: 2px solid var(--border);
		overflow-wrap: anywhere;
	}

	.us-notice p { margin: 0; }
	.us-notice-warn { border-left-color: var(--status-warn); color: var(--status-warn); }
	.us-notice-error { border-left-color: var(--status-error); color: var(--status-error); }

	.us-picker { display: flex; flex-direction: column; gap: 8px; max-width: 680px; }
	.us-section-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.us-note { margin: 0; font-size: 12px; line-height: 1.4; }

	.us-form { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
	.us-input, .us-select {
		height: 30px;
		padding: 0 8px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-bright);
	}

	.us-empty {
		padding: 18px 0;
		border-top: 1px solid var(--border-subtle);
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.us-empty-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.us-empty p { margin: 0; font-size: 12.5px; }

	.us-search { max-width: 340px; gap: 6px; }
	.us-search-icon { display: inline-flex; color: var(--text-dim); flex-shrink: 0; }
	.us-search-clear { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; padding: 0; cursor: pointer; }

	.us-table-wrap { width: 100%; overflow-x: auto; }
	.us-table { width: 100%; border-collapse: collapse; }
	.us-table th {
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
	.us-table td {
		padding: 6px 8px;
		border-bottom: 1px solid var(--border-subtle);
		vertical-align: top;
	}
	.col-locations { overflow-wrap: anywhere; color: var(--text); }

	.us-link { color: var(--text-bright); text-decoration: none; overflow-wrap: anywhere; }
	.us-link:hover { text-decoration: underline; text-underline-offset: 2px; }
	.us-link:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 2px; border-radius: var(--radius-xs); }

	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.col-muted { color: var(--text-muted); }
	.tone-error { color: var(--status-error); }
</style>
