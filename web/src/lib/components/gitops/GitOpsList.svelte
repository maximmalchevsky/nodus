<script lang="ts">
	import { tick, untrack } from 'svelte';
	import { get } from 'svelte/store';
	import { ChevronRight, RefreshCw, Search, ShieldAlert, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import { gitOpsActionLabel, listGitOps, type GitOpsAction, type GitOpsItem } from '$lib/api/gitops';
	import { activeClusterId, activeResourceCount, availableNamespacesStore, isCurrentResourceClusterScoped, namespacesForbiddenStore } from '$lib/stores/clusters';
	import { localeStore, tr } from '$lib/i18n';
	import GitOpsDialog from './GitOpsDialog.svelte';
	import {
		assignGitOpsRowKeys, buildGitOpsInspectorHref, classifyGitOpsError, classifyGitOpsReadFailure,
		countGitOpsFilters, describeGitOpsIssueCode, filterGitOpsRows, formatExactTime, formatRelativeAge,
		getStatusTone, groupGitOpsIssues, normalizeGitOpsResult, normalizeNamespaceParam, sanitizeNamespaceList,
		shortenRevision, type GitOpsAttentionFilter, type GitOpsErrorInfo, type GitOpsProviderFilter
	} from './gitOpsList';

	interface Props { clusterId: string; namespace: string; }
	interface DialogState { scopeKey: string; item: GitOpsItem; action: GitOpsAction; }
	interface AcceptedNotice { action: GitOpsAction; namespace: string; name: string; }

	let { clusterId, namespace: namespaceProp }: Props = $props();
	let loc = $derived($localeStore);
	let namespace = $derived(normalizeNamespaceParam(namespaceProp));
	let currentScopeKey = $derived(JSON.stringify([clusterId, namespace]));

	let items = $state<GitOpsItem[]>([]);
	let installed = $state<string[]>([]);
	let issues = $state<{ kind: string; code: string }[]>([]);
	let loading = $state(true);
	let hasLoaded = $state(false);
	let errorState = $state<GitOpsErrorInfo | null>(null);
	let checkedAt = $state(Date.now());
	let loadedScopeKey = $state('');
	let searchQuery = $state('');
	let providerFilter = $state<GitOpsProviderFilter>('');
	let attentionFilter = $state<GitOpsAttentionFilter>('');
	let expandedKey = $state<string | null>(null);
	let activeDialog = $state<DialogState | null>(null);
	let acceptedNotice = $state<AcceptedNotice | null>(null);
	let searchAnnouncement = $state('');
	let searchInput = $state<HTMLInputElement | undefined>(undefined);
	let tableContainer = $state<HTMLDivElement | undefined>(undefined);

	let dialogTriggerEl: HTMLElement | null = null;
	let listAbortController: AbortController | null = null;
	let listRequestGen = 0;
	let nsAbortController: AbortController | null = null;
	let nsRequestGen = 0;
	let hadActiveFilter = false;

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
			namespacesForbiddenStore.set(err instanceof ApiClientError && err.status === 403);
		}
	}

	async function loadItems(cId: string, ns: string, scopeKey: string, resetScope: boolean, refresh: boolean) {
		const gen = ++listRequestGen;
		listAbortController?.abort();
		const controller = new AbortController();
		listAbortController = controller;
		activeDialog = null;
		dialogTriggerEl = null;
		if (resetScope) {
			loadedScopeKey = scopeKey;
			items = []; installed = []; issues = []; hasLoaded = false; errorState = null;
			acceptedNotice = null; expandedKey = null; searchQuery = ''; providerFilter = ''; attentionFilter = '';
			activeResourceCount.set(null);
		}
		loading = true;
		errorState = null;
		try {
			const raw = await listGitOps(cId, ns, controller.signal, refresh);
			if (gen !== listRequestGen || controller.signal.aborted || scopeKey !== currentScopeKey) return;
			const res = normalizeGitOpsResult(raw);
			items = res.items; installed = res.installed; issues = res.issues;
			checkedAt = Date.now(); hasLoaded = true; loadedScopeKey = scopeKey;
			if (expandedKey && !assignGitOpsRowKeys(res.items).some((r) => r.key === expandedKey)) expandedKey = null;
			activeResourceCount.set(res.items.length === 0 && res.issues.length > 0 ? null : res.items.length);
		} catch (err: unknown) {
			if (gen !== listRequestGen || controller.signal.aborted || scopeKey !== currentScopeKey) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			items = []; installed = []; issues = []; hasLoaded = false; expandedKey = null;
			activeResourceCount.set(null);
			errorState = classifyGitOpsError(err);
		} finally {
			if (gen === listRequestGen && !controller.signal.aborted) loading = false;
		}
	}

	$effect(() => {
		const cId = clusterId;
		if (!cId) {
			nsRequestGen++; nsAbortController?.abort();
			availableNamespacesStore.set([]); namespacesForbiddenStore.set(false); activeResourceCount.set(null);
			return;
		}
		if (get(activeClusterId) !== cId) { availableNamespacesStore.set([]); namespacesForbiddenStore.set(false); }
		activeClusterId.set(cId);
		isCurrentResourceClusterScoped.set(false);
		untrack(() => { void loadNamespaces(cId); });
		return () => { nsRequestGen++; nsAbortController?.abort(); };
	});

	$effect(() => {
		const cId = clusterId, ns = namespace, scopeKey = currentScopeKey;
		if (!cId) {
			listRequestGen++; listAbortController?.abort();
			items = []; installed = []; issues = []; hasLoaded = false; loading = false; errorState = null;
			loadedScopeKey = ''; expandedKey = null; activeDialog = null; dialogTriggerEl = null; acceptedNotice = null;
			searchQuery = ''; providerFilter = ''; attentionFilter = ''; activeResourceCount.set(null);
			return;
		}
		const resetScope = scopeKey !== untrack(() => loadedScopeKey);
		untrack(() => { void loadItems(cId, ns, scopeKey, resetScope, false); });
		return () => { listRequestGen++; listAbortController?.abort(); };
	});

	let allRows = $derived(assignGitOpsRowKeys(items));
	let counts = $derived(countGitOpsFilters(items));
	let displayRows = $derived(filterGitOpsRows(allRows, { searchQuery, providerFilter, attentionFilter }));
	let trimmedSearch = $derived(searchQuery.trim());
	let hasActiveFilter = $derived(trimmedSearch.length > 0 || providerFilter !== '' || attentionFilter !== '');
	let issueGroups = $derived(groupGitOpsIssues(issues));
	let readFailureScope = $derived(classifyGitOpsReadFailure(items.length, installed, issues));
	let allIssuesForbidden = $derived(issueGroups.length === 1 && issueGroups[0]?.code === 'FORBIDDEN');
	let scopeTextRu = $derived(namespace === '*' ? 'все namespaces' : namespace);
	let scopeTextEn = $derived(namespace === '*' ? 'all namespaces' : `namespace "${namespace}"`);
	let attentionOptions = $derived<{ id: GitOpsAttentionFilter; label: string; count: number; tone?: string }[]>([
		{ id: '', label: tr(loc, 'Все', 'All'), count: items.length },
		{ id: 'attention', label: tr(loc, 'Внимание', 'Attention'), count: counts.attention, tone: 'warn' },
		{ id: 'degraded', label: 'Degraded', count: counts.degraded, tone: 'error' },
		{ id: 'outOfSync', label: 'OutOfSync', count: counts.outOfSync, tone: 'warn' },
		{ id: 'notReady', label: 'Ready=False/Unknown', count: counts.notReady, tone: 'error' },
		{ id: 'suspended', label: tr(loc, 'Пауза', 'Suspended'), count: counts.suspended, tone: 'warn' },
		{ id: 'stale', label: tr(loc, 'Устарел', 'Stale'), count: counts.stale, tone: 'warn' }
	]);

	$effect(() => {
		if (!hasLoaded || (items.length === 0 && issues.length > 0)) { searchAnnouncement = ''; hadActiveFilter = false; return; }
		if (hasActiveFilter) {
			hadActiveFilter = true;
			searchAnnouncement = displayRows.length === 0
				? tr(loc, 'Совпадений не найдено', 'No matching objects')
				: tr(loc, `Показано ${displayRows.length} из ${items.length}`, `Showing ${displayRows.length} of ${items.length}`);
		} else if (hadActiveFilter) {
			hadActiveFilter = false;
			searchAnnouncement = tr(loc, `Фильтры сброшены, показано ${items.length}`, `Filters cleared, showing ${items.length}`);
		} else { searchAnnouncement = ''; }
	});

	let errorCopy = $derived.by(() => {
		if (!errorState) return null;
		switch (errorState.kind) {
			case 'forbidden': return { title: tr(loc, '403 · Нет прав на чтение GitOps', '403 · Forbidden to list GitOps resources'), message: tr(loc, 'Проверьте RBAC-доступ к CRD Argo CD / Flux в выбранной области.', 'Check RBAC permissions for Argo CD / Flux CRDs in this scope.') };
			case 'unauthorized': return { title: tr(loc, '401 · Ошибка авторизации', '401 · Authentication failed'), message: tr(loc, 'Кластер Kubernetes не подтвердил учётные данные.', 'The Kubernetes cluster did not authenticate this connection.') };
			case 'tls': return { title: tr(loc, 'Ошибка TLS-сертификата', 'TLS certificate error'), message: tr(loc, 'Не удалось установить защищённое TLS-соединение с API сервером.', 'Failed to establish a secure TLS connection to the API server.') };
			case 'offline': return { title: tr(loc, 'Кластер недоступен', 'Cluster unavailable'), message: tr(loc, 'Kubernetes API сервер не отвечает.', 'The Kubernetes API server is not responding.') };
			default: return { title: tr(loc, 'Не удалось загрузить GitOps', 'Failed to load GitOps resources'), message: tr(loc, 'Проверьте доступность кластера и повторите запрос.', 'Check cluster availability and retry.') };
		}
	});

	const handleRefresh = () => { if (clusterId && !loading) void loadItems(clusterId, namespace, currentScopeKey, false, true); };
	const clearSearch = () => { searchQuery = ''; searchInput?.focus({ preventScroll: true }); };
	const resetFilters = () => { searchQuery = ''; providerFilter = ''; attentionFilter = ''; searchInput?.focus({ preventScroll: true }); };
	const toggleRow = (key: string) => { expandedKey = expandedKey === key ? null : key; };
	function handleSearchKeydown(event: KeyboardEvent) { if (event.key === 'Escape' && searchQuery) { event.preventDefault(); event.stopPropagation(); clearSearch(); } }
	function handleRowClick(event: MouseEvent, key: string) {
		if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
		if ((event.target as Element | null)?.closest('a, button, input, select, textarea, [role="button"]')) return;
		if (typeof window !== 'undefined' && window.getSelection()?.toString().trim()) return;
		toggleRow(key);
	}
	function handleRowKeydown(event: KeyboardEvent, index: number) {
		if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key) || !tableContainer) return;
		const buttons = Array.from(tableContainer.querySelectorAll<HTMLButtonElement>('tbody button.gitops-expand-btn'));
		if (!buttons.length) return;
		event.preventDefault();
		const next = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : Math.min(buttons.length - 1, Math.max(0, index + (event.key === 'ArrowDown' ? 1 : -1)));
		buttons[next]?.focus();
	}
	function openActionDialog(item: GitOpsItem, action: GitOpsAction, event: MouseEvent) {
		event.stopPropagation();
		if (!clusterId || loading || !item.actions?.includes(action)) return;
		dialogTriggerEl = event.currentTarget as HTMLElement | null;
		activeDialog = { scopeKey: currentScopeKey, item, action };
	}
	function handleDialogClose() {
		activeDialog = null;
		const el = dialogTriggerEl; dialogTriggerEl = null;
		if (el?.isConnected) void tick().then(() => { if (el.isConnected) el.focus({ preventScroll: true }); });
	}
	function handleDialogDone() {
		const done = activeDialog; activeDialog = null; dialogTriggerEl = null;
		if (done && done.scopeKey === currentScopeKey) acceptedNotice = { action: done.action, namespace: done.item.namespace, name: done.item.name };
		if (clusterId) void loadItems(clusterId, namespace, currentScopeKey, false, true);
	}
