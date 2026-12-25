<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, RefreshCw } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		getMaintenance,
		isValidNodeName,
		MAINTENANCE_SOURCE_KEYS,
		type MaintenanceSnapshot
	} from '$lib/api/maintenance';
	import { reliabilityErrorMessage, type ReliabilitySource } from '$lib/api/resilience';
	import type { ResourceKind } from '$lib/api/types';
	import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '$lib/stores/clusters';
	import { localeStore, t, tr } from '$lib/i18n';

	interface Props {
		clusterId: string;
		node: string;
	}

	let { clusterId, node }: Props = $props();
	let loc = $derived($localeStore);

	let trimmedNode = $derived(node.trim());
	let hasValidNode = $derived(isValidNodeName(trimmedNode));
	let scopeKey = $derived(JSON.stringify([clusterId, trimmedNode]));

	let snapshot = $state<MaintenanceSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(
		rawError ? reliabilityErrorMessage(rawError, { ru: 'проверка узла', en: 'maintenance check' }, loc) : ''
	);
	let nodeNames = $state<string[]>([]);
	let manualNode = $state('');
	let manualNodeError = $state('');

	let reqController: AbortController | null = null;
	let reqGen = 0;
	let nodeListCtrl: AbortController | null = null;
	let nodeListGen = 0;
	let loadedNodesClusterId = '';
	let loadedScopeKey = '';
	let unmounted = false;

	const OWNER_MAP: Record<string, ResourceKind> = {
		Deployment: 'deployments',
		StatefulSet: 'statefulsets',
		ReplicaSet: 'replicasets',
		DaemonSet: 'daemonsets',
		Job: 'jobs',
		CronJob: 'cronjobs',
		Pod: 'pods'
	};

	let degraded = $derived.by(() => {
		if (!snapshot) return [];
		return MAINTENANCE_SOURCE_KEYS.filter((k) => snapshot!.sources[k] !== 'ok').map((k) => ({
			key: k,
			status: snapshot!.sources[k]
		}));
	});

	function ownerHref(ns: string, kind: string, name: string, replicas: number | null): string | null {
		// When replicas is unknown for a non-Pod owner, controller UID is unverified; avoid linking a possibly recreated object.
		if (kind !== 'Pod' && replicas === null) return null;
		const mapped = OWNER_MAP[kind];
		if (!mapped || !name) return null;
		return `/c/${encodeURIComponent(clusterId)}/resources/${mapped}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`;
	}

	function sourceStatusLabel(status: ReliabilitySource): string {
		if (status === 'forbidden') return tr(loc, 'нет прав', 'forbidden');
		if (status === 'unavailable') return tr(loc, 'недоступно', 'unavailable');
		if (status === 'limit') return tr(loc, 'лимит', 'limit');
		return 'ok';
	}

	function formatTime(ms: number): string {
		if (!Number.isFinite(ms) || ms <= 0) return '—';
		try {
			return new Date(ms).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit',
				hour12: false
			});
		} catch {
			return '—';
		}
	}

	function abortFetch() {
		reqGen += 1;
		reqController?.abort();
		reqController = null;
		loading = false;
	}

	async function loadNodeList(cId: string) {
		const gen = ++nodeListGen;
		nodeListCtrl?.abort();
		const ac = new AbortController();
		nodeListCtrl = ac;
		try {
			const res = await api.getAllResources(cId, 'nodes', '_cluster', ac.signal);
			if (unmounted || gen !== nodeListGen || ac.signal.aborted) return;
			nodeNames = Array.from(
				new Set(res.items.map((i) => i.metadata?.name?.trim() || '').filter(Boolean))
			).sort((a, b) => a.localeCompare(b));
		} catch {
			if (unmounted || gen !== nodeListGen || ac.signal.aborted) return;
			nodeNames = [];
		} finally {
			if (nodeListCtrl === ac) nodeListCtrl = null;
		}
	}

	async function fetchData(cId: string, nodeName: string, expectedScope: string) {
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;
		try {
			const data = await getMaintenance(cId, nodeName, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			snapshot = data;
		} catch (err) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (err instanceof ApiClientError && (err.status === 401 || err.status === 403)) {
				snapshot = null;
			}
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function navigateNode(nextNode: string) {
		if (!clusterId || !isValidNodeName(nextNode)) {
			manualNodeError = tr(loc, 'Введите корректное имя узла.', 'Enter a valid node name.');
			return;
		}
		manualNodeError = '';
		void goto(`/c/${encodeURIComponent(clusterId)}/maintenance?node=${encodeURIComponent(nextNode)}`, {
			replace: false,
			reset: false
		});
	}

	function refresh() {
		if (!clusterId || !hasValidNode || loading) return;
		void fetchData(clusterId, trimmedNode, scopeKey);
	}

	$effect(() => {
		const currentScope = scopeKey;
		const cId = clusterId;
		const n = trimmedNode;
		const valid = hasValidNode;

		activeClusterId.set(cId || null);
		isCurrentResourceClusterScoped.set(true);
		activeResourceCount.set(null);

		if (cId !== loadedNodesClusterId) {
			loadedNodesClusterId = cId;
			nodeNames = [];
			if (cId) void loadNodeList(cId);
		}

		if (currentScope === loadedScopeKey) return;
		loadedScopeKey = currentScope;

		abortFetch();
		snapshot = null;
		rawError = null;
		manualNodeError = '';
		if (!valid) {
			manualNode = untrack(() => n);
			return;
		}
		void fetchData(cId, n, currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
		nodeListGen += 1;
		nodeListCtrl?.abort();
		nodeListCtrl = null;
	});
</script>

<div class="clusters-scroll mt-page">
	<header class="page-header-row mt-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Обслуживание узла', 'Node maintenance')}</h1>
			{#if hasValidNode}
				<a href={`/c/${encodeURIComponent(clusterId)}/resources/nodes/_cluster/${encodeURIComponent(trimmedNode)}`} class="mt-link mono">{trimmedNode}</a>
			{/if}
			{#if snapshot}<span class="muted tabular-num">{formatTime(snapshot.asOf)}</span>{/if}
		</div>
		<button type="button" class="hdr-btn hdr-btn-quiet" disabled={loading || !hasValidNode} aria-label={tr(loc, 'Обновить данные узла', 'Refresh node maintenance')} onclick={refresh}>
			<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
			<span>{t(loc, 'refresh')}</span>
		</button>
	</header>

	<p class="muted mt-note">
		{tr(
			loc,
			'Только просмотр перед работами (без drain и cordon). Сведения о PDB и локальных томах не гарантируют безопасное вытеснение Pod.',
			'Read-only pre-maintenance view (no drain or cordon). PDB and local volume facts do not guarantee safe eviction.'
		)}
	</p>

	{#if !hasValidNode}
		<section class="mt-picker">
			<h2 class="mt-section-title">{tr(loc, 'Выберите узел', 'Select a node')}</h2>
			<form class="mt-form" onsubmit={(e) => { e.preventDefault(); navigateNode(manualNode.trim()); }}>
				<input type="text" class="mt-input mono" list="maintenance-node-list" bind:value={manualNode} placeholder="node-worker-1" aria-label={tr(loc, 'Имя узла', 'Node name')} />
				<datalist id="maintenance-node-list">
					{#each nodeNames as item (item)}<option value={item}></option>{/each}
				</datalist>
				<button type="submit" class="btn btn-sm">{tr(loc, 'Открыть', 'Open')}</button>
			</form>
			{#if manualNodeError}<p class="tone-error mt-note" role="alert">{manualNodeError}</p>{/if}
		</section>
	{:else if loading && !snapshot}
		<div class="empty-state" role="status"><div class="loading-spinner"></div><p class="empty-state-desc">{tr(loc, 'Загрузка…', 'Loading…')}</p></div>
	{:else if errorMessage && !snapshot}
		<div class="mt-notice mt-notice-error" role="alert"><p>{errorMessage}</p><button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button></div>
	{:else if snapshot}
		{#if errorMessage}<div class="mt-notice mt-notice-error" role="alert">{errorMessage}</div>{/if}
		{#if degraded.length > 0}
			<div class="mt-notice mt-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>{tr(loc, 'Неполные источники:', 'Incomplete sources:')} {degraded.map((d) => `${d.key} (${sourceStatusLabel(d.status)})`).join(', ')}.</span>
			</div>
		{/if}

		{#if snapshot.pods.length === 0}
			<div class="mt-empty" role="status">
				{#if snapshot.sources.pods !== 'ok'}
					<p class="mt-section-title">{tr(loc, 'Не удалось проверить Pod на узле', 'Unable to inspect Pods on node')}</p>
				{:else}
					<p class="mt-section-title">{tr(loc, 'Pod на узле не найдены', 'No Pods observed on this node')}</p>
				{/if}
			</div>
		{:else}
			<div class="mt-table-wrap">
				<table class="res-table mt-table">
					<thead>
						<tr>
							<th scope="col">Pod</th>
							<th scope="col">Namespace</th>
							<th scope="col">{tr(loc, 'Владелец', 'Owner')}</th>
							<th scope="col">{tr(loc, 'Реплики', 'Replicas')}</th>
							<th scope="col">PDB</th>
							<th scope="col">{tr(loc, 'Локальные тома', 'Local volumes')}</th>
						</tr>
					</thead>
					<tbody>
						{#each snapshot.pods as p (`${p.namespace}:${p.name}`)}
							{@const oHref = ownerHref(p.namespace, p.ownerKind, p.ownerName, p.replicas)}
							<tr>
								<td class="mono">
									<a href={`/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(p.namespace)}/${encodeURIComponent(p.name)}`} class="mt-link">{p.name}</a>
								</td>
								<td class="mono muted">{p.namespace}</td>
								<td class="mono">
									{#if p.ownerKind || p.ownerName}
										<span class="mt-kind">{p.ownerKind}</span>
										{#if oHref}
											<a href={oHref} class="mt-link">{p.ownerName}</a>
										{:else}
											{p.ownerName}
										{/if}
									{:else}
										<span class="muted">—</span>
									{/if}
								</td>
								<td class="mono tabular-num" class:muted={p.replicas === null}>
									{p.replicas === null ? tr(loc, 'неизв.', 'unknown') : p.replicas}
								</td>
								<td class="mono">
									{#if snapshot.sources.pdbs !== 'ok'}
										<span class="tone-warn">{sourceStatusLabel(snapshot.sources.pdbs)}</span>
									{:else if p.pdbs.length === 0}
										<span class="muted">—</span>
									{:else}
										<ul class="mt-sublist">
											{#each p.pdbs as pdb (pdb.name)}
												<li>
													<span>{pdb.name}</span>:
													<span class:tone-error={pdb.disruptionsAllowed === 0} class:tone-warn={pdb.disruptionsAllowed === null}>
														{pdb.disruptionsAllowed === null ? tr(loc, 'устар./неизв.', 'stale/unknown') : pdb.disruptionsAllowed}
													</span>
												</li>
											{/each}
										</ul>
									{/if}
								</td>
								<td class="mono">
									{#if p.localVolumes.length > 0}
										<div class="tone-warn">{p.localVolumes.join(', ')}</div>
									{/if}
									{#if p.storageUnknown}
										<div class="tone-warn">{tr(loc, 'хранилище не подтверждено', 'storage unknown')}</div>
									{:else if p.localVolumes.length === 0}
										<span class="muted">—</span>
									{/if}
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	{/if}
</div>

<style>
	.mt-page { padding: 14px 16px 28px; gap: 12px; }
	.mt-header { padding-bottom: 10px; border-bottom: 1px solid var(--border); }
	.mt-note { margin: 0; font-size: 12px; line-height: 1.4; }
	.mt-notice { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; padding: 5px 0 5px 10px; font-size: 12px; border-left: 2px solid var(--border); }
	.mt-notice p { margin: 0; }
	.mt-notice-warn { border-left-color: var(--status-warn); color: var(--status-warn); }
	.mt-notice-error { border-left-color: var(--status-error); color: var(--status-error); }
	.mt-picker { display: flex; flex-direction: column; gap: 8px; max-width: 480px; }
	.mt-form { display: flex; gap: 8px; flex-wrap: wrap; }
	.mt-input { height: 30px; padding: 0 8px; background: var(--bg-card); border: 1px solid var(--border); border-radius: var(--radius-sm); color: var(--text-bright); min-width: 220px; }
	.mt-section-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.mt-empty { padding: 16px 0; border-top: 1px solid var(--border-subtle); }
	.mt-table-wrap { width: 100%; overflow-x: auto; }
	.mt-table { width: 100%; border-collapse: collapse; }
	.mt-table th { position: static; background: transparent; color: var(--text-muted); border-top: 1px solid var(--border); border-bottom: 1px solid var(--border); padding: 6px 8px; text-align: left; font-weight: 500; white-space: nowrap; }
	.mt-table td { padding: 6px 8px; border-bottom: 1px solid var(--border-subtle); vertical-align: top; }
	.mt-kind { font-size: 11px; color: var(--text-dim); margin-right: 4px; }
	.mt-sublist { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 2px; font-size: 11.5px; }
	.mt-link { color: var(--text-bright); text-decoration: none; overflow-wrap: anywhere; }
	.mt-link:hover { text-decoration: underline; }
	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.tone-warn { color: var(--status-warn); }
	.tone-error { color: var(--status-error); }
</style>
