import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type AccessSourceStatus = 'ok' | 'forbidden' | 'unavailable' | 'limit';
export type PolicyDirection = 'Ingress' | 'Egress';

export interface AccessRule {
	peers: string[];
	ports: string[];
}

export interface AccessPolicy {
	name: string;
	selector: string;
	types: PolicyDirection[];
	ingress: AccessRule[];
	egress: AccessRule[];
}

export interface AccessPod {
	name: string;
	serviceAccount: string;
	hostNetwork: boolean;
	ingress: string[];
	egress: string[];
}

export interface AccessGrant {
	verbs: string[];
	apiGroups: string[];
	resources: string[];
	resourceNames: string[];
	nonResourceURLs: string[];
}

export interface AccessBinding {
	name: string;
	kind: 'RoleBinding' | 'ClusterRoleBinding';
	roleKind: 'Role' | 'ClusterRole';
	roleName: string;
	subjects: string[];
	resolved: boolean;
	rules: AccessGrant[];
}

export interface AccessSources {
	policies: AccessSourceStatus;
	roleBindings: AccessSourceStatus;
	clusterRoleBindings: AccessSourceStatus;
	roles: AccessSourceStatus;
	clusterRoles: AccessSourceStatus;
}

export interface AccessSnapshot {
	namespace: string;
	asOf: number;
	pods: AccessPod[];
	policies: AccessPolicy[];
	bindings: AccessBinding[];
	sources: AccessSources;
}

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const SOURCE_STATUSES: readonly AccessSourceStatus[] = ['ok', 'forbidden', 'unavailable', 'limit'];

