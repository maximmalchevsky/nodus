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
		type CapacitySummary,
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
	let certPartialWarning = $state<string | null>(null);
	let abortController: AbortController | null = null;
	let requestGen = 0;

	function classifyError(err: unknown, fallbackLabel: string): OverviewSourceStatus {
		if (err instanceof ApiClientError) {
			if (err.status === 403) {
				return {
					status: 'forbidden',
					message: tr(loc, `Нет прав (403): ${fallbackLabel}`, `Forbidden (403): ${fallbackLabel}`)
				};
			}
			if (
				err.status === 404 ||
				err.code === 'METRICS_API_MISSING' ||
				err.code === 'CERTIFICATE_API_UNAVAILABLE'
			) {
				return {
					status: 'unavailable',
					message: tr(loc, `${fallbackLabel} недоступен`, `${fallbackLabel} unavailable`)
				};
			}
			return {
				status: 'error',
				message: err.message || tr(loc, `Ошибка: ${fallbackLabel}`, `Error: ${fallbackLabel}`)
			};
		}
		return {
			status: 'error',
			message: tr(loc, `Ошибка: ${fallbackLabel}`, `Error: ${fallbackLabel}`)
		};
	}

	function nodeWord(count: number): string {
		return pluralizeLocale(loc, count, ['узел', 'узла', 'узлов'], ['node', 'nodes']);
	}

	function capacityHint(
		cap: CapacitySummary,
		nodesStatus: OverviewSourceStatus
	): { text: string; partial: boolean; title?: string } {
		if (nodesStatus.status !== 'ok') {
			return {
				text: tr(
					loc,
					`${cap.reportingNodes} ${nodeWord(cap.reportingNodes)} · без Nodes`,
					`${cap.reportingNodes} ${nodeWord(cap.reportingNodes)} · no Nodes`
				),
				partial: true,
				title: nodesStatus.message
			};
		}
		if (cap.allocatableFormatted !== '—') {
			return {
				text: `${cap.reportingNodes}/${cap.totalNodes} ${nodeWord(cap.totalNodes)}`,
				partial: false
			};
		}
		if (cap.totalNodes > 0 && cap.reportingNodes < cap.totalNodes) {
			return {
				text: `${cap.reportingNodes}/${cap.totalNodes} ${nodeWord(cap.totalNodes)}`,
				partial: true,
				title: tr(
					loc,
					'Неполное покрытие метрик; процент скрыт',
					'Partial metric coverage; percentage omitted'
				)
			};
		}
		if (cap.totalNodes > 0) {
			return {
				text: `${cap.reportingNodes}/${cap.totalNodes} ${nodeWord(cap.totalNodes)} · ${tr(loc, 'нет allocatable', 'no allocatable')}`,
				partial: true,
				title: tr(
					loc,
					'Не у всех узлов доступен allocatable; процент скрыт',
					'Allocatable missing on some nodes; percentage omitted'
				)
			};
		}
		return {
			text: `${cap.reportingNodes} ${nodeWord(cap.reportingNodes)}`,
			partial: cap.reportingNodes === 0
		};
	}

	function nodeMetricsShortStatus(status: OverviewSourceStatus): string {
		if (status.status === 'forbidden') return tr(loc, 'Нет прав (403)', 'Forbidden (403)');
		if (status.status === 'unavailable') return tr(loc, 'Нет метрик узлов', 'No node metrics');
		return tr(loc, 'Ошибка чтения', 'Load error');
	}

	let problemSourceErrors = $derived.by(() => {
		if (!model) return [];
		const list: { key: string; message: string }[] = [];
		if (model.sources.nodes.status !== 'ok') {
			list.push({
				key: 'nodes',
				message: model.sources.nodes.message || tr(loc, 'Nodes недоступны', 'Nodes unavailable')
			});
		}
		if (model.sources.workloads.status !== 'ok') {
			list.push({
				key: 'workloads',
				message:
					model.sources.workloads.message || tr(loc, 'Workloads недоступны', 'Workloads unavailable')
			});
		}
		if (model.sources.pods.status !== 'ok') {
			list.push({
				key: 'pods',
				message: model.sources.pods.message || tr(loc, 'Pods недоступны', 'Pods unavailable')
			});
		}
		return list;
	});

	let problemCount = $derived(
		model
			? model.nodeSummary.unreadyNodes.length +
					model.problemWorkloads.length +
					model.podSummary.problemPods.length
			: 0
	);

	let hasPartialTelemetry = $derived.by(() => {
		if (!model) return false;
		if (model.sources.nodeMetrics.status !== 'ok') return true;
		if (model.cpu.available && model.cpu.allocatableFormatted === '—') return true;
		if (model.memory.available && model.memory.allocatableFormatted === '—') return true;
		if (model.sources.nodes.status !== 'ok') return true;
		return model.topPodConsumers.some((c) => c.partial);
	});

	let degradedSourcesCount = $derived.by(() => {
		if (!model) return 0;
		const statuses = [
			model.sources.nodes.status,
			model.sources.pods.status,
			model.sources.workloads.status,
			model.sources.events.status,
			model.sources.nodeMetrics.status,
			model.sources.podMetrics.status,
			model.sources.certificates.status
		];
		const failed = statuses.filter((s) => s !== 'ok' && s !== 'namespace-required').length;
		return failed + (model.sources.certificates.status === 'ok' && certPartialWarning ? 1 : 0);
	});

	let podMetricsCoverage = $derived.by(() => {
		if (!model || model.sources.podMetrics.status !== 'ok') return null;
		const rawCount = model.sources.podMetrics.count ?? 0;
		if (model.sources.pods.status !== 'ok') {
			return {
				text: tr(loc, 'Без сверки с Pods', 'Unverified vs Pods'),
				warn: true
			};
		}
		if (model.topPodConsumers.some((c) => c.partial)) {
			return {
				text: tr(loc, 'Есть неполные замеры', 'Incomplete samples'),
				warn: true
			};
		}
		if (model.podSummary.running > 0 && rawCount < model.podSummary.running) {
			return {
				text: tr(
					loc,
					`${rawCount}/${model.podSummary.total} Pods · частичные данные`,
					`${rawCount}/${model.podSummary.total} Pods · partial`
				),
				warn: true
			};
		}
		if (model.podSummary.total > 0 && rawCount < model.podSummary.total) {
			return {
				text: `${rawCount}/${model.podSummary.total} Pods`,
				warn: false
			};
		}
		return null;
	});

	let podBreakdown = $derived.by(() => {
		if (!model || !model.podSummary.available) return [];
		const s = model.podSummary;
		const parts: { key: string; text: string; tone?: string }[] = [];
		if (s.running > 0) {
			parts.push({
				key: 'running',
				text: `${s.running} ${pluralizeLocale(loc, s.running, ['работает', 'работают', 'работают'], ['running', 'running'])}`
			});
		}
		if (s.error > 0) {
			parts.push({
				key: 'error',
				text: `${s.error} ${pluralizeLocale(loc, s.error, ['ошибка', 'ошибки', 'ошибок'], ['error', 'errors'])}`,
				tone: 'status-error'
			});
		}
		if (s.warn > 0) {
			parts.push({
				key: 'warn',
				text: `${s.warn} ${pluralizeLocale(loc, s.warn, ['не готов', 'не готовы', 'не готовы'], ['not ready', 'not ready'])}`,
				tone: 'status-warn'
			});
		}
		if (s.completed > 0) {
			parts.push({
				key: 'completed',
				text: `${s.completed} ${pluralizeLocale(loc, s.completed, ['завершён', 'завершены', 'завершено'], ['completed', 'completed'])}`
			});
		}
		if (s.unknown > 0) {
			parts.push({
				key: 'unknown',
				text: `${s.unknown} ${pluralizeLocale(loc, s.unknown, ['неизв.', 'неизв.', 'неизв.'], ['unknown', 'unknown'])}`
			});
		}
		return parts;
	});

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
		const workloadEntries = [
			{ label: 'Deployments', res: depsRes },
			{ label: 'StatefulSets', res: stsRes },
			{ label: 'DaemonSets', res: dsRes }
		];
		const workloadErrors = workloadEntries.filter((entry) => entry.res.status === 'rejected');
		let workloadsStatus: OverviewSourceStatus;
		if (workloadErrors.length === 0) {
			workloadsStatus = { status: 'ok' };
		} else if (workloadErrors.length === 3) {
			workloadsStatus = classifyError(
				(workloadErrors[0].res as PromiseRejectedResult).reason,
				'Workloads'
			);
		} else {
			const first = classifyError(
				(workloadErrors[0].res as PromiseRejectedResult).reason,
				workloadErrors[0].label
			);
			const names = workloadErrors.map((entry) => entry.label).join(', ');
			const codeSuffix = first.status === 'forbidden' ? ' (403)' : '';
			workloadsStatus = {
				status: first.status,
				message: `${tr(loc, 'Нет данных', 'Unavailable')}: ${names}${codeSuffix}`
			};
		}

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
		let nextCertPartialWarning: string | null = null;
		let certificatesStatus: OverviewSourceStatus & { scopeNote: string } = {
			status: 'namespace-required',
			scopeNote: tr(loc, 'выберите namespace для проверки', 'select a namespace to inspect')
		};

		if (namespace !== '*') {
			try {
				const cal = await getCertificateCalendar(clusterId, namespace, signal);
				if (gen !== requestGen || signal.aborted) return;
				certificates = cal.certificates;
				certificatesStatus = {
					status: 'ok',
					count: cal.certificates.length,
					scopeNote: namespace
				};
			} catch (err) {
				if (gen !== requestGen || signal.aborted) return;
				certificatesStatus = {
					...classifyError(err, tr(loc, 'TLS-сертификаты', 'TLS certificates')),
					scopeNote: namespace
				};
			}
		} else {
			// Scan up to 3 active non-system namespaces and report partial scope honestly
			const podNs = Array.from(
				new Set(
					pods
						.map((p) => p.metadata.namespace)
						.filter((n): n is string => Boolean(n && !n.startsWith('kube-')))
				)
			);
			const storeNs = $availableNamespacesStore.filter((n) => !n.startsWith('kube-'));
			const candidatePool = podNs.length > 0 ? podNs : storeNs;
			const knownNsCount = new Set([...podNs, ...storeNs]).size;
			const candidateNs = candidatePool.slice(0, 3);
			if (candidateNs.length > 0) {
				const scanned: string[] = [];
				const failedNotes: string[] = [];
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
							failedNotes.push(`${nsItem} (${tr(loc, 'недоступен', 'unavailable')})`);
							fatalCertStatus = {
								...st,
								scopeNote: tr(loc, `не установлен в ${nsItem}`, `not installed in ${nsItem}`)
							};
							break;
						}
						failedNotes.push(
							`${nsItem} (${st.status === 'forbidden' ? '403' : tr(loc, 'ошибка', 'error')})`
						);
						if (st.status === 'forbidden' && scanned.length === 0 && !fatalCertStatus) {
							fatalCertStatus = {
								...st,
								scopeNote: tr(loc, `нет прав в ${nsItem}`, `forbidden in ${nsItem}`)
							};
						}
					}
				}
				if (fatalCertStatus && scanned.length === 0) {
					certificatesStatus = fatalCertStatus;
				} else if (scanned.length > 0) {
					const scannedLabel = scanned.join(', ');
					const scopeNote =
						knownNsCount > scanned.length
							? tr(
									loc,
									`${scannedLabel} (${scanned.length} из ${knownNsCount} ns)`,
									`${scannedLabel} (${scanned.length} of ${knownNsCount} ns)`
								)
							: scannedLabel;
					certificatesStatus = {
						status: 'ok',
						count: certificates.length,
						scopeNote
					};
					if (failedNotes.length > 0) {
						nextCertPartialWarning = tr(
							loc,
							`Ошибки проверки: ${failedNotes.join(', ')}`,
							`Check failed: ${failedNotes.join(', ')}`
						);
					}
				} else if (failedNotes.length > 0) {
					certificatesStatus = {
						status: 'error',
						message: tr(
							loc,
							`Ошибка чтения сертификатов: ${failedNotes.join(', ')}`,
							`Failed to load certificates: ${failedNotes.join(', ')}`
						),
						scopeNote: failedNotes.join(', ')
					};
				}
			}
		}

		certPartialWarning = nextCertPartialWarning;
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

