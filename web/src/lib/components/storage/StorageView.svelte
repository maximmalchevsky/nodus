<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, ArrowRight, RefreshCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		getStorage,
		isConcreteStorageNamespace,
		isValidStorageNamespace,
		normalizeStorageNamespace,
		storageErrorMessage,
		type StorageClaim,
		type StorageEvidence,
		type StorageSnapshot
	} from '$lib/api/storage';
	import {
		bindingLabel,
		bindingTone,
		degradedStorageSources,
		filterStorageClaims,
		formatStorageTimestamp,
		hasAnyPodMountWarning,
		hasProvisioningFailure,
		isNormalWffc,
		nodeHref,
		podHref,
		podMountWarnings,
		pvcHref,
		pvHref,
		storageClaimKey,
		storageSourceKeyLabel,
		storageSourceStatusLabel,
		type StorageQuickFilter
	} from '$lib/resources/storageModel';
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
		claim?: string;
	}

	let { clusterId, namespace, claim: initialClaim = '' }: Props = $props();
	let loc = $derived($localeStore);

	let normalizedNs = $derived(normalizeStorageNamespace(namespace));
	let validNs = $derived(isValidStorageNamespace(normalizedNs));
	let hasConcreteNs = $derived(isConcreteStorageNamespace(normalizedNs));
	let scopeKey = $derived(JSON.stringify([clusterId, normalizedNs]));

	let snapshot = $state<StorageSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? storageErrorMessage(rawError, loc) : '');

	let query = $state('');
	let quickFilter = $state<StorageQuickFilter>('all');
	let selectedKey = $state('');
	let missingExplicitClaim = $state('');
	let searchInputEl = $state<HTMLInputElement | null>(null);
	let listPaneEl = $state<HTMLElement | null>(null);

	let reqController: AbortController | null = null;
	let reqGen = 0;
	let nsController: AbortController | null = null;
	let nsGen = 0;
	let loadedNsClusterId = '';
	let loadedScopeKey = '';
	let lastRequestedClaim = '';
	let lastSeenPropClaim = '';
	let unmounted = false;

	let visibleClaims = $derived(
		snapshot ? filterStorageClaims(snapshot.claims, query, quickFilter) : []
	);
	let selectedClaim = $derived.by<StorageClaim | null>(() => {
		if (!snapshot || visibleClaims.length === 0 || !selectedKey) return null;
		return visibleClaims.find((c) => storageClaimKey(c) === selectedKey) ?? null;
	});
	let degraded = $derived(snapshot ? degradedStorageSources(snapshot.sources) : []);
	let pvcsReadable = $derived(Boolean(snapshot && snapshot.sources.pvcs === 'ok'));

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

	function applySelection(next: StorageSnapshot, explicitClaim: string, concreteNs: boolean) {
		if (explicitClaim && concreteNs) {
			if (next.sources.pvcs !== 'ok') {
				selectedKey = '';
				missingExplicitClaim = '';
				return;
			}
			const target = next.claims.find((c) => c.namespace === next.namespace && c.name === explicitClaim);
			if (target) {
				selectedKey = storageClaimKey(target);
				missingExplicitClaim = '';
			} else {
				selectedKey = '';
				missingExplicitClaim = explicitClaim;
			}
			return;
		}
		missingExplicitClaim = '';
		const currentKey = untrack(() => selectedKey);
		const sorted = filterStorageClaims(next.claims, untrack(() => query), untrack(() => quickFilter));
		if (currentKey && sorted.some((c) => storageClaimKey(c) === currentKey)) {
			return;
		}
		selectedKey = sorted[0] ? storageClaimKey(sorted[0]) : '';
	}

	async function fetchStorage(cId: string, ns: string, expectedScope: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;

		try {
			const data = await getStorage(cId, ns, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			snapshot = data;
			applySelection(data, lastRequestedClaim, isConcreteStorageNamespace(ns));
		} catch (err: unknown) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (isAuthError(err)) {
				snapshot = null;
				selectedKey = '';
				missingExplicitClaim = '';
			}
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function syncClaimUrl(claimName: string) {
		if (!hasConcreteNs || !clusterId) return;
		const params = new URLSearchParams({ ns: normalizedNs });
		if (claimName) params.set('claim', claimName);
		void goto(`/c/${encodeURIComponent(clusterId)}/storage?${params.toString()}`, {
			replace: true,
			reset: false
		});
	}

	function selectClaim(claim: StorageClaim, updateUrl = true) {
		selectedKey = storageClaimKey(claim);
		missingExplicitClaim = '';
		if (hasConcreteNs) {
			lastRequestedClaim = claim.name;
			if (updateUrl) {
				lastSeenPropClaim = claim.name;
				syncClaimUrl(claim.name);
			}
		}
	}

	function dismissMissingClaim() {
		missingExplicitClaim = '';
		lastRequestedClaim = '';
		lastSeenPropClaim = '';
		if (snapshot && visibleClaims.length > 0) {
			selectedKey = storageClaimKey(visibleClaims[0]);
		}
		if (hasConcreteNs) syncClaimUrl('');
	}

	function handleRowKeydown(event: KeyboardEvent, index: number) {
		const total = visibleClaims.length;
		if (total === 0) return;
		let nextIndex = -1;
		if (event.key === 'ArrowDown') nextIndex = Math.min(total - 1, index + 1);
		else if (event.key === 'ArrowUp') nextIndex = Math.max(0, index - 1);
		else if (event.key === 'Home') nextIndex = 0;
		else if (event.key === 'End') nextIndex = total - 1;
		else return;

		event.preventDefault();
		selectClaim(visibleClaims[nextIndex]);
		void tick().then(() => {
			const btn = listPaneEl?.querySelector<HTMLButtonElement>(`[data-storage-row="${nextIndex}"]`);
			btn?.focus();
		});
	}

	function handleSearchKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape' && query) {
			event.preventDefault();
			query = '';
		}
	}

	function clearFilters() {
		query = '';
		quickFilter = 'all';
		searchInputEl?.focus();
	}

	function refresh() {
		if (!clusterId || !validNs || loading) return;
		void fetchStorage(clusterId, normalizedNs, scopeKey);
	}

	function claimStatusSummary(claim: StorageClaim): { text: string; tone: string } {
		if (claim.phase === 'Lost') return { text: 'Lost', tone: 'error' };
		if (hasProvisioningFailure(claim)) {
			return { text: tr(loc, 'Ошибка выделения', 'Provisioning failed'), tone: 'error' };
		}
		if (isNormalWffc(claim)) {
			return { text: tr(loc, 'Pending (WFFC)', 'Pending (WFFC)'), tone: 'muted' };
		}
		if (claim.phase === 'Bound') return { text: 'Bound', tone: 'running' };
		if (claim.phase === 'Pending') return { text: 'Pending', tone: 'warn' };
		return { text: claim.phase || '—', tone: 'muted' };
	}

	function sortedEvents(events: readonly StorageEvidence[]): StorageEvidence[] {
		return [...events].sort((a, b) => (b.at || -1) - (a.at || -1)).slice(0, 5);
	}

	// Keep selection and URL in sync when user filters/search exclude the selected claim.
	$effect(() => {
		const list = visibleClaims;
		const snap = untrack(() => snapshot);
		const currentKey = untrack(() => selectedKey);
		const isMissing = untrack(() => Boolean(missingExplicitClaim));
		const concrete = untrack(() => hasConcreteNs);
		const hadExplicitClaim = untrack(() => Boolean(lastRequestedClaim || lastSeenPropClaim));
		if (!snap || isMissing) return;
		if (list.length === 0) {
			if (currentKey) selectedKey = '';
			if (concrete && hadExplicitClaim) {
				lastRequestedClaim = '';
				lastSeenPropClaim = '';
				syncClaimUrl('');
			}
			return;
		}
		if (!list.some((c) => storageClaimKey(c) === currentKey)) {
			const next = list[0];
			selectedKey = storageClaimKey(next);
			if (concrete && hadExplicitClaim) {
				lastRequestedClaim = next.name;
				lastSeenPropClaim = next.name;
				syncClaimUrl(next.name);
			}
		}
	});

	// React to direct ?claim=... prop changes on the same scope without re-fetching snapshot.
	$effect(() => {
		const propClaim = initialClaim.trim();
		const concrete = hasConcreteNs;
		const snap = untrack(() => snapshot);
		if (!concrete || !snap) return;
		if (propClaim === lastSeenPropClaim) return;
		lastSeenPropClaim = propClaim;
		lastRequestedClaim = propClaim;
		applySelection(snap, propClaim, concrete);
	});

	// Drive loading strictly from clusterId + normalizedNs primitive scopeKey.
	$effect(() => {
		const currentScope = scopeKey;
		const cId = clusterId;
		const ns = normalizedNs;
		const isNsValid = validNs;
		const concrete = hasConcreteNs;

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

		const propClaim = untrack(() => initialClaim.trim());
		lastRequestedClaim = concrete ? propClaim : '';
		lastSeenPropClaim = concrete ? propClaim : '';

		abortFetch();
		snapshot = null;
		rawError = null;
		query = '';
		quickFilter = 'all';
		selectedKey = '';
		missingExplicitClaim = '';

		if (!cId || !isNsValid) return;
		void fetchStorage(cId, ns, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nsGen += 1;
		nsController?.abort();
		nsController = null;
	});
</script>

<div class="clusters-scroll st-page">
	<header class="page-header-row st-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Связи томов', 'Storage map')}</h1>
			{#if snapshot}
				<span class="page-count-badge tabular-num">
					{#if !pvcsReadable && snapshot.claims.length === 0}
						—
					{:else}
						{query.trim() || quickFilter !== 'all'
							? `${visibleClaims.length}/${snapshot.claims.length}`
							: snapshot.claims.length}
					{/if}
				</span>
			{/if}
			<span class="st-scope mono">
				{normalizedNs === '*'
					? tr(loc, 'все namespace', 'all namespaces')
					: normalizedNs}
			</span>
			{#if snapshot}
				<span class="st-asof muted tabular-num">
					{formatStorageTimestamp(snapshot.asOf, loc)}
				</span>
			{/if}
		</div>
		<div class="st-header-actions">
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={loading || !validNs}
				aria-label={tr(loc, 'Обновить связи томов', 'Refresh storage map')}
				onclick={refresh}
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{t(loc, 'refresh')}</span>
			</button>
		</div>
	</header>

	{#if !validNs}
		<div class="st-notice st-notice-error" role="alert">
			{tr(
				loc,
				'Некорректный namespace. Укажите DNS-1123 имя или выберите «Все namespace».',
				'Invalid namespace. Use a DNS-1123 name or select all namespaces.'
			)}
		</div>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Загрузка связей томов…', 'Loading storage map…')}</p>
		</div>
	{:else if errorMessage && !snapshot}
		<div class="st-notice st-notice-error" role="alert">
			<p>{errorMessage}</p>
			<button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button>
		</div>
	{:else if snapshot}
		{#if errorMessage}
			<div class="st-notice st-notice-error" role="alert">{errorMessage}</div>
		{/if}

		{#if degraded.length > 0}
			<div class="st-notice st-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>
					{tr(loc, 'Неполные источники:', 'Incomplete sources:')}
					{degraded
						.map((d) => `${storageSourceKeyLabel(d.key, loc)} (${storageSourceStatusLabel(d.status, loc)})`)
						.join(', ')}.
				</span>
			</div>
		{/if}

		{#if missingExplicitClaim}
			<div class="st-notice st-notice-warn" role="status">
				<span>
					{tr(
						loc,
						`PVC «${missingExplicitClaim}» не найден в namespace ${normalizedNs}.`,
						`PVC "${missingExplicitClaim}" was not found in namespace ${normalizedNs}.`
					)}
				</span>
				{#if snapshot.claims.length > 0}
					<button type="button" class="btn btn-sm" onclick={dismissMissingClaim}>
						{tr(loc, 'Показать список PVC', 'Show available PVCs')}
					</button>
				{/if}
			</div>
		{/if}

		{#if snapshot.claims.length === 0}
			<div class="st-empty" role="status">
				{#if !pvcsReadable}
					<p class="st-empty-title">
						{tr(loc, 'Не удалось проверить PVC', 'Unable to inspect PVCs')}
					</p>
					<p class="muted">
						{tr(
							loc,
							`Источник PVCs: ${storageSourceStatusLabel(snapshot.sources.pvcs, loc)}. Наличие томов неизвестно.`,
							`PVCs source: ${storageSourceStatusLabel(snapshot.sources.pvcs, loc)}. Claim inventory is unknown.`
						)}
					</p>
				{:else if degraded.length > 0}
					<p class="st-empty-title">
						{tr(loc, 'PVC в этой области не найдены', 'No PVCs found in this scope')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Часть связанных источников (PV, StorageClasses, Pods, события) неполная.',
							'Some related sources (PVs, StorageClasses, Pods, events) are incomplete.'
						)}
					</p>
				{:else}
					<p class="st-empty-title">
						{tr(loc, 'Нет PersistentVolumeClaim', 'No PersistentVolumeClaims found')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'В выбранном namespace нет заявок на тома.',
							'There are no volume claims in the selected namespace.'
						)}
					</p>
				{/if}
			</div>
		{:else}
			<div class="st-toolbar">
				<div class="search-filter-box st-search">
					<span class="st-search-icon" aria-hidden="true"><Search size={13} /></span>
					<input
						bind:this={searchInputEl}
						type="search"
						placeholder={tr(loc, 'PVC, namespace, StorageClass, PV, Pod…', 'PVC, namespace, StorageClass, PV, Pod…')}
						aria-label={tr(loc, 'Фильтр томов', 'Filter volume claims')}
						bind:value={query}
						onkeydown={handleSearchKeydown}
					/>
					{#if query}
						<button
							type="button"
							class="btn-ghost st-search-clear"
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

				<div class="st-filters" role="group" aria-label={tr(loc, 'Фильтр состояния', 'Filter state')}>
					{#each [
						{ value: 'all', label: tr(loc, 'Все', 'All') },
						{ value: 'attention', label: tr(loc, 'Требуют внимания', 'Attention') },
						{ value: 'verified', label: tr(loc, 'Подтверждены', 'Verified') },
						{ value: 'waiting', label: 'WFFC' },
						{ value: 'unknown', label: tr(loc, 'Неизвестно', 'Unknown') }
					] as opt (opt.value)}
						<button
							type="button"
							class="st-filter-btn"
							class:active={quickFilter === opt.value}
							aria-pressed={quickFilter === opt.value}
							onclick={() => (quickFilter = opt.value as StorageQuickFilter)}
						>
							{opt.label}
						</button>
					{/each}
				</div>
			</div>

			{#if visibleClaims.length === 0}
				<div class="st-empty" role="status">
					<p class="st-empty-title">
						{tr(loc, 'Совпадений не найдено', 'No matching claims')}
					</p>
					<button type="button" class="btn btn-sm" onclick={clearFilters}>
						{t(loc, 'clearFilter')}
					</button>
				</div>
			{:else}
				<div class="st-layout">
					<section bind:this={listPaneEl} class="st-list-pane" aria-label={tr(loc, 'Заявки на тома', 'Volume claims')}>
						<div class="st-table-wrap" aria-busy={loading}>
							<table class="res-table st-table">
								<thead>
									<tr>
										<th scope="col" class="col-claim">PVC</th>
										<th scope="col" class="col-status">{tr(loc, 'Статус', 'Status')}</th>
										<th scope="col" class="col-binding">{tr(loc, 'Привязка', 'Binding')}</th>
										<th scope="col" class="col-size">{tr(loc, 'Размер', 'Size')}</th>
										<th scope="col" class="col-class">StorageClass</th>
										<th scope="col" class="col-pv">PV</th>
										<th scope="col" class="col-pods">Pods</th>
									</tr>
								</thead>
								<tbody>
									{#each visibleClaims as c, idx (storageClaimKey(c))}
										{@const cKey = storageClaimKey(c)}
										{@const active = cKey === selectedKey && !missingExplicitClaim}
										{@const status = claimStatusSummary(c)}
										{@const mountWarn = hasAnyPodMountWarning(c)}
										<tr
											class="st-tr"
											class:selected={active}
											onclick={() => selectClaim(c)}
										>
											<td class="cell-claim" data-label="PVC">
												<button
													type="button"
													data-storage-row={idx}
													class="st-row-btn"
													aria-current={active ? 'true' : undefined}
													tabindex={active || (!selectedClaim && idx === 0) ? 0 : -1}
													onclick={(e) => {
														e.stopPropagation();
														selectClaim(c);
													}}
													onkeydown={(e) => handleRowKeydown(e, idx)}
												>
													<span class="mono st-claim-name">{c.name}</span>
													{#if normalizedNs === '*'}
														<span class="mono st-claim-ns">{c.namespace}</span>
													{/if}
													<span class="st-claim-inline-meta mono">
														{c.storageClassName || '—'} · {c.volumeName || '—'}
													</span>
												</button>
											</td>
											<td class="cell-status" data-label={tr(loc, 'Статус', 'Status')}>
												<span class="tone-{status.tone}">{status.text}</span>
												{#if mountWarn}
													<span
														class="st-sub-flag tone-warn"
														title={tr(loc, 'Есть предупреждения монтирования на уровне Pod', 'Pod-level mount warnings observed')}
													>
														{tr(loc, 'Предупреждение Pod', 'Pod warn')}
													</span>
												{/if}
											</td>
											<td class="cell-binding" data-label={tr(loc, 'Привязка', 'Binding')}>
												<span class="tone-{bindingTone(c.binding)}">
													{bindingLabel(c.binding, loc)}
												</span>
											</td>
											<td class="mono tabular-num col-size" data-label={tr(loc, 'Размер', 'Size')}>
												{c.capacity || c.requested || '—'}
											</td>
											<td class="mono col-muted col-class" data-label="StorageClass">
												{c.storageClassName || '—'}
											</td>
											<td class="mono col-muted col-pv" data-label="PV">
												{c.volumeName || '—'}
											</td>
											<td class="mono tabular-num col-pods" data-label="Pods">
												{#if snapshot.sources.pods !== 'ok'}
													<span class="tone-warn">—</span>
												{:else}
													{c.consumers.length}
												{/if}
											</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					</section>

					{#if selectedClaim}
						<aside class="st-detail-pane" aria-label={tr(loc, 'Цепочка связей тома', 'Storage relationship chain')}>
							<div class="st-detail-head">
								<div>
									<div class="st-chain-crumb muted" aria-label={tr(loc, 'Цепочка ресурсов', 'Resource chain')}>
										<span>StorageClass</span>
										<ArrowRight size={11} aria-hidden="true" />
										<span>PV</span>
										<ArrowRight size={11} aria-hidden="true" />
										<strong class="st-chain-focus">PVC</strong>
										<ArrowRight size={11} aria-hidden="true" />
										<span>Pods</span>
									</div>
									<h2 class="st-detail-title mono">
										<a href={pvcHref(clusterId, selectedClaim)} class="st-link">
											{selectedClaim.name}
										</a>
									</h2>
									<div class="st-detail-ns mono muted">{selectedClaim.namespace}</div>
								</div>
								<span class="st-binding-summary tone-{bindingTone(selectedClaim.binding)}">
									{bindingLabel(selectedClaim.binding, loc)}
								</span>
							</div>

							<!-- 1. StorageClass -->
							<section class="st-step" aria-labelledby="st-sc-heading">
								<h3 id="st-sc-heading" class="st-step-title">StorageClass</h3>
								{#if snapshot.sources.storageClasses !== 'ok'}
									<p class="muted st-step-note">
										{tr(
											loc,
											`Неизвестно (${storageSourceStatusLabel(snapshot.sources.storageClasses, loc)}).`,
											`Unknown (${storageSourceStatusLabel(snapshot.sources.storageClasses, loc)}).`
										)}
										{#if selectedClaim.storageClassName}
											<span class="mono"> · {selectedClaim.storageClassName}</span>
										{/if}
									</p>
								{:else if selectedClaim.storageClass}
									<dl class="st-kv">
										<dt>{tr(loc, 'Имя', 'Name')}</dt>
										<dd class="mono">{selectedClaim.storageClass.name}</dd>
										<dt>Provisioner</dt>
										<dd class="mono">{selectedClaim.storageClass.provisioner || '—'}</dd>
										<dt>{tr(loc, 'Режим привязки', 'Binding mode')}</dt>
										<dd class="mono">{selectedClaim.storageClass.bindingMode || '—'}</dd>
										<dt>Reclaim policy</dt>
										<dd class="mono">{selectedClaim.storageClass.reclaimPolicy || '—'}</dd>
									</dl>
								{:else if selectedClaim.storageClassName}
									<p class="muted st-step-note">
										<span class="mono">{selectedClaim.storageClassName}</span> —
										{tr(loc, 'класс не найден среди загруженных StorageClass.', 'class not found in loaded StorageClasses.')}
									</p>
								{:else}
									<p class="muted st-step-note">
										{tr(loc, 'StorageClass не указан.', 'No StorageClass specified.')}
									</p>
								{/if}
							</section>

							<!-- 2. PersistentVolume -->
							<section class="st-step" aria-labelledby="st-pv-heading">
								<h3 id="st-pv-heading" class="st-step-title">PersistentVolume (PV)</h3>
								{#if snapshot.sources.pvs !== 'ok'}
									<p class="st-step-note tone-warn">
										{tr(
											loc,
											`Привязка не проверена — источник PVs: ${storageSourceStatusLabel(snapshot.sources.pvs, loc)}.`,
											`Binding not verified — PVs source: ${storageSourceStatusLabel(snapshot.sources.pvs, loc)}.`
										)}
									</p>
									{#if selectedClaim.volumeName}
										<p class="mono muted st-step-note">volumeName: {selectedClaim.volumeName}</p>
									{/if}
								{:else if selectedClaim.binding === 'mismatch'}
									<p class="st-step-note tone-error">
										{tr(
											loc,
											'Несовпадение: claimRef на PV не совпадает с namespace/name/UID этого PVC.',
											'Mismatch: PV claimRef does not match this PVC namespace/name/UID.'
										)}
									</p>
								{:else if selectedClaim.binding === 'missing'}
									<p class="st-step-note tone-error">
										{tr(
											loc,
											`PVC ссылается на «${selectedClaim.volumeName}», но этот PV не найден.`,
											`PVC references "${selectedClaim.volumeName}", but that PV was not found.`
										)}
									</p>
								{:else if selectedClaim.binding === 'unverified'}
									<p class="st-step-note tone-warn">
										{tr(
											loc,
											'Взаимная привязка (volumeName + claimRef namespace/name/UID) не подтверждена.',
											'Reciprocal binding (volumeName + claimRef namespace/name/UID) is not confirmed.'
										)}
									</p>
								{/if}

								{#if selectedClaim.volume}
									<dl class="st-kv">
										<dt>{tr(loc, 'Имя', 'Name')}</dt>
										<dd class="mono">
											{#if selectedClaim.binding === 'mismatch'}
												<span>{selectedClaim.volume.name}</span>
											{:else}
												<a href={pvHref(clusterId, selectedClaim.volume.name)} class="st-link">
													{selectedClaim.volume.name}
												</a>
											{/if}
										</dd>
										<dt>{tr(loc, 'Фаза', 'Phase')}</dt>
										<dd class="mono">{selectedClaim.volume.phase || '—'}</dd>
										<dt>{tr(loc, 'Ёмкость', 'Capacity')}</dt>
										<dd class="mono">{selectedClaim.volume.capacity || '—'}</dd>
										<dt>Access modes</dt>
										<dd class="mono">{selectedClaim.volume.accessModes.join(', ') || '—'}</dd>
										<dt>Reclaim policy</dt>
										<dd class="mono">{selectedClaim.volume.reclaimPolicy || '—'}</dd>
									</dl>
									{#if selectedClaim.volume.events.length > 0}
										<ul class="st-events">
											{#each sortedEvents(selectedClaim.volume.events) as ev, idx (`${ev.reason}:${ev.at}:${idx}`)}
												<li class="st-event-row">
													<span class="mono muted st-event-time">{formatStorageTimestamp(ev.at, loc)}</span>
													<span class="mono st-event-reason">{ev.reason || '—'}</span>
													<span class="muted st-event-type">{ev.type}</span>
													<span class="mono muted tabular-num">×{ev.count}</span>
												</li>
											{/each}
										</ul>
									{/if}
								{:else if !selectedClaim.volumeName}
									{#if selectedClaim.phase === 'Bound' || selectedClaim.phase === 'Lost' || selectedClaim.binding === 'unknown' || selectedClaim.binding === 'unverified'}
										<p class="muted st-step-note">
											{tr(
												loc,
												'Имя PV (volumeName) отсутствует в снимке PVC.',
												'PV name (volumeName) is missing from the PVC snapshot.'
											)}
										</p>
									{:else}
										<p class="muted st-step-note">
											{tr(loc, 'PV ещё не назначен.', 'No PV assigned yet.')}
										</p>
									{/if}
								{:else if snapshot.sources.pvs === 'ok' && selectedClaim.binding !== 'missing'}
									<p class="mono muted st-step-note">
										{#if selectedClaim.binding === 'mismatch'}
											<span>{selectedClaim.volumeName}</span>
										{:else}
											<a href={pvHref(clusterId, selectedClaim.volumeName)} class="st-link">
												{selectedClaim.volumeName}
											</a>
										{/if}
									</p>
								{/if}
							</section>

							<!-- 3. PersistentVolumeClaim -->
							<section class="st-step" aria-labelledby="st-pvc-heading">
								<h3 id="st-pvc-heading" class="st-step-title">PersistentVolumeClaim (PVC)</h3>
								{#if selectedClaim.phase === 'Lost'}
									<p class="st-step-note tone-error">
										{tr(loc, 'Том в состоянии Lost — связанный PV утрачен или недоступен.', 'Claim is Lost — its bound PV is missing or unavailable.')}
									</p>
								{/if}
								{#if hasProvisioningFailure(selectedClaim)}
									<p class="st-step-note tone-error">
										{tr(loc, 'Обнаружено событие ProvisioningFailed (ошибка выделения тома).', 'ProvisioningFailed event observed.')}
									</p>
								{:else if isNormalWffc(selectedClaim)}
									<p class="st-step-note muted">
										{tr(
											loc,
											'Ожидает запуска первого Pod — том будет выделен после выбора узла (WaitForFirstConsumer). Без ошибок выделения это нормальное состояние.',
											'Waiting for first consumer Pod (WaitForFirstConsumer) — normal pending state without provisioning errors.'
										)}
									</p>
								{/if}

								<dl class="st-kv">
									<dt>{tr(loc, 'Имя', 'Name')}</dt>
									<dd class="mono">
										<a href={pvcHref(clusterId, selectedClaim)} class="st-link">
											{selectedClaim.name}
										</a>
									</dd>
									<dt>{tr(loc, 'Фаза', 'Phase')}</dt>
									<dd class="mono">{selectedClaim.phase || '—'}</dd>
									<dt>{tr(loc, 'Запрос / Ёмкость', 'Requested / Capacity')}</dt>
									<dd class="mono">{selectedClaim.requested || '—'} / {selectedClaim.capacity || '—'}</dd>
									<dt>Access modes</dt>
									<dd class="mono">{selectedClaim.accessModes.join(', ') || '—'}</dd>
								</dl>

								{#if selectedClaim.events.length > 0}
									<ul class="st-events">
										{#each sortedEvents(selectedClaim.events) as ev, idx (`${ev.reason}:${ev.at}:${idx}`)}
											<li class="st-event-row">
												<span class="mono muted st-event-time">{formatStorageTimestamp(ev.at, loc)}</span>
												<span class="mono st-event-reason">{ev.reason || '—'}</span>
												<span class="muted st-event-type">{ev.type}</span>
												<span class="mono muted tabular-num">×{ev.count}</span>
											</li>
										{/each}
									</ul>
								{:else if snapshot.sources.events !== 'ok'}
									<p class="muted st-step-note">
										{tr(
											loc,
											`События: ${storageSourceStatusLabel(snapshot.sources.events, loc)}.`,
											`Events: ${storageSourceStatusLabel(snapshot.sources.events, loc)}.`
										)}
									</p>
								{/if}
							</section>

							<!-- 4. Consumers (Pods) -->
							<section class="st-step" aria-labelledby="st-pods-heading">
								<h3 id="st-pods-heading" class="st-step-title">
									{tr(loc, 'Pod со ссылкой на PVC', 'Consumer Pods')}
								</h3>
								{#if snapshot.sources.pods !== 'ok'}
									<p class="st-step-note tone-warn">
										{tr(
											loc,
											`Неизвестно — источник Pods: ${storageSourceStatusLabel(snapshot.sources.pods, loc)}.`,
											`Unknown — Pods source: ${storageSourceStatusLabel(snapshot.sources.pods, loc)}.`
										)}
									</p>
								{:else if selectedClaim.consumers.length === 0}
									<p class="muted st-step-note">
										{tr(
											loc,
											'Нет Pod в этом namespace, ссылающихся на данный PVC.',
											'No Pods in this namespace reference this PVC.'
										)}
									</p>
								{:else}
									<ul class="st-consumers">
										{#each selectedClaim.consumers as consumer (consumer.name)}
											{@const warnings = podMountWarnings(consumer)}
											<li class="st-consumer-item">
												<div class="st-consumer-head">
													<a href={podHref(clusterId, selectedClaim.namespace, consumer.name)} class="st-link mono st-consumer-name">
														{consumer.name}
													</a>
													<span class="mono muted">
														{consumer.phase || '—'} · {consumer.readOnly ? 'RO' : 'RW'}
													</span>
												</div>
												{#if consumer.nodeName}
													<div class="st-consumer-node muted">
														{tr(loc, 'Узел:', 'Node:')}
														<a href={nodeHref(clusterId, consumer.nodeName)} class="st-link mono">
															{consumer.nodeName}
														</a>
													</div>
												{/if}
												{#if warnings.length > 0}
													<p class="st-pod-warn">
														{tr(
															loc,
															'Предупреждение уровня Pod (не доказывает проблему именно этого PVC):',
															'Pod-level observation (does not prove this specific claim failed):'
														)}
														<span class="mono">
															{warnings.map((w) => `${w.reason} ×${w.count}`).join(', ')}
														</span>
													</p>
												{/if}
												{#if consumer.events.length > 0}
													<ul class="st-events">
														{#each sortedEvents(consumer.events) as ev, idx (`${ev.reason}:${ev.at}:${idx}`)}
															<li class="st-event-row">
																<span class="mono muted st-event-time">{formatStorageTimestamp(ev.at, loc)}</span>
																<span class="mono st-event-reason">{ev.reason || '—'}</span>
																<span class="muted st-event-type">{ev.type}</span>
																<span class="mono muted tabular-num">×{ev.count}</span>
															</li>
														{/each}
													</ul>
												{/if}
											</li>
										{/each}
									</ul>
								{/if}
							</section>
						</aside>
					{/if}
				</div>
			{/if}
		{/if}
	{/if}
</div>

<style>
	.st-page {
		container-type: inline-size;
		container-name: storage;
		padding: 14px 16px 28px;
		gap: 10px;
	}

	.st-header {
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border);
	}

	.st-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.st-scope {
		font-size: 12px;
		color: var(--text-muted);
	}

	.st-asof {
		font-size: 11.5px;
	}

	.st-notice {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		padding: 5px 0 5px 10px;
		font-size: 12px;
		border-left: 2px solid var(--border);
		overflow-wrap: anywhere;
	}

	.st-notice p {
		margin: 0;
	}

	.st-notice-warn {
		border-left-color: var(--status-warn);
		color: var(--status-warn);
	}

	.st-notice-error {
		border-left-color: var(--status-error);
		color: var(--status-error);
	}

	.st-empty {
		padding: 20px 0;
		border-top: 1px solid var(--border-subtle);
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 6px;
	}

	.st-empty-title {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.st-empty p {
		margin: 0;
		font-size: 12.5px;
	}

	.st-toolbar {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		min-width: 0;
	}

	.st-search {
		flex: 1 1 240px;
		max-width: 380px;
		min-width: 0;
		gap: 6px;
	}

	.st-search-icon {
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.st-search-clear {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		min-height: 0;
		padding: 0;
		cursor: pointer;
	}

	.st-filters {
		display: flex;
		align-items: center;
		gap: 4px;
		flex-wrap: wrap;
	}

	.st-filter-btn {
		height: 28px;
		padding: 0 9px;
		background: transparent;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		font-size: 12px;
		cursor: pointer;
	}

	.st-filter-btn:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.st-filter-btn.active {
		border-color: var(--accent);
		color: var(--text-bright);
		font-weight: 500;
	}

	.st-filter-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.st-layout {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: 16px;
		align-items: start;
		min-width: 0;
	}

	.st-list-pane,
	.st-detail-pane {
		min-width: 0;
	}

	.st-table-wrap {
		width: 100%;
		overflow-x: auto;
	}

	.st-table {
		width: 100%;
		border-collapse: collapse;
	}

	.st-table th {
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

	.st-table td {
		padding: 6px 8px;
		border-bottom: 1px solid var(--border-subtle);
		vertical-align: top;
	}

	.st-tr {
		cursor: pointer;
	}

	.st-tr:hover td {
		background: var(--bg-hover);
	}

	.st-tr.selected td {
		background: var(--bg-selected);
	}

	.st-tr.selected td:first-child {
		box-shadow: inset 2px 0 0 var(--accent);
	}

	.st-row-btn {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 1px;
		width: 100%;
		padding: 0;
		background: transparent;
		border: 0;
		color: inherit;
		text-align: left;
		cursor: pointer;
	}

	.st-row-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: var(--radius-xs);
	}

	.st-claim-name {
		color: var(--text-bright);
		font-weight: 500;
		overflow-wrap: anywhere;
	}

	.st-claim-ns {
		font-size: 11px;
		color: var(--text-dim);
	}

	.st-claim-inline-meta {
		display: none;
		font-size: 11px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.st-sub-flag {
		display: block;
		font-size: 11px;
		line-height: 1.2;
	}

	.st-detail-pane {
		border-top: 1px solid var(--border);
		padding-top: 10px;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.st-detail-head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
	}

	.st-chain-crumb {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		font-size: 11px;
		margin-bottom: 3px;
	}

	.st-chain-focus {
		color: var(--text-bright);
		font-weight: 600;
	}

	.st-detail-title {
		margin: 0;
		font-size: 14px;
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.st-detail-ns {
		font-size: 11.5px;
	}

	.st-binding-summary {
		font-size: 12px;
		font-weight: 500;
		white-space: nowrap;
	}

	.st-step {
		border-top: 1px solid var(--border-subtle);
		padding-top: 8px;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.st-step-title {
		margin: 0;
		font-size: 12px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.st-step-note {
		margin: 0;
		font-size: 12px;
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.st-kv {
		margin: 0;
		display: grid;
		grid-template-columns: 124px minmax(0, 1fr);
		gap: 3px 10px;
		font-size: 12px;
	}

	.st-kv dt {
		color: var(--text-muted);
	}

	.st-kv dd {
		margin: 0;
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.st-consumers {
		margin: 0;
		padding: 0;
		list-style: none;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.st-consumer-item {
		border-top: 1px solid var(--border-subtle);
		padding-top: 6px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.st-consumer-item:first-child {
		border-top: 0;
		padding-top: 0;
	}

	.st-consumer-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
	}

	.st-consumer-name {
		font-weight: 500;
	}

	.st-consumer-node {
		font-size: 11.5px;
		display: flex;
		align-items: baseline;
		gap: 5px;
		flex-wrap: wrap;
	}

	.st-pod-warn {
		margin: 0;
		font-size: 11.5px;
		color: var(--status-warn);
		line-height: 1.35;
		overflow-wrap: anywhere;
	}

	.st-events {
		margin: 0;
		padding: 0;
		list-style: none;
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.st-event-row {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr) auto auto;
		gap: 8px;
		align-items: baseline;
		font-size: 12px;
	}

	.st-event-time {
		font-size: 11px;
		white-space: nowrap;
	}

	.st-event-reason {
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.st-event-type {
		font-size: 11px;
	}

	.st-link {
		color: var(--text-bright);
		text-decoration: none;
		overflow-wrap: anywhere;
	}

	.st-link:hover {
		text-decoration: underline;
		text-underline-offset: 2px;
	}

	.st-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: var(--radius-xs);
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

	.col-class,
	.col-pv {
		overflow-wrap: anywhere;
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

	@container storage (min-width: 980px) {
		.st-layout {
			grid-template-columns: minmax(0, 1.05fr) minmax(0, 1fr);
		}
	}

	@container storage (min-width: 980px) and (max-width: 1280px) {
		.st-table .col-class,
		.st-table .col-pv {
			display: none;
		}

		.st-claim-inline-meta {
			display: block;
		}
	}

	@container storage (max-width: 720px) {
		.st-table .col-class,
		.st-table .col-pv {
			display: none;
		}

		.st-claim-inline-meta {
			display: block;
		}
	}

	@container storage (max-width: 540px) {
		.st-table-wrap {
			overflow-x: visible;
		}

		.st-table {
			display: block;
		}

		.st-table thead {
			position: absolute;
			width: 1px;
			height: 1px;
			overflow: hidden;
			clip: rect(0, 0, 0, 0);
			white-space: nowrap;
		}

		.st-table tbody {
			display: block;
			border-top: 1px solid var(--border);
		}

		.st-tr {
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			gap: 3px 10px;
			padding: 8px 0;
			border-bottom: 1px solid var(--border-subtle);
		}

		.st-table td {
			display: flex;
			align-items: baseline;
			gap: 5px;
			padding: 0;
			border: 0;
		}

		.cell-claim {
			grid-column: 1 / -1;
		}

		.st-table td[data-label]:not(.cell-claim)::before {
			content: attr(data-label) ':';
			color: var(--text-dim);
			font-family: var(--font-sans);
			font-size: 11px;
		}

		.st-kv {
			grid-template-columns: minmax(0, 1fr);
			gap: 2px;
		}

		.st-event-row {
			grid-template-columns: minmax(0, 1fr) auto;
		}
	}
</style>
