<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiClientError } from '../../api/client';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { getSharedWebSocket } from '../../api/websocket';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		namespacesForbiddenStore,
		isCurrentResourceClusterScoped
	} from '../../stores/clusters';
	import { getSchema } from '../../resources/schemaRegistry';
	import ResourceTable, { type ResourceTableView } from './ResourceTable.svelte';
	import Inspector from '../inspector/Inspector.svelte';
	import ErrorState from '../common/ErrorState.svelte';
	import ResourceActionDialog from './ResourceActionDialog.svelte';
	import { activeCluster } from '../../stores/clusters';
	import { actionLabels, actionsFor, isActionResource, resourceActionsEnabled, type ActionKind, type ActionResource } from '../../api/resourceActions';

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

	// State
	let items = $state<RawResource[]>([]);
	let loading = $state(true);
	let error = $state<string | null>(null);
	let errorType = $state<'forbidden' | 'tls' | 'offline' | 'error'>('error');
	let resourceVersion = $state<string>('');

	// Filter namespace from query param 'ns'
	let filterNamespace = $derived(page.url.searchParams.get('ns') || '*');
	let tableScope = $derived(JSON.stringify([
		clusterId, resource, schema.scope === 'Cluster' ? '_cluster' : filterNamespace
	]));
	let savedTableView = $derived.by(() => {
		const saved = page.state?.resourceTable;
		return saved?.scope === tableScope ? saved.view : undefined;
	});
	let openingResource = false;

	// Selected resource for full-page details
	let selectedResource = $state<RawResource | null>(null);
	let selectedLoading = $state(false);
	let selectedError = $state<string | null>(null);
	let selectedErrorType = $state<'forbidden' | 'notfound' | 'error'>('notfound');
	let selectedAbortController: AbortController | null = null;
	let selectedRequestGen = 0;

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
	let visibleAction = $derived(actionDialog && actionDialog.clusterId === clusterId && actionDialog.resource === writableResource &&
		(actionDialog.target ? actionDialog.target.uid === actionTarget?.metadata.uid : !selectedItemName) ? actionDialog : null);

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

	function openResourceAction(action: ActionKind) {
		if (!writableResource || actionDialog) return;
		const selected = actionTarget;
		if (action === 'create') {
			if (selectedItemName) return;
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
		void loadResources(++scopeGeneration).then(() => syncSelectedResource());
	}

	function actionAccepted() {
		actionMessage = visibleAction?.action === 'delete'
			? 'Запрос на удаление принят. Объект может ещё завершаться.'
			: 'Запрос принят Kubernetes. Состояние ресурсов обновляется.';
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

			startWatch(currentGen);
		} catch (err: any) {
			if (currentGen !== scopeGeneration) return;
			if (err?.name === 'AbortError') return;

			items = [];
			activeResourceCount.set(null); // Unknown / error -> '-'

			if (err instanceof ApiClientError) {
				if (err.status === 403) {
					errorType = 'forbidden';
					error = err.message || '403: Недостаточно прав для чтения ресурсов';
				} else if (err.code === 'TLS_ERROR') {
					errorType = 'tls';
					error = err.message || 'Ошибка TLS сертификата';
				} else if (err.code === 'UNREACHABLE') {
					errorType = 'offline';
					error = err.message || 'Кластер недоступен';
				} else {
					errorType = 'error';
					error = err.message || 'Ошибка загрузки ресурсов';
				}
			} else {
				errorType = 'error';
				error = err?.message || 'Не удалось загрузить ресурсы';
			}
		} finally {
			if (currentGen === scopeGeneration) {
				loading = false;
			}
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

				const matchKey = (r: RawResource) =>
					(r.metadata.uid && r.metadata.uid === obj.metadata.uid) ||
					(r.metadata.name === obj.metadata.name && r.metadata.namespace === obj.metadata.namespace);

				if (event.eventType === 'ADDED') {
					const idx = items.findIndex(matchKey);
					if (idx >= 0) {
						items[idx] = obj;
					} else {
						items = [obj, ...items];
					}
				} else if (event.eventType === 'MODIFIED') {
					const idx = items.findIndex(matchKey);
					if (idx >= 0) {
						items[idx] = obj;
					} else {
						items = [obj, ...items];
					}
					if (selectedResource && matchKey(selectedResource)) {
						selectedResource = obj;
					}
				} else if (event.eventType === 'DELETED') {
					items = items.filter((r) => !matchKey(r));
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
					error = err?.message || 'Ошибка потока ресурсов';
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

			selectedResource = fetched;
			selectedError = null;
		} catch (err: any) {
			if (currentSelectedGen !== selectedRequestGen) return;
			if (err?.name === 'AbortError') return;

			selectedResource = null;
			if (err instanceof ApiClientError && err.status === 403) {
				selectedErrorType = 'forbidden';
				selectedError = err.message || '403: Недостаточно прав для чтения объекта';
			} else if (err instanceof ApiClientError && err.status === 404) {
				selectedErrorType = 'notfound';
				selectedError = `Ресурс ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} не найден в кластере.`;
			} else {
				selectedErrorType = 'error';
				selectedError = err?.message || 'Ошибка загрузки объекта';
			}
		} finally {
			if (currentSelectedGen === selectedRequestGen) {
				selectedLoading = false;
			}
		}
	}

	// Reactive Scope Key Effect
	$effect(() => {
		const scopeKey = `${clusterId}:${resource}:${schema.scope === 'Cluster' ? '_cluster' : filterNamespace}`;
		void scopeKey;

		const currentGen = ++scopeGeneration;

		stopWatch();
		if (abortController) {
			abortController.abort();
		}
		if (selectedAbortController) {
			selectedAbortController.abort();
		}
		selectedRequestGen++;

		items = [];
		error = null;
		loading = true;

		activeClusterId.set(clusterId);

		loadNamespacesList(currentGen);
		loadResources(currentGen);
	});

	$effect(() => {
		// When selected name or namespace changes, sync selected resource
		syncSelectedResource();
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
					const matches =
						(snapshot.uid && obj.metadata.uid === snapshot.uid) ||
						(obj.metadata.name === snapshot.name && obj.metadata.namespace === snapshot.namespace);
					if (!matches) return;
					if (event.eventType === 'ADDED' || event.eventType === 'MODIFIED') {
						selectedResource = obj;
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

	async function handleRowSelect(item: RawResource, view: ResourceTableView) {
		if (openingResource) return;
		const url = resourceListUrl();
		url.pathname += `/${encodeURIComponent(item.metadata.namespace || '_cluster')}/${encodeURIComponent(item.metadata.name)}`;
		const state: App.PageState = { ...page.state, resourceTable: { scope: tableScope, view } };
		openingResource = true;
		try {
			await goto(page.url.href, { shallow: true, replace: true, state });
			await goto(url, { state });
		} finally {
			openingResource = false;
		}
	}

	function handleInspectorClose() {
		goto(resourceListUrl(), { state: page.state });
	}

	function updateInspectorUrl(url: URL) {
		const state = page.state;
		return goto(url.pathname + url.search, { replace: true, reset: false, ...(state && { state }) });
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
		scopeGeneration++;
		selectedRequestGen++;
		if (abortController) {
			abortController.abort();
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
		<div class="resource-write-actions" aria-label="Операции с ресурсом">
			{#each actionsFor(writableResource) as action}
				<button class={action === 'delete' ? 'btn btn-danger' : 'hdr-btn'} type="button" onclick={() => openResourceAction(action)}>{actionLabels[action]}</button>
			{/each}
		</div>
	{/if}
{/snippet}

{#if actionMessage}<p class="alert alert-info action-result" role="status">{actionMessage}</p>{/if}

{#if selectedItemName}
	<!-- FULL WIDTH DETAIL VIEW PAGE (Replacing old bottom dock) -->
	{#if selectedLoading}
		<div style="padding: 48px; text-align: center; color: var(--text-muted); font-size: 13px;">
			Загрузка информации об объекте...
		</div>
	{:else if selectedResource}
		<Inspector
			{clusterId}
			kind={resource}
			resource={selectedResource}
			{activeTab}
			{currentContainer}
			{logMode}
			actions={resourceActionButtons}
			onTabChange={handleTabChange}
			onContainerChange={handleContainerChange}
			onLogModeChange={handleLogModeChange}
				onOpenLogs={handleOpenLogs}
			onClose={handleInspectorClose}
			onRefreshNeeded={() => syncSelectedResource()}
		/>
	{:else}
		<div class="clusters-scroll">
			<ErrorState
				type={selectedErrorType}
				title={selectedErrorType === 'forbidden' ? '403 · Недостаточно прав' : 'Объект не найден'}
				message={selectedError || `Ресурс ${resource}/${selectedItemNamespace ? selectedItemNamespace + '/' : ''}${selectedItemName} не найден в кластере.`}
				actionLabel="К списку"
				onAction={handleInspectorClose}
			/>
		</div>
	{/if}
{:else if error}
	<div class="clusters-scroll">
		<ErrorState
			type={errorType}
			message={error}
			actionLabel="Повторить попытку"
			onAction={() => loadResources(++scopeGeneration)}
		/>
	</div>
{:else}
	<!-- FULL WIDTH APTAKUBE TABLE VIEW -->
	{#key `${clusterId}:${resource}`}
		<ResourceTable
			{items}
			kind={resource}
			{loading}
			initialView={savedTableView}
			onSelect={handleRowSelect}
			onRefresh={() => loadResources(++scopeGeneration)}
			onCreate={writableResource ? () => openResourceAction('create') : undefined}
		/>
	{/key}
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
