<script lang="ts">
	import { onMount } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { ingressRelations, loadServiceRelations, serviceEndpointLabel, serviceSelector } from '../../resources/networkRelations';
	import { resourceReferencePath } from '../../resources/resourceLinks';
	import { localeStore, tr } from '../../i18n';

	let { clusterId, resource, kind }: {
		clusterId: string;
		resource: RawResource;
		kind: 'services' | 'ingresses';
	} = $props();
	let loc = $derived($localeStore);

	let externalName = $derived(resource.spec?.type === 'ExternalName');
	let selector = $derived(serviceSelector(resource));
	let rows = $derived(kind === 'ingresses' ? ingressRelations(clusterId, resource) : []);
	let result = $state<Awaited<ReturnType<typeof loadServiceRelations>>>();
	let pending = $state(false);
	let failed = $state(false);
	let controller: AbortController | undefined;

	async function refresh() {
		controller?.abort();
		const request = new AbortController();
		controller = request;
		pending = true;
		failed = false;
		result = undefined;
		try {
			const next = await loadServiceRelations(clusterId, resource, request.signal, loc);
			if (!request.signal.aborted) result = next;
		} catch {
			if (!request.signal.aborted) failed = true;
		} finally {
			if (!request.signal.aborted) pending = false;
		}
	}

	onMount(() => {
		if (kind === 'services' && selector.length) void refresh();
		return () => controller?.abort();
	});
</script>

