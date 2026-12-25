<script lang="ts">
	import { untrack } from 'svelte';
	import { get } from 'svelte/store';
	import { beforeNavigate, goto } from '$app/navigation';
	import { Check, Plus, RefreshCw, Search, ShieldAlert, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import { helmPath, listHelm, type HelmRelease } from '$lib/api/helm';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '$lib/stores/clusters';
	import { activeClusterProtection } from '$lib/stores/protection';
	import { localeStore, pluralizeLocale, tr } from '$lib/i18n';
	import HelmChartDialog from './HelmChartDialog.svelte';
	import {
		assignHelmRowKeys,
		buildHelmDetailHref,
		buildHelmStatusBuckets,
		classifyHelmError,
		defaultHelmSortDirection,
		filterAndSortHelmReleases,
		formatHelmChart,
		formatHelmExactTime,
		formatHelmRelativeAge,
		getHelmStatusBucketId,
		getHelmStatusClass,
		normalizeHelmListResponse,
		normalizeNamespaceParam,
		sanitizeNamespaceList,
		type HelmErrorInfo,
		type HelmSortColumn,
		type HelmSortDirection,
		type HelmStatusBucketId
	} from './helmListModel';

	interface Props {
		clusterId: string;
		namespace: string;
	}

	let { clusterId, namespace: namespaceProp }: Props = $props();

	let loc = $derived($localeStore);
	let namespace = $derived(normalizeNamespaceParam(namespaceProp));

	let releases = $state<HelmRelease[]>([]);
	let skipped = $state(0);
	let actionsAllowed = $state(false);
	let loading = $state(true);
	let hasLoaded = $state(false);
	let errorState = $state<HelmErrorInfo | null>(null);
	let checkedAt = $state(Date.now());
	let loadedScopeKey = $state('');
	let installOpen = $state(false);
	let installTriggerEl: HTMLElement | null = null;
	let installedNotice = $state<{ namespace: string; name: string } | null>(null);

	let clusterProtected = $derived($activeClusterProtection?.protected === true);
	let canInstall = $derived(Boolean(clusterId) && hasLoaded && actionsAllowed);
	let installBlocked = $derived(loading || clusterProtected);

	let searchQuery = $state('');
	let statusFilter = $state<HelmStatusBucketId | ''>('');
	let sortColumn = $state<HelmSortColumn>('name');
	let sortDirection = $state<HelmSortDirection>('asc');

	let searchInput = $state<HTMLInputElement | undefined>(undefined);
	let tableContainer = $state<HTMLDivElement | undefined>(undefined);

	let releaseAbortController: AbortController | null = null;
	let releaseRequestGen = 0;
	let nsAbortController: AbortController | null = null;
	let nsRequestGen = 0;

	let hadActiveSearch = false;
	let searchAnnouncement = $state('');

	async function loadNamespaces(cId: string) {
		const gen = ++nsRequestGen;
		nsAbortController?.abort();
		const controller = new AbortController();
		nsAbortController = controller;

		try {
			const res = await api.getAllResources(cId, 'namespaces', '_cluster', controller.signal);
			if (gen !== nsRequestGen || controller.signal.aborted) return;
			availableNamespacesStore.set(sanitizeNamespaceList(res.items));
			namespacesForbiddenStore.set(false);
		} catch (err: unknown) {
			if (gen !== nsRequestGen || controller.signal.aborted) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			availableNamespacesStore.set([]);
			if (err instanceof ApiClientError && err.status === 403) {
				namespacesForbiddenStore.set(true);
			} else {
				namespacesForbiddenStore.set(false);
			}
		}
	}

	async function loadReleases(cId: string, ns: string, scopeKey: string, resetScope: boolean) {
		const gen = ++releaseRequestGen;
		releaseAbortController?.abort();
		const controller = new AbortController();
		releaseAbortController = controller;

		if (resetScope) {
			loadedScopeKey = scopeKey;
			releases = [];
			skipped = 0;
			actionsAllowed = false;
			hasLoaded = false;
			errorState = null;
			statusFilter = '';
			installOpen = false;
			installedNotice = null;
			activeResourceCount.set(null);
		}

		loading = true;
		errorState = null;

		try {
			const raw = await listHelm(cId, ns, controller.signal);
			if (gen !== releaseRequestGen || controller.signal.aborted) return;
			const normalized = normalizeHelmListResponse(raw);
			releases = normalized.items;
			skipped = normalized.skipped;
			actionsAllowed = Boolean(raw?.actions);
			if (!actionsAllowed) {
				installOpen = false;
			}
			checkedAt = Date.now();
			hasLoaded = true;
			loadedScopeKey = scopeKey;
			activeResourceCount.set(normalized.items.length);
		} catch (err: unknown) {
			if (gen !== releaseRequestGen || controller.signal.aborted) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			releases = [];
			skipped = 0;
			actionsAllowed = false;
			installOpen = false;
			hasLoaded = false;
			activeResourceCount.set(null);
			errorState = classifyHelmError(err);
		} finally {
			if (gen === releaseRequestGen && !controller.signal.aborted) {
				loading = false;
			}
		}
	}

	$effect(() => {
		const cId = clusterId;
		if (!cId) {
			nsRequestGen++;
			nsAbortController?.abort();
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
			activeResourceCount.set(null);
			return;
		}
		if (get(activeClusterId) !== cId) {
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
		}
		activeClusterId.set(cId);
		isCurrentResourceClusterScoped.set(false);
		untrack(() => {
			void loadNamespaces(cId);
		});
		return () => {
			nsRequestGen++;
			nsAbortController?.abort();
		};
	});

	$effect(() => {
		const cId = clusterId;
		const ns = namespace;
		if (!cId) {
			releaseRequestGen++;
			releaseAbortController?.abort();
			releases = [];
			skipped = 0;
			actionsAllowed = false;
			installOpen = false;
			installedNotice = null;
			hasLoaded = false;
			loading = false;
			errorState = null;
			loadedScopeKey = '';
			activeResourceCount.set(null);
			return;
		}
		const scopeKey = JSON.stringify([cId, ns]);
		const resetScope = scopeKey !== untrack(() => loadedScopeKey);
		untrack(() => {
			void loadReleases(cId, ns, scopeKey, resetScope);
		});
		return () => {
			releaseRequestGen++;
			releaseAbortController?.abort();
		};
	});

	let statusBuckets = $derived(buildHelmStatusBuckets(releases, loc, statusFilter));
	let showStatusRow = $derived(
		releases.length > 0 && (statusBuckets.length > 1 || statusFilter !== '')
	);

	let statusSummary = $derived.by(() => {
		let failed = 0;
		let pending = 0;
		for (const item of releases) {
			const bucket = getHelmStatusBucketId(item.status);
			if (bucket === 'failed') failed++;
			else if (bucket === 'pending') pending++;
		}
		return { failed, pending };
	});

	let trimmedSearch = $derived(searchQuery.trim());
	let hasActiveFilter = $derived(trimmedSearch.length > 0 || statusFilter !== '');

	let filteredReleases = $derived(
		filterAndSortHelmReleases(releases, {
			searchQuery,
			statusFilter,
			sortColumn,
			sortDirection
		})
	);

	let displayRows = $derived(assignHelmRowKeys(filteredReleases));

	$effect(() => {
		if (!hasLoaded) {
			searchAnnouncement = '';
			hadActiveSearch = false;
			return;
		}
		if (trimmedSearch || statusFilter) {
			hadActiveSearch = true;
			searchAnnouncement =
				filteredReleases.length === 0
					? tr(loc, 'Совпадений не найдено', 'No matching releases')
					: tr(
							loc,
							`Показано ${filteredReleases.length} из ${releases.length}`,
							`Showing ${filteredReleases.length} of ${releases.length}`
						);
		} else if (hadActiveSearch) {
			hadActiveSearch = false;
			searchAnnouncement = tr(
				loc,
				`Фильтры сброшены, показано ${releases.length}`,
				`Filters cleared, showing ${releases.length}`
			);
		} else {
			searchAnnouncement = '';
		}
	});

	let errorCopy = $derived.by(() => {
		if (!errorState) return null;
		const scopeLabel =
			namespace === '*'
				? tr(loc, 'во всех namespaces', 'across all namespaces')
				: tr(loc, `в namespace «${namespace}»`, `in namespace "${namespace}"`);

		switch (errorState.kind) {
			case 'forbidden':
				return {
					title: tr(
						loc,
						'403 · Нет прав на чтение Helm Secrets',
						'403 · Forbidden to list Helm Secrets'
					),
					message: tr(
						loc,
						`У текущей учётной записи нет RBAC-права list на Secrets ${scopeLabel}. Helm хранит релизы в Secrets (owner=helm) — выберите доступный namespace в верхней панели или запросите права на чтение Secrets.`,
						`Your identity lacks RBAC list permission on Secrets ${scopeLabel}. Helm stores releases in Secrets (owner=helm) — select an accessible namespace in the top bar or request Secret read access.`
					)
				};
			case 'unauthorized':
				return {
					title: tr(loc, '401 · Ошибка авторизации', '401 · Authentication failed'),
					message: tr(
						loc,
						'Кластер Kubernetes не подтвердил учётные данные подключения.',
						'The Kubernetes cluster did not authenticate this connection.'
					)
				};
			case 'tls':
				return {
					title: tr(loc, 'Ошибка TLS-сертификата', 'TLS certificate error'),
					message: tr(
						loc,
						'Не удалось установить защищённое TLS-соединение с Kubernetes API сервером.',
						'Failed to establish a secure TLS connection to the Kubernetes API server.'
					)
				};
			case 'offline':
				return {
					title: tr(loc, 'Кластер недоступен', 'Cluster unavailable'),
					message: tr(
						loc,
						'Kubernetes API сервер не отвечает или соединение прервано.',
						'The Kubernetes API server is not responding or the connection was interrupted.'
					)
				};
			case 'limit':
				return {
					title: tr(loc, 'Превышен лимит Helm Secrets', 'Helm Secret limit exceeded'),
					message: tr(
						loc,
						`Слишком много Secrets релиза Helm ${scopeLabel}. Выберите конкретный namespace в верхней панели.`,
						`Too many Helm release Secrets ${scopeLabel}. Select a specific namespace in the top bar.`
					)
				};
			default:
				return {
					title: tr(loc, 'Не удалось загрузить релизы Helm', 'Failed to load Helm releases'),
					message: tr(
						loc,
						'Проверьте доступность кластера и повторите запрос.',
						'Check cluster availability and retry the request.'
					)
				};
		}
	});

	function handleRefresh() {
		if (!clusterId || loading) return;
		const scopeKey = JSON.stringify([clusterId, namespace]);
		void loadReleases(clusterId, namespace, scopeKey, false);
	}

	function openInstallDialog(event: MouseEvent) {
		if (!canInstall || installBlocked) return;
		installTriggerEl = event.currentTarget as HTMLElement | null;
		installedNotice = null;
		installOpen = true;
	}

	function closeInstallDialog() {
		installOpen = false;
		const el = installTriggerEl;
		installTriggerEl = null;
		if (el && el.isConnected) {
			el.focus({ preventScroll: true });
		}
	}

	function handleInstallDone(result: { namespace: string; name: string }) {
		installOpen = false;
		installTriggerEl = null;
		installedNotice = result;
		const scopeKey = JSON.stringify([clusterId, namespace]);
		void loadReleases(clusterId, namespace, scopeKey, false);
	}

	beforeNavigate(() => {
		installOpen = false;
	});

	$effect(() => {
		if (clusterProtected && installOpen) {
			installOpen = false;
		}
	});

	function handleSort(column: HelmSortColumn) {
		if (sortColumn === column) {
			sortDirection = sortDirection === 'asc' ? 'desc' : 'asc';
		} else {
			sortColumn = column;
			sortDirection = defaultHelmSortDirection(column);
		}
	}

	function toggleStatusFilter(id: HelmStatusBucketId) {
		statusFilter = statusFilter === id ? '' : id;
	}

	function clearSearch() {
		searchQuery = '';
		searchInput?.focus({ preventScroll: true });
	}

	function resetAllFilters() {
		searchQuery = '';
		statusFilter = '';
		searchInput?.focus({ preventScroll: true });
	}

	function handleSearchKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape' && searchQuery) {
			event.preventDefault();
			event.stopPropagation();
			clearSearch();
		}
	}

	function releaseHref(release: HelmRelease): string {
		return buildHelmDetailHref(helmPath(clusterId, release.namespace, release.name), namespace);
	}

	function handleRowClick(event: MouseEvent, href: string) {
		if (event.defaultPrevented || event.button !== 0) return;
		if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
		const target = event.target as Element | null;
		if (target?.closest('a, button, input, select, textarea, [role="button"]')) return;
		const selection = typeof window !== 'undefined' ? window.getSelection() : null;
		if (selection && selection.toString().trim().length > 0) return;
		void goto(href);
	}

	function handleLinkKeydown(event: KeyboardEvent, index: number) {
		if (
			event.key !== 'ArrowDown' &&
			event.key !== 'ArrowUp' &&
			event.key !== 'Home' &&
			event.key !== 'End'
		) {
			return;
		}
		if (!tableContainer) return;
		const links = Array.from(
			tableContainer.querySelectorAll<HTMLAnchorElement>('tbody a.helm-name-link')
		);
		if (links.length === 0) return;
		event.preventDefault();
		let nextIdx = index;
		if (event.key === 'ArrowDown') nextIdx = Math.min(links.length - 1, index + 1);
		else if (event.key === 'ArrowUp') nextIdx = Math.max(0, index - 1);
		else if (event.key === 'Home') nextIdx = 0;
		else if (event.key === 'End') nextIdx = links.length - 1;
		links[nextIdx]?.focus();
	}

	function chartTooltip(release: HelmRelease): string {
		const chart = formatHelmChart(release);
		const app = (release.appVersion ?? '').trim();
		if (app && chart !== '—') return `${chart} · app ${app}`;
		if (app) return `app ${app}`;
		return chart;
	}
