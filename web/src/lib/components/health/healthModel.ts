import {
	HEALTH_SOURCE_KEYS,
	type HealthIssue,
	type HealthResource,
	type HealthRestart,
	type HealthSeverity,
	type HealthSnapshot,
	type HealthSource
} from '../../api/clusterHealth';
import { tr, type AppLocale } from '../../i18n';

const SEVERITY_RANK: Record<HealthSeverity, number> = {
	critical: 0,
	warning: 1
};

const RESOURCE_RANK: Record<HealthResource, number> = {
	nodes: 0,
	deployments: 1,
	statefulsets: 2,
	jobs: 3,
	pods: 4,
	persistentvolumeclaims: 5
};

const SAFE_REASON_RE = /^[A-Za-z][A-Za-z0-9._-]{0,63}$/;

export const HEALTH_RESOURCES: readonly HealthResource[] = HEALTH_SOURCE_KEYS;

export function issueKey(issue: HealthIssue): string {
	return `${issue.resource}\0${issue.namespace}\0${issue.name}\0${issue.uid}\0${issue.reason}`;
}

export function restartPodKey(entry: Pick<HealthRestart, 'namespace' | 'name' | 'uid'>): string {
	return `${entry.namespace}\0${entry.name}\0${entry.uid}`;
}

export function buildRestartMap(restarts: readonly HealthRestart[]): Map<string, number> {
	const map = new Map<string, number>();
	for (const r of restarts) {
		map.set(restartPodKey(r), r.count);
	}
	return map;
}

export function issueHref(clusterId: string, issue: HealthIssue): string {
	const cSeg = encodeURIComponent(clusterId);
	const nsSeg = issue.resource === 'nodes' ? '_cluster' : encodeURIComponent(issue.namespace);
	return `/c/${cSeg}/resources/${issue.resource}/${nsSeg}/${encodeURIComponent(issue.name)}`;
}

