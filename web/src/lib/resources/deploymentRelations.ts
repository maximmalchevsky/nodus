import { get } from 'svelte/store';
import { api, ApiClientError } from '../api/client';
import type { RawResource, ResourceKind, ResourceListResponse } from '../api/types';
import { localeStore, tr, type AppLocale } from '../i18n';
import {
	currentLogAvailability,
	fields,
	getPodContainers,
	previousLogAvailability,
	summarizePodOverview
} from './podDiagnostics';
import { resourceReferencePath } from './resourceLinks';
import { calculatePodStatus } from './schemaRegistry';

export const MAX_RELATION_PAGES = 10;
export const MAX_RELATION_ITEMS = 2000;

export interface OwnerIdentity {
	kind: string;
	apiVersion: string;
	uid?: string;
	namespace?: string;
}

export interface BoundedResourceResult {
	items: RawResource[];
	truncated: boolean;
	truncationReason?: string;
}

export interface RelationError {
	forbidden: boolean;
	message: string;
}

export interface PodLogTarget {
	mode: 'current' | 'previous';
	label: string;
	href: string;
	reason?: string;
}

export interface RelatedPodView {
	name: string;
	uid: string;
	statusText: string;
	statusClass: string;
	readyText: string;
	readyClass: string;
	detailText: string;
	restarts: number | null;
	severityRank: number;
	podPath: string | null;
	eventsPath: string | null;
	logTargets: PodLogTarget[];
	logUnavailableReason?: string;
}

export interface RelatedReplicaSetView {
	name: string;
	uid: string;
	revision: string;
	desired: number | null;
	ready: number | null;
	readyClass: string;
	hasProblem: boolean;
	rsPath: string | null;
	pods: RelatedPodView[];
}

export interface DeploymentRelationsResult {
	namespace: string;
	deploymentUid: string;
	fetchedAt: string;
	replicaSets: RelatedReplicaSetView[];
	replicaSetsTruncated: boolean;
	replicaSetsTruncationReason?: string;
	replicaSetsError?: RelationError;
	podsAvailable: boolean;
	podsTruncated: boolean;
	podsTruncationReason?: string;
	podsError?: RelationError;
}

/**
 * Finds the matching controller UID when the child matches kind, apiVersion, namespace, and controller=true.
 */
function findControllerUid(child: RawResource, parent: Omit<OwnerIdentity, 'uid'>): string | null {
	if (!parent.kind || !parent.apiVersion) return null;
	const childNs = child.metadata?.namespace || '';
	const parentNs = parent.namespace || '';
	if (parentNs && childNs !== parentNs) return null;
	const refs = child.metadata?.ownerReferences;
	if (!Array.isArray(refs)) return null;
	for (const ref of refs) {
		if (
			ref &&
			ref.controller === true &&
			ref.kind === parent.kind &&
			ref.apiVersion === parent.apiVersion &&
			typeof ref.uid === 'string' &&
			ref.uid.length > 0
		) {
			return ref.uid;
		}
	}
	return null;
}

/**
 * Matches only an explicit controller ownerReference with kind, apiVersion, UID, and matching namespace.
 */
export function isOwnedByController(child: RawResource, parent: OwnerIdentity): boolean {
	if (!parent.uid) return false;
	const refs = child.metadata?.ownerReferences;
	if (!Array.isArray(refs) || !parent.kind || !parent.apiVersion) return false;
	const childNs = child.metadata?.namespace || '';
	const parentNs = parent.namespace || '';
	if (parentNs && childNs !== parentNs) return false;
	return refs.some(
		(ref) =>
			Boolean(ref) &&
			ref.controller === true &&
			ref.kind === parent.kind &&
			ref.apiVersion === parent.apiVersion &&
			typeof ref.uid === 'string' &&
			ref.uid.length > 0 &&
			ref.uid === parent.uid
	);
}

/**
 * Lists namespaced resources page by page with explicit item/page caps and duplicate-token guards.
 */
