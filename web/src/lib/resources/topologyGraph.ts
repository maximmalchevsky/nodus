import { get } from 'svelte/store';
import type { RawResource, ResourceKind } from '../api/types';
import { localeStore, tr, type AppLocale } from '../i18n';
import { calculatePodRestarts, calculatePodStatus, podStatusLabel } from './schemaRegistry';
import { ingressRelations, selectedServicePods, serviceSelector } from './networkRelations';

export type TopologyNodeKind = 'ingress' | 'service' | 'deployment' | 'replicaset' | 'pod';
export type TopologyEdgeKind = 'ingress-service' | 'endpoint-slice' | 'service-selector' | 'owner-ref';
export type TopologyLayerStatus =
	| 'ok'
	| 'forbidden'
	| 'partial-forbidden'
	| 'unavailable'
	| 'error';

export interface EndpointSliceEvidenceMap {
	[serviceUid: string]: {
		status: 'ok' | 'forbidden' | 'unavailable' | 'error';
		truncated?: boolean;
		pods?: Record<string, 'ready' | 'not-ready' | 'terminating' | 'unknown'>;
		message?: string;
	};
}

export interface TopologyNode {
	id: string;
	kind: TopologyNodeKind;
	resourceKind: ResourceKind;
	name: string;
	namespace: string;
	uid: string;
	statusText: string;
	statusTone: 'ok' | 'warn' | 'err' | 'muted';
	meta?: string;
	href: string;
	missing?: boolean;
	column: number;
	x: number;
	y: number;
}

export interface TopologyEdge {
	id: string;
	fromId: string;
	toId: string;
	kind: TopologyEdgeKind;
	label: string;
	state?: 'ready' | 'not-ready' | 'terminating' | 'unknown';
	unverified?: boolean;
}

export interface TopologyGraph {
	nodes: TopologyNode[];
	edges: TopologyEdge[];
	layerAvailability: Record<
		'ingresses' | 'services' | 'endpointslices' | 'deployments' | 'replicasets' | 'pods',
		TopologyLayerStatus
	>;
	locale?: AppLocale;
}

export interface BuildTopologyInput {
	clusterId: string;
	ingresses: RawResource[];
	services: RawResource[];
	deployments: RawResource[];
	replicasets: RawResource[];
	pods: RawResource[];
	endpointEvidence: EndpointSliceEvidenceMap;
	layerAvailability: Record<
		'ingresses' | 'services' | 'endpointslices' | 'deployments' | 'replicasets' | 'pods',
		TopologyLayerStatus
	>;
	locale?: AppLocale;
}

function liveNodeKey(kind: TopologyNodeKind, ns: string, name: string, uid?: string): string {
	return uid ? `${kind}:${ns || 'default'}:${uid}` : `${kind}:${ns || 'default'}:${name}`;
}

function missingOwnerKey(kind: TopologyNodeKind, ns: string, name: string, ownerUid: string): string {
	return `${kind}-missing:${ns || 'default'}:${name}:${ownerUid}`;
}

