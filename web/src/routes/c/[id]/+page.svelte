<script lang="ts">
	import { page } from '$app/state';
	import { untrack } from 'svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import { getCertificateCalendar, type CalendarCertificate } from '$lib/api/certificates';
	import { getNodesMetrics, getPodsMetrics, type ResourceMetricsList } from '$lib/api/telemetry';
	import type { RawResource } from '$lib/api/types';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '$lib/stores/clusters';
	import {
		buildClusterOverview,
		formatOverviewSectionUrl,
		type ClusterOverviewModel,
		type OverviewSourceStatus
	} from '$lib/resources/clusterOverview';
	import { localeStore, pluralizeLocale, t, tr } from '$lib/i18n';
	import { RefreshCw } from '@lucide/svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns') || '*');
	let loc = $derived($localeStore);

	let loading = $state(true);
	let model = $state<ClusterOverviewModel | null>(null);
	let abortController: AbortController | null = null;
	let requestGen = 0;

	function classifyError(err: unknown, fallbackLabel: string): OverviewSourceStatus {
		if (err instanceof ApiClientError) {
			if (err.status === 403) return { status: 'forbidden', message: tr(loc, `Нет прав (403) для ${fallbackLabel}`, `Forbidden (403) for ${fallbackLabel}`) };
			if (err.status === 404 || err.code === 'METRICS_API_MISSING' || err.code === 'CERTIFICATE_API_UNAVAILABLE') {
				return { status: 'unavailable', message: tr(loc, `${fallbackLabel} недоступен в кластере`, `${fallbackLabel} is unavailable in this cluster`) };
			}
			return { status: 'error', message: err.message || tr(loc, `Ошибка чтения ${fallbackLabel}`, `Error loading ${fallbackLabel}`) };
		}
		return { status: 'error', message: tr(loc, `Ошибка чтения ${fallbackLabel}`, `Error loading ${fallbackLabel}`) };
	}

	async function loadOverview() {
		if (!clusterId) return;
		const gen = ++requestGen;
		if (abortController) abortController.abort();
		abortController = new AbortController();
		const signal = abortController.signal;

		loading = true;
		activeClusterId.set(clusterId);
		isCurrentResourceClusterScoped.set(false);
		activeResourceCount.set(null);

		const nsParam = namespace === '*' ? '*' : namespace;

		const [
			nsRes,
			nodesRes,
			podsRes,
			depsRes,
			stsRes,
			dsRes,
			eventsRes,
			nodeMetricsRes,
			podMetricsRes
		] = await Promise.allSettled([
			api.getAllResources(clusterId, 'namespaces', '_cluster', signal),
			api.getAllResources(clusterId, 'nodes', '_cluster', signal),
			api.getAllResources(clusterId, 'pods', nsParam, signal),
			api.getAllResources(clusterId, 'deployments', nsParam, signal),
			api.getAllResources(clusterId, 'statefulsets', nsParam, signal),
			api.getAllResources(clusterId, 'daemonsets', nsParam, signal),
			api.getAllResources(clusterId, 'events', nsParam, signal),
			getNodesMetrics(clusterId, signal),
			getPodsMetrics(clusterId, namespace === '*' ? undefined : namespace, signal)
		]);

		if (gen !== requestGen || signal.aborted) return;

		if (nsRes.status === 'fulfilled') {
			const nsNames = nsRes.value.items.map((n) => n.metadata.name).filter(Boolean);
			availableNamespacesStore.set(nsNames);
			namespacesForbiddenStore.set(false);
		} else if (nsRes.reason instanceof ApiClientError && nsRes.reason.status === 403) {
			namespacesForbiddenStore.set(true);
		}

		const nodes: RawResource[] = nodesRes.status === 'fulfilled' ? nodesRes.value.items : [];
		const nodesStatus: OverviewSourceStatus =
			nodesRes.status === 'fulfilled'
				? { status: 'ok', count: nodes.length }
				: classifyError(nodesRes.reason, 'Nodes');

		const pods: RawResource[] = podsRes.status === 'fulfilled' ? podsRes.value.items : [];
		const podsStatus: OverviewSourceStatus =
			podsRes.status === 'fulfilled'
				? { status: 'ok', count: pods.length }
				: classifyError(podsRes.reason, 'Pods');

		const deployments: RawResource[] = depsRes.status === 'fulfilled' ? depsRes.value.items : [];
		const statefulsets: RawResource[] = stsRes.status === 'fulfilled' ? stsRes.value.items : [];
		const daemonsets: RawResource[] = dsRes.status === 'fulfilled' ? dsRes.value.items : [];
		const workloadErrors = [depsRes, stsRes, dsRes].filter((r) => r.status === 'rejected');
		const workloadsStatus: OverviewSourceStatus =
			workloadErrors.length === 0
				? { status: 'ok' }
				: workloadErrors.length === 3
					? classifyError((workloadErrors[0] as PromiseRejectedResult).reason, 'Workloads')
					: { status: 'error', message: tr(loc, 'Часть workloads недоступна (403/ошибка)', 'Some workloads are unavailable (403/error)') };

		const events: RawResource[] = eventsRes.status === 'fulfilled' ? eventsRes.value.items : [];
		const eventsStatus: OverviewSourceStatus =
			eventsRes.status === 'fulfilled'
				? { status: 'ok', count: events.length }
				: classifyError(eventsRes.reason, 'Events');

		const nodeMetrics: ResourceMetricsList | null =
			nodeMetricsRes.status === 'fulfilled' ? nodeMetricsRes.value : null;
		const nodeMetricsStatus: OverviewSourceStatus =
			nodeMetricsRes.status === 'fulfilled'
				? { status: 'ok', count: nodeMetrics?.items.length ?? 0 }
				: classifyError(nodeMetricsRes.reason, tr(loc, 'Metrics API (узлы)', 'Metrics API (nodes)'));

		const podMetrics: ResourceMetricsList | null =
			podMetricsRes.status === 'fulfilled' ? podMetricsRes.value : null;
		const podMetricsStatus: OverviewSourceStatus =
			podMetricsRes.status === 'fulfilled'
				? { status: 'ok', count: podMetrics?.items.length ?? 0 }
				: classifyError(podMetricsRes.reason, 'Metrics API (Pods)');

		// Certificates check (honest coverage tracking)
		let certificates: CalendarCertificate[] = [];
		let certificatesStatus: OverviewSourceStatus & { scopeNote: string } = {
			status: 'namespace-required',
			scopeNote: tr(loc, 'Выберите конкретный namespace для проверки cert-manager', 'Select a specific namespace to inspect cert-manager')
		};

		if (namespace !== '*') {
			try {
				const cal = await getCertificateCalendar(clusterId, namespace, signal);
				if (gen !== requestGen || signal.aborted) return;
				certificates = cal.certificates;
				certificatesStatus = {
					status: 'ok',
					count: cal.certificates.length,
					scopeNote: `namespace: ${namespace}`
				};
			} catch (err) {
				if (gen !== requestGen || signal.aborted) return;
				certificatesStatus = {
					...classifyError(err, tr(loc, 'TLS-сертификаты', 'TLS certificates')),
					scopeNote: `namespace: ${namespace}`
				};
			}
		} else {
			// Scan up to 3 active non-system namespaces so default fixtures (`apps`/`default`) also appear honestly
			const podNs = Array.from(new Set(pods.map((p) => p.metadata.namespace).filter((n): n is string => Boolean(n && !n.startsWith('kube-')))));
			const candidateNs = (podNs.length > 0 ? podNs : $availableNamespacesStore.filter((n) => !n.startsWith('kube-'))).slice(0, 3);
			if (candidateNs.length > 0) {
				const scanned: string[] = [];
				let fatalCertStatus: (OverviewSourceStatus & { scopeNote: string }) | null = null;
				for (const nsItem of candidateNs) {
					try {
						const cal = await getCertificateCalendar(clusterId, nsItem, signal);
						if (gen !== requestGen || signal.aborted) return;
						scanned.push(nsItem);
						certificates.push(...cal.certificates);
					} catch (err) {
						if (gen !== requestGen || signal.aborted) return;
						const st = classifyError(err, tr(loc, 'TLS-сертификаты', 'TLS certificates'));
						if (st.status === 'unavailable') {
							fatalCertStatus = { ...st, scopeNote: tr(loc, `не установлен в ${nsItem}`, `not installed in ${nsItem}`) };
							break;
						}
						if (st.status === 'forbidden' && scanned.length === 0) {
							fatalCertStatus = { ...st, scopeNote: tr(loc, `нет прав в ${nsItem}`, `forbidden in ${nsItem}`) };
						}
					}
				}
				if (fatalCertStatus && scanned.length === 0) {
					certificatesStatus = fatalCertStatus;
				} else if (scanned.length > 0) {
					certificatesStatus = {
						status: 'ok',
						count: certificates.length,
						scopeNote: tr(loc, `проверены namespace: ${scanned.join(', ')}`, `scanned namespaces: ${scanned.join(', ')}`)
					};
				}
			}
		}

		model = buildClusterOverview({
			clusterId,
			namespace,
			nodes,
			nodesStatus,
			pods,
			podsStatus,
			deployments,
			statefulsets,
			daemonsets,
			workloadsStatus,
			events,
			eventsStatus,
			nodeMetrics,
			nodeMetricsStatus,
			podMetrics,
			podMetricsStatus,
			certificates,
			certificatesStatus,
			locale: loc
		});
		loading = false;
	}

	$effect(() => {
		void `${clusterId}:${namespace}`;
		untrack(() => {
			void loadOverview();
		});
		return () => {
			requestGen++;
			abortController?.abort();
		};
	});