export async function fetchBoundedNamespaceResources(
	clusterId: string,
	resource: ResourceKind,
	namespace: string,
	signal?: AbortSignal,
	loc: AppLocale = get(localeStore)
): Promise<BoundedResourceResult> {
	const items: RawResource[] = [];
	const seenTokens = new Set<string>();
	let continueToken: string | undefined;
	let pageCount = 0;

	while (true) {
		if (signal?.aborted) {
			throw new DOMException('Aborted', 'AbortError');
		}
		const page: ResourceListResponse = await api.getResourcesPage(
			clusterId,
			resource,
			namespace,
			continueToken,
			signal
		);
		if (signal?.aborted) {
			throw new DOMException('Aborted', 'AbortError');
		}
		pageCount++;

		if (Array.isArray(page.items) && page.items.length > 0) {
			const remaining = MAX_RELATION_ITEMS - items.length;
			if (page.items.length > remaining) {
				items.push(...page.items.slice(0, remaining));
				return {
					items,
					truncated: true,
					truncationReason: tr(
						loc,
						`Показаны первые ${MAX_RELATION_ITEMS} объектов: достигнут лимит загрузки для карточки.`,
						`Showing the first ${MAX_RELATION_ITEMS} resources: inspector load limit reached.`
					)
				};
			}
			items.push(...page.items);
		}

		const nextToken = typeof page.continue === 'string' ? page.continue.trim() : '';
		if (!nextToken) {
			return { items, truncated: false };
		}
		if (seenTokens.has(nextToken)) {
			return {
				items,
				truncated: true,
				truncationReason: tr(
					loc,
					'Сервер повторил токен пагинации: список может быть неполным.',
					'Server repeated pagination token: list may be incomplete.'
				)
			};
		}
		if (pageCount >= MAX_RELATION_PAGES) {
			return {
				items,
				truncated: true,
				truncationReason: tr(
					loc,
					`Загружено ${MAX_RELATION_PAGES} страниц: показана только часть списка.`,
					`Loaded ${MAX_RELATION_PAGES} pages: showing only part of the list.`
				)
			};
		}
		seenTokens.add(nextToken);
		continueToken = nextToken;
	}
}

export function formatRelationError(
	err: unknown,
	resourceLabel: string,
	loc: AppLocale = get(localeStore)
): RelationError {
	if (err instanceof ApiClientError) {
		if (err.status === 403) {
			return {
				forbidden: true,
				message: tr(
					loc,
					`Недостаточно прав (403 Forbidden) для чтения ${resourceLabel} в этом namespace.`,
					`Insufficient permissions (403 Forbidden) to read ${resourceLabel} in this namespace.`
				)
			};
		}
		if (err.status === 401) {
			return {
				forbidden: false,
				message: tr(
					loc,
					'Сессия Nodus не подтверждена (401). Повторите запрос.',
					'Nodus session is not authenticated (401). Retry the request.'
				)
			};
		}
		if (err.code === 'TLS_ERROR') {
			return {
				forbidden: false,
				message: tr(
					loc,
					`Ошибка TLS-соединения при чтении ${resourceLabel}.`,
					`TLS connection error while reading ${resourceLabel}.`
				)
			};
		}
		if (err.code === 'UNREACHABLE') {
			return {
				forbidden: false,
				message: tr(
					loc,
					`Кластер недоступен при чтении ${resourceLabel}.`,
					`Cluster is unreachable while reading ${resourceLabel}.`
				)
			};
		}
	}
	return {
		forbidden: false,
		message: tr(
			loc,
			`Не удалось загрузить ${resourceLabel}. Повторите попытку позже.`,
			`Failed to load ${resourceLabel}. Try again later.`
		)
	};
}

function resolvePodReadyCondition(pod: RawResource): {
	status: 'True' | 'False' | 'Unknown' | 'Completed';
	text: string;
	readyClass: string;
} {
	const podStatus = fields(pod.status);
	const phase = typeof podStatus.phase === 'string' ? podStatus.phase : '';
	const conds = Array.isArray(podStatus.conditions) ? podStatus.conditions : [];
	const readyCond = conds.find((c) => fields(c).type === 'Ready');
	const condStatus = readyCond ? fields(readyCond).status : undefined;

	if (condStatus === 'True') {
		return { status: 'True', text: 'Ready: True', readyClass: 'status-running' };
	}
	if (condStatus === 'False') {
		return {
			status: 'False',
			text: phase === 'Succeeded' ? 'Ready: False (Completed)' : 'Ready: False',
			readyClass: phase === 'Succeeded' ? 'status-muted' : 'status-warn'
		};
	}
	if (phase === 'Succeeded' && !condStatus) {
		return { status: 'Completed', text: 'Ready: — (Completed)', readyClass: 'status-muted' };
	}
	return {
		status: 'Unknown',
		text: 'Ready: Unknown',
		readyClass: condStatus === 'Unknown' ? 'status-warn' : 'status-muted'
	};
}

