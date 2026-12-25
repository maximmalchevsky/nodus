import { get } from 'svelte/store';
import type { RawResource } from '../api/types';
import { localeStore, tr, type AppLocale } from '../i18n';
import {
	fetchBoundedNamespaceResources,
	findOwnedHierarchy,
	formatRelationError,
	type BoundedResourceResult,
	type RelationError
} from './deploymentRelations';
import {
	currentLogAvailability,
	getPodContainers,
	previousLogAvailability
} from './podDiagnostics';
import { resourceReferencePath } from './resourceLinks';
import { calculatePodStatus, podStatusLabel } from './schemaRegistry';

/**
 * UI limit per Deployment logs tab.
 * Backend WSSession enforces MaxSubscriptions = 8 across the entire WebSocket session
 * (resource list watches share the same connection), so capping Deployment log sources at 4
 * preserves headroom for active watches and clean unsubscribe/subscribe transitions.
 */
export const MAX_DEPLOYMENT_LOG_SOURCES = 4;
export const SERVER_MAX_WS_SUBSCRIPTIONS = 8;

export interface DeploymentLogCandidate {
	key: string;
	podName: string;
	podUid: string;
	namespace: string;
	container: string;
	init: boolean;
	image: string;
	rsName: string;
	rsUid: string;
	rsRevision: string;
	podStatusText: string;
	podStatusClass: string;
	canStream: boolean;
	unavailableReason?: string;
	podPath: string | null;
	eventsPath: string | null;
	previousLogPath: string | null;
	previousLogReason?: string;
}

export interface DeploymentLogSourcesResult {
	namespace: string;
	deploymentUid: string;
	fetchedAt: string;
	candidates: DeploymentLogCandidate[];
	replicaSetsCount: number;
	replicaSetsTruncated: boolean;
	replicaSetsTruncationReason?: string;
	replicaSetsError?: RelationError;
	podsAvailable: boolean;
	podsTruncated: boolean;
	podsTruncationReason?: string;
	podsError?: RelationError;
}

export type LogSourceStreamStatus =
	| 'connecting'
	| 'active'
	| 'reconnecting'
	| 'eof'
	| 'error'
	| 'stale';

export interface ActiveLogSourceState {
	key: string;
	podName: string;
	podUid: string;
	namespace: string;
	container: string;
	init: boolean;
	rsName: string;
	colorIndex: number;
	subId: string | null;
	status: LogSourceStreamStatus;
	errorMessage?: string;
	droppedLines: number;
	lineCount: number;
	reconnectedWithPossibleGap?: boolean;
}

export function makeLogSourceKey(podUid: string, container: string): string {
	return `${podUid}:${container}`;
}

export function formatLogStreamError(err: unknown, loc: AppLocale = get(localeStore)): string {
	const detail = err && typeof err === 'object' ? (err as Record<string, unknown>) : null;
	const code = typeof detail?.code === 'string' ? detail.code : '';
	const rawMessage = typeof detail?.message === 'string' ? detail.message : '';

	if (code === 'LIMIT_EXCEEDED') {
		return tr(
			loc,
			`Достигнут лимит подписок WebSocket (${SERVER_MAX_WS_SUBSCRIPTIONS} на сессию). Отключите один из источников.`,
			`WebSocket subscription limit reached (${SERVER_MAX_WS_SUBSCRIPTIONS} per session). Disconnect one of the sources.`
		);
	}
	if (code === 'FORBIDDEN') {
		return tr(
			loc,
			'Недостаточно прав (403 Forbidden) для чтения логов этого контейнера.',
			'Insufficient permissions (403 Forbidden) to read logs for this container.'
		);
	}
	if (code === 'UNAUTHORIZED') {
		return tr(loc, 'Сессия Nodus не подтверждена (401).', 'Nodus session is not authenticated (401).');
	}
	if (code === 'NOT_FOUND') {
		if (rawMessage.toLowerCase().includes('uid mismatch')) {
			return tr(
				loc,
				'UID Pod изменился (объект пересоздан с тем же именем) — поток остановлен.',
				'Pod UID changed (resource was recreated with the same name) — stream stopped.'
			);
		}
		return tr(loc, 'Pod или контейнер не найден в кластере.', 'Pod or container was not found in the cluster.');
	}
	if (code === 'INVALID_REQUEST') {
		if (rawMessage.toLowerCase().includes('waiting') || rawMessage.toLowerCase().includes('pending')) {
			return tr(
				loc,
				'Контейнер не запущен — текущий поток логов недоступен.',
				'Container is not running — live log stream is unavailable.'
			);
		}
		return tr(loc, 'Некорректные параметры подписки на логи.', 'Invalid log subscription parameters.');
	}
	if (code === 'TLS_ERROR') {
		return tr(
			loc,
			'Ошибка TLS-соединения с кластером при чтении логов.',
			'TLS connection error with the cluster while reading logs.'
		);
	}
	if (code === 'UNREACHABLE') {
		return tr(
			loc,
			'Кластер недоступен при подключении к потоку логов.',
			'Cluster is unreachable while connecting to log stream.'
		);
	}
	if (code === 'INTERNAL') {
		return tr(
			loc,
			'Внутренняя ошибка сервера при чтении потока логов.',
			'Internal server error while reading log stream.'
		);
	}
	return tr(loc, 'Ошибка потока логов.', 'Log stream error.');
}

