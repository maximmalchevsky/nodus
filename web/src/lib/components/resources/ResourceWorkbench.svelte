<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { MediaQuery } from 'svelte/reactivity';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiClientError } from '../../api/client';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { getSharedWebSocket } from '../../api/websocket';
	import {
		getNodesMetrics,
		getPodsMetrics,
		type ResourceMetricsItem
	} from '../../api/telemetry';
	import { advertisedTCP, portForwardEnabled } from '../../api/portForward';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		namespacesForbiddenStore,
		isCurrentResourceClusterScoped,
		activeCluster
	} from '../../stores/clusters';
	import {
		clampInspectorWidth,
		clusterNavStore,
		favoriteIdForResource,
		readInspectorWidth,
		recordRecentItem,
		saveInspectorWidthPref,
		toggleFavoriteItem
	} from '../../stores/navigation';
	import {
		activeClusterResourceTabs,
		closeResourceTab,
		openPinnedResourceTab,
		openPreviewResourceTab,
		setActiveResourceTabId,
		syncActiveResourceTabRoute,
		togglePinResourceTab
	} from '../../stores/resourceTabs';
	import { getSessionTableView, saveSessionTableView } from '../../stores/navHistory';
	import { localeStore, t, tr } from '../../i18n';
	import {
		openBottomDeploymentLogsTab,
		openBottomEventsTab,
		openBottomPodLogsTab
	} from '../../stores/bottomDock';
	import { getSchema } from '../../resources/schemaRegistry';
	import ResourceTable, { type ResourceTableView } from './ResourceTable.svelte';
	import Inspector from '../inspector/Inspector.svelte';
	import ErrorState from '../common/ErrorState.svelte';
	import RowContextMenu from '../common/RowContextMenu.svelte';
	import ResourceActionDialog from './ResourceActionDialog.svelte';
	import {
		getActionLabel,
		actionsFor,
		isActionResource,
		resourceActionsEnabled,
		type ActionKind,
		type ActionResource
	} from '../../api/resourceActions';

	interface Props {
		clusterId: string;
		resource: ResourceKind;
		selectedItemNamespace?: string;
		selectedItemName?: string;
	}

	let {
		clusterId,
		resource,
		selectedItemNamespace,
		selectedItemName
	}: Props = $props();

	let schema = $derived(getSchema(resource));
	let loc = $derived($localeStore);

	// State
	let items = $state<RawResource[]>([]);
	let loading = $state(true);
	let renderedScopeKey = $state('');
	let error = $state<string | null>(null);
	let errorType = $state<'forbidden' | 'tls' | 'offline' | 'error'>('error');
	let resourceVersion = $state<string>('');

	// Filter namespace from query param 'ns'
	let filterNamespace = $derived(page.url.searchParams.get('ns') || '*');
	let tableScope = $derived(JSON.stringify([
		clusterId, resource, schema.scope === 'Cluster' ? '_cluster' : filterNamespace
	]));
	let scopePending = $derived(tableScope !== renderedScopeKey);
	let savedTableView = $derived.by(() => {
		const stateSaved = page.state?.resourceTable?.scope === tableScope ? page.state.resourceTable.view : undefined;
		const memSaved = getSessionTableView(tableScope);
		if (stateSaved && memSaved) {
			return (memSaved.capturedSeq ?? 0) >= (stateSaved.capturedSeq ?? 0) ? memSaved : stateSaved;
		}
		return memSaved ?? stateSaved;
	});
	let openingResource = false;
	let inFlightTargetPath: string | null = null;

	// Selected resource for side/full-page details
	let selectedResource = $state<RawResource | null>(null);
	let selectedLoading = $state(false);
	let selectedError = $state<string | null>(null);
	let selectedErrorType = $state<'forbidden' | 'notfound' | 'error'>('notfound');
	let selectedAbortController: AbortController | null = null;
	let selectedRequestGen = 0;

	// Batch CPU/RAM metrics (Stage 1)
	let metricsAvailable = $state(false);
	let metricsMap = $state<Map<string, ResourceMetricsItem>>(new Map());
	let metricsAbortController: AbortController | null = null;

	// Split layout & context menu state (Stage 2)
	function loadInspectorWidth(): number {
		return readInspectorWidth();
	}
	function saveInspectorWidth(width: number) {
		saveInspectorWidthPref(width);
	}

	const wideScreen = new MediaQuery('(min-width: 961px)');
	let inspectorWidth = $state(loadInspectorWidth());
	let inspectorFullscreen = $state(false);
	let splittingResize = $state(false);
	let workbenchEl = $state<HTMLDivElement | null>(null);
	let tableRef = $state<ResourceTable | undefined>(undefined);
	let lastOpenedRowKey = $state('');
	let canPortForward = $state(false);
	let contextMenu = $state<{
		item: RawResource;
		anchor: { x: number; y: number; triggerEl?: HTMLElement };
	} | null>(null);

	let actionsEnabled = $state(false);
	let actionMessage = $state('');
	let actionDialog = $state<{
		clusterId: string; resource: ActionResource; action: ActionKind;
		target?: {namespace: string; name: string; uid: string; replicas?: number};
	} | null>(null);
	let writableResource = $derived(actionsEnabled && isActionResource(resource) ? resource : null);
	let actionTarget = $derived(!selectedLoading && selectedResource && selectedResource.metadata.name === selectedItemName &&
		selectedResource.metadata.namespace === selectedItemNamespace && selectedResource.metadata.uid &&
		!selectedResource.metadata.deletionTimestamp ? selectedResource : null);
	let actionTargetItem = $derived.by(() => {
		const t = actionDialog?.target;
		if (!t) return null;
		const inList = items.find(
			(r) => r.metadata.uid === t.uid && r.metadata.name === t.name && r.metadata.namespace === t.namespace
		);
		const fallbackSelected =
			!inList &&
			Boolean(error) &&
			!selectedLoading &&
			selectedResource &&
			selectedResource.metadata.uid === t.uid &&
			selectedResource.metadata.name === t.name &&
			selectedResource.metadata.namespace === t.namespace
				? selectedResource
				: null;
		const match = inList || fallbackSelected;
		if (!match || match.metadata.deletionTimestamp) return null;
		if (schema.scope !== 'Cluster' && filterNamespace !== '*' && t.namespace !== filterNamespace) {
			return null;
		}
		return match;
	});
	let visibleAction = $derived.by(() => {
		if (!actionDialog || actionDialog.clusterId !== clusterId || actionDialog.resource !== writableResource) {
			return null;
		}
		if (actionDialog.action === 'create') {
			return actionDialog;
		}
		if (!actionDialog.target || !actionTargetItem) {
			return null;
		}
		return actionDialog;
	});

	let deletedUids = new Set<string>();

	function sameResourceIdentity(
		a: { uid?: string; name?: string; namespace?: string },
		b: { uid?: string; name?: string; namespace?: string }
	): boolean {
		if (a.uid && b.uid) return a.uid === b.uid;
		return Boolean(a.name && b.name && a.name === b.name && (a.namespace || '') === (b.namespace || ''));
	}

	function sameNamespaceName(
		a: { name?: string; namespace?: string },
		b: { name?: string; namespace?: string }
	): boolean {
		return Boolean(a.name && b.name && a.name === b.name && (a.namespace || '') === (b.namespace || ''));
	}

	function metaIdentity(r: RawResource) {
		return { uid: r.metadata.uid, name: r.metadata.name, namespace: r.metadata.namespace };
	}

	function rememberDeletedUid(uid?: string) {
		if (!uid) return;
		if (deletedUids.size >= 500) deletedUids.clear();
		deletedUids.add(uid);
	}

	function closeStaleUiForIdentity(id: { uid?: string; name?: string; namespace?: string }) {
		if (actionDialog?.target && sameResourceIdentity(actionDialog.target, id)) {
			actionDialog = null;
		}
		if (contextMenu && sameResourceIdentity(metaIdentity(contextMenu.item), id)) {
			contextMenu = null;
		}
	}

	function invalidateDeletedIdentity(obj: RawResource) {
		const objId = metaIdentity(obj);
		rememberDeletedUid(obj.metadata.uid);
		closeStaleUiForIdentity(objId);
		if (selectedResource && sameResourceIdentity(metaIdentity(selectedResource), objId)) {
			selectedResource = null;
			selectedErrorType = 'notfound';
			selectedError = tr(
				loc,
				`Ресурс ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} не найден в кластере.`,
				`Resource ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} was not found in the cluster.`
			);
		}
	}

	function rowKeyOf(item: RawResource): string {
		return item.metadata.uid || `${item.metadata.namespace}/${item.metadata.name}`;
	}

	let selectedRowKey = $derived(
		selectedResource && selectedItemName ? rowKeyOf(selectedResource) : ''
	);

	let isSelectedFavorite = $derived.by(() => {
		if (!selectedItemName) return false;
		const ns = selectedItemNamespace === '_cluster' ? undefined : selectedItemNamespace;
		const favId = favoriteIdForResource(resource, ns, selectedItemName);
		return ($clusterNavStore[clusterId]?.favorites || []).some((entry) => entry.id === favId);
	});

	let currentResourceTab = $derived.by(() => {
		if (!selectedItemName || !clusterId) return null;
		const ns = selectedItemNamespace || '_cluster';
		return (
			$activeClusterResourceTabs.tabs.find(
				(t) => t.resourceKind === resource && t.namespace === ns && t.name === selectedItemName
			) || null
		);
	});

	$effect(() => {
		const routeCluster = clusterId;
		const type = resource;
		canPortForward = false;
		if (!routeCluster || (type !== 'pods' && type !== 'services')) return;
		const controller = new AbortController();
		portForwardEnabled(controller.signal)
			.then((enabled) => {
				if (!controller.signal.aborted) canPortForward = enabled;
			})
			.catch(() => {
				if (!controller.signal.aborted) canPortForward = false;
			});
		return () => controller.abort();
	});

	$effect(() => {
		const routeCluster = clusterId;
		const type = resource;
		actionsEnabled = false;
		if (!routeCluster || !isActionResource(type)) return;
		const controller = new AbortController();
		resourceActionsEnabled(controller.signal).then(enabled => {
			if (!controller.signal.aborted) actionsEnabled = enabled;
		}).catch(() => { if (!controller.signal.aborted) actionsEnabled = false; });
		return () => controller.abort();
	});

	$effect(() => {
		if (actionDialog && !visibleAction) actionDialog = null;
	});

	$effect(() => {
		void page.url.pathname;
		void filterNamespace;
		actionDialog = null;
	});

	function openResourceAction(action: ActionKind, explicitTarget?: RawResource) {
		if (!writableResource || actionDialog) return;
		const selected = explicitTarget ?? actionTarget;
		if (action === 'create') {
			actionDialog = {clusterId, resource: writableResource, action};
		} else if (selected?.metadata.uid && selected.metadata.namespace && actionsFor(writableResource).includes(action)) {
			const replicas = selected.spec?.replicas;
			actionDialog = {clusterId, resource: writableResource, action, target: {
				uid: selected.metadata.uid, namespace: selected.metadata.namespace, name: selected.metadata.name,
				replicas: typeof replicas === 'number' ? replicas : undefined
			}};
		}
		actionMessage = '';
	}

	function reloadActionScope() {
		actionDialog = null;
		stopWatch();
		const generation = ++scopeGeneration;
		void loadResources(generation).then(() => {
			if (generation === scopeGeneration && !selectedLoading) void syncSelectedResource();
		});
	}

	function actionAccepted() {
		actionMessage = visibleAction?.action === 'delete'
			? tr(loc, 'Запрос на удаление принят. Объект может ещё завершаться.', 'Deletion request accepted. Resource may still be terminating.')
			: tr(loc, 'Запрос принят Kubernetes. Состояние ресурсов обновляется.', 'Request accepted by Kubernetes. Resource state is refreshing.');
		reloadActionScope();
	}

	// Scope generation counter and cancellation controllers
	let scopeGeneration = 0;
	let wsSubId: string | null = null;
	let selectedWatchSubId: string | null = null;
	let abortController: AbortController | null = null;

	// Tabs & container from query params
	let activeTab = $derived.by<'overview' | 'events' | 'yaml' | 'rollout' | 'logs'>(() => {
		const t = page.url.searchParams.get('tab');
		if (t === 'events' || t === 'yaml' || t === 'rollout' || t === 'logs') return t;
		return 'overview';
	});

	let currentContainer = $derived.by<string | undefined>(() => {
		return page.url.searchParams.get('container') || undefined;
	});
	let logMode = $derived<'current' | 'previous'>(page.url.searchParams.get('logMode') === 'previous' ? 'previous' : 'current');
	let focusedDetail = '';

	$effect(() => {
		if (selectedLoading || !selectedResource || !savedTableView) return;
		if (wideScreen.current && !inspectorFullscreen && !error) return;
		const { name, namespace, uid } = selectedResource.metadata;
		const row = uid || `${namespace}/${name}`;
		const identity = `${tableScope}:${row}`;
		if (savedTableView.focusedRow !== row || focusedDetail === identity) return;
		focusedDetail = identity;
		const generation = scopeGeneration;
		const tab = activeTab;
		void tick().then(() => {
			if (generation === scopeGeneration && activeTab === tab) {
				document.getElementById(`tab-${tab}`)?.focus({ preventScroll: true });
			}
		});
	});

	// Synchronize cluster-scoped state for Header
	$effect(() => {
		isCurrentResourceClusterScoped.set(schema.scope === 'Cluster');
	});

	async function loadNamespacesList(currentGen: number) {
		if (schema.scope === 'Cluster') {
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
			return;
		}
		try {
			const res = await api.getAllResources(clusterId, 'namespaces');
			if (currentGen !== scopeGeneration) return;
			const nsNames = res.items.map((ns) => ns.metadata.name).filter(Boolean);
			availableNamespacesStore.set(nsNames);
			namespacesForbiddenStore.set(false);
		} catch (err: any) {
			if (currentGen !== scopeGeneration) return;
			if (err instanceof ApiClientError && err.status === 403) {
				namespacesForbiddenStore.set(true);
			}
		}
	}

	async function loadResources(currentGen: number) {
		if (abortController) {
			abortController.abort();
		}
		abortController = new AbortController();

		try {
			const nsParam =
				schema.scope === 'Cluster'
					? '_cluster'
					: filterNamespace === '*'
						? '*'
						: filterNamespace;

			const res = await api.getAllResources(
				clusterId,
				resource,
				nsParam,
				abortController.signal
			);

			if (currentGen !== scopeGeneration) return;

			items = res.items;
			resourceVersion = res.resourceVersion;
			activeResourceCount.set(items.length);
			error = null;

			if (items.length > 0 && (resource === 'pods' || resource === 'nodes')) {
				void loadBatchMetrics(currentGen);
			} else {
				metricsAvailable = false;
				metricsMap = new Map();
			}

			startWatch(currentGen);
		} catch (err: any) {
			if (currentGen !== scopeGeneration) return;
			if (err?.name === 'AbortError') return;

			if (items.length > 0) items = [];
			activeResourceCount.set(null); // Unknown / error -> '-'

			if (err instanceof ApiClientError) {
				if (err.status === 403) {
					errorType = 'forbidden';
					error = err.message || tr(loc, '403: Недостаточно прав для чтения ресурсов', '403: Insufficient permissions to read resources');
				} else if (err.code === 'TLS_ERROR') {
					errorType = 'tls';
					error = err.message || tr(loc, 'Ошибка TLS сертификата', 'TLS certificate error');
				} else if (err.code === 'UNREACHABLE') {
					errorType = 'offline';
					error = err.message || tr(loc, 'Кластер недоступен', 'Cluster unavailable');
				} else {
					errorType = 'error';
					error = err.message || tr(loc, 'Ошибка загрузки ресурсов', 'Failed to load resources');
				}
			} else {
				errorType = 'error';
				error = err?.message || tr(loc, 'Не удалось загрузить ресурсы', 'Failed to load resources');
			}
		} finally {
			if (currentGen === scopeGeneration) {
				loading = false;
			}
		}
	}

	async function loadBatchMetrics(currentGen: number) {
		if (resource !== 'pods' && resource !== 'nodes') return;
		if (metricsAbortController) {
			metricsAbortController.abort();
		}
		metricsAbortController = new AbortController();
		const signal = metricsAbortController.signal;
		const nsParam = filterNamespace === '*' ? undefined : filterNamespace;
		try {
			const res =
				resource === 'nodes'
					? await getNodesMetrics(clusterId, signal)
					: await getPodsMetrics(clusterId, nsParam, signal);
			if (currentGen !== scopeGeneration || signal.aborted) return;
			const nextMap = new Map<string, ResourceMetricsItem>();
			for (const entry of res.items || []) {
				const k =
					resource === 'nodes'
						? entry.name
						: `${entry.namespace || 'default'}/${entry.name}`;
				nextMap.set(k, entry);
			}
			metricsMap = nextMap;
			metricsAvailable = true;
		} catch {
			if (currentGen !== scopeGeneration || signal.aborted) return;
			metricsMap = new Map();
			metricsAvailable = false;
		}
	}

	function startWatch(currentGen: number) {
		stopWatch();

		const ws = getSharedWebSocket();
		const nsParam =
			schema.scope === 'Cluster'
				? undefined
				: filterNamespace === '*'
					? '*'
					: filterNamespace;

		wsSubId = ws.subscribeResources({
			clusterId,
			resource,
			namespace: nsParam,
			resourceVersion,
			onEvent: (event) => {
				if (currentGen !== scopeGeneration) return;
				const obj = event.object;
				if (!obj || !obj.metadata) return;

				if (event.eventType === 'BOOKMARK') {
					if (obj.metadata.resourceVersion) {
						resourceVersion = obj.metadata.resourceVersion;
						if (wsSubId) ws.updateResourceVersion(wsSubId, resourceVersion);
					}
					return;
				}

				const objId = metaIdentity(obj);

				if (event.eventType === 'ADDED' || event.eventType === 'MODIFIED') {
					if (obj.metadata.uid && deletedUids.has(obj.metadata.uid)) {
						return;
					}
					const staleSameName = items.find(
						(r) =>
							sameNamespaceName(r.metadata, obj.metadata) &&
							Boolean(r.metadata.uid && obj.metadata.uid && r.metadata.uid !== obj.metadata.uid)
					);
					if (staleSameName) {
						rememberDeletedUid(staleSameName.metadata.uid);
						closeStaleUiForIdentity(metaIdentity(staleSameName));
					}
					const nextItems = items.filter((r) => !sameNamespaceName(r.metadata, obj.metadata) || sameResourceIdentity(metaIdentity(r), objId));
					const idx = nextItems.findIndex((r) => sameResourceIdentity(metaIdentity(r), objId));
					if (idx >= 0) {
						nextItems[idx] = obj;
						items = nextItems;
					} else {
						items = [obj, ...nextItems];
					}
					if (
						selectedItemName &&
						selectedItemName === obj.metadata.name &&
						(schema.scope === 'Cluster' ||
							!selectedItemNamespace ||
							selectedItemNamespace === '_cluster' ||
							selectedItemNamespace === obj.metadata.namespace)
					) {
						if (selectedResource && selectedResource.metadata.uid && obj.metadata.uid && selectedResource.metadata.uid !== obj.metadata.uid) {
							rememberDeletedUid(selectedResource.metadata.uid);
							closeStaleUiForIdentity(metaIdentity(selectedResource));
						}
						selectedRequestGen++;
						if (selectedAbortController) {
							selectedAbortController.abort();
							selectedAbortController = null;
						}
						selectedLoading = false;
						selectedResource = obj;
						selectedError = null;
					}
				} else if (event.eventType === 'DELETED') {
					items = items.filter((r) => !sameResourceIdentity(metaIdentity(r), objId));
					invalidateDeletedIdentity(obj);
				}

				activeResourceCount.set(items.length);

				if (obj.metadata.resourceVersion) {
					resourceVersion = obj.metadata.resourceVersion;
					if (wsSubId) ws.updateResourceVersion(wsSubId, resourceVersion);
				}
			},
			onResync: () => {
				if (currentGen === scopeGeneration) {
					loadResources(currentGen);
				}
			},
			onError: (err: any) => {
				if (currentGen === scopeGeneration) {
					error = err?.message || tr(loc, 'Ошибка потока ресурсов', 'Resource watch stream error');
					errorType = 'error';
				}
			}
		});
	}

	function stopSelectedWatch() {
		if (selectedWatchSubId) {
			const ws = getSharedWebSocket();
			ws.unsubscribe(selectedWatchSubId);
			selectedWatchSubId = null;
		}
	}

	function stopWatch() {
		if (wsSubId) {
			const ws = getSharedWebSocket();
			ws.unsubscribe(wsSubId);
			wsSubId = null;
		}
		stopSelectedWatch();
	}

	async function syncSelectedResource() {
		// Invalidate any in-flight request before evaluating branches
		selectedRequestGen++;
		if (selectedAbortController) {
			selectedAbortController.abort();
			selectedAbortController = null;
		}
		selectedLoading = false;

		if (!selectedItemName) {
			selectedResource = null;
			selectedError = null;
			return;
		}

		// Try to find in existing items
		const found = items.find(
			(r) =>
				r.metadata.name === selectedItemName &&
				(!selectedItemNamespace || selectedItemNamespace === '_cluster' || r.metadata.namespace === selectedItemNamespace)
		);

		if (found) {
			selectedResource = found;
			selectedError = null;
			return;
		}

		// Fetch from server with generation guard and AbortController
		if (
			selectedResource &&
			(selectedResource.metadata.name !== selectedItemName ||
				(schema.scope !== 'Cluster' &&
					selectedItemNamespace &&
					selectedItemNamespace !== '_cluster' &&
					selectedResource.metadata.namespace !== selectedItemNamespace))
		) {
			selectedResource = null;
		}
		selectedAbortController = new AbortController();
		const currentSelectedGen = selectedRequestGen;
		const expectedIdentity = `${clusterId}:${resource}:${selectedItemNamespace || '_cluster'}:${selectedItemName}`;
		selectedLoading = true;
		selectedError = null;

		try {
			const fetched = await api.getResource(
				clusterId,
				resource,
				selectedItemNamespace || '_cluster',
				selectedItemName,
				selectedAbortController.signal
			);
			if (currentSelectedGen !== selectedRequestGen) return;
			const currentIdentity = `${clusterId}:${resource}:${selectedItemNamespace || '_cluster'}:${selectedItemName}`;
			if (currentIdentity !== expectedIdentity) return;

			if (fetched.metadata.uid && deletedUids.has(fetched.metadata.uid)) {
				selectedResource = null;
				selectedErrorType = 'notfound';
				selectedError = tr(
					loc,
					`Ресурс ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} не найден в кластере.`,
					`Resource ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} was not found in the cluster.`
				);
				return;
			}
			if (actionDialog?.target && sameNamespaceName(actionDialog.target, fetched.metadata) && actionDialog.target.uid !== fetched.metadata.uid) {
				actionDialog = null;
			}
			selectedResource = fetched;
			selectedError = null;
		} catch (err: any) {
			if (currentSelectedGen !== selectedRequestGen) return;
			if (err?.name === 'AbortError') return;

			selectedResource = null;
			if (err instanceof ApiClientError && err.status === 403) {
				selectedErrorType = 'forbidden';
				selectedError = err.message || tr(loc, '403: Недостаточно прав для чтения объекта', '403: Insufficient permissions to read resource');
			} else if (err instanceof ApiClientError && err.status === 404) {
				selectedErrorType = 'notfound';
				selectedError = tr(
					loc,
					`Ресурс ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} не найден в кластере.`,
					`Resource ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} was not found in the cluster.`
				);
			} else {
				selectedErrorType = 'error';
				selectedError = err?.message || tr(loc, 'Ошибка загрузки объекта', 'Failed to load resource');
			}
		} finally {
			if (currentSelectedGen === selectedRequestGen) {
				selectedLoading = false;
			}
		}
	}

	let activeScopeKey = '';

	// Reactive Scope Key Effect
	$effect(() => {
		const scopeKey = `${clusterId}:${resource}:${schema.scope === 'Cluster' ? '_cluster' : filterNamespace}`;
		if (scopeKey === activeScopeKey) return;
		activeScopeKey = scopeKey;
		renderedScopeKey = tableScope;

		untrack(() => {
			const currentGen = ++scopeGeneration;

			stopWatch();
			if (abortController) {
				abortController.abort();
			}
			if (metricsAbortController) {
				metricsAbortController.abort();
			}
			if (selectedAbortController) {
				selectedAbortController.abort();
			}
			selectedRequestGen++;

			deletedUids.clear();
			items = [];
			metricsAvailable = false;
			metricsMap = new Map();
			contextMenu = null;
			actionDialog = null;
			error = null;
			loading = true;

			activeClusterId.set(clusterId);

			loadNamespacesList(currentGen);
			loadResources(currentGen);
		});
	});

	$effect(() => {
		if (resource !== 'pods' && resource !== 'nodes') return;
		const timer = setInterval(() => {
			if (typeof document !== 'undefined' && document.hidden) return;
			if (!error && items.length > 0) {
				void loadBatchMetrics(scopeGeneration);
			}
		}, 30000);
		return () => clearInterval(timer);
	});

	let activeSelectedTargetKey = '';
	let activeMatchedItemVersion = '';

	$effect(() => {
		// Sync selected resource on route target change or when matching item arrives/updates in list
		const targetKey = `${clusterId}:${resource}:${selectedItemNamespace || '_cluster'}:${selectedItemName || ''}`;
		const matchInItems = selectedItemName
			? items.find(
					(r) =>
						r.metadata.name === selectedItemName &&
						(!selectedItemNamespace ||
							selectedItemNamespace === '_cluster' ||
							r.metadata.namespace === selectedItemNamespace)
				)
			: null;
		if (targetKey !== activeSelectedTargetKey) {
			activeSelectedTargetKey = targetKey;
			activeMatchedItemVersion = matchInItems
				? `${matchInItems.metadata.uid || ''}:${matchInItems.metadata.resourceVersion || ''}`
				: '';
			untrack(() => {
				void syncSelectedResource();
			});
			return;
		}
		if (matchInItems) {
			const nextVer = `${matchInItems.metadata.uid || ''}:${matchInItems.metadata.resourceVersion || ''}`;
			if (nextVer !== activeMatchedItemVersion) {
				activeMatchedItemVersion = nextVer;
				untrack(() => {
					selectedRequestGen++;
					if (selectedAbortController) {
						selectedAbortController.abort();
						selectedAbortController = null;
					}
					selectedLoading = false;
					selectedResource = matchInItems;
					selectedError = null;
				});
			}
		} else if (activeMatchedItemVersion) {
			// A replacement LIST can drop the selected row without a DELETED event.
			// Recheck only the transition from present to absent, never unrelated watch updates.
			activeMatchedItemVersion = '';
			untrack(() => {
				if (loading || error || !selectedResource || selectedLoading) return;
				closeStaleUiForIdentity(metaIdentity(selectedResource));
				selectedResource = null;
				void syncSelectedResource();
			});
		}
	});

	$effect(() => {
		const cId = clusterId;
		const resKind = resource;
		const ns = selectedItemNamespace || '_cluster';
		const name = selectedItemName;
		const tab = activeTab;
		const container = currentContainer;
		const mode = logMode;
		const tabFilterNs = schema.scope === 'Cluster' ? '_cluster' : filterNamespace;
		if (!cId) return;
		untrack(() => {
			if (name) {
				syncActiveResourceTabRoute(cId, {
					resourceKind: resKind,
					namespace: ns,
					name,
					tab,
					container,
					logMode: mode,
					filterNs: tabFilterNs
				});
			} else {
				setActiveResourceTabId(cId, null);
			}
		});
	});

	$effect(() => {
		if (!selectedResource || !selectedItemName || selectedLoading) return;
		const resObj = selectedResource;
		const cId = clusterId;
		const resKind = resource;
		const ns = resObj.metadata.namespace;
		const name = resObj.metadata.name;
		if (!name) return;
		untrack(() => {
			const nsSeg = encodeURIComponent(ns || '_cluster');
			recordRecentItem(cId, {
				id: favoriteIdForResource(resKind, ns, name),
				kind: 'resource',
				label: name,
				sublabel: ns || getSchema(resKind).displayName,
				resourceKind: resKind,
				href: `/c/${encodeURIComponent(cId)}/resources/${encodeURIComponent(resKind)}/${nsSeg}/${encodeURIComponent(name)}`
			});
		});
	});

	$effect(() => {
		if (!selectedItemName || typeof window === 'undefined') return;
		function onWindowKeydown(e: KeyboardEvent) {
			if (e.key !== 'Escape' || e.defaultPrevented) return;
			if (visibleAction || contextMenu) return;
			const target = e.target as HTMLElement | null;
			if (
				target &&
				(target.tagName === 'INPUT' ||
					target.tagName === 'TEXTAREA' ||
					target.tagName === 'SELECT' ||
					target.isContentEditable)
			) {
				return;
			}
			if (document.querySelector('.popover-menu.open, [role="menu"], [role="dialog"], [aria-modal="true"]')) {
				return;
			}
			e.preventDefault();
			void handleInspectorClose();
		}
		window.addEventListener('keydown', onWindowKeydown);
		return () => window.removeEventListener('keydown', onWindowKeydown);
	});

	let selectedIdentityKey = $derived(
		selectedResource && selectedItemName
			? `${clusterId}:${resource}:${selectedItemNamespace || '_cluster'}:${selectedItemName}:${selectedResource.metadata?.uid || ''}`
			: ''
	);
	let needsFallbackWatch = $derived(
		Boolean(error) &&
			filterNamespace === '*' &&
			schema.scope !== 'Cluster' &&
			Boolean(selectedIdentityKey) &&
			Boolean(selectedItemNamespace) &&
			selectedItemNamespace !== '_cluster'
	);

	// If cluster-wide list (*) failed (e.g. namespaced RBAC 403), watch only the
	// opened object's concrete namespace without altering the list scope's error/items.
	// Dependencies are strictly stable identity + fallback need (no resourceVersion).
	$effect(() => {
		const active = needsFallbackWatch;
		const idKey = selectedIdentityKey;
		void idKey;

		if (!active) {
			untrack(() => stopSelectedWatch());
			return;
		}

		const snapshot = untrack(() => {
			if (wsSubId || !selectedItemNamespace || !selectedItemName || !selectedResource) {
				return null;
			}
			return {
				clusterId,
				resource,
				namespace: selectedItemNamespace,
				name: selectedItemName,
				uid: selectedResource.metadata?.uid,
				rv: selectedResource.metadata?.resourceVersion || '',
				gen: scopeGeneration
			};
		});

		if (!snapshot) {
			return;
		}

		untrack(() => {
			stopSelectedWatch();
			const ws = getSharedWebSocket();
			selectedWatchSubId = ws.subscribeResources({
				clusterId: snapshot.clusterId,
				resource: snapshot.resource,
				namespace: snapshot.namespace,
				resourceVersion: snapshot.rv,
				onEvent: (event) => {
					if (snapshot.gen !== scopeGeneration) return;
					const obj = event.object;
					if (!obj || !obj.metadata) return;
					if (event.eventType === 'BOOKMARK') {
						if (obj.metadata.resourceVersion && selectedWatchSubId) {
							ws.updateResourceVersion(selectedWatchSubId, obj.metadata.resourceVersion);
						}
						return;
					}
					const objId = metaIdentity(obj);
					const sameTarget = sameNamespaceName(obj.metadata, {
						name: snapshot.name,
						namespace: snapshot.namespace
					});
					const matchesCurrent =
						sameResourceIdentity(
							{
								uid: selectedResource?.metadata.uid || snapshot.uid,
								name: snapshot.name,
								namespace: snapshot.namespace
							},
							objId
						) ||
						Boolean(actionDialog?.target && sameResourceIdentity(actionDialog.target, objId));

					if (event.eventType === 'ADDED' || event.eventType === 'MODIFIED') {
						if (obj.metadata.uid && deletedUids.has(obj.metadata.uid)) {
							return;
						}
						if (!sameTarget && !matchesCurrent) {
							return;
						}
						if (
							selectedResource?.metadata.uid &&
							obj.metadata.uid &&
							selectedResource.metadata.uid !== obj.metadata.uid &&
							sameTarget
						) {
							rememberDeletedUid(selectedResource.metadata.uid);
							closeStaleUiForIdentity(metaIdentity(selectedResource));
						}
						selectedRequestGen++;
						if (selectedAbortController) {
							selectedAbortController.abort();
							selectedAbortController = null;
						}
						selectedLoading = false;
						selectedResource = obj;
						selectedError = null;
					} else if (event.eventType === 'DELETED') {
						if (!matchesCurrent) {
							return;
						}
						invalidateDeletedIdentity(obj);
					}
					if (obj.metadata.resourceVersion && selectedWatchSubId) {
						ws.updateResourceVersion(selectedWatchSubId, obj.metadata.resourceVersion);
					}
				},
				onResync: () => {
					if (snapshot.gen === scopeGeneration) {
						void syncSelectedResource();
					}
				}
			});
		});

		return () => {
			stopSelectedWatch();
		};
	});

	function resourceListUrl() {
		const url = new URL(page.url.href);
		url.pathname = `/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(resource)}`;
		for (const key of ['tab', 'container', 'logMode']) url.searchParams.delete(key);
		return url;
	}

	function itemUrl(
		item: RawResource,
		tab?: 'overview' | 'events' | 'yaml' | 'rollout' | 'logs'
	): URL {
		const url = resourceListUrl();
		url.pathname += `/${encodeURIComponent(item.metadata.namespace || '_cluster')}/${encodeURIComponent(item.metadata.name)}`;
		if (tab && tab !== 'overview') {
			url.searchParams.set('tab', tab);
		}
		return url;
	}

	let queuedRowSelect: { item: RawResource; view: ResourceTableView } | null = null;

	function currentTabFilterNs(): string {
		return schema.scope === 'Cluster' ? '_cluster' : filterNamespace;
	}

	function isSameTargetAsActive(item: RawResource, targetUrl: URL): boolean {
		const targetNs = item.metadata.namespace || '_cluster';
		const activeNs = selectedItemNamespace || '_cluster';
		if (selectedItemName && selectedItemName === item.metadata.name && activeNs === targetNs) {
			return true;
		}
		if (inFlightTargetPath && inFlightTargetPath === targetUrl.pathname) {
			return true;
		}
		if (page.url.pathname === targetUrl.pathname) {
			return true;
		}
		return false;
	}

	async function handleRowSelect(item: RawResource, view: ResourceTableView) {
		const url = itemUrl(item);
		if (isSameTargetAsActive(item, url)) {
			saveSessionTableView(tableScope, view);
			if (selectedItemName && page.url.pathname === url.pathname) {
				const existingTab = currentResourceTab;
				if (!existingTab || $activeClusterResourceTabs.activeTabId !== existingTab.id) {
					openPreviewResourceTab(clusterId, {
						resourceKind: resource,
						namespace: item.metadata.namespace || '_cluster',
						name: item.metadata.name,
						tab: activeTab,
						container: currentContainer,
						logMode,
						filterNs: currentTabFilterNs()
					});
				}
			}
			return;
		}

		if (openingResource) {
			if (queuedRowSelect && itemUrl(queuedRowSelect.item).pathname === url.pathname) {
				return;
			}
			queuedRowSelect = { item, view };
			openPreviewResourceTab(clusterId, {
				resourceKind: resource,
				namespace: item.metadata.namespace || '_cluster',
				name: item.metadata.name,
				tab: 'overview',
				filterNs: currentTabFilterNs()
			});
			return;
		}

		let current: { item: RawResource; view: ResourceTableView } | null = { item, view };
		openingResource = true;
		try {
			while (current) {
				const targetUrl = itemUrl(current.item);
				inFlightTargetPath = targetUrl.pathname;
				saveSessionTableView(tableScope, current.view);
				openPreviewResourceTab(clusterId, {
					resourceKind: resource,
					namespace: current.item.metadata.namespace || '_cluster',
					name: current.item.metadata.name,
					tab: 'overview',
					filterNs: currentTabFilterNs()
				});
				const targetKey = rowKeyOf(current.item);
				lastOpenedRowKey = targetKey;
				const state: App.PageState = {
					...page.state,
					resourceTable: { scope: tableScope, view: current.view }
				};
				await goto(page.url.href, { shallow: true, replace: true, state });
				await goto(targetUrl, { state });
				const next = queuedRowSelect;
				queuedRowSelect = null;
				if (next && itemUrl(next.item).pathname === inFlightTargetPath) {
					current = null;
				} else {
					current = next;
				}
			}
		} finally {
			openingResource = false;
			inFlightTargetPath = null;
			if (wideScreen.current && !inspectorFullscreen && !error && lastOpenedRowKey) {
				await tick();
				const activeEl = typeof document !== 'undefined' ? document.activeElement : null;
				if (!activeEl || activeEl === document.body || activeEl.closest('tr[data-resource-row]')) {
					tableRef?.focusRowByKey(lastOpenedRowKey);
				}
			}
		}
	}

	async function handlePinRowSelect(item: RawResource, view: ResourceTableView) {
		saveSessionTableView(tableScope, view);
		const targetNs = item.metadata.namespace || '_cluster';
		const isCurrent =
			selectedItemName === item.metadata.name &&
			(selectedItemNamespace || '_cluster') === targetNs;
		openPinnedResourceTab(clusterId, {
			resourceKind: resource,
			namespace: targetNs,
			name: item.metadata.name,
			tab: isCurrent ? activeTab : 'overview',
			container: isCurrent ? currentContainer : undefined,
			logMode: isCurrent ? logMode : undefined,
			filterNs: currentTabFilterNs()
		});
		const url = itemUrl(item);
		if (!isSameTargetAsActive(item, url)) {
			await handleRowSelect(item, view);
		}
	}

	async function handleInspectorClose() {
		const restoreKey = selectedRowKey || lastOpenedRowKey;
		const curView = tableRef?.captureView(restoreKey);
		if (curView) {
			saveSessionTableView(tableScope, curView);
		}
		if (currentResourceTab && !currentResourceTab.pinned) {
			closeResourceTab(clusterId, currentResourceTab.id);
		} else {
			setActiveResourceTabId(clusterId, null);
		}
		inspectorFullscreen = false;
		const state: App.PageState | undefined = curView
			? { ...page.state, resourceTable: { scope: tableScope, view: curView } }
			: page.state;
		await goto(resourceListUrl(), { state });
		if (restoreKey) {
			await tick();
			tableRef?.focusRowByKey(restoreKey);
		}
	}

	function toggleFavoriteForItem(item: RawResource) {
		const ns = item.metadata.namespace;
		const name = item.metadata.name;
		if (!name) return;
		const nsSeg = encodeURIComponent(ns || '_cluster');
		toggleFavoriteItem(clusterId, {
			id: favoriteIdForResource(resource, ns, name),
			kind: 'resource',
			label: name,
			sublabel: ns || schema.displayName,
			resourceKind: resource,
			href: `/c/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(resource)}/${nsSeg}/${encodeURIComponent(name)}`
		});
	}

	function handleOpenBottomLogs(item?: RawResource) {
		const target = item ?? selectedResource;
		if (!target) return;
		const fromRowMenu = Boolean(item);
		if (resource === 'pods') {
			openBottomPodLogsTab(
				clusterId,
				target,
				fromRowMenu ? undefined : currentContainer,
				fromRowMenu ? 'current' : logMode
			);
		} else if (resource === 'deployments') {
			openBottomDeploymentLogsTab(clusterId, target);
		}
	}

	function handleOpenBottomEvents(item?: RawResource) {
		const target = item ?? selectedResource;
		if (!target) return;
		openBottomEventsTab(clusterId, resource, target);
	}

	function handleSplitPointerDown(e: PointerEvent) {
		if (!workbenchEl) return;
		e.preventDefault();
		splittingResize = true;
		const containerRect = workbenchEl.getBoundingClientRect();
		const maxW = Math.max(360, Math.floor(containerRect.width * 0.72));
		function onMove(moveEvent: PointerEvent) {
			const next = clampInspectorWidth(Math.round(containerRect.right - moveEvent.clientX), containerRect.width);
			inspectorWidth = next;
		}
		function onUp() {
			splittingResize = false;
			saveInspectorWidth(inspectorWidth);
			window.removeEventListener('pointermove', onMove);
			window.removeEventListener('pointerup', onUp);
			window.removeEventListener('pointercancel', onUp);
		}
		window.addEventListener('pointermove', onMove);
		window.addEventListener('pointerup', onUp);
		window.addEventListener('pointercancel', onUp);
	}

	function handleSplitKeydown(e: KeyboardEvent) {
		const rectWidth = workbenchEl ? workbenchEl.getBoundingClientRect().width : 0;
		const maxW = rectWidth > 0 ? Math.max(360, Math.floor(rectWidth * 0.72)) : 920;
		if (e.key === 'ArrowLeft') {
			e.preventDefault();
			inspectorWidth = Math.min(maxW, inspectorWidth + 24);
			saveInspectorWidth(inspectorWidth);
		} else if (e.key === 'ArrowRight') {
			e.preventDefault();
			inspectorWidth = Math.max(340, inspectorWidth - 24);
			saveInspectorWidth(inspectorWidth);
		} else if (e.key === 'Home') {
			e.preventDefault();
			inspectorWidth = 340;
			saveInspectorWidth(inspectorWidth);
		} else if (e.key === 'End') {
			e.preventDefault();
			inspectorWidth = Math.min(920, maxW);
			saveInspectorWidth(inspectorWidth);
		}
	}

	function updateInspectorUrl(url: URL) {
		const state = page.state;
		return goto(url.pathname + url.search, {
			replace: true,
			reset: false,
			...(state && { state })
		});
	}

	function handleTabChange(newTab: 'overview' | 'events' | 'yaml' | 'rollout' | 'logs') {
		const url = new URL(page.url.href);
		url.searchParams.set('tab', newTab);
		return updateInspectorUrl(url);
	}

	function setLogMode(url: URL, mode: 'current' | 'previous') {
		if (mode === 'previous') url.searchParams.set('logMode', mode);
		else url.searchParams.delete('logMode');
	}

	function handleOpenLogs(container: string, mode: 'current' | 'previous' = 'current') {
		const url = new URL(page.url.href);
		url.searchParams.set('tab', 'logs');
		url.searchParams.set('container', container);
		setLogMode(url, mode);
		return updateInspectorUrl(url);
	}

	function handleContainerChange(container: string) {
		const url = new URL(page.url.href);
		url.searchParams.set('container', container);
		return updateInspectorUrl(url);
	}

	function handleLogModeChange(mode: 'current' | 'previous') {
		const url = new URL(page.url.href);
		setLogMode(url, mode);
		return updateInspectorUrl(url);
	}

		onDestroy(() => {
		if (tableRef) {
			saveSessionTableView(tableScope, tableRef.captureView());
		}
		scopeGeneration++;
		selectedRequestGen++;
		if (abortController) {
			abortController.abort();
		}
		if (metricsAbortController) {
			metricsAbortController.abort();
		}
		if (selectedAbortController) {
			selectedAbortController.abort();
		}
		stopWatch();
		activeResourceCount.set(null);
	});
