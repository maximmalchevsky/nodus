<script lang="ts">
	import { page } from '$app/state';
	import { untrack } from 'svelte';
	import { api, ApiClientError, request } from '$lib/api/client';
	import type { RawResource } from '$lib/api/types';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '$lib/stores/clusters';
	import { openBottomDeploymentLogsTab, openBottomPodLogsTab } from '$lib/stores/bottomDock';
	import { serviceSelector } from '$lib/resources/networkRelations';
	import { localeStore, tr } from '$lib/i18n';
	import {
		buildTopologyGraph,
		getConnectedSubgraph,
		layoutTopologyNodes,
		type EndpointSliceEvidenceMap,
		type TopologyEdge,
		type TopologyGraph,
		type TopologyLayerStatus,
		type TopologyNode
	} from '$lib/resources/topologyGraph';
	import {
		ExternalLink,
		GitBranch,
		PanelBottomOpen,
		RefreshCw,
		Search,
		ShieldAlert,
		X,
		ZoomIn,
		ZoomOut
	} from '@lucide/svelte';

	const MAX_ENDPOINT_SERVICE_CHECKS = 20;

	let loc = $derived($localeStore);
	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns') || '*');

	let loading = $state(true);
	let graph = $state<TopologyGraph | null>(null);
	let truncatedNotice = $state(false);
	let filterMode = $state<'all' | 'traffic' | 'workloads'>('all');
	let searchQuery = $state('');
	let selectedNodeId = $state<string | null>(null);
	let zoom = $state(1);

	let abortController: AbortController | null = null;
	let requestGen = 0;

	function classifyLayer(err: unknown): Exclude<TopologyLayerStatus, 'partial-forbidden'> {
		if (err instanceof ApiClientError) {
			if (err.status === 403) return 'forbidden';
			if (err.status === 404 || err.code === 'ENDPOINT_SLICES_UNAVAILABLE') return 'unavailable';
		}
		return 'error';
	}

	async function loadTopology() {
		if (!clusterId) return;
		const gen = ++requestGen;
		if (abortController) abortController.abort();
		abortController = new AbortController();
		const signal = abortController.signal;

		loading = true;
		truncatedNotice = false;
		activeClusterId.set(clusterId);
		isCurrentResourceClusterScoped.set(false);
		activeResourceCount.set(null);

		const nsParam = namespace === '*' ? '*' : namespace;

		const [nsRes, ingRes, svcRes, depRes, rsRes, podRes] = await Promise.allSettled([
			api.getAllResources(clusterId, 'namespaces', '_cluster', signal),
			api.getResourcesPage(clusterId, 'ingresses', nsParam, '', signal),
			api.getResourcesPage(clusterId, 'services', nsParam, '', signal),
			api.getResourcesPage(clusterId, 'deployments', nsParam, '', signal),
			api.getResourcesPage(clusterId, 'replicasets', nsParam, '', signal),
			api.getResourcesPage(clusterId, 'pods', nsParam, '', signal)
		]);

		if (gen !== requestGen || signal.aborted) return;

		if (nsRes.status === 'fulfilled') {
			availableNamespacesStore.set(nsRes.value.items.map((n) => n.metadata.name).filter(Boolean));
			namespacesForbiddenStore.set(false);
		} else if (nsRes.reason instanceof ApiClientError && nsRes.reason.status === 403) {
			namespacesForbiddenStore.set(true);
		}

		const ingresses: RawResource[] = ingRes.status === 'fulfilled' ? ingRes.value.items : [];
		const services: RawResource[] = svcRes.status === 'fulfilled' ? svcRes.value.items : [];
		const deployments: RawResource[] = depRes.status === 'fulfilled' ? depRes.value.items : [];
		const replicasets: RawResource[] = rsRes.status === 'fulfilled' ? rsRes.value.items : [];
		const pods: RawResource[] = podRes.status === 'fulfilled' ? podRes.value.items : [];

		for (const pageResult of [ingRes, svcRes, depRes, rsRes, podRes]) {
			if (pageResult.status === 'fulfilled' && pageResult.value.continue) {
				truncatedNotice = true;
			}
		}

		const endpointEvidence: EndpointSliceEvidenceMap = {};
		let endpointLayer: TopologyLayerStatus = services.length > 0 ? 'ok' : svcRes.status === 'fulfilled' ? 'ok' : classifyLayer((svcRes as PromiseRejectedResult).reason);

		const selectorServices = services
			.filter((svc) => svc.metadata.uid && svc.metadata.namespace && serviceSelector(svc).length > 0)
			.slice(0, MAX_ENDPOINT_SERVICE_CHECKS);

		if (services.length > MAX_ENDPOINT_SERVICE_CHECKS) {
			truncatedNotice = true;
		}

		const queue = [...selectorServices];
		let anyForbidden = false;
		let anyUnavailable = false;
		let anyError = false;
		let anyOk = false;

		async function epWorker() {
			while (queue.length > 0 && !signal.aborted) {
				const svc = queue.shift();
				if (!svc || !svc.metadata.namespace || !svc.metadata.uid) break;
				const p = [clusterId, svc.metadata.namespace, svc.metadata.name].map(encodeURIComponent);
				try {
					const ev = await request<{
						pods: Record<string, 'ready' | 'not-ready' | 'terminating' | 'unknown'>;
						truncated: boolean;
					}>(`/api/v1/clusters/${p[0]}/service-endpoints/${p[1]}/${p[2]}?${new URLSearchParams({ uid: svc.metadata.uid })}`, {
						signal
					});
					if (signal.aborted) return;
					anyOk = true;
					if (ev.truncated) truncatedNotice = true;
					endpointEvidence[svc.metadata.uid] = {
						status: 'ok',
						truncated: ev.truncated,
						pods: ev.pods
					};
				} catch (err) {
					if (signal.aborted) return;
					const st = classifyLayer(err);
					if (st === 'forbidden') anyForbidden = true;
					else if (st === 'unavailable') anyUnavailable = true;
					else anyError = true;
					endpointEvidence[svc.metadata.uid] = { status: st };
				}
			}
		}

		if (selectorServices.length > 0) {
			await Promise.all([epWorker(), epWorker(), epWorker(), epWorker()]);
			if (gen !== requestGen || signal.aborted) return;
			if (!anyOk && anyForbidden) endpointLayer = 'forbidden';
			else if (anyForbidden) endpointLayer = 'partial-forbidden';
			else if (!anyOk && anyUnavailable) endpointLayer = 'unavailable';
			else if (anyError || anyUnavailable) endpointLayer = 'error';
		}

		const layerAvailability: TopologyGraph['layerAvailability'] = {
			ingresses: ingRes.status === 'fulfilled' ? 'ok' : classifyLayer(ingRes.reason),
			services: svcRes.status === 'fulfilled' ? 'ok' : classifyLayer(svcRes.reason),
			endpointslices: endpointLayer,
			deployments: depRes.status === 'fulfilled' ? 'ok' : classifyLayer(depRes.reason),
			replicasets: rsRes.status === 'fulfilled' ? 'ok' : classifyLayer(rsRes.reason),
			pods: podRes.status === 'fulfilled' ? 'ok' : classifyLayer(podRes.reason)
		};

		graph = buildTopologyGraph({
			clusterId,
			ingresses,
			services,
			deployments,
			replicasets,
			pods,
			endpointEvidence,
			layerAvailability,
			locale: loc
		});

		if (selectedNodeId && !graph.nodes.some((n) => n.id === selectedNodeId)) {
			selectedNodeId = null;
		}
		loading = false;
	}

	$effect(() => {
		void `${clusterId}:${namespace}`;
		untrack(() => {
			void loadTopology();
		});
		return () => {
			requestGen++;
			abortController?.abort();
		};
	});

	let filteredNodesAndEdges = $derived.by(() => {
		if (!graph) return { nodes: [] as TopologyNode[], edges: [] as TopologyEdge[] };

		let allowedEdgeKinds = new Set<TopologyEdge['kind']>([
			'ingress-service',
			'endpoint-slice',
			'service-selector',
			'owner-ref'
		]);
		let allowedNodeKinds = new Set<TopologyNode['kind']>([
			'ingress',
			'service',
			'deployment',
			'replicaset',
			'pod'
		]);

		if (filterMode === 'traffic') {
			allowedEdgeKinds = new Set(['ingress-service', 'endpoint-slice', 'service-selector']);
			allowedNodeKinds = new Set(['ingress', 'service', 'pod']);
		} else if (filterMode === 'workloads') {
			allowedEdgeKinds = new Set(['owner-ref']);
			allowedNodeKinds = new Set(['deployment', 'replicaset', 'pod']);
		}

		const baseNodes = graph.nodes.filter((n) => allowedNodeKinds.has(n.kind));
		const baseNodeSet = new Set(baseNodes.map((n) => n.id));
		const baseEdges = graph.edges.filter(
			(e) => allowedEdgeKinds.has(e.kind) && baseNodeSet.has(e.fromId) && baseNodeSet.has(e.toId)
		);

		const q = searchQuery.trim().toLowerCase();
		if (!q) {
			return {
				nodes: layoutTopologyNodes(baseNodes, baseEdges),
				edges: baseEdges
			};
		}

		const matching = baseNodes.filter(
			(n) => n.name.toLowerCase().includes(q) || n.namespace.toLowerCase().includes(q)
		);
		const keepNodeIds = new Set<string>();
		const keepEdgeIds = new Set<string>();
		const subGraphInput: TopologyGraph = { ...graph, nodes: baseNodes, edges: baseEdges };
		for (const m of matching) {
			const sub = getConnectedSubgraph(subGraphInput, m.id);
			sub.nodeIds.forEach((id) => keepNodeIds.add(id));
			sub.edgeIds.forEach((id) => keepEdgeIds.add(id));
		}

		const keptNodes = baseNodes.filter((n) => keepNodeIds.has(n.id));
		const keptEdges = baseEdges.filter((e) => keepEdgeIds.has(e.id));
		return {
			nodes: layoutTopologyNodes(keptNodes, keptEdges),
			edges: keptEdges
		};
	});

	let activeHighlight = $derived.by(() => {
		if (!selectedNodeId || !graph) return null;
		return getConnectedSubgraph(
			{
				...graph,
				nodes: filteredNodesAndEdges.nodes,
				edges: filteredNodesAndEdges.edges
			},
			selectedNodeId
		);
	});

	let selectedNode = $derived(
		selectedNodeId ? filteredNodesAndEdges.nodes.find((n) => n.id === selectedNodeId) || null : null
	);

	let selectedNodeEdges = $derived.by(() => {
		if (!selectedNode) return { incoming: [] as TopologyEdge[], outgoing: [] as TopologyEdge[] };
		return {
			incoming: filteredNodesAndEdges.edges.filter((e) => e.toId === selectedNode.id),
			outgoing: filteredNodesAndEdges.edges.filter((e) => e.fromId === selectedNode.id)
		};
	});

	let nodeById = $derived(new Map(filteredNodesAndEdges.nodes.map((n) => [n.id, n])));

	let svgBounds = $derived.by(() => {
		let maxY = 240;
		for (const n of filteredNodesAndEdges.nodes) {
			if (n.y + 84 > maxY) maxY = n.y + 84;
		}
		return { width: 960, height: maxY };
	});

	let permissionIssues = $derived.by(() => {
		if (!graph) return [] as { label: string; status: TopologyLayerStatus }[];
		const labels: Record<keyof TopologyGraph['layerAvailability'], string> = {
			ingresses: 'Ingresses',
			services: 'Services',
			endpointslices: 'EndpointSlices',
			deployments: 'Deployments',
			replicasets: 'ReplicaSets',
			pods: 'Pods'
		};
		const list: { label: string; status: TopologyLayerStatus }[] = [];
		for (const [k, st] of Object.entries(graph.layerAvailability)) {
			if (st !== 'ok') {
				list.push({ label: labels[k as keyof TopologyGraph['layerAvailability']], status: st });
			}
		}
		return list;
	});

	function edgeStrokeColor(edge: TopologyEdge): string {
		if (edge.kind === 'ingress-service') return 'var(--accent)';
		if (edge.kind === 'endpoint-slice') {
			if (edge.state === 'ready') return 'var(--status-running)';
			if (edge.state === 'not-ready' || edge.state === 'terminating') return 'var(--status-warn)';
			return 'var(--text-dim)';
		}
		if (edge.kind === 'service-selector') return 'var(--status-warn)';
		return 'var(--border-hover)';
	}

	function nodeToneColor(tone: TopologyNode['statusTone']): string {
		if (tone === 'ok') return 'var(--status-running)';
		if (tone === 'warn') return 'var(--status-warn)';
		if (tone === 'err') return 'var(--status-error)';
		return 'var(--text-dim)';
	}

	function kindDisplay(kind: TopologyNode['kind']): string {
		switch (kind) {
			case 'ingress':
				return 'Ingress';
			case 'service':
				return 'Service';
			case 'deployment':
				return 'Deployment';
			case 'replicaset':
				return 'ReplicaSet';
			case 'pod':
				return 'Pod';
		}
	}

	function openBottomLogsForNode(node: TopologyNode) {
		if (node.missing || !node.uid) return;
		if (node.kind === 'deployment') {
			void api.getResource(clusterId, 'deployments', node.namespace, node.name).then(
				(fullDep) => {
					if (fullDep.metadata.uid === node.uid) {
						openBottomDeploymentLogsTab(clusterId, fullDep);
					}
				},
				() => {}
			);
		} else if (node.kind === 'pod') {
			void api.getResource(clusterId, 'pods', node.namespace, node.name).then(
				(fullPod) => {
					if (fullPod.metadata.uid === node.uid) {
						openBottomPodLogsTab(clusterId, fullPod);
					}
				},
				() => {}
			);
		}
	}