function reportedPodRestarts(pod: RawResource): number | null {
	const status = fields(pod.status);
	let total = 0;
	let hasAny = false;
	for (const key of ['containerStatuses', 'initContainerStatuses'] as const) {
		const list = status[key];
		if (!Array.isArray(list)) continue;
		for (const item of list) {
			const cs = fields(item);
			if (typeof cs.restartCount === 'number') {
				total += cs.restartCount;
				hasAny = true;
			}
		}
	}
	return hasAny ? total : null;
}

export function buildRelatedPodView(
	clusterId: string,
	pod: RawResource,
	loc: AppLocale = get(localeStore)
): RelatedPodView {
	const name = pod.metadata?.name || '—';
	const namespace = pod.metadata?.namespace;
	const uid = pod.metadata?.uid || `${namespace || ''}/${name}`;

	const rawStatus = calculatePodStatus(pod);
	const statusText =
		rawStatus.status === 'Running' && rawStatus.statusClass === 'status-warn'
			? 'Not ready'
			: rawStatus.status;
	const summary = summarizePodOverview(pod, loc);
	const readyCond = resolvePodReadyCondition(pod);

	const primaryObs = summary.observations.find((o) => o.severity !== 'info');
	let detailText = '';
	if (primaryObs) {
		detailText = primaryObs.title;
	} else if (readyCond.status === 'Unknown' && summary.healthKind === 'unknown') {
		detailText = tr(loc, 'Состояние Ready не подтверждено', 'Ready state unconfirmed');
	}

	let severityRank = 3;
	if (
		rawStatus.statusClass === 'status-error' ||
		summary.observations.some((o) => o.severity === 'error')
	) {
		severityRank = 0;
	} else if (
		summary.healthKind === 'problem' ||
		readyCond.status === 'False' ||
		rawStatus.statusClass === 'status-warn'
	) {
		severityRank = 1;
	} else if (summary.healthKind === 'unknown' || readyCond.status === 'Unknown') {
		severityRank = 2;
	} else if (summary.healthKind === 'completed') {
		severityRank = 4;
	}

	const podPath = resourceReferencePath(
		clusterId,
		{ apiVersion: 'v1', kind: 'Pod', name },
		namespace
	);
	const eventsPath = podPath ? `${podPath}?tab=events` : null;

	const containers = getPodContainers(pod);
	const multiContainer = containers.length > 1;
	const orderedContainers = [...containers].sort((a, b) => {
		if (primaryObs?.container === a.name && primaryObs?.container !== b.name) return -1;
		if (primaryObs?.container === b.name && primaryObs?.container !== a.name) return 1;
		return 0;
	});

	const logTargets: PodLogTarget[] = [];
	let firstUnavailableReason: string | undefined;

	if (podPath) {
		for (const c of orderedContainers) {
			const containerLabel = `${c.init ? 'init/' : ''}${c.name}`;
			const curr = currentLogAvailability(pod, c.name, loc);
			if (curr.available) {
				logTargets.push({
					mode: 'current',
					label: multiContainer
						? tr(loc, `Логи: ${containerLabel}`, `Logs: ${containerLabel}`)
						: tr(loc, `Логи (${containerLabel})`, `Logs (${containerLabel})`),
					href: `${podPath}?tab=logs&container=${encodeURIComponent(c.name)}`
				});
			} else if (!firstUnavailableReason) {
				firstUnavailableReason = curr.reason;
			}

			const prev = previousLogAvailability(pod, c.name, loc);
			if (prev.available) {
				logTargets.push({
					mode: 'previous',
					label: multiContainer
						? tr(loc, `Предыдущие: ${containerLabel}`, `Previous: ${containerLabel}`)
						: tr(loc, `Предыдущие (${containerLabel})`, `Previous (${containerLabel})`),
					reason: prev.reason,
					href: `${podPath}?tab=logs&container=${encodeURIComponent(c.name)}&logMode=previous`
				});
			}
		}
	}

	return {
		name,
		uid,
		statusText,
		statusClass: rawStatus.statusClass,
		readyText: readyCond.text,
		readyClass: readyCond.readyClass,
		detailText,
		restarts: reportedPodRestarts(pod),
		severityRank,
		podPath,
		eventsPath,
		logTargets,
		logUnavailableReason:
			logTargets.length === 0
				? firstUnavailableReason || tr(loc, 'Текущие и предыдущие логи недоступны.', 'Live and previous logs are unavailable.')
				: undefined
	};
}