</script>

<section class="res-view helm-view" aria-labelledby="helm-page-title">
	<header class="page-header helm-header">
		<div class="page-header-row helm-toolbar">
			<div class="toolbar-heading">
				<div class="page-title-wrap">
					<h1 id="helm-page-title" class="page-title">{tr(loc, 'Релизы Helm', 'Helm Releases')}</h1>
					{#if hasLoaded}
						<span
							class="page-count-badge tabular-num"
							aria-label={hasActiveFilter
								? tr(
										loc,
										`Показано ${filteredReleases.length} из ${releases.length}`,
										`Showing ${filteredReleases.length} of ${releases.length}`
									)
								: tr(loc, `Всего релизов: ${releases.length}`, `Total releases: ${releases.length}`)}
						>
							{hasActiveFilter ? `${filteredReleases.length}/${releases.length}` : releases.length}
						</span>
					{/if}
				</div>

				<div class="page-summary-line">
					<span class="page-summary-scope" class:helm-mono={namespace !== '*'}>
						{namespace === '*' ? tr(loc, 'все namespaces', 'all namespaces') : namespace}
					</span>
					{#if hasLoaded && statusSummary.failed > 0}
						<span class="page-summary-sep" aria-hidden="true">·</span>
						<span class="helm-summary-error tabular-num">
							{statusSummary.failed}
							{pluralizeLocale(loc, statusSummary.failed, ['ошибка', 'ошибки', 'ошибок'], ['failed', 'failed'])}
						</span>
					{/if}
					{#if hasLoaded && statusSummary.pending > 0}
						<span class="page-summary-sep" aria-hidden="true">·</span>
						<span class="helm-summary-warn tabular-num">
							{statusSummary.pending}
							{pluralizeLocale(loc, statusSummary.pending, ['в процессе', 'в процессе', 'в процессе'], ['pending', 'pending'])}
						</span>
					{/if}
				</div>
			</div>

			<div class="page-actions-bar">
				<div class="search-filter-box">
					<Search size={14} class="helm-search-icon" aria-hidden="true" />
					<input
						type="search"
						id="helm-search-input"
						bind:this={searchInput}
						bind:value={searchQuery}
						onkeydown={handleSearchKeydown}
						aria-label={tr(loc, 'Поиск релизов Helm', 'Filter Helm releases')}
						placeholder={tr(
							loc,
							'Имя, namespace, чарт, статус…',
							'Name, namespace, chart, status…'
						)}
					/>
					{#if searchQuery}
						<button
							type="button"
							class="btn-ghost helm-search-clear"
							aria-label={tr(loc, 'Очистить поиск', 'Clear filter')}
							title={tr(loc, 'Очистить поиск', 'Clear filter')}
							onclick={clearSearch}
						>
							<X size={12} aria-hidden="true" />
						</button>
					{/if}
				</div>

				{#if canInstall}
					<button
						type="button"
						class="btn btn-sm btn-primary helm-install-btn"
						disabled={installBlocked}
						title={clusterProtected
							? tr(
									loc,
									'Кластер защищён от изменений. Отключите защиту в параметрах подключения.',
									'This cluster is protected against changes. Unlock it in connection settings.'
								)
							: tr(loc, 'Установить чарт из локального .tgz', 'Install chart from local .tgz')}
						onclick={openInstallDialog}
					>
						<Plus size={14} aria-hidden="true" />
						<span>{tr(loc, 'Установить', 'Install')}</span>
					</button>
				{/if}

				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					disabled={loading || !clusterId}
					aria-label={tr(loc, 'Обновить список релизов', 'Refresh releases list')}
					title={tr(loc, 'Обновить список', 'Refresh list')}
					onclick={handleRefresh}
				>
					<RefreshCw size={14} class={loading ? 'spinning' : ''} aria-hidden="true" />
					<span>{tr(loc, 'Обновить', 'Refresh')}</span>
				</button>
			</div>
		</div>

		{#if showStatusRow}
			<div class="status-row">
				<div class="status-filter-bar" role="group" aria-label={tr(loc, 'Фильтр по статусу', 'Filter by status')}>
					<button
						type="button"
						class="status-filter-btn"
						aria-pressed={statusFilter === ''}
						onclick={() => (statusFilter = '')}
					>
						<span>{tr(loc, 'Все', 'All')}</span>
						<span class="status-filter-count tabular-num">{releases.length}</span>
					</button>
					{#each statusBuckets as bucket (bucket.id)}
						<button
							type="button"
							class="status-filter-btn"
							aria-pressed={statusFilter === bucket.id}
							onclick={() => toggleStatusFilter(bucket.id)}
						>
							<span class="status-dot-sm status-dot-{bucket.tone}" aria-hidden="true"></span>
							<span>{bucket.label}</span>
							<span class="status-filter-count tabular-num">{bucket.count}</span>
						</button>
					{/each}
				</div>
			</div>
		{/if}
	</header>

	{#if canInstall && clusterProtected}
		<div class="helm-notice" role="status">
			<ShieldAlert size={14} class="helm-notice-icon" aria-hidden="true" />
			<span>
				{tr(
					loc,
					'Кластер защищён от изменений: установка Helm-чартов отключена.',
					'Cluster is protected against changes: Helm install is disabled.'
				)}
			</span>
		</div>
	{/if}

	{#if installedNotice}
		<div class="helm-notice helm-notice-success" role="status">
			<Check size={14} class="helm-notice-icon" aria-hidden="true" />
			<span>
				{tr(
					loc,
					`Релиз ${installedNotice.namespace}/${installedNotice.name} установлен.`,
					`Release ${installedNotice.namespace}/${installedNotice.name} installed.`
				)}
				<a
					class="helm-notice-link"
					href={buildHelmDetailHref(
						helmPath(clusterId, installedNotice.namespace, installedNotice.name),
						namespace
					)}
				>
					{tr(loc, 'Открыть релиз', 'Open release')}
				</a>
			</span>
			<button
				type="button"
				class="helm-notice-dismiss"
				aria-label={tr(loc, 'Скрыть уведомление', 'Dismiss notice')}
				onclick={() => (installedNotice = null)}
			>
				<X size={12} aria-hidden="true" />
			</button>
		</div>
	{/if}

	{#if hasLoaded && skipped > 0}
		<div class="helm-notice" role="status">
			<ShieldAlert size={14} class="helm-notice-icon" aria-hidden="true" />
			<span>
				{tr(
					loc,
					`Пропущено записей: ${skipped} — часть Secrets релиза Helm не удалось прочитать или разобрать, список может быть неполным.`,
					`Skipped ${skipped} ${skipped === 1 ? 'record' : 'records'} — some Helm release Secrets could not be parsed, so this list may be incomplete.`
				)}
			</span>
		</div>
	{/if}

	<div class="sr-only" role="status" aria-live="polite">{searchAnnouncement}</div>

	<div class="table-container helm-scroll" bind:this={tableContainer} aria-busy={loading}>
		{#if !clusterId}
			<div class="res-table-state">
				<div class="res-state-title">{tr(loc, 'Кластер не выбран', 'No cluster selected')}</div>
				<div class="res-state-desc">
					{tr(
						loc,
						'Выберите подключение в верхней панели, чтобы просмотреть релизы Helm.',
						'Select a connection in the top bar to view Helm releases.'
					)}
				</div>
			</div>
		{:else if loading && !hasLoaded}
			<div class="res-table-state res-table-loading" role="status" aria-live="polite">
				<RefreshCw size={13} class="spinning res-state-icon" aria-hidden="true" />
				<span>{tr(loc, 'Загрузка релизов Helm…', 'Loading Helm releases…')}</span>
			</div>
		{:else if errorState && errorCopy}
			<div class="res-table-state helm-error-state" role="alert">
				<div class="helm-error-head">
					<ShieldAlert size={15} aria-hidden="true" />
					<span class="res-state-title">{errorCopy.title}</span>
				</div>
				<div class="res-state-desc">{errorCopy.message}</div>
				{#if errorState.detail}
					<div class="helm-error-detail">{errorState.detail}</div>
				{/if}
				<div class="res-state-actions">
					<button type="button" class="hdr-btn" onclick={handleRefresh}>
						<RefreshCw size={13} aria-hidden="true" />
						<span>{tr(loc, 'Повторить', 'Retry')}</span>
					</button>
				</div>
			</div>
		{:else if releases.length === 0}
			<div class="res-table-state">
				<div class="res-state-title">
					{skipped > 0
						? tr(loc, 'Нет валидных релизов Helm', 'No valid Helm releases')
						: tr(loc, 'Релизы Helm не найдены', 'No Helm releases found')}
				</div>
				<div class="res-state-desc">
					{#if skipped > 0}
						{tr(
							loc,
							'В выбранной области обнаружены Secrets Helm, но все записи были пропущены (см. предупреждение выше).',
							'Helm release Secrets were found in this scope, but all records were skipped (see warning above).'
						)}
					{:else if namespace === '*'}
						{tr(
							loc,
							'Во всех доступных namespaces нет релизов Helm (Secrets с меткой owner=helm).',
							'No Helm releases (Secrets labeled owner=helm) were found across accessible namespaces.'
						)}
					{:else}
						{tr(
							loc,
							`В namespace «${namespace}» нет релизов Helm (Secrets с меткой owner=helm). Попробуйте выбрать «Все namespaces» в верхней панели.`,
							`No Helm releases (Secrets labeled owner=helm) were found in namespace "${namespace}". Try switching to "All namespaces" in the top bar.`
						)}
					{/if}
				</div>
				<div class="res-state-actions">
					{#if canInstall}
						<button
							type="button"
							class="btn btn-sm btn-primary"
							disabled={installBlocked}
							title={clusterProtected
								? tr(
										loc,
										'Кластер защищён от изменений. Отключите защиту в параметрах подключения.',
										'This cluster is protected against changes. Unlock it in connection settings.'
									)
								: undefined}
							onclick={openInstallDialog}
						>
							<Plus size={13} aria-hidden="true" />
							<span>{tr(loc, 'Установить чарт', 'Install chart')}</span>
						</button>
					{/if}
					<button type="button" class="hdr-btn hdr-btn-quiet helm-inline-action" onclick={handleRefresh}>
						<RefreshCw size={13} aria-hidden="true" />
						<span>{tr(loc, 'Обновить', 'Refresh')}</span>
					</button>
				</div>
			</div>
		{:else if filteredReleases.length === 0}
			<div class="res-table-state">
				<div class="res-state-desc">
					{#if trimmedSearch}
						{tr(loc, 'Нет совпадений по фильтру', 'No releases match')} «<span class="res-state-query">{trimmedSearch}</span>».
					{:else}
						{tr(loc, 'Нет релизов с выбранным статусом.', 'No releases match the selected status filter.')}
					{/if}
				</div>
				<div class="res-state-actions">
					<button type="button" class="hdr-btn" onclick={resetAllFilters}>
						{tr(loc, 'Сбросить фильтр', 'Clear filter')}
					</button>
				</div>
			</div>
		{:else}
			<table
				class="res-table helm-table"
				aria-label={tr(loc, 'Таблица релизов Helm', 'Helm releases table')}
			>
				<thead>
					<tr>
						<th
							scope="col"
							class="col-name"
							class:sorted-asc={sortColumn === 'name' && sortDirection === 'asc'}
							class:sorted-desc={sortColumn === 'name' && sortDirection === 'desc'}
							aria-sort={sortColumn === 'name' ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
						>
							<button type="button" class="column-sort" onclick={() => handleSort('name')}>
								{tr(loc, 'Имя', 'Name')}
							</button>
						</th>
						<th
							scope="col"
							class="col-namespace"
							class:sorted-asc={sortColumn === 'namespace' && sortDirection === 'asc'}
							class:sorted-desc={sortColumn === 'namespace' && sortDirection === 'desc'}
							aria-sort={sortColumn === 'namespace' ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
						>
							<button type="button" class="column-sort" onclick={() => handleSort('namespace')}>
								Namespace
							</button>
						</th>
						<th
							scope="col"
							class="col-status"
							class:sorted-asc={sortColumn === 'status' && sortDirection === 'asc'}
							class:sorted-desc={sortColumn === 'status' && sortDirection === 'desc'}
							aria-sort={sortColumn === 'status' ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
						>
							<button type="button" class="column-sort" onclick={() => handleSort('status')}>
								{tr(loc, 'Статус', 'Status')}
							</button>
						</th>
						<th
							scope="col"
							class="col-chart"
							class:sorted-asc={sortColumn === 'chart' && sortDirection === 'asc'}
							class:sorted-desc={sortColumn === 'chart' && sortDirection === 'desc'}
							aria-sort={sortColumn === 'chart' ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
						>
							<button type="button" class="column-sort" onclick={() => handleSort('chart')}>
								Chart
							</button>
						</th>
						<th
							scope="col"
							class="col-revision col-right"
							class:sorted-asc={sortColumn === 'revision' && sortDirection === 'asc'}
							class:sorted-desc={sortColumn === 'revision' && sortDirection === 'desc'}
							aria-sort={sortColumn === 'revision' ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
						>
							<button type="button" class="column-sort" onclick={() => handleSort('revision')}>
								{tr(loc, 'Ревизия', 'Revision')}
							</button>
						</th>
						<th
							scope="col"
							class="col-updated col-right"
							class:sorted-asc={sortColumn === 'updated' && sortDirection === 'asc'}
							class:sorted-desc={sortColumn === 'updated' && sortDirection === 'desc'}
							aria-sort={sortColumn === 'updated' ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
						>
							<button type="button" class="column-sort" onclick={() => handleSort('updated')}>
								{tr(loc, 'Обновлён', 'Updated')}
							</button>
						</th>
					</tr>
				</thead>
				<tbody>
					{#each displayRows as row, rowIdx (row.key)}
						{@const rel = row.release}
						{@const href = releaseHref(rel)}
						{@const statusLabel = rel.status?.trim() || 'unknown'}
						{@const statusClass = getHelmStatusClass(rel.status)}
						{@const exactTime = formatHelmExactTime(rel.updated, loc)}
						{@const relativeAge = formatHelmRelativeAge(rel.updated, checkedAt)}
						{@const chartTitle = chartTooltip(rel)}
						<tr class="res-row" onclick={(e) => handleRowClick(e, href)}>
							<td class="helm-cell-name">
								<a
									class="res-link helm-name-link"
									{href}
									title={`${rel.namespace}/${rel.name}`}
									onkeydown={(e) => handleLinkKeydown(e, rowIdx)}
								>
									{rel.name}
								</a>
							</td>
							<td class="res-col-mono res-col-muted helm-cell-ns" title={rel.namespace}>
								<span class="helm-mobile-label" aria-hidden="true">Namespace</span>
								<span class="helm-cell-val">{rel.namespace || '—'}</span>
							</td>
							<td class="helm-cell-status">
								<span class="helm-mobile-label" aria-hidden="true">{tr(loc, 'Статус', 'Status')}</span>
								<span class="resource-status-value helm-status-val {statusClass}" title={statusLabel}>
									{statusLabel}
								</span>
							</td>
							<td class="res-col-mono helm-cell-chart" title={chartTitle}>
								<span class="helm-mobile-label" aria-hidden="true">Chart</span>
								<span class="helm-cell-val">
									{#if rel.chart?.trim()}
										<span class="helm-chart-name">{rel.chart}</span>{#if rel.chartVersion?.trim()}<span class="helm-chart-ver">-{rel.chartVersion}</span>{/if}
									{:else if rel.chartVersion?.trim()}
										<span class="helm-chart-ver">{rel.chartVersion}</span>
									{:else}
										<span class="helm-cell-empty">—</span>
									{/if}
								</span>
							</td>
							<td class="res-col-mono col-right tabular-num helm-cell-rev">
								<span class="helm-mobile-label" aria-hidden="true">{tr(loc, 'Ревизия', 'Revision')}</span>
								<span class="helm-cell-val">{Number.isFinite(rel.revision) ? rel.revision : '—'}</span>
							</td>
							<td class="res-col-muted col-right tabular-num helm-cell-updated">
								<span class="helm-mobile-label" aria-hidden="true">{tr(loc, 'Обновлён', 'Updated')}</span>
								<span class="helm-cell-val">
									{#if exactTime}
										<time datetime={rel.updated} title={exactTime}>{relativeAge}</time>
									{:else}
										<span class="helm-cell-empty">—</span>
									{/if}
								</span>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		{/if}
	</div>
</section>

{#if installOpen && canInstall && !installBlocked}
	<HelmChartDialog
		{clusterId}
		action="install"
		initialNamespace={namespace}
		availableNamespaces={$availableNamespacesStore}
		{clusterProtected}
		onClose={closeInstallDialog}
		onDone={handleInstallDone}
	/>
{/if}

<style>
	.helm-view {
		container-type: inline-size;
		container-name: helmview;
		display: flex;
		flex-direction: column;
		flex: 1;
		min-width: 0;
		min-height: 0;
		overflow: hidden;
		background: var(--bg-main);
	}

	.helm-header {
		padding: 0;
		gap: 0;
		border-bottom: 1px solid var(--border);
		background: var(--bg-main);
	}

	.helm-toolbar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 8px 12px;
		min-height: 44px;
		padding: 8px 16px;
	}

	.toolbar-heading {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 2px 10px;
		min-width: 0;
		flex: 1 1 auto;
	}

	.page-title {
		font-size: 15px;
		font-weight: 600;
		line-height: 1.25;
		letter-spacing: -0.015em;
		color: var(--text-bright);
		white-space: nowrap;
	}

	.page-count-badge {
		font-size: 12px;
		font-weight: 400;
		line-height: 1;
		color: var(--text-muted);
		flex-shrink: 0;
	}

	.page-summary-line {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 2px 6px;
		min-width: 0;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.helm-mono {
		font-family: var(--font-mono);
	}

	.helm-summary-error {
		color: var(--status-error);
		font-weight: 500;
	}

	.helm-summary-warn {
		color: var(--status-warn);
		font-weight: 500;
	}

	.helm-view :global(.helm-search-icon) {
		color: var(--text-muted);
		margin-right: 6px;
		flex-shrink: 0;
	}

	.helm-search-clear {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 18px;
		height: 18px;
		padding: 0;
		cursor: pointer;
		flex-shrink: 0;
	}

	.helm-view .page-actions-bar {
		flex-wrap: nowrap;
		gap: 6px;
		margin-left: auto;
	}

	.helm-view .search-filter-box {
		flex: 0 1 240px;
		width: 240px;
		min-width: 130px;
		padding: 0 7px;
	}

	.status-row {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 0 16px;
		padding: 0 16px;
		min-height: 32px;
		border-top: 1px solid var(--border-subtle);
		background: var(--bg-main);
	}

	.status-row .status-filter-bar {
		display: flex;
		align-items: stretch;
		flex-wrap: wrap;
		gap: 0 4px;
		min-width: 0;
		margin-left: -5px;
	}

	.status-row .status-filter-btn {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		height: 32px;
		padding: 2px 5px 0;
		border: 0;
		border-bottom: 2px solid transparent;
		border-radius: 0;
		background: transparent;
		font-size: 12px;
		font-weight: 400;
		line-height: 1;
		color: var(--text-muted);
		white-space: nowrap;
		cursor: pointer;
		flex-shrink: 0;
	}

	.status-row .status-filter-btn:hover {
		background: transparent;
		color: var(--text-bright);
	}

	.status-row .status-filter-btn:hover:not([aria-pressed='true']) {
		border-bottom-color: var(--border-hover);
	}

	.status-row .status-filter-btn[aria-pressed='true'] {
		background: transparent;
		border-color: transparent;
		border-bottom-color: var(--accent);
		color: var(--text-bright);
		font-weight: 500;
	}

	.status-row .status-filter-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
		border-radius: var(--radius-xs);
	}

	.status-row .status-dot-sm {
		width: 5px;
		height: 5px;
		flex-shrink: 0;
	}

	.status-row .status-filter-count {
		font-size: 11px;
		color: var(--text-dim);
	}

	.status-row .status-filter-btn[aria-pressed='true'] .status-filter-count {
		color: var(--text-muted);
	}

	.helm-notice {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		padding: 7px 16px;
		background: var(--badge-warning-bg);
		border-bottom: 1px solid var(--border);
		border-left: 3px solid var(--status-warn);
		color: var(--status-warn);
		font-size: 12px;
		line-height: 1.4;
		flex-shrink: 0;
		overflow-wrap: anywhere;
	}

	.helm-notice :global(.helm-notice-icon) {
		flex-shrink: 0;
		margin-top: 2px;
	}

	.helm-notice-success {
		background: var(--badge-success-bg);
		border-left-color: var(--status-running);
		color: var(--status-running);
		align-items: center;
	}

	.helm-notice-link {
		margin-left: 8px;
		color: var(--text-bright);
		text-decoration: underline;
		text-underline-offset: 2px;
		font-weight: 500;
	}

	.helm-notice-dismiss {
		margin-left: auto;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 22px;
		height: 22px;
		border-radius: var(--radius-xs);
		color: var(--text-muted);
		cursor: pointer;
		flex-shrink: 0;
	}

	.helm-notice-dismiss:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.helm-install-btn {
		flex-shrink: 0;
	}

	.helm-scroll {
		flex: 1 1 0%;
		min-height: 0;
		min-width: 0;
		overflow: auto;
	}

	.helm-error-state {
		border-left: 3px solid var(--status-error);
		background: var(--badge-danger-bg);
	}

	.helm-error-head {
		display: flex;
		align-items: center;
		gap: 7px;
		color: var(--status-error);
	}

	.helm-error-detail {
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
		max-width: 72ch;
	}

	.helm-inline-action {
		border-color: var(--border);
		color: var(--text);
	}

	.helm-table {
		table-layout: fixed;
		width: 100%;
		min-width: 680px;
	}

	.helm-table th.col-name {
		width: 24%;
	}

	.helm-table th.col-namespace {
		width: 16%;
	}

	.helm-table th.col-status {
		width: 16%;
	}

	.helm-table th.col-chart {
		width: 24%;
	}

	.helm-table th.col-revision {
		width: 9%;
	}

	.helm-table th.col-updated {
		width: 11%;
	}

	.helm-table th.col-right,
	.helm-table td.col-right {
		text-align: right;
	}

	.helm-table td {
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.helm-name-link {
		display: inline-block;
		max-width: calc(100% + 8px);
		padding: 3px 4px;
		margin: -3px -4px;
		overflow: hidden;
		text-overflow: ellipsis;
		vertical-align: middle;
		border-radius: var(--radius-xs);
	}

	.helm-name-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
	}

	.helm-chart-name {
		color: var(--text);
	}

	.helm-chart-ver {
		color: var(--text-muted);
	}

	.helm-cell-empty {
		color: var(--text-dim);
	}

	.helm-status-val {
		display: inline-block;
		max-width: 100%;
		overflow: hidden;
		text-overflow: ellipsis;
		vertical-align: middle;
	}

	.helm-mobile-label {
		display: none;
		color: var(--text-muted);
		font-family: var(--font-sans);
		font-size: 11.5px;
	}

	@container helmview (min-width: 681px) {
		.page-summary-line {
			border-left: 1px solid var(--border);
			padding-left: 10px;
		}

		.status-row .status-filter-bar {
			margin-bottom: -1px;
		}
	}

	@container helmview (max-width: 720px) {
		.helm-table {
			min-width: 0;
			table-layout: auto;
		}

		.helm-table thead {
			position: absolute;
			width: 1px;
			height: 1px;
			overflow: hidden;
			clip-path: inset(50%);
			white-space: nowrap;
		}

		.helm-table tbody,
		.helm-table tr {
			display: block;
		}

		.helm-table tr {
			padding: 10px 16px;
			border-bottom: 1px solid var(--border-subtle);
		}

		.helm-view .helm-table td,
		.helm-view .helm-table td:first-child,
		.helm-view .helm-table td:last-child {
			display: grid;
			grid-template-columns: 96px minmax(0, 1fr);
			gap: 8px;
			align-items: baseline;
			height: auto;
			min-height: 22px;
			padding: 2px 0;
			border-bottom: 0;
			white-space: normal;
			overflow-wrap: anywhere;
			text-align: left;
		}

		.helm-view .helm-table td.helm-cell-name {
			display: block;
			padding: 0 0 5px;
		}

		.helm-name-link {
			max-width: 100%;
			padding: 2px 0;
			margin: -2px 0;
			white-space: normal;
			overflow-wrap: anywhere;
		}

		.helm-mobile-label {
			display: block;
		}

		.helm-cell-val,
		.helm-status-val {
			min-width: 0;
			white-space: normal;
			overflow-wrap: anywhere;
		}
	}

	@container helmview (max-width: 520px) {
		.helm-toolbar {
			padding: 8px 12px;
		}

		.status-row {
			padding: 0 12px;
		}

		.helm-notice {
			padding: 7px 12px;
		}

		.helm-view .page-actions-bar {
			width: 100%;
			margin-left: 0;
			flex-wrap: wrap;
		}

		.helm-view .search-filter-box {
			flex: 1 1 140px;
			width: auto;
			min-width: 0;
		}

		.page-title {
			white-space: normal;
			overflow-wrap: anywhere;
		}
	}

	@media (max-width: 768px) {
		.helm-view .page-actions-bar {
			width: 100%;
			margin-left: 0;
			gap: 4px;
			justify-content: flex-start;
		}

		.helm-view .search-filter-box {
			flex: 1 1 144px;
			width: auto;
			min-width: 0;
			height: 40px;
		}

		.helm-view .page-actions-bar .hdr-btn-quiet {
			width: 40px;
			height: 40px;
			padding: 0;
			gap: 0;
		}

		.helm-view .page-actions-bar .hdr-btn-quiet span {
			display: none;
		}

		.status-row .status-filter-btn {
			height: auto;
			min-height: 40px;
			padding: 6px 5px 4px;
		}
	}
</style>