export function isValidAccessNamespace(raw: string | null | undefined): boolean {
	const value = raw?.trim() ?? '';
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

function invalidAccess(): ApiClientError {
	return new ApiClientError(502, 'INVALID_ACCESS', 'Invalid access snapshot response');
}

function asStringArray(raw: unknown): string[] {
	if (!Array.isArray(raw)) throw invalidAccess();
	for (const item of raw) {
		if (typeof item !== 'string') throw invalidAccess();
	}
	return raw as string[];
}

function asSourceStatus(raw: unknown): AccessSourceStatus {
	if (typeof raw !== 'string' || !SOURCE_STATUSES.includes(raw as AccessSourceStatus)) {
		throw invalidAccess();
	}
	return raw as AccessSourceStatus;
}

function asRuleArray(raw: unknown): AccessRule[] {
	if (!Array.isArray(raw)) throw invalidAccess();
	return raw.map((item) => {
		if (!item || typeof item !== 'object') throw invalidAccess();
		const r = item as Record<string, unknown>;
		return {
			peers: asStringArray(r.peers),
			ports: asStringArray(r.ports)
		};
	});
}

function asGrantArray(raw: unknown): AccessGrant[] {
	if (!Array.isArray(raw)) throw invalidAccess();
	return raw.map((item) => {
		if (!item || typeof item !== 'object') throw invalidAccess();
		const g = item as Record<string, unknown>;
		return {
			verbs: asStringArray(g.verbs),
			apiGroups: asStringArray(g.apiGroups),
			resources: asStringArray(g.resources),
			resourceNames: asStringArray(g.resourceNames),
			nonResourceURLs: asStringArray(g.nonResourceURLs)
		};
	});
}

export function validateAccessSnapshot(raw: unknown, expectedNamespace: string): AccessSnapshot {
	if (!raw || typeof raw !== 'object') throw invalidAccess();
	const data = raw as Record<string, unknown>;
	if (data.namespace !== expectedNamespace) throw invalidAccess();
	if (typeof data.asOf !== 'number' || !Number.isSafeInteger(data.asOf) || data.asOf < 0) {
		throw invalidAccess();
	}
	if (!data.sources || typeof data.sources !== 'object') throw invalidAccess();
	const src = data.sources as Record<string, unknown>;
	const sources: AccessSources = {
		policies: asSourceStatus(src.policies),
		roleBindings: asSourceStatus(src.roleBindings),
		clusterRoleBindings: asSourceStatus(src.clusterRoleBindings),
		roles: asSourceStatus(src.roles),
		clusterRoles: asSourceStatus(src.clusterRoles)
	};

	if (!Array.isArray(data.pods) || !Array.isArray(data.policies) || !Array.isArray(data.bindings)) {
		throw invalidAccess();
	}

	const pods: AccessPod[] = data.pods.map((item) => {
		if (!item || typeof item !== 'object') throw invalidAccess();
		const p = item as Record<string, unknown>;
		if (
			typeof p.name !== 'string' ||
			p.name.length === 0 ||
			typeof p.serviceAccount !== 'string' ||
			typeof p.hostNetwork !== 'boolean'
		) {
			throw invalidAccess();
		}
		return {
			name: p.name,
			serviceAccount: p.serviceAccount,
			hostNetwork: p.hostNetwork,
			ingress: asStringArray(p.ingress),
			egress: asStringArray(p.egress)
		};
	});

	const policies: AccessPolicy[] = data.policies.map((item) => {
		if (!item || typeof item !== 'object') throw invalidAccess();
		const pol = item as Record<string, unknown>;
		if (typeof pol.name !== 'string' || pol.name.length === 0 || typeof pol.selector !== 'string') {
			throw invalidAccess();
		}
		const rawTypes = asStringArray(pol.types);
		for (const t of rawTypes) {
			if (t !== 'Ingress' && t !== 'Egress') throw invalidAccess();
		}
		return {
			name: pol.name,
			selector: pol.selector,
			types: rawTypes as PolicyDirection[],
			ingress: asRuleArray(pol.ingress),
			egress: asRuleArray(pol.egress)
		};
	});

	const bindings: AccessBinding[] = data.bindings.map((item) => {
		if (!item || typeof item !== 'object') throw invalidAccess();
		const b = item as Record<string, unknown>;
		if (
			typeof b.name !== 'string' ||
			b.name.length === 0 ||
			(b.kind !== 'RoleBinding' && b.kind !== 'ClusterRoleBinding') ||
			(b.roleKind !== 'Role' && b.roleKind !== 'ClusterRole') ||
			typeof b.roleName !== 'string' ||
			b.roleName.length === 0 ||
			typeof b.resolved !== 'boolean'
		) {
			throw invalidAccess();
		}
		return {
			name: b.name,
			kind: b.kind,
			roleKind: b.roleKind,
			roleName: b.roleName,
			subjects: asStringArray(b.subjects),
			resolved: b.resolved,
			rules: asGrantArray(b.rules)
		};
	});

	return {
		namespace: expectedNamespace,
		asOf: data.asOf,
		pods,
		policies,
		bindings,
		sources
	};
}

export async function getAccess(
	clusterId: string,
	namespace: string,
	signal: AbortSignal
): Promise<AccessSnapshot> {
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/access?${new URLSearchParams({ namespace })}`,
		{ signal }
	);
	return validateAccessSnapshot(raw, namespace);
}

export function accessErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения Pod в этом namespace.',
				'Insufficient Kubernetes permissions to read Pods in this namespace.'
			);
		}
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Kubernetes не подтвердил подключение.', 'Kubernetes did not authenticate the connection.');
		}
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(loc, 'Укажите один корректный namespace (DNS-1123).', 'Specify a single valid namespace (DNS-1123).');
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Кластер не найден.', 'Cluster not found.');
		}
		if (error.status === 502 && error.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Размер снимка доступа превысил допустимый лимит.',
				'Access snapshot exceeded the allowed size limit.'
			);
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(loc, 'Kubernetes ограничил частоту запросов.', 'Kubernetes rate-limited the request.');
		}
		if (error.code === 'INVALID_ACCESS') {
			return tr(loc, 'Сервер вернул некорректный снимок доступа.', 'Server returned an invalid access snapshot.');
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Данные о доступе и политиках сейчас недоступны.', 'Access and policy data is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить данные о доступе и политиках.', 'Failed to load access and policy data.');
}
