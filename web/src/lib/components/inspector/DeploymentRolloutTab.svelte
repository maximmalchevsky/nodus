<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { AlertTriangle, RefreshCw, RotateCcw } from '@lucide/svelte';
	import type { RawResource } from '../../api/types';
	import type { WorkloadReplicaSetRef } from '../../api/workloadActions';
	import {
		fetchBoundedNamespaceResources,
		formatRelationError,
		type BoundedResourceResult,
		type RelationError
	} from '../../resources/deploymentRelations';
	import {
		buildDeploymentRolloutView,
		computeRollbackTargets,
		isDeploymentPaused,
		type DeploymentRolloutView
	} from '../../resources/deploymentRollout';
	import { formatAge } from '../../resources/schemaRegistry';
	import { localeStore, tr, type AppLocale } from '../../i18n';
	import WorkloadActionDialog from '../resources/WorkloadActionDialog.svelte';

	interface Props {
		clusterId: string;
		deployment: RawResource;
		actionsEnabled?: boolean;
		onOpenDeploymentLogs?: () => void;
		onRefreshDeployment?: () => void;
	}

	let {
		clusterId,
		deployment,
		actionsEnabled = false,
		onOpenDeploymentLogs,
		onRefreshDeployment
	}: Props = $props();
	let loc = $derived($localeStore);

	let loading = $state(true);
	let fetchedAt = $state<string>('');
	let unexpectedError = $state(false);

	let rsData = $state<BoundedResourceResult | null>(null);
	let replicaSetsError = $state<RelationError | undefined>(undefined);
	let podsData = $state<BoundedResourceResult | null>(null);
	let podsError = $state<RelationError | undefined>(undefined);
	let eventsData = $state<BoundedResourceResult | null>(null);
	let eventsError = $state<RelationError | undefined>(undefined);

	let lastIdentity = '';
	let requestGeneration = 0;
	let abortController: AbortController | null = null;

	function formatSnapshotTime(iso?: string, locale: AppLocale = 'ru'): string {
		if (!iso) return '—';
		try {
			return new Date(iso).toLocaleTimeString(locale === 'en' ? 'en-US' : 'ru-RU', {
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit'
			});
		} catch {
			return iso;
		}
	}

	function formatCount(val: number | null, locale: AppLocale = 'ru'): string {
		return val === null ? tr(locale, 'Неизвестно', 'Unknown') : String(val);
	}

	async function refreshRollout(preserveExisting = false) {
		const generation = ++requestGeneration;
		if (abortController) {
			abortController.abort();
		}
		const controller = new AbortController();
		abortController = controller;
		loading = true;
		unexpectedError = false;
		if (!preserveExisting) {
			rsData = null;
			replicaSetsError = undefined;
			podsData = null;
			podsError = undefined;
			eventsData = null;
			eventsError = undefined;
		}

		const targetCluster = clusterId;
		const namespace = deployment.metadata?.namespace || '';
		const deploymentUid = deployment.metadata?.uid || '';

		if (!targetCluster || !namespace || !deploymentUid) {
			replicaSetsError = {
				forbidden: false,
				message: tr(
					loc,
					'Недостаточно идентификаторов Deployment (namespace/UID) для построения rollout.',
					'Insufficient Deployment identifiers (namespace/UID) to build rollout view.'
				)
			};
			fetchedAt = new Date().toISOString();
			loading = false;
			return;
		}

		try {
			const [rsSettled, podsSettled, eventsSettled] = await Promise.allSettled([
				fetchBoundedNamespaceResources(targetCluster, 'replicasets', namespace, controller.signal, loc),
				fetchBoundedNamespaceResources(targetCluster, 'pods', namespace, controller.signal, loc),
				fetchBoundedNamespaceResources(targetCluster, 'events', namespace, controller.signal, loc)
			]);

			if (generation !== requestGeneration || controller.signal.aborted) return;

			fetchedAt = new Date().toISOString();

			if (rsSettled.status === 'fulfilled') {
				rsData = rsSettled.value;
				replicaSetsError = undefined;
			} else {
				if ((rsSettled.reason as any)?.name === 'AbortError') return;
				rsData = null;
				replicaSetsError = formatRelationError(rsSettled.reason, 'ReplicaSets', loc);
			}

			if (podsSettled.status === 'fulfilled') {
				podsData = podsSettled.value;
				podsError = undefined;
			} else {
				if ((podsSettled.reason as any)?.name === 'AbortError') return;
				podsData = null;
				podsError = formatRelationError(podsSettled.reason, 'Pods', loc);
			}

			if (eventsSettled.status === 'fulfilled') {
				eventsData = eventsSettled.value;
				eventsError = undefined;
			} else {
				if ((eventsSettled.reason as any)?.name === 'AbortError') return;
				eventsData = null;
				eventsError = formatRelationError(eventsSettled.reason, 'Events', loc);
			}
		} catch (err: any) {
			if (generation !== requestGeneration || controller.signal.aborted || err?.name === 'AbortError') {
				return;
			}
			unexpectedError = true;
		} finally {
			if (generation === requestGeneration) {
				loading = false;
			}
		}
	}

	// Reload collections only when cluster/namespace/name/UID changes (ignore watch resourceVersion bumps).
	$effect(() => {
		const identity = `${clusterId}:${deployment.metadata?.namespace || ''}:${deployment.metadata?.name || ''}:${deployment.metadata?.uid || ''}`;
		if (identity !== lastIdentity) {
			lastIdentity = identity;
			untrack(() => {
				void refreshRollout(false);
			});
		}
	});

	let view = $derived<DeploymentRolloutView>(
		buildDeploymentRolloutView(
			clusterId,
			deployment,
			rsData ? rsData.items : [],
			podsData ? podsData.items : null,
			eventsData ? eventsData.items : null,
			{ replicaSetsTruncated: rsData?.truncated, locale: loc }
		)
	);

	let deploymentLogsHref = $derived(
		deployment.metadata?.namespace && deployment.metadata?.name
			? `/c/${encodeURIComponent(clusterId)}/resources/deployments/${encodeURIComponent(deployment.metadata.namespace)}/${encodeURIComponent(deployment.metadata.name)}?tab=logs`
			: null
	);

	let deploymentPaused = $derived(isDeploymentPaused(deployment));
	let rollbackTargets = $derived(
		actionsEnabled
			? computeRollbackTargets(view, deployment, { replicaSetsTruncated: rsData?.truncated })
			: new Map<string, WorkloadReplicaSetRef>()
	);

	let activeRollback = $state<{
		clusterId: string;
		namespace: string;
		name: string;
		uid: string;
		rsUid: string;
		snapshot: WorkloadReplicaSetRef;
		accepted: boolean;
	} | null>(null);

	let currentIdentity = $derived(
		`${clusterId}:${deployment.metadata?.namespace || ''}:${deployment.metadata?.name || ''}:${deployment.metadata?.uid || ''}`
	);

	$effect(() => {
		const id = currentIdentity;
		const enabled = actionsEnabled;
		untrack(() => {
			if (!activeRollback) return;
			const activeId = `${activeRollback.clusterId}:${activeRollback.namespace}:${activeRollback.name}:${activeRollback.uid}`;
			if (id !== activeId || (!enabled && !activeRollback.accepted)) {
				activeRollback = null;
			}
		});
	});

	let resolvedRollback = $derived.by(() => {
		if (!activeRollback) return null;
		const eligibleRef = rollbackTargets.get(activeRollback.rsUid);
		if (eligibleRef) {
			return { replicaSet: eligibleRef, targetEligible: actionsEnabled };
		}
		const liveRs = view.replicaSets.find(
			(r) => r.hasUid && r.rawUid === activeRollback!.rsUid && r.hasName
		);
		if (liveRs) {
			return {
				replicaSet: {
					name: liveRs.name,
					uid: liveRs.rawUid,
					resourceVersion: liveRs.resourceVersion,
					revision: liveRs.revision
				},
				targetEligible: false
			};
		}
		return { replicaSet: activeRollback.snapshot, targetEligible: false };
	});

	function openRollback(ref: WorkloadReplicaSetRef) {
		if (!actionsEnabled || !rollbackTargets.has(ref.uid)) return;
		const ns = deployment.metadata?.namespace || '';
		const name = deployment.metadata?.name || '';
		const uid = deployment.metadata?.uid || '';
		if (!clusterId || !ns || !name || !uid) return;
		activeRollback = {
			clusterId,
			namespace: ns,
			name,
			uid,
			rsUid: ref.uid,
			snapshot: ref,
			accepted: false
		};
	}

	function handleRollbackAccepted() {
		if (activeRollback) {
			activeRollback = { ...activeRollback, accepted: true };
		}
		void refreshRollout(true);
		onRefreshDeployment?.();
	}

	onDestroy(() => {
		requestGeneration++;
		if (abortController) {
			abortController.abort();
			abortController = null;
		}
	});