export function restartHref(clusterId: string, entry: Pick<HealthRestart, 'namespace' | 'name'>): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(entry.namespace)}/${encodeURIComponent(entry.name)}`;
}

export function degradedHealthSources(
	sources: HealthSnapshot['sources']
): Array<{ key: HealthResource; status: HealthSource }> {
	const out: Array<{ key: HealthResource; status: HealthSource }> = [];
	for (const key of HEALTH_SOURCE_KEYS) {
		if (sources[key] !== 'ok') {
			out.push({ key, status: sources[key] });
		}
	}
	return out;
}

export function hasAnyReadableHealthSource(sources: HealthSnapshot['sources']): boolean {
	return HEALTH_SOURCE_KEYS.some((key) => sources[key] === 'ok');
}

export function sortHealthIssues(issues: readonly HealthIssue[]): HealthIssue[] {
	return [...issues].sort((a, b) => {
		const sev = SEVERITY_RANK[a.severity] - SEVERITY_RANK[b.severity];
		if (sev !== 0) return sev;
		const res = RESOURCE_RANK[a.resource] - RESOURCE_RANK[b.resource];
		if (res !== 0) return res;
		const ns = a.namespace.localeCompare(b.namespace);
		if (ns !== 0) return ns;
		const name = a.name.localeCompare(b.name);
		if (name !== 0) return name;
		const uid = a.uid.localeCompare(b.uid);
		if (uid !== 0) return uid;
		return a.reason.localeCompare(b.reason);
	});
}

export function filterHealthIssues(
	issues: readonly HealthIssue[],
	query: string,
	severityFilter: 'all' | HealthSeverity,
	resourceFilter: 'all' | HealthResource
): HealthIssue[] {
	const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
	const filtered = issues.filter((issue) => {
		if (severityFilter !== 'all' && issue.severity !== severityFilter) return false;
		if (resourceFilter !== 'all' && issue.resource !== resourceFilter) return false;
		if (tokens.length === 0) return true;
		const haystack = [
			issue.resource,
			issue.namespace || 'cluster',
			issue.name,
			issue.uid,
			issue.reason,
			issue.severity
		]
			.join(' ')
			.toLowerCase();
		return tokens.every((token) => haystack.includes(token));
	});
	return sortHealthIssues(filtered);
}

export function healthSeverityLabel(severity: HealthSeverity, loc: AppLocale): string {
	return severity === 'critical'
		? tr(loc, 'Критично', 'Critical')
		: tr(loc, 'Предупреждение', 'Warning');
}

export function healthResourceLabel(resource: HealthResource, loc: AppLocale): string {
	switch (resource) {
		case 'nodes':
			return tr(loc, 'Узлы', 'Nodes');
		case 'pods':
			return 'Pods';
		case 'deployments':
			return 'Deployments';
		case 'statefulsets':
			return 'StatefulSets';
		case 'jobs':
			return 'Jobs';
		case 'persistentvolumeclaims':
			return 'PVCs';
	}
}

export function healthSourceStatusLabel(status: HealthSource, loc: AppLocale): string {
	switch (status) {
		case 'ok':
			return tr(loc, 'доступно', 'ok');
		case 'forbidden':
			return tr(loc, 'нет прав', 'forbidden');
		case 'unavailable':
			return tr(loc, 'недоступно', 'unavailable');
		case 'limit':
			return tr(loc, 'лимит', 'limit');
	}
}

export function sanitizeDisplayReason(raw: string): string {
	const trimmed = raw.trim();
	return SAFE_REASON_RE.test(trimmed) ? trimmed : 'UnknownReason';
}

export function healthReasonDescription(reason: string, loc: AppLocale): string {
	switch (reason) {
		case 'NotReady':
			return tr(loc, 'Объект не готов', 'Resource is not ready');
		case 'NodeStatusUnknown':
			return tr(loc, 'Статус узла неизвестен', 'Node status unknown');
		case 'MemoryPressure':
			return tr(loc, 'Нехватка памяти на узле', 'Node memory pressure');
		case 'DiskPressure':
			return tr(loc, 'Нехватка диска на узле', 'Node disk pressure');
		case 'PIDPressure':
			return tr(loc, 'Нехватка PID на узле', 'Node PID pressure');
		case 'NetworkUnavailable':
			return tr(loc, 'Сеть узла недоступна', 'Node network unavailable');
		case 'CrashLoopBackOff':
			return tr(loc, 'Контейнер циклически падает', 'Container crash loop');
		case 'ImagePullBackOff':
		case 'ErrImagePull':
		case 'InvalidImageName':
		case 'ErrImageNeverPull':
		case 'ImageInspectError':
		case 'RegistryUnavailable':
			return tr(loc, 'Ошибка загрузки образа', 'Image pull failure');
		case 'CreateContainerConfigError':
		case 'CreateContainerError':
		case 'CreateContainerTimeout':
		case 'RunContainerError':
		case 'StartError':
		case 'ContainerCannotRun':
			return tr(loc, 'Ошибка запуска контейнера', 'Container start failure');
		case 'OOMKilled':
			return tr(loc, 'Завершён по нехватке памяти', 'Out of memory killed');
		case 'Unschedulable':
		case 'SchedulingGated':
		case 'SchedulerError':
			return tr(loc, 'Не удаётся запланировать на узел', 'Cannot be scheduled');
		case 'PendingStuck':
			return tr(loc, 'Долго остаётся в Pending', 'Stuck in Pending');
		case 'ProgressDeadlineExceeded':
		case 'ReplicaSetCreateError':
			return tr(loc, 'Выкатка остановлена', 'Rollout stalled');
		case 'RolloutNotProgressing':
			return tr(loc, 'Выкатка не продвигается', 'Rollout not progressing');
		case 'MinimumReplicasUnavailable':
		case 'ReplicasUnavailable':
			return tr(loc, 'Не хватает доступных реплик', 'Desired replicas unmet');
		case 'RolloutIncomplete':
			return tr(loc, 'Обновление ревизии не завершено', 'Revision rollout incomplete');
		case 'BackoffLimitExceeded':
		case 'DeadlineExceeded':
		case 'FailureTarget':
		case 'PodFailurePolicy':
		case 'JobFailed':
			return tr(loc, 'Job завершилась с ошибкой', 'Job failed');
		case 'VolumeLost':
			return tr(loc, 'Том потерян', 'Volume lost');
		case 'PodFailed':
		case 'ContainerTerminated':
		case 'Error':
		case 'Evicted':
		case 'NodeLost':
			return tr(loc, 'Под завершился с ошибкой', 'Pod terminated with failure');
		case 'PodUnknown':
			return tr(loc, 'Состояние пода неизвестно', 'Pod phase unknown');
		case 'ContainerError':
		case 'ContainerWaiting':
			return tr(loc, 'Проблема состояния контейнера', 'Container state issue');
		default:
			return tr(loc, 'Обнаружена проблема', 'Issue detected');
	}
}

export function formatHealthTimestamp(ms: number, loc: AppLocale): string {
	if (!Number.isFinite(ms) || ms <= 0) {
		return tr(loc, 'время неизвестно', 'time unknown');
	}
	try {
		return new Date(ms).toLocaleString(loc === 'en' ? 'en-US' : 'ru-RU', {
			month: '2-digit',
			day: '2-digit',
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit',
			hour12: false
		});
	} catch {
		return tr(loc, 'время неизвестно', 'time unknown');
	}
}
