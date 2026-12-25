<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, RefreshCw, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		isValidScheduleNamespace,
		getSchedules,
		SCHEDULE_SOURCE_KEYS,
		schedulesErrorMessage,
		type ScheduleCronJob,
		type ScheduleJobStatus,
		type ScheduleSource,
		type SchedulesSnapshot
	} from '$lib/api/schedules';
	import { estimateNextRun, formatScheduleTime, type NextRunEstimate } from '$lib/resources/cronSchedule';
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
	let hasConcreteNs = $derived(isValidScheduleNamespace(trimmedNs));
	let scopeKey = $derived(JSON.stringify([clusterId, trimmedNs]));

	let snapshot = $state<SchedulesSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? schedulesErrorMessage(rawError, loc) : '');

	let query = $state('');
	let selectedName = $state('');
	let manualNs = $state('');
	let manualNsError = $state('');
	let searchInputEl = $state<HTMLInputElement | null>(null);
	let listPaneEl = $state<HTMLElement | null>(null);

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
		return SCHEDULE_SOURCE_KEYS.filter((k) => snapshot!.sources[k] !== 'ok').map((k) => ({
			key: k,
			status: snapshot!.sources[k]
		}));
	});
	let cronjobsReadable = $derived(Boolean(snapshot && snapshot.sources.cronjobs === 'ok'));
	let visibleCronJobs = $derived.by(() => {
		if (!snapshot) return [];
		const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
		const list = snapshot.cronJobs.filter((cj) => {
			if (tokens.length === 0) return true;
			const hay = `${cj.name} ${cj.schedule} ${cj.timeZone} ${cj.jobs.map((j) => j.name).join(' ')}`.toLowerCase();
			return tokens.every((tok) => hay.includes(tok));
		});
		return [...list].sort((a, b) => a.name.localeCompare(b.name));
	});
	let selectedCronJob = $derived.by<ScheduleCronJob | null>(() => {
		if (!snapshot || visibleCronJobs.length === 0 || !selectedName) return null;
		return visibleCronJobs.find((cj) => cj.name === selectedName) ?? null;
	});

	function sourceStatusLabel(status: ScheduleSource): string {
		if (status === 'forbidden') return tr(loc, 'нет прав', 'forbidden');
		if (status === 'unavailable') return tr(loc, 'недоступно', 'unavailable');
		if (status === 'limit') return tr(loc, 'лимит', 'limit');
		return 'ok';
	}

	function jobStatusTone(status: ScheduleJobStatus): string {
		if (status === 'Complete') return 'running';
		if (status === 'Failed') return 'error';
		if (status === 'Running') return 'warn';
		return 'muted';
	}

	function estimateFor(cj: ScheduleCronJob, asOf: number): NextRunEstimate {
		return estimateNextRun(cj.schedule, cj.timeZone, cj.suspended, asOf);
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

	async function fetchSchedules(cId: string, ns: string, expectedScope: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;
		try {
			const data = await getSchedules(cId, ns, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			snapshot = data;
			const prev = untrack(() => selectedName);
			selectedName = data.cronJobs.some((cj) => cj.name === prev)
				? prev
				: [...data.cronJobs].sort((a, b) => a.name.localeCompare(b.name))[0]?.name ?? '';
		} catch (err: unknown) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (isAuthError(err)) {
				snapshot = null;
				selectedName = '';
			}
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function handleRowKeydown(event: KeyboardEvent, index: number) {
		const total = visibleCronJobs.length;
		if (total === 0) return;
		let nextIndex = -1;
		if (event.key === 'ArrowDown') nextIndex = Math.min(total - 1, index + 1);
		else if (event.key === 'ArrowUp') nextIndex = Math.max(0, index - 1);
		else if (event.key === 'Home') nextIndex = 0;
		else if (event.key === 'End') nextIndex = total - 1;
		else return;

		event.preventDefault();
		selectedName = visibleCronJobs[nextIndex].name;
		void tick().then(() => {
			listPaneEl?.querySelector<HTMLButtonElement>(`[data-schedule-row="${nextIndex}"]`)?.focus();
		});
	}

	function navigateNs(nextNs: string) {
		if (!clusterId || !isValidScheduleNamespace(nextNs)) {
			manualNsError = tr(
				loc,
				'Введите корректное DNS-1123 имя namespace.',
				'Enter a valid DNS-1123 namespace name.'
			);
			return;
		}
		manualNsError = '';
		void goto(`/c/${encodeURIComponent(clusterId)}/schedules?ns=${encodeURIComponent(nextNs)}`, {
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
		void fetchSchedules(clusterId, trimmedNs, scopeKey);
	}

	$effect(() => {
		const list = visibleCronJobs;
		const current = untrack(() => selectedName);
		if (list.length === 0) {
			if (current) selectedName = '';
			return;
		}
		if (!list.some((cj) => cj.name === current)) {
			selectedName = list[0].name;
		}
	});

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
		selectedName = '';
		manualNsError = '';
		if (!valid) {
			manualNs = untrack(() => (ns === '*' ? '' : ns));
			return;
		}
		void fetchSchedules(cId, ns, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nsGen += 1;
		nsController?.abort();
		nsController = null;
	});
</script>

<div class="clusters-scroll sc-page">
	<header class="page-header-row sc-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Расписания', 'Schedules')}</h1>
			{#if snapshot}
				<span class="page-count-badge tabular-num">
					{#if !cronjobsReadable && snapshot.cronJobs.length === 0}
						—
					{:else}
						{query.trim() ? `${visibleCronJobs.length}/${snapshot.cronJobs.length}` : snapshot.cronJobs.length}
					{/if}
				</span>
			{/if}
			{#if hasConcreteNs}
				<span class="sc-scope mono">{trimmedNs}</span>
			{/if}
			{#if snapshot}
				<span class="muted tabular-num">{formatScheduleTime(snapshot.asOf, '', loc)}</span>
			{/if}
		</div>
		<div class="sc-header-actions">
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={loading || !hasConcreteNs}
				aria-label={tr(loc, 'Обновить расписания', 'Refresh schedules')}
				onclick={refresh}
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{t(loc, 'refresh')}</span>
			</button>
		</div>
	</header>

	{#if !hasConcreteNs}
		<section class="sc-picker" aria-label={tr(loc, 'Выбор namespace', 'Select namespace')}>
			<h2 class="sc-section-title">{tr(loc, 'Выберите один namespace', 'Select a single namespace')}</h2>
			<p class="muted sc-note">
				{tr(
					loc,
					'История запусков CronJob и привязанных Job/Pod загружается для одного namespace.',
					'CronJob history and owned Job/Pod links are loaded for a single namespace.'
				)}
			</p>
			<form class="sc-picker-form" onsubmit={submitManualNs}>
				<input
					type="text"
					class="sc-ns-input mono"
					list="schedules-ns-list"
					bind:value={manualNs}
					placeholder={tr(loc, 'Например, apps', 'e.g. apps')}
					aria-label="Namespace"
				/>
				<datalist id="schedules-ns-list">
					{#each nsSuggestions as item (item)}
						<option value={item}></option>
					{/each}
				</datalist>
				<button type="submit" class="btn btn-sm">{tr(loc, 'Открыть', 'Open')}</button>
			</form>
			{#if manualNsError}
				<p class="tone-error sc-note" role="alert">{manualNsError}</p>
			{/if}
			{#if nsSuggestions.length > 0}
				<div class="sc-ns-chips">
					{#each nsSuggestions.slice(0, 12) as item (item)}
						<button type="button" class="sc-ns-chip mono" onclick={() => navigateNs(item)}>
							{item}
						</button>
					{/each}
				</div>
			{/if}
		</section>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status">
			<div class="loading-spinner"></div>
			<p class="empty-state-desc">{tr(loc, 'Загрузка расписаний…', 'Loading schedules…')}</p>
		</div>
	{:else if errorMessage && !snapshot}
		<div class="sc-notice sc-notice-error" role="alert">
			<p>{errorMessage}</p>
			<button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button>
		</div>
	{:else if snapshot}
		{#if errorMessage}
			<div class="sc-notice sc-notice-error" role="alert">{errorMessage}</div>
		{/if}

		{#if degraded.length > 0}
			<div class="sc-notice sc-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>
					{tr(loc, 'Неполные источники:', 'Incomplete sources:')}
					{degraded.map((d) => `${d.key} (${sourceStatusLabel(d.status)})`).join(', ')}.
				</span>
			</div>
		{/if}

		{#if snapshot.cronJobs.length === 0}
			<div class="sc-empty" role="status">
				{#if !cronjobsReadable}
					<p class="sc-empty-title">{tr(loc, 'Не удалось проверить CronJobs', 'Unable to inspect CronJobs')}</p>
					<p class="muted">
						{tr(
							loc,
							`Источник cronjobs: ${sourceStatusLabel(snapshot.sources.cronjobs)}.`,
							`CronJobs source: ${sourceStatusLabel(snapshot.sources.cronjobs)}.`
						)}
					</p>
				{:else}
					<p class="sc-empty-title">{tr(loc, 'CronJob в этом namespace не найдены', 'No CronJobs found in this namespace')}</p>
				{/if}
			</div>
		{:else}
			<div class="search-filter-box sc-search">
				<span class="sc-search-icon" aria-hidden="true"><Search size={13} /></span>
				<input
					bind:this={searchInputEl}
					type="search"
					placeholder={tr(loc, 'CronJob, расписание или Job…', 'CronJob, schedule, or Job…')}
					aria-label={tr(loc, 'Фильтр расписаний', 'Filter schedules')}
					bind:value={query}
				/>
				{#if query}
					<button
						type="button"
						class="btn-ghost sc-search-clear"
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

			{#if visibleCronJobs.length === 0}
				<p class="muted sc-note">{tr(loc, 'Совпадений не найдено.', 'No matching CronJobs.')}</p>
			{:else}
				<div class="sc-layout">
					<section bind:this={listPaneEl} class="sc-list-pane" aria-label="CronJobs">
						<div class="sc-table-wrap">
							<table class="res-table sc-table">
								<thead>
									<tr>
										<th scope="col">CronJob</th>
										<th scope="col">{tr(loc, 'Расписание', 'Schedule')}</th>
										<th scope="col">{tr(loc, 'Следующий запуск', 'Next run')}</th>
										<th scope="col">{tr(loc, 'Запуски', 'Runs')}</th>
									</tr>
								</thead>
								<tbody>
									{#each visibleCronJobs as cj, idx (cj.name)}
										{@const active = cj.name === selectedName}
										{@const next = estimateFor(cj, snapshot.asOf)}
										<tr class="sc-tr" class:selected={active} onclick={() => (selectedName = cj.name)}>
											<td>
												<button
													type="button"
													data-schedule-row={idx}
													class="sc-row-btn"
													aria-current={active ? 'true' : undefined}
													tabindex={active ? 0 : -1}
													onclick={(e) => {
														e.stopPropagation();
														selectedName = cj.name;
													}}
													onkeydown={(e) => handleRowKeydown(e, idx)}
												>
													<span class="mono sc-cj-name">{cj.name}</span>
													{#if cj.suspended}
														<span class="tone-warn sc-sub">{tr(loc, 'приостановлен', 'suspended')}</span>
													{/if}
												</button>
											</td>
											<td class="mono">
												<div>{cj.schedule || '—'}</div>
												<div class="sc-sub muted">
													{cj.timeZone || tr(loc, 'TZ не задан (UTC*)', 'TZ unset (UTC*)')}
												</div>
											</td>
											<td class="mono tabular-num">
												{#if next.kind === 'suspended'}
													<span class="tone-warn">{tr(loc, 'Приостановлен', 'Suspended')}</span>
												{:else if next.kind === 'unsupported'}
													<span class="tone-warn">
														{next.reason === 'invalid-timezone'
															? tr(loc, 'Неверная TZ', 'Invalid TZ')
															: tr(loc, 'Не поддерживается', 'Unsupported')}
													</span>
												{:else}
													<div>{formatScheduleTime(next.at, next.timeZone, loc)}</div>
													{#if next.assumedUtc}
														<div class="sc-sub muted">{tr(loc, 'оценка в UTC', 'assumed UTC')}</div>
													{:else}
														<div class="sc-sub muted">{next.timeZone}</div>
													{/if}
												{/if}
											</td>
											<td class="mono tabular-num">
												{snapshot.sources.jobs !== 'ok' ? '—' : cj.jobs.length}
											</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					</section>

					{#if selectedCronJob}
						{@const nextSel = estimateFor(selectedCronJob, snapshot.asOf)}
						<aside class="sc-detail-pane" aria-label={tr(loc, 'История запусков', 'Run history')}>
							<div class="sc-detail-head">
								<h2 class="sc-detail-title mono">
									<a
										href={`/c/${encodeURIComponent(clusterId)}/resources/cronjobs/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(selectedCronJob.name)}`}
										class="sc-link"
									>
										{selectedCronJob.name}
									</a>
								</h2>
								<span class="muted">{selectedCronJob.concurrencyPolicy || '—'}</span>
							</div>

							<dl class="sc-kv">
								<dt>{tr(loc, 'Расписание', 'Schedule')}</dt>
								<dd class="mono">{selectedCronJob.schedule || '—'}</dd>
								<dt>TimeZone</dt>
								<dd class="mono">
									{#if selectedCronJob.timeZone}
										{selectedCronJob.timeZone}
									{:else}
										{tr(loc, 'не задана (оценка в UTC, TZ контроллера неизвестна)', 'unset (estimated in UTC; controller TZ unknown)')}
									{/if}
								</dd>
								<dt>{tr(loc, 'Следующий запуск', 'Next run')}</dt>
								<dd class="mono">
									{#if nextSel.kind === 'suspended'}
										<span class="tone-warn">{tr(loc, 'Приостановлен — запуск не планируется', 'Suspended — no run scheduled')}</span>
									{:else if nextSel.kind === 'unsupported'}
										<span class="tone-warn">
											{nextSel.reason === 'invalid-timezone'
												? tr(loc, 'Оценка недоступна: неизвестная IANA timeZone.', 'Estimate unavailable: unknown IANA timeZone.')
												: tr(loc, 'Оценка недоступна: неподдерживаемый формат cron.', 'Estimate unavailable: unsupported cron expression.')}
										</span>
									{:else}
										{formatScheduleTime(nextSel.at, nextSel.timeZone, loc)}
										<span class="muted"> ({nextSel.assumedUtc ? tr(loc, 'допущение UTC', 'UTC assumed') : nextSel.timeZone})</span>
									{/if}
								</dd>
								<dt>{tr(loc, 'Последний запуск', 'Last schedule')}</dt>
								<dd class="mono tabular-num">{formatScheduleTime(selectedCronJob.lastScheduleAt, selectedCronJob.timeZone, loc)}</dd>
								<dt>{tr(loc, 'Последний успех', 'Last successful')}</dt>
								<dd class="mono tabular-num">{formatScheduleTime(selectedCronJob.lastSuccessfulAt, selectedCronJob.timeZone, loc)}</dd>
							</dl>

							<section class="sc-history" aria-label="Jobs">
								<h3 class="sc-section-title">{tr(loc, 'История Job', 'Job history')}</h3>
								{#if snapshot.sources.jobs !== 'ok'}
									<p class="tone-warn sc-note">
										{tr(
											loc,
											`Неизвестно — источник jobs: ${sourceStatusLabel(snapshot.sources.jobs)}.`,
											`Unknown — jobs source: ${sourceStatusLabel(snapshot.sources.jobs)}.`
										)}
									</p>
								{:else if selectedCronJob.jobs.length === 0}
									<p class="muted sc-note">{tr(loc, 'Связанных Job не найдено.', 'No owned Jobs found.')}</p>
								{:else}
									<ul class="sc-jobs-list">
										{#each selectedCronJob.jobs as job (job.name)}
											<li class="sc-job-item">
												<div class="sc-job-head">
													<a
														href={`/c/${encodeURIComponent(clusterId)}/resources/jobs/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(job.name)}`}
														class="sc-link mono sc-job-name"
													>
														{job.name}
													</a>
													<span class="mono tone-{jobStatusTone(job.status)}">{job.status}</span>
												</div>
												<div class="sc-job-times mono muted tabular-num">
													<span>{tr(loc, 'Старт:', 'Start:')} {formatScheduleTime(job.startedAt, selectedCronJob.timeZone, loc)}</span>
													<span>{tr(loc, 'Финиш:', 'End:')} {formatScheduleTime(job.finishedAt, selectedCronJob.timeZone, loc)}</span>
												</div>
												{#if snapshot.sources.pods !== 'ok'}
													<div class="sc-sub tone-warn">
														{tr(
															loc,
															`Pods: ${sourceStatusLabel(snapshot.sources.pods)}`,
															`Pods: ${sourceStatusLabel(snapshot.sources.pods)}`
														)}
													</div>
												{:else if job.pods.length > 0}
													<ul class="sc-pods-list">
														{#each job.pods as podName (podName)}
															{@const pHref = `/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(podName)}`}
															<li class="sc-pod-row mono">
																<a href={pHref} class="sc-link">{podName}</a>
																<a href={`${pHref}?tab=logs`} class="sc-logs-link">{tr(loc, 'Логи', 'Logs')}</a>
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
	.sc-page {
		container-type: inline-size;
		container-name: schedules;
		padding: 14px 16px 28px;
		gap: 12px;
	}

	.sc-header { padding-bottom: 10px; border-bottom: 1px solid var(--border); }
	.sc-header-actions { display: flex; align-items: center; gap: 6px; flex-shrink: 0; }
	.sc-scope { font-size: 12px; color: var(--text-muted); }

	.sc-notice {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		padding: 5px 0 5px 10px;
		font-size: 12px;
		border-left: 2px solid var(--border);
		overflow-wrap: anywhere;
	}
	.sc-notice p { margin: 0; }
	.sc-notice-warn { border-left-color: var(--status-warn); color: var(--status-warn); }
	.sc-notice-error { border-left-color: var(--status-error); color: var(--status-error); }

	.sc-picker { display: flex; flex-direction: column; gap: 8px; max-width: 520px; }
	.sc-picker-form { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
	.sc-ns-input { height: 30px; padding: 0 8px; background: var(--bg-card); border: 1px solid var(--border); border-radius: var(--radius-sm); color: var(--text-bright); min-width: 200px; }
	.sc-ns-chips { display: flex; gap: 4px; flex-wrap: wrap; }
	.sc-ns-chip { padding: 3px 8px; background: transparent; border: 1px solid var(--border); border-radius: var(--radius-sm); color: var(--text-muted); font-size: 11.5px; cursor: pointer; }
	.sc-ns-chip:hover { background: var(--bg-hover); color: var(--text-bright); }

	.sc-section-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.sc-note { margin: 0; font-size: 12px; line-height: 1.4; }
	.sc-empty { padding: 18px 0; border-top: 1px solid var(--border-subtle); display: flex; flex-direction: column; gap: 4px; }
	.sc-empty-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }

	.sc-search { max-width: 340px; gap: 6px; }
	.sc-search-icon { display: inline-flex; color: var(--text-dim); flex-shrink: 0; }
	.sc-search-clear { display: inline-flex; align-items: center; justify-content: center; width: 20px; height: 20px; padding: 0; cursor: pointer; }

	.sc-layout { display: grid; grid-template-columns: minmax(0, 1fr); gap: 16px; align-items: start; min-width: 0; }
	.sc-list-pane, .sc-detail-pane { min-width: 0; }
	.sc-table-wrap { width: 100%; overflow-x: auto; }
	.sc-table { width: 100%; border-collapse: collapse; }
	.sc-table th {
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
	.sc-table td { padding: 6px 8px; border-bottom: 1px solid var(--border-subtle); vertical-align: top; }
	.sc-tr { cursor: pointer; }
	.sc-tr:hover td { background: var(--bg-hover); }
	.sc-tr.selected td { background: var(--bg-selected); }
	.sc-tr.selected td:first-child { box-shadow: inset 2px 0 0 var(--accent); }
	.sc-row-btn { display: flex; flex-direction: column; align-items: flex-start; gap: 1px; width: 100%; padding: 0; background: transparent; border: 0; color: inherit; text-align: left; cursor: pointer; }
	.sc-row-btn:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 2px; border-radius: var(--radius-xs); }
	.sc-cj-name { color: var(--text-bright); font-weight: 500; overflow-wrap: anywhere; }
	.sc-sub { font-size: 11px; }

	.sc-detail-pane { border-top: 1px solid var(--border); padding-top: 10px; display: flex; flex-direction: column; gap: 12px; }
	.sc-detail-head { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
	.sc-detail-title { margin: 0; font-size: 14px; font-weight: 600; color: var(--text-bright); overflow-wrap: anywhere; }

	.sc-kv { margin: 0; display: grid; grid-template-columns: 126px minmax(0, 1fr); gap: 4px 10px; font-size: 12px; }
	.sc-kv dt { color: var(--text-muted); }
	.sc-kv dd { margin: 0; color: var(--text); overflow-wrap: anywhere; }

	.sc-history { border-top: 1px solid var(--border-subtle); padding-top: 8px; display: flex; flex-direction: column; gap: 8px; }
	.sc-jobs-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; }
	.sc-job-item { border-top: 1px solid var(--border-subtle); padding-top: 6px; display: flex; flex-direction: column; gap: 4px; }
	.sc-job-item:first-child { border-top: 0; padding-top: 0; }
	.sc-job-head { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
	.sc-job-name { font-weight: 500; }
	.sc-job-times { display: flex; gap: 12px; flex-wrap: wrap; font-size: 11.5px; }

	.sc-pods-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 3px; }
	.sc-pod-row { display: flex; align-items: baseline; gap: 10px; flex-wrap: wrap; font-size: 12px; }
	.sc-logs-link { color: var(--link); text-decoration: none; font-size: 11.5px; }
	.sc-logs-link:hover { text-decoration: underline; }

	.sc-link { color: var(--text-bright); text-decoration: none; overflow-wrap: anywhere; }
	.sc-link:hover { text-decoration: underline; text-underline-offset: 2px; }
	.sc-link:focus-visible, .sc-logs-link:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 2px; border-radius: var(--radius-xs); }

	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.tone-running { color: var(--status-running); }
	.tone-warn { color: var(--status-warn); }
	.tone-error { color: var(--status-error); }
	.tone-muted { color: var(--text-muted); }

	@container schedules (min-width: 980px) {
		.sc-layout {
			grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
		}
	}

	@container schedules (max-width: 540px) {
		.sc-kv { grid-template-columns: minmax(0, 1fr); gap: 2px; }
	}
</style>
