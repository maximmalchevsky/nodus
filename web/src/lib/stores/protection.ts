import { derived, writable } from 'svelte/store';
import { getClusterProtection, type ClusterProtection } from '../api/protection';
import { activeClusterId } from './activeCluster';

export const protectionByCluster = writable<Record<string, ClusterProtection>>({});

const controllers = new Map<string, AbortController>();
const generations = new Map<string, number>();

export const activeClusterProtection = derived(
	[protectionByCluster, activeClusterId],
	([$map, $id]) => ($id ? $map[$id] ?? null : null)
);

export function setClusterProtectionCache(clusterId: string, protection: ClusterProtection): void {
	if (!clusterId) return;
	// Invalidate any in-flight GET for this cluster so stale reads cannot overwrite a fresh save.
	generations.set(clusterId, (generations.get(clusterId) ?? 0) + 1);
	controllers.get(clusterId)?.abort();
	controllers.delete(clusterId);
	protectionByCluster.update((curr) => ({ ...curr, [clusterId]: protection }));
}

export function clearClusterProtectionCache(clusterId?: string): void {
	if (!clusterId) {
		for (const ctrl of controllers.values()) ctrl.abort();
		controllers.clear();
		for (const key of generations.keys()) generations.set(key, (generations.get(key) ?? 0) + 1);
		protectionByCluster.set({});
		return;
	}
	generations.set(clusterId, (generations.get(clusterId) ?? 0) + 1);
	controllers.get(clusterId)?.abort();
	controllers.delete(clusterId);
	protectionByCluster.update((curr) => {
		if (!(clusterId in curr)) return curr;
		const next = { ...curr };
		delete next[clusterId];
		return next;
	});
}

export async function loadClusterProtection(clusterId: string): Promise<ClusterProtection | null> {
	if (!clusterId) return null;
	controllers.get(clusterId)?.abort();
	const gen = (generations.get(clusterId) ?? 0) + 1;
	generations.set(clusterId, gen);
	const ac = new AbortController();
	controllers.set(clusterId, ac);
	try {
		const res = await getClusterProtection(clusterId, ac.signal);
		if (ac.signal.aborted || generations.get(clusterId) !== gen) return null;
		setClusterProtectionCache(clusterId, res);
		return res;
	} catch {
		return null;
	} finally {
		if (controllers.get(clusterId) === ac) {
			controllers.delete(clusterId);
		}
	}
}
