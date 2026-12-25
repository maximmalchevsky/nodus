import type {
	AccessBinding,
	AccessPod,
	AccessPolicy,
	AccessSourceStatus,
	AccessSources
} from '../api/access';
import { tr, type AppLocale } from '../i18n';

export type CoverageState = 'unknown' | 'selected' | 'none';

export function filterAccessPods(pods: readonly AccessPod[], query: string): AccessPod[] {
	const q = query.trim().toLowerCase();
	if (!q) return pods.slice();
	return pods.filter(
		(p) =>
			p.name.toLowerCase().includes(q) ||
			p.serviceAccount.toLowerCase().includes(q) ||
			p.ingress.some((n) => n.toLowerCase().includes(q)) ||
			p.egress.some((n) => n.toLowerCase().includes(q))
	);
}

export function buildPolicyMap(policies: readonly AccessPolicy[]): Map<string, AccessPolicy> {
	const map = new Map<string, AccessPolicy>();
	for (const p of policies) {
		map.set(p.name, p);
	}
	return map;
}

export function policyCoverageState(
	pod: AccessPod,
	direction: 'ingress' | 'egress',
	policySource: AccessSourceStatus
): CoverageState {
	if (policySource !== 'ok') return 'unknown';
	return pod[direction].length > 0 ? 'selected' : 'none';
}

export function bindingsForPod(
	bindings: readonly AccessBinding[],
	pod: AccessPod
): AccessBinding[] {
	if (!pod.serviceAccount) return [];
	return bindings.filter((b) => b.subjects.includes(pod.serviceAccount));
}

export function degradedSources(
	sources: AccessSources
): Array<{ key: keyof AccessSources; status: AccessSourceStatus }> {
	const keys: Array<keyof AccessSources> = [
		'policies',
		'roleBindings',
		'clusterRoleBindings',
		'roles',
		'clusterRoles'
	];
	return keys
		.filter((key) => sources[key] !== 'ok')
		.map((key) => ({ key, status: sources[key] }));
}

export function hasDegradedRbac(sources: AccessSources): boolean {
	return (
		sources.roleBindings !== 'ok' ||
		sources.clusterRoleBindings !== 'ok' ||
		sources.roles !== 'ok' ||
		sources.clusterRoles !== 'ok'
	);
}

export function sourceStatusLabel(status: AccessSourceStatus, loc: AppLocale): string {
	switch (status) {
		case 'ok':
			return 'ok';
		case 'forbidden':
			return tr(loc, 'нет прав (403)', 'forbidden (403)');
		case 'unavailable':
			return tr(loc, 'недоступно', 'unavailable');
		case 'limit':
			return tr(loc, 'превышен лимит', 'limit reached');
	}
}

export function sourceNameLabel(key: keyof AccessSources, loc: AppLocale): string {
	switch (key) {
		case 'policies':
			return 'NetworkPolicy';
		case 'roleBindings':
			return 'RoleBinding';
		case 'clusterRoleBindings':
			return 'ClusterRoleBinding';
		case 'roles':
			return 'Role';
		case 'clusterRoles':
			return 'ClusterRole';
	}
}

export function formatApiGroups(apiGroups: readonly string[]): string {
	if (apiGroups.length === 0) return '—';
	return apiGroups.map((g) => (g === '' ? 'core ("")' : g)).join(', ');
}

export function formatGrantField(items: readonly string[]): string {
	return items.length === 0 ? '—' : items.join(', ');
}