{#snippet capacityCard(
	label: string,
	cap: CapacitySummary,
	nodesStatus: OverviewSourceStatus,
	metricsStatus: OverviewSourceStatus,
	isPrimary: boolean
)}
	<div class="overview-stat">
		{#if metricsStatus.status !== 'ok'}
			<div class="overview-stat-head"><span class="overview-stat-label">{label}</span></div>
			<div class="overview-stat-val muted tabular-num">—</div>
			<div class="overview-stat-hint status-warn" title={isPrimary ? undefined : metricsStatus.message}>
				{isPrimary ? metricsStatus.message : nodeMetricsShortStatus(metricsStatus)}
			</div>
		{:else if cap.available}
			{@const hint = capacityHint(cap, nodesStatus)}
			<div class="overview-stat-head">
				<span class="overview-stat-label">{label}</span>
				{#if cap.allocatableFormatted !== '—'}
					<span class="overview-stat-meta tabular-num">{cap.percentFormatted}</span>
				{/if}
			</div>
			<div class="overview-stat-val tabular-num">
				{cap.usedFormatted}
				{#if cap.allocatableFormatted !== '—'}
					<span class="overview-stat-sub">/ {cap.allocatableFormatted}</span>
				{/if}
			</div>
			<div class="overview-stat-hint" class:status-warn={hint.partial} title={hint.title}>
				{hint.text}
			</div>
		{:else}
			<div class="overview-stat-head"><span class="overview-stat-label">{label}</span></div>
			<div class="overview-stat-val muted tabular-num">—</div>
			<div class="overview-stat-hint">
				{cap.totalNodes > 0 ? `0/${cap.totalNodes} ${nodeWord(cap.totalNodes)}` : t(loc, 'noNodeData')}
			</div>
		{/if}
	</div>
{/snippet}

<div class="overview-page-scroll">
	<header class="page-header overview-header">
		<div class="page-header-row">
			<div class="page-title-wrap">
				<h1 class="page-title">{t(loc, 'clusterOverview')}</h1>
				<span class="page-summary-sep" aria-hidden="true">·</span>
				<span class="page-summary-scope" class:mono={namespace !== '*'}>
					{namespace === '*' ? t(loc, 'entireCluster') : namespace}
				</span>
				{#if degradedSourcesCount > 0}
					<span class="page-summary-sep" aria-hidden="true">·</span>
					<span class="overview-header-warn">
						{degradedSourcesCount}
						{pluralizeLocale(
							loc,
							degradedSourcesCount,
							['источник ограничен', 'источника ограничены', 'источников ограничены'],
							['source degraded', 'sources degraded']
						)}
					</span>
				{:else if hasPartialTelemetry}
					<span class="page-summary-sep" aria-hidden="true">·</span>
					<span class="overview-header-warn">
						{tr(loc, 'частичные данные', 'partial telemetry')}
					</span>
				{/if}
			</div>
			<div class="page-actions-bar">
				<a
					class="hdr-btn hdr-btn-quiet"
					href={`/c/${encodeURIComponent(clusterId)}/capacity`}
				>
					{tr(loc, 'Ёмкость', 'Capacity')}
				</a>
				<a
					class="hdr-btn hdr-btn-quiet"
					href={`/c/${encodeURIComponent(clusterId)}/access${namespace !== '*' ? `?ns=${encodeURIComponent(namespace)}` : ''}`}
				>
					{tr(loc, 'Доступ', 'Access')}
				</a>
				<a
					class="hdr-btn hdr-btn-quiet"
					href={`/c/${encodeURIComponent(clusterId)}/topology${namespace !== '*' ? `?ns=${encodeURIComponent(namespace)}` : ''}`}
				>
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
	</header>

	<div class="overview-content" aria-busy={loading}>
		{#if loading && !model}
			<div class="overview-state">{t(loc, 'loadingOverview')}</div>
		{:else if model}
			<!-- Cluster summary metrics -->
			<section class="overview-metrics-section" aria-label={t(loc, 'resourceSummaryAria')}>
				<div class="overview-metrics-strip">
					{@render capacityCard(
						t(loc, 'clusterCpu'),
						model.cpu,
						model.sources.nodes,
						model.sources.nodeMetrics,
						true
					)}
					{@render capacityCard(
						t(loc, 'clusterMemory'),
						model.memory,
						model.sources.nodes,
						model.sources.nodeMetrics,
						false
					)}

					<div class="overview-stat">
						<div class="overview-stat-head">
							<span class="overview-stat-label">
								<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'nodes', namespace)}>
									{t(loc, 'nodesLabel')}
								</a>
							</span>
						</div>
						{#if model.nodeSummary.available}
							<div class="overview-stat-val tabular-num">
								{model.nodeSummary.ready} / {model.nodeSummary.total}
								<span class="overview-stat-sub">Ready</span>
							</div>
							<div class="overview-stat-hint" class:status-warn={model.nodeSummary.notReady > 0}>
								{model.nodeSummary.notReady > 0
									? `${model.nodeSummary.notReady} ${pluralizeLocale(loc, model.nodeSummary.notReady, ['не готов', 'не готовы', 'не готовы'], ['not ready', 'not ready'])}`
									: t(loc, 'allNodesReady')}
							</div>
						{:else}
							<div class="overview-stat-val muted tabular-num">—</div>
							<div class="overview-stat-hint status-warn">{model.sources.nodes.message}</div>
						{/if}
					</div>

					<div class="overview-stat">
						<div class="overview-stat-head">
							<span class="overview-stat-label">
								<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'pods', namespace)}>
									Pods
								</a>
							</span>
							{#if model.podSummary.available}
								<span class="overview-stat-meta tabular-num" class:status-warn={model.podSummary.totalRestarts > 0}
									title={tr(loc, 'Всего рестартов контейнеров', 'Total container restarts')}>
									{model.podSummary.totalRestarts}
									{pluralizeLocale(loc, model.podSummary.totalRestarts, ['рестарт', 'рестарта', 'рестартов'], ['restart', 'restarts'])}
								</span>
							{/if}
						</div>
						{#if model.podSummary.available}
							<div class="overview-stat-val tabular-num">{model.podSummary.total}</div>
							<div class="overview-stat-sub overview-stat-hint">
								{#each podBreakdown as part, index (part.key)}
									<span class="pod-part {part.tone ?? ''}">{part.text}</span>{index < podBreakdown.length - 1 ? ', ' : ''}
								{:else}
									{tr(loc, 'нет объектов', 'no items')}
								{/each}
							</div>
						{:else}
							<div class="overview-stat-val muted tabular-num">—</div>
							<div class="overview-stat-hint status-warn">{model.sources.pods.message}</div>
						{/if}
					</div>

					<div class="overview-stat overview-stat-warnings">
						<div class="overview-stat-head">
							<span class="overview-stat-label">
								<a class="res-link" href={formatOverviewSectionUrl(clusterId, 'events', namespace)}>
									{t(loc, 'warningsLabel')}
								</a>
							</span>
						</div>
						{#if model.warnings.available}
							<div class="overview-stat-val tabular-num" class:status-warn={model.warnings.total > 0}>
								{model.warnings.total}
							</div>
							<div class="overview-stat-hint" class:mono={namespace !== '*'}>
								{namespace === '*' ? t(loc, 'allNamespacesScope') : namespace}
							</div>
						{:else}
							<div class="overview-stat-val muted tabular-num">—</div>
							<div class="overview-stat-hint status-warn">{model.sources.events.message}</div>
						{/if}
					</div>
				</div>
			</section>

			<!-- Problematic workloads & pods -->
			<section class="overview-section" aria-labelledby="overview-problems-title">
				<div class="section-head">
					<div class="section-head-left">
						<h2 id="overview-problems-title" class="overview-section-title">
							{t(loc, 'problemWorkloadsTitle')}
						</h2>
						{#if problemCount > 0}
							<span class="section-meta tabular-num">{problemCount}</span>
						{/if}
					</div>
					<div class="section-head-links">
						<a
							class="res-link section-link"
							href={namespace !== '*' && namespace !== '_cluster'
								? `/c/${encodeURIComponent(clusterId)}/incidents?ns=${encodeURIComponent(namespace)}`
								: `/c/${encodeURIComponent(clusterId)}/incidents`}
						>
							{tr(loc, 'Проблемы', 'Issues')}
						</a>
						<a class="res-link section-link" href={formatOverviewSectionUrl(clusterId, 'pods', namespace)}>
							{t(loc, 'allPodsLink')}
						</a>
					</div>
				</div>
				{#if problemSourceErrors.length > 0}
					<div class="overview-degraded-note" role="status">
						<span class="degraded-label">{tr(loc, 'Неполные данные', 'Degraded')}:</span>
						{problemSourceErrors.map((e) => e.message).join(' · ')}
					</div>
				{/if}
				{#if problemCount === 0}
					<div class="overview-note">
						{problemSourceErrors.length > 0
							? tr(loc, 'В доступных источниках проблем нет.', 'No issues in available sources.')
							: t(loc, 'noProblemObjects')}
					</div>
				{:else}
					<div class="overview-table-wrap">
						<table class="res-table overview-table">
							<thead>
								<tr>
									<th scope="col" class="col-kind">{t(loc, 'colType')}</th>
									<th scope="col">{t(loc, 'colName')}</th>
									<th scope="col" class="col-ns">Namespace</th>
									<th scope="col">{t(loc, 'colState')}</th>
									<th scope="col" class="col-ready col-num">Ready</th>
									<th scope="col" class="col-restarts col-num">{tr(loc, 'Рестарты', 'Restarts')}</th>
								</tr>
							</thead>
							<tbody>
								{#each model.nodeSummary.unreadyNodes as n (n.name)}
									<tr>
										<td class="mono col-muted">Node</td>
										<td><a class="res-link mono" href={n.href}>{n.name}</a></td>
										<td class="mono col-dim">—</td>
										<td class="status-warn">{n.reason}</td>
										<td class="mono col-num status-warn">NotReady</td>
										<td class="mono col-num col-dim">—</td>
									</tr>
								{/each}
								{#each model.problemWorkloads as w (`${w.kind}:${w.namespace}:${w.name}`)}
									<tr>
										<td class="mono col-muted">{w.kind}</td>
										<td><a class="res-link mono" href={w.href}>{w.name}</a></td>
										<td class="mono col-muted">{w.namespace}</td>
										<td class="status-warn">{tr(loc, 'Не хватает реплик', 'Under-replicated')}</td>
										<td class="mono col-num">{w.readyLabel}</td>
										<td class="mono col-num col-dim">—</td>
									</tr>
								{/each}
								{#each model.podSummary.problemPods as p (`${p.namespace}:${p.name}`)}
									<tr>
										<td class="mono col-muted">Pod</td>
										<td><a class="res-link mono" href={p.href}>{p.name}</a></td>
										<td class="mono col-muted">{p.namespace}</td>
										<td class={p.statusClass}>{p.status}</td>
										<td class="mono col-num">{p.readyLabel}</td>
										<td class="mono col-num" class:status-warn={p.restarts > 0} class:col-muted={p.restarts === 0}>
											{p.restarts}
										</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
			</section>

			<!-- Top Restarts & Resource Consumers -->
			<div class="overview-split-wrap">
				<div class="overview-split-tables">
					<section class="overview-section" aria-labelledby="overview-restarts-title">
						<div class="section-head">
							<h2 id="overview-restarts-title" class="overview-section-title">
								{tr(loc, 'Рестарты Pods', 'Pod Restarts')}
							</h2>
						</div>
						{#if !model.podSummary.available}
							<div class="overview-degraded-note" role="status">
								<span class="degraded-label">{tr(loc, 'Нет данных', 'Unavailable')}:</span>
								{model.sources.pods.message}
							</div>
						{:else if model.podSummary.topRestarts.length === 0}
							<div class="overview-note">{t(loc, 'noRestartContainers')}</div>
						{:else}
							<div class="overview-table-wrap">
								<table class="res-table overview-table">
									<thead>
										<tr>
											<th scope="col">Pod</th>
											<th scope="col" class="col-ns">Namespace</th>
											<th scope="col" class="col-restarts col-num">{tr(loc, 'Рестарты', 'Restarts')}</th>
										</tr>
									</thead>
									<tbody>
										{#each model.podSummary.topRestarts as p (`${p.namespace}:${p.name}`)}
											<tr>
												<td><a class="res-link mono" href={p.href}>{p.name}</a></td>
												<td class="mono col-muted">{p.namespace}</td>
												<td class="mono col-num status-warn">{p.restarts}</td>
											</tr>
										{/each}
									</tbody>
								</table>
							</div>
						{/if}
					</section>

					<section class="overview-section" aria-labelledby="overview-usage-title">
						<div class="section-head">
							<h2 id="overview-usage-title" class="overview-section-title">
								{tr(loc, 'CPU / RAM (Pods)', 'CPU / RAM (Pods)')}
							</h2>
							{#if podMetricsCoverage}
								<span class="section-meta tabular-num" class:status-warn={podMetricsCoverage.warn}>
									{podMetricsCoverage.text}
								</span>
							{/if}
						</div>
						{#if model.sources.podMetrics.status !== 'ok'}
							<div class="overview-degraded-note" role="status">
								<span class="degraded-label">{tr(loc, 'Нет данных', 'Unavailable')}:</span>
								{model.sources.podMetrics.message}
							</div>
						{:else if model.topPodConsumers.length === 0}
							<div class="overview-note">
								{tr(loc, 'Нет активных метрик Pods в выбранной области.', 'No active Pod metrics in selected scope.')}
							</div>
						{:else}
							<div class="overview-table-wrap">
								<table class="res-table overview-table">
									<thead>
										<tr>
											<th scope="col">Pod</th>
											<th scope="col" class="col-metric col-num">CPU</th>
											<th scope="col" class="col-metric col-num">RAM</th>
										</tr>
									</thead>
									<tbody>
										{#each model.topPodConsumers as c (`${c.namespace}:${c.name}`)}
											<tr>
												<td><a class="res-link mono" href={c.href}>{c.name}</a></td>
												<td class="mono col-num" class:status-warn={c.partial}>{c.cpuText}</td>
												<td class="mono col-num" class:status-warn={c.partial}>{c.memoryText}</td>
											</tr>
										{/each}
									</tbody>
								</table>
							</div>
						{/if}
					</section>
				</div>
			</div>

			<!-- Warning Events -->
			<section class="overview-section" aria-labelledby="overview-warnings-title">
				<div class="section-head">
					<div class="section-head-left">
						<h2 id="overview-warnings-title" class="overview-section-title">
							{tr(loc, 'Предупреждения (Events)', 'Warning Events')}
						</h2>
						{#if model.warnings.available && model.warnings.total > 0}
							<span class="section-meta tabular-num">{model.warnings.total}</span>
						{/if}
					</div>
					<a class="res-link section-link" href={formatOverviewSectionUrl(clusterId, 'events', namespace)}>
						{tr(loc, 'Все Events', 'All Events')}
					</a>
				</div>
				{#if !model.warnings.available}
					<div class="overview-degraded-note" role="status">
						<span class="degraded-label">{tr(loc, 'Нет данных', 'Unavailable')}:</span>
						{model.sources.events.message}
					</div>
				{:else if model.warnings.items.length === 0}
					<div class="overview-note">
						{tr(loc, 'События Warning не зафиксированы.', 'No Warning events recorded.')}
					</div>
				{:else}
					<div class="overview-table-wrap">
						<table class="res-table overview-table">
							<thead>
								<tr>
									<th scope="col" class="col-reason">{tr(loc, 'Причина', 'Reason')}</th>
									<th scope="col" class="col-resource">{tr(loc, 'Ресурс', 'Resource')}</th>
									<th scope="col" class="col-age col-num">{tr(loc, 'Возраст', 'Age')}</th>
									<th scope="col">{tr(loc, 'Сообщение', 'Message')}</th>
								</tr>
							</thead>
							<tbody>
								{#each model.warnings.items as w (w.id)}
									<tr>
										<td class="mono status-warn">{w.reason}</td>
										<td class="mono col-muted">
											{#if w.involvedHref}
												<a class="res-link mono" href={w.involvedHref}>{w.involvedLabel}</a>
											{:else}
												{w.involvedLabel}
											{/if}
										</td>
										<td class="mono col-num col-muted">{w.age}</td>
										<td class="col-wrap">{w.message}</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
			</section>

			<!-- Expiring TLS certificates -->
			<section class="overview-section overview-section-last" aria-labelledby="overview-certs-title">
				<div class="section-head">
					<div class="section-head-left">
						<h2 id="overview-certs-title" class="overview-section-title">
							{t(loc, 'certificates')}
						</h2>
						{#if model.sources.certificates.scopeNote}
							<span class="section-meta mono">{model.sources.certificates.scopeNote}</span>
						{/if}
					</div>
					<a
						class="res-link section-link"
						href={`/c/${encodeURIComponent(clusterId)}/certificates${namespace !== '*' ? `?ns=${encodeURIComponent(namespace)}` : ''}`}
					>
						{tr(loc, 'Календарь', 'Calendar')}
					</a>
				</div>
				{#if certPartialWarning}
					<div class="overview-degraded-note" role="status">
						<span class="degraded-label">{tr(loc, 'Неполные данные', 'Degraded')}:</span>
						{certPartialWarning}
					</div>
				{/if}
				{#if model.sources.certificates.status === 'namespace-required'}
					<div class="overview-note">{model.sources.certificates.scopeNote}</div>
				{:else if model.sources.certificates.status !== 'ok'}
					<div class="overview-degraded-note" role="status">
						<span class="degraded-label">{tr(loc, 'Нет данных', 'Unavailable')}:</span>
						{model.sources.certificates.message || model.sources.certificates.scopeNote}
					</div>
				{:else if model.certificates.length === 0}
					<div class="overview-note">
						{tr(loc, 'Сертификаты cert-manager в проверенной области отсутствуют.', 'No cert-manager certificates found in checked scope.')}
					</div>
				{:else}
					<div class="overview-table-wrap">
						<table class="res-table overview-table">
							<thead>
								<tr>
									<th scope="col">Certificate</th>
									<th scope="col" class="col-ns">Namespace</th>
									<th scope="col" class="col-ready">Ready</th>
									<th scope="col" class="col-expiry" title="NotAfter">{tr(loc, 'Истекает', 'Expires')}</th>
									<th scope="col">Ingresses</th>
								</tr>
							</thead>
							<tbody>
								{#each model.certificates as cert (`${cert.namespace}:${cert.name}`)}
									<tr>
										<td><a class="res-link mono" href={cert.href}>{cert.name}</a></td>
										<td class="mono col-muted">{cert.namespace}</td>
										<td class="mono" class:status-running={cert.readyStatus === 'True'} class:status-warn={cert.readyStatus !== 'True'}>
											{cert.readyStatus}
										</td>
										<td
											class="mono tabular-num"
											class:status-error={cert.state === 'expired'}
											class:status-warn={cert.state === 'soon'}
										>
											{cert.notAfter && Number.isFinite(Date.parse(cert.notAfter))
												? new Date(cert.notAfter).toLocaleDateString(loc === 'en' ? 'en-US' : 'ru-RU')
												: '—'}
										</td>
										<td class="mono col-muted">
											{cert.ingresses.length > 0 ? cert.ingresses.join(', ') : '—'}
										</td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				{/if}
			</section>
		{/if}
	</div>
</div>

<style>
	.overview-page-scroll { display: flex; flex-direction: column; flex: 1; min-height: 0; overflow: hidden; }
	.overview-header .page-title-wrap { flex-wrap: wrap; gap: 4px 8px; }
	.overview-header-warn { font-size: 12px; color: var(--status-warn); }
	.overview-content { flex: 1; min-width: 0; overflow-y: auto; padding: 16px; display: flex; flex-direction: column; gap: 18px; }
	.overview-state { padding: 32px; text-align: center; color: var(--text-muted); font-size: 13px; }
	.mono { font-family: var(--font-mono); font-size: 12px; }

	.overview-metrics-section { container-type: inline-size; container-name: overview-metrics; min-width: 0; }
	.overview-metrics-strip {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border-subtle);
	}
	.overview-stat { display: flex; flex-direction: column; gap: 3px; min-width: 0; padding: 10px 0; }
	.overview-stat-head { display: flex; align-items: baseline; justify-content: space-between; gap: 4px 8px; flex-wrap: wrap; min-width: 0; }
	.overview-stat-label { font-size: 11.5px; color: var(--text-muted); font-weight: 500; }
	.overview-stat-meta { font-size: 11px; color: var(--text-muted); }
	.overview-stat-meta.status-warn { color: var(--status-warn); font-weight: 500; }
	.overview-stat-val { font-size: 14.5px; font-weight: 600; color: var(--text-bright); line-height: 1.3; overflow-wrap: anywhere; }
	.overview-stat-val.muted { color: var(--text-dim); font-weight: 500; }
	.overview-stat-val.status-warn, .overview-stat-hint.status-warn, .section-meta.status-warn { color: var(--status-warn); }
	.overview-stat-sub { font-size: 11.5px; font-weight: 400; color: var(--text-muted); }
	.overview-stat-hint { font-size: 11.5px; color: var(--text-dim); line-height: 1.35; overflow-wrap: anywhere; }

	.pod-part { white-space: nowrap; }
	.pod-part.status-error { color: var(--status-error); }
	.pod-part.status-warn { color: var(--status-warn); }

	@container overview-metrics (max-width: 519px) {
		.overview-stat:nth-child(1) { padding-right: 12px; }
		.overview-stat:nth-child(2) { padding-left: 12px; border-left: 1px solid var(--border-subtle); }
		.overview-stat:nth-child(3) { padding-right: 12px; border-top: 1px solid var(--border-subtle); }
		.overview-stat:nth-child(4) { padding-left: 12px; border-top: 1px solid var(--border-subtle); border-left: 1px solid var(--border-subtle); }
		.overview-stat-warnings {
			grid-column: 1 / -1;
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			align-items: center;
			column-gap: 12px;
			border-top: 1px solid var(--border-subtle);
		}
		.overview-stat-warnings .overview-stat-head, .overview-stat-warnings .overview-stat-hint { grid-column: 1; }
		.overview-stat-warnings .overview-stat-val { grid-column: 2; grid-row: 1 / span 2; }
	}

	@container overview-metrics (min-width: 520px) and (max-width: 859px) {
		.overview-metrics-strip { grid-template-columns: repeat(6, minmax(0, 1fr)); }
		.overview-stat:nth-child(1), .overview-stat:nth-child(2) { grid-column: span 3; }
		.overview-stat:nth-child(1) { padding-right: 14px; }
		.overview-stat:nth-child(2) { padding-left: 14px; border-left: 1px solid var(--border-subtle); }
		.overview-stat:nth-child(3), .overview-stat:nth-child(4), .overview-stat:nth-child(5) {
			grid-column: span 2;
			border-top: 1px solid var(--border-subtle);
		}
		.overview-stat:nth-child(3) { padding-right: 14px; }
		.overview-stat:nth-child(4) { padding: 10px 14px; border-left: 1px solid var(--border-subtle); }
		.overview-stat:nth-child(5) { padding-left: 14px; border-left: 1px solid var(--border-subtle); }
	}

	@container overview-metrics (min-width: 860px) {
		.overview-metrics-strip { grid-template-columns: repeat(5, minmax(0, 1fr)); }
		.overview-stat { padding: 10px 14px; border-left: 1px solid var(--border-subtle); }
		.overview-stat:first-child { padding-left: 0; border-left: 0; }
		.overview-stat:last-child { padding-right: 0; }
	}

	.overview-section { display: flex; flex-direction: column; gap: 8px; min-width: 0; padding-bottom: 16px; border-bottom: 1px solid var(--border-subtle); }
	.overview-section-last { border-bottom: 0; padding-bottom: 4px; }
	.overview-split-wrap { container-type: inline-size; container-name: overview-split; min-width: 0; }
	.overview-split-tables { display: grid; grid-template-columns: minmax(0, 1fr); gap: 18px 24px; }

	@container overview-split (min-width: 760px) {
		.overview-split-wrap { padding-bottom: 16px; border-bottom: 1px solid var(--border-subtle); }
		.overview-split-tables { grid-template-columns: repeat(2, minmax(0, 1fr)); }
		.overview-split-tables .overview-section { padding-bottom: 0; border-bottom: 0; }
	}

	.section-head { display: flex; align-items: baseline; justify-content: space-between; gap: 8px 12px; flex-wrap: wrap; }
	.section-head-left { display: flex; align-items: baseline; gap: 8px; flex-wrap: wrap; min-width: 0; }
	.section-head-links { display: inline-flex; align-items: baseline; gap: 12px; flex-wrap: wrap; }
	.overview-section-title { font-size: 13px; font-weight: 600; color: var(--text-bright); margin: 0; }
	.section-meta { font-size: 11.5px; color: var(--text-dim); overflow-wrap: anywhere; }
	.section-link { font-size: 12px; flex-shrink: 0; }

	.overview-degraded-note { border-left: 2px solid var(--status-warn); padding: 3px 10px; font-size: 12px; color: var(--text-muted); line-height: 1.4; overflow-wrap: anywhere; }
	.degraded-label { color: var(--status-warn); font-weight: 500; margin-right: 4px; }
	.overview-note { font-size: 12px; color: var(--text-muted); padding: 4px 0; }

	.overview-table-wrap { width: 100%; min-width: 0; overflow-x: auto; }
	.overview-table th {
		position: static;
		background: var(--bg-subtle);
		color: var(--text-muted);
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border);
		padding: var(--table-padding-y) 10px;
		cursor: default;
	}
	.overview-table th:hover { color: var(--text-muted); }
	.overview-table td { padding: 0 10px; }
	.overview-table tbody tr:hover td { background: var(--bg-hover); color: var(--text-bright); }
	.overview-table tbody tr:hover td.col-muted { color: var(--text); }
	.overview-table tbody tr:hover td.col-dim { color: var(--text-muted); }
	.overview-table tbody tr:hover td.status-running { color: var(--status-running); }
	.overview-table tbody tr:hover td.status-error { color: var(--status-error); }
	.overview-table tbody tr:hover td.status-warn { color: var(--status-warn); }
	.overview-table .res-link { font-weight: 500; }
	.overview-table .res-link:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 2px; border-radius: var(--radius-xs); }

	.col-muted { color: var(--text-muted); }
	.col-dim { color: var(--text-dim); }
	.col-num { text-align: right; font-variant-numeric: tabular-nums; }
	.col-kind { width: 112px; }
	.col-ns, .col-reason { width: 140px; }
	.col-ready, .col-restarts { width: 88px; }
	.col-metric { width: 92px; }
	.col-resource { width: 240px; }
	.col-age { width: 72px; }
	.col-expiry { width: 116px; }
	.overview-table td.col-wrap { white-space: normal; overflow-wrap: anywhere; min-width: 220px; padding-top: 6px; padding-bottom: 6px; line-height: 1.4; }

	@media (max-width: 768px) {
		.overview-header .page-actions-bar { width: auto; justify-content: flex-end; }
	}
</style>