</script>

<div class="overview-page-scroll">
	<div class="page-header">
		<div class="page-header-row">
			<div class="page-title-wrap">
				<h1 class="page-title">{t(loc, 'clusterOverview')}</h1>
				<span class="page-summary-scope">
					{namespace === '*' ? t(loc, 'entireCluster') : `namespace: ${namespace}`}
				</span>
			</div>
			<div class="page-actions-bar">
				<a class="hdr-btn hdr-btn-quiet" href={`/c/${encodeURIComponent(clusterId)}/topology${namespace !== '*' ? `?ns=${encodeURIComponent(namespace)}` : ''}`}>
					{t(loc, 'topology')}
				</a>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					disabled={loading}
					onclick={() => void loadOverview()}
				>
					<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
					<span>{t(loc, 'refresh')}</span>
				</button>
			</div>
		</div>
	</div>

	<div class="overview-content">
		{#if loading && !model}
			<div class="overview-state">{t(loc, 'loadingOverview')}</div>
		{:else if model}
			<!-- Coverage & Permissions Matrix -->
			<section class="overview-section" aria-label={t(loc, 'resourceSummaryAria')}>
				<div class="overview-metrics-strip">
					<div class="overview-stat">
						<div class="overview-stat-label">{t(loc, 'clusterCpu')}</div>
						{#if model.sources.nodeMetrics.status !== 'ok'}
							<div class="overview-stat-val muted">{model.sources.nodeMetrics.message}</div>
						{:else if model.cpu.available}
							<div class="overview-stat-val tabular-num">
								{model.cpu.usedFormatted}
								{#if model.cpu.allocatableFormatted !== '—'}
									<span class="overview-stat-sub">/ {model.cpu.allocatableFormatted} ({model.cpu.percentFormatted})</span>
								{/if}
							</div>
							<div class="overview-stat-hint">
								{#if model.cpu.allocatableFormatted !== '—'}
									{loc === 'en' ? 'Coverage:' : 'Покрытие:'} {model.cpu.reportingNodes}/{model.cpu.totalNodes} {pluralizeLocale(loc, model.cpu.totalNodes, ['узел', 'узла', 'узлов'], ['node', 'nodes'])}
								{:else if model.cpu.totalNodes > 0}
									{loc === 'en'
										? `Coverage: ${model.cpu.reportingNodes}/${model.cpu.totalNodes} nodes (% needs full coverage)`
										: `Покрытие: ${model.cpu.reportingNodes}/${model.cpu.totalNodes} ${pluralizeLocale(loc, model.cpu.totalNodes, ['узел', 'узла', 'узлов'], ['node', 'nodes'])} (процент при полном охвате)`}
								{:else}
									{loc === 'en' ? 'Coverage:' : 'Покрытие:'} {model.cpu.reportingNodes} {pluralizeLocale(loc, model.cpu.reportingNodes, ['узел', 'узла', 'узлов'], ['node', 'nodes'])}
								{/if}
							</div>
						{:else}
							<div class="overview-stat-val muted">{t(loc, 'noNodeData')}</div>
						{/if}
					</div>

					<div class="overview-stat">
						<div class="overview-stat-label">{t(loc, 'clusterMemory')}</div>
						{#if model.sources.nodeMetrics.status !== 'ok'}
							<div class="overview-stat-val muted">{model.sources.nodeMetrics.message}</div>
						{:else if model.memory.available}
							<div class="overview-stat-val tabular-num">
								{model.memory.usedFormatted}
								{#if model.memory.allocatableFormatted !== '—'}
									<span class="overview-stat-sub">/ {model.memory.allocatableFormatted} ({model.memory.percentFormatted})</span>
								{/if}
							</div>
							<div class="overview-stat-hint">
								{#if model.memory.allocatableFormatted !== '—'}
									{loc === 'en' ? 'Coverage:' : 'Покрытие:'} {model.memory.reportingNodes}/{model.memory.totalNodes} {pluralizeLocale(loc, model.memory.totalNodes, ['узел', 'узла', 'узлов'], ['node', 'nodes'])}
								{:else if model.memory.totalNodes > 0}
									{loc === 'en'
										? `Coverage: ${model.memory.reportingNodes}/${model.memory.totalNodes} nodes (% needs full coverage)`
										: `Покрытие: ${model.memory.reportingNodes}/${model.memory.totalNodes} ${pluralizeLocale(loc, model.memory.totalNodes, ['узел', 'узла', 'узлов'], ['node', 'nodes'])} (процент при полном охвате)`}
								{:else}
									{loc === 'en' ? 'Coverage:' : 'Покрытие:'} {model.memory.reportingNodes} {pluralizeLocale(loc, model.memory.reportingNodes, ['узел', 'узла', 'узлов'], ['node', 'nodes'])}
								{/if}
							</div>
						{:else}
							<div class="overview-stat-val muted">{t(loc, 'noNodeData')}</div>
						{/if}
					</div>

					<div class="overview-stat">
						<div class="overview-stat-label">
							<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'nodes', namespace)}>{t(loc, 'nodesLabel')}</a>
						</div>
						{#if model.nodeSummary.available}
							<div class="overview-stat-val tabular-num">
								{model.nodeSummary.ready} / {model.nodeSummary.total}
								<span class="overview-stat-sub">Ready</span>
							</div>
							<div class="overview-stat-hint" class:status-warn={model.nodeSummary.notReady > 0}>
								{model.nodeSummary.notReady > 0
									? `${model.nodeSummary.notReady} ${pluralizeLocale(loc, model.nodeSummary.notReady, ['требует внимания', 'требуют внимания', 'требуют внимания'], ['need attention', 'need attention'])}`
									: t(loc, 'allNodesReady')}
							</div>
						{:else}
							<div class="overview-stat-val muted">{model.sources.nodes.message}</div>
						{/if}
					</div>

					<div class="overview-stat">
						<div class="overview-stat-label">
							<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'pods', namespace)}>Pods</a>
						</div>
						{#if model.podSummary.available}
							{@const podParts = [
								model.podSummary.running > 0
									? `${model.podSummary.running} ${pluralizeLocale(loc, model.podSummary.running, ['работает', 'работают', 'работают'], ['running', 'running'])}`
									: '',
								model.podSummary.error > 0
									? `${model.podSummary.error} ${pluralizeLocale(loc, model.podSummary.error, ['ошибка', 'ошибки', 'ошибок'], ['error', 'errors'])}`
									: '',
								model.podSummary.warn > 0
									? `${model.podSummary.warn} ${pluralizeLocale(loc, model.podSummary.warn, ['не готов', 'не готовы', 'не готовы'], ['not ready', 'not ready'])}`
									: '',
								model.podSummary.completed > 0
									? `${model.podSummary.completed} ${pluralizeLocale(loc, model.podSummary.completed, ['завершён', 'завершены', 'завершено'], ['completed', 'completed'])}`
									: '',
								model.podSummary.unknown > 0
									? `${model.podSummary.unknown} ${pluralizeLocale(loc, model.podSummary.unknown, ['неизвестно', 'неизвестно', 'неизвестно'], ['unknown', 'unknown'])}`
									: ''
							]
								.filter(Boolean)
								.join(', ')}
							<div class="overview-stat-val tabular-num">
								{model.podSummary.total}
							</div>
							<div class="overview-stat-sub">
								{podParts || (loc === 'en' ? 'no items' : 'нет объектов')}
							</div>
							<div class="overview-stat-hint" class:status-warn={model.podSummary.totalRestarts > 0}>
								{loc === 'en' ? 'Total container restarts:' : 'Всего рестартов контейнеров:'} {model.podSummary.totalRestarts}
							</div>
						{:else}
							<div class="overview-stat-val muted">{model.sources.pods.message}</div>
						{/if}
					</div>

					<div class="overview-stat">
						<div class="overview-stat-label">
							<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'events', namespace)}>{t(loc, 'warningsLabel')}</a>
						</div>
						{#if model.warnings.available}
							<div class="overview-stat-val tabular-num" class:status-warn={model.warnings.total > 0}>
								{model.warnings.total}
							</div>
							<div class="overview-stat-hint">
								{namespace === '*' ? t(loc, 'allNamespacesScope') : (loc === 'en' ? `in namespace ${namespace}` : `в namespace ${namespace}`)}
							</div>
						{:else}
							<div class="overview-stat-val muted">{model.sources.events.message}</div>
						{/if}
					</div>
				</div>
			</section>

			<!-- Problematic workloads & pods -->
			<section class="overview-section">
				<div class="section-head">
					<h2 class="overview-section-title">{t(loc, 'problemWorkloadsTitle')}</h2>
					<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'pods', namespace)}>{t(loc, 'allPodsLink')}</a>
				</div>
				{#if model.sources.workloads.status !== 'ok' && model.sources.pods.status !== 'ok'}
					<div class="overview-note">{model.sources.pods.message || model.sources.workloads.message}</div>
				{:else if model.problemWorkloads.length === 0 && model.podSummary.problemPods.length === 0 && model.nodeSummary.unreadyNodes.length === 0}
					<div class="overview-note">{t(loc, 'noProblemObjects')}</div>
				{:else}
					<div class="table-scroll">
						<table class="res-table">
							<thead>
								<tr>
									<th>{t(loc, 'colType')}</th>
									<th>{t(loc, 'colName')}</th>
									<th>Namespace</th>
									<th>{t(loc, 'colState')}</th>
									<th style="text-align: right;">{t(loc, 'colRestartsReady')}</th>
								</tr>
							</thead>
							<tbody>
								{#each model.nodeSummary.unreadyNodes as n (n.name)}
									<tr class="res-row">
										<td class="mono">Node</td>
										<td><a class="res-link" href={n.href}>{n.name}</a></td>
										<td class="mono">—</td>
										<td class="status-warn">{n.reason}</td>
										<td style="text-align: right;">NotReady</td>
									</tr>
								{/each}
								{#each model.problemWorkloads as w (`${w.kind}:${w.namespace}:${w.name}`)}
									<tr class="res-row">
										<td class="mono">{w.kind}</td>
										<td><a class="res-link" href={w.href}>{w.name}</a></td>
										<td class="mono">{w.namespace}</td>
										<td class="status-warn">{tr(loc, 'Недостаточно реплик', 'Insufficient replicas')}</td>
										<td class="tabular-num" style="text-align: right;">{w.readyLabel}</td>
									</tr>
								{/each}
								{#each model.podSummary.problemPods as p (`${p.namespace}:${p.name}`)}
									<tr class="res-row">
										<td class="mono">Pod</td>
										<td><a class="res-link" href={p.href}>{p.name}</a></td>
										<td class="mono">{p.namespace}</td>
										<td class={p.statusClass}>{p.status}</td>
										<td class="tabular-num" style="text-align: right;">{p.restarts}</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
			</section>

			<!-- Top Restarts & Resource Consumers side by side cleanly -->
			<div class="overview-split-tables">
				<section class="overview-section">
					<div class="section-head">
						<h2 class="overview-section-title">{loc === 'en' ? 'Pod Restarts' : 'Рестарты Pods'}</h2>
					</div>
					{#if !model.podSummary.available}
						<div class="overview-note">{model.sources.pods.message}</div>
					{:else if model.podSummary.topRestarts.length === 0}
						<div class="overview-note">{t(loc, 'noRestartContainers')}</div>
					{:else}
						<table class="res-table">
							<thead>
								<tr>
									<th>Pod</th>
									<th>Namespace</th>
									<th style="text-align: right;">{loc === 'en' ? 'Restarts' : 'Рестарты'}</th>
								</tr>
							</thead>
							<tbody>
								{#each model.podSummary.topRestarts as p (`${p.namespace}:${p.name}`)}
									<tr class="res-row">
										<td><a class="res-link" href={p.href}>{p.name}</a></td>
										<td class="mono">{p.namespace}</td>
										<td class="tabular-num status-warn" style="text-align: right;">{p.restarts}</td>
									</tr>
								{/each}
							</tbody>
						</table>
					{/if}
				</section>

				<section class="overview-section">
					<div class="section-head">
						<h2 class="overview-section-title">{loc === 'en' ? 'CPU / Memory Usage (Pods)' : 'Потребление CPU / RAM (Pods)'}</h2>
					</div>
					{#if model.sources.podMetrics.status !== 'ok'}
						<div class="overview-note">{model.sources.podMetrics.message}</div>
					{:else if model.topPodConsumers.length === 0}
						<div class="overview-note">{loc === 'en' ? 'No active Pod metrics in selected scope.' : 'Нет активных метрик Pods в выбранной области.'}</div>
					{:else}
						<table class="res-table">
							<thead>
								<tr>
									<th>Pod</th>
									<th style="text-align: right;">CPU</th>
									<th style="text-align: right;">RAM</th>
								</tr>
							</thead>
							<tbody>
								{#each model.topPodConsumers as c (`${c.namespace}:${c.name}`)}
									<tr class="res-row">
										<td><a class="res-link" href={c.href}>{c.name}</a></td>
										<td class="tabular-num" style="text-align: right;">{c.cpuText}</td>
										<td class="tabular-num" style="text-align: right;">{c.memoryText}</td>
									</tr>
								{/each}
							</tbody>
						</table>
					{/if}
				</section>
			</div>

			<!-- Warning Events -->
			<section class="overview-section">
				<div class="section-head">
					<h2 class="overview-section-title">{loc === 'en' ? 'Warnings (Events)' : 'Предупреждения (Events)'}</h2>
					<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'events', namespace)}>{loc === 'en' ? 'All Events' : 'Все Events'}</a>
				</div>
				{#if !model.warnings.available}
					<div class="overview-note">{model.sources.events.message}</div>
				{:else if model.warnings.items.length === 0}
					<div class="overview-note">{loc === 'en' ? 'No Warning events recorded.' : 'События Warning не зафиксированы.'}</div>
				{:else}
					<div class="table-scroll">
						<table class="res-table">
							<thead>
								<tr>
									<th style="width: 130px;">{loc === 'en' ? 'Reason' : 'Причина'}</th>
									<th style="width: 220px;">{loc === 'en' ? 'Resource' : 'Ресурс'}</th>
									<th style="width: 80px;">{loc === 'en' ? 'Age' : 'Возраст'}</th>
									<th>{loc === 'en' ? 'Message' : 'Сообщение'}</th>
								</tr>
							</thead>
							<tbody>
								{#each model.warnings.items as w (w.id)}
									<tr class="res-row">
										<td class="status-warn">{w.reason}</td>
										<td class="mono">
											{#if w.involvedHref}
												<a class="res-link" href={w.involvedHref}>{w.involvedLabel}</a>
											{:else}
												{w.involvedLabel}
											{/if}
										</td>
										<td class="tabular-num">{w.age}</td>
										<td style="white-space: normal;">{w.message}</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
			</section>

			<!-- Expiring TLS certificates -->
			<section class="overview-section">
				<div class="section-head">
					<h2 class="overview-section-title">{t(loc, 'certificates')} ({model.sources.certificates.scopeNote})</h2>
					<a class="res-link" href={`/c/${encodeURIComponent(clusterId)}/certificates${namespace !== '*' ? `?ns=${encodeURIComponent(namespace)}` : ''}`}>{loc === 'en' ? 'Calendar' : 'Календарь'}</a>
				</div>
				{#if model.sources.certificates.status !== 'ok'}
					<div class="overview-note">
						{model.sources.certificates.message || model.sources.certificates.scopeNote}
					</div>
				{:else if model.certificates.length === 0}
					<div class="overview-note">{loc === 'en' ? 'No cert-manager certificates found in checked scope.' : 'Сертификаты cert-manager в проверенной области отсутствуют.'}</div>
				{:else}
					<table class="res-table">
						<thead>
							<tr>
								<th>Certificate</th>
								<th>Namespace</th>
								<th>Ready</th>
								<th>{loc === 'en' ? 'Expires (NotAfter)' : 'Истекает (NotAfter)'}</th>
								<th>Ingresses</th>
							</tr>
						</thead>
						<tbody>
							{#each model.certificates as cert (`${cert.namespace}:${cert.name}`)}
								<tr class="res-row">
									<td><a class="res-link" href={cert.href}>{cert.name}</a></td>
									<td class="mono">{cert.namespace}</td>
									<td class={cert.readyStatus === 'True' ? 'status-running' : 'status-warn'}>{cert.readyStatus}</td>
									<td
										class="tabular-num"
										class:status-error={cert.state === 'expired'}
										class:status-warn={cert.state === 'soon'}
									>
										{cert.notAfter ? new Date(cert.notAfter).toLocaleDateString(loc === 'en' ? 'en-US' : 'ru-RU') : '—'}
									</td>
									<td class="mono">{cert.ingresses.length > 0 ? cert.ingresses.join(', ') : '—'}</td>
								</tr>
							{/each}
						</tbody>
					</table>
				{/if}
			</section>
		{/if}
	</div>
</div>

<style>
	.overview-page-scroll {
		display: flex;
		flex-direction: column;
		flex: 1;
		min-height: 0;
		overflow: hidden;
	}

	.overview-content {
		flex: 1;
		overflow-y: auto;
		padding: 16px;
		display: flex;
		flex-direction: column;
		gap: 20px;
	}

	.overview-state {
		padding: 32px;
		text-align: center;
		color: var(--text-muted);
		font-size: 13px;
	}

	.overview-section {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding-bottom: 16px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.section-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
	}

	.overview-section-title {
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
		margin: 0;
	}

	.overview-metrics-strip {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(190px, 1fr));
		gap: 12px 18px;
		padding: 4px 0;
	}

	.overview-stat {
		display: flex;
		flex-direction: column;
		gap: 3px;
		border-left: 2px solid var(--border);
		padding-left: 10px;
	}

	.overview-stat-label {
		font-size: 11.5px;
		color: var(--text-muted);
		font-weight: 500;
	}

	.overview-stat-val {
		font-size: 14px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.overview-stat-val.muted {
		font-size: 12px;
		font-weight: 400;
		color: var(--text-dim);
	}

	.overview-stat-sub {
		font-size: 12px;
		font-weight: 400;
		color: var(--text-muted);
	}

	.overview-stat-hint {
		font-size: 11.5px;
		color: var(--text-dim);
	}

	.overview-split-tables {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(300px, 1fr));
		gap: 16px 24px;
	}

	.overview-note {
		font-size: 12.5px;
		color: var(--text-muted);
		padding: 6px 0;
	}
</style>
