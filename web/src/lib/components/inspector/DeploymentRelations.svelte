<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { RefreshCw } from '@lucide/svelte';
	import type { RawResource } from '../../api/types';
	import { localeStore, tr, type AppLocale } from '../../i18n';
	import {
		loadDeploymentRelations,
		type DeploymentRelationsResult
	} from '../../resources/deploymentRelations';

	interface Props {
		clusterId: string;
		deployment: RawResource;
	}

	let { clusterId, deployment }: Props = $props();
	let loc = $derived($localeStore);

	let loading = $state(true);
	let result = $state<DeploymentRelationsResult | null>(null);
	let unexpectedError = $state(false);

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

	async function refreshRelations(preserveExisting = false) {
		const generation = ++requestGeneration;
		if (abortController) {
			abortController.abort();
		}
		const controller = new AbortController();
		abortController = controller;
		loading = true;
		unexpectedError = false;
		if (!preserveExisting) {
			result = null;
		}

		const targetCluster = clusterId;
		const targetDeployment = deployment;

		try {
			const next = await loadDeploymentRelations(
				targetCluster,
				targetDeployment,
				controller.signal,
				loc
			);
			if (generation !== requestGeneration || controller.signal.aborted) return;
			result = next;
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

	$effect(() => {
		const identity = `${clusterId}:${deployment.metadata?.namespace || ''}:${deployment.metadata?.name || ''}:${deployment.metadata?.uid || ''}`;
		if (identity !== lastIdentity) {
			lastIdentity = identity;
			untrack(() => {
				void refreshRelations(false);
			});
		}
	});

	onDestroy(() => {
		requestGeneration++;
		if (abortController) {
			abortController.abort();
			abortController = null;
		}
	});
</script>

<section class="detail-section" aria-label={tr(loc, 'Связанные ReplicaSets и Pods', 'Related ReplicaSets and Pods')}>
	<div class="section-title">
		<span>
			{tr(loc, 'Связанные ReplicaSets и Pods', 'Related ReplicaSets and Pods')}{#if result && !result.replicaSetsError && !result.replicaSetsTruncated}{' '}({result.replicaSets.length}){:else if result && !result.replicaSetsError && result.replicaSetsTruncated}{' '}({result.replicaSets.length}+){/if}
		</span>
		<button
			type="button"
			class="hdr-btn hdr-btn-quiet relations-refresh-btn"
			disabled={loading}
			title={tr(loc, 'Обновить список связанных ReplicaSets и Pods', 'Refresh related ReplicaSets and Pods')}
			onclick={() => refreshRelations(true)}
		>
			<RefreshCw size={12} class={loading ? 'spinning' : ''} aria-hidden="true" />
			<span>{tr(loc, 'Обновить', 'Refresh')}</span>
		</button>
	</div>

	<div class="relations-body">
		<div class="relations-meta">
			<span>
				namespace <span class="relations-mono">{deployment.metadata?.namespace || '—'}</span>
			</span>
			{#if result}
				<span class="relations-sep" aria-hidden="true">·</span>
				<span class="tabular-num">{tr(loc, 'снимок', 'snapshot')} {formatSnapshotTime(result.fetchedAt, loc)}</span>
			{/if}
		</div>

		{#if loading && !result}
			<div class="relations-state" role="status" aria-live="polite">
				{tr(loc, 'Загрузка связанных ReplicaSets и Pods...', 'Loading related ReplicaSets and Pods...')}
			</div>
		{:else if unexpectedError}
			<div class="alert alert-danger relations-alert" role="alert">
				<span>{tr(loc, 'Не удалось загрузить цепочку ReplicaSets и Pods.', 'Failed to load ReplicaSets and Pods chain.')}</span>
				<button type="button" class="hdr-btn" onclick={() => refreshRelations(false)}>
					{tr(loc, 'Повторить', 'Retry')}
				</button>
			</div>
		{:else if result?.replicaSetsError}
			<div class="alert alert-danger relations-alert" role="alert">
				<div class="relations-alert-copy">
					<span>{result.replicaSetsError.message}</span>
					{#if result.podsError && result.podsError.message !== result.replicaSetsError.message}
						<span class="relations-alert-sub">{result.podsError.message}</span>
					{/if}
				</div>
				<button type="button" class="hdr-btn" onclick={() => refreshRelations(false)}>
					{tr(loc, 'Повторить', 'Retry')}
				</button>
			</div>
		{:else if result}
			{#if result.replicaSetsTruncated || result.podsTruncated}
				<div class="alert alert-warning relations-alert" role="status">
					<div class="relations-alert-copy">
						{#if result.replicaSetsTruncationReason}
							<span>ReplicaSets: {result.replicaSetsTruncationReason}</span>
						{/if}
						{#if result.podsTruncationReason}
							<span>Pods: {result.podsTruncationReason}</span>
						{/if}
					</div>
				</div>
			{/if}

			{#if result.podsError}
				<div class="alert alert-warning relations-alert" role="status">
					<div class="relations-alert-copy">
						<span>{result.podsError.message}</span>
						<span class="relations-alert-sub">{tr(loc, 'Показаны доступные ReplicaSets без списка Pods.', 'Showing available ReplicaSets without Pods list.')}</span>
					</div>
					<button type="button" class="hdr-btn" onclick={() => refreshRelations(true)}>
						{tr(loc, 'Повторить', 'Retry')}
					</button>
				</div>
			{/if}

			{#if result.replicaSets.length === 0}
				<div class="relations-state">
					{result.replicaSetsTruncated
						? tr(loc, 'В загруженной части списка связанные ReplicaSets не найдены.', 'No related ReplicaSets found in the loaded subset.')
						: tr(loc, 'Связанные ReplicaSets не найдены.', 'No related ReplicaSets found.')}
				</div>
			{:else}
				<div class="relations-groups">
					{#each result.replicaSets as group (group.uid)}
						<div class="relations-rs-group">
							<div class="relations-rs-header">
								<div class="relations-rs-title">
									<span class="k8s-tag k8s-tag-muted">ReplicaSet</span>
									{#if group.rsPath}
										<a class="detail-sub-link relations-rs-name" href={group.rsPath}>{group.name}</a>
									{:else}
										<span class="relations-rs-name">{group.name}</span>
									{/if}
									{#if group.revision}
										<span class="k8s-tag k8s-tag-muted">rev {group.revision}</span>
									{/if}
								</div>
								<div class="relations-rs-counts">
									<span class={`tabular-num relations-rs-ready ${group.readyClass}`}>
										{group.ready ?? '—'}/{group.desired ?? '—'} ready
									</span>
									{#if result.podsAvailable}
										<span class="relations-sep" aria-hidden="true">·</span>
										<span class="tabular-num relations-rs-pods-count">
											{result.podsTruncated ? tr(loc, `Показано Pod: ${group.pods.length}`, `Pods shown: ${group.pods.length}`) : `Pods: ${group.pods.length}`}
										</span>
									{/if}
								</div>
							</div>

							{#if result.podsAvailable}
								{#if group.pods.length === 0}
									<div class="relations-empty-pods">
										{result.podsTruncated
											? tr(loc, 'В загруженной части Pod не найдены.', 'No Pods found in the loaded subset.')
											: tr(loc, 'Нет Pod с controller ownerReference на эту ReplicaSet.', 'No Pods with controller ownerReference to this ReplicaSet.')}
									</div>
								{:else}
									<ul class="relations-pod-list" aria-label={tr(loc, `Pods в ReplicaSet ${group.name}`, `Pods in ReplicaSet ${group.name}`)}>
										{#each group.pods as item (item.uid)}
											<li
												class="relations-pod-row"
												class:relations-pod-problem={item.severityRank <= 1}
											>
												<div class="relations-pod-main">
													<div class="relations-pod-head">
														{#if item.podPath}
															<a class="detail-sub-link relations-pod-name" href={item.podPath}>
																{item.name}
															</a>
														{:else}
															<span class="relations-pod-name">{item.name}</span>
														{/if}
														<span class={`relations-pod-status ${item.statusClass}`}>
															{item.statusText}
														</span>
														<span class={`relations-pod-ready ${item.readyClass}`}>
															{item.readyText}
														</span>
														{#if item.restarts !== null && item.restarts > 0}
															<span class="relations-pod-restarts tabular-num">
																{tr(loc, 'рестартов', 'restarts')}: {item.restarts}
															</span>
														{/if}
													</div>
													{#if item.detailText}
														<div class="relations-pod-detail">{item.detailText}</div>
													{/if}
												</div>

												<div class="relations-pod-links">
													{#if item.eventsPath}
														<a class="detail-sub-link relations-action-link" href={item.eventsPath}>
															Events
														</a>
													{/if}
													{#each item.logTargets as target (target.href)}
														<a
															class="detail-sub-link relations-action-link"
															href={target.href}
															title={target.reason || target.label}
														>
															{target.label}
														</a>
													{/each}
													{#if item.logTargets.length === 0 && item.logUnavailableReason}
														<span
															class="relations-log-muted"
															title={item.logUnavailableReason}
														>
															{tr(loc, 'Логи недоступны', 'Logs unavailable')}
														</span>
													{/if}
												</div>
											</li>
										{/each}
									</ul>
								{/if}
							{/if}
						</div>
					{/each}
				</div>
			{/if}
		{/if}
	</div>
</section>

<style>
	.relations-refresh-btn {
		height: 24px;
		font-size: 11.5px;
		text-transform: none;
		letter-spacing: normal;
	}

	.relations-body {
		padding: 10px 14px 12px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.relations-meta {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 6px;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.relations-mono {
		font-family: var(--font-mono);
		color: var(--text);
	}

	.relations-sep {
		color: var(--text-dim);
	}

	.relations-state {
		padding: 4px 0;
		font-size: 12.5px;
		color: var(--text-muted);
	}

	.relations-alert {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
	}

	.relations-alert-copy {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.relations-alert-sub {
		font-size: 11.5px;
		color: var(--text);
	}

	.relations-groups {
		display: flex;
		flex-direction: column;
	}

	.relations-rs-group {
		padding-top: 10px;
		margin-top: 10px;
		border-top: 1px solid var(--border-subtle);
	}

	.relations-rs-group:first-child {
		padding-top: 2px;
		margin-top: 0;
		border-top: 0;
	}

	.relations-rs-header {
		padding: 0 0 6px;
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: 4px 12px;
	}

	.relations-rs-title {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 8px;
		min-width: 0;
	}

	.relations-rs-name {
		font-family: var(--font-mono);
		font-size: 12px;
		font-weight: 600;
		overflow-wrap: anywhere;
	}

	.relations-rs-counts {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 6px;
		font-size: 12px;
	}

	.relations-rs-ready {
		font-weight: 500;
	}

	.relations-rs-pods-count {
		color: var(--text-muted);
	}

	.relations-empty-pods {
		padding: 4px 0 2px 10px;
		border-left: 2px solid var(--border-subtle);
		font-size: 12px;
		color: var(--text-muted);
	}

	.relations-pod-list {
		list-style: none;
		margin: 0;
		padding: 0 0 0 10px;
		border-left: 2px solid var(--border-subtle);
	}

	.relations-pod-row {
		padding: 7px 0;
		border-bottom: 1px solid var(--border-subtle);
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 6px 12px;
	}

	.relations-pod-row:last-child {
		border-bottom: 0;
		padding-bottom: 2px;
	}

	.relations-pod-row.relations-pod-problem {
		border-left: 2px solid var(--status-warn);
		padding-left: 8px;
		margin-left: -12px;
	}

	.relations-pod-main {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
		flex: 1 1 260px;
	}

	.relations-pod-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 4px 10px;
		min-width: 0;
	}

	.relations-pod-name {
		font-family: var(--font-mono);
		font-size: 12px;
		font-weight: 500;
		overflow-wrap: anywhere;
	}

	.relations-pod-status {
		font-size: 12px;
		font-weight: 500;
	}

	.relations-pod-ready {
		font-size: 11.5px;
		font-weight: 500;
	}

	.relations-pod-restarts {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.relations-pod-detail {
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.relations-pod-links {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 10px;
		font-size: 12px;
		flex-shrink: 0;
	}

	.relations-action-link {
		font-size: 12px;
		white-space: nowrap;
	}

	.relations-log-muted {
		font-size: 11.5px;
		color: var(--text-dim);
	}

	.status-running {
		color: var(--status-running);
	}

	.status-warn {
		color: var(--status-warn);
	}

	.status-error {
		color: var(--status-error);
	}

	.status-muted {
		color: var(--status-muted);
	}
</style>