<section class="detail-section network-relations" aria-label={kind === 'services' ? tr(loc, 'Pods и endpoints', 'Pods & endpoints') : tr(loc, 'Backend Ingress', 'Ingress backends')}>
	<div class="section-title">
		{kind === 'services' ? tr(loc, 'Pods и endpoints', 'Pods & endpoints') : tr(loc, 'Backend Ingress', 'Ingress backends')}
		{#if kind === 'services' && selector.length && resource.metadata.uid && resource.metadata.namespace}
			<button class="hdr-btn hdr-btn-quiet relations-refresh" type="button" disabled={pending} onclick={refresh}>{tr(loc, 'Обновить', 'Refresh')}</button>
		{/if}
	</div>

	{#if kind === 'ingresses'}
		{#if rows.length}
			<table class="relations-table" aria-label={tr(loc, 'Объявленные backend Ingress', 'Declared Ingress backends')}>
				<thead><tr><th scope="col">{tr(loc, 'Host и path', 'Host & path')}</th><th scope="col">{tr(loc, 'Объявленный backend', 'Declared backend')}</th><th scope="col">{tr(loc, 'Порт', 'Port')}</th></tr></thead>
				<tbody>
					{#each rows as row}
						<tr>
							<td>
								{#if row.defaultBackend}
									{tr(loc, 'По умолчанию', 'Default backend')}
								{:else}
									<span class="mono">{row.host || tr(loc, 'Любой host', 'Any host')}</span>
									{#if row.path}<span class="mono">{row.path}</span>{/if}
									{#if row.pathType}<small>{row.pathType}</small>{/if}
								{/if}
							</td>
							<td>
								{#if row.href}
									<a class="detail-sub-link mono" href={row.href}>{row.backend}</a>
								{:else}
									<span class="mono">{row.backend || tr(loc, 'Не указан', 'Not specified')}</span>
								{/if}
							</td>
							<td class="mono">{row.port || '—'}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		{:else}
			<p class="notice-line">{tr(loc, 'В Ingress не объявлены backend-ссылки.', 'No backend references declared in Ingress.')}</p>
		{/if}
	{:else if externalName}
		<p class="notice-line">ExternalName{#if typeof resource.spec?.externalName === 'string'} · <span class="mono">{resource.spec.externalName}</span>{/if}. {tr(loc, 'Service не выбирает Pods.', 'Service does not select Pods.')}</p>
	{:else if !selector.length}
		<p class="notice-line">{tr(loc, 'У Service нет selector. Вручную заданные endpoints здесь не сопоставляются с Pods.', 'Service has no selector. Manually configured endpoints are not matched to Pods here.')}</p>
	{:else if pending}
		<p class="notice-line" role="status">{tr(loc, 'Загрузка Pods и endpoints…', 'Loading Pods and endpoints…')}</p>
	{:else if failed}
		<p class="notice-line" role="status">{tr(loc, 'Не удалось загрузить связи этого Service.', 'Failed to load relations for this Service.')}</p>
	{:else if result}
		{#if result.podsError}<p class="notice-line" role="status">{result.podsError}</p>{/if}
		{#if result.endpointError}<p class="notice-line" role="status">{result.endpointError}</p>{/if}
		{#if result.podsIncomplete}<p class="notice-line" role="status">{tr(loc, 'Загружена только часть списка Pods.', 'Only part of the Pods list was loaded.')}</p>{/if}
		{#if result.endpoints?.truncated}<p class="notice-line" role="status">{tr(loc, 'Выборка EndpointSlice неполна. Готовность endpoints неизвестна.', 'EndpointSlice selection is incomplete. Endpoint readiness is unknown.')}</p>{/if}
		{#if result.endpoints?.publishNotReadyAddresses}
			<p class="notice-line">{tr(loc, 'Service публикует endpoints даже для неготовых Pods.', 'Service publishes endpoints even for unready Pods.')}</p>
		{/if}
		{#if result.pods.length}
			<table class="relations-table" aria-label={tr(loc, 'Pods, выбранные selector Service', 'Pods selected by Service selector')}>
				<thead><tr><th scope="col">{tr(loc, 'Pod по selector', 'Pod by selector')}</th><th scope="col">EndpointSlice</th></tr></thead>
				<tbody>
					{#each result.pods as pod (pod.metadata.uid ?? pod.metadata.name)}
						{@const endpoint = serviceEndpointLabel(result.endpoints, pod.metadata.uid, loc)}
						{@const href = resourceReferencePath(clusterId, { apiVersion: 'v1', kind: 'Pod', name: pod.metadata.name }, pod.metadata.namespace)}
						<tr>
							<td>{#if href}<a class="detail-sub-link mono" {href}>{pod.metadata.name}</a>{:else}<span class="mono">{pod.metadata.name}</span>{/if}</td>
							<td><span class={`resource-status-value ${endpoint.tone}`}>{endpoint.text}</span></td>
						</tr>
					{/each}
				</tbody>
			</table>
		{:else if !result.podsError}
			<p class="notice-line">
				{result.podsIncomplete
					? tr(loc, 'В загруженной части нет Pods по selector.', 'No Pods matching the selector in the loaded subset.')
					: tr(loc, 'Selector не совпадает ни с одним Pod.', 'Selector does not match any Pod.')}
			</p>
		{/if}
	{/if}
</section>

<style>
	.network-relations { flex-shrink: 0; }
	.relations-refresh { height: 24px; text-transform: none; letter-spacing: normal; }
	.notice-line { padding: 8px 14px; color: var(--text-muted); overflow-wrap: anywhere; }
	.relations-table { width: 100%; table-layout: fixed; border-collapse: collapse; text-align: left; }
	.relations-table th, .relations-table td {
		padding: 8px 14px;
		border-bottom: 1px solid var(--border-subtle);
		font-size: 12px;
		overflow-wrap: anywhere;
		vertical-align: top;
	}
	.relations-table th { font-weight: 500; color: var(--text-muted); }
	.relations-table tbody tr:last-child td { border-bottom: 0; }
	.relations-table th:first-child { width: 48%; }
	.relations-table th:nth-last-child(1):nth-child(3) { width: 20%; }
	.relations-table small { display: block; color: var(--text-muted); font-size: 11px; }
	.mono { font-family: var(--font-mono); }
	.mono + .mono { margin-inline-start: 4px; }
	.relations-table a { display: inline-block; max-width: 100%; }
</style>