</script>

<div class="topology-page">
	<div class="page-header">
		<div class="page-header-row">
			<div class="page-title-wrap">
				<h1 class="page-title">{tr(loc, 'Топология связей', 'Topology')}</h1>
				<span class="page-summary-scope">
					{namespace === '*' ? tr(loc, 'весь кластер', 'entire cluster') : `namespace: ${namespace}`}
				</span>
			</div>

			<div class="page-actions-bar">
				<div class="status-filter-bar" role="group" aria-label={tr(loc, 'Фильтр связей', 'Relation filter')}>
					<button
						type="button"
						class="status-filter-btn"
						class:active={filterMode === 'all'}
						aria-pressed={filterMode === 'all'}
						onclick={() => (filterMode = 'all')}
					>
						{tr(loc, 'Все', 'All')}
					</button>
					<button
						type="button"
						class="status-filter-btn"
						class:active={filterMode === 'traffic'}
						aria-pressed={filterMode === 'traffic'}
						onclick={() => (filterMode = 'traffic')}
					>
						Ingress / Service
					</button>
					<button
						type="button"
						class="status-filter-btn"
						class:active={filterMode === 'workloads'}
						aria-pressed={filterMode === 'workloads'}
						onclick={() => (filterMode = 'workloads')}
					>
						ownerReferences
					</button>
				</div>

				<div class="search-filter-box">
					<Search size={13} style="color:var(--text-muted); margin-right:6px;" />
					<input
						type="search"
						placeholder={tr(loc, 'Фильтр узлов…', 'Filter nodes…')}
						aria-label={tr(loc, 'Поиск узла на карте связей', 'Search node on topology graph')}
						bind:value={searchQuery}
					/>
					{#if searchQuery}
						<button type="button" class="btn-ghost" aria-label={tr(loc, 'Сбросить', 'Clear')} onclick={() => (searchQuery = '')}>
							<X size={12} />
						</button>
					{/if}
				</div>

				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					aria-label={tr(loc, 'Уменьшить масштаб', 'Zoom out')}
					onclick={() => (zoom = Math.max(0.65, Number((zoom - 0.15).toFixed(2))))}
				>
					<ZoomOut size={13} aria-hidden="true" />
				</button>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					aria-label={tr(loc, 'Увеличить масштаб', 'Zoom in')}
					onclick={() => (zoom = Math.min(1.5, Number((zoom + 0.15).toFixed(2))))}
				>
					<ZoomIn size={13} aria-hidden="true" />
				</button>

				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					disabled={loading}
					onclick={() => void loadTopology()}
				>
					<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
					<span>{tr(loc, 'Обновить', 'Refresh')}</span>
				</button>
			</div>
		</div>

		<div class="topology-legend" aria-label={tr(loc, 'Типы связей', 'Relation types')}>
			<span><i class="legend-line" style="background: var(--accent);"></i> Ingress → Service</span>
			<span><i class="legend-line" style="background: var(--status-running);"></i> EndpointSlice (ready)</span>
			<span><i class="legend-line" style="background: var(--status-warn);"></i> EndpointSlice (not-ready) / Selector</span>
			<span><i class="legend-line legend-dashed"></i> ownerReferences</span>
		</div>
	</div>

	{#if permissionIssues.length > 0 || truncatedNotice}
		<div class="topology-banner" role="status">
			<ShieldAlert size={14} aria-hidden="true" />
			<span>
				{#if permissionIssues.length > 0}
					{tr(loc, 'Ограниченная видимость', 'Limited visibility')} ({permissionIssues.map((p) => `${p.label}: ${p.status === 'forbidden' ? '403' : p.status === 'partial-forbidden' ? tr(loc, 'частичный 403', 'partial 403') : p.status === 'unavailable' ? tr(loc, 'API недоступен', 'API unavailable') : tr(loc, 'ошибка', 'error')}`).join(', ')}).
				{/if}
				{#if truncatedNotice}
					{tr(loc, 'Показана первая страница ресурсов (выберите конкретный namespace для полной графовой картины).', 'Showing the first page of resources (select a specific namespace for the full graph).')}
				{/if}
			</span>
		</div>
	{/if}

	<div class="topology-workspace">
		<div class="topology-canvas-scroll">
			{#if loading && !graph}
				<div class="topology-state">{tr(loc, 'Построение карты связей…', 'Building topology graph…')}</div>
			{:else if filteredNodesAndEdges.nodes.length === 0}
				<div class="topology-state">
					<GitBranch size={20} style="color: var(--text-dim); margin-bottom: 6px;" aria-hidden="true" />
					<div>{tr(loc, 'Нет узлов для отображения в текущей области или по фильтру.', 'No nodes to display in the current scope or filter.')}</div>
				</div>
			{:else}
				<svg
					class="topology-svg"
					viewBox={`0 0 ${svgBounds.width} ${svgBounds.height}`}
					style={`width: ${Math.round(svgBounds.width * zoom)}px; height: ${Math.round(svgBounds.height * zoom)}px;`}
					role="img"
					aria-label={tr(loc, 'Граф связей Kubernetes', 'Kubernetes topology graph')}
				>
					<defs>
						<marker id="topo-arrow" markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto">
							<path d="M 0 0 L 6 3 L 0 6 z" fill="currentColor" />
						</marker>
					</defs>

					<!-- Edges -->
					<g class="topology-edges">
						{#each filteredNodesAndEdges.edges as edge (edge.id)}
							{@const from = nodeById.get(edge.fromId)}
							{@const to = nodeById.get(edge.toId)}
							{#if from && to}
								{@const x1 = from.x + 220}
								{@const y1 = from.y + 28}
								{@const x2 = to.x}
								{@const y2 = to.y + 28}
								{@const cx = (x1 + x2) / 2}
								{@const dimmed = activeHighlight !== null && !activeHighlight.edgeIds.has(edge.id)}
								<path
									d={`M ${x1} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${x2} ${y2}`}
									fill="none"
									stroke={edgeStrokeColor(edge)}
									stroke-width={dimmed ? 1.2 : 1.8}
									stroke-dasharray={edge.unverified ? '2 3' : edge.kind === 'owner-ref' || edge.kind === 'service-selector' ? '5 3' : undefined}
									opacity={dimmed ? 0.22 : edge.unverified ? 0.65 : 0.9}
								>
									<title>{edge.label}</title>
								</path>
							{/if}
						{/each}
					</g>

					<!-- Nodes -->
					<g class="topology-nodes">
						{#each filteredNodesAndEdges.nodes as node (node.id)}
							{@const isSelected = selectedNodeId === node.id}
							{@const dimmed = activeHighlight !== null && !activeHighlight.nodeIds.has(node.id)}
							<g
								transform={`translate(${node.x}, ${node.y})`}
								class="topology-node"
								class:selected={isSelected}
								opacity={dimmed ? 0.35 : 1}
								role="button"
								tabindex="0"
								aria-label={`${kindDisplay(node.kind)} ${node.name}: ${node.statusText}`}
								aria-pressed={isSelected}
								onclick={() => (selectedNodeId = selectedNodeId === node.id ? null : node.id)}
								onkeydown={(e) => {
									if (e.key === 'Enter' || e.key === ' ') {
										e.preventDefault();
										selectedNodeId = selectedNodeId === node.id ? null : node.id;
									}
								}}
							>
								<rect
									x="0"
									y="0"
									width="220"
									height="56"
									rx="5"
									fill={isSelected ? 'var(--bg-selected)' : 'var(--bg-card)'}
									stroke={isSelected ? 'var(--accent)' : node.missing ? 'var(--status-warn)' : 'var(--border)'}
									stroke-width={isSelected ? 1.8 : 1}
									stroke-dasharray={node.missing ? '4 2' : undefined}
								/>
								<circle cx="14" cy="18" r="4" fill={nodeToneColor(node.statusTone)} />
								<text x="24" y="21" class="topo-node-kind">{kindDisplay(node.kind)}</text>
								<text x="14" y="37" class="topo-node-name">
									{node.name.length > 24 ? `${node.name.slice(0, 23)}…` : node.name}
								</text>
								<text x="14" y="49" class="topo-node-status">
									{node.statusText.length > 28 ? `${node.statusText.slice(0, 27)}…` : node.statusText}
								</text>
							</g>
						{/each}
					</g>
				</svg>
			{/if}
		</div>

		{#if selectedNode}
			<aside class="topology-inspector" aria-label={tr(loc, 'Выбранный объект топологии', 'Selected topology node')}>
				<div class="topology-insp-head">
					<div>
						<div class="topo-insp-kind">{kindDisplay(selectedNode.kind)} · {selectedNode.namespace}</div>
						<h2 class="topo-insp-name">{selectedNode.name}</h2>
					</div>
					<button type="button" class="tool-icon-btn" aria-label={tr(loc, 'Снять выделение', 'Clear selection')} onclick={() => (selectedNodeId = null)}>
						<X size={14} aria-hidden="true" />
					</button>
				</div>

				<div class="topo-insp-meta">
					<span>{tr(loc, 'Статус', 'Status')}:</span>
					<strong>{selectedNode.statusText}</strong>
				</div>

				<div class="topo-insp-actions">
					<a class="hdr-btn" href={selectedNode.href}>
						<ExternalLink size={12} aria-hidden="true" />
						<span>{tr(loc, 'Открыть', 'Open')}</span>
					</a>
					<a class="hdr-btn hdr-btn-quiet" href={`${selectedNode.href}?tab=events`}>Events</a>
					<a class="hdr-btn hdr-btn-quiet" href={`${selectedNode.href}?tab=yaml`}>YAML</a>
					{#if (selectedNode.kind === 'pod' || selectedNode.kind === 'deployment') && !selectedNode.missing && selectedNode.uid}
						<a class="hdr-btn hdr-btn-quiet" href={`${selectedNode.href}?tab=logs`}>{tr(loc, 'Логи', 'Logs')}</a>
						<button
							type="button"
							class="hdr-btn hdr-btn-quiet"
							onclick={() => openBottomLogsForNode(selectedNode)}
						>
							<PanelBottomOpen size={12} aria-hidden="true" />
							<span>{tr(loc, 'Логи вниз', 'Logs in dock')}</span>
						</button>
					{/if}
				</div>

				{#if selectedNodeEdges.incoming.length > 0}
					<div class="topo-rel-group">
						<div class="topo-rel-title">{tr(loc, 'Входящие связи', 'Incoming relations')} ({selectedNodeEdges.incoming.length})</div>
						<ul class="topo-rel-list">
							{#each selectedNodeEdges.incoming as edge (edge.id)}
								{@const src = nodeById.get(edge.fromId)}
								{#if src}
									<li>
										<button type="button" class="topo-rel-link" onclick={() => (selectedNodeId = src.id)}>
											<span class="mono">{kindDisplay(src.kind)}/{src.name}</span>
											<span class="topo-rel-type">{edge.label}</span>
										</button>
									</li>
								{/if}
							{/each}
						</ul>
					</div>
				{/if}

				{#if selectedNodeEdges.outgoing.length > 0}
					<div class="topo-rel-group">
						<div class="topo-rel-title">{tr(loc, 'Исходящие связи', 'Outgoing relations')} ({selectedNodeEdges.outgoing.length})</div>
						<ul class="topo-rel-list">
							{#each selectedNodeEdges.outgoing as edge (edge.id)}
								{@const dst = nodeById.get(edge.toId)}
								{#if dst}
									<li>
										<button type="button" class="topo-rel-link" onclick={() => (selectedNodeId = dst.id)}>
											<span class="mono">{kindDisplay(dst.kind)}/{dst.name}</span>
											<span class="topo-rel-type">{edge.label}</span>
										</button>
									</li>
								{/if}
							{/each}
						</ul>
					</div>
				{/if}
			</aside>
		{/if}
	</div>
</div>

<style>
	.topology-page {
		display: flex;
		flex-direction: column;
		flex: 1;
		min-height: 0;
		overflow: hidden;
	}

	.topology-legend {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 14px;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.topology-legend span {
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}

	.legend-line {
		display: inline-block;
		width: 16px;
		height: 2px;
	}

	.legend-dashed {
		background: transparent;
		border-top: 2px dashed var(--border-hover);
		height: 0;
	}

	.topology-banner {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 7px 16px;
		background: var(--badge-warning-bg);
		border-bottom: 1px solid var(--border);
		color: var(--status-warn);
		font-size: 12px;
	}

	.topology-workspace {
		flex: 1;
		min-height: 0;
		display: flex;
		overflow: hidden;
	}

	.topology-canvas-scroll {
		flex: 1;
		min-width: 0;
		overflow: auto;
		background: var(--bg-canvas);
		padding: 12px;
	}

	.topology-state {
		padding: 48px 16px;
		text-align: center;
		color: var(--text-muted);
		font-size: 13px;
	}

	.topology-svg {
		display: block;
	}

	.topology-node {
		cursor: pointer;
	}

	.topology-node:focus-visible rect {
		stroke: var(--focus-color);
		stroke-width: 2;
	}

	.topo-node-kind {
		font-size: 10.5px;
		fill: var(--text-dim);
		font-family: var(--font-sans);
	}

	.topo-node-name {
		font-size: 12px;
		font-weight: 600;
		fill: var(--text-bright);
		font-family: var(--font-mono);
	}

	.topo-node-status {
		font-size: 10.5px;
		fill: var(--text-muted);
		font-family: var(--font-sans);
	}

	.topology-inspector {
		width: 310px;
		flex-shrink: 0;
		border-left: 1px solid var(--border);
		background: var(--bg-main);
		padding: 14px;
		overflow-y: auto;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.topology-insp-head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 8px;
	}

	.topo-insp-kind {
		font-size: 11px;
		color: var(--text-dim);
	}

	.topo-insp-name {
		font-size: 14px;
		font-family: var(--font-mono);
		color: var(--text-bright);
		overflow-wrap: anywhere;
		margin: 2px 0 0;
	}

	.topo-insp-meta {
		font-size: 12px;
		color: var(--text-muted);
		display: flex;
		gap: 6px;
	}

	.topo-insp-actions {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
	}

	.topo-rel-group {
		display: flex;
		flex-direction: column;
		gap: 6px;
		border-top: 1px solid var(--border-subtle);
		padding-top: 10px;
	}

	.topo-rel-title {
		font-size: 11.5px;
		font-weight: 600;
		color: var(--text-muted);
	}

	.topo-rel-list {
		list-style: none;
		padding: 0;
		margin: 0;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.topo-rel-link {
		width: 100%;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 2px;
		padding: 6px 8px;
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		border: 1px solid var(--border-subtle);
		text-align: left;
		cursor: pointer;
	}

	.topo-rel-link:hover {
		background: var(--bg-hover);
		border-color: var(--border);
	}

	.topo-rel-link .mono {
		font-size: 12px;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.topo-rel-type {
		font-size: 11px;
		color: var(--text-dim);
	}

	@media (max-width: 960px) {
		.topology-workspace {
			flex-direction: column;
		}
		.topology-inspector {
			width: 100%;
			max-height: 45vh;
			border-left: 0;
			border-top: 1px solid var(--border);
		}
	}
</style>
