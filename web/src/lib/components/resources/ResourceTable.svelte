<script module lang="ts">
	export interface ResourceTableView {
		searchQuery: string;
		sortColumn: string;
		sortDirection: 'asc' | 'desc';
		hiddenColumns: Record<string, boolean>;
		columnOrder?: string[];
		columnWidths?: Record<string, number>;
		pinName?: boolean;
		statusFilter?: string;
		scrollTop: number;
		scrollLeft: number;
		focusedRow: string;
		capturedSeq?: number;
	}

	let snapshotSeq = 0;
</script>

<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { groupEventRows, matchesEvent } from '../../resources/relatedEvents';
	import type { ResourceMetricsItem } from '../../api/telemetry';
	import {
		calculatePodReason,
		calculatePodRestarts,
		getSchema,
		getSchemaSummary,
		getStatusBuckets,
		itemStatusBucket,
		type ColumnDefinition,
		type ResourceSummary
	} from '../../resources/schemaRegistry';
	import { localeStore, pluralizeLocale, t, tr, translateColumnHeader } from '../../i18n';
	import { formatTableMetricCell } from '../../resources/tableMetrics';
	import { MAX_DEPLOYMENT_LOG_SOURCES } from '../../resources/deploymentLogs';
	import PodLogsDialog from './PodLogsDialog.svelte';
	import {
		ArrowDown,
		ArrowUp,
		Check,
		Copy,
		ListChecks,
		Logs,
		MoreHorizontal,
		Pin,
		RefreshCw,
		RotateCcw,
		Search,
		SlidersHorizontal,
		X
	} from '@lucide/svelte';

	interface Props {
		items: RawResource[];
		kind?: ResourceKind;
		podLogClusterId?: string;
		bulkActionsEnabled?: boolean;
		scope?: string;
		presentation?: Pick<
			import('../../resources/schemaRegistry').ResourceSchema,
			'displayName' | 'scope' | 'columns' | 'getSummary'
		>;
		loading?: boolean;
		selectionEnabled?: boolean;
		followSelectionOnArrow?: boolean;
		initialView?: ResourceTableView;
		selectedRowKey?: string | null;
		metricsAvailable?: boolean;
		metricsMap?: Map<string, ResourceMetricsItem>;
		onSelect: (item: RawResource, view: ResourceTableView) => void;
		onPinSelect?: (item: RawResource, view: ResourceTableView) => void;
		onRefresh?: () => void;
		onCreate?: () => void;
		onBulkAction?: (action: 'scale' | 'restart', targets: RawResource[]) => void;
		onContextMenuRequest?: (
			item: RawResource,
			anchor: { x: number; y: number; triggerEl?: HTMLElement }
		) => void;
		onEscape?: () => void;
		onViewSnapshot?: (view: ResourceTableView, originScope?: string) => void;
	}

	let {
		items = [],
		kind,
		podLogClusterId,
		bulkActionsEnabled = false,
		scope,
		presentation,
		loading = false,
		selectionEnabled = true,
		followSelectionOnArrow = false,
		initialView,
		selectedRowKey = null,
		metricsAvailable = false,
		metricsMap,
		onSelect,
		onPinSelect,
		onRefresh,
		onCreate,
		onBulkAction,
		onContextMenuRequest,
		onEscape,
		onViewSnapshot
	}: Props = $props();

	interface InternalColumn extends ColumnDefinition {
		sortAccessor?: (item: RawResource) => string | number;
	}

	let schema = $derived(presentation || getSchema(kind!));
	let loc = $derived($localeStore);
	let podsTable = $derived(kind === 'pods' && !presentation);
	// This component is keyed by cluster, resource kind and namespace. Keep the
	// selection local, independent of filters, and never follow a reused Pod name.
	let pickingLogs = $state(false);
	let logsOpen = $state(false);
	let selectedUids = $state<string[]>([]);
	let selectedPods = $derived(selectedUids.length
		? items.filter(item => selectedUids.includes(item.metadata.uid ?? ''))
		: []);
	let atLimit = $derived(selectedPods.length >= MAX_DEPLOYMENT_LOG_SOURCES);

	function toggleLogPod(item: RawResource) {
		const uid = item.metadata.uid;
		if (!uid || !item.metadata.namespace) return;
		const ids = selectedPods.map(pod => pod.metadata.uid!);
		if (ids.includes(uid)) selectedUids = ids.filter(id => id !== uid);
		else if (!atLimit) selectedUids = [...ids, uid];
	}

	function cancelLogSelection() {
		pickingLogs = false;
		selectedUids = [];
	}

	const MAX_BULK_WORKLOAD_TARGETS = 10;
	interface BulkSelectionEntry {
		uid: string;
		namespace: string;
		name: string;
	}
	let bulkAvailable = $derived(
		!presentation &&
			(kind === 'deployments' || kind === 'statefulsets') &&
			bulkActionsEnabled &&
			Boolean(onBulkAction)
	);
	let pickingBulk = $state(false);
	let selectedBulkEntries = $state<BulkSelectionEntry[]>([]);

	function nonEmptyMeta(value: unknown): string | null {
		if (typeof value !== 'string') return null;
		const trimmed = value.trim();
		return trimmed.length > 0 ? trimmed : null;
	}

	function isBulkEligible(item: RawResource): boolean {
		const meta = item?.metadata;
		if (!meta || meta.deletionTimestamp) return false;
		const ns = nonEmptyMeta(meta.namespace);
		const name = nonEmptyMeta(meta.name);
		const uid = nonEmptyMeta(meta.uid);
		const rv = nonEmptyMeta(meta.resourceVersion);
		return Boolean(ns && ns !== '*' && ns !== '_cluster' && name && uid && rv);
	}

	function matchesBulkEntry(item: RawResource, entry: BulkSelectionEntry): boolean {
		return (
			isBulkEligible(item) &&
			nonEmptyMeta(item.metadata.uid) === entry.uid &&
			nonEmptyMeta(item.metadata.namespace) === entry.namespace &&
			nonEmptyMeta(item.metadata.name) === entry.name
		);
	}

	let bulkSelectionMap = $derived.by(() => {
		const map = new Map<string, BulkSelectionEntry>();
		for (const entry of selectedBulkEntries) {
			map.set(entry.uid, entry);
		}
		return map;
	});

	export function clearBulkSelection() {
		pickingBulk = false;
		selectedBulkEntries = [];
	}

	let lastBulkScopeKey = untrack(() => JSON.stringify([scope, kind, Boolean(presentation)]));
	$effect(() => {
		const nextScope = JSON.stringify([scope, kind, Boolean(presentation)]);
		if (nextScope !== lastBulkScopeKey) {
			lastBulkScopeKey = nextScope;
			untrack(clearBulkSelection);
		}
	});

	function isBulkRowSelected(item: RawResource): boolean {
		if (!bulkAvailable || !pickingBulk) return false;
		const uid = nonEmptyMeta(item.metadata?.uid);
		if (!uid) return false;
		const entry = bulkSelectionMap.get(uid);
		return Boolean(entry && matchesBulkEntry(item, entry));
	}

	function cloneBulkSnapshot(item: RawResource): RawResource {
		return JSON.parse(JSON.stringify(item)) as RawResource;
	}

	let showMetricColumns = $derived(
		!presentation && (kind === 'pods' || kind === 'nodes') && metricsAvailable
	);
	let prefsKey = $derived(
		!presentation && kind ? `kind:${kind}` : `pres:${schema.displayName}`
	);
	let paneWidth = $state(0);

	interface SavedTableLayout {
		columnOrder?: string[];
		columnWidths?: Record<string, number>;
		pinName?: boolean;
	}

	function loadLayoutPrefs(key: string): SavedTableLayout {
		if (
			typeof window === 'undefined' ||
			typeof localStorage === 'undefined' ||
			typeof localStorage.getItem !== 'function'
		) {
			return {};
		}
		try {
			const raw = localStorage.getItem(`nodus_table_layout_v1_${key}`);
			if (!raw) return {};
			const parsed = JSON.parse(raw) as Record<string, unknown>;
			if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
			const result: SavedTableLayout = {};
			if (Array.isArray(parsed.columnOrder)) {
				result.columnOrder = parsed.columnOrder.filter(
					(id): id is string => typeof id === 'string' && id.length > 0 && id.length <= 64
				);
			}
			if (parsed.columnWidths && typeof parsed.columnWidths === 'object' && !Array.isArray(parsed.columnWidths)) {
				const cleanWidths: Record<string, number> = {};
				for (const [colId, val] of Object.entries(parsed.columnWidths as Record<string, unknown>)) {
					if (typeof val === 'number' && Number.isFinite(val)) {
						cleanWidths[colId] = Math.max(64, Math.min(680, Math.round(val)));
					}
				}
				result.columnWidths = cleanWidths;
			}
			if (typeof parsed.pinName === 'boolean') {
				result.pinName = parsed.pinName;
			}
			return result;
		} catch {
			return {};
		}
	}

	function saveLayoutPrefs(key: string, layout: SavedTableLayout) {
		if (
			typeof window === 'undefined' ||
			typeof localStorage === 'undefined' ||
			typeof localStorage.setItem !== 'function'
		) {
			return;
		}
		try {
			localStorage.setItem(`nodus_table_layout_v1_${key}`, JSON.stringify(layout));
		} catch {
			// Ignore quota errors
		}
	}

	const instanceScope = untrack(() => scope);
	const savedView = untrack(() => initialView);
	const savedLayout = untrack(() => loadLayoutPrefs(prefsKey));

	let searchQuery = $state(savedView?.searchQuery ?? '');
	let statusFilter = $state(savedView?.statusFilter ?? '');
	let sortColId = $state(savedView?.sortColumn ?? 'name');
	let sortDirection = $state<'asc' | 'desc'>(savedView?.sortDirection ?? 'asc');
	let liveScrollTop = savedView?.scrollTop ?? 0;
	let liveScrollLeft = savedView?.scrollLeft ?? 0;
	let colSettingsOpen = $state(false);
	let colSettingsWrap = $state<HTMLDivElement>();
	let colSettingsBtn = $state<HTMLButtonElement>();
	let tableContainer = $state<HTMLDivElement>();
	let searchInput = $state<HTMLInputElement>();
	let restoredView = false;
	let hadActiveSearch = false;
	let searchAnnouncement = $state('');
	let copyAnnouncement = $state('');
	let copiedCellKey = $state<string | null>(null);
	let copyResetTimer: ReturnType<typeof setTimeout> | undefined;

	let pinName = $state<boolean>(savedView?.pinName ?? savedLayout.pinName ?? true);
	let colOrder = $state<string[]>(savedView?.columnOrder ?? savedLayout.columnOrder ?? []);
	let colWidths = $state<Record<string, number>>(
		savedView?.columnWidths ?? savedLayout.columnWidths ?? {}
	);

	// Drag reorder & resize state
	let draggedColId = $state<string | null>(null);
	let dropTargetColId = $state<string | null>(null);
	let resizingColId = $state<string | null>(null);

	const MONO_MUTED_COLS = new Set(['node', 'version', 'storageClass', 'volume', 'claim', 'schedule', 'roles']);
	const MONO_COLS = new Set([
		'clusterIP',
		'externalIP',
		'address',
		'hosts',
		'ports',
		'podSelector',
		'capacity',
		'cpu',
		'memory'
	]);
	const TIME_COLS = new Set(['age', 'lastRestart', 'lastSeen', 'lastSchedule', 'duration']);
	const TABULAR_COLS = new Set([
		'age',
		'ready',
		'lastRestart',
		'lastSeen',
		'lastSchedule',
		'duration',
		'completions',
		'capacity',
		'cpu',
		'memory'
	]);

	let hiddenCols = $state<Record<string, boolean>>({
		...Object.fromEntries(untrack(() => schema.columns.map((c) => [c.id, c.defaultVisible === false]))),
		...savedView?.hiddenColumns
	});

	let presentationColumns = '';
	$effect(() => {
		if (!presentation) return;
		const signature = JSON.stringify(presentation.columns.map((c) => [c.id, c.defaultVisible]));
		if (signature !== presentationColumns) {
			presentationColumns = signature;
			hiddenCols = Object.fromEntries(
				presentation.columns.map((c) => [c.id, c.defaultVisible === false])
			);
			sortColId = 'name';
			colSettingsOpen = false;
		}
	});

	let baseColumns = $derived.by<InternalColumn[]>(() => {
		const cols: InternalColumn[] = [...schema.columns];
		if (showMetricColumns && kind && (kind === 'pods' || kind === 'nodes')) {
			const metricCols: InternalColumn[] = [
				{
					id: 'cpu',
					header: 'CPU',
					align: 'right',
					accessor: (item) => formatTableMetricCell(kind, item, metricsMap, 'cpu', loc).text,
					sortAccessor: (item) => formatTableMetricCell(kind, item, metricsMap, 'cpu', loc).sortValue
				},
				{
					id: 'memory',
					header: 'RAM',
					align: 'right',
					accessor: (item) => formatTableMetricCell(kind, item, metricsMap, 'memory', loc).text,
					sortAccessor: (item) => formatTableMetricCell(kind, item, metricsMap, 'memory', loc).sortValue
				}
			];
			const ageIdx = cols.findIndex((c) => c.id === 'age');
			if (ageIdx >= 0) {
				cols.splice(ageIdx, 0, ...metricCols);
			} else {
				cols.push(...metricCols);
			}
		}
		return cols;
	});

	const columns = $derived.by<InternalColumn[]>(() => {
		const byId = new Map(baseColumns.map((c) => [c.id, c]));
		const ordered: InternalColumn[] = [];
		const seen = new Set<string>();

		for (const id of colOrder) {
			const col = byId.get(id);
			if (col && !seen.has(id)) {
				ordered.push(col);
				seen.add(id);
			}
		}
		for (const col of baseColumns) {
			if (!seen.has(col.id)) {
				ordered.push(col);
				seen.add(col.id);
			}
		}

		if (pinName) {
			const nameIdx = ordered.findIndex((c) => c.id === 'name');
			if (nameIdx > 0) {
				const [nameCol] = ordered.splice(nameIdx, 1);
				ordered.unshift(nameCol);
			}
		}

		if (podsTable && paneWidth > 0 && paneWidth <= 560 && !colOrder.length) {
			const priority = ordered.filter((col) => col.id === 'name' || col.id === 'status');
			return [...priority, ...ordered.filter((col) => !priority.includes(col))];
		}

		return ordered;
	});

	let hasCustomWidths = $derived(Object.keys(colWidths).length > 0);

	$effect(() => {
		if (!colSettingsOpen || typeof window === 'undefined') return;
		function onPointerDown(e: PointerEvent) {
			const target = e.target as Node | null;
			if (target && colSettingsWrap && !colSettingsWrap.contains(target)) {
				colSettingsOpen = false;
			}
		}
		function onKeydown(e: KeyboardEvent) {
			if (e.key === 'Escape') {
				e.preventDefault();
				e.stopPropagation();
				colSettingsOpen = false;
				colSettingsBtn?.focus();
			}
		}
		window.addEventListener('pointerdown', onPointerDown);
		window.addEventListener('keydown', onKeydown, true);
		return () => {
			window.removeEventListener('pointerdown', onPointerDown);
			window.removeEventListener('keydown', onKeydown, true);
		};
	});

	$effect(() => {
		if (!savedView || restoredView || loading) return;
		restoredView = true;
		void tick().then(() => {
			if (!tableContainer?.isConnected) return;
			tableContainer.scrollTop = savedView.scrollTop;
			tableContainer.scrollLeft = savedView.scrollLeft;
			const row = Array.from(
				tableContainer.querySelectorAll<HTMLTableRowElement>('tr[data-resource-row]')
			).find((row) => row.dataset.resourceRow === savedView.focusedRow);
			(row ?? searchInput)?.focus({ preventScroll: true });
		});
	});

	export function captureView(focusedRowOverride?: string): ResourceTableView {
		const activeEl = typeof document !== 'undefined' ? (document.activeElement as HTMLElement | null) : null;
		const focusedAttr = activeEl?.closest<HTMLElement>('tr[data-resource-row]')?.dataset.resourceRow || '';
		return {
			searchQuery,
			statusFilter,
			sortColumn: sortColId,
			sortDirection,
			hiddenColumns: { ...hiddenCols },
			columnOrder: [...colOrder],
			columnWidths: { ...colWidths },
			pinName,
			scrollTop: tableContainer?.scrollTop ?? liveScrollTop,
			scrollLeft: tableContainer?.scrollLeft ?? liveScrollLeft,
			focusedRow: focusedRowOverride ?? (focusedAttr || selectedRowKey || ''),
			capturedSeq: ++snapshotSeq
		};
	}

	function emitSnapshot() {
		if (!onViewSnapshot) return;
		if (savedView && !restoredView) return;
		onViewSnapshot(captureView(), instanceScope);
	}

	function handleTableScroll() {
		if (!tableContainer) return;
		liveScrollTop = tableContainer.scrollTop;
		liveScrollLeft = tableContainer.scrollLeft;
		emitSnapshot();
	}

	onDestroy(() => {
		if (!onViewSnapshot) return;
		if (savedView && !restoredView) {
			onViewSnapshot(savedView, instanceScope);
			return;
		}
		onViewSnapshot(captureView(), instanceScope);
	});

	export function focusRowByKey(key: string): boolean {
		if (!tableContainer?.isConnected) return false;
		const row = Array.from(
			tableContainer.querySelectorAll<HTMLTableRowElement>('tr[data-resource-row]')
		).find((r) => r.dataset.resourceRow === key);
		if (!row) return false;
		row.focus({ preventScroll: true });
		return true;
	}

	function persistLayout() {
		saveLayoutPrefs(prefsKey, {
			columnOrder: colOrder,
			columnWidths: colWidths,
			pinName
		});
		onViewSnapshot?.(captureView(), instanceScope);
	}

	function rowKey(item: RawResource) {
		return item.metadata.uid || `${item.metadata.namespace}/${item.metadata.name}`;
	}

	function isEmptyCell(val: string | number): boolean {
		return val === '—' || val === '<none>';
	}

	function resourceCellClass(colId: string, val: string | number): string {
		if (colId === 'name' || colId === 'status') return '';
		const empty = isEmptyCell(val);
		if (colId === 'namespace' || MONO_MUTED_COLS.has(colId)) {
			return empty ? 'res-col-mono res-col-muted res-cell-empty' : 'res-col-mono res-col-muted';
		}
		if (MONO_COLS.has(colId)) {
			return empty ? 'res-col-mono res-cell-empty' : 'res-col-mono';
		}
		if (colId === 'restarts') {
			return typeof val === 'number' && val > 0 ? 'res-col-emphasis' : 'res-col-muted';
		}
		if (TIME_COLS.has(colId)) {
			return empty ? 'res-col-muted res-cell-empty' : 'res-col-muted';
		}
		if (colId === 'reason') {
			return empty || val === 'Completed' ? 'res-cell-empty' : 'res-col-emphasis';
		}
		return empty ? 'res-cell-empty' : '';
	}

	function clearSearch() {
		searchQuery = '';
		searchInput?.focus({ preventScroll: true });
	}

	let visibleEligibleBulkItems = $derived.by<RawResource[]>(() => {
		if (!bulkAvailable || !pickingBulk) return [];
		const seen = new Set<string>();
		const out: RawResource[] = [];
		for (const item of filteredItems) {
			if (!isBulkEligible(item)) continue;
			const uid = item.metadata.uid!.trim();
			if (seen.has(uid)) continue;
			seen.add(uid);
			out.push(item);
		}
		return out;
	});

	let selectedBulkItems = $derived.by<RawResource[]>(() => {
		if (!bulkAvailable || !pickingBulk || selectedBulkEntries.length === 0) return [];
		const seen = new Set<string>();
		const out: RawResource[] = [];
		for (const item of filteredItems) {
			const uid = nonEmptyMeta(item.metadata?.uid);
			if (!uid || seen.has(uid)) continue;
			const entry = bulkSelectionMap.get(uid);
			if (entry && matchesBulkEntry(item, entry)) {
				seen.add(uid);
				out.push(item);
				if (out.length >= MAX_BULK_WORKLOAD_TARGETS) break;
			}
		}
		return out;
	});

	let bulkAtLimit = $derived(selectedBulkItems.length >= MAX_BULK_WORKLOAD_TARGETS);
	let maxSelectableVisible = $derived(Math.min(visibleEligibleBulkItems.length, MAX_BULK_WORKLOAD_TARGETS));
	let allVisibleBulkSelected = $derived(
		maxSelectableVisible > 0 && selectedBulkItems.length === maxSelectableVisible
	);
	let someVisibleBulkSelected = $derived(
		selectedBulkItems.length > 0 && selectedBulkItems.length < maxSelectableVisible
	);

	$effect(() => {
		if (!bulkAvailable) {
			if (pickingBulk || selectedBulkEntries.length > 0) {
				untrack(clearBulkSelection);
			}
			return;
		}
		if (!pickingBulk || selectedBulkEntries.length === 0) return;
		const validUids = new Set<string>();
		for (const item of filteredItems) {
			const uid = nonEmptyMeta(item.metadata?.uid);
			if (!uid) continue;
			const entry = bulkSelectionMap.get(uid);
			if (entry && matchesBulkEntry(item, entry)) {
				validUids.add(uid);
			}
		}
		if (validUids.size !== selectedBulkEntries.length) {
			untrack(() => {
				selectedBulkEntries = selectedBulkEntries.filter((entry) => validUids.has(entry.uid));
			});
		}
	});

	function toggleBulkTarget(item: RawResource) {
		if (!bulkAvailable || !pickingBulk || !isBulkEligible(item)) return;
		const uid = item.metadata.uid!.trim();
		const namespace = item.metadata.namespace!.trim();
		const name = item.metadata.name!.trim();
		const currentIds = new Set(selectedBulkItems.map((r) => r.metadata.uid!.trim()));
		if (currentIds.has(uid)) {
			selectedBulkEntries = selectedBulkEntries.filter((entry) => entry.uid !== uid);
		} else if (selectedBulkItems.length < MAX_BULK_WORKLOAD_TARGETS) {
			selectedBulkEntries = [
				...selectedBulkEntries.filter((entry) => entry.uid !== uid),
				{ uid, namespace, name }
			];
		}
	}

	function toggleAllVisibleBulk() {
		if (!bulkAvailable || !pickingBulk) return;
		if (allVisibleBulkSelected) {
			selectedBulkEntries = [];
			return;
		}
		selectedBulkEntries = visibleEligibleBulkItems
			.slice(0, MAX_BULK_WORKLOAD_TARGETS)
			.map((item) => ({
				uid: item.metadata.uid!.trim(),
				namespace: item.metadata.namespace!.trim(),
				name: item.metadata.name!.trim()
			}));
	}

	function launchBulkAction(action: 'scale' | 'restart') {
		if (!bulkAvailable || !pickingBulk || !onBulkAction) return;
		const eligible = selectedBulkItems.filter(isBulkEligible).slice(0, MAX_BULK_WORKLOAD_TARGETS);
		if (eligible.length === 0) return;
		onBulkAction(action, eligible.map(cloneBulkSnapshot));
	}

	function resetAllFilters() {
		searchQuery = '';
		statusFilter = '';
		groupEvents = false;
		searchInput?.focus({ preventScroll: true });
	}

	function handleSearchKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && searchQuery) {
			e.preventDefault();
			e.stopPropagation();
			clearSearch();
		}
	}

	function selectRow(item: RawResource) {
		if (pickingLogs) return toggleLogPod(item);
		if (pickingBulk) return toggleBulkTarget(item);
		if (!selectionEnabled) return;
		const view = captureView(rowKey(item));
		onViewSnapshot?.(view, instanceScope);
		onSelect(item, view);
	}

	function pinSelectRow(item: RawResource) {
		if (pickingLogs || pickingBulk) return;
		if (!selectionEnabled) return;
		const view = captureView(rowKey(item));
		onViewSnapshot?.(view, instanceScope);
		if (onPinSelect) {
			onPinSelect(item, view);
		} else {
			onSelect(item, view);
		}
	}

	function toggleColVisibility(colId: string) {
		hiddenCols = {
			...hiddenCols,
			[colId]: !hiddenCols[colId]
		};
	}

	function togglePinName() {
		pinName = !pinName;
		persistLayout();
	}

	function moveColumn(colId: string, direction: -1 | 1) {
		if (pinName && colId === 'name') return;
		const currentIds = columns.map((c) => c.id);
		const idx = currentIds.indexOf(colId);
		if (idx < 0) return;
		const nextIdx = idx + direction;
		if (nextIdx < 0 || nextIdx >= currentIds.length) return;
		if (pinName && currentIds[nextIdx] === 'name') return;
		const updated = [...currentIds];
		const [item] = updated.splice(idx, 1);
		updated.splice(nextIdx, 0, item);
		colOrder = updated;
		persistLayout();
	}

	function resetColumnLayout() {
		colOrder = [];
		colWidths = {};
		pinName = true;
		hiddenCols = Object.fromEntries(baseColumns.map((c) => [c.id, c.defaultVisible === false]));
		if (
			typeof window !== 'undefined' &&
			typeof localStorage !== 'undefined' &&
			typeof localStorage.removeItem === 'function'
		) {
			try {
				localStorage.removeItem(`nodus_table_layout_v1_${prefsKey}`);
			} catch {
				// ignore
			}
		}
	}

	function startResize(colId: string, event: PointerEvent) {
		event.preventDefault();
		event.stopPropagation();
		const handle = event.currentTarget as HTMLElement | null;
		const th = handle?.closest('th');
		if (!th) return;
		const startX = event.clientX;
		const startWidth = Math.max(64, Math.round(th.getBoundingClientRect().width) || 140);
		resizingColId = colId;

		function onMove(ev: PointerEvent) {
			const delta = ev.clientX - startX;
			const nextWidth = Math.max(64, Math.min(680, Math.round(startWidth + delta)));
			colWidths = { ...colWidths, [colId]: nextWidth };
		}

		function onUp() {
			resizingColId = null;
			window.removeEventListener('pointermove', onMove);
			window.removeEventListener('pointerup', onUp);
			persistLayout();
		}

		window.addEventListener('pointermove', onMove);
		window.addEventListener('pointerup', onUp);
	}

	function handleResizeKeydown(colId: string, event: KeyboardEvent) {
		if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
		event.preventDefault();
		event.stopPropagation();
		const th = (event.currentTarget as HTMLElement | null)?.closest('th');
		const current = colWidths[colId] ?? Math.round(th?.getBoundingClientRect().width || 140);
		const delta = event.key === 'ArrowRight' ? 16 : -16;
		const nextWidth = Math.max(64, Math.min(680, current + delta));
		colWidths = { ...colWidths, [colId]: nextWidth };
		persistLayout();
	}

	function handleHeaderDragStart(colId: string, event: DragEvent) {
		if (resizingColId || (pinName && colId === 'name')) {
			event.preventDefault();
			return;
		}
		draggedColId = colId;
		if (event.dataTransfer) {
			event.dataTransfer.effectAllowed = 'move';
			event.dataTransfer.setData('text/plain', colId);
		}
	}

	function handleHeaderDragOver(colId: string, event: DragEvent) {
		if (!draggedColId || draggedColId === colId || (pinName && colId === 'name')) return;
		event.preventDefault();
		dropTargetColId = colId;
	}

	function handleHeaderDrop(targetColId: string, event: DragEvent) {
		event.preventDefault();
		if (!draggedColId || draggedColId === targetColId || (pinName && targetColId === 'name')) {
			draggedColId = null;
			dropTargetColId = null;
			return;
		}
		const currentIds = columns.map((c) => c.id);
		const fromIdx = currentIds.indexOf(draggedColId);
		const toIdx = currentIds.indexOf(targetColId);
		if (fromIdx >= 0 && toIdx >= 0) {
			const updated = [...currentIds];
			const [moved] = updated.splice(fromIdx, 1);
			updated.splice(toIdx, 0, moved);
			colOrder = updated;
			persistLayout();
		}
		draggedColId = null;
		dropTargetColId = null;
	}

	function handleHeaderDragEnd() {
		draggedColId = null;
		dropTargetColId = null;
	}

	function handleSort(colId: string) {
		if (sortColId === colId) {
			sortDirection = sortDirection === 'asc' ? 'desc' : 'asc';
		} else {
			sortColId = colId;
			sortDirection = 'asc';
		}
	}

	function cellText(col: InternalColumn, item: RawResource, _loc: typeof loc): string | number {
		return col.accessor(item);
	}

	async function copyCellValue(cellKey: string, val: string | number, event: Event) {
		event.stopPropagation();
		const text = String(val);
		if (!text || isEmptyCell(val)) return;
		try {
			await navigator.clipboard.writeText(text);
			copiedCellKey = cellKey;
			copyAnnouncement = tr(loc, `Скопировано: ${text}`, `Copied: ${text}`);
			clearTimeout(copyResetTimer);
			copyResetTimer = setTimeout(() => {
				if (copiedCellKey === cellKey) copiedCellKey = null;
			}, 1500);
		} catch {
			// Clipboard API may be unavailable
		}
	}

	function handleRowKeydown(item: RawResource, index: number, e: KeyboardEvent) {
		if (e.key === 'Enter' || e.key === ' ') {
			if (selectionEnabled) {
				e.preventDefault();
				selectRow(item);
			}
			return;
		}
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Home' || e.key === 'End') {
			const rows = tableContainer
				? Array.from(tableContainer.querySelectorAll<HTMLTableRowElement>('tbody tr[data-resource-row]'))
				: [];
			if (!rows.length) return;
			e.preventDefault();
			let nextIdx = index;
			if (e.key === 'ArrowDown') nextIdx = Math.min(rows.length - 1, index + 1);
			else if (e.key === 'ArrowUp') nextIdx = Math.max(0, index - 1);
			else if (e.key === 'Home') nextIdx = 0;
			else if (e.key === 'End') nextIdx = rows.length - 1;
			rows[nextIdx]?.focus({ preventScroll: true });
			if (followSelectionOnArrow && selectionEnabled && !pickingLogs && !pickingBulk) {
				const nextItem = filteredItems[nextIdx];
				if (nextItem) selectRow(nextItem);
			}
			return;
		}
		if ((e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10')) && onContextMenuRequest) {
			e.preventDefault();
			const rowEl = e.currentTarget as HTMLElement;
			const rect = rowEl.getBoundingClientRect();
			onContextMenuRequest(item, {
				x: Math.round(rect.left + Math.min(180, rect.width / 2)),
				y: Math.round(rect.bottom),
				triggerEl: rowEl
			});
			return;
		}
		if (e.key === 'Escape') {
			if (pickingLogs) {
				e.preventDefault();
				cancelLogSelection();
				return;
			}
			if (pickingBulk) {
				e.preventDefault();
				clearBulkSelection();
				return;
			}
			onEscape?.();
		}
	}

	function handleRowContextMenu(item: RawResource, e: MouseEvent) {
		if (!onContextMenuRequest) return;
		e.preventDefault();
		onContextMenuRequest(item, {
			x: e.clientX,
			y: e.clientY,
			triggerEl: e.currentTarget as HTMLElement
		});
	}

	let summary = $derived.by<ResourceSummary>(() => {
		try {
			return !presentation && kind ? getSchemaSummary(kind, items, loc) : schema.getSummary(items);
		} catch {
			return { text: loc === 'en' ? `${items.length} items` : `${items.length} объектов` };
		}
	});

	let toolbarSummary = $derived.by<ResourceSummary>(() => {
		if (statusBuckets.length > 0 && !presentation) {
			if (kind === 'pods' && items.length > 0) {
				let totalRestarts = 0;
				for (const it of items) {
					totalRestarts += calculatePodRestarts(it);
				}
				return {
					text: `${totalRestarts} ${pluralizeLocale(loc, totalRestarts, ['рестарт', 'рестарта', 'рестартов'], ['restart', 'restarts'])}`
				};
			}
			return { text: '' };
		}
		return summary;
	});

	let hasSummaryInfo = $derived(
		Boolean(toolbarSummary.text || toolbarSummary.attention || schema.scope === 'Cluster')
	);

	let statusBuckets = $derived.by(() => {
		if (presentation || !kind) return [];
		return getStatusBuckets(kind, items, loc);
	});

	let displayStatusBuckets = $derived.by(() => {
		if (presentation || !kind) return [];
		const list = [...statusBuckets];
		if (statusFilter && !list.some((b) => b.id === statusFilter)) {
			const fallbackTone =
				statusFilter === 'error' || statusFilter === 'failed' || statusFilter === 'notready' || statusFilter === 'lost'
					? ('error' as const)
					: statusFilter === 'warn' || statusFilter === 'inactive' || statusFilter === 'warning' || statusFilter === 'active' || statusFilter === 'other'
						? ('warn' as const)
						: statusFilter === 'running' || statusFilter === 'ready' || statusFilter === 'complete' || statusFilter === 'bound'
							? ('running' as const)
							: ('muted' as const);
			const fallbackLabels: Record<string, { ru: string; en: string }> = {
				running: { ru: 'Работают', en: 'Running' },
				error: { ru: 'Ошибки', en: 'Errors' },
				warn: { ru: 'Не готовы', en: 'Not ready' },
				completed: { ru: 'Завершены', en: 'Completed' },
				unknown: { ru: 'Неизвестно', en: 'Unknown' },
				ready: { ru: 'Ready', en: 'Ready' },
				notready: { ru: 'Не готовы', en: 'Not ready' },
				active: { ru: 'Активны', en: 'Active' },
				inactive: { ru: 'Неактивны', en: 'Inactive' },
				warning: { ru: 'Warning', en: 'Warning' },
				normal: { ru: 'Normal', en: 'Normal' },
				complete: { ru: 'Завершены', en: 'Completed' },
				failed: { ru: 'Ошибки', en: 'Failed' },
				bound: { ru: 'Bound', en: 'Bound' },
				lost: { ru: 'Lost', en: 'Lost' },
				available: { ru: 'Available', en: 'Available' },
				other: { ru: 'Другие', en: 'Other' }
			};
			list.push({
				id: statusFilter,
				label: fallbackLabels[statusFilter]?.[loc] ?? statusFilter,
				tone: fallbackTone,
				count: 0
			});
		}
		return list;
	});

	let groupEvents = $state(false);
	let eventTable = $derived(kind === 'events' && !presentation);
	let trimmedSearch = $derived(searchQuery.trim());
	let hasActiveFilter = $derived(trimmedSearch.length > 0 || Boolean(statusFilter) || (eventTable && groupEvents));

	let filteredItems = $derived.by(() => {
		let list = items;
		if (statusFilter && kind && !presentation) {
			list = list.filter((item) => itemStatusBucket(kind, item)?.id === statusFilter);
		}
		if (trimmedSearch) {
			const q = trimmedSearch.toLowerCase();
			list = list.filter((item) => {
				const name = (item.metadata.name || '').toLowerCase();
				const ns = (item.metadata.namespace || '').toLowerCase();
				return name.includes(q) || ns.includes(q) || (eventTable && matchesEvent(item, q));
			});
		}

		if (eventTable && groupEvents) list = groupEventRows(list);
		const activeCol = baseColumns.find((c) => c.id === sortColId) || baseColumns[0];

		return [...list].sort((a, b) => {
			let valA = activeCol
				? activeCol.sortAccessor
					? activeCol.sortAccessor(a)
					: activeCol.accessor(a)
				: '';
			let valB = activeCol
				? activeCol.sortAccessor
					? activeCol.sortAccessor(b)
					: activeCol.accessor(b)
				: '';

			if (typeof valA === 'string') valA = valA.toLowerCase();
			if (typeof valB === 'string') valB = valB.toLowerCase();

			if (valA < valB) return sortDirection === 'asc' ? -1 : 1;
			if (valA > valB) return sortDirection === 'asc' ? 1 : -1;
			return 0;
		});
	});

	$effect(() => {
		if (trimmedSearch) {
			hadActiveSearch = true;
			searchAnnouncement =
				filteredItems.length === 0
					? tr(loc, `Нет совпадений по фильтру «${trimmedSearch}»`, `No matches for "${trimmedSearch}"`)
					: tr(loc, `Показано ${filteredItems.length} из ${items.length}`, `Showing ${filteredItems.length} of ${items.length}`);
		} else if (hadActiveSearch) {
			hadActiveSearch = false;
			searchAnnouncement = tr(loc, `Фильтр сброшен, показано ${items.length}`, `Filter cleared, showing ${items.length}`);
		} else {
			searchAnnouncement = '';
		}
	});

	$effect(() => {
		void searchQuery;
		void statusFilter;
		void sortColId;
		void sortDirection;
		void hiddenCols;
		untrack(() => emitSnapshot());
	});

	export function applyStatusFilter(bucketId: string) {
		statusFilter = statusFilter === bucketId ? '' : bucketId;
	}