</script>

{#snippet issueList(inBanner: boolean)}
	<ul class="gitops-issue-list" class:in-banner={inBanner}>
		{#each issueGroups as group (group.code)}
			{@const explanation = describeGitOpsIssueCode(group.code, loc)}
			{@const showExplanation = explanation.toUpperCase() !== group.code.toUpperCase()}
			<li class="gitops-issue-item">
				<span class="gitops-issue-code gitops-mono">{group.code}</span>
				{#if showExplanation}<span class="gitops-issue-sep" aria-hidden="true">·</span><span class="gitops-issue-desc">{explanation}</span>{/if}
				<span class="gitops-issue-sep" aria-hidden="true">—</span>
				<span class="gitops-issue-kinds">{group.kinds.join(', ')}</span>
			</li>
		{/each}
	</ul>
{/snippet}

<section class="res-view gitops-view" aria-labelledby="gitops-page-title">
	<header class="page-header gitops-header">
		<div class="gitops-toolbar">
			<div class="gitops-heading">
				<div class="page-title-wrap">
					<h1 id="gitops-page-title" class="page-title">GitOps</h1>
					{#if hasLoaded && !(items.length === 0 && issues.length > 0)}<span class="page-count-badge tabular-num">{hasActiveFilter ? `${displayRows.length}/${items.length}` : items.length}</span>{/if}
				</div>
				<div class="page-summary-line">
					<span class:gitops-mono={namespace !== '*'}>{namespace === '*' ? tr(loc, 'все namespaces', 'all namespaces') : namespace}</span>
					{#if hasLoaded && installed.length > 0}<span aria-hidden="true">·</span><span class="gitops-installed" title={installed.join(', ')}>{installed.join(', ')}</span>{/if}
					{#if hasLoaded && counts.attention > 0}<span aria-hidden="true">·</span><span class="gitops-warn-txt tabular-num">{tr(loc, `Требуют внимания: ${counts.attention}`, `Needs attention: ${counts.attention}`)}</span>{/if}
				</div>
			</div>
			<div class="page-actions-bar">
				<div class="search-filter-box">
					<Search size={14} class="gitops-search-icon" aria-hidden="true" />
					<input type="search" id="gitops-search-input" bind:this={searchInput} bind:value={searchQuery} onkeydown={handleSearchKeydown} aria-label={tr(loc, 'Поиск GitOps объектов', 'Filter GitOps objects')} placeholder={tr(loc, 'Имя, kind, namespace, источник, ревизия…', 'Name, kind, namespace, source, revision…')} />
					{#if searchQuery}<button type="button" class="btn-ghost gitops-icon-btn" aria-label={tr(loc, 'Очистить поиск', 'Clear search')} onclick={clearSearch}><X size={12} aria-hidden="true" /></button>{/if}
				</div>
				<button type="button" class="hdr-btn hdr-btn-quiet" disabled={loading || !clusterId} aria-label={tr(loc, 'Обновить список GitOps', 'Refresh GitOps list')} onclick={handleRefresh}>
					<RefreshCw size={14} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Обновить', 'Refresh')}</span>
				</button>
			</div>
		</div>
		{#if hasLoaded && (items.length > 0 || hasActiveFilter)}
			<div class="gitops-filter-row">
				<div class="gitops-filter-group" role="group" aria-label={tr(loc, 'Фильтр по провайдеру', 'Filter by provider')}>
					{#each [{ id: '' as GitOpsProviderFilter, label: tr(loc, 'Все', 'All'), count: items.length }, { id: 'Argo CD' as GitOpsProviderFilter, label: 'Argo CD', count: counts.argo }, { id: 'Flux' as GitOpsProviderFilter, label: 'Flux', count: counts.flux }] as opt (opt.id || 'all')}
						<button type="button" class="gitops-tab-btn" aria-pressed={providerFilter === opt.id} onclick={() => (providerFilter = providerFilter === opt.id && opt.id !== '' ? '' : opt.id)}><span>{opt.label}</span><span class="gitops-count tabular-num">{opt.count}</span></button>
					{/each}
				</div>
				<span class="gitops-sep" aria-hidden="true"></span>
				<div class="gitops-filter-group" role="group" aria-label={tr(loc, 'Фильтр по состоянию', 'Filter by attention state')}>
					{#each attentionOptions as opt (opt.id || 'all')}
						<button type="button" class="gitops-tab-btn" aria-pressed={attentionFilter === opt.id} onclick={() => (attentionFilter = attentionFilter === opt.id && opt.id !== '' ? '' : opt.id)}>
							{#if opt.tone}<span class="status-dot-sm status-dot-{opt.tone}" aria-hidden="true"></span>{/if}<span>{opt.label}</span><span class="gitops-count tabular-num">{opt.count}</span>
						</button>
					{/each}
				</div>
			</div>
		{/if}
	</header>

	{#if acceptedNotice}
		{@const noticeTarget = acceptedNotice.namespace ? `${acceptedNotice.namespace}/${acceptedNotice.name}` : acceptedNotice.name}
		<div class="gitops-banner gitops-banner-ok" role="status">
			<span>{tr(loc, `Запрос «${gitOpsActionLabel(acceptedNotice.action, loc)}» для ${noticeTarget} принят. Результат появится после обработки контроллером.`, `Request "${gitOpsActionLabel(acceptedNotice.action, loc)}" for ${noticeTarget} was accepted. Outcome updates after the controller reconciles.`)}</span>
			<button type="button" class="btn-ghost gitops-icon-btn" aria-label={tr(loc, 'Закрыть уведомление', 'Dismiss notice')} onclick={() => (acceptedNotice = null)}><X size={12} aria-hidden="true" /></button>
		</div>
	{/if}
	{#if hasLoaded && items.length > 0 && issues.length > 0}
		<div class="gitops-banner gitops-banner-warn" role="status">
			<ShieldAlert size={14} class="gitops-banner-icon" aria-hidden="true" />
			<div class="gitops-banner-body">
				<div class="gitops-banner-lead">{tr(loc, 'Данные неполные — часть запросов завершилась с ошибкой. Показаны доступные объекты.', 'Results are incomplete — some resource queries failed. Showing available objects.')}</div>
				{@render issueList(true)}
			</div>
			<button type="button" class="hdr-btn hdr-btn-quiet gitops-banner-retry" disabled={loading || !clusterId} onclick={handleRefresh}>
				<RefreshCw size={12} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Повторить', 'Retry')}</span>
			</button>
		</div>
	{/if}
	<div class="sr-only" role="status" aria-live="polite">{searchAnnouncement}</div>

	<div class="table-container gitops-scroll" bind:this={tableContainer} aria-busy={loading}>
		{#if !clusterId}
			<div class="res-table-state"><div class="res-state-title">{tr(loc, 'Кластер не выбран', 'No cluster selected')}</div><div class="res-state-desc">{tr(loc, 'Выберите подключение в верхней панели для просмотра GitOps.', 'Select a cluster in the top bar to view GitOps resources.')}</div></div>
		{:else if loading && !hasLoaded}
			<div class="res-table-state res-table-loading" role="status" aria-live="polite"><RefreshCw size={13} class="spinning res-state-icon" aria-hidden="true" /><span>{tr(loc, 'Загрузка объектов GitOps…', 'Loading GitOps objects…')}</span></div>
		{:else if errorState && errorCopy}
			<div class="res-table-state gitops-error" role="alert">
				<div class="gitops-error-head"><ShieldAlert size={15} aria-hidden="true" /><span class="res-state-title">{errorCopy.title}</span></div>
				<div class="res-state-desc">{errorCopy.message}</div>
				{#if errorState.detail}<div class="gitops-mono gitops-detail-err">{errorState.detail}</div>{/if}
				<div class="res-state-actions"><button type="button" class="hdr-btn" disabled={loading || !clusterId} onclick={handleRefresh}><RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Повторить', 'Retry')}</span></button></div>
			</div>
		{:else if items.length === 0 && installed.length === 0 && issues.length > 0}
			<div class="res-table-state gitops-error" role="alert">
				<div class="gitops-error-head"><ShieldAlert size={15} aria-hidden="true" /><span class="res-state-title">{tr(loc, 'Не удалось проверить контроллеры GitOps', 'Could not verify GitOps controllers')}</span></div>
				<div class="res-state-desc">{tr(loc, 'Проверка CRD или чтение объектов завершилась с ошибкой. Нельзя подтвердить наличие контроллеров или объектов.', 'CRD discovery or listing failed. Controller and object availability could not be determined.')}</div>
				{@render issueList(false)}
				<div class="res-state-actions"><button type="button" class="hdr-btn" disabled={loading || !clusterId} onclick={handleRefresh}><RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Повторить', 'Retry')}</span></button></div>
			</div>
		{:else if items.length === 0 && readFailureScope === 'total'}
			<div class="res-table-state gitops-error" role="alert">
				<div class="gitops-error-head"><ShieldAlert size={15} aria-hidden="true" /><span class="res-state-title">{allIssuesForbidden ? tr(loc, 'Нет прав на чтение объектов GitOps', 'Forbidden to list GitOps objects') : tr(loc, 'Не удалось загрузить объекты GitOps', 'Failed to load GitOps objects')}</span></div>
				<div class="res-state-desc">{allIssuesForbidden ? tr(loc, `Все запросы в области «${scopeTextRu}» отклонены из-за нехватки прав (RBAC). Наличие объектов не определено.`, `All queries in ${scopeTextEn} were denied due to missing RBAC permissions. Object presence could not be determined.`) : tr(loc, `Все запросы в области «${scopeTextRu}» завершились с ошибкой. Наличие объектов не определено.`, `All queries in ${scopeTextEn} failed. Object presence could not be determined.`)}</div>
				{@render issueList(false)}
				<div class="res-state-actions"><button type="button" class="hdr-btn" disabled={loading || !clusterId} onclick={handleRefresh}><RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Повторить', 'Retry')}</span></button></div>
			</div>
		{:else if items.length === 0 && issues.length > 0}
			<div class="res-table-state gitops-partial" role="status">
				<div class="gitops-partial-head"><ShieldAlert size={15} aria-hidden="true" /><span class="res-state-title">{tr(loc, 'Данные неполные — объекты не получены', 'Results incomplete — no objects returned')}</span></div>
				<div class="res-state-desc">{tr(loc, `В области «${scopeTextRu}» часть запросов завершилась с ошибкой, а остальные не вернули объектов. Нельзя утверждать, что объектов нет.`, `In ${scopeTextEn}, some queries failed and the remaining queries returned no items. Absence of objects cannot be confirmed.`)}</div>
				{@render issueList(false)}
				<div class="res-state-actions"><button type="button" class="hdr-btn" disabled={loading || !clusterId} onclick={handleRefresh}><RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Повторить', 'Retry')}</span></button></div>
			</div>
		{:else if items.length === 0 && installed.length === 0}
			<div class="res-table-state"><div class="res-state-title">{tr(loc, 'Контроллеры GitOps не установлены', 'No GitOps controllers detected')}</div><div class="res-state-desc">{tr(loc, 'В кластере не обнаружены поддерживаемые CRD Argo CD или Flux.', 'No supported Argo CD or Flux CRDs were found in this cluster.')}</div><div class="res-state-actions"><button type="button" class="hdr-btn hdr-btn-quiet" disabled={loading || !clusterId} onclick={handleRefresh}><RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Обновить', 'Refresh')}</span></button></div></div>
		{:else if items.length === 0}
			<div class="res-table-state"><div class="res-state-title">{tr(loc, 'Объекты GitOps не найдены', 'No GitOps objects found')}</div><div class="res-state-desc">{tr(loc, `Обнаружены типы: ${installed.join(', ')}. В области «${scopeTextRu}» объектов нет.`, `Detected kinds: ${installed.join(', ')}. No objects exist in ${scopeTextEn}.`)}</div><div class="res-state-actions"><button type="button" class="hdr-btn hdr-btn-quiet" disabled={loading || !clusterId} onclick={handleRefresh}><RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" /><span>{tr(loc, 'Обновить', 'Refresh')}</span></button></div></div>
		{:else if displayRows.length === 0}
			<div class="res-table-state"><div class="res-state-desc">{trimmedSearch ? tr(loc, `Нет совпадений для «${trimmedSearch}».`, `No objects match "${trimmedSearch}".`) : tr(loc, 'Нет объектов для выбранных фильтров.', 'No objects match the selected filters.')}</div><div class="res-state-actions"><button type="button" class="hdr-btn" onclick={resetFilters}>{tr(loc, 'Сбросить фильтры', 'Clear filters')}</button></div></div>
		{:else}
			<table class="res-table gitops-table" aria-label={tr(loc, 'Таблица объектов GitOps', 'GitOps objects table')}>
				<thead><tr>
					<th scope="col" class="c-name">{tr(loc, 'Имя', 'Name')}</th><th scope="col" class="c-kind">{tr(loc, 'Тип', 'Kind')}</th><th scope="col" class="c-ns">Namespace</th>
					<th scope="col" class="c-status">{tr(loc, 'Статус', 'Status')}</th><th scope="col" class="c-src">{tr(loc, 'Источник', 'Source')}</th><th scope="col" class="c-rev">{tr(loc, 'Ревизия', 'Revision')}</th>
				</tr></thead>
				<tbody>
					{#each displayRows as row, idx (row.key)}
						{@const item = row.item}
						{@const expanded = expandedKey === row.key}
						{@const detailId = `gitops-detail-${idx}`}
						{@const exactUpdated = formatExactTime(item.updated, loc)}
						{@const conditions = Array.isArray(item.conditions) ? item.conditions : []}
						{@const actions = Array.isArray(item.actions) ? item.actions : []}
						<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
						<tr class="res-row gitops-row" class:expanded onclick={(e) => handleRowClick(e, row.key)}>
							<td class="cell-name">
								<button type="button" class="gitops-expand-btn" aria-expanded={expanded} aria-controls={expanded ? detailId : undefined} onclick={() => toggleRow(row.key)} onkeydown={(e) => handleRowKeydown(e, idx)}>
									<ChevronRight size={13} class={`gitops-chev${expanded ? ' open' : ''}`} aria-hidden="true" /><span class="gitops-name" title={item.namespace ? `${item.namespace}/${item.name}` : item.name}>{item.name}</span>
								</button>
							</td>
							<td class="cell-kind"><span class="m-label" aria-hidden="true">{tr(loc, 'Тип', 'Kind')}</span><span class="cell-val"><span class="kind-name">{item.kind}</span> <span class="provider-tag">{item.provider}</span></span></td>
							<td class="res-col-mono res-col-muted"><span class="m-label" aria-hidden="true">Namespace</span><span class="cell-val" title={item.namespace}>{item.namespace || '—'}</span></td>
							<td class="cell-status"><span class="m-label" aria-hidden="true">{tr(loc, 'Статус', 'Status')}</span><span class="cell-val status-inline">
								{#if item.provider === 'Flux'}<span class="status-{getStatusTone(item.ready)}">Ready={item.ready || '—'}</span>{:else}<span class="status-{getStatusTone(item.sync)}">{item.sync || '—'}</span><span class="muted-sep">/</span><span class="status-{getStatusTone(item.health)}">{item.health || '—'}</span>{/if}
								{#if item.suspended}<span class="flag-tag flag-paused">{tr(loc, 'Пауза', 'Suspended')}</span>{/if}
								{#if item.stale}<span class="flag-tag flag-stale">{tr(loc, 'Устарел', 'Stale')}</span>{/if}
							</span></td>
							<td class="res-col-mono res-col-muted"><span class="m-label" aria-hidden="true">{tr(loc, 'Источник', 'Source')}</span><span class="cell-val" title={item.source || undefined}>{item.source || '—'}</span></td>
							<td class="res-col-mono tabular-num"><span class="m-label" aria-hidden="true">{tr(loc, 'Ревизия', 'Revision')}</span><span class="cell-val" title={item.revision || undefined}>{shortenRevision(item.revision)}</span></td>
						</tr>
						{#if expanded}
							<tr class="gitops-detail-row" id={detailId}><td colspan="6"><div class="gitops-detail">
								<dl class="detail-grid">
									<div><dt>{tr(loc, 'Источник', 'Source')}</dt><dd class="gitops-mono">{item.source || '—'}</dd></div>
									<div><dt>Path</dt><dd class="gitops-mono">{item.path || '—'}</dd></div>
									<div><dt>{tr(loc, 'Назначение', 'Target')}</dt><dd class="gitops-mono">{item.destination || '—'}</dd></div>
									<div><dt>{tr(loc, 'Обновлено', 'Updated')}</dt><dd class="tabular-num">{#if exactUpdated}<time datetime={item.updated} title={exactUpdated}>{formatRelativeAge(item.updated, checkedAt)} · {exactUpdated}</time>{:else}—{/if}</dd></div>
									{#if item.project}<div><dt>Project</dt><dd class="gitops-mono">{item.project}</dd></div>{/if}
									<div><dt>{tr(loc, 'Ревизия', 'Revision')}</dt><dd class="gitops-mono">{item.revision || '—'}</dd></div>
								</dl>
								<div class="detail-conds">
									<div class="detail-subhead">Conditions</div>
									{#if conditions.length === 0}<div class="muted-txt">{tr(loc, 'Условия не указаны.', 'No conditions reported.')}</div>
									{:else}<ul class="cond-list">{#each conditions as c, ci (`${c.type}-${c.status}-${ci}`)}<li><span class="cond-type">{c.type}</span><span class="status-{getStatusTone(c.status)}">{c.status}</span>{#if c.reason}<span class="cond-reason">{c.reason}</span>{/if}{#if c.updated}<span class="cond-time tabular-num" title={formatExactTime(c.updated, loc) || c.updated}>{formatRelativeAge(c.updated, checkedAt)}</span>{/if}</li>{/each}</ul>{/if}
								</div>
								<div class="detail-actions">
									{#if actions.length > 0}{#each actions as action (action)}<button type="button" class="hdr-btn hdr-btn-quiet gitops-act-btn" disabled={loading} onclick={(e) => openActionDialog(item, action, e)}>{gitOpsActionLabel(action, loc)}</button>{/each}
									{:else}<span class="muted-txt">{tr(loc, 'Действия недоступны', 'Actions unavailable')}</span>{/if}
									<a class="hdr-btn hdr-btn-quiet gitops-inspect-link" href={buildGitOpsInspectorHref(clusterId, item, namespace)}>{tr(loc, 'Открыть в инспекторе', 'Open in inspector')}</a>
								</div>
							</div></td></tr>
						{/if}
					{/each}
				</tbody>
			</table>
		{/if}
	</div>
</section>

{#if activeDialog && activeDialog.scopeKey === currentScopeKey && clusterId}
	<GitOpsDialog {clusterId} item={activeDialog.item} action={activeDialog.action} onClose={handleDialogClose} onDone={handleDialogDone} />
{/if}

<style>
	.gitops-view { container-type: inline-size; container-name: gitopsview; display: flex; flex-direction: column; flex: 1; min-width: 0; min-height: 0; overflow: hidden; background: var(--bg-main); }
	.gitops-header { padding: 0; gap: 0; border-bottom: 1px solid var(--border); background: var(--bg-main); }
	.gitops-toolbar { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px 12px; min-height: 44px; padding: 8px 16px; }
	.gitops-heading { display: flex; align-items: baseline; flex-wrap: wrap; gap: 2px 10px; min-width: 0; flex: 1 1 auto; }
	.page-title { font-size: 15px; font-weight: 600; line-height: 1.25; color: var(--text-bright); }
	.page-count-badge { font-size: 12px; color: var(--text-muted); }
	.page-summary-line { display: flex; align-items: center; flex-wrap: wrap; gap: 2px 6px; min-width: 0; font-size: 11.5px; color: var(--text-muted); }
	.gitops-installed { max-width: 320px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.gitops-warn-txt { color: var(--status-warn); font-weight: 500; }
	.gitops-mono { font-family: var(--font-mono); overflow-wrap: anywhere; }
	.gitops-view :global(.gitops-search-icon) { color: var(--text-muted); margin-right: 6px; flex-shrink: 0; }
	.gitops-icon-btn { display: inline-flex; align-items: center; justify-content: center; width: 18px; height: 18px; padding: 0; cursor: pointer; flex-shrink: 0; }
	.gitops-view .page-actions-bar { flex-wrap: nowrap; gap: 6px; margin-left: auto; }
	.gitops-view .search-filter-box { flex: 0 1 260px; width: 260px; min-width: 130px; padding: 0 7px; }
	.gitops-filter-row { display: flex; align-items: center; flex-wrap: wrap; gap: 0 10px; padding: 0 16px; min-height: 32px; border-top: 1px solid var(--border-subtle); }
	.gitops-filter-group { display: flex; align-items: stretch; flex-wrap: wrap; gap: 0 4px; min-width: 0; }
	.gitops-sep { width: 1px; height: 16px; background: var(--border); flex-shrink: 0; }
	.gitops-tab-btn { display: inline-flex; align-items: center; gap: 5px; height: 32px; padding: 2px 6px 0; border: 0; border-bottom: 2px solid transparent; background: transparent; font-size: 12px; color: var(--text-muted); white-space: nowrap; cursor: pointer; }
	.gitops-tab-btn:hover { color: var(--text-bright); border-bottom-color: var(--border-hover); }
	.gitops-tab-btn[aria-pressed='true'] { color: var(--text-bright); font-weight: 500; border-bottom-color: var(--accent); }
	.gitops-tab-btn:focus-visible, .gitops-expand-btn:focus-visible { outline: 2px solid var(--focus-color); outline-offset: -2px; border-radius: var(--radius-xs); }
	.gitops-count { font-size: 11px; color: var(--text-dim); }
	.gitops-banner { display: flex; align-items: flex-start; justify-content: space-between; gap: 8px; padding: 7px 16px; border-bottom: 1px solid var(--border); font-size: 12px; line-height: 1.4; flex-shrink: 0; overflow-wrap: anywhere; }
	.gitops-banner-warn { justify-content: flex-start; flex-wrap: wrap; background: var(--badge-warning-bg); border-left: 3px solid var(--status-warn); color: var(--text); }
	.gitops-banner-warn :global(.gitops-banner-icon) { color: var(--status-warn); }
	.gitops-banner-body { flex: 1 1 240px; min-width: 0; display: grid; gap: 4px; }
	.gitops-banner-lead { color: var(--status-warn); font-weight: 500; }
	.gitops-banner-retry { align-self: flex-start; flex-shrink: 0; border-color: var(--border); color: var(--text); }
	.gitops-banner-ok { background: var(--badge-success-bg); border-left: 3px solid var(--status-running); color: var(--status-running); }
	.gitops-banner :global(.gitops-banner-icon) { flex-shrink: 0; margin-top: 2px; }
	.gitops-scroll { flex: 1 1 0%; min-height: 0; min-width: 0; overflow: auto; }
	.gitops-error { border-left: 3px solid var(--status-error); background: var(--badge-danger-bg); }
	.gitops-partial { border-left: 3px solid var(--status-warn); background: var(--badge-warning-bg); }
	.gitops-error-head { display: flex; align-items: center; gap: 7px; color: var(--status-error); }
	.gitops-partial-head { display: flex; align-items: center; gap: 7px; color: var(--status-warn); }
	.gitops-issue-list { list-style: none; display: grid; gap: 0; width: 100%; max-width: 72ch; margin: 2px 0 0; padding: 0; border-top: 1px solid var(--border); text-align: left; }
	.gitops-issue-list.in-banner { max-width: none; border-top-color: var(--border-subtle); }
	.gitops-issue-item { display: flex; flex-wrap: wrap; align-items: baseline; justify-content: flex-start; gap: 2px 6px; padding: 4px 0; border-bottom: 1px solid var(--border-subtle); font-size: 11.5px; line-height: 1.35; color: var(--text); }
	.gitops-issue-list.in-banner .gitops-issue-item:last-child { border-bottom: 0; padding-bottom: 0; }
	.gitops-issue-code { font-weight: 600; color: var(--text-bright); }
	.gitops-issue-sep { color: var(--text-dim); }
	.gitops-issue-desc { color: var(--text); }
	.gitops-issue-kinds { color: var(--text-muted); overflow-wrap: anywhere; }
	.gitops-detail-err { font-size: 11.5px; color: var(--text-muted); max-width: 72ch; }
	.gitops-table { table-layout: fixed; width: 100%; min-width: 760px; }
	.gitops-table th.c-name { width: 22%; } .gitops-table th.c-kind { width: 15%; } .gitops-table th.c-ns { width: 12%; }
	.gitops-table th.c-status { width: 19%; } .gitops-table th.c-src { width: 21%; } .gitops-table th.c-rev { width: 11%; }
	.gitops-table td { overflow: hidden; text-overflow: ellipsis; }
	.gitops-row { cursor: pointer; }
	.gitops-row.expanded > td { background: var(--bg-selected); border-bottom-color: var(--border-subtle); }
	.gitops-expand-btn { display: inline-flex; align-items: center; gap: 5px; max-width: 100%; padding: 2px 3px; margin: -2px -3px; color: var(--link); font-weight: 500; text-align: left; cursor: pointer; border-radius: var(--radius-xs); }
	.gitops-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.gitops-view :global(.gitops-chev) { flex-shrink: 0; color: var(--text-muted); transition: transform 0.12s ease; }
	.gitops-view :global(.gitops-chev.open) { transform: rotate(90deg); color: var(--text-bright); }
	.provider-tag { font-size: 11px; color: var(--text-dim); margin-left: 3px; }
	.status-inline { display: inline-flex; align-items: center; flex-wrap: wrap; gap: 4px; }
	.muted-sep, .muted-txt { color: var(--text-dim); }
	.flag-tag { font-size: 10.5px; line-height: 1.3; padding: 0 5px; border-radius: var(--radius-xs); border: 1px solid transparent; }
	.flag-paused { background: var(--pause-bg); border-color: var(--pause-border); color: var(--pause-fg); }
	.flag-stale { background: var(--badge-warning-bg); border-color: var(--status-warn); color: var(--status-warn); }
	.gitops-detail-row > td { padding: 0; background: var(--bg-subtle); border-bottom: 1px solid var(--border); white-space: normal; }
	.gitops-detail { display: grid; gap: 10px; padding: 10px 16px 10px 30px; font-size: 12px; }
	.detail-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 6px 16px; }
	.detail-grid dt, .detail-subhead { font-size: 11px; color: var(--text-muted); margin-bottom: 1px; }
	.detail-grid dd { color: var(--text); overflow-wrap: anywhere; }
	.cond-list { list-style: none; display: grid; gap: 3px; margin-top: 3px; }
	.cond-list li { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 10px; padding: 3px 0; border-top: 1px solid var(--border-subtle); }
	.cond-type { font-weight: 500; color: var(--text-bright); }
	.cond-reason { color: var(--text-muted); overflow-wrap: anywhere; }
	.cond-time { color: var(--text-dim); font-size: 11px; margin-left: auto; }
	.detail-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; padding-top: 6px; border-top: 1px solid var(--border-subtle); }
	.gitops-act-btn, .gitops-inspect-link { border-color: var(--border); color: var(--text); text-decoration: none; }
	.gitops-inspect-link { margin-left: auto; }
	.m-label { display: none; color: var(--text-muted); font-family: var(--font-sans); font-size: 11.5px; }
	@container gitopsview (min-width: 681px) { .page-summary-line { border-left: 1px solid var(--border); padding-left: 10px; } }
	@container gitopsview (max-width: 720px) {
		.gitops-table { min-width: 0; table-layout: auto; }
		.gitops-table thead { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
		.gitops-table tbody, .gitops-table tr { display: block; }
		.gitops-row { padding: 8px 16px; border-bottom: 1px solid var(--border-subtle); }
		.gitops-view .gitops-row td { display: grid; grid-template-columns: 92px minmax(0, 1fr); gap: 8px; height: auto; min-height: 22px; padding: 2px 0; border-bottom: 0; white-space: normal; overflow-wrap: anywhere; }
		.gitops-view .gitops-row td.cell-name { display: block; padding: 0 0 4px; }
		.gitops-detail-row, .gitops-detail-row > td { display: block; }
		.gitops-detail { padding: 10px 16px; }
		.gitops-inspect-link { margin-left: 0; }
		.m-label { display: block; }
	}
	@media (max-width: 768px) {
		.gitops-view .page-actions-bar { width: 100%; margin-left: 0; }
		.gitops-view .search-filter-box { flex: 1 1 140px; width: auto; min-width: 0; height: 40px; }
		.gitops-view .page-actions-bar .hdr-btn-quiet { width: 40px; height: 40px; padding: 0; gap: 0; }
		.gitops-view .page-actions-bar .hdr-btn-quiet span { display: none; }
		.gitops-banner-retry { min-height: 36px; }
		.gitops-tab-btn { min-height: 36px; height: auto; padding: 4px 6px; }
		.gitops-sep { display: none; }
	}
</style>
