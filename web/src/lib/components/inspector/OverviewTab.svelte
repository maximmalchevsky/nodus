<script lang="ts">
	import type { RawResource, ResourceKind } from '../../api/types';
	import SecretViewer from './SecretViewer.svelte';
	import ResourceMetrics from './ResourceMetrics.svelte';
	import DeploymentRelations from './DeploymentRelations.svelte';
	import NetworkRelations from './NetworkRelations.svelte';
	import { formatAge } from '../../resources/schemaRegistry';
	import { resourceReferencePath } from '../../resources/resourceLinks';
	import { localeStore, pluralizeLocale, tr, type AppLocale } from '../../i18n';
	import {
		getPodContainers,
		currentLogAvailability,
		previousLogAvailability,
		summarizePodOverview
	} from '../../resources/podDiagnostics';

	interface Props {
		clusterId: string;
		resource: RawResource;
		kind: ResourceKind;
		onRefreshNeeded?: () => void;
		onOpenLogs?: (container: string, mode?: 'current' | 'previous') => void;
		onOpenEvents?: () => void;
	}

	let { clusterId, resource, kind, onRefreshNeeded, onOpenLogs, onOpenEvents }: Props = $props();
	let loc = $derived($localeStore);
	let podSummary = $derived(kind === 'pods' ? summarizePodOverview(resource, loc) : null);
	let observations = $derived(podSummary ? podSummary.observations : []);
	let primaryObservation = $derived(observations.find(observation => observation.severity !== 'info'));
	let primaryContainer = $derived(primaryObservation?.container);
	let primaryCurrent = $derived(primaryContainer ? currentLogAvailability(resource, primaryContainer, loc) : null);
	let primaryPrevious = $derived(primaryContainer ? previousLogAvailability(resource, primaryContainer, loc) : null);

	function formatDate(iso?: string, locale: AppLocale = 'ru'): string {
		if (!iso) return '—';
		try {
			return new Date(iso).toLocaleString(locale === 'en' ? 'en-US' : 'ru-RU');
		} catch {
			return iso;
		}
	}

	// Owner references with typed links
	let ownerRefs = $derived(
		Array.isArray(resource.metadata.ownerReferences)
			? resource.metadata.ownerReferences
			: []
	);

	// Helpers for pods
	let podSpec = $derived((resource.spec as Record<string, any>) || {});
	let podStatus = $derived((resource.status as Record<string, any>) || {});
	let podContainers = $derived(
		Array.isArray(podSpec.containers) ? podSpec.containers : []
	);
	let initContainers = $derived(
		Array.isArray(podSpec.initContainers) ? podSpec.initContainers : []
	);
	let displayContainers = $derived([
		...podContainers.map((c: any) => ({ ...c, isInit: false })),
		...initContainers.map((c: any) => ({ ...c, isInit: true }))
	]);
	let podConditions = $derived(
		Array.isArray(podStatus.conditions) ? podStatus.conditions : []
	);
	let podVolumes = $derived(
		Array.isArray(podSpec.volumes) ? podSpec.volumes : []
	);

	function getContainerStatus(name: string, init: boolean): any {
		return getPodContainers(resource).find(c => c.name === name && c.init === init)?.status || null;
	}

	function getContainerStateText(cs: any, locale: AppLocale): { text: string; statusClass: string } {
		if (!cs || !cs.state) return { text: 'Unknown', statusClass: 'status-muted' };
		if (cs.state.running) return { text: 'Running', statusClass: 'status-running' };
		if (cs.state.waiting) {
			const reason = cs.state.waiting.reason || 'Waiting';
			const isErr = reason === 'CrashLoopBackOff' || reason === 'ImagePullBackOff' || reason === 'ErrImagePull';
			return {
				text: reason,
				statusClass: isErr ? 'status-error' : 'status-warn'
			};
		}
		if (cs.state.terminated) {
			const exitCode = cs.state.terminated.exitCode ?? tr(locale, 'не указан', 'not reported');
			const isErr = typeof exitCode === 'number' && exitCode !== 0;
			return {
				text: `Terminated (${tr(locale, 'код', 'exit')} ${exitCode}): ${cs.state.terminated.reason || tr(locale, 'Завершён', 'Terminated')}`,
				statusClass: isErr ? 'status-error' : 'status-muted'
			};
		}
		return { text: 'Unknown', statusClass: 'status-muted' };
	}

	// Helpers for nodes
	let nodeStatus = $derived((resource.status as Record<string, any>) || {});
	let nodeConditions = $derived(
		Array.isArray(nodeStatus.conditions) ? nodeStatus.conditions : []
	);
	let nodeInfo = $derived((nodeStatus.nodeInfo as Record<string, any>) || {});
	let nodeAddresses = $derived(
		Array.isArray(nodeStatus.addresses) ? nodeStatus.addresses : []
	);

	// Helpers for workloads / services
	let spec = $derived((resource.spec as Record<string, any>) || {});
	let status = $derived((resource.status as Record<string, any>) || {});