</script>

<div class="res-view" bind:clientWidth={paneWidth} style="display:flex; flex-direction:column; flex:1; height:100%; min-height:0; overflow:hidden;">
	{#snippet summaryContent()}
		<div class="page-summary-line">
			{#if toolbarSummary.text}
				<span class:page-summary-alert={toolbarSummary.alert}>{toolbarSummary.text}</span>
			{/if}
			{#if toolbarSummary.attention}
				{#if toolbarSummary.text}<span class="page-summary-sep" aria-hidden="true">·</span>{/if}
				<span class="resource-summary-attention" class:status-warn={toolbarSummary.attentionTone === 'warn'}>
					{toolbarSummary.attention}
				</span>
			{/if}
			{#if schema.scope === 'Cluster'}
				{#if toolbarSummary.text || toolbarSummary.attention}<span class="page-summary-sep" aria-hidden="true">·</span>{/if}
				<span class="page-summary-scope">Cluster-scoped</span>
			{/if}
		</div>
	{/snippet}

	<div class="page-header">
		<div class="page-header-row resource-toolbar">
			<div class="toolbar-heading">
				<div class="page-title-wrap">
					<h1 class="page-title">{schema.displayName}</h1>
					<span
						class="page-count-badge tabular-num"
						aria-label={hasActiveFilter
							? tr(loc, `Показано ${filteredItems.length} из ${items.length}`, `Showing ${filteredItems.length} of ${items.length}`)
							: tr(loc, `Всего объектов: ${items.length}`, `Total items: ${items.length}`)}
						title={hasActiveFilter
							? tr(loc, `Показано ${filteredItems.length} из ${items.length}`, `Showing ${filteredItems.length} of ${items.length}`)
							: tr(loc, `Всего объектов: ${items.length}`, `Total items: ${items.length}`)}
					>
						{hasActiveFilter ? `${filteredItems.length}/${items.length}` : items.length}
					</span>
				</div>

				{#if hasSummaryInfo}
					{@render summaryContent()}
				{/if}
			</div>

			<div class="page-actions-bar">
				{#if onCreate}
					<button class="hdr-btn" type="button" onclick={onCreate}>{t(loc, 'createFromYaml')}</button>
				{/if}
				<div class="search-filter-box">
					<Search size={14} style="color:var(--text-muted); margin-right:6px; flex-shrink:0;" aria-hidden="true" />
					<input
						type="search"
						id="res-search-input"
						placeholder={eventTable ? tr(loc, 'Объект, причина, текст…', 'Object, reason, text…') : schema.scope === 'Namespaced' ? t(loc, 'filterNameOrNsPlaceholder') : t(loc, 'filterByNamePlaceholder')}
						aria-label={t(loc, 'filterTableAria')}
						bind:this={searchInput}
						bind:value={searchQuery}
						onkeydown={handleSearchKeydown}
					/>
					{#if searchQuery}
						<button
							class="btn-ghost"
							type="button"
							aria-label={t(loc, 'clearFilter')}
							title={t(loc, 'clearFilter')}
							style="padding:0 2px; cursor:pointer;"
							onclick={clearSearch}
						>
							<X size={12} />
						</button>
					{/if}
				</div>

				<div style="position:relative;" bind:this={colSettingsWrap}>
					<button
						class="hdr-btn hdr-btn-quiet"
						type="button"
						id="btn-col-settings"
						bind:this={colSettingsBtn}
						aria-label={t(loc, 'colSettings')}
						title={t(loc, 'colSettings')}
						aria-haspopup="true"
						aria-expanded={colSettingsOpen}
						onclick={() => (colSettingsOpen = !colSettingsOpen)}
					>
						<SlidersHorizontal size={14} />
						<span>{loc === 'en' ? 'Columns' : 'Колонки'}</span>
					</button>

					{#if colSettingsOpen}
						<div class="popover-menu popover-menu-wide open">
							<div class="popover-header">{loc === 'en' ? 'Columns & order' : 'Колонки и порядок'}</div>
							<label class="pop-col-item pop-col-pin">
								<input type="checkbox" checked={pinName} onchange={togglePinName} />
								<Pin size={12} aria-hidden="true" />
								<span>{t(loc, 'pinNameCol')}</span>
							</label>
							<div class="pop-divider"></div>
							<div class="pop-col-list">
								{#each columns as col, idx (col.id)}
									{@const locked = pinName && col.id === 'name'}
									{@const colTitle = translateColumnHeader(col.id, col.header, loc)}
									<div class="pop-col-row">
										<label class="pop-col-item">
											<input
												type="checkbox"
												checked={!hiddenCols[col.id]}
												onchange={() => toggleColVisibility(col.id)}
											/>
											<span>{colTitle}</span>
										</label>
										<div class="pop-col-order">
											<button
												type="button"
												class="pop-order-btn"
												aria-label={colTitle}
												title={t(loc, 'moveColLeft')}
												disabled={locked || idx === 0 || (pinName && columns[idx - 1]?.id === 'name')}
												onclick={() => moveColumn(col.id, -1)}
											>
												<ArrowUp size={11} aria-hidden="true" />
											</button>
											<button
												type="button"
												class="pop-order-btn"
												aria-label={colTitle}
												title={t(loc, 'moveColRight')}
												disabled={locked || idx === columns.length - 1}
												onclick={() => moveColumn(col.id, 1)}
											>
												<ArrowDown size={11} aria-hidden="true" />
											</button>
										</div>
									</div>
								{/each}
							</div>
							<div class="pop-divider"></div>
							<button type="button" class="pop-reset-btn" onclick={resetColumnLayout}>
								<RotateCcw size={12} aria-hidden="true" />
								<span>{t(loc, 'resetColLayout')}</span>
							</button>
						</div>
					{/if}
				</div>

				{#if onRefresh}
					<button
						class="hdr-btn hdr-btn-quiet"
						type="button"
						onclick={onRefresh}
						disabled={loading}
						title={t(loc, 'refreshList')}
						aria-label={t(loc, 'refreshList')}
					>
						<RefreshCw size={14} class={loading ? 'spinning' : ''} />
						<span>{t(loc, 'refresh')}</span>
					</button>
				{/if}
			</div>
		</div>

		{#if displayStatusBuckets.length > 0 || pickingLogs || bulkAvailable}
			<div class="status-row">
				<div class="status-filter-bar" role="group" aria-label={t(loc, 'statusFilterAria')}>
					<button
						type="button"
						class="status-filter-btn"
						aria-pressed={statusFilter === ''}
						onclick={() => (statusFilter = '')}
					>
						<span>{t(loc, 'allStatuses')}</span>
						<span class="status-filter-count tabular-num">{items.length}</span>
					</button>
					{#each displayStatusBuckets as bucket (bucket.id)}
						<button
							type="button"
							class="status-filter-btn"
							aria-pressed={statusFilter === bucket.id}
							onclick={() => applyStatusFilter(bucket.id)}
						>
							<span class="status-dot-sm status-dot-{bucket.tone}" aria-hidden="true"></span>
							<span>{bucket.label}</span>
							<span class="status-filter-count tabular-num">{bucket.count}</span>
						</button>
					{/each}
				</div>
				{#if eventTable}
					<button class="hdr-btn hdr-btn-quiet" type="button" aria-pressed={groupEvents}
						title={tr(loc, 'Открывается последнее событие в группе', 'Opens the latest event in each group')}
						onclick={() => groupEvents = !groupEvents}>
						{tr(loc, 'Группировать повторы', 'Group repeats')}
					</button>
				{/if}
				{#if podsTable && podLogClusterId}
					<div class="log-selection">
						{#if pickingLogs}
							<span class="tabular-num" aria-live="polite">
								{tr(loc, 'Выбрано', 'Selected')} {selectedPods.length}/{MAX_DEPLOYMENT_LOG_SOURCES}
							</span>
							<button type="button" class="hdr-btn" disabled={!selectedPods.length}
								onclick={() => (logsOpen = true)}>
								{tr(loc, 'Смотреть логи', 'View logs')}
							</button>
							<button type="button" class="hdr-btn hdr-btn-quiet" onclick={cancelLogSelection}>
								{tr(loc, 'Отмена', 'Cancel')}
							</button>
						{:else}
							<button type="button" class="hdr-btn hdr-btn-quiet" onclick={() => (pickingLogs = true)}>
								<Logs size={14} aria-hidden="true" />
								{tr(loc, 'Логи нескольких Pods', 'Multi-Pod logs')}
							</button>
						{/if}
					</div>
				{/if}
				{#if bulkAvailable}
					<div class="log-selection bulk-selection">
						{#if pickingBulk}
							<span class="tabular-num" aria-live="polite">
								{tr(loc, 'Выбрано', 'Selected')} {selectedBulkItems.length}/{MAX_BULK_WORKLOAD_TARGETS}
							</span>
							<button
								type="button"
								class="hdr-btn"
								disabled={!selectedBulkItems.length}
								onclick={() => launchBulkAction('scale')}
							>
								{tr(loc, 'Масштабировать', 'Scale')}
							</button>
							<button
								type="button"
								class="hdr-btn"
								disabled={!selectedBulkItems.length}
								onclick={() => launchBulkAction('restart')}
							>
								{tr(loc, 'Перезапустить', 'Restart')}
							</button>
							<button type="button" class="hdr-btn hdr-btn-quiet" onclick={clearBulkSelection}>
								{tr(loc, 'Отмена', 'Cancel')}
							</button>
						{:else}
							<button type="button" class="hdr-btn hdr-btn-quiet" onclick={() => (pickingBulk = true)}>
								<ListChecks size={14} aria-hidden="true" />
								{tr(loc, 'Массовые действия', 'Bulk actions')}
							</button>
						{/if}
					</div>
				{/if}
			</div>
		{/if}
	</div>

	<div class="sr-only" role="status" aria-live="polite">{searchAnnouncement || copyAnnouncement}</div>

	<div class="table-container" bind:this={tableContainer} onscroll={handleTableScroll}>
		{#if loading && items.length === 0}
			<div class="res-table-state res-table-loading" role="status" aria-live="polite">
				<RefreshCw size={13} class="spinning res-state-icon" aria-hidden="true" />
				<span>{loc === 'en' ? `Loading ${schema.displayName}...` : `Загрузка ${schema.displayName}...`}</span>
			</div>
		{:else if items.length === 0}
			{#if hasActiveFilter}
				<div class="res-table-state res-table-no-match">
					<div class="res-state-desc">
						{#if trimmedSearch}
							{loc === 'en' ? 'No matches for' : 'Нет совпадений по фильтру'} «<span class="res-state-query">{trimmedSearch}</span>».
						{:else}
							{loc === 'en' ? 'No items match the selected status filter.' : 'Нет объектов с выбранным статусом.'}
						{/if}
					</div>
					<div class="res-state-actions">
						<button type="button" class="hdr-btn res-state-reset" onclick={resetAllFilters}>
							{t(loc, 'clearFilter')}
						</button>
					</div>
				</div>
			{:else}
				<div class="res-table-state res-table-empty">
					<div class="res-state-title">{loc === 'en' ? `No ${schema.displayName} found` : `Нет объектов ${schema.displayName}`}</div>
					<div class="res-state-desc">
						{schema.scope === 'Cluster'
							? (loc === 'en' ? 'No resources of this kind in cluster.' : 'В кластере нет ресурсов этого типа.')
							: (loc === 'en' ? 'No resources in the selected scope.' : 'В выбранной области видимости нет ресурсов.')}
					</div>
				</div>
			{/if}
		{:else if filteredItems.length === 0}
			<div class="res-table-state res-table-no-match">
				<div class="res-state-desc">
					{#if trimmedSearch}
						{loc === 'en' ? 'No matches for' : 'Нет совпадений по фильтру'} «<span class="res-state-query">{trimmedSearch}</span>».
					{:else}
						{loc === 'en' ? 'No items match the selected status filter.' : 'Нет объектов с выбранным статусом.'}
					{/if}
				</div>
				<div class="res-state-actions">
					<button
						type="button"
						class="hdr-btn res-state-reset"
						onclick={resetAllFilters}
					>
						{t(loc, 'clearFilter')}
					</button>
				</div>
			</div>
		{:else}
			<table
				class="res-table"
				class:res-table-sized={hasCustomWidths}
				aria-label={tr(loc, `Таблица ${schema.displayName}`, `${schema.displayName} table`)}
			>
				{#if hasCustomWidths}
					<colgroup>
						{#if pickingLogs || pickingBulk}<col class="log-checkbox" />{/if}
						{#each columns as col (col.id)}
							{#if !hiddenCols[col.id]}
								<col style={colWidths[col.id] ? `width:${colWidths[col.id]}px` : undefined} />
							{/if}
						{/each}
					</colgroup>
				{/if}
				<thead>
					<tr>
						{#if pickingLogs}<th scope="col" class="log-checkbox"><Logs size={14} aria-label={tr(loc, 'Логи', 'Logs')} /></th>{/if}
						{#if pickingBulk}
							<th scope="col" class="log-checkbox">
								<input
									type="checkbox"
									checked={allVisibleBulkSelected}
									indeterminate={someVisibleBulkSelected}
									disabled={maxSelectableVisible === 0}
									aria-label={tr(
										loc,
										`Выбрать видимые объекты (до ${MAX_BULK_WORKLOAD_TARGETS})`,
										`Select visible resources (up to ${MAX_BULK_WORKLOAD_TARGETS})`
									)}
									onchange={toggleAllVisibleBulk}
								/>
							</th>
						{/if}
						{#each columns as col (col.id)}
							{#if !hiddenCols[col.id]}
								{@const isPinned = pinName && col.id === 'name'}
								{@const colW = colWidths[col.id]}
								{@const colTitle = translateColumnHeader(col.id, col.header, loc)}
								<th
									class:sorted-asc={sortColId === col.id && sortDirection === 'asc'}
									class:sorted-desc={sortColId === col.id && sortDirection === 'desc'}
									class:col-pinned={isPinned}
									class:col-dragging={draggedColId === col.id}
									class:col-drop-target={dropTargetColId === col.id}
									aria-sort={sortColId === col.id ? (sortDirection === 'asc' ? 'ascending' : 'descending') : undefined}
									scope="col"
									data-col={col.id}
									draggable={!isPinned}
									style={`${col.align === 'right' ? 'text-align: right;' : ''}${colW ? `width:${colW}px; min-width:${colW}px; max-width:${colW}px;` : ''}`}
									ondragstart={(e) => handleHeaderDragStart(col.id, e)}
									ondragover={(e) => handleHeaderDragOver(col.id, e)}
									ondrop={(e) => handleHeaderDrop(col.id, e)}
									ondragend={handleHeaderDragEnd}
								>
									<button class="column-sort" type="button" onclick={() => handleSort(col.id)}>
										{colTitle}
									</button>
									<button
										type="button"
										class="col-resize-handle"
										aria-label={colTitle}
										title={loc === 'en' ? 'Drag or use ←/→ to resize' : 'Потяните или нажмите ←/→ для ширины'}
										onpointerdown={(e) => startResize(col.id, e)}
										onkeydown={(e) => handleResizeKeydown(col.id, e)}
										ondblclick={(e) => {
											e.stopPropagation();
											const next = { ...colWidths };
											delete next[col.id];
											colWidths = next;
											persistLayout();
										}}
									></button>
								</th>
							{/if}
						{/each}
					</tr>
				</thead>
				<tbody>
					{#each filteredItems as item, rowIdx (rowKey(item))}
						{@const rKey = rowKey(item)}
						{@const isSelected = pickingLogs
							? selectedUids.includes(item.metadata.uid ?? '')
							: pickingBulk
								? isBulkRowSelected(item)
								: selectedRowKey === rKey}
						{@const bulkRowEligible = pickingBulk && isBulkEligible(item)}
						<tr
							class="res-row"
							class:selected={isSelected}
							class:bulk-row-disabled={pickingBulk && !bulkRowEligible}
							data-resource-row={rKey}
							aria-selected={selectionEnabled || pickingBulk ? isSelected : undefined}
							style={selectionEnabled || (pickingBulk && bulkRowEligible) ? '' : 'cursor:default;'}
							tabindex={selectionEnabled ? 0 : -1}
							onclick={() => selectRow(item)}
							ondblclick={() => pinSelectRow(item)}
							oncontextmenu={(e) => handleRowContextMenu(item, e)}
							onkeydown={(e) => handleRowKeydown(item, rowIdx, e)}
						>
							{#if pickingLogs}
								<td class="log-checkbox">
									<input type="checkbox" checked={isSelected}
										aria-label={tr(loc, 'Логи', 'Logs') + ' ' + item.metadata.namespace + '/' + item.metadata.name}
										disabled={!item.metadata.uid || !item.metadata.namespace || (!isSelected && atLimit)}
										onclick={e => e.stopPropagation()}
										onkeydown={e => { if (e.key === ' ') e.stopPropagation(); }}
										onchange={() => toggleLogPod(item)} />
								</td>
							{/if}
							{#if pickingBulk}
								<td class="log-checkbox">
									<input
										type="checkbox"
										checked={isSelected}
										aria-label={tr(loc, 'Выбрать', 'Select') + ' ' + (item.metadata.namespace || '—') + '/' + (item.metadata.name || '—')}
										disabled={!bulkRowEligible || (!isSelected && bulkAtLimit)}
										onclick={(e) => e.stopPropagation()}
										onkeydown={(e) => {
											if (e.key === ' ') e.stopPropagation();
										}}
										onchange={() => toggleBulkTarget(item)}
									/>
								</td>
							{/if}
							{#each columns as col (col.id)}
								{#if !hiddenCols[col.id]}
									{@const val = cellText(col, item, loc)}
									{@const colHeader = translateColumnHeader(col.id, col.header, loc)}
									{@const isPinned = pinName && col.id === 'name'}
									{@const cellKey = `${rKey}:${col.id}`}
									{@const canCopy = !isEmptyCell(val) && String(val).trim() !== ''}
									{@const cellClass = [
										col.renderClass ? col.renderClass(item) : '',
										resourceCellClass(col.id, val),
										isPinned ? 'col-pinned' : ''
									]
										.filter(Boolean)
										.join(' ')}
									<td
										class={cellClass}
										data-col={col.id}
										style={col.align === 'right' ? 'text-align: right;' : ''}
									>
										<div class="cell-wrap" class:cell-wrap-right={col.align === 'right'}>
											<div class="cell-main" title={String(val)}>
												{#if col.id === 'name'}
													<span class="resource-name" class:res-link={selectionEnabled}>{val}</span>
												{:else if podsTable && col.id === 'status'}
													{@const reason = hiddenCols.reason ? calculatePodReason(item) : '—'}
													<span class="resource-status-value">{val}</span>
													{#if reason !== '—' && reason !== val && reason !== 'Completed' && reason !== 'Error'}
														<span class="resource-status-reason" title={reason}>{reason}</span>
													{/if}
												{:else}
													<span class:tabular-num={typeof val === 'number' || TABULAR_COLS.has(col.id)}>
														{val}
													</span>
												{/if}
											</div>
											{#if canCopy}
												<button
													type="button"
													class="cell-copy-btn"
													aria-label={tr(loc, `Копировать ${colHeader}: ${val}`, `Copy ${colHeader}: ${val}`)}
													title={tr(loc, 'Копировать значение', 'Copy value')}
													onclick={(e) => copyCellValue(cellKey, val, e)}
													onkeydown={(e) => e.stopPropagation()}
												>
													{#if copiedCellKey === cellKey}
														<Check size={11} style="color: var(--status-running);" aria-hidden="true" />
													{:else}
														<Copy size={11} aria-hidden="true" />
													{/if}
												</button>
											{/if}
											{#if col.id === 'name' && onContextMenuRequest}
												<button
													type="button"
													class="row-menu-btn"
													aria-label={tr(loc, `Действия для ${item.metadata.name}`, `Actions for ${item.metadata.name}`)}
													title={tr(loc, 'Действия', 'Actions')}
													aria-haspopup="menu"
													onclick={(e) => {
														e.stopPropagation();
														const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
														onContextMenuRequest(item, {
															x: Math.round(rect.right),
															y: Math.round(rect.bottom),
															triggerEl: e.currentTarget as HTMLElement
														});
													}}
													onkeydown={(e) => e.stopPropagation()}
												>
													<MoreHorizontal size={13} aria-hidden="true" />
												</button>
											{/if}
										</div>
									</td>
								{/if}
							{/each}
						</tr>
					{/each}
				</tbody>
			</table>
		{/if}
	</div>
</div>

{#if logsOpen && podLogClusterId && podsTable}
	<PodLogsDialog clusterId={podLogClusterId} pods={selectedPods} onClose={() => (logsOpen = false)} />
{/if}

<style>
	.log-selection {
		display: flex;
		align-items: center;
		gap: 6px;
		min-height: 34px;
		font-size: 12px;
		color: var(--text-muted);
	}
	.res-table .log-checkbox { width: 36px; text-align: center; padding-inline: 8px; }
	.log-checkbox input { accent-color: var(--accent); cursor: pointer; }
	.log-checkbox input:disabled { cursor: default; }
	.bulk-selection { flex-wrap: wrap; }
	.res-row.bulk-row-disabled td:not(.log-checkbox) { opacity: 0.6; }

	.res-view {
		container-type: inline-size;
		container-name: resview;
	}

	.page-header {
		padding: 0;
		gap: 0;
		border-bottom: 1px solid var(--border);
		background: var(--bg-main);
	}

	.resource-toolbar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 8px 12px;
		min-height: 44px;
		padding: 8px 16px;
	}

	.toolbar-heading {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 2px 10px;
		min-width: 0;
		flex: 1 1 auto;
	}

	.page-title-wrap {
		display: flex;
		align-items: baseline;
		gap: 6px;
		min-width: 0;
	}

	.page-title {
		font-size: 15px;
		font-weight: 600;
		line-height: 1.25;
		letter-spacing: -0.015em;
		color: var(--text-bright);
		white-space: nowrap;
	}

	.page-count-badge {
		font-size: 12px;
		font-weight: 400;
		line-height: 1;
		color: var(--text-muted);
		flex-shrink: 0;
	}

	.page-summary-line {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 2px 6px;
		min-width: 0;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.page-actions-bar {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		flex-wrap: nowrap;
		gap: 6px;
		flex: 0 1 auto;
		min-width: 0;
		margin-left: auto;
	}

	.page-actions-bar .hdr-btn {
		height: 28px;
		flex-shrink: 0;
	}

	.page-actions-bar .hdr-btn:not(.hdr-btn-quiet) {
		padding: 0 9px;
	}

	.page-actions-bar .hdr-btn-quiet {
		padding: 0 7px;
		gap: 5px;
	}

	.search-filter-box {
		flex: 0 1 200px;
		width: 200px;
		min-width: 120px;
		height: 28px;
		padding: 0 7px;
	}

	.status-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 0 16px;
		padding: 0 16px;
		min-height: 32px;
		border-top: 1px solid var(--border-subtle);
		background: var(--bg-main);
	}

	.status-row .status-filter-bar {
		display: flex;
		align-items: stretch;
		flex-wrap: wrap;
		gap: 0 4px;
		min-width: 0;
		margin-left: -5px;
	}

	.status-row .status-filter-btn {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		height: 32px;
		padding: 2px 5px 0;
		border: 0;
		border-bottom: 2px solid transparent;
		border-radius: 0;
		background: transparent;
		font-size: 12px;
		font-weight: 400;
		line-height: 1;
		color: var(--text-muted);
		white-space: nowrap;
		cursor: pointer;
		flex-shrink: 0;
		transition: color 0.12s ease, border-color 0.12s ease;
	}

	.status-row .status-filter-btn:hover {
		background: transparent;
		color: var(--text-bright);
	}

	.status-row .status-filter-btn:hover:not([aria-pressed='true']) {
		border-bottom-color: var(--border-hover);
	}

	.status-row .status-filter-btn[aria-pressed='true'] {
		background: transparent;
		border-color: transparent;
		border-bottom-color: var(--accent);
		color: var(--text-bright);
		font-weight: 500;
	}

	.status-row .status-filter-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
		border-radius: var(--radius-xs);
	}

	.status-row .status-dot-sm {
		width: 5px;
		height: 5px;
		border-radius: 50%;
		flex-shrink: 0;
	}

	.status-row .status-filter-count {
		font-size: 11px;
		font-weight: 400;
		line-height: 1;
		color: var(--text-dim);
	}

	.status-row .status-filter-btn[aria-pressed='true'] .status-filter-count {
		color: var(--text-muted);
	}

	.popover-menu-wide {
		width: 248px;
	}

	.pop-col-list {
		max-height: 280px;
		overflow-y: auto;
	}

	.pop-col-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding-right: 8px;
	}

	.pop-col-row:hover {
		background: var(--bg-hover);
	}

	.pop-col-row .pop-col-item {
		flex: 1;
		min-width: 0;
	}

	.pop-col-row .pop-col-item:hover {
		background: transparent;
	}

	.pop-col-order {
		display: inline-flex;
		gap: 2px;
		flex-shrink: 0;
	}

	.pop-order-btn {
		width: 20px;
		height: 20px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius-xs);
		color: var(--text-muted);
		cursor: pointer;
	}

	.pop-order-btn:hover:not(:disabled) {
		background: var(--bg-selected);
		color: var(--text-bright);
	}

	.pop-order-btn:disabled {
		opacity: 0.3;
		cursor: not-allowed;
	}

	.pop-reset-btn {
		display: flex;
		align-items: center;
		gap: 6px;
		width: 100%;
		padding: 6px 12px;
		font-size: 12px;
		color: var(--text-muted);
		cursor: pointer;
		text-align: left;
	}

	.pop-reset-btn:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.res-table-sized {
		table-layout: fixed;
		width: max-content;
		min-width: 100%;
	}

	.res-table th {
		position: sticky;
		top: 0;
	}

	.res-table th.col-pinned {
		position: sticky;
		left: 0;
		z-index: 8;
		box-shadow: inset -1px 0 0 var(--border);
	}

	.res-table td.col-pinned {
		position: sticky;
		left: 0;
		z-index: 3;
		background: var(--bg-main);
		box-shadow: inset -1px 0 0 var(--border-subtle);
	}

	.res-row:hover td.col-pinned,
	.res-row:focus-visible td.col-pinned {
		background: var(--bg-hover);
	}

	.res-row.selected td {
		background: var(--bg-selected);
	}

	.res-row.selected td.status-running {
		color: var(--status-running);
	}

	.res-row.selected td.status-error {
		color: var(--status-error);
	}

	.res-row.selected td.status-warn {
		color: var(--status-warn);
	}

	.res-row.selected td.status-muted {
		color: var(--status-muted);
	}

	.res-row.selected td.col-pinned {
		background: var(--bg-selected);
	}

	.col-resize-handle {
		position: absolute;
		top: 0;
		right: 0;
		bottom: 0;
		width: 6px;
		cursor: col-resize;
		user-select: none;
		touch-action: none;
	}

	.col-resize-handle:hover,
	.col-resize-handle:focus-visible {
		background: var(--accent);
		opacity: 0.55;
		outline: none;
	}

	th.col-dragging {
		opacity: 0.55;
	}

	th.col-drop-target {
		box-shadow: inset 2px 0 0 var(--accent);
	}

	.cell-wrap {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 6px;
		min-width: 0;
		position: relative;
	}

	.cell-wrap-right {
		justify-content: flex-end;
	}

	.cell-main {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.cell-copy-btn,
	.row-menu-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		border-radius: var(--radius-xs);
		color: var(--text-muted);
		cursor: pointer;
		flex-shrink: 0;
		opacity: 0;
		transition: opacity 0.1s ease, background-color 0.1s ease;
	}

	.res-table td:hover .cell-copy-btn,
	.res-table td:focus-within .cell-copy-btn,
	.res-row:hover .row-menu-btn,
	.res-row:focus-within .row-menu-btn {
		opacity: 1;
	}

	.cell-copy-btn:hover,
	.row-menu-btn:hover {
		background: var(--bg-selected);
		color: var(--text-bright);
	}

	@container resview (min-width: 681px) {
		.page-summary-line {
			border-left: 1px solid var(--border);
			padding-left: 10px;
		}

		.status-row .status-filter-bar {
			margin-bottom: -1px;
		}
	}

	@container resview (max-width: 760px) {
		.page-actions-bar .hdr-btn-quiet {
			width: 28px;
			padding: 0;
			gap: 0;
		}

		.page-actions-bar .hdr-btn-quiet span {
			display: none;
		}
	}

	@container resview (max-width: 680px) {
		.status-row .status-filter-btn {
			height: 30px;
		}

		.res-table:not(.res-table-sized) td[data-col='name'] .cell-wrap {
			width: clamp(122px, 50cqi - 16px, 250px);
			gap: 2px;
		}
	}

	@container resview (max-width: 440px) {
		.page-actions-bar {
			width: 100%;
			margin-left: 0;
			justify-content: flex-start;
			flex-wrap: wrap;
		}

		.search-filter-box {
			flex: 1 1 140px;
			width: auto;
			min-width: 0;
		}
	}

	@container resview (max-width: 360px) {
		.resource-toolbar {
			padding: 8px 12px;
		}

		.status-row {
			padding: 0 12px;
		}

		.page-title {
			white-space: normal;
			overflow-wrap: anywhere;
		}

		.popover-menu-wide {
			max-width: calc(100cqi - 64px);
		}
	}

	@media (max-width: 768px) {
		.page-title {
			white-space: normal;
			overflow-wrap: anywhere;
		}

		.page-actions-bar {
			width: 100%;
			margin-left: 0;
			justify-content: flex-start;
			flex-wrap: wrap;
			gap: 4px;
		}

		.search-filter-box {
			flex: 1 1 144px;
			width: auto;
			min-width: 0;
			height: 40px;
		}

		.page-actions-bar .hdr-btn {
			height: 40px;
			min-height: 40px;
		}

		.page-actions-bar .hdr-btn-quiet {
			width: 40px;
			padding: 0;
			gap: 0;
		}

		.page-actions-bar .hdr-btn-quiet span {
			display: none;
		}

		.status-row .status-filter-btn {
			height: auto;
			min-height: 40px;
			padding: 6px 5px 4px;
		}

		.cell-copy-btn,
		.row-menu-btn {
			min-height: 24px;
			opacity: 0.75;
		}
	}

	@container resview (max-width: 560px) {
		.res-table td, .res-table th {
			padding-inline: 8px;
		}

		.res-table td[data-col='name'] .cell-main {
			flex: 1;
			white-space: normal;
			overflow-wrap: anywhere;
			padding-block: 4px;
		}

		.status-row .status-filter-bar {
			margin-left: 0;
			column-gap: 10px;
		}

		.status-row .status-filter-btn {
			padding-inline: 0;
			gap: 4px;
		}
	}

	.column-sort {
		background: none;
		border: 0;
		padding: 0;
		color: inherit;
		font: inherit;
		cursor: pointer;
	}
</style>