function itemHref(clusterId: string, resourceKind: ResourceKind, ns: string, name: string): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(resourceKind)}/${encodeURIComponent(ns || 'default')}/${encodeURIComponent(name)}`;
}

const KIND_ORDER: Record<TopologyNodeKind, number> = {
	ingress: 0,
	deployment: 1,
	service: 2,
	replicaset: 3,
	pod: 4
};

/**
 * Re-computes clean deterministic canvas positions on any filtered node/edge set,
 * packing connected components above unconnected nodes cleanly at top of view.
 */
export function layoutTopologyNodes(nodes: TopologyNode[], edges: TopologyEdge[]): TopologyNode[] {
	const degree = new Map<string, number>();
	for (const e of edges) {
		degree.set(e.fromId, (degree.get(e.fromId) ?? 0) + 1);
		degree.set(e.toId, (degree.get(e.toId) ?? 0) + 1);
	}

	const cols: TopologyNode[][] = [[], [], []];
	for (const node of nodes) {
		const colIdx = Math.max(0, Math.min(2, node.column));
		cols[colIdx].push({ ...node });
	}

	const colX = [36, 356, 676];
	const positioned: TopologyNode[] = [];

	for (let c = 0; c < cols.length; c++) {
		cols[c].sort((a, b) => {
			const connA = (degree.get(a.id) ?? 0) > 0 ? 0 : 1;
			const connB = (degree.get(b.id) ?? 0) > 0 ? 0 : 1;
			if (connA !== connB) return connA - connB;
			return (
				KIND_ORDER[a.kind] - KIND_ORDER[b.kind] ||
				a.namespace.localeCompare(b.namespace) ||
				a.name.localeCompare(b.name)
			);
		});
		for (let r = 0; r < cols[c].length; r++) {
			cols[c][r].x = colX[c];
			cols[c][r].y = 28 + r * 80;
			positioned.push(cols[c][r]);
		}
	}

	return positioned;
}

export function buildTopologyGraph(input: BuildTopologyInput): TopologyGraph {
	const { clusterId } = input;
	const loc = input.locale ?? get(localeStore);
	const nodesMap = new Map<string, TopologyNode>();
	const edges: TopologyEdge[] = [];
	const edgeIds = new Set<string>();

	const serviceByNsName = new Map<string, { raw: RawResource; nodeId: string }>();
	const serviceReadiness = new Map<
		string,
		'verified-ready' | 'verified-not-ready' | 'zero-endpoints' | 'no-selector' | 'unverified' | 'missing'
	>();
	const deploymentByUid = new Map<string, { raw: RawResource; nodeId: string }>();
	const replicaSetByUid = new Map<string, { raw: RawResource; nodeId: string }>();
	const podByUid = new Map<string, { raw: RawResource; nodeId: string }>();

	function addNode(node: Omit<TopologyNode, 'x' | 'y'>) {
		if (!nodesMap.has(node.id)) {
			nodesMap.set(node.id, { ...node, x: 0, y: 0 });
		}
	}

	function addEdge(edge: TopologyEdge) {
		if (edgeIds.has(edge.id)) return;
		edgeIds.add(edge.id);
		edges.push(edge);
	}

	for (const dep of input.deployments) {
		const ns = dep.metadata.namespace || 'default';
		const desired = (dep.spec as any)?.replicas ?? 1;
		const ready = (dep.status as any)?.readyReplicas ?? 0;
		const ok = ready >= desired;
		const depId = liveNodeKey('deployment', ns, dep.metadata.name, dep.metadata.uid);
		if (dep.metadata.uid) deploymentByUid.set(dep.metadata.uid, { raw: dep, nodeId: depId });
		addNode({
			id: depId,
			kind: 'deployment',
			resourceKind: 'deployments',
			name: dep.metadata.name,
			namespace: ns,
			uid: dep.metadata.uid || '',
			statusText: `${ready}/${desired} Ready`,
			statusTone: ok ? 'ok' : 'warn',
			meta: ns,
			href: itemHref(clusterId, 'deployments', ns, dep.metadata.name),
			column: 0
		});
	}

	for (const rs of input.replicasets) {
		const ns = rs.metadata.namespace || 'default';
		const desired = (rs.spec as any)?.replicas ?? 0;
		const ready = (rs.status as any)?.readyReplicas ?? 0;
		const rsId = liveNodeKey('replicaset', ns, rs.metadata.name, rs.metadata.uid);
		if (rs.metadata.uid) replicaSetByUid.set(rs.metadata.uid, { raw: rs, nodeId: rsId });
		addNode({
			id: rsId,
			kind: 'replicaset',
			resourceKind: 'replicasets',
			name: rs.metadata.name,
			namespace: ns,
			uid: rs.metadata.uid || '',
			statusText: `${ready}/${desired} Ready`,
			statusTone: desired === 0 ? 'muted' : ready >= desired ? 'ok' : 'warn',
			meta: ns,
			href: itemHref(clusterId, 'replicasets', ns, rs.metadata.name),
			column: 1
		});

		const owners = Array.isArray(rs.metadata.ownerReferences) ? rs.metadata.ownerReferences : [];
		for (const owner of owners) {
			if (owner.kind === 'Deployment' && owner.uid) {
				const matchedDep = deploymentByUid.get(owner.uid);
				if (matchedDep) {
					addEdge({
						id: `owner:${matchedDep.nodeId}->${rsId}`,
						fromId: matchedDep.nodeId,
						toId: rsId,
						kind: 'owner-ref',
						label: 'ownerReferences'
					});
				} else {
					const depName = owner.name || owner.uid;
					const ghostDepId = missingOwnerKey('deployment', ns, depName, owner.uid);
					addNode({
						id: ghostDepId,
						kind: 'deployment',
						resourceKind: 'deployments',
						name: depName,
						namespace: ns,
						uid: owner.uid,
						statusText:
							input.layerAvailability.deployments === 'forbidden'
								? tr(loc, 'Deployment 403 (UID не подтверждён)', 'Deployment 403 (UID unverified)')
								: tr(loc, 'Deployment отсутствует (UID не найден)', 'Deployment missing (UID not found)'),
						statusTone: 'muted',
						missing: true,
						meta: ns,
						href: itemHref(clusterId, 'deployments', ns, depName),
						column: 0
					});
					addEdge({
						id: `owner:${ghostDepId}->${rsId}`,
						fromId: ghostDepId,
						toId: rsId,
						kind: 'owner-ref',
						label: tr(loc, 'ownerReferences (владелец не подтверждён)', 'ownerReferences (owner unverified)'),
						unverified: true
					});
				}
			}
		}
	}

	for (const pod of input.pods) {
		const ns = pod.metadata.namespace || 'default';
		const st = calculatePodStatus(pod);
		const restarts = calculatePodRestarts(pod);
		const podId = liveNodeKey('pod', ns, pod.metadata.name, pod.metadata.uid);
		if (pod.metadata.uid) podByUid.set(pod.metadata.uid, { raw: pod, nodeId: podId });
		const tone =
			st.statusClass === 'status-running'
				? 'ok'
				: st.statusClass === 'status-error'
					? 'err'
					: st.statusClass === 'status-warn'
						? 'warn'
						: 'muted';
		addNode({
			id: podId,
			kind: 'pod',
			resourceKind: 'pods',
			name: pod.metadata.name,
			namespace: ns,
			uid: pod.metadata.uid || '',
			statusText: podStatusLabel(st),
			statusTone: tone,
			meta: restarts > 0 ? `${ns} · ↺ ${restarts}` : ns,
			href: itemHref(clusterId, 'pods', ns, pod.metadata.name),
			column: 2
		});

		const owners = Array.isArray(pod.metadata.ownerReferences) ? pod.metadata.ownerReferences : [];
		for (const owner of owners) {
			if (owner.kind === 'ReplicaSet' && owner.uid) {
				const matchedRs = replicaSetByUid.get(owner.uid);
				if (matchedRs) {
					addEdge({
						id: `owner:${matchedRs.nodeId}->${podId}`,
						fromId: matchedRs.nodeId,
						toId: podId,
						kind: 'owner-ref',
						label: 'ownerReferences'
					});
				} else {
					const rsName = owner.name || owner.uid;
					const ghostRsId = missingOwnerKey('replicaset', ns, rsName, owner.uid);
					addNode({
						id: ghostRsId,
						kind: 'replicaset',
						resourceKind: 'replicasets',
						name: rsName,
						namespace: ns,
						uid: owner.uid,
						statusText:
							input.layerAvailability.replicasets === 'forbidden'
								? tr(loc, 'ReplicaSet 403 (UID не подтверждён)', 'ReplicaSet 403 (UID unverified)')
								: tr(loc, 'ReplicaSet отсутствует (UID не найден)', 'ReplicaSet missing (UID not found)'),
						statusTone: 'muted',
						missing: true,
						meta: ns,
						href: itemHref(clusterId, 'replicasets', ns, rsName),
						column: 1
					});
					addEdge({
						id: `owner:${ghostRsId}->${podId}`,
						fromId: ghostRsId,
						toId: podId,
						kind: 'owner-ref',
						label: tr(loc, 'ownerReferences (владелец не подтверждён)', 'ownerReferences (owner unverified)'),
						unverified: true
					});
				}
			}
		}
	}

	for (const svc of input.services) {
		const ns = svc.metadata.namespace || 'default';
		const svcId = liveNodeKey('service', ns, svc.metadata.name, svc.metadata.uid);
		serviceByNsName.set(`${ns}/${svc.metadata.name}`, { raw: svc, nodeId: svcId });

		const svcType = (svc.spec as any)?.type || 'ClusterIP';
		const hasSelector = svcType !== 'ExternalName' && serviceSelector(svc).length > 0;
		const ev = svc.metadata.uid ? input.endpointEvidence[svc.metadata.uid] : undefined;

		let svcTone: TopologyNode['statusTone'] = 'muted';
		let svcStatus = svcType;
		let readinessState: 'verified-ready' | 'verified-not-ready' | 'zero-endpoints' | 'no-selector' | 'unverified' =
			'unverified';

		if (!hasSelector) {
			svcStatus = `${svcType} · ${tr(loc, 'без селектора', 'no selector')}`;
			readinessState = 'no-selector';
		} else if (!ev || ev.status === 'unavailable') {
			svcStatus = `${svcType} · ${tr(loc, 'EndpointSlice недоступен', 'EndpointSlice unavailable')}`;
			readinessState = 'unverified';
		} else if (ev.status === 'forbidden') {
			svcStatus = `${svcType} · EndpointSlice 403`;
			readinessState = 'unverified';
		} else if (ev.status === 'error') {
			svcTone = 'warn';
			svcStatus = `${svcType} · ${tr(loc, 'ошибка EndpointSlice', 'EndpointSlice error')}`;
			readinessState = 'unverified';
		} else if (ev.status === 'ok' && ev.truncated) {
			svcStatus = `${svcType} · ${tr(loc, 'EndpointSlice усечён', 'EndpointSlice truncated')}`;
			readinessState = 'unverified';
		} else if (ev.status === 'ok' && ev.pods) {
			const values = Object.values(ev.pods);
			const readyCount = values.filter((v) => v === 'ready').length;
			if (values.length === 0) {
				svcTone = 'warn';
				svcStatus = `${svcType} · 0 endpoints`;
				readinessState = 'zero-endpoints';
			} else if (readyCount === values.length) {
				svcTone = 'ok';
				svcStatus = `${svcType} · ${readyCount} ready`;
				readinessState = 'verified-ready';
			} else if (readyCount > 0) {
				svcTone = 'warn';
				svcStatus = `${svcType} · ${readyCount}/${values.length} ready`;
				readinessState = 'verified-ready';
			} else {
				svcTone = 'warn';
				svcStatus = `${svcType} · 0/${values.length} ready`;
				readinessState = 'verified-not-ready';
			}
		}

		serviceReadiness.set(svcId, readinessState);

		addNode({
			id: svcId,
			kind: 'service',
			resourceKind: 'services',
			name: svc.metadata.name,
			namespace: ns,
			uid: svc.metadata.uid || '',
			statusText: svcStatus,
			statusTone: svcTone,
			meta: ns,
			href: itemHref(clusterId, 'services', ns, svc.metadata.name),
			column: 1
		});

		if (ev?.status === 'ok' && ev.pods) {
			for (const [podUid, state] of Object.entries(ev.pods)) {
				const matchedPod = podByUid.get(podUid);
				if (!matchedPod) continue;
				addEdge({
					id: `es:${svcId}->${matchedPod.nodeId}`,
					fromId: svcId,
					toId: matchedPod.nodeId,
					kind: 'endpoint-slice',
					label:
						state === 'ready'
							? 'EndpointSlice (ready)'
							: state === 'not-ready'
								? 'EndpointSlice (not-ready)'
								: state === 'terminating'
									? 'EndpointSlice (terminating)'
									: 'EndpointSlice',
					state,
					unverified: Boolean(ev.truncated)
				});
			}
		} else if (hasSelector && ev && ev.status !== 'ok') {
			for (const matchedPod of selectedServicePods(svc, input.pods)) {
				const podId = liveNodeKey(
					'pod',
					matchedPod.metadata.namespace || ns,
					matchedPod.metadata.name,
					matchedPod.metadata.uid
				);
				addEdge({
					id: `sel:${svcId}->${podId}`,
					fromId: svcId,
					toId: podId,
					kind: 'service-selector',
					label: tr(
						loc,
						'Selector (EndpointSlice недоступен — не проверено)',
						'Selector (EndpointSlice unavailable — unverified)'
					),
					unverified: true
				});
			}
		}
	}

	for (const ing of input.ingresses) {
		const ns = ing.metadata.namespace || 'default';
		const ingId = liveNodeKey('ingress', ns, ing.metadata.name, ing.metadata.uid);
		const rules = ingressRelations(clusterId, ing);
		const hosts = Array.from(new Set(rules.map((r) => r.host).filter(Boolean)));
		const backendTargets = rules.filter((r) => Boolean(r.href && r.backend));

		let ingTone: TopologyNode['statusTone'] = 'muted';
		let ingStatusDetail = tr(loc, 'Нет правил', 'No rules');

		if (backendTargets.length > 0) {
			let allVerifiedReady = true;
			let hasBroken = false;
			let hasUnverified = false;

			for (const r of backendTargets) {
				const found = serviceByNsName.get(`${ns}/${r.backend}`);
				if (!found) {
					if (input.layerAvailability.services === 'forbidden') {
						hasUnverified = true;
					} else {
						hasBroken = true;
					}
					allVerifiedReady = false;
					continue;
				}
				const st = serviceReadiness.get(found.nodeId);
				if (st === 'zero-endpoints' || st === 'verified-not-ready') {
					hasBroken = true;
					allVerifiedReady = false;
				} else if (st !== 'verified-ready') {
					hasUnverified = true;
					allVerifiedReady = false;
				}
			}

			if (hasBroken) {
				ingTone = 'warn';
				ingStatusDetail = hosts.length > 0
					? `${hosts[0]} · ${tr(loc, 'нет ready backend', 'no ready backend')}`
					: tr(loc, 'Нет ready backend', 'No ready backend');
			} else if (allVerifiedReady && !hasUnverified) {
				ingTone = 'ok';
				ingStatusDetail = hosts.length > 0 ? hosts.join(', ') : `${backendTargets.length} backend ready`;
			} else {
				ingTone = 'muted';
				ingStatusDetail = hosts.length > 0
					? `${hosts[0]} · ${tr(loc, 'не проверено', 'unverified')}`
					: tr(loc, 'Доступность не проверена', 'Reachability unverified');
			}
		}

		addNode({
			id: ingId,
			kind: 'ingress',
			resourceKind: 'ingresses',
			name: ing.metadata.name,
			namespace: ns,
			uid: ing.metadata.uid || '',
			statusText: ingStatusDetail,
			statusTone: ingTone,
			meta: ns,
			href: itemHref(clusterId, 'ingresses', ns, ing.metadata.name),
			column: 0
		});

		for (const r of backendTargets) {
			const existing = serviceByNsName.get(`${ns}/${r.backend}`);
			const svcId = existing
				? existing.nodeId
				: missingOwnerKey('service', ns, r.backend, 'missing');
			if (!existing) {
				serviceReadiness.set(svcId, 'missing');
				addNode({
					id: svcId,
					kind: 'service',
					resourceKind: 'services',
					name: r.backend,
					namespace: ns,
					uid: '',
					statusText:
						input.layerAvailability.services === 'forbidden'
							? 'Service 403'
							: tr(loc, 'Service не найден', 'Service not found'),
					statusTone: input.layerAvailability.services === 'forbidden' ? 'muted' : 'warn',
					missing: true,
					meta: ns,
					href: itemHref(clusterId, 'services', ns, r.backend),
					column: 1
				});
			}
			addEdge({
				id: `ing:${ingId}->${svcId}`,
				fromId: ingId,
				toId: svcId,
				kind: 'ingress-service',
				label: r.port ? `Ingress → :${r.port}` : 'Ingress → Service',
				unverified: !existing && input.layerAvailability.services === 'forbidden'
			});
		}
	}

	const positionedNodes = layoutTopologyNodes(Array.from(nodesMap.values()), edges);

	return {
		nodes: positionedNodes,
		edges,
		layerAvailability: input.layerAvailability
	};
}

export function getConnectedSubgraph(
	graph: Pick<TopologyGraph, 'nodes' | 'edges'>,
	roots: string | string[] | null
): { nodeIds: Set<string>; edgeIds: Set<string> } {
	if (!roots) {
		return {
			nodeIds: new Set(graph.nodes.map((n) => n.id)),
			edgeIds: new Set(graph.edges.map((e) => e.id))
		};
	}
	const nodeIds = new Set(typeof roots === 'string' ? [roots] : roots);
	const edgeIds = new Set<string>();
	const adjacent = new Map<string, TopologyEdge[]>();
	for (const node of graph.nodes) adjacent.set(node.id, []);
	for (const edge of graph.edges) {
		adjacent.get(edge.fromId)?.push(edge);
		adjacent.get(edge.toId)?.push(edge);
	}

	// Set iteration visits newly discovered neighbours once, even for overlapping matches.
	for (const id of nodeIds) {
		for (const edge of adjacent.get(id) ?? []) {
			edgeIds.add(edge.id);
			nodeIds.add(edge.fromId);
			nodeIds.add(edge.toId);
		}
	}
	return { nodeIds, edgeIds };
}
