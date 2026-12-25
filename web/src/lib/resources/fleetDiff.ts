import { ApiClientError } from '$lib/api/client';
import type { FleetSnapshot, FleetSource } from '$lib/api/fleet';
import type { ClusterSummary } from '$lib/api/types';
import { tr, type AppLocale } from '$lib/i18n';

export type FleetFieldStatus = 'added' | 'removed' | 'changed' | 'unchanged';

export interface FleetFieldDiffRow {
	path: string;
	leftValue?: string;
	rightValue?: string;
	status: FleetFieldStatus;
}

export interface FleetDiffResult {
	rows: FleetFieldDiffRow[];
	added: number;
	removed: number;
	changed: number;
	unchanged: number;
	total: number;
	identical: boolean;
}

export interface FleetInventorySuggestions {
	namespaces: string[];
	deployments: string[];
	status: FleetSource | 'missing';
}

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const DNS_SUBDOMAIN_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;

function compareText(a: string, b: string): number {
	return a < b ? -1 : a > b ? 1 : 0;
}

export function isValidFleetNamespace(raw: string): boolean {
	const value = raw.trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

export function isValidFleetDeploymentName(raw: string): boolean {
	const value = raw.trim();
	return value.length >= 1 && value.length <= 253 && DNS_SUBDOMAIN_RE.test(value);
}

export function isSameFleetTarget(
	leftClusterId: string,
	leftNamespace: string,
	leftName: string,
	rightClusterId: string,
	rightNamespace: string,
	rightName: string
): boolean {
	return (
		leftClusterId.length > 0 &&
		leftClusterId === rightClusterId &&
		leftNamespace.trim() === rightNamespace.trim() &&
		leftName.trim() === rightName.trim()
	);
}

export function clusterOptionLabel(cluster: ClusterSummary, allClusters: ClusterSummary[]): string {
	const base = cluster.displayName || cluster.context || cluster.id;
	const sameName = allClusters.filter(
		(item) => (item.displayName || item.context || item.id) === base
	);
	if (sameName.length <= 1) {
		return base;
	}
	const ctx = cluster.context || cluster.id;
	const sameNameAndCtx = sameName.filter((item) => (item.context || item.id) === ctx);
	if (sameNameAndCtx.length > 1 && ctx !== cluster.id) {
		return `${base} (${ctx} · ${cluster.id})`;
	}
	return `${base} (${ctx})`;
}

export function extractInventorySuggestions(
	snapshot: FleetSnapshot | undefined,
	namespaceInput: string
): FleetInventorySuggestions {
	if (!snapshot) {
		return { namespaces: [], deployments: [], status: 'missing' };
	}
	const depStatus = snapshot.sources.deployments;
	if (depStatus !== 'ok') {
		return { namespaces: [], deployments: [], status: depStatus };
	}
	const nsSet = new Set<string>();
	const depSet = new Set<string>();
	const nsFilter = namespaceInput.trim();
	for (const item of snapshot.items) {
		if (item.kind !== 'deployments') continue;
		if (item.namespace) nsSet.add(item.namespace);
		if (!nsFilter || item.namespace === nsFilter) {
			if (item.name) depSet.add(item.name);
		}
	}
	return {
		namespaces: Array.from(nsSet).sort(compareText),
		deployments: Array.from(depSet).sort(compareText),
		status: 'ok'
	};
}

export function diffFleetFields(
	left: Record<string, string>,
	right: Record<string, string>
): FleetDiffResult {
	const keys = new Set<string>([...Object.keys(left), ...Object.keys(right)]);
	const sortedKeys = Array.from(keys).sort(compareText);
	const rows: FleetFieldDiffRow[] = [];
	let added = 0;
	let removed = 0;
	let changed = 0;
	let unchanged = 0;

	for (const path of sortedKeys) {
		const hasLeft = Object.prototype.hasOwnProperty.call(left, path) && left[path] !== undefined;
		const hasRight = Object.prototype.hasOwnProperty.call(right, path) && right[path] !== undefined;
		const leftValue = hasLeft ? left[path] : undefined;
		const rightValue = hasRight ? right[path] : undefined;

		let status: FleetFieldStatus;
		if (!hasLeft && hasRight) {
			status = 'added';
			added++;
		} else if (hasLeft && !hasRight) {
			status = 'removed';
			removed++;
		} else if (leftValue !== rightValue) {
			status = 'changed';
			changed++;
		} else {
			status = 'unchanged';
			unchanged++;
		}

		rows.push({ path, leftValue, rightValue, status });
	}

	return {
		rows,
		added,
		removed,
		changed,
		unchanged,
		total: rows.length,
		identical: added === 0 && removed === 0 && changed === 0
	};
}

export function deploymentHref(clusterId: string, namespace: string, name: string): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/deployments/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
}

export function isAbortError(err: unknown): boolean {
	return (
		(err instanceof DOMException && err.name === 'AbortError') ||
		(err instanceof Error && err.name === 'AbortError')
	);
}

export function fleetDeploymentErrorMessage(err: unknown, loc: AppLocale): string {
	if (err instanceof ApiClientError) {
		if (err.status === 400) {
			return tr(loc, 'Некорректные параметры запроса.', 'Invalid request parameters.');
		}
		if (err.status === 401) {
			return tr(loc, 'Требуется авторизация для доступа к кластеру.', 'Authentication required for this cluster.');
		}
		if (err.status === 403) {
			return tr(loc, 'Нет прав на чтение этого Deployment (403).', 'Forbidden to read this Deployment (403).');
		}
		if (err.status === 404) {
			return tr(loc, 'Deployment или подключение не найдены (404).', 'Deployment or connection not found (404).');
		}
		if (err.status === 429) {
			return tr(loc, 'Превышен лимит запросов (429).', 'Request limit exceeded (429).');
		}
		if (err.status === 502 || err.status === 503 || err.status === 504) {
			return tr(
				loc,
				`Кластер временно недоступен или ответ превысил лимит (${err.status}).`,
				`Cluster is unavailable or response exceeded limit (${err.status}).`
			);
		}
	}
	return tr(loc, 'Не удалось загрузить Deployment.', 'Failed to load Deployment.');
}
