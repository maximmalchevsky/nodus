import { writable, derived } from 'svelte/store';
import { api } from '../api/client';
import type { ClusterSummary } from '../api/types';

export const clustersStore = writable<ClusterSummary[]>([]);
export const clustersLoading = writable<boolean>(false);
export const clustersError = writable<string | null>(null);

export const activeClusterId = writable<string | null>(null);

export const activeResourceCount = writable<number | null>(null);
export const availableNamespacesStore = writable<string[]>([]);
export const namespacesForbiddenStore = writable<boolean>(false);
export const isCurrentResourceClusterScoped = writable<boolean>(false);

export const activeCluster = derived(
	[clustersStore, activeClusterId],
	([$clusters, $id]) => {
		if (!$id) return null;
		return $clusters.find((c) => c.id === $id) || null;
	}
);

export async function loadClusters(): Promise<ClusterSummary[]> {
	clustersLoading.set(true);
	clustersError.set(null);
	try {
		const items = await api.getClusters();
		clustersStore.set(items);
		return items;
	} catch (err: any) {
		const msg = err?.message || 'Не удалось загрузить список подключений';
		clustersError.set(msg);
		return [];
	} finally {
		clustersLoading.set(false);
	}
}

export async function deleteCluster(id: string): Promise<boolean> {
	try {
		await api.deleteCluster(id);
		clustersStore.update((list) => list.filter((c) => c.id !== id));
		activeClusterId.update((curr) => (curr === id ? null : curr));
		return true;
	} catch (err: any) {
		clustersError.set(err?.message || 'Не удалось удалить подключение');
		return false;
	}
}