</script>

<div class="overview-scroll" class:overview-console={kind === 'pods' || kind === 'nodes'}>
	{#if kind === 'nodes' && resource.metadata.uid}
		{#key JSON.stringify([clusterId, kind, resource.metadata.namespace, resource.metadata.name, resource.metadata.uid])}
			<ResourceMetrics {clusterId} {kind} {resource} />
		{/key}
	{/if}

	{#if kind === 'pods' && podSummary}
		<section
			class="detail-section pod-diagnosis"
			class:pod-diagnosis-problem={Boolean(primaryObservation)}
			class:pod-diagnosis-error={primaryObservation?.severity === 'error'}
			class:pod-diagnosis-warn={primaryObservation?.severity === 'warning'}
			aria-label={tr(loc, 'Диагностика Pod', 'Pod diagnostics')}
		>
			<div class="pod-obs-row">
				{#if primaryObservation}
					<h2 class:status-error={primaryObservation.severity === 'error'} class:status-warn={primaryObservation.severity === 'warning'}>
						{primaryObservation.title}
					</h2>
					{#if primaryObservation.message}<p class="pod-obs-message">{primaryObservation.message}</p>{/if}
					{#if primaryPrevious?.available}
						<p class="pod-obs-message pod-obs-termination">
							{tr(loc, 'Последнее завершение', 'Last termination')} · {primaryPrevious.reason} · exit {primaryPrevious.exitCode ?? tr(loc, 'не указан', 'not reported')}{#if primaryPrevious.finishedAt}{' · '}<span class="tabular-num">{formatDate(primaryPrevious.finishedAt, loc)}</span>{/if}
						</p>
					{/if}
					<code class="pod-obs-source">{primaryObservation.source}</code>
				{:else}
					<h2>
						{#if podSummary.healthKind === 'healthy'}{tr(loc, 'Контейнеры готовы', 'Containers ready')}
						{:else if podSummary.healthKind === 'completed'}{tr(loc, 'Pod завершён', 'Pod completed')}
						{:else if podSummary.healthKind === 'unknown'}{tr(loc, 'Недостаточно данных', 'Insufficient data')}
						{:else}{podSummary.phaseText}{/if}
					</h2>
				{/if}
				{#if onOpenEvents || (primaryContainer && onOpenLogs)}
					<div class="pod-obs-actions">
						{#if onOpenEvents}<button type="button" class="hdr-btn" onclick={onOpenEvents}>{tr(loc, 'Связанные Events', 'Related Events')}</button>{/if}
						{#if primaryContainer && onOpenLogs}
							{@const container = primaryContainer}
							{#if primaryCurrent?.available}
								<button type="button" class="hdr-btn" onclick={() => onOpenLogs?.(container)}>{tr(loc, 'Логи', 'Logs')}: {container}</button>
							{/if}
							{#if primaryPrevious?.available}
								<button
									type="button"
									class="hdr-btn"
									title={tr(loc, `Предыдущие логи ${container}: ${primaryPrevious.reason}`, `Previous logs ${container}: ${primaryPrevious.reason}`)}
									onclick={() => onOpenLogs?.(container, 'previous')}
								>{tr(loc, 'Предыдущие логи', 'Previous logs')}: {container}</button>
							{/if}
							{#if !primaryCurrent?.available}<span class="pod-obs-note">{tr(loc, 'Текущий поток недоступен', 'Current stream unavailable')}</span>{/if}
						{/if}
					</div>
				{/if}
			</div>

			<dl class="pod-fact-strip">
				<div class="pod-fact-item">
					<dt>{tr(loc, 'Фаза Pod', 'Pod phase')}</dt>
					<dd>{podSummary.phaseText}</dd>
				</div>
				<div class="pod-fact-item">
					<dt>Ready</dt>
					<dd class={podSummary.readyClass}>{podSummary.readyText}</dd>
				</div>
				{#if podSummary.hasRestarts}
					<div class="pod-fact-item">
						<dt>{tr(loc, 'Перезапуски', 'Restarts')}</dt>
						<dd class="tabular-num">
							{podSummary.restartCount}{#if podSummary.lastRestartAge !== '—'}{' · '}{tr(loc, `${podSummary.lastRestartAge} назад`, `${podSummary.lastRestartAge} ago`)}{/if}
						</dd>
					</div>
				{/if}
			</dl>

			<details class="pod-observations">
				<summary>{tr(loc, 'Поля Kubernetes', 'Kubernetes fields')}</summary>
				{#each observations as observation}
					<div class="pod-obs-row">
						<strong class:status-error={observation.severity === 'error'} class:status-warn={observation.severity === 'warning'}>{observation.title}</strong>
						{#if observation.message}<p class="pod-obs-message">{observation.message}</p>{/if}
						<code class="pod-obs-source">{observation.source}</code>
					</div>
				{/each}
			</details>
		</section>

		<section class="detail-section">
			<div class="section-title">{tr(loc, 'Контейнеры', 'Containers')} ({displayContainers.length})</div>
			<div class="container-list">
				{#each displayContainers as c (c.name)}
					{@const cs = getContainerStatus(c.name, c.isInit)}
					{@const stateInfo = getContainerStateText(cs, loc)}
					{@const available = currentLogAvailability(resource, c.name, loc)}
					{@const prevAvailable = previousLogAvailability(resource, c.name, loc)}
					<div class="container-row">
						<div class="container-head">
							<span class="container-name">{c.isInit ? 'init / ' : ''}{c.name}</span>
							<span class={`container-state ${stateInfo.statusClass}`}>{stateInfo.text}</span>
						</div>
						<div class="container-image">
							{tr(loc, 'Образ', 'Image')}: {c.image || '—'}
						</div>
						{#if prevAvailable.available}
							<div class="container-termination">
								{tr(loc, 'Последнее завершение', 'Last termination')}: {prevAvailable.reason} · exit {prevAvailable.exitCode ?? tr(loc, 'не указан', 'not reported')}{#if prevAvailable.finishedAt}{' · '}<span class="tabular-num">{formatDate(prevAvailable.finishedAt, loc)}</span>{/if}
							</div>
						{/if}
						<div class="container-meta">
							<span>Ready: {typeof cs?.ready === 'boolean' ? (cs.ready ? tr(loc, 'Да', 'Yes') : tr(loc, 'Нет', 'No')) : '—'}</span>
							<span>{tr(loc, 'Перезапусков', 'Restarts')}: {cs?.restartCount ?? '—'}</span>
							{#if onOpenLogs}
								<button type="button" class="hdr-btn" disabled={!available.available} title={available.reason || tr(loc, `Текущие логи ${c.name}`, `Current logs ${c.name}`)} onclick={() => onOpenLogs?.(c.name)}>{tr(loc, 'Логи', 'Logs')}</button>
								{#if prevAvailable.available}
									<button type="button" class="hdr-btn" title={tr(loc, `Предыдущие логи ${c.name}: ${prevAvailable.reason}`, `Previous logs ${c.name}: ${prevAvailable.reason}`)} onclick={() => onOpenLogs?.(c.name, 'previous')}>{tr(loc, 'Предыдущие логи', 'Previous logs')}</button>
								{/if}
							{/if}
							{#if c.ports && c.ports.length > 0}
								<span class="container-ports">{tr(loc, 'Порты', 'Ports')}: {c.ports.map((p: any) => `${p.containerPort}/${p.protocol || 'TCP'}`).join(', ')}</span>
							{/if}
						</div>
					</div>
				{/each}
			</div>
		</section>
	{/if}

	{#snippet metadataTable()}
		<table class="kv-table">
			<tbody>
				<tr>
					<td class="kv-key">{tr(loc, 'Имя', 'Name')}</td>
					<td class="kv-val">{resource.metadata.name}</td>
				</tr>
				{#if resource.metadata.namespace}
					<tr>
						<td class="kv-key">Namespace</td>
						<td class="kv-val">{resource.metadata.namespace}</td>
					</tr>
				{/if}
				<tr>
					<td class="kv-key">UID</td>
					<td class="kv-val">{resource.metadata.uid || '—'}</td>
				</tr>
				<tr>
					<td class="kv-key">{tr(loc, 'Создан', 'Created')}</td>
					<td class="kv-val">
						{formatDate(resource.metadata.creationTimestamp, loc)} ({formatAge(resource.metadata.creationTimestamp)})
					</td>
				</tr>
				{#if resource.metadata.resourceVersion}
					<tr>
						<td class="kv-key">Resource Version</td>
						<td class="kv-val">{resource.metadata.resourceVersion}</td>
					</tr>
				{/if}
				{#if podSpec.nodeName}
					<tr>
						<td class="kv-key">Node</td>
						<td class="kv-val">
							<a
								href={`/c/${encodeURIComponent(clusterId)}/resources/nodes/_cluster/${encodeURIComponent(podSpec.nodeName)}`}
								class="detail-sub-link"
							>
								{podSpec.nodeName}
							</a>
						</td>
					</tr>
				{/if}
				{#if ownerRefs.length > 0}
					<tr>
						<td class="kv-key">Owner References</td>
						<td class="kv-val">
							<div style="display:flex; flex-direction:column; gap:4px;">
								{#each ownerRefs as ref}
									{@const ownerPath = resourceReferencePath(clusterId, ref, resource.metadata.namespace)}
									<div class="owner-ref-item">
										<span class="k8s-tag k8s-tag-muted">{ref.kind}</span>
										{#if ownerPath}
											<a class="detail-sub-link" href={ownerPath}>{ref.name}</a>
										{:else}
											<span style="font-weight: 500;">{ref.name}</span>
										{/if}
									</div>
								{/each}
							</div>
						</td>
					</tr>
				{/if}
				{#if resource.metadata.labels && Object.keys(resource.metadata.labels).length > 0}
					<tr>
						<td class="kv-key">Labels</td>
						<td class="kv-val">
							<div class="label-tags-wrap">
								{#each Object.entries(resource.metadata.labels) as [k, v]}
									<span class="k8s-tag">{k}={v}</span>
								{/each}
							</div>
						</td>
					</tr>
				{/if}
				{#if kind !== 'secrets' && resource.metadata.annotations && Object.keys(resource.metadata.annotations).length > 0}
					<tr>
						<td class="kv-key">Annotations</td>
						<td class="kv-val">
							<div class="label-tags-wrap">
								{#each Object.entries(resource.metadata.annotations) as [k, v]}
									<span class="k8s-tag">{k}: {v}</span>
								{/each}
							</div>
						</td>
					</tr>
				{/if}
			</tbody>
		</table>
	{/snippet}
	{#snippet workloadReplicasSection()}
		<section class="detail-section">
			<div class="section-title">{tr(loc, 'Состояние реплик', 'Replica status')}</div>
			<table class="kv-table">
				<tbody>
					<tr>
						<td class="kv-key">{tr(loc, 'Желаемое число (Replicas)', 'Desired (Replicas)')}</td>
						<td class="kv-val">{spec.replicas ?? status.desiredNumberScheduled ?? 1}</td>
					</tr>
					<tr>
						<td class="kv-key">{tr(loc, 'Готовых (Ready)', 'Ready')}</td>
						<td class="kv-val">{status.readyReplicas ?? status.numberReady ?? 0}</td>
					</tr>
					<tr>
						<td class="kv-key">{tr(loc, 'Обновлённых (Up-to-date)', 'Up-to-date')}</td>
						<td class="kv-val">{status.updatedReplicas ?? status.updatedNumberScheduled ?? 0}</td>
					</tr>
					<tr>
						<td class="kv-key">{tr(loc, 'Доступных (Available)', 'Available')}</td>
						<td class="kv-val">{status.availableReplicas ?? status.numberAvailable ?? 0}</td>
					</tr>
				</tbody>
			</table>
		</section>
	{/snippet}

	{#if kind === 'deployments'}
		<DeploymentRelations {clusterId} deployment={resource} />
		{@render workloadReplicasSection()}
	{/if}
	{#if kind === 'services' || kind === 'ingresses'}
		{#key JSON.stringify([clusterId, kind, resource.metadata.namespace, resource.metadata.name, resource.metadata.uid, resource.spec?.type, resource.spec?.selector])}
			<NetworkRelations {clusterId} {resource} {kind} />
		{/key}
	{/if}

	{#if kind === 'pods'}
		<details class="detail-section pod-observations pod-metadata-details">
			<summary>{tr(loc, 'Метаданные', 'Metadata')}</summary>
			{@render metadataTable()}
		</details>
	{:else}
		<section class="detail-section">
			<div class="section-title">{tr(loc, 'Метаданные', 'Metadata')}</div>
			{@render metadataTable()}
		</section>
	{/if}

	{#if kind === 'pods' && resource.metadata.uid && resource.metadata.namespace}
		{#key JSON.stringify([clusterId, kind, resource.metadata.namespace, resource.metadata.name, resource.metadata.uid])}
			<ResourceMetrics {clusterId} {kind} {resource} />
		{/key}
	{/if}

	<!-- POD SPECIFIC: Conditions & Volumes -->
	{#if kind === 'pods'}
		{#if podConditions.length > 0}
			<section class="detail-section">
				<div class="section-title">{tr(loc, 'Условия Pod', 'Pod Conditions')}</div>
				<table class="kv-table">
					<tbody>
						{#each podConditions as cond}
							<tr>
								<td class="kv-key">{cond.type}</td>
								<td class="kv-val">
									<span class={podStatus.phase === 'Succeeded' || !['Ready', 'ContainersReady', 'Initialized', 'PodScheduled', 'PodReadyToStartContainers'].includes(cond.type) ? 'status-muted' : cond.status === 'True' ? 'status-running' : 'status-warn'} style="font-weight: 500;">
										{cond.status || 'Unknown'}
									</span>
									{#if cond.reason}
										<span class="cond-reason">({cond.reason})</span>
									{/if}
									{#if cond.message && !observations.some(o => o.source === `status.conditions[type=${cond.type}]`)}
										<div class="cond-message">{cond.message}</div>
									{/if}
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</section>
		{/if}

		{#if podVolumes.length > 0}
			<section class="detail-section">
				<div class="section-title">Volumes ({podVolumes.length})</div>
				<table class="kv-table">
					<tbody>
						{#each podVolumes as vol}
							<tr>
								<td class="kv-key">{vol.name}</td>
								<td class="kv-val">
									{#if vol.persistentVolumeClaim}
										<span class="k8s-tag">PVC: {vol.persistentVolumeClaim.claimName}</span>
									{:else if vol.configMap}
										<span class="k8s-tag">ConfigMap: {vol.configMap.name}</span>
									{:else if vol.secret}
										<span class="k8s-tag">Secret: {vol.secret.secretName}</span>
									{:else if vol.emptyDir}
										<span class="k8s-tag">emptyDir</span>
									{:else}
										<span class="k8s-tag">other</span>
									{/if}
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</section>
		{/if}
	{/if}

	<!-- SECRET SPECIFIC: SecretViewer component -->
	{#if kind === 'secrets'}
		<SecretViewer
			{clusterId}
			secret={resource}
			{onRefreshNeeded}
		/>
	{/if}

	<!-- CONFIGMAP SPECIFIC: Data keys -->
	{#if kind === 'configmaps'}
		{@const dataKeys = Object.keys((resource as any).data || {})}
		{@const binaryKeys = Object.keys((resource as any).binaryData || {})}
		<section class="detail-section">
			<div class="section-title">{tr(loc, 'Данные', 'Data')} ({dataKeys.length + binaryKeys.length} {pluralizeLocale(loc, dataKeys.length + binaryKeys.length, ['ключ', 'ключа', 'ключей'], ['key', 'keys'])})</div>
			<div style="display:flex; flex-direction:column;">
				{#each dataKeys as k}
					{@const val = (resource as any).data[k]}
					<div style="padding: 10px 14px; border-bottom: 1px solid var(--border-subtle);">
						<div style="font-weight:600; color:var(--text-bright); font-family:var(--font-mono); margin-bottom:4px;">
							{k} ({val?.length || 0} bytes)
						</div>
						<pre class="yaml-pre" style="max-height: 200px; padding: 8px;">{val}</pre>
					</div>
				{/each}
				{#each binaryKeys as bk}
					<div style="padding: 10px 14px; border-bottom: 1px solid var(--border-subtle);">
						<span class="secret-key-name">{bk}</span>
						<span class="k8s-tag k8s-tag-muted" style="margin-left: 8px;">binaryData</span>
					</div>
				{/each}
			</div>
		</section>
	{/if}

	<!-- SERVICE SPECIFIC -->
	{#if kind === 'services'}
		<section class="detail-section">
			<div class="section-title">{tr(loc, 'Спецификация Service', 'Service specification')}</div>
			<table class="kv-table">
				<tbody>
					<tr>
						<td class="kv-key">{tr(loc, 'Тип', 'Type')}</td>
						<td class="kv-val">{spec.type || 'ClusterIP'}</td>
					</tr>
					<tr>
						<td class="kv-key">Cluster IP</td>
						<td class="kv-val">{spec.clusterIP || 'None'}</td>
					</tr>
					{#if spec.sessionAffinity}
						<tr>
							<td class="kv-key">Session Affinity</td>
							<td class="kv-val">{spec.sessionAffinity}</td>
						</tr>
					{/if}
					{#if spec.selector}
						<tr>
							<td class="kv-key">Selector</td>
							<td class="kv-val">
								<div class="label-tags-wrap">
									{#each Object.entries(spec.selector) as [k, v]}
										<span class="k8s-tag">{k}={v}</span>
									{/each}
								</div>
							</td>
						</tr>
					{/if}
				</tbody>
			</table>
		</section>
	{/if}

	<!-- WORKLOAD REPLICAS (Deployment renders replicas + relations above metadata) -->
	{#if kind === 'replicasets' || kind === 'statefulsets' || kind === 'daemonsets'}
		{@render workloadReplicasSection()}
	{/if}

	<!-- NODE SPECIFIC -->
	{#if kind === 'nodes'}
		<section class="detail-section">
			<div class="section-title">{tr(loc, 'Сведения об узле', 'Node info')}</div>
			<table class="kv-table">
				<tbody>
					<tr>
						<td class="kv-key">Kubelet Version</td>
						<td class="kv-val">{nodeInfo.kubeletVersion || '—'}</td>
					</tr>
					<tr>
						<td class="kv-key">OS / Architecture</td>
						<td class="kv-val">
							{nodeInfo.operatingSystem || nodeInfo.architecture
								? `${nodeInfo.operatingSystem || '—'} / ${nodeInfo.architecture || '—'}`
								: '—'}
						</td>
					</tr>
					<tr>
						<td class="kv-key">OS Image</td>
						<td class="kv-val">{nodeInfo.osImage || '—'}</td>
					</tr>
					<tr>
						<td class="kv-key">Kernel Version</td>
						<td class="kv-val">{nodeInfo.kernelVersion || '—'}</td>
					</tr>
					<tr>
						<td class="kv-key">Container Runtime</td>
						<td class="kv-val">{nodeInfo.containerRuntimeVersion || '—'}</td>
					</tr>
				</tbody>
			</table>
		</section>

		{#if nodeAddresses.length > 0}
			<section class="detail-section">
				<div class="section-title">{tr(loc, 'Сетевые адреса', 'Network addresses')}</div>
				<table class="kv-table">
					<tbody>
						{#each nodeAddresses as addr}
							<tr>
								<td class="kv-key">{addr.type}</td>
								<td class="kv-val">{addr.address}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</section>
		{/if}
	{/if}
</div>

<style>
	/* The parent scrolls; sections must not shrink and clip evidence. */
	.overview-scroll > .detail-section {
		flex-shrink: 0;
	}

	.overview-console {
		padding: 16px 16px 24px;
		gap: 16px;
	}

	.overview-console > .detail-section {
		background: transparent;
		border: 0;
		border-radius: 0;
		overflow: visible;
	}

	.overview-console > .detail-section:not(:last-child) {
		padding-bottom: 12px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.overview-console > .detail-section.pod-diagnosis-problem {
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-left: 3px solid var(--status-warn);
		border-radius: var(--radius-sm);
		padding-bottom: 0;
		overflow: hidden;
	}

	.overview-console > .detail-section.pod-diagnosis-error {
		border-left-color: var(--status-error);
	}

	.overview-console :global(.section-title) {
		padding: 0 0 8px 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
		text-transform: none;
		letter-spacing: normal;
		background: transparent;
		border-bottom: 1px solid var(--border-subtle);
	}

	.overview-console :global(.kv-table td) {
		padding: 7px 0;
	}

	.overview-console :global(.kv-table td.kv-key) {
		padding-right: 16px;
	}

	.overview-console .hdr-btn:disabled {
		opacity: 0.45;
		cursor: not-allowed;
	}

	.overview-console .hdr-btn:disabled:hover {
		background: var(--bg-card);
		color: var(--text);
	}

	.pod-fact-strip {
		display: flex;
		flex-wrap: wrap;
		gap: 8px 24px;
		margin: 0;
		padding: 8px 16px;
		border-top: 1px solid var(--border-subtle);
	}

	.overview-console .pod-diagnosis:not(.pod-diagnosis-problem) .pod-obs-row {
		padding: 0 0 10px 0;
	}

	.overview-console .pod-diagnosis:not(.pod-diagnosis-problem) .pod-fact-strip {
		padding: 8px 0;
	}

	.overview-console .pod-diagnosis:not(.pod-diagnosis-problem) .pod-observations summary {
		padding: 8px 0 0;
	}

	.overview-console .pod-diagnosis:not(.pod-diagnosis-problem) .pod-observations .pod-obs-row {
		padding: 10px 0 0;
		border-top: 1px solid var(--border-subtle);
	}

	.pod-fact-item {
		display: flex;
		align-items: baseline;
		gap: 8px;
	}

	.pod-fact-item dt {
		color: var(--text-muted);
	}

	.pod-fact-item dd {
		margin: 0;
		font-weight: 500;
	}

	.pod-observations {
		border-top: 1px solid var(--border-subtle);
	}

	.pod-observations summary {
		padding: 8px 16px;
		color: var(--text-muted);
		cursor: pointer;
	}

	.overview-console > details.pod-metadata-details {
		border-top: 0;
	}

	.overview-console > details.pod-metadata-details summary {
		padding: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.overview-console > details.pod-metadata-details[open] summary {
		padding-bottom: 8px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.pod-diagnosis-problem .pod-observations .pod-obs-row {
		border-top: 1px solid var(--border-subtle);
	}

	.pod-obs-row {
		padding: 12px 16px;
		overflow-wrap: anywhere;
	}

	.pod-obs-row h2 {
		margin: 0;
		font-size: 14px;
		font-weight: 600;
	}

	.pod-obs-actions {
		display: flex;
		gap: 8px;
		align-items: center;
		flex-wrap: wrap;
		margin-top: 12px;
	}

	.pod-obs-actions .hdr-btn {
		max-width: 100%;
		height: auto;
		min-height: 28px;
		white-space: normal;
		overflow-wrap: anywhere;
	}

	.pod-obs-note {
		font-size: 12px;
		color: var(--text-muted);
	}

	.pod-obs-message {
		white-space: pre-wrap;
		margin: 4px 0 0;
		color: var(--text);
	}

	.pod-obs-termination {
		font-size: 12px;
		color: var(--text-muted);
	}

	.pod-obs-source {
		display: block;
		font-size: 12px;
		color: var(--text-muted);
		font-family: var(--font-mono);
		margin-top: 4px;
	}

	.container-list {
		display: flex;
		flex-direction: column;
	}

	.container-row {
		padding: 12px 0;
		border-bottom: 1px solid var(--border-subtle);
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.container-row:last-child {
		border-bottom: 0;
		padding-bottom: 0;
	}

	.container-head {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}

	.container-name {
		font-family: var(--font-mono);
		overflow-wrap: anywhere;
		font-weight: 600;
		color: var(--text-bright);
		font-size: 13px;
	}

	.container-state {
		overflow-wrap: anywhere;
		font-size: 12px;
		font-weight: 500;
	}

	.container-image {
		font-size: 12px;
		color: var(--text-muted);
		font-family: var(--font-mono);
		overflow-wrap: anywhere;
	}

	.container-termination {
		font-size: 12px;
		color: var(--text);
	}

	.container-meta {
		display: flex;
		gap: 6px 12px;
		align-items: center;
		flex-wrap: wrap;
		font-size: 11.5px;
		color: var(--text-dim);
	}

	.container-ports {
		font-family: var(--font-mono);
	}

	.cond-reason {
		color: var(--text-dim);
		margin-left: 8px;
	}

	.cond-message {
		font-size: 11px;
		color: var(--text-muted);
		margin-top: 2px;
	}

	.status-running {
		color: var(--status-running);
	}

	.status-error {
		color: var(--status-error);
	}

	.status-warn {
		color: var(--status-warn);
	}
</style>