function revisionNumber(rs: RawResource): number {
	const raw = rs.metadata?.annotations?.['deployment.kubernetes.io/revision'];
	if (!raw) return -1;
	const n = Number.parseInt(raw, 10);
	return Number.isFinite(n) ? n : -1;
}

export interface OwnedHierarchy {
	ownedReplicaSets: RawResource[];
	podsByRsUid: Map<string, RawResource[]>;
}

/**
 * Extracts strictly controller-owned ReplicaSets and Pods for a Deployment.
 * Requires non-empty UIDs and matching namespace/apiVersion/kind.
 */
export function findOwnedHierarchy(
	deployment: RawResource,
	allReplicaSets: RawResource[],
	allPods: RawResource[] | null
): OwnedHierarchy {
	const namespace = deployment.metadata?.namespace || '';
	const parentDeployment: OwnerIdentity = {
		kind: deployment.kind || 'Deployment',
		apiVersion: deployment.apiVersion || 'apps/v1',
		uid: deployment.metadata?.uid,
		namespace
	};

	const ownedReplicaSets = allReplicaSets.filter((rs) => isOwnedByController(rs, parentDeployment));
	const ownedRsUids = new Set(
		ownedReplicaSets
			.map((rs) => rs.metadata?.uid)
			.filter((uid): uid is string => typeof uid === 'string' && uid.length > 0)
	);

	// Group Pods in one pass by exact controller ReplicaSet UID, kind, apiVersion, and namespace.
	const podsByRsUid = new Map<string, RawResource[]>();
	if (allPods && ownedRsUids.size > 0) {
		const rsOwnerShape = {
			kind: 'ReplicaSet',
			apiVersion: 'apps/v1',
			namespace
		};
		for (const pod of allPods) {
			const controllerUid = findControllerUid(pod, rsOwnerShape);
			if (!controllerUid || !ownedRsUids.has(controllerUid)) continue;
			let list = podsByRsUid.get(controllerUid);
			if (!list) {
				list = [];
				podsByRsUid.set(controllerUid, list);
			}
			list.push(pod);
		}
	}

	return { ownedReplicaSets, podsByRsUid };
}

export function buildRelatedReplicaSets(
	clusterId: string,
	deployment: RawResource,
	allReplicaSets: RawResource[],
	allPods: RawResource[] | null,
	loc: AppLocale = get(localeStore)
): RelatedReplicaSetView[] {
	const namespace = deployment.metadata?.namespace || '';
	const { ownedReplicaSets: ownedRS, podsByRsUid } = findOwnedHierarchy(
		deployment,
		allReplicaSets,
		allPods
	);

	const entries = ownedRS.map((rs) => {
		const spec = fields(rs.spec);
		const status = fields(rs.status);
		const desired = typeof spec.replicas === 'number' ? spec.replicas : null;
		// Kubernetes apps/v1 ReplicaSetStatus marks readyReplicas with json:"omitempty"
		// while status.replicas is always present; omitted readyReplicas on a valid status means 0.
		const ready =
			typeof status.readyReplicas === 'number'
				? status.readyReplicas
				: typeof status.replicas === 'number'
					? 0
					: null;

		const rsUid = rs.metadata?.uid;
		const rawPods = rsUid ? (podsByRsUid.get(rsUid) ?? []) : [];
		const pods = rawPods.map((pod) => buildRelatedPodView(clusterId, pod, loc));
		pods.sort((a, b) => a.severityRank - b.severityRank || a.name.localeCompare(b.name));

		const notReadyDesired = desired !== null && desired > 0 && (ready === null || ready < desired);
		const hasProblem = notReadyDesired || pods.some((p) => p.severityRank <= 2);

		let readyClass = 'status-muted';
		if (desired !== null && ready !== null) {
			if (desired === 0 && ready === 0) {
				readyClass = 'status-muted';
			} else if (ready >= desired) {
				readyClass = 'status-running';
			} else {
				readyClass = 'status-warn';
			}
		} else if (desired !== null && desired > 0) {
			readyClass = 'status-warn';
		}

		const name = rs.metadata?.name || '—';
		const view: RelatedReplicaSetView = {
			name,
			uid: rsUid || `${namespace}/${name}`,
			revision: rs.metadata?.annotations?.['deployment.kubernetes.io/revision'] || '',
			desired,
			ready,
			readyClass,
			hasProblem,
			rsPath: resourceReferencePath(
				clusterId,
				{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name },
				namespace
			),
			pods
		};

		return { rs, view };
	});

	entries.sort((a, b) => {
		if (a.view.hasProblem !== b.view.hasProblem) return a.view.hasProblem ? -1 : 1;
		const aActive = (a.view.desired ?? 0) > 0 || a.view.pods.length > 0;
		const bActive = (b.view.desired ?? 0) > 0 || b.view.pods.length > 0;
		if (aActive !== bActive) return aActive ? -1 : 1;
		const revDiff = revisionNumber(b.rs) - revisionNumber(a.rs);
		if (revDiff !== 0) return revDiff;
		const tA = new Date(a.rs.metadata?.creationTimestamp || 0).getTime();
		const tB = new Date(b.rs.metadata?.creationTimestamp || 0).getTime();
		if (tA !== tB) return tB - tA;
		return a.view.name.localeCompare(b.view.name);
	});

	return entries.map((entry) => entry.view);
}

