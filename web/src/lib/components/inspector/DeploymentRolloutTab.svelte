<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { AlertTriangle, RefreshCw } from '@lucide/svelte';
	import type { RawResource } from '../../api/types';
	import {
		fetchBoundedNamespaceResources,
		formatRelationError,
		type BoundedResourceResult,
		type RelationError
	} from '../../resources/deploymentRelations';
	import {
		buildDeploymentRolloutView,
		type DeploymentRolloutView
	} from '../../resources/deploymentRollout';
	import { formatAge } from '../../resources/schemaRegistry';

	interface Props {
		clusterId: string;
		deployment: RawResource;
		onOpenDeploymentLogs?: () => void;
	}

	let { clusterId, deployment, onOpenDeploymentLogs }: Props = $props();

	let loading = $state(true);
	let fetchedAt = $state<string>('');
	let unexpectedError = $state<string | null>(null);

	let rsData = $state<BoundedResourceResult | null>(null);
	let replicaSetsError = $state<RelationError | undefined>(undefined);
	let podsData = $state<BoundedResourceResult | null>(null);
	let podsError = $state<RelationError | undefined>(undefined);
	let eventsData = $state<BoundedResourceResult | null>(null);
	let eventsError = $state<RelationError | undefined>(undefined);

	let lastIdentity = '';
	let requestGeneration = 0;
	let abortController: AbortController | null = null;

	function formatSnapshotTime(iso?: string): string {
		if (!iso) return '—';
		try {
			return new Date(iso).toLocaleTimeString('ru-RU', {
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit'
			});
		} catch {
			return iso;
		}
	}

	function formatCount(val: number | null): string {
		return val === null ? 'Неизвестно' : String(val);
	}

	async function refreshRollout(preserveExisting = false) {
		const generation = ++requestGeneration;
		if (abortController) {
			abortController.abort();
		}
		const controller = new AbortController();
		abortController = controller;
		loading = true;
		unexpectedError = null;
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
				message: 'Недостаточно идентификаторов Deployment (namespace/UID) для построения rollout.'
			};
			fetchedAt = new Date().toISOString();
			loading = false;
			return;
		}

		try {
			const [rsSettled, podsSettled, eventsSettled] = await Promise.allSettled([
				fetchBoundedNamespaceResources(targetCluster, 'replicasets', namespace, controller.signal),
				fetchBoundedNamespaceResources(targetCluster, 'pods', namespace, controller.signal),
				fetchBoundedNamespaceResources(targetCluster, 'events', namespace, controller.signal)
			]);

			if (generation !== requestGeneration || controller.signal.aborted) return;

			fetchedAt = new Date().toISOString();

			if (rsSettled.status === 'fulfilled') {
				rsData = rsSettled.value;
				replicaSetsError = undefined;
			} else {
				if ((rsSettled.reason as any)?.name === 'AbortError') return;
				rsData = null;
				replicaSetsError = formatRelationError(rsSettled.reason, 'ReplicaSets');
			}

			if (podsSettled.status === 'fulfilled') {
				podsData = podsSettled.value;
				podsError = undefined;
			} else {
				if ((podsSettled.reason as any)?.name === 'AbortError') return;
				podsData = null;
				podsError = formatRelationError(podsSettled.reason, 'Pods');
			}

			if (eventsSettled.status === 'fulfilled') {
				eventsData = eventsSettled.value;
				eventsError = undefined;
			} else {
				if ((eventsSettled.reason as any)?.name === 'AbortError') return;
				eventsData = null;
				eventsError = formatRelationError(eventsSettled.reason, 'Events');
			}
		} catch (err: any) {
			if (generation !== requestGeneration || controller.signal.aborted || err?.name === 'AbortError') {
				return;
			}
			unexpectedError = 'Не удалось загрузить данные rollout Deployment.';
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
			{ replicaSetsTruncated: rsData?.truncated }
		)
	);

	let deploymentLogsHref = $derived(
		deployment.metadata?.namespace && deployment.metadata?.name
			? `/c/${encodeURIComponent(clusterId)}/resources/deployments/${encodeURIComponent(deployment.metadata.namespace)}/${encodeURIComponent(deployment.metadata.name)}?tab=logs`
			: null
	);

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
			<span class="rollout-title">Rollout Deployment (только чтение)</span>
			{#if fetchedAt}
				<span class="rollout-sep" aria-hidden="true">·</span>
				<span class="tabular-num rollout-snapshot">снимок {formatSnapshotTime(fetchedAt)}</span>
			{/if}
		</div>
		<div class="rollout-header-actions">
			{#if onOpenDeploymentLogs}
				<button type="button" class="hdr-btn" onclick={onOpenDeploymentLogs}>
					Логи Deployment
				</button>
			{:else if deploymentLogsHref}
				<a class="hdr-btn" href={deploymentLogsHref}>Логи Deployment</a>
			{/if}
			<button
				type="button"
				class="hdr-btn hdr-btn-quiet"
				disabled={loading}
				onclick={() => refreshRollout(true)}
				title="Обновить ReplicaSets, Pods и Events"
			>
				<RefreshCw size={12} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>Обновить</span>
			</button>
		</div>
	</div>

	{#if unexpectedError}
		<div class="alert alert-danger rollout-alert" role="alert">
			<span>{unexpectedError}</span>
			<button type="button" class="hdr-btn" onclick={() => refreshRollout(false)}>Повторить</button>
		</div>
	{/if}

	{#if view.generationStatus === 'stale' || view.generationStatus === 'unconfirmed'}
		<div class="alert alert-warning rollout-alert" role="status">
			<div class="rollout-alert-copy">
				<strong>Состояние Deployment не синхронизировано по generation</strong>
				<span>{view.generationNote}</span>
			</div>
		</div>
	{/if}

	<!-- Deployment Rollout Summary -->
	<section class="detail-section" aria-label="Сводка rollout Deployment">
		<div class="section-title">
			<span>Состояние Deployment</span>
			<span class="rollout-title-meta">
				rev {view.deploymentRevision || 'не указана'}
			</span>
		</div>
		<table class="kv-table">
			<tbody>
				<tr>
					<td class="kv-key">Generation / Observed</td>
					<td class="kv-val">
						<span class="tabular-num">
							{view.generation ?? 'Неизвестно'} / {view.observedGeneration ?? 'Неизвестно'}
						</span>
						{#if view.generationStatus === 'stale'}
							<span class="status-warn" style="margin-left: 8px;">(устарело)</span>
						{:else if view.generationStatus === 'unknown' || view.generationStatus === 'unconfirmed'}
							<span class="status-muted" style="margin-left: 8px;">(не подтверждено)</span>
						{/if}
					</td>
				</tr>
				<tr>
					<td class="kv-key">Реплики (Desired / Updated)</td>
					<td class="kv-val tabular-num">
						{formatCount(view.desiredReplicas)} / {formatCount(view.updatedReplicas)}
					</td>
				</tr>
				<tr>
					<td class="kv-key">Готовность (Ready / Available)</td>
					<td class="kv-val tabular-num">
						{formatCount(view.readyReplicas)} / {formatCount(view.availableReplicas)}
						{#if view.unavailableReplicas !== null && view.unavailableReplicas > 0}
							<span class="status-warn" style="margin-left: 8px;">
								недоступно: {view.unavailableReplicas}
							</span>
						{/if}
					</td>
				</tr>
				<tr>
					<td class="kv-key">Образы шаблона Deployment</td>
					<td class="kv-val">
						{#if !view.deploymentTemplateAvailable}
							<span class="status-muted">Шаблон spec.template не указан (неизвестно)</span>
						{:else if view.deploymentImages.length === 0}
							<span class="status-muted">Контейнеры в шаблоне не указаны</span>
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
					<td class="kv-key">Текущая ReplicaSet</td>
					<td class="kv-val">
						{#if view.currentReplicaSetStatus === 'identified'}
							{@const cur = view.replicaSets.find((r) => r.uid === view.currentReplicaSetUid)}
							<span class="status-running" style="font-weight: 500;">
								{cur?.name || view.currentReplicaSetUid}
							</span>
						{:else}
							<span class="status-warn" style="font-weight: 500;">Неизвестно</span>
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
	<section class="detail-section" aria-label="Связанные ReplicaSets">
		<div class="section-title">
			<span>
				ReplicaSets ({view.replicaSets.length}{#if rsData?.truncated}+{/if})
			</span>
			<span class="rollout-title-meta">
				активных: {view.activeReplicaSetsCount}{#if view.oldActiveReplicaSetsCount > 0}{' '}· старых активных: {view.oldActiveReplicaSetsCount}{/if}
			</span>
		</div>

		<div class="rollout-section-body">
			{#if loading && !rsData && !replicaSetsError}
				<div class="rollout-state" role="status">Загрузка ReplicaSets, Pods и Events...</div>
			{:else if replicaSetsError}
				<div class="alert alert-danger rollout-alert" role="alert">
					<span>{replicaSetsError.message}</span>
					<button type="button" class="hdr-btn" onclick={() => refreshRollout(true)}>Повторить</button>
				</div>
			{:else}
				{#if podsError}
					<div class="alert alert-warning rollout-alert" role="status">
						<div class="rollout-alert-copy">
							<span>{podsError.message}</span>
							<span class="rollout-alert-sub">ReplicaSets и их шаблоны показаны без списка Pods.</span>
						</div>
						<button type="button" class="hdr-btn" onclick={() => refreshRollout(true)}>Повторить</button>
					</div>
				{/if}

				{#if view.replicaSets.length === 0}
					<div class="rollout-state">
						{rsData?.truncated
							? 'В загруженной части списка связанные ReplicaSets не найдены.'
							: 'Связанные ReplicaSets не найдены.'}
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
											{group.revision ? `rev ${group.revision}` : 'ревизия неизвестна'}
										</span>
									</div>
									<div class="rollout-rs-counts tabular-num">
										<span class={group.readyClass}>
											{formatCount(group.ready)} / {formatCount(group.desired)} ready
										</span>
										{#if group.available !== null}
											<span class="rollout-sep" aria-hidden="true">·</span>
											<span>available: {group.available}</span>
										{/if}
									</div>
								</div>

								<div class="rollout-rs-meta">
									<span class="rollout-meta-label">UID:</span>
									<span class="rollout-mono">{group.uid}</span>
									<span class="rollout-sep" aria-hidden="true">·</span>
									<span class="rollout-meta-label">Шаблон:</span>
									<span>
										{#if group.templateMatch === 'match'}
											совпадает с Deployment
										{:else if group.templateMatch === 'mismatch'}
											отличается от Deployment
										{:else}
											неизвестно
										{/if}
									</span>
								</div>

								<div class="rollout-rs-images">
									<span class="rollout-meta-label">Образы:</span>
									{#if !group.templateAvailable}
										<span class="status-muted">Шаблон spec.template отсутствует (неизвестно)</span>
									{:else if group.images.length === 0}
										<span class="status-muted">Контейнеры не указаны</span>
									{:else}
										<div class="rollout-images-list">
											{#each group.images as img}
												<span class="k8s-tag" class:rollout-image-diff={img.differsFromDeployment}>
													{img.init ? 'init/' : ''}{img.name}: {img.image}{#if img.differsFromDeployment}{' '}(отличается){/if}
												</span>
											{/each}
										</div>
									{/if}
								</div>

								{#if podsData !== null}
									{#if group.pods.length === 0}
										<div class="rollout-empty-pods">
											{podsData.truncated
												? 'В загруженной части Pod не найдены.'
												: 'Нет Pod с controller ownerReference на эту ReplicaSet.'}
										</div>
									{:else}
										<ul class="rollout-pod-list" aria-label={`Pods в ReplicaSet ${group.name}`}>
											{#each group.pods as item (item.uid)}
												<li
													class="rollout-pod-row"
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
																	рестартов: {item.restarts}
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
	<section class="detail-section" aria-label="Условия Deployment и ReplicaSets">
		<div class="section-title">
			<span>Условия (Conditions · {view.conditions.length})</span>
		</div>
		{#if view.conditions.length === 0}
			<div class="rollout-section-body">
				<div class="rollout-state">Условия status.conditions не сообщены в данных API.</div>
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
								<span class="rollout-cond-time tabular-num">{formatAge(cond.timestamp)} назад</span>
							{/if}
						</div>
						{#if cond.message}
							<div class="rollout-cond-msg">{cond.message}</div>
						{/if}
						<div class="rollout-cond-source">
							Источник: <code>{cond.source}</code>
						</div>
					</div>
				{/each}
			</div>
		{/if}
	</section>

	<!-- Events Section -->
	<section class="detail-section" aria-label="Связанные Events цепочки Deployment">
		<div class="section-title">
			<span>Связанные Events ({eventsError ? 'недоступно' : view.events.length})</span>
		</div>
		<div class="rollout-section-body">
			<div class="rollout-events-note">
				События отфильтрованы по точным объектам цепочки (Deployment, связанные ReplicaSets и Pods) с проверкой UID. Событие фиксирует наблюдение Kubernetes и само по себе не доказывает первопричину.
			</div>

			{#if eventsError}
				<div class="alert alert-warning rollout-alert" role="status">
					<div style="display:flex; align-items:center; gap:8px;">
						<AlertTriangle size={14} style="flex-shrink:0;" />
						<span>{eventsError.message}</span>
					</div>
					<button type="button" class="hdr-btn" onclick={() => refreshRollout(true)}>Повторить</button>
				</div>
			{:else if loading && !eventsData}
				<div class="rollout-state" role="status">Загрузка связанных Events...</div>
			{:else if view.events.length === 0}
				<div class="rollout-state">
					{eventsData?.truncated
						? 'В загруженной части списка Events связанные события не найдены.'
						: 'Связанные Events для этого Deployment и его реплик отсутствуют.'}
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
									{ev.timestamp ? `${formatAge(ev.timestamp)} назад` : 'время не указано'}
								</span>
							</div>
							<div class="rollout-event-msg">{ev.message}</div>
							<div class="rollout-event-source">
								<span>Источник:</span>
								{#if ev.targetPath}
									<a class="detail-sub-link rollout-mono" href={ev.targetPath}>
										{ev.targetKind}/{ev.targetName}
									</a>
								{:else}
									<span class="rollout-mono">{ev.targetKind}/{ev.targetName}</span>
								{/if}
								<span class="rollout-mono">
									({ev.eventInvolvedUid ? `UID: ${ev.eventInvolvedUid}` : `UID в Event не указан; объект: ${ev.targetUid}`})
								</span>
								{#if ev.reportingSource !== '—'}
									<span>· компонент: {ev.reportingSource}</span>
								{/if}
							</div>
						</li>
					{/each}
				</ul>
			{/if}
		</div>
	</section>
</div>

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
		align-items: baseline;
		gap: 4px 6px;
		font-size: 12px;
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
