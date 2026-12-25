import { derived, get, writable } from 'svelte/store';
import { api } from '../api/client';
import { localeStore, tr } from '../i18n';
import type { ClusterSummary } from '../api/types';
import { activeClusterId } from './activeCluster';
import { clearClusterNav } from './navigation';
import { clearClusterLogStreams } from './logStreams';
import { clearClusterBottomDock } from './bottomDock';
import { clearClusterResourceTabs } from './resourceTabs';
import { clearClusterHistory } from './navHistory';

export { activeClusterId };

export const clustersStore = writable<ClusterSummary[]>([]);
export const clustersLoading = writable<boolean>(false);
export const clustersError = writable<string | null>(null);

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

let inFlightClusters: Promise<ClusterSummary[]> | null = null;

export function loadClustersWithError(): Promise<ClusterSummary[]> {
	if (inFlightClusters) {
		return inFlightClusters;
	}
	clustersLoading.set(true);
	clustersError.set(null);
	const promise = api
		.getClusters()
		.then((items) => {
			clustersStore.set(items);
			return items;
		})
		.catch((err: any) => {
			const msg =
				err?.message ||
				tr(
					get(localeStore),
					'Не удалось загрузить список подключений',
					'Failed to load cluster connections'
				);
			clustersError.set(msg);
			throw err;
		})
		.finally(() => {
			if (inFlightClusters === promise) {
				inFlightClusters = null;
				clustersLoading.set(false);
			}
		});
	inFlightClusters = promise;
	return promise;
}

export async function loadClusters(): Promise<ClusterSummary[]> {
	try {
		return await loadClustersWithError();
	} catch {
		return [];
	}
}

export async function deleteCluster(id: string): Promise<boolean> {
	try {
		await api.deleteCluster(id);
		clustersStore.update((list) => list.filter((c) => c.id !== id));
		activeClusterId.update((curr) => (curr === id ? null : curr));
		clearClusterNav(id);
		clearClusterLogStreams(id);
		clearClusterBottomDock(id);
		clearClusterResourceTabs(id);
		clearClusterHistory(id);
		return true;
	} catch (err: any) {
		clustersError.set(err?.message || tr(get(localeStore), 'Не удалось удалить подключение', 'Failed to delete cluster connection'));
		return false;
	}
}