export function buildPodLogCandidates(
	clusterId: string,
	pod: RawResource,
	loc: AppLocale = get(localeStore),
	owner?: Pick<DeploymentLogCandidate, 'rsName' | 'rsUid' | 'rsRevision'>,
	fallbackNamespace = ''
): DeploymentLogCandidate[] {
	const candidates: DeploymentLogCandidate[] = [];
	const podName = pod.metadata?.name || '—';
	const podUid = pod.metadata?.uid || '';
	const podNs = pod.metadata?.namespace || fallbackNamespace;
	const rawStatus = calculatePodStatus(pod);
	const podStatusText = podStatusLabel(rawStatus);
	const podPath = resourceReferencePath(
		clusterId,
		{ apiVersion: 'v1', kind: 'Pod', name: podName },
		podNs
	);
	const eventsPath = podPath ? `${podPath}?tab=events` : null;
	const containers = getPodContainers(pod);

	for (const c of containers) {
		const curr = currentLogAvailability(pod, c.name, loc);
		const prev = previousLogAvailability(pod, c.name, loc);
		const hasUid = podUid.length > 0;
		const canStream = hasUid && curr.available;
		const unavailableReason = !hasUid
			? tr(loc, 'У Pod отсутствует UID — подписка на поток невозможна.', 'Pod has no UID — cannot subscribe to stream.')
			: curr.available
				? undefined
				: curr.reason;

		candidates.push({
			key: hasUid ? makeLogSourceKey(podUid, c.name) : `no-uid:${podName}:${c.name}`,
			podName,
			podUid,
			namespace: podNs,
			container: c.name,
			init: c.init,
			image: typeof c.spec.image === 'string' ? c.spec.image : '',
			rsName: owner?.rsName ?? '',
			rsUid: owner?.rsUid ?? '',
			rsRevision: owner?.rsRevision ?? '',
			podStatusText,
			podStatusClass: rawStatus.statusClass,
			canStream,
			unavailableReason,
			podPath,
			eventsPath,
			previousLogPath:
				podPath && prev.available
					? `${podPath}?tab=logs&container=${encodeURIComponent(c.name)}&logMode=previous`
					: null,
			previousLogReason: prev.available ? prev.reason : undefined
		});
	}
	return candidates;
}

export function buildDeploymentLogCandidates(
	clusterId: string,
	deployment: RawResource,
	allReplicaSets: RawResource[],
	allPods: RawResource[] | null,
	loc: AppLocale = get(localeStore)
): { candidates: DeploymentLogCandidate[]; replicaSetsCount: number } {
	const namespace = deployment.metadata?.namespace || '';
	const { ownedReplicaSets, podsByRsUid } = findOwnedHierarchy(
		deployment,
		allReplicaSets,
		allPods
	);

	const candidates: DeploymentLogCandidate[] = [];
	const sortedRS = [...ownedReplicaSets].sort((a, b) => {
		const revA = Number.parseInt(a.metadata?.annotations?.['deployment.kubernetes.io/revision'] || '-1', 10);
		const revB = Number.parseInt(b.metadata?.annotations?.['deployment.kubernetes.io/revision'] || '-1', 10);
		if (Number.isFinite(revA) && Number.isFinite(revB) && revA !== revB) {
			return revB - revA;
		}
		return (a.metadata?.name || '').localeCompare(b.metadata?.name || '');
	});

	for (const rs of sortedRS) {
		const rsUid = rs.metadata?.uid || '';
		const rsName = rs.metadata?.name || '—';
		const rsRevision = rs.metadata?.annotations?.['deployment.kubernetes.io/revision'] || '';
		const rawPods = rsUid ? [...(podsByRsUid.get(rsUid) ?? [])] : [];
		rawPods.sort((a, b) => (a.metadata?.name || '').localeCompare(b.metadata?.name || ''));

		for (const pod of rawPods) {
			candidates.push(...buildPodLogCandidates(clusterId, pod, loc, { rsName, rsUid, rsRevision }, namespace));
		}
	}

	return { candidates, replicaSetsCount: ownedReplicaSets.length };
}

export async function loadDeploymentLogSources(
	clusterId: string,
	deployment: RawResource,
	signal?: AbortSignal,
	loc: AppLocale = get(localeStore)
): Promise<DeploymentLogSourcesResult> {
	const namespace = deployment.metadata?.namespace || '';
	const deploymentUid = deployment.metadata?.uid || '';

	if (!clusterId || !namespace || !deploymentUid) {
		return {
			namespace,
			deploymentUid,
			fetchedAt: new Date().toISOString(),
			candidates: [],
			replicaSetsCount: 0,
			replicaSetsTruncated: false,
			replicaSetsError: {
				forbidden: false,
				message: tr(
					loc,
					'Недостаточно идентификаторов Deployment (namespace/UID) для выбора источников логов.',
					'Insufficient Deployment identifiers (namespace/UID) to select log sources.'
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
			candidates: [],
			replicaSetsCount: 0,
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

	const { candidates, replicaSetsCount } = buildDeploymentLogCandidates(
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
		candidates,
		replicaSetsCount,
		replicaSetsTruncated: rsData.truncated,
		replicaSetsTruncationReason: rsData.truncationReason,
		podsAvailable: podsData !== null,
		podsTruncated: podsData?.truncated ?? false,
		podsTruncationReason: podsData?.truncationReason,
		podsError
	};
}
