import type { HealthResource, HealthSeverity } from '../../api/clusterHealth';

export interface HealthFilters {
	query: string;
	namespaceFilter: string;
	severityFilter: 'all' | HealthSeverity;
	resourceFilter: 'all' | HealthResource;
}

// SvelteKit may persist snapshots in sessionStorage. Give it only a lookup key.
const filtersByToken = new Map<string, { clusterId: string; filters: HealthFilters }>();
const maxEntries = 60;

export function rememberHealthFilters(clusterId: string, filters: HealthFilters): string | null {
	if (!clusterId || typeof globalThis.crypto?.randomUUID !== 'function') return null;
	const token = crypto.randomUUID();
	const { query, namespaceFilter, severityFilter, resourceFilter } = filters;
	filtersByToken.set(token, {
		clusterId,
		filters: { query, namespaceFilter, severityFilter, resourceFilter }
	});
	if (filtersByToken.size > maxEntries) {
		const oldest = filtersByToken.keys().next();
		if (!oldest.done) filtersByToken.delete(oldest.value);
	}
	return token;
}

export function recallHealthFilters(clusterId: string, token: string | null): HealthFilters | undefined {
	if (!token) return;
	const entry = filtersByToken.get(token);
	if (entry?.clusterId === clusterId) return { ...entry.filters };
}