export async function loadDeploymentRelations(
	clusterId: string,
	deployment: RawResource,
	signal?: AbortSignal,
	loc: AppLocale = get(localeStore)
): Promise<DeploymentRelationsResult> {
	const namespace = deployment.metadata?.namespace || '';
	const deploymentUid = deployment.metadata?.uid || '';

	if (!clusterId || !namespace || !deploymentUid) {
		return {
			namespace,
			deploymentUid,
			fetchedAt: new Date().toISOString(),
			replicaSets: [],
			replicaSetsTruncated: false,
			replicaSetsError: {
				forbidden: false,
				message: tr(
					loc,
					'Недостаточно идентификаторов Deployment (namespace/UID) для построения цепочки.',
					'Insufficient Deployment identifiers (namespace/UID) to build relation chain.'
				)
			},
			podsAvailable: false,
			podsTruncated: false
		};
	}

	const [rsSettled, podsSettled] = await Promise.allSettled([
		fetchBoundedNamespaceResources(clusterId, 'replicasets', namespace, signal, loc),
		fetchBoundedNamespaceResources(clusterId, 'pods', namespace, signal, loc)
	]);

	if (signal?.aborted) {
		throw new DOMException('Aborted', 'AbortError');
	}

	const fetchedAt = new Date().toISOString();

	if (rsSettled.status === 'rejected') {
		if ((rsSettled.reason as any)?.name === 'AbortError') {
			throw rsSettled.reason;
		}
		const podsError =
			podsSettled.status === 'rejected' && (podsSettled.reason as any)?.name !== 'AbortError'
				? formatRelationError(podsSettled.reason, 'Pods', loc)
				: undefined;
		return {
			namespace,
			deploymentUid,
			fetchedAt,
			replicaSets: [],
			replicaSetsTruncated: false,
			replicaSetsError: formatRelationError(rsSettled.reason, 'ReplicaSets', loc),
			podsAvailable: false,
			podsTruncated: false,
			podsError
		};
	}

	const rsData = rsSettled.value;
	let podsData: BoundedResourceResult | null = null;
	let podsError: RelationError | undefined;

	if (podsSettled.status === 'fulfilled') {
		podsData = podsSettled.value;
	} else {
		if ((podsSettled.reason as any)?.name === 'AbortError') {
			throw podsSettled.reason;
		}
		podsError = formatRelationError(podsSettled.reason, 'Pods', loc);
	}

	const replicaSets = buildRelatedReplicaSets(
		clusterId,
		deployment,
		rsData.items,
		podsData ? podsData.items : null,
		loc
	);

	return {
		namespace,
		deploymentUid,
		fetchedAt,
		replicaSets,
		replicaSetsTruncated: rsData.truncated,
		replicaSetsTruncationReason: rsData.truncationReason,
		podsAvailable: podsData !== null,
		podsTruncated: podsData?.truncated ?? false,
		podsTruncationReason: podsData?.truncationReason,
		podsError
	};
}