</script>

{#snippet resourceActionButtons()}
	{#if writableResource && actionTarget}
		<div class="resource-write-actions" aria-label={tr(loc, 'Операции с ресурсом', 'Resource actions')}>
			{#each actionsFor(writableResource) as action}
				<button class={action === 'delete' ? 'btn btn-danger' : 'hdr-btn'} type="button" onclick={() => openResourceAction(action)}>{getActionLabel(action, loc)}</button>
			{/each}
		</div>
	{/if}
{/snippet}

{#if actionMessage}<p class="alert alert-info action-result" role="status">{actionMessage}</p>{/if}

{#if !selectedItemName && error}
	<div class="clusters-scroll">
		<ErrorState
			type={errorType}
			message={error}
			actionLabel={t(loc, 'retry')}
			onAction={() => loadResources(++scopeGeneration)}
		/>
	</div>
{:else}
	{@const hideListPane = Boolean(selectedItemName) && (!wideScreen.current || inspectorFullscreen || Boolean(error))}
	{@const splitInspectorActive = Boolean(selectedItemName) && !error && wideScreen.current && !inspectorFullscreen}
	<div class="workbench-shell" bind:this={workbenchEl}>
		{#if !error}
			<div class="workbench-list-pane" style={hideListPane ? 'display: none;' : undefined}>
				{#key tableScope}
					<ResourceTable
						bind:this={tableRef}
						scope={tableScope}
						items={scopePending ? [] : items}
						kind={resource}
						loading={loading || scopePending}
						{metricsAvailable}
						{metricsMap}
						followSelectionOnArrow={Boolean(selectedItemName && !hideListPane)}
						selectedRowKey={selectedItemName ? selectedRowKey || lastOpenedRowKey : null}
						initialView={savedTableView}
						onSelect={handleRowSelect}
						onPinSelect={handlePinRowSelect}
						onViewSnapshot={(view, originScope) => saveSessionTableView(originScope || tableScope, view)}
						onRefresh={() => loadResources(++scopeGeneration)}
						onCreate={writableResource ? () => openResourceAction('create') : undefined}
						onContextMenuRequest={(item, anchor) => {
							contextMenu = { item, anchor };
						}}
						onEscape={selectedItemName ? () => void handleInspectorClose() : undefined}
					/>
				{/key}
			</div>
		{/if}

		{#if selectedItemName}
			{#if splitInspectorActive}
				<button
					type="button"
					class="workbench-resizer"
					class:dragging={splittingResize}
					aria-label={tr(loc, 'Изменить ширину панели инспектора', 'Resize inspector panel')}
					title={tr(loc, 'Перетащите или используйте ←/→', 'Drag or press ←/→')}
					onpointerdown={handleSplitPointerDown}
					onkeydown={handleSplitKeydown}
				></button>
			{/if}

			<div
				class="workbench-inspector-pane"
				class:fullscreen={!splitInspectorActive}
				style={splitInspectorActive ? `width: ${inspectorWidth}px;` : undefined}
			>
				{#if selectedLoading}
					<div style="padding: 48px; text-align: center; color: var(--text-muted); font-size: 13px;">
						{t(loc, 'loadingObj')}
					</div>
				{:else if selectedResource}
					<Inspector
						{clusterId}
						kind={resource}
						resource={selectedResource}
						{activeTab}
						{currentContainer}
						{logMode}
						isSidePane={wideScreen.current}
						isFullscreen={inspectorFullscreen || !wideScreen.current || Boolean(error)}
						isFavorite={isSelectedFavorite}
						isTabPinned={Boolean(currentResourceTab?.pinned)}
						actions={resourceActionButtons}
						onTabChange={handleTabChange}
						onContainerChange={handleContainerChange}
						onLogModeChange={handleLogModeChange}
						onOpenLogs={handleOpenLogs}
						onToggleFullscreen={wideScreen.current && !error ? () => (inspectorFullscreen = !inspectorFullscreen) : undefined}
						onToggleFavorite={() => selectedResource && toggleFavoriteForItem(selectedResource)}
						onToggleTabPin={() => {
							if (currentResourceTab) {
								togglePinResourceTab(clusterId, currentResourceTab.id);
							} else if (selectedItemName) {
								openPinnedResourceTab(clusterId, {
									resourceKind: resource,
									namespace: selectedItemNamespace || '_cluster',
									name: selectedItemName,
									tab: activeTab,
									container: currentContainer,
									logMode,
									filterNs: currentTabFilterNs()
								});
							}
						}}
						onOpenBottomLogs={resource === 'pods' || resource === 'deployments' ? () => handleOpenBottomLogs() : undefined}
						onOpenBottomEvents={() => handleOpenBottomEvents()}
						onClose={() => void handleInspectorClose()}
						onRefreshNeeded={() => syncSelectedResource()}
					/>
				{:else}
					<div class="clusters-scroll">
						<ErrorState
							type={selectedErrorType}
							title={selectedErrorType === 'forbidden' ? t(loc, 'forbiddenTitle') : t(loc, 'objectNotFound')}
							message={selectedError || (loc === 'en' ? `Resource ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} was not found.` : `Ресурс ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} не найден в кластере.`)}
							actionLabel={t(loc, 'backToList')}
							onAction={() => void handleInspectorClose()}
						/>
					</div>
				{/if}
			</div>
		{/if}
	</div>
{/if}

{#if contextMenu}
	{@const menuItem = contextMenu.item}
	{@const menuFavId = favoriteIdForResource(resource, menuItem.metadata.namespace, menuItem.metadata.name)}
	{@const menuIsFav = ($clusterNavStore[clusterId]?.favorites || []).some((entry) => entry.id === menuFavId)}
	{@const menuWriteActions =
		writableResource &&
		menuItem.metadata.uid &&
		menuItem.metadata.namespace &&
		!menuItem.metadata.deletionTimestamp
			? actionsFor(writableResource).filter(
					(a): a is Exclude<ActionKind, 'create'> => a !== 'create'
				)
			: []}
	<RowContextMenu
		item={menuItem}
		kind={resource}
		anchor={contextMenu.anchor}
		isFavorite={menuIsFav}
		canPortForward={canPortForward && advertisedTCP(resource, menuItem).length > 0}
		writeActions={menuWriteActions}
		onOpenTab={(tab, opts) => {
			if (opts?.inBottomDock && tab === 'logs') {
				handleOpenBottomLogs(menuItem);
				return;
			}
			const view = tableRef?.captureView(rowKeyOf(menuItem));
			if (view) {
				saveSessionTableView(tableScope, view);
			}
			if (opts?.newTab) {
				openPinnedResourceTab(clusterId, {
					resourceKind: resource,
					namespace: menuItem.metadata.namespace || '_cluster',
					name: menuItem.metadata.name,
					tab,
					filterNs: currentTabFilterNs()
				});
			} else {
				openPreviewResourceTab(clusterId, {
					resourceKind: resource,
					namespace: menuItem.metadata.namespace || '_cluster',
					name: menuItem.metadata.name,
					tab,
					filterNs: currentTabFilterNs()
				});
			}
			const state: App.PageState | undefined = view
				? { ...page.state, resourceTable: { scope: tableScope, view } }
				: page.state;
			lastOpenedRowKey = rowKeyOf(menuItem);
			void goto(itemUrl(menuItem, tab), { state });
		}}
		onToggleFavorite={() => toggleFavoriteForItem(menuItem)}
		onPortForward={() => {
			lastOpenedRowKey = rowKeyOf(menuItem);
			void goto(itemUrl(menuItem, 'overview'), { state: page.state });
		}}
		onWriteAction={(act) => openResourceAction(act, menuItem)}
		onClose={(restoreFocus) => {
			const trigger = contextMenu?.anchor.triggerEl;
			contextMenu = null;
			if (restoreFocus && trigger?.isConnected) {
				trigger.focus({ preventScroll: true });
			}
		}}
	/>
{/if}

{#if visibleAction}
	<ResourceActionDialog
		clusterId={visibleAction.clusterId}
		clusterLabel={$activeCluster?.displayName}
		resource={visibleAction.resource}
		kind={schema.kind}
		apiVersion={schema.apiVersion}
		action={visibleAction.action}
		target={visibleAction.target}
		onClose={() => (actionDialog = null)}
		onAccepted={actionAccepted}
		onReload={reloadActionScope}
	/>
{/if}

<style>
	.resource-write-actions {display:flex; flex-wrap:wrap; gap:6px; padding:6px 16px;}
	.action-result {margin:8px 16px;}
</style>
