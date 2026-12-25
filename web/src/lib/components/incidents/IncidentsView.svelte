<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { AlertTriangle, Check, Copy, RefreshCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		getIncidents,
		incidentsErrorMessage,
		isValidIncidentNamespace,
		normalizeIncidentNamespace,
		type IncidentGroup,
		type IncidentSeverity,
		type IncidentSnapshot
	} from '$lib/api/incidents';
	import {
		buildGroupTicketReport,
		degradedIncidentSources,
		duplicateOwnerMemberHints,
		filterIncidentGroups,
		formatIncidentTimestamp,
		incidentGroupKey,
		incidentSourceKeyLabel,
		incidentSourceStatusLabel,
		memberHref,
		ownerHref,
		severityLabel,
		uniqueGroupReasons
	} from '$lib/resources/incidentsModel';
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

	let normalizedNs = $derived(normalizeIncidentNamespace(namespace));
	let validNs = $derived(isValidIncidentNamespace(normalizedNs));
	let scopeKey = $derived(JSON.stringify([clusterId, normalizedNs]));

	let snapshot = $state<IncidentSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? incidentsErrorMessage(rawError, loc) : '');

	let query = $state('');
	let severityFilter = $state<'all' | IncidentSeverity>('all');
	let selectedGroupKey = $state('');
	let selectedMemberKey = $state('');
	let reportOpen = $state(false);
	let copyState = $state<'idle' | 'copied' | 'failed'>('idle');
	let searchInputEl = $state<HTMLInputElement | null>(null);
	let listPaneEl = $state<HTMLElement | null>(null);

	let reqController: AbortController | null = null;
	let reqGen = 0;
	let nsController: AbortController | null = null;
	let nsGen = 0;
	let loadedNsClusterId = '';
	let loadedScopeKey = '';
	let copyTimer: ReturnType<typeof setTimeout> | null = null;
	let unmounted = false;

	let visibleGroups = $derived(
		snapshot ? filterIncidentGroups(snapshot.groups, query, severityFilter) : []
	);
	let ownerMemberHints = $derived(snapshot ? duplicateOwnerMemberHints(snapshot.groups) : new Map<string, string>());
	let selectedGroup = $derived.by<IncidentGroup | null>(() => {
		if (!snapshot || visibleGroups.length === 0) return null;
		return visibleGroups.find((g) => incidentGroupKey(g) === selectedGroupKey) ?? null;
	});
	let selectedMember = $derived.by(() => {
		if (!selectedGroup || selectedGroup.members.length === 0) return null;
		return (
			selectedGroup.members.find((m) => `${m.kind}:${m.name}` === selectedMemberKey) ??
			selectedGroup.members[0]
		);
	});
	let degraded = $derived(snapshot ? degradedIncidentSources(snapshot.sources) : []);
	let hasReadablePrimary = $derived(
		Boolean(
			snapshot &&
				(snapshot.sources.pods === 'ok' ||
					snapshot.sources.deployments === 'ok' ||
					snapshot.sources.jobs === 'ok' ||
					snapshot.sources.pvcs === 'ok')
		)
	);
	let reportText = $derived(
		snapshot && selectedGroup
			? buildGroupTicketReport(selectedGroup, snapshot.sources, snapshot.asOf)
			: ''
	);

	function clearCopyState() {
		if (copyTimer) {
			clearTimeout(copyTimer);
			copyTimer = null;
		}
		copyState = 'idle';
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

	function memberKey(member: { kind: string; name: string }): string {
		return `${member.kind}:${member.name}`;
	}

	function syncSelection(groups: IncidentGroup[], preferredKey = '') {
		const sorted = filterIncidentGroups(groups, untrack(() => query), untrack(() => severityFilter));
		if (sorted.length === 0) {
			selectedGroupKey = '';
			selectedMemberKey = '';
			reportOpen = false;
			clearCopyState();
			return;
		}
		const target =
			(preferredKey && sorted.find((g) => incidentGroupKey(g) === preferredKey)) ||
			sorted[0];
		const nextKey = incidentGroupKey(target);
		if (nextKey !== preferredKey) {
			reportOpen = false;
			clearCopyState();
		}
		selectedGroupKey = nextKey;
		const prevMember = untrack(() => selectedMemberKey);
		selectedMemberKey = target.members.some((m) => memberKey(m) === prevMember)
			? prevMember
			: target.members[0]
				? memberKey(target.members[0])
				: '';
	}

	async function fetchIncidents(cId: string, ns: string, expectedScope: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;

		try {
			const data = await getIncidents(cId, ns, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			const prevKey = untrack(() => selectedGroupKey);
			snapshot = data;
			syncSelection(data.groups, prevKey);
		} catch (err: unknown) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (isAuthError(err)) {
				snapshot = null;
				selectedGroupKey = '';
				selectedMemberKey = '';
				reportOpen = false;
				clearCopyState();
			}
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function selectGroup(group: IncidentGroup) {
		const nextKey = incidentGroupKey(group);
		if (nextKey !== selectedGroupKey) {
			selectedGroupKey = nextKey;
			selectedMemberKey = group.members[0] ? memberKey(group.members[0]) : '';
			reportOpen = false;
			clearCopyState();
		}
	}

	function handleGroupKeydown(event: KeyboardEvent, index: number) {
		const total = visibleGroups.length;
		if (total === 0) return;
		let nextIndex = -1;
		if (event.key === 'ArrowDown') nextIndex = Math.min(total - 1, index + 1);
		else if (event.key === 'ArrowUp') nextIndex = Math.max(0, index - 1);
		else if (event.key === 'Home') nextIndex = 0;
		else if (event.key === 'End') nextIndex = total - 1;
		else return;

		event.preventDefault();
		const nextGroup = visibleGroups[nextIndex];
		selectGroup(nextGroup);
		void tick().then(() => {
			const btn = listPaneEl?.querySelector<HTMLButtonElement>(
				`[data-incident-row="${nextIndex}"]`
			);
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
		severityFilter = 'all';
		searchInputEl?.focus();
	}

	async function copyReport() {
		clearCopyState();
		const targetGroupId = selectedGroupKey;
		const textToCopy = reportText;
		if (!targetGroupId || !textToCopy) return;
		const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
		if (!clipboard || typeof clipboard.writeText !== 'function') {
			copyState = 'failed';
			return;
		}
		try {
			await clipboard.writeText(textToCopy);
			if (unmounted || selectedGroupKey !== targetGroupId || reportText !== textToCopy) return;
			copyState = 'copied';
			copyTimer = setTimeout(() => {
				if (selectedGroupKey === targetGroupId) {
					copyState = 'idle';
				}
				copyTimer = null;
			}, 2500);
		} catch {
			if (!unmounted && selectedGroupKey === targetGroupId) copyState = 'failed';
		}
	}

	function refresh() {
		if (!clusterId || !validNs || loading) return;
		clearCopyState();
		void fetchIncidents(clusterId, normalizedNs, scopeKey);
	}

	// Keep selected group valid when filters change; never display details for a filtered-out group.
	$effect(() => {
		const groups = visibleGroups;
		const currentKey = untrack(() => selectedGroupKey);
		if (groups.length === 0) {
			if (currentKey) {
				selectedGroupKey = '';
				selectedMemberKey = '';
				reportOpen = false;
				clearCopyState();
			}
			return;
		}
		if (!groups.some((g) => incidentGroupKey(g) === currentKey)) {
			selectedGroupKey = incidentGroupKey(groups[0]);
			selectedMemberKey = groups[0].members[0] ? memberKey(groups[0].members[0]) : '';
			reportOpen = false;
			clearCopyState();
		}
	});

	// Drive data loading strictly from clusterId + normalizedNs primitive scopeKey.
	$effect(() => {
		const currentScope = scopeKey;
		const cId = clusterId;
		const ns = normalizedNs;
		const isNsValid = validNs;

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
		severityFilter = 'all';
		selectedGroupKey = '';
		selectedMemberKey = '';
		reportOpen = false;
		clearCopyState();

		if (!cId || !isNsValid) return;
		void fetchIncidents(cId, ns, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nsGen += 1;
		nsController?.abort();
		nsController = null;
		clearCopyState();
	});
</script>

<div class="clusters-scroll inc-page">
	<header class="page-header-row inc-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Проблемы', 'Issues')}</h1>
			{#if snapshot}
				<span class="page-count-badge tabular-num">
					{#if !hasReadablePrimary && snapshot.groups.length === 0}
						—
					{:else}
						{query.trim() || severityFilter !== 'all'
							? `${visibleGroups.length}/${snapshot.groups.length}`
							: snapshot.groups.length}
					{/if}
				</span>
			{/if}
			<span class="inc-scope mono">
				{normalizedNs === '*'
					? tr(loc, 'все namespace', 'all namespaces')
					: normalizedNs}
			</span>
			{#if snapshot}
				<span class="inc-asof muted tabular-num">
					{formatIncidentTimestamp(snapshot.asOf, loc)}
				</span>
			{/if}
		</div>
		<div class="inc-header-actions">
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={loading || !validNs}
				aria-label={tr(loc, 'Обновить диагностику проблем', 'Refresh diagnostics')}
				onclick={refresh}
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{t(loc, 'refresh')}</span>
			</button>
		</div>
	</header>

	{#if !validNs}
		<div class="inc-notice inc-notice-error" role="alert">
			{tr(
				loc,
				'Некорректный namespace. Укажите DNS-1123 имя или выберите «Все namespace».',
				'Invalid namespace. Use a DNS-1123 name or select all namespaces.'
			)}
		</div>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Загрузка диагностики…', 'Loading diagnostics…')}</p>
		</div>
	{:else if errorMessage && !snapshot}
		<div class="inc-notice inc-notice-error" role="alert">
			<p>{errorMessage}</p>
			<button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button>
		</div>
	{:else if snapshot}
		{#if errorMessage}
			<div class="inc-notice inc-notice-error" role="alert">{errorMessage}</div>
		{/if}

		{#if degraded.length > 0}
			<div class="inc-notice inc-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>
					{tr(loc, 'Неполные источники:', 'Incomplete sources:')}
					{degraded
						.map((d) => `${incidentSourceKeyLabel(d.key, loc)} (${incidentSourceStatusLabel(d.status, loc)})`)
						.join(', ')}.
				</span>
			</div>
		{/if}

		{#if snapshot.groups.length === 0}
			<div class="inc-empty" role="status">
				{#if !hasReadablePrimary}
					<p class="inc-empty-title">
						{tr(loc, 'Не удалось проверить ресурсы', 'Unable to inspect resources')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Ни один из основных источников (Pods, Deployments, Jobs, PVCs) недоступен. Статус проблем неизвестен.',
							'None of the primary sources (Pods, Deployments, Jobs, PVCs) are readable. Issue status is unknown.'
						)}
					</p>
				{:else if degraded.length > 0}
					<p class="inc-empty-title">
						{tr(
							loc,
							'В доступных источниках проблем не найдено',
							'No issues found in available sources'
						)}
					</p>
					<p class="muted">
						{tr(
							loc,
							'Часть источников недоступна, ограничена лимитом или запрещена — отсутствие проблем не подтверждено.',
							'Some sources are unavailable, limited, or forbidden — cluster health cannot be fully confirmed.'
						)}
					</p>
				{:else}
					<p class="inc-empty-title">
						{tr(loc, 'Активных проблем не обнаружено', 'No active issues found')}
					</p>
					<p class="muted">
						{tr(
							loc,
							'В выбранной области нет проблемных групп Pod, Deployment, Job или PVC.',
							'No failing Pod, Deployment, Job, or PVC groups in this scope.'
						)}
					</p>
				{/if}
			</div>
		{:else}
			<div class="inc-toolbar">
				<div class="search-filter-box inc-search">
					<span class="inc-search-icon" aria-hidden="true"><Search size={13} /></span>
					<input
						bind:this={searchInputEl}
						type="search"
						placeholder={tr(loc, 'Владелец, Pod, namespace, причина…', 'Owner, Pod, namespace, reason…')}
						aria-label={tr(loc, 'Фильтр проблем', 'Filter issues')}
						bind:value={query}
						onkeydown={handleSearchKeydown}
					/>
					{#if query}
						<button
							type="button"
							class="btn-ghost inc-search-clear"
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

				<div class="inc-sev-filters" role="group" aria-label={tr(loc, 'Фильтр по критичности', 'Filter by severity')}>
					{#each [
						{ value: 'all', label: tr(loc, 'Все', 'All') },
						{ value: 'error', label: severityLabel('error', loc) },
						{ value: 'warning', label: severityLabel('warning', loc) },
						{ value: 'info', label: severityLabel('info', loc) }
					] as opt (opt.value)}
						<button
							type="button"
							class="inc-filter-btn"
							class:active={severityFilter === opt.value}
							aria-pressed={severityFilter === opt.value}
							onclick={() => (severityFilter = opt.value as 'all' | IncidentSeverity)}
						>
							{opt.label}
						</button>
					{/each}
				</div>
			</div>

			{#if visibleGroups.length === 0}
				<div class="inc-empty" role="status">
					<p class="inc-empty-title">
						{tr(loc, 'Совпадений не найдено', 'No matching issues')}
					</p>
					<button type="button" class="btn btn-sm" onclick={clearFilters}>
						{t(loc, 'clearFilter')}
					</button>
				</div>
			{:else}
				<div class="inc-layout">
					<section bind:this={listPaneEl} class="inc-list-pane" aria-label={tr(loc, 'Группы проблем', 'Issue groups')}>
						<div class="inc-table-wrap" aria-busy={loading}>
							<table class="res-table inc-table">
								<thead>
									<tr>
										<th scope="col" class="col-sev">{tr(loc, 'Уровень', 'Severity')}</th>
										<th scope="col" class="col-owner">{tr(loc, 'Владелец', 'Owner')}</th>
										<th scope="col" class="col-ns">Namespace</th>
										<th scope="col" class="col-count">{tr(loc, 'Объекты', 'Objects')}</th>
										<th scope="col" class="col-reasons">{tr(loc, 'Причины', 'Reasons')}</th>
									</tr>
								</thead>
								<tbody>
									{#each visibleGroups as group, idx (incidentGroupKey(group))}
										{@const gKey = incidentGroupKey(group)}
										{@const active = gKey === selectedGroupKey}
										{@const rSum = uniqueGroupReasons(group, 3)}
										{@const memberHint = ownerMemberHints.get(group.id) || ''}
										<tr
											class="inc-tr"
											class:selected={active}
											onclick={() => selectGroup(group)}
										>
											<td class="cell-sev" data-label={tr(loc, 'Уровень', 'Severity')}>
												<span class="sev-text sev-{group.severity}">
													<span class="sev-dot" aria-hidden="true"></span>
													{severityLabel(group.severity, loc)}
												</span>
											</td>
											<td class="cell-owner" data-label={tr(loc, 'Владелец', 'Owner')}>
												<button
													type="button"
													data-incident-row={idx}
													class="inc-row-btn"
													aria-current={active ? 'true' : undefined}
													tabindex={active ? 0 : -1}
													onclick={(e) => {
														e.stopPropagation();
														selectGroup(group);
													}}
													onkeydown={(e) => handleGroupKeydown(e, idx)}
												>
													<span class="inc-owner-head">
														<span class="inc-owner-kind">{group.ownerKind}</span>
														{#if !group.ownerResolved}
															<span class="inc-owner-unverified">
																{tr(loc, 'не подтверждён', 'unverified')}
															</span>
														{/if}
													</span>
													<span class="mono inc-owner-name">{group.ownerName}</span>
													{#if memberHint}
														<span class="mono inc-owner-hint">{memberHint}</span>
													{/if}
													{#if rSum.reasons.length > 0}
														<span class="mono inc-owner-reasons-inline">
															{rSum.reasons.join(', ')}{#if rSum.extra > 0} +{rSum.extra}{/if}
														</span>
													{/if}
												</button>
											</td>
											<td class="mono col-muted col-ns" data-label="Namespace">{group.namespace}</td>
											<td class="mono tabular-num col-count" data-label={tr(loc, 'Объекты', 'Objects')}>
												{group.members.length}
											</td>
											<td class="mono col-muted cell-reasons col-reasons" data-label={tr(loc, 'Причины', 'Reasons')}>
												{#if rSum.reasons.length > 0}
													<span>{rSum.reasons.join(', ')}</span>{#if rSum.extra > 0} <span class="muted">+{rSum.extra}</span>{/if}
												{:else}
													<span>—</span>
												{/if}
											</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					</section>

					{#if selectedGroup}
						{@const groupOwnerLink = ownerHref(clusterId, selectedGroup)}
						<aside class="inc-detail-pane" aria-label={tr(loc, 'Детали проблемы', 'Issue details')}>
							<div class="inc-detail-head">
								<div class="inc-detail-title-wrap">
									<div class="inc-detail-meta">
										<span class="sev-text sev-{selectedGroup.severity}">
											<span class="sev-dot" aria-hidden="true"></span>
											{severityLabel(selectedGroup.severity, loc)}
										</span>
										<span class="muted">·</span>
										<span class="mono muted">{selectedGroup.namespace}</span>
									</div>
									<h2 class="inc-detail-title mono">
										{#if groupOwnerLink}
											<a href={groupOwnerLink} class="inc-link">
												{selectedGroup.ownerKind}/{selectedGroup.ownerName}
											</a>
										{:else}
											{selectedGroup.ownerKind}/{selectedGroup.ownerName}
										{/if}
									</h2>
									{#if ownerMemberHints.get(selectedGroup.id)}
										<p class="inc-owner-hint mono">{ownerMemberHints.get(selectedGroup.id)}</p>
									{/if}
									{#if !selectedGroup.ownerResolved}
										<p class="inc-unresolved-note muted">
											{tr(
												loc,
												'Владелец не подтверждён по UID среди загруженных объектов (удалён, пересоздан или недоступен) — переход отключён.',
												'Owner could not be verified by UID among loaded resources (deleted, replaced, or inaccessible) — link disabled.'
											)}
										</p>
									{/if}
								</div>
								<button
									type="button"
									class="btn btn-sm"
									aria-expanded={reportOpen}
									onclick={() => {
										reportOpen = !reportOpen;
										clearCopyState();
									}}
								>
									{reportOpen
										? tr(loc, 'Скрыть отчёт', 'Hide report')
										: tr(loc, 'Отчёт для тикета', 'Ticket report')}
								</button>
							</div>

							{#if reportOpen}
								<section class="inc-report-box" aria-label={tr(loc, 'Предпросмотр отчёта для тикета', 'Ticket report preview')}>
									<div class="inc-report-head">
										<span class="muted">
											{tr(
												loc,
												'Только allowlist: namespace, владелец, объекты, статусы, коды причин, образы, сводки событий.',
												'Allowlist only: namespace, owner, members, statuses, reason codes, images, event summaries.'
											)}
										</span>
										<div class="inc-report-actions">
											<button type="button" class="btn btn-sm" onclick={() => void copyReport()}>
												{#if copyState === 'copied'}
													<Check size={12} aria-hidden="true" />
													<span>{tr(loc, 'Скопировано', 'Copied')}</span>
												{:else}
													<Copy size={12} aria-hidden="true" />
													<span>{tr(loc, 'Копировать', 'Copy')}</span>
												{/if}
											</button>
										</div>
									</div>
									{#if copyState === 'failed'}
										<p class="inc-copy-error" role="alert">
											{tr(loc, 'Не удалось скопировать отчёт в буфер обмена.', 'Failed to copy report to clipboard.')}
										</p>
									{/if}
									<pre class="inc-report-pre mono">{reportText}</pre>
								</section>
							{/if}

							{#if selectedGroup.members.length > 1}
								<div class="inc-member-tabs" role="tablist" aria-label={tr(loc, 'Затронутые объекты', 'Affected resources')}>
									{#each selectedGroup.members as member (memberKey(member))}
										{@const mKey = memberKey(member)}
										{@const isActive = selectedMember && memberKey(selectedMember) === mKey}
										<button
											type="button"
											role="tab"
											aria-selected={isActive}
											class="inc-member-tab mono"
											class:active={isActive}
											onclick={() => (selectedMemberKey = mKey)}
										>
											{member.name}
										</button>
									{/each}
								</div>
							{/if}

							{#if selectedMember}
								<div class="inc-member-body">
									<div class="inc-member-head">
										<div>
											<span class="inc-owner-kind">{selectedMember.kind}</span>
											<a
												href={memberHref(clusterId, selectedGroup.namespace, selectedMember)}
												class="inc-link mono inc-member-name"
											>
												{selectedMember.name}
											</a>
											{#if selectedMember.kind === 'PersistentVolumeClaim'}
												<a
													href={`/c/${encodeURIComponent(clusterId)}/storage?ns=${encodeURIComponent(selectedGroup.namespace)}&claim=${encodeURIComponent(selectedMember.name)}`}
													class="inc-link muted"
													style="margin-left: 8px; font-size: 11.5px;"
												>
													{tr(loc, 'Связи томов', 'Storage map')}
												</a>
											{/if}
										</div>
										<div class="inc-member-status mono">
											<span>{selectedMember.status || '—'}</span>
											{#if selectedMember.reason}
												<span class="muted">· {selectedMember.reason}</span>
											{/if}
										</div>
									</div>

									{#if selectedMember.images.length > 0}
										<div class="inc-block">
											<h3 class="inc-block-title">{tr(loc, 'Образы контейнеров', 'Container images')}</h3>
											<ul class="inc-plain-list mono">
												{#each selectedMember.images as img (img)}
													<li>{img}</li>
												{/each}
											</ul>
										</div>
									{/if}

									{#if selectedMember.kind === 'PersistentVolumeClaim' && snapshot.sources.storageClasses !== 'ok'}
										<p class="inc-inline-note muted">
											{tr(
												loc,
												`StorageClasses: ${incidentSourceStatusLabel(snapshot.sources.storageClasses, loc)} — режим привязки тома не подтверждён.`,
												`StorageClasses: ${incidentSourceStatusLabel(snapshot.sources.storageClasses, loc)} — binding mode could not be verified.`
											)}
										</p>
									{/if}

									<div class="inc-block">
										<h3 class="inc-block-title">{tr(loc, 'Последние события', 'Recent events')}</h3>
										{#if selectedMember.events.length > 0}
											<ul class="inc-events-list">
												{#each selectedMember.events.slice(0, 5) as ev, idx (`${ev.reason}:${ev.at}:${idx}`)}
													<li class="inc-event-row">
														<span class="mono muted inc-event-time">
															{formatIncidentTimestamp(ev.at, loc)}
														</span>
														<span class="mono inc-event-reason">{ev.reason || '—'}</span>
														<span class="muted inc-event-type">{ev.type}</span>
														<span class="mono muted tabular-num">×{ev.count}</span>
													</li>
												{/each}
											</ul>
										{:else if snapshot.sources.events !== 'ok'}
											<p class="muted inc-inline-note">
												{tr(
													loc,
													`События: ${incidentSourceStatusLabel(snapshot.sources.events, loc)}.`,
													`Events: ${incidentSourceStatusLabel(snapshot.sources.events, loc)}.`
												)}
											</p>
										{:else}
											<p class="muted inc-inline-note">
												{tr(loc, 'Связанных событий не найдено.', 'No matching events observed.')}
											</p>
										{/if}
									</div>

									{#if selectedMember.scheduling}
										{@const sched = selectedMember.scheduling}
										<div class="inc-block inc-sched-block">
											<h3 class="inc-block-title">
												{tr(loc, 'Диагностика планировщика', 'Scheduling diagnostics')}
											</h3>

											{#if sched.message}
												<div class="inc-sched-msg-section">
													<div class="inc-sub-label">
														{tr(
															loc,
															'Объяснение планировщика (не входит в отчёт)',
															'Scheduler explanation (excluded from ticket report)'
														)}
													</div>
													<p class="inc-sched-msg">{sched.message}</p>
												</div>
											{/if}

											<div class="inc-sub-label">
												{tr(loc, 'Наблюдаемые факты', 'Observed facts')}
											</div>
											<dl class="inc-facts-grid">
												<dt>{tr(loc, 'Requests', 'Requests')}</dt>
												<dd class="mono">
													{sched.requests.length > 0 ? sched.requests.join('; ') : '—'}
												</dd>

												<dt>Node selector</dt>
												<dd class="mono">
													{sched.nodeSelector.length > 0 ? sched.nodeSelector.join(', ') : '—'}
												</dd>

												<dt>Tolerations</dt>
												<dd class="mono">
													{sched.tolerations.length > 0 ? sched.tolerations.join('; ') : '—'}
												</dd>

												<dt>Affinity</dt>
												<dd class="mono">
													{sched.affinity.length > 0 ? sched.affinity.join('; ') : '—'}
												</dd>

												<dt>PVC claims</dt>
												<dd class="mono">
													{sched.claims.length > 0 ? sched.claims.join('; ') : '—'}
												</dd>

												<dt>{tr(loc, 'Taints узлов', 'Node taints')}</dt>
												<dd class="mono">
													{#if snapshot.sources.nodes !== 'ok'}
														<span class="sev-warning">
															{tr(
																loc,
																`Неизвестно (${incidentSourceStatusLabel(snapshot.sources.nodes, loc)})`,
																`Unknown (${incidentSourceStatusLabel(snapshot.sources.nodes, loc)})`
															)}
														</span>
													{:else if snapshot.nodeTaints.length > 0}
														{snapshot.nodeTaints.join('; ')}
													{:else}
														<span class="muted">
															{tr(loc, 'Не обнаружены', 'None observed')}
														</span>
													{/if}
												</dd>
											</dl>
										</div>
									{/if}
								</div>
							{/if}
						</aside>
					{/if}
				</div>
			{/if}
		{/if}
	{/if}
</div>

<style>
	.inc-page {
		container-type: inline-size;
		container-name: incidents;
		padding: 14px 16px 28px;
		gap: 10px;
	}

	.inc-header {
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border);
	}

	.inc-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.inc-scope {
		font-size: 12px;
		color: var(--text-muted);
	}

	.inc-asof {
		font-size: 11.5px;
	}

	.inc-notice {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		padding: 5px 0 5px 10px;
		font-size: 12px;
		border-left: 2px solid var(--border);
		overflow-wrap: anywhere;
	}

	.inc-notice p {
		margin: 0;
	}

	.inc-notice-warn {
		border-left-color: var(--status-warn);
		color: var(--status-warn);
	}

	.inc-notice-error {
		border-left-color: var(--status-error);
		color: var(--status-error);
	}

	.inc-empty {
		padding: 20px 0;
		border-top: 1px solid var(--border-subtle);
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 6px;
	}

	.inc-empty-title {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.inc-empty p {
		margin: 0;
		font-size: 12.5px;
	}

	.inc-toolbar {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		min-width: 0;
	}

	.inc-search {
		flex: 1 1 240px;
		max-width: 360px;
		min-width: 0;
		gap: 6px;
	}

	.inc-search-icon {
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
		flex-shrink: 0;
	}

	.inc-search-clear {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		min-height: 0;
		padding: 0;
		cursor: pointer;
	}

	.inc-sev-filters {
		display: flex;
		align-items: center;
		gap: 4px;
		flex-wrap: wrap;
	}

	.inc-filter-btn {
		height: 28px;
		padding: 0 9px;
		background: transparent;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		font-size: 12px;
		cursor: pointer;
	}

	.inc-filter-btn:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.inc-filter-btn.active {
		border-color: var(--accent);
		color: var(--text-bright);
		font-weight: 500;
	}

	.inc-filter-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.inc-layout {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: 16px;
		align-items: start;
		min-width: 0;
	}

	.inc-owner-head {
		display: inline-flex;
		align-items: baseline;
		gap: 6px;
		flex-wrap: wrap;
	}

	.inc-owner-unverified {
		font-size: 11px;
		color: var(--status-warn);
	}

	.inc-owner-hint {
		margin: 1px 0 0;
		font-size: 11px;
		color: var(--text-dim);
		overflow-wrap: anywhere;
	}

	.inc-owner-reasons-inline {
		display: none;
		margin-top: 2px;
		font-size: 11px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.inc-unresolved-note {
		margin: 3px 0 0;
		font-size: 11.5px;
		line-height: 1.35;
	}

	.inc-list-pane,
	.inc-detail-pane {
		min-width: 0;
	}

	.inc-table-wrap {
		width: 100%;
		overflow-x: auto;
	}

	.inc-table {
		width: 100%;
		border-collapse: collapse;
	}

	.inc-table th {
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

	.inc-table td {
		padding: 6px 8px;
		border-bottom: 1px solid var(--border-subtle);
		vertical-align: top;
	}

	.inc-tr {
		cursor: pointer;
	}

	.inc-tr:hover td {
		background: var(--bg-hover);
	}

	.inc-tr.selected td {
		background: var(--bg-selected);
	}

	.inc-tr.selected td:first-child {
		box-shadow: inset 2px 0 0 var(--accent);
	}

	.inc-row-btn {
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

	.inc-row-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: var(--radius-xs);
	}

	.inc-owner-kind {
		font-size: 11px;
		color: var(--text-dim);
		margin-right: 4px;
	}

	.inc-owner-name {
		color: var(--text-bright);
		font-weight: 500;
		overflow-wrap: anywhere;
	}

	.cell-reasons {
		overflow-wrap: anywhere;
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
		flex-shrink: 0;
	}

	.sev-error {
		color: var(--status-error);
	}

	.sev-warning {
		color: var(--status-warn);
	}

	.sev-info {
		color: var(--text-muted);
	}

	.inc-detail-pane {
		border-top: 1px solid var(--border);
		padding-top: 10px;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.inc-detail-head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 10px;
		flex-wrap: wrap;
	}

	.inc-detail-title-wrap {
		min-width: 0;
	}

	.inc-detail-meta {
		display: flex;
		align-items: center;
		gap: 6px;
		margin-bottom: 2px;
	}

	.inc-detail-title {
		margin: 0;
		font-size: 14px;
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.inc-link {
		color: var(--text-bright);
		text-decoration: none;
		overflow-wrap: anywhere;
	}

	.inc-link:hover {
		text-decoration: underline;
		text-underline-offset: 2px;
	}

	.inc-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: var(--radius-xs);
	}

	.inc-report-box {
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border-subtle);
		padding: 8px 0;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.inc-report-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
		font-size: 11.5px;
	}

	.inc-copy-error {
		margin: 0;
		font-size: 12px;
		color: var(--status-error);
	}

	.inc-report-pre {
		margin: 0;
		padding: 8px 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		font-size: 11.5px;
		line-height: 1.45;
		color: var(--text);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		max-height: 240px;
		overflow-y: auto;
	}

	.inc-member-tabs {
		display: flex;
		gap: 4px;
		flex-wrap: wrap;
		border-bottom: 1px solid var(--border-subtle);
	}

	.inc-member-tab {
		padding: 5px 8px;
		background: transparent;
		border: 0;
		border-bottom: 2px solid transparent;
		margin-bottom: -1px;
		color: var(--text-muted);
		font-size: 12px;
		cursor: pointer;
	}

	.inc-member-tab:hover {
		color: var(--text-bright);
	}

	.inc-member-tab.active {
		color: var(--text-bright);
		border-bottom-color: var(--accent);
	}

	.inc-member-tab:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
	}

	.inc-member-body {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.inc-member-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
	}

	.inc-member-name {
		font-weight: 600;
		font-size: 13px;
	}

	.inc-member-status {
		font-size: 12px;
		color: var(--text);
	}

	.inc-block {
		border-top: 1px solid var(--border-subtle);
		padding-top: 8px;
		display: flex;
		flex-direction: column;
		gap: 5px;
	}

	.inc-block-title {
		margin: 0;
		font-size: 12px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.inc-plain-list,
	.inc-events-list {
		margin: 0;
		padding: 0;
		list-style: none;
		display: flex;
		flex-direction: column;
		gap: 4px;
		font-size: 12px;
		overflow-wrap: anywhere;
	}

	.inc-event-row {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr) auto auto;
		gap: 8px;
		align-items: baseline;
		font-size: 12px;
	}

	.inc-event-time {
		font-size: 11px;
		white-space: nowrap;
	}

	.inc-event-reason {
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.inc-event-type {
		font-size: 11px;
	}

	.inc-inline-note {
		margin: 0;
		font-size: 12px;
	}

	.inc-sched-msg-section {
		padding-bottom: 6px;
		border-bottom: 1px solid var(--border-subtle);
		margin-bottom: 4px;
	}

	.inc-sub-label {
		font-size: 11px;
		font-weight: 500;
		color: var(--text-dim);
		margin-bottom: 2px;
	}

	.inc-sched-msg {
		margin: 0;
		font-size: 12px;
		line-height: 1.4;
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.inc-facts-grid {
		margin: 0;
		display: grid;
		grid-template-columns: 116px minmax(0, 1fr);
		gap: 4px 10px;
		font-size: 12px;
	}

	.inc-facts-grid dt {
		color: var(--text-muted);
	}

	.inc-facts-grid dd {
		margin: 0;
		color: var(--text);
		overflow-wrap: anywhere;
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

	@container incidents (min-width: 980px) {
		.inc-layout {
			grid-template-columns: minmax(0, 1.05fr) minmax(0, 1fr);
		}
	}

	@container incidents (min-width: 980px) and (max-width: 1240px) {
		.inc-table .col-reasons {
			display: none;
		}

		.inc-owner-reasons-inline {
			display: block;
		}
	}

	@container incidents (max-width: 700px) {
		.inc-table .col-reasons {
			display: none;
		}

		.inc-owner-reasons-inline {
			display: block;
		}
	}

	@container incidents (max-width: 560px) {
		.inc-table-wrap {
			overflow-x: visible;
		}

		.inc-table {
			display: block;
		}

		.inc-table thead {
			position: absolute;
			width: 1px;
			height: 1px;
			overflow: hidden;
			clip: rect(0, 0, 0, 0);
			white-space: nowrap;
		}

		.inc-table tbody {
			display: block;
			border-top: 1px solid var(--border);
		}

		.inc-tr {
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			gap: 3px 10px;
			padding: 8px 0;
			border-bottom: 1px solid var(--border-subtle);
		}

		.inc-table td {
			display: flex;
			align-items: baseline;
			gap: 5px;
			padding: 0;
			border: 0;
		}

		.cell-owner,
		.cell-reasons {
			grid-column: 1 / -1;
		}

		.inc-table td[data-label]:not(.cell-owner):not(.cell-sev)::before {
			content: attr(data-label) ':';
			color: var(--text-dim);
			font-family: var(--font-sans);
			font-size: 11px;
		}

		.inc-event-row {
			grid-template-columns: minmax(0, 1fr) auto;
		}

		.inc-facts-grid {
			grid-template-columns: minmax(0, 1fr);
			gap: 2px;
		}
	}
</style>