</script>

<div class="overview-scroll rollout-scroll">
	<div class="rollout-header-bar">
		<div class="rollout-header-meta">
			<span class="rollout-title">
				{actionsEnabled
					? tr(loc, 'Rollout Deployment', 'Deployment Rollout')
					: tr(loc, 'Rollout Deployment (только чтение)', 'Deployment Rollout (read-only)')}
			</span>
			{#if fetchedAt}
				<span class="rollout-sep" aria-hidden="true">·</span>
				<span class="tabular-num rollout-snapshot">{tr(loc, 'снимок', 'snapshot')} {formatSnapshotTime(fetchedAt, loc)}</span>
			{/if}
		</div>
		<div class="rollout-header-actions">
			{#if onOpenDeploymentLogs}
				<button type="button" class="hdr-btn" onclick={onOpenDeploymentLogs}>
					{tr(loc, 'Логи Deployment', 'Deployment Logs')}
				</button>
			{:else if deploymentLogsHref}
				<a class="hdr-btn" href={deploymentLogsHref}>{tr(loc, 'Логи Deployment', 'Deployment Logs')}</a>
			{/if}
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={loading}
				onclick={() => refreshRollout(true)}
				title={tr(loc, 'Обновить ReplicaSets, Pods и Events', 'Refresh ReplicaSets, Pods and Events')}
			>
				<RefreshCw size={12} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{tr(loc, 'Обновить', 'Refresh')}</span>
			</button>
		</div>
	</div>

	{#if unexpectedError}
		<div class="alert alert-danger rollout-alert" role="alert">
			<span>{tr(loc, 'Не удалось загрузить данные rollout Deployment.', 'Failed to load Deployment rollout data.')}</span>
			<button type="button" class="hdr-btn" onclick={() => refreshRollout(false)}>{tr(loc, 'Повторить', 'Retry')}</button>
		</div>
	{/if}

	{#if view.generationStatus === 'stale' || view.generationStatus === 'unconfirmed'}
		<div class="alert alert-warning rollout-alert" role="status">
			<div class="rollout-alert-copy">
				<strong>{tr(loc, 'Состояние Deployment не синхронизировано по generation', 'Deployment status is not synchronized with generation')}</strong>
				<span>{view.generationNote}</span>
			</div>
		</div>
	{/if}

	<!-- Deployment Rollout Summary -->
	<section class="detail-section" aria-label={tr(loc, 'Сводка rollout Deployment', 'Deployment rollout summary')}>
		<div class="section-title">
			<span>{tr(loc, 'Состояние Deployment', 'Deployment Status')}</span>
			<span class="rollout-title-meta">
				rev {view.deploymentRevision || tr(loc, 'не указана', 'not specified')}{#if actionsEnabled && deploymentPaused}{' '}· <span class="status-warn">{tr(loc, 'приостановлен — откат недоступен', 'paused — rollback unavailable')}</span>{/if}
			</span>
		</div>
		<table class="kv-table">
			<tbody>
				<tr>
					<td class="kv-key">Generation / Observed</td>
					<td class="kv-val">
						<span class="tabular-num">
							{view.generation ?? tr(loc, 'Неизвестно', 'Unknown')} / {view.observedGeneration ?? tr(loc, 'Неизвестно', 'Unknown')}
						</span>
						{#if view.generationStatus === 'stale'}
							<span class="status-warn" style="margin-left: 8px;">{tr(loc, '(устарело)', '(stale)')}</span>
						{:else if view.generationStatus === 'unknown' || view.generationStatus === 'unconfirmed'}
							<span class="status-muted" style="margin-left: 8px;">{tr(loc, '(не подтверждено)', '(unconfirmed)')}</span>
						{/if}
					</td>
				</tr>
				<tr>
					<td class="kv-key">{tr(loc, 'Реплики (Desired / Updated)', 'Replicas (Desired / Updated)')}</td>
					<td class="kv-val tabular-num">
						{formatCount(view.desiredReplicas, loc)} / {formatCount(view.updatedReplicas, loc)}
					</td>
				</tr>
				<tr>
					<td class="kv-key">{tr(loc, 'Готовность (Ready / Available)', 'Readiness (Ready / Available)')}</td>
					<td class="kv-val tabular-num">
						{formatCount(view.readyReplicas, loc)} / {formatCount(view.availableReplicas, loc)}
						{#if view.unavailableReplicas !== null && view.unavailableReplicas > 0}
							<span class="status-warn" style="margin-left: 8px;">
								{tr(loc, 'недоступно', 'unavailable')}: {view.unavailableReplicas}
							</span>
						{/if}
					</td>
				</tr>
				<tr>
					<td class="kv-key">{tr(loc, 'Образы шаблона Deployment', 'Deployment template images')}</td>
					<td class="kv-val">
						{#if !view.deploymentTemplateAvailable}
							<span class="status-muted">{tr(loc, 'Шаблон spec.template не указан (неизвестно)', 'spec.template is not specified (unknown)')}</span>
						{:else if view.deploymentImages.length === 0}
							<span class="status-muted">{tr(loc, 'Контейнеры в шаблоне не указаны', 'No containers specified in template')}</span>
						{:else}
							<div class="rollout-images-list">
								{#each view.deploymentImages as img}
									<span class="k8s-tag">
										{img.init ? 'init/' : ''}{img.name}: {img.image}
									</span>
								{/each}
							</div>
						{/if}
					</td>
				</tr>
				<tr>
					<td class="kv-key">{tr(loc, 'Текущая ReplicaSet', 'Current ReplicaSet')}</td>
					<td class="kv-val">
						{#if view.currentReplicaSetStatus === 'identified'}
							{@const cur = view.replicaSets.find((r) => r.uid === view.currentReplicaSetUid)}
							<span class="status-running" style="font-weight: 500;">
								{cur?.name || view.currentReplicaSetUid}
							</span>
						{:else}
							<span class="status-warn" style="font-weight: 500;">{tr(loc, 'Неизвестно', 'Unknown')}</span>
						{/if}
						<div class="rollout-reason-note">{view.currentReplicaSetReason}</div>
					</td>
				</tr>
			</tbody>
		</table>
	</section>

	<!-- Truncation & Partial RBAC notices -->
	{#if rsData?.truncated || podsData?.truncated || eventsData?.truncated}
		<div class="alert alert-warning rollout-alert" role="status">
			<div class="rollout-alert-copy">
				{#if rsData?.truncationReason}
					<span>ReplicaSets: {rsData.truncationReason}</span>
				{/if}
				{#if podsData?.truncationReason}
					<span>Pods: {podsData.truncationReason}</span>
				{/if}
				{#if eventsData?.truncationReason}
					<span>Events: {eventsData.truncationReason}</span>
				{/if}
			</div>
		</div>
	{/if}

	<!-- ReplicaSets Section -->
	<section class="detail-section" aria-label={tr(loc, 'Связанные ReplicaSets', 'Related ReplicaSets')}>
		<div class="section-title">
			<span>
				ReplicaSets ({view.replicaSets.length}{#if rsData?.truncated}+{/if})
			</span>
			<span class="rollout-title-meta">
				{tr(loc, 'активных', 'active')}: {view.activeReplicaSetsCount}{#if view.oldActiveReplicaSetsCount > 0}{' '}· {tr(loc, 'старых активных', 'old active')}: {view.oldActiveReplicaSetsCount}{/if}
			</span>
		</div>

		<div class="rollout-section-body">
			{#if loading && !rsData && !replicaSetsError}
				<div class="rollout-state" role="status">{tr(loc, 'Загрузка ReplicaSets, Pods и Events...', 'Loading ReplicaSets, Pods and Events...')}</div>
			{:else if replicaSetsError}
				<div class="alert alert-danger rollout-alert" role="alert">
					<span>{replicaSetsError.message}</span>
					<button type="button" class="hdr-btn" onclick={() => refreshRollout(true)}>{tr(loc, 'Повторить', 'Retry')}</button>
				</div>
			{:else}
				{#if podsError}
					<div class="alert alert-warning rollout-alert" role="status">
						<div class="rollout-alert-copy">
							<span>{podsError.message}</span>
							<span class="rollout-alert-sub">{tr(loc, 'ReplicaSets и их шаблоны показаны без списка Pods.', 'ReplicaSets and their templates are shown without Pods list.')}</span>
						</div>
						<button type="button" class="hdr-btn" onclick={() => refreshRollout(true)}>{tr(loc, 'Повторить', 'Retry')}</button>
					</div>
				{/if}

				{#if view.replicaSets.length === 0}
					<div class="rollout-state">
						{rsData?.truncated
							? tr(loc, 'В загруженной части списка связанные ReplicaSets не найдены.', 'No related ReplicaSets found in the loaded subset.')
							: tr(loc, 'Связанные ReplicaSets не найдены.', 'No related ReplicaSets found.')}
					</div>
				{:else}
					<div class="rollout-rs-list">
						{#each view.replicaSets as group (group.uid)}
							<article
								class="rollout-rs-card"
								class:rollout-rs-current={group.role === 'current'}
								class:rollout-rs-old-active={group.role === 'old-active' || group.role === 'active-unknown'}
								class:rollout-rs-inactive={group.role === 'inactive'}
							>
								<div class="rollout-rs-head">
									<div class="rollout-rs-title">
										<span
											class="rollout-role-badge"
											class:role-current={group.role === 'current'}
											class:role-old-active={group.role === 'old-active' || group.role === 'active-unknown'}
											class:role-inactive={group.role === 'inactive'}
										>
											{group.roleLabel}
										</span>
										{#if group.rsPath}
											<a class="detail-sub-link rollout-rs-name" href={group.rsPath}>{group.name}</a>
										{:else}
											<span class="rollout-rs-name">{group.name}</span>
										{/if}
										<span class="k8s-tag k8s-tag-muted">
											{group.revision ? `rev ${group.revision}` : tr(loc, 'ревизия неизвестна', 'revision unknown')}
										</span>
									</div>
									<div class="rollout-rs-counts tabular-num">
										<span class={group.readyClass}>
											{formatCount(group.ready, loc)} / {formatCount(group.desired, loc)} ready
										</span>
										{#if group.available !== null}
											<span class="rollout-sep" aria-hidden="true">·</span>
											<span>available: {group.available}</span>
										{/if}
										{#if actionsEnabled}
											{@const rollbackRef = rollbackTargets.get(group.uid)}
											{#if rollbackRef}
												<button
													type="button"
													class="hdr-btn rollout-rollback-btn"
													aria-label={tr(
														loc,
														`Откатить к ${rollbackRef.name} (rev ${rollbackRef.revision})`,
														`Roll back to ${rollbackRef.name} (rev ${rollbackRef.revision})`
													)}
													onclick={() => openRollback(rollbackRef)}
												>
													<RotateCcw size={12} aria-hidden="true" />
													<span>{tr(loc, 'Откатить', 'Rollback')}</span>
												</button>
											{/if}
										{/if}
									</div>
								</div>

								<div class="rollout-rs-meta">
									<span class="rollout-meta-label">UID:</span>
									<span class="rollout-mono">{group.uid}</span>
									<span class="rollout-sep" aria-hidden="true">·</span>
									<span class="rollout-meta-label">{tr(loc, 'Шаблон', 'Template')}:</span>
									<span>
										{#if group.templateMatch === 'match'}
											{tr(loc, 'совпадает с Deployment', 'matches Deployment')}
										{:else if group.templateMatch === 'mismatch'}
											{tr(loc, 'отличается от Deployment', 'differs from Deployment')}
										{:else}
											{tr(loc, 'неизвестно', 'unknown')}
										{/if}
									</span>
								</div>

								<div class="rollout-rs-images">
									<span class="rollout-meta-label">{tr(loc, 'Образы', 'Images')}:</span>
									{#if !group.templateAvailable}
										<span class="status-muted">{tr(loc, 'Шаблон spec.template отсутствует (неизвестно)', 'spec.template missing (unknown)')}</span>
									{:else if group.images.length === 0}
										<span class="status-muted">{tr(loc, 'Контейнеры не указаны', 'No containers specified')}</span>
									{:else}
										<div class="rollout-images-list">
											{#each group.images as img}
												<span class="k8s-tag" class:rollout-image-diff={img.differsFromDeployment}>
													{img.init ? 'init/' : ''}{img.name}: {img.image}{#if img.differsFromDeployment}{' '}{tr(loc, '(отличается)', '(differs)')}{/if}
												</span>
											{/each}
										</div>
									{/if}
								</div>

								{#if podsData !== null}
									{#if group.pods.length === 0}
										<div class="rollout-empty-pods">
											{podsData.truncated
												? tr(loc, 'В загруженной части Pod не найдены.', 'No Pods found in the loaded subset.')
												: tr(loc, 'Нет Pod с controller ownerReference на эту ReplicaSet.', 'No Pods with controller ownerReference to this ReplicaSet.')}
										</div>
									{:else}
										<ul class="rollout-pod-list" aria-label={tr(loc, `Pods в ReplicaSet ${group.name}`, `Pods in ReplicaSet ${group.name}`)}>
											{#each group.pods as item (item.uid)}
												<li
													class="rollout-pod-row"
													class:relations-pod-problem={false}
													class:rollout-pod-problem={item.severityRank <= 1}
												>
													<div class="rollout-pod-main">
														<div class="rollout-pod-head">
															{#if item.podPath}
																<a class="detail-sub-link rollout-pod-name" href={item.podPath}>
																	{item.name}
																</a>
															{:else}
																<span class="rollout-pod-name">{item.name}</span>
															{/if}
															<span class={`rollout-pod-status ${item.statusClass}`}>
																{item.statusText}
															</span>
															<span class={`rollout-pod-ready ${item.readyClass}`}>
																{item.readyText}
															</span>
															{#if item.restarts !== null && item.restarts > 0}
																<span class="rollout-pod-restarts tabular-num">
																	{tr(loc, 'рестартов', 'restarts')}: {item.restarts}
																</span>
															{/if}
														</div>
														{#if item.detailText}
															<div class="rollout-pod-detail">{item.detailText}</div>
														{/if}
													</div>
													<div class="rollout-pod-links">
														{#if item.eventsPath}
															<a class="detail-sub-link" href={item.eventsPath}>Events</a>
														{/if}
														{#each item.logTargets as target (target.href)}
															<a
																class="detail-sub-link"
																href={target.href}
																title={target.reason || target.label}
															>
																{target.label}
															</a>
														{/each}
													</div>
												</li>
											{/each}
										</ul>
									{/if}
								{/if}
							</article>
						{/each}
					</div>
				{/if}
			{/if}
		</div>
	</section>

	<!-- Conditions Section -->
	<section class="detail-section" aria-label={tr(loc, 'Условия Deployment и ReplicaSets', 'Deployment and ReplicaSets conditions')}>
		<div class="section-title">
			<span>{tr(loc, 'Условия', 'Conditions')} (Conditions · {view.conditions.length})</span>
		</div>
		{#if view.conditions.length === 0}
			<div class="rollout-section-body">
				<div class="rollout-state">{tr(loc, 'Условия status.conditions не сообщены в данных API.', 'No status.conditions reported by the API.')}</div>
			</div>
		{:else}
			<div class="rollout-conditions-list">
				{#each view.conditions as cond}
					<div class="rollout-cond-row">
						<div class="rollout-cond-head">
							<span class="rollout-cond-type">{cond.type}:</span>
							<span
								class="rollout-cond-status"
								class:status-running={cond.tone === 'ok'}
								class:status-warn={cond.tone === 'warn'}
								class:status-error={cond.tone === 'error'}
								class:status-muted={cond.tone === 'muted'}
							>
								{cond.status}
							</span>
							{#if cond.reason}
								<span class="rollout-cond-reason">({cond.reason})</span>
							{/if}
							{#if cond.timestamp}
								<span class="rollout-cond-time tabular-num">{tr(loc, `${formatAge(cond.timestamp)} назад`, `${formatAge(cond.timestamp)} ago`)}</span>
							{/if}
						</div>
						{#if cond.message}
							<div class="rollout-cond-msg">{cond.message}</div>
						{/if}
						<div class="rollout-cond-source">
							{tr(loc, 'Источник', 'Source')}: <code>{cond.source}</code>
						</div>
					</div>
				{/each}
			</div>
		{/if}
	</section>

	<!-- Events Section -->
	<section class="detail-section" aria-label={tr(loc, 'Связанные Events цепочки Deployment', 'Related Deployment chain Events')}>
		<div class="section-title">
			<span>{tr(loc, 'Связанные Events', 'Related Events')} ({eventsError ? tr(loc, 'недоступно', 'unavailable') : view.events.length})</span>
		</div>
		<div class="rollout-section-body">
			<div class="rollout-events-note">
				{tr(
					loc,
					'События отфильтрованы по точным объектам цепочки (Deployment, связанные ReplicaSets и Pods) с проверкой UID. Событие фиксирует наблюдение Kubernetes и само по себе не доказывает первопричину.',
					'Events are filtered to exact chain objects (Deployment, owned ReplicaSets and Pods) by UID. An event records a Kubernetes observation and does not by itself prove root cause.'
				)}
			</div>

			{#if eventsError}
				<div class="alert alert-warning rollout-alert" role="status">
					<div style="display:flex; align-items:center; gap:8px;">
						<AlertTriangle size={14} style="flex-shrink:0;" />
						<span>{eventsError.message}</span>
					</div>
					<button type="button" class="hdr-btn" onclick={() => refreshRollout(true)}>{tr(loc, 'Повторить', 'Retry')}</button>
				</div>
			{:else if loading && !eventsData}
				<div class="rollout-state" role="status">{tr(loc, 'Загрузка связанных Events...', 'Loading related Events...')}</div>
			{:else if view.events.length === 0}
				<div class="rollout-state">
					{eventsData?.truncated
						? tr(loc, 'В загруженной части списка Events связанные события не найдены.', 'No related events found in the loaded Events subset.')
						: tr(loc, 'Связанные Events для этого Deployment и его реплик отсутствуют.', 'No related Events for this Deployment and its replicas.')}
				</div>
			{:else}
				<ul class="rollout-events-list">
					{#each view.events as ev (ev.id)}
						<li class="rollout-event-row" class:rollout-event-warn={ev.isWarning}>
							<div class="rollout-event-head">
								<span class={ev.isWarning ? 'status-warn' : 'status-muted'} style="font-weight: 600;">
									{ev.type}
								</span>
								<span class="rollout-event-reason">{ev.reason}</span>
								{#if ev.repeatCount !== null}
									<span class="rollout-event-count tabular-num">×{ev.repeatCount}</span>
								{/if}
								<span class="rollout-event-time tabular-num">
									{ev.timestamp ? tr(loc, `${formatAge(ev.timestamp)} назад`, `${formatAge(ev.timestamp)} ago`) : tr(loc, 'время не указано', 'time not specified')}
								</span>
							</div>
							<div class="rollout-event-msg">{ev.message}</div>
							<div class="rollout-event-source">
								<span>{tr(loc, 'Источник', 'Source')}:</span>
								{#if ev.targetPath}
									<a class="detail-sub-link rollout-mono" href={ev.targetPath}>
										{ev.targetKind}/{ev.targetName}
									</a>
								{:else}
									<span class="rollout-mono">{ev.targetKind}/{ev.targetName}</span>
								{/if}
								<span class="rollout-mono">
									({ev.eventInvolvedUid ? `UID: ${ev.eventInvolvedUid}` : tr(loc, `UID в Event не указан; объект: ${ev.targetUid}`, `Event UID missing; target: ${ev.targetUid}`)})
								</span>
								{#if ev.reportingSource !== '—'}
									<span>· {tr(loc, 'компонент', 'component')}: {ev.reportingSource}</span>
								{/if}
							</div>
						</li>
					{/each}
				</ul>
			{/if}
		</div>
	</section>
</div>

{#if activeRollback && resolvedRollback}
	<WorkloadActionDialog
		clusterId={activeRollback.clusterId}
		action="rollback"
		source={deployment}
		replicaSet={resolvedRollback.replicaSet}
		targetEligible={resolvedRollback.targetEligible}
		onClose={() => (activeRollback = null)}
		onAccepted={handleRollbackAccepted}
		onRefresh={() => {
			void refreshRollout(true);
			onRefreshDeployment?.();
		}}
	/>
{/if}

<style>
	.rollout-scroll {
		gap: 14px;
	}

	.rollout-header-bar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
	}

	.rollout-header-meta {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 6px;
	}

	.rollout-title {
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.rollout-snapshot {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.rollout-header-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px;
	}

	.rollout-title-meta {
		font-size: 11.5px;
		font-weight: 400;
		text-transform: none;
		letter-spacing: normal;
		color: var(--text-muted);
	}

	.rollout-alert {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
	}

	.rollout-alert-copy {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.rollout-alert-sub {
		font-size: 11.5px;
		color: var(--text);
	}

	.rollout-reason-note {
		margin-top: 3px;
		font-family: var(--font-sans);
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.rollout-images-list {
		display: flex;
		flex-wrap: wrap;
		gap: 4px 10px;
	}

	.rollout-image-diff {
		color: var(--status-warn);
		font-weight: 500;
	}

	.rollout-section-body {
		padding: 10px 14px 12px;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.rollout-state {
		font-size: 12.5px;
		color: var(--text-muted);
	}

	.rollout-sep {
		color: var(--text-dim);
	}

	.rollout-mono {
		font-family: var(--font-mono);
	}

	.rollout-rs-list {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.rollout-rs-card {
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		padding: 10px 12px;
		display: flex;
		flex-direction: column;
		gap: 6px;
		background: var(--bg-main);
	}

	.rollout-rs-current {
		border-left: 3px solid var(--status-running);
	}

	.rollout-rs-old-active {
		border-left: 3px solid var(--status-warn);
	}

	.rollout-rs-inactive {
		opacity: 0.85;
	}

	.rollout-rs-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: 6px 12px;
	}

	.rollout-rs-title {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 6px 8px;
		min-width: 0;
	}

	.rollout-role-badge {
		font-size: 11px;
		font-weight: 600;
		padding: 1px 6px;
		border-radius: var(--radius-xs);
		border: 1px solid var(--border);
		color: var(--text-muted);
	}

	.rollout-role-badge.role-current {
		border-color: var(--status-running);
		color: var(--status-running);
		background: var(--badge-success-bg);
	}

	.rollout-role-badge.role-old-active {
		border-color: var(--status-warn);
		color: var(--status-warn);
		background: var(--badge-warning-bg);
	}

	.rollout-rs-name {
		font-family: var(--font-mono);
		font-weight: 600;
		overflow-wrap: anywhere;
	}

	.rollout-rs-counts {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px 6px;
		font-size: 12px;
	}

	.rollout-rollback-btn {
		margin-left: 6px;
		height: 24px;
		padding: 0 8px;
		font-size: 11.5px;
		gap: 4px;
	}

	.rollout-rs-meta,
	.rollout-rs-images {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 6px;
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.rollout-meta-label {
		color: var(--text-dim);
	}

	.rollout-empty-pods {
		font-size: 11.5px;
		color: var(--text-muted);
		padding-top: 2px;
	}

	.rollout-pod-list {
		list-style: none;
		border-top: 1px solid var(--border-subtle);
		margin-top: 2px;
		padding-top: 6px;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.rollout-pod-row {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-start;
		justify-content: space-between;
		gap: 4px 12px;
		padding: 4px 8px;
		border-radius: var(--radius-xs);
		background: var(--bg-card);
		border: 1px solid var(--border-subtle);
	}

	.rollout-pod-problem {
		border-left: 2px solid var(--status-error);
	}

	.rollout-pod-main {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
		flex: 1 1 240px;
	}

	.rollout-pod-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 8px;
		font-size: 12px;
	}

	.rollout-pod-name {
		font-family: var(--font-mono);
		font-weight: 500;
		overflow-wrap: anywhere;
	}

	.rollout-pod-status,
	.rollout-pod-ready,
	.rollout-pod-restarts {
		font-size: 11.5px;
	}

	.rollout-pod-detail {
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.rollout-pod-links {
		display: flex;
		flex-wrap: wrap;
		gap: 6px 10px;
		font-size: 11.5px;
		align-items: center;
	}

	.rollout-conditions-list {
		display: flex;
		flex-direction: column;
	}

	.rollout-cond-row {
		padding: 8px 14px;
		border-bottom: 1px solid var(--border-subtle);
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.rollout-cond-row:last-child {
		border-bottom: 0;
	}

	.rollout-cond-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 8px;
		font-size: 12.5px;
	}

	.rollout-cond-type {
		font-weight: 600;
		color: var(--text-bright);
	}

	.rollout-cond-status {
		font-weight: 600;
	}

	.rollout-cond-reason {
		color: var(--text-muted);
		font-size: 12px;
	}

	.rollout-cond-time {
		margin-left: auto;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.rollout-cond-msg {
		font-size: 12px;
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.rollout-cond-source {
		font-size: 11px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.rollout-events-note {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.rollout-events-list {
		list-style: none;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.rollout-event-row {
		padding: 8px 10px;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.rollout-event-warn {
		border-left: 3px solid var(--status-warn);
	}

	.rollout-event-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 8px;
		font-size: 12px;
	}

	.rollout-event-reason {
		font-weight: 600;
		color: var(--text-bright);
	}

	.rollout-event-count {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.rollout-event-time {
		margin-left: auto;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.rollout-event-msg {
		font-size: 12px;
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.rollout-event-source {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 6px;
		font-size: 11px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}
</style>
