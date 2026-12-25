<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { localeStore, pluralizeLocale, tr, type AppLocale } from '../../i18n';
	import { getSharedWebSocket, type WSConnectionStatus } from '../../api/websocket';
	import {
		BoundedLogBuffer,
		getUtf8Bytes,
		matchesLogFilter,
		type LogEntry,
		type LogEntrySource
	} from '../../api/logBuffer';
	import {
		acquirePodLogStream,
		getPersistedDeploymentSession,
		savePersistedDeploymentSession,
		type PodLogStreamHandle
	} from '../../stores/logStreams';
	import {
		MAX_DEPLOYMENT_LOG_SOURCES,
		SERVER_MAX_WS_SUBSCRIPTIONS,
		buildPodLogCandidates,
		formatLogStreamError,
		loadDeploymentLogSources,
		makeLogSourceKey,
		type ActiveLogSourceState,
		type DeploymentLogCandidate,
		type DeploymentLogSourcesResult
	} from '../../resources/deploymentLogs';
	import {
		AlertTriangle,
		ChevronDown,
		ChevronUp,
		Pause,
		Play,
		RefreshCw,
		Search,
		Settings as SettingsIcon,
		X
	} from '@lucide/svelte';

	type Props = { clusterId: string } & (
		| { deployment: RawResource; persistKey?: string; pods?: never; onNavigate?: never }
		| { pods: RawResource[]; onNavigate?: () => void; deployment?: never; persistKey?: never }
	);

	let { clusterId, deployment, pods, onNavigate, persistKey }: Props = $props();
	let loc = $derived($localeStore);
	let podCandidates = $derived(pods?.flatMap(pod => buildPodLogCandidates(clusterId, pod, loc)));

	function podLabel(source: { namespace: string; podName: string }) {
		return pods ? `${source.namespace}/${source.podName}` : source.podName;
	}

	let buffer = new BoundedLogBuffer();
	let visibleLines = $state<LogEntry[]>([]);
	let viewportElem: HTMLDivElement | null = $state(null);
	let follow = $state(true);
	let isPaused = $state(false);
	let pausedSnapshot: LogEntry[] | null = null;
	let showTimestamps = $state(true);
	let isWrap = $state(true);
	let filterQuery = $state('');
	let lineCount = $state(0);
	let totalBytes = $state(0);
	let evictedCount = $state(0);

	// Bounded expanded row IDs set
	let expandedIDs = $state<Set<number>>(new Set());
	const MAX_EXPANDED_IDS = 100;

	// Settings popover
	let settingsOpen = $state(false);
	let settingsControlElem: HTMLDivElement | null = $state(null);
	let settingsBtnElem: HTMLButtonElement | null = $state(null);

	// Source candidates & active subscriptions
	let loadingSources = $state(true);
	let sourcesResult = $state<DeploymentLogSourcesResult | null>(null);
	let unexpectedSourceError = $state(false);
	let sourcePickerOpen = $state(true);
	let activeSources = $state<ActiveLogSourceState[]>([]);
	let wsReconnecting = $state(false);
	let reconcileNotice = $state(false);
	let nextColorCursor = 0;

	let lastIdentity = '';
	let sourceRequestGen = 0;
	let sourceAbortController: AbortController | null = null;
	let sourceHandles = new Map<string, PodLogStreamHandle>();
	let removeWsListener: (() => void) | null = null;

	$effect(() => {
		if (!settingsOpen || typeof window === 'undefined') return;
		function onKeydown(e: KeyboardEvent) {
			if (e.key === 'Escape') {
				settingsOpen = false;
				settingsBtnElem?.focus();
			}
		}
		function onPointerDown(e: PointerEvent) {
			const target = e.target as Node | null;
			if (target && settingsControlElem && !settingsControlElem.contains(target)) {
				settingsOpen = false;
			}
		}
		window.addEventListener('keydown', onKeydown);
		window.addEventListener('pointerdown', onPointerDown);
		return () => {
			window.removeEventListener('keydown', onKeydown);
			window.removeEventListener('pointerdown', onPointerDown);
		};
	});

	function refreshVisibleLines() {
		buffer.filterQuery = filterQuery;
		buffer.showTimestamps = showTimestamps;

		if (isPaused && pausedSnapshot !== null) {
			visibleLines = filterQuery.trim()
				? pausedSnapshot.filter((e) => matchesLogFilter(e, filterQuery))
				: pausedSnapshot;
		} else {
			visibleLines = buffer.getVisibleEntries();
		}

		lineCount = isPaused && pausedSnapshot !== null ? pausedSnapshot.length : buffer.totalCount;
		totalBytes =
			isPaused && pausedSnapshot !== null
				? pausedSnapshot.reduce((acc, e) => acc + getUtf8Bytes(e.raw), 0)
				: buffer.totalBytes;
		evictedCount = buffer.totalEvictedCount;

		if (expandedIDs.size > 0) {
			const allBufferEntries =
				isPaused && pausedSnapshot !== null ? pausedSnapshot : buffer.snapshot();
			const bufferIds = new Set(allBufferEntries.map((e) => e.id));
			const nextExpanded = new Set<number>();
			for (const id of expandedIDs) {
				if (bufferIds.has(id)) nextExpanded.add(id);
			}
			expandedIDs = nextExpanded;
		}

		if (follow && !isPaused && expandedIDs.size === 0) {
			void scrollToBottom();
		}
	}

	async function scrollToBottom() {
		await tick();
		if (viewportElem) {
			viewportElem.scrollTop = viewportElem.scrollHeight;
		}
	}

	function handleScroll() {
		if (!viewportElem) return;
		follow = viewportElem.scrollHeight - viewportElem.scrollTop - viewportElem.clientHeight < 30;
	}

	function unsubscribeOne(key: string) {
		const handle = sourceHandles.get(key);
		if (handle) {
			sourceHandles.delete(key);
			handle.release({ skipCache: true });
		}
	}

	function unsubscribeAllOwned() {
		for (const handle of sourceHandles.values()) {
			handle.release({ skipCache: true });
		}
		sourceHandles.clear();
		activeSources = [];
		wsReconnecting = false;
		reconcileNotice = false;
	}

	function updateSource(key: string, updater: (prev: ActiveLogSourceState) => ActiveLogSourceState) {
		activeSources = activeSources.map((src) => (src.key === key ? updater(src) : src));
	}

	function ensureWsListener() {
		if (removeWsListener) return;
		const ws = getSharedWebSocket();
		if (typeof ws.addStatusListener === 'function') {
			removeWsListener = ws.addStatusListener((status: WSConnectionStatus) => {
				const hasStreamingSources = activeSources.some(
					(s) => s.subId !== null && (s.status === 'active' || s.status === 'connecting' || s.status === 'reconnecting')
				);
				if (!hasStreamingSources) {
					wsReconnecting = false;
					return;
				}
				if (status === 'closed' || status === 'error' || (status === 'connecting' && ws.isReconnecting)) {
					wsReconnecting = true;
					activeSources = activeSources.map((src) =>
						src.subId !== null && (src.status === 'active' || src.status === 'connecting')
							? { ...src, status: 'reconnecting' }
							: src
					);
				} else if (status === 'open') {
					wsReconnecting = false;
				}
			});
		}
	}

	function addSource(
		candidate: DeploymentLogCandidate,
		options?: { tailLines?: number; colorIndex?: number; restoreOnlyStatus?: ActiveLogSourceState }
	) {
		if (options?.restoreOnlyStatus) {
			if (!activeSources.some((s) => s.key === candidate.key)) {
				activeSources = [...activeSources, { ...options.restoreOnlyStatus, subId: null }];
			}
			return;
		}
		if (!candidate.canStream || !candidate.podUid) return;
		if (activeSources.some((s) => s.key === candidate.key)) return;
		if (activeSources.length >= MAX_DEPLOYMENT_LOG_SOURCES) return;

		ensureWsListener();
		const colorIndex = options?.colorIndex ?? nextColorCursor++ % 4;

		const sourceMeta: LogEntrySource = {
			key: candidate.key,
			podName: podLabel(candidate),
			podUid: candidate.podUid,
			container: candidate.container
		};

		const initialState: ActiveLogSourceState = {
			key: candidate.key,
			podName: podLabel(candidate),
			podUid: candidate.podUid,
			namespace: candidate.namespace,
			container: candidate.container,
			init: candidate.init,
			rsName: candidate.rsName,
			colorIndex,
			subId: null,
			status: 'connecting',
			droppedLines: 0,
			lineCount: 0
		};
		activeSources = [...activeSources, initialState];

		let handle: PodLogStreamHandle | null = null;
		const isCurrentHandle = () =>
			Boolean(handle) &&
			sourceHandles.get(candidate.key) === handle &&
			activeSources.some((s) => s.key === candidate.key);

		handle = acquirePodLogStream(
			{
				clusterId,
				namespace: candidate.namespace,
				name: candidate.podName,
				uid: candidate.podUid,
				container: candidate.container,
				ready: candidate.canStream
			},
			// Snapshot is read once after acquisition. All subsequent lines arrive via onRawEvent.
			() => {},
			{
				tailLines: options?.tailLines ?? 200,
				onRawEvent: (ev) => {
					if (!isCurrentHandle()) return;
					if (ev.type === 'subscribed') {
						const current = activeSources.find((s) => s.key === candidate.key);
						const resumedFromReconnect = current?.status === 'reconnecting';
						updateSource(candidate.key, (src) => ({
							...src,
							status: 'active',
							errorMessage: undefined,
							reconnectedWithPossibleGap: src.reconnectedWithPossibleGap || resumedFromReconnect
						}));
						if (resumedFromReconnect) {
							buffer.addNotice(
								tr(
									loc,
									'Соединение восстановлено (tailLines=0): за время разрыва возможен пропуск строк.',
									'Connection restored (tailLines=0): lines may have been missed during disconnect.'
								),
								sourceMeta,
								'reconnect-gap'
							);
							refreshVisibleLines();
						}
					} else if (ev.type === 'lines') {
						updateSource(candidate.key, (src) => ({
							...src,
							status: 'active',
							errorMessage: undefined,
							lineCount: src.lineCount + ev.lines.length
						}));
						buffer.addLines(ev.lines, sourceMeta);
						refreshVisibleLines();
					} else if (ev.type === 'gap') {
						updateSource(candidate.key, (src) => ({
							...src,
							droppedLines: src.droppedLines + ev.droppedLines
						}));
						buffer.addGap(ev.droppedLines, ev.reason, sourceMeta, loc);
						refreshVisibleLines();
					} else if (ev.type === 'end') {
						updateSource(candidate.key, (src) => ({ ...src, subId: null, status: 'eof' }));
						unsubscribeOne(candidate.key);
					} else if (ev.type === 'error') {
						const message = formatLogStreamError(ev.error, loc);
						updateSource(candidate.key, (src) => ({
							...src,
							subId: null,
							status: 'error',
							errorMessage: message
						}));
						unsubscribeOne(candidate.key);
					}
				}
			}
		);

		sourceHandles.set(candidate.key, handle);
		const snap = handle.getSnapshot();
		const activeSubId = handle.subId();
		if (snap.entries.length && options?.tailLines !== 0) {
			const lines = snap.entries.filter((entry) => !entry.isGap).map((entry) => entry.raw);
			buffer.addLines(lines, sourceMeta);
			updateSource(candidate.key, (src) => ({
				...src,
				status: activeSubId ? 'active' : src.status,
				lineCount: lines.length
			}));
			refreshVisibleLines();
		}
		if (snap.rawError) {
			const message = formatLogStreamError(snap.rawError);
			updateSource(candidate.key, (src) => ({
				...src,
				subId: null,
				status: 'error',
				errorMessage: message
			}));
			unsubscribeOne(candidate.key);
		} else if (snap.streamFinished) {
			updateSource(candidate.key, (src) => ({ ...src, subId: null, status: 'eof' }));
			unsubscribeOne(candidate.key);
		} else {
			updateSource(candidate.key, (src) => ({ ...src, subId: activeSubId }));
		}
	}

	function removeSource(key: string) {
		const target = activeSources.find((s) => s.key === key);
		if (!target) return;
		unsubscribeOne(key);
		activeSources = activeSources.filter((s) => s.key !== key);
	}

	function toggleCandidate(candidate: DeploymentLogCandidate) {
		if (activeSources.some((s) => s.key === candidate.key)) {
			removeSource(candidate.key);
		} else {
			addSource(candidate);
		}
	}

	function reconcileSourcesOnRefresh(nextResult: DeploymentLogSourcesResult) {
		const isIncomplete = Boolean(
			nextResult.replicaSetsError ||
				nextResult.podsError ||
				!nextResult.podsAvailable ||
				nextResult.replicaSetsTruncated ||
				nextResult.podsTruncated
		);
		if (isIncomplete) {
			if (activeSources.length > 0) {
				reconcileNotice = true;
			}
			return;
		}
		reconcileNotice = false;
		reconcileCandidates(nextResult.candidates);
	}

	function reconcileCandidates(candidates: DeploymentLogCandidate[]) {
		const availableByKey = new Map(
			candidates
				.filter((c) => c.canStream && c.podUid)
				.map((c) => [makeLogSourceKey(c.podUid, c.container), c])
		);

		activeSources = activeSources.map((src) => {
			if (src.status === 'error' || src.status === 'eof' || src.status === 'stale') {
				return src;
			}
			if (!availableByKey.has(src.key)) {
				// Pod UID disappeared or container is no longer running/terminated;
				// do NOT attach a replacement Pod that reused the same name.
				unsubscribeOne(src.key);
				return {
					...src,
					subId: null,
					status: 'stale',
					errorMessage: pods
						? tr(loc, 'Pod или контейнер больше недоступен.', 'Pod or container is no longer available.')
						: tr(
								loc,
								'Источник больше не найден с прежним UID в цепочке Deployment (возможно, Pod пересоздан с новым UID).',
								'Source is no longer found with the previous UID in the Deployment chain (Pod may have been recreated).'
							)
				};
			}
			return src;
		});
	}

	async function refreshSources(preserveExisting = false) {
		if (!deployment) return;
		const generation = ++sourceRequestGen;
		if (sourceAbortController) {
			sourceAbortController.abort();
		}
		const controller = new AbortController();
		sourceAbortController = controller;
		loadingSources = true;
		unexpectedSourceError = false;
		if (!preserveExisting) {
			sourcesResult = null;
		}

		const targetCluster = clusterId;
		const targetDeployment = deployment;

		try {
			const next = await loadDeploymentLogSources(
				targetCluster,
				targetDeployment,
				controller.signal,
				loc
			);
			if (generation !== sourceRequestGen || controller.signal.aborted) return;
			sourcesResult = next;
			if (preserveExisting) {
				reconcileSourcesOnRefresh(next);
			}
		} catch (err: any) {
			if (generation !== sourceRequestGen || controller.signal.aborted || err?.name === 'AbortError') {
				return;
			}
			unexpectedSourceError = true;
		} finally {
			if (generation === sourceRequestGen) {
				loadingSources = false;
			}
		}
	}

	// The table owns the UID selection for the lifetime of the dialog. Never reselect
	// a disconnected source when a watch update arrives or a pod is replaced.
	$effect(() => {
		const candidates = podCandidates;
		if (!candidates) return;
		untrack(() => {
			if (!loadingSources) {
				reconcileCandidates(candidates);
				return;
			}
			loadingSources = false;
			const defaults = new Map<string, DeploymentLogCandidate>();
			for (const source of candidates) {
				if (source.canStream && !defaults.has(source.podUid)) defaults.set(source.podUid, source);
			}
			for (const source of defaults.values()) addSource(source);
			sourcePickerOpen = defaults.size !== pods?.length;
		});
	});

	// Deployment identity guard: ignore resourceVersion watch bumps on the same Deployment UID.
	$effect(() => {
		if (!deployment) return;
		const identity = `${clusterId}:${deployment.metadata?.namespace || ''}:${deployment.metadata?.name || ''}:${deployment.metadata?.uid || ''}`;
		if (identity !== lastIdentity) {
			lastIdentity = identity;
			untrack(() => {
				unsubscribeAllOwned();
				const depUid = deployment?.metadata?.uid || '';
				const restored = persistKey ? getPersistedDeploymentSession(persistKey) : null;
				if (restored && restored.clusterId === clusterId && restored.deploymentUid === depUid) {
					buffer.restore(restored.entries, {
						isPaused: restored.isPaused,
						filterQuery: restored.filterQuery,
						showTimestamps: restored.showTimestamps
					});
					isPaused = restored.isPaused;
					pausedSnapshot = restored.pausedSnapshot ? [...restored.pausedSnapshot] : null;
					filterQuery = restored.filterQuery;
					showTimestamps = restored.showTimestamps;
					isWrap = restored.isWrap;
					nextColorCursor = restored.nextColorCursor;
					expandedIDs = new Set();
					sourcePickerOpen = true;
					const candidateByKey = new Map(restored.candidates.map((c) => [c.key, c]));
					for (const prevSrc of restored.sources) {
						const cand = candidateByKey.get(prevSrc.key);
						if (prevSrc.status === 'eof' || prevSrc.status === 'error' || prevSrc.status === 'stale' || !cand) {
							activeSources = [...activeSources, { ...prevSrc, subId: null }];
						} else {
							addSource(cand, { tailLines: 0, colorIndex: prevSrc.colorIndex });
						}
					}
					refreshVisibleLines();
					void refreshSources(true);
				} else {
					buffer.clear();
					pausedSnapshot = null;
					isPaused = false;
					filterQuery = '';
					expandedIDs = new Set();
					sourcePickerOpen = true;
					nextColorCursor = 0;
					refreshVisibleLines();
					void refreshSources(false);
				}
			});
		}
	});

	function togglePause() {
		if (isPaused) {
			buffer.resume();
			pausedSnapshot = null;
			isPaused = false;
		} else {
			buffer.pause();
			pausedSnapshot = buffer.snapshot();
			isPaused = true;
		}
		refreshVisibleLines();
	}

	function handleClear() {
		buffer.clear();
		pausedSnapshot = isPaused ? [] : null;
		expandedIDs = new Set();
		settingsOpen = false;
		refreshVisibleLines();
	}

	function handleSearchInput(e: Event) {
		filterQuery = (e.target as HTMLInputElement).value;
		refreshVisibleLines();
	}

	function toggleRowExpand(id: number) {
		const next = new Set(expandedIDs);
		if (next.has(id)) {
			next.delete(id);
		} else {
			if (next.size >= MAX_EXPANDED_IDS) {
				const firstKey = next.values().next().value;
				if (firstKey !== undefined) next.delete(firstKey);
			}
			next.add(id);
		}
		expandedIDs = next;
	}

	function handleRowClick(id: number) {
		const selectedText = typeof window !== 'undefined' ? window.getSelection()?.toString() : '';
		if (selectedText && selectedText.length > 0) return;
		toggleRowExpand(id);
	}

	function formatTimestamp(ts?: string): string {
		if (!ts) return '—';
		try {
			const d = new Date(ts);
			if (isNaN(d.getTime())) return ts;
			const hh = String(d.getHours()).padStart(2, '0');
			const mm = String(d.getMinutes()).padStart(2, '0');
			const ss = String(d.getSeconds()).padStart(2, '0');
			const ms = String(d.getMilliseconds()).padStart(3, '0');
			return `${hh}:${mm}:${ss}.${ms}`;
		} catch {
			return ts;
		}
	}

	function formatBytes(bytes: number, locale: AppLocale): string {
		if (bytes < 1024) return `${bytes} ${tr(locale, 'Б', 'B')}`;
		if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} ${tr(locale, 'КиБ', 'KiB')}`;
		return `${(bytes / (1024 * 1024)).toFixed(2)} ${tr(locale, 'МиБ', 'MiB')}`;
	}

	function sourceStatusLabel(src: ActiveLogSourceState, locale: AppLocale): string {
		switch (src.status) {
			case 'connecting':
				return tr(locale, 'Подключение…', 'Connecting…');
			case 'active':
				return tr(locale, 'Активен', 'Active');
			case 'reconnecting':
				return tr(locale, 'Переподключение…', 'Reconnecting…');
			case 'eof':
				return 'EOF';
			case 'error':
				return tr(locale, 'Ошибка', 'Error');
			case 'stale':
				return tr(locale, 'UID изменён', 'UID changed');
		}
	}

	let sourceColorMap = $derived.by(() => {
		const map = new Map<string, number>();
		for (const src of activeSources) {
			map.set(src.key, src.colorIndex);
		}
		return map;
	});

	let activeStreamingCount = $derived(
		activeSources.filter((s) => s.status === 'active' || s.status === 'connecting' || s.status === 'reconnecting').length
	);
	let totalUpstreamDropped = $derived(
		activeSources.reduce((acc, s) => acc + s.droppedLines, 0)
	);
	let failingSources = $derived(
		activeSources.filter((s) => s.status === 'error' || s.status === 'stale')
	);
	let reconnectedSourcesCount = $derived(
		activeSources.filter((s) => s.reconnectedWithPossibleGap).length
	);
	let limitReached = $derived(activeSources.length >= MAX_DEPLOYMENT_LOG_SOURCES);

	onDestroy(() => {
		if (persistKey && deployment?.metadata?.uid) {
			savePersistedDeploymentSession(persistKey, {
				clusterId,
				deploymentUid: deployment.metadata.uid,
				entries: buffer.snapshot(),
				isPaused,
				pausedSnapshot: pausedSnapshot ? [...pausedSnapshot] : null,
				filterQuery,
				showTimestamps,
				isWrap,
				nextColorCursor,
				sources: activeSources.map((s) => ({ ...s, subId: null })),
				candidates: sourcesResult?.candidates || []
			});
		}
		sourceRequestGen++;
		if (sourceAbortController) {
			sourceAbortController.abort();
			sourceAbortController = null;
		}
		if (removeWsListener) {
			removeWsListener();
			removeWsListener = null;
		}
		unsubscribeAllOwned();
	});
</script>

<div class="dep-logs-shell">
	<!-- Source selection bar -->
	<section class="dep-sources-panel" aria-label={pods ? tr(loc, 'Источники логов Pods', 'Pod log sources') : tr(loc, 'Источники логов Deployment', 'Deployment log sources')}>
		<div class="dep-sources-bar">
			<div class="dep-sources-summary">
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					aria-expanded={sourcePickerOpen}
					onclick={() => (sourcePickerOpen = !sourcePickerOpen)}
				>
					{#if sourcePickerOpen}
						<ChevronUp size={13} aria-hidden="true" />
					{:else}
						<ChevronDown size={13} aria-hidden="true" />
					{/if}
					<span>{tr(loc, 'Источники', 'Sources')} ({activeSources.length}/{MAX_DEPLOYMENT_LOG_SOURCES})</span>
				</button>
				{#if deployment}
					<span class="dep-limit-note" title={tr(loc, `UI-лимит ${MAX_DEPLOYMENT_LOG_SOURCES} источников сохраняет запас под активные watch-подписки (лимит сессии WebSocket: ${SERVER_MAX_WS_SUBSCRIPTIONS}).`, `UI limit of ${MAX_DEPLOYMENT_LOG_SOURCES} sources keeps headroom for active watches (WebSocket session limit: ${SERVER_MAX_WS_SUBSCRIPTIONS}).`)}>
						{tr(loc, `Лимит: ${MAX_DEPLOYMENT_LOG_SOURCES} из ${SERVER_MAX_WS_SUBSCRIPTIONS} WS-подписок`, `Limit: ${MAX_DEPLOYMENT_LOG_SOURCES} of ${SERVER_MAX_WS_SUBSCRIPTIONS} WS subscriptions`)}
					</span>
				{/if}
			</div>

			{#if deployment}
				<div class="dep-sources-actions">
					<button
						type="button"
						class="hdr-btn hdr-btn-quiet"
						disabled={loadingSources}
						onclick={() => refreshSources(true)}
						title={tr(loc, 'Обновить список Pod и контейнеров из цепочки владельцев', 'Refresh Pods and containers from ownership chain')}
					>
						<RefreshCw size={12} class={loadingSources ? 'spinning' : ''} aria-hidden="true" />
						<span>{tr(loc, 'Обновить список', 'Refresh list')}</span>
					</button>
				</div>
			{/if}
		</div>

		{#if activeSources.length > 0}
			<div class="dep-active-chips" aria-label={tr(loc, 'Выбранные потоки', 'Selected streams')}>
				{#each activeSources as src (src.key)}
					<div
						class={`dep-source-chip dep-src-color-${src.colorIndex}`}
						class:dep-source-chip-error={src.status === 'error' || src.status === 'stale'}
						class:dep-source-chip-warn={src.status === 'reconnecting' || src.status === 'eof'}
					>
						<span class="dep-source-dot" aria-hidden="true"></span>
						<span class="dep-source-label" title={`${src.podName} (${src.podUid}) / ${src.container}`}>
							{src.podName} / {src.init ? 'init/' : ''}{src.container}
						</span>
						<span class="dep-source-state">{sourceStatusLabel(src, loc)}</span>
						{#if src.droppedLines > 0}
							<span class="dep-source-gap tabular-num" title={tr(loc, 'Пропуски upstream', 'Upstream gaps')}>
								−{src.droppedLines}
							</span>
						{/if}
						<button
							type="button"
							class="dep-source-remove"
							aria-label={tr(loc, `Отключить источник ${src.podName}/${src.container}`, `Disconnect source ${src.podName}/${src.container}`)}
							title={tr(loc, `Отключить ${src.podName}/${src.container}`, `Disconnect ${src.podName}/${src.container}`)}
							onclick={() => removeSource(src.key)}
						>
							<X size={12} aria-hidden="true" />
						</button>
					</div>
				{/each}
			</div>
		{/if}

		{#if sourcePickerOpen}
			<div class="dep-candidates-body">
				{#if loadingSources && !sourcesResult}
					<div class="dep-sources-msg" role="status">
						{tr(loc, 'Загрузка связанных ReplicaSets и Pods...', 'Loading related ReplicaSets and Pods...')}
					</div>
				{:else if unexpectedSourceError}
					<div class="alert alert-danger dep-sources-alert" role="alert">
						<span>{tr(loc, 'Не удалось загрузить источники логов Deployment.', 'Failed to load Deployment log sources.')}</span>
						<button type="button" class="hdr-btn" onclick={() => refreshSources(false)}>{tr(loc, 'Повторить', 'Retry')}</button>
					</div>
				{:else if sourcesResult?.replicaSetsError}
					<div class="alert alert-danger dep-sources-alert" role="alert">
						<span>{sourcesResult.replicaSetsError.message}</span>
						<button type="button" class="hdr-btn" onclick={() => refreshSources(false)}>{tr(loc, 'Повторить', 'Retry')}</button>
					</div>
				{:else if sourcesResult || podCandidates}
					{@const candidates = podCandidates ?? sourcesResult?.candidates ?? []}
					{#if sourcesResult?.replicaSetsTruncated || sourcesResult?.podsTruncated}
						<div class="alert alert-warning dep-sources-alert" role="status">
							<span>
								{sourcesResult.replicaSetsTruncationReason || sourcesResult.podsTruncationReason}
							</span>
						</div>
					{/if}
					{#if sourcesResult?.podsError}
						<div class="alert alert-warning dep-sources-alert" role="status">
							<span>{sourcesResult.podsError.message}</span>
							<button type="button" class="hdr-btn" onclick={() => refreshSources(true)}>{tr(loc, 'Повторить', 'Retry')}</button>
						</div>
					{:else if candidates.length === 0}
						<div class="dep-sources-msg">
							{#if pods}
								{tr(loc, 'Нет доступных контейнеров в выбранных Pods.', 'No containers available in the selected Pods.')}
							{:else if loc === 'en'}
								No Pods with containers belonging to this Deployment in namespace <span class="dep-mono">{sourcesResult?.namespace || '—'}</span>.
							{:else}
								В namespace <span class="dep-mono">{sourcesResult?.namespace || '—'}</span> нет Pod с контейнерами, принадлежащих этому Deployment.
							{/if}
						</div>
					{:else}
						{#if limitReached}
							<div class="dep-limit-banner" role="status">
								{tr(
									loc,
									`Выбрано максимум ${MAX_DEPLOYMENT_LOG_SOURCES} источников. Чтобы подключить другой контейнер, отключите один из активных потоков.`,
									`Maximum ${MAX_DEPLOYMENT_LOG_SOURCES} sources selected. Disconnect one of the active streams to attach another container.`
								)}
							</div>
						{/if}
						<ul class="dep-candidate-list" aria-label={tr(loc, 'Доступные контейнеры Pod', 'Available Pod containers')}>
							{#each candidates as candidate (candidate.key)}
								{@const isSelected = activeSources.some((s) => s.key === candidate.key)}
								{@const disabled = !candidate.canStream || (!isSelected && limitReached)}
								<li class="dep-candidate-row" class:dep-candidate-selected={isSelected}>
									<label class="dep-candidate-toggle" title={candidate.unavailableReason || (disabled ? tr(loc, `Достигнут лимит ${MAX_DEPLOYMENT_LOG_SOURCES} источников`, `Limit of ${MAX_DEPLOYMENT_LOG_SOURCES} sources reached`) : '')}>
										<input
											type="checkbox"
											checked={isSelected}
											{disabled}
											onchange={() => toggleCandidate(candidate)}
										/>
										<span class="dep-candidate-name">
											{podLabel(candidate)}
											<span class="dep-candidate-sep">/</span>
											<span class="dep-candidate-container">
												{candidate.init ? 'init/' : ''}{candidate.container}
											</span>
										</span>
									</label>

									<div class="dep-candidate-meta">
										{#if candidate.rsRevision}
											<span class="k8s-tag k8s-tag-muted">rev {candidate.rsRevision}</span>
										{/if}
										<span class={`dep-candidate-status ${candidate.podStatusClass}`}>
											{candidate.podStatusText}
										</span>
										{#if candidate.unavailableReason}
											<span class="dep-candidate-unavail" title={candidate.unavailableReason}>
												{tr(loc, 'текущий поток недоступен', 'current stream unavailable')}
											</span>
										{/if}
										{#if candidate.previousLogPath}
											<a
												class="detail-sub-link dep-candidate-link"
												href={candidate.previousLogPath} onclick={onNavigate}
												title={candidate.previousLogReason || tr(loc, 'Открыть предыдущие логи контейнера', 'Open previous container logs')}
											>
												{tr(loc, 'Предыдущие логи', 'Previous logs')}
											</a>
										{/if}
										{#if candidate.eventsPath}
											<a class="detail-sub-link dep-candidate-link" href={candidate.eventsPath} onclick={onNavigate}>
												Events
											</a>
										{/if}
									</div>
								</li>
							{/each}
						</ul>
					{/if}
				{/if}
			</div>
		{/if}
	</section>

	<!-- Railway Log Toolbar -->
	<div class="railway-log-toolbar">
		<div class="filter-logs-input-wrap">
			<Search size={14} style="color:var(--text-muted); margin-right:6px; flex-shrink:0;" />
			<input
				type="search"
				placeholder={tr(loc, 'Фильтр по тексту, Pod или контейнеру...', 'Filter by text, Pod or container...')}
				aria-label={tr(loc, 'Поиск по объединённым логам', 'Search combined logs')}
				value={filterQuery}
				oninput={handleSearchInput}
			/>
			{#if filterQuery}
				<button
					type="button"
					class="btn-ghost"
					aria-label={tr(loc, 'Очистить фильтр', 'Clear filter')}
					title={tr(loc, 'Очистить фильтр', 'Clear filter')}
					onclick={() => {
						filterQuery = '';
						refreshVisibleLines();
					}}
				>
					<X size={12} />
				</button>
			{/if}
		</div>

		<button
			type="button"
			class="tool-icon-btn"
			class:active={isPaused}
			aria-pressed={isPaused}
			onclick={togglePause}
			title={isPaused ? tr(loc, 'Возобновить отображение', 'Resume stream') : tr(loc, 'Приостановить отображение', 'Pause stream')}
			aria-label={isPaused ? tr(loc, 'Возобновить отображение', 'Resume stream') : tr(loc, 'Приостановить отображение', 'Pause stream')}
		>
			{#if isPaused}
				<Play size={13} />
			{:else}
				<Pause size={13} />
			{/if}
		</button>

		{#if isPaused}
			<span class="pause-pill">{tr(loc, 'ПАУЗА', 'PAUSED')}</span>
		{/if}

		<div class="log-settings-control" bind:this={settingsControlElem}>
			<button
				type="button"
				bind:this={settingsBtnElem}
				class="tool-icon-btn"
				class:active={settingsOpen}
				onclick={() => (settingsOpen = !settingsOpen)}
				title={tr(loc, 'Настройки отображения логов', 'Log display settings')}
				aria-label={tr(loc, 'Настройки отображения логов', 'Log display settings')}
				aria-haspopup="true"
				aria-expanded={settingsOpen}
			>
				<SettingsIcon size={14} />
			</button>

			{#if settingsOpen}
				<div class="settings-popover open">
					<label class="pop-item">
						<input type="checkbox" bind:checked={isWrap} />
						<span>{tr(loc, 'Перенос строк (Wrap)', 'Wrap lines')}</span>
					</label>
					<label class="pop-item">
						<input
							type="checkbox"
							bind:checked={showTimestamps}
							onchange={refreshVisibleLines}
						/>
						<span>{tr(loc, 'Время (Timestamp)', 'Timestamps')}</span>
					</label>
					<div class="pop-divider"></div>
					<button type="button" class="pop-action-btn" onclick={handleClear}>
						{tr(loc, 'Очистить буфер', 'Clear buffer')}
					</button>
				</div>
			{/if}
		</div>

		<span class="log-meta-tag" title={tr(loc, 'Локальный кольцевой буфер ограничен 2000 строками и 2 МиБ', 'Local ring buffer is limited to 2000 lines and 2 MiB')}>
			{lineCount} {pluralizeLocale(loc, lineCount, ['строка', 'строки', 'строк'], ['line', 'lines'])} · {formatBytes(totalBytes, loc)}
		</span>
		<span class="log-meta-tag dep-order-note" title={tr(loc, 'Строки разных источников добавляются в порядке получения по WebSocket; время берётся из RFC3339-метки Kubernetes, если она присутствует.', 'Lines from different sources are appended in WebSocket arrival order; timestamp is taken from the Kubernetes RFC3339 prefix if present.')}>
			{tr(loc, 'Порядок получения', 'Arrival order')}
		</span>
		<span
			class="log-meta-tag log-status-tag"
			class:status-error={failingSources.length > 0 && activeStreamingCount === 0}
			class:status-warn={wsReconnecting || isPaused || (failingSources.length > 0 && activeStreamingCount > 0)}
		>
			{#if wsReconnecting}
				{tr(loc, 'Переподключение WS…', 'Reconnecting WS…')}
			{:else if isPaused}
				{tr(loc, `Пауза (${activeStreamingCount} поток.)`, `Paused (${activeStreamingCount} streams)`)}
			{:else if activeStreamingCount > 0}
				{tr(loc, `Активно потоков: ${activeStreamingCount}`, `Active streams: ${activeStreamingCount}`)}
			{:else if activeSources.length > 0}
				{tr(loc, 'Потоки остановлены', 'Streams stopped')}
			{:else}
				{tr(loc, 'Выберите источники', 'Select sources')}
			{/if}
		</span>
	</div>

	<!-- Notices for reconnect, partial failure, local eviction, upstream gaps -->
	{#if wsReconnecting}
		<div class="log-inline-notice log-inline-notice-warn" role="status">
			{tr(
				loc,
				'Соединение WebSocket потеряно — выполняется переподключение (возобновление с tailLines=0 и проверкой UID Pod).',
				'WebSocket connection lost — reconnecting (resuming with tailLines=0 and Pod UID verification).'
			)}
		</div>
	{:else if reconnectedSourcesCount > 0}
		<div class="log-inline-notice log-inline-notice-warn" role="status">
			{tr(
				loc,
				`Соединение WebSocket восстанавливалось (tailLines=0): за время разрыва возможен пропуск строк по ${reconnectedSourcesCount} источникам.`,
				`WebSocket reconnected (tailLines=0): lines may have been missed across ${reconnectedSourcesCount} sources.`
			)}
		</div>
	{/if}

	{#if reconcileNotice}
		<div class="log-inline-notice log-inline-notice-warn" role="status">
			{tr(
				loc,
				'Список источников обновлён не полностью (ошибка доступа/сети или ограничение пагинации) — активные подписки сохранены.',
				'Sources list was partially updated (access/network error or pagination limit) — active subscriptions preserved.'
			)}
		</div>
	{/if}

	{#each failingSources as failed (failed.key)}
		<div class="log-inline-notice log-inline-notice-error" role="alert">
			<div style="display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap;">
				<div style="display:flex; align-items:center; gap:8px;">
					<AlertTriangle size={14} style="flex-shrink:0;" />
					<span>
						<strong>{failed.podName} / {failed.container}</strong>: {failed.errorMessage || tr(loc, 'Ошибка потока', 'Stream error')}
						{#if activeStreamingCount > 0}
							{' '}· {tr(loc, 'остальные источники продолжают работу.', 'remaining sources keep streaming.')}
						{/if}
					</span>
				</div>
				<button type="button" class="hdr-btn" onclick={() => removeSource(failed.key)}>
					{tr(loc, 'Убрать источник', 'Remove source')}
				</button>
			</div>
		</div>
	{/each}

	{#if evictedCount > 0 || totalUpstreamDropped > 0}
		<div class="log-inline-notice log-inline-notice-info" role="status">
			{#if evictedCount > 0}
				<span>{tr(loc, `Локальное вытеснение: удалено ${evictedCount} старых строк (буфер 2000 строк / 2 МиБ).`, `Local eviction: removed ${evictedCount} older lines (2000 lines / 2 MiB buffer).`)}</span>
			{/if}
			{#if evictedCount > 0 && totalUpstreamDropped > 0}
				<span> · </span>
			{/if}
			{#if totalUpstreamDropped > 0}
				<span>{tr(loc, `Upstream-пропуски: ${totalUpstreamDropped} строк.`, `Upstream gaps: ${totalUpstreamDropped} lines.`)}</span>
			{/if}
		</div>
	{/if}

	<!-- Viewport -->
	{#if visibleLines.length === 0}
		<div class="log-panel-state" role="status">
			{#if activeSources.length === 0}
				{tr(
					loc,
					`Выберите от 1 до ${MAX_DEPLOYMENT_LOG_SOURCES} доступных источников Pod + контейнер выше, чтобы запустить объединённый live-поток.`,
					`Select 1 to ${MAX_DEPLOYMENT_LOG_SOURCES} available Pod + container sources above to start a combined live stream.`
				)}
			{:else if filterQuery}
				{tr(loc, `Нет строк, соответствующих фильтру «${filterQuery}».`, `No lines match filter "${filterQuery}".`)}
			{:else if failingSources.length > 0 && activeStreamingCount === 0}
				{tr(loc, 'Выбранные потоки завершились с ошибкой.', 'Selected streams ended with an error.')}
			{:else}
				{tr(loc, 'Ожидание строк от выбранных источников…', 'Waiting for lines from selected sources…')}
			{/if}
		</div>
	{:else}
		<div class="logs-header-cols">
			{#if showTimestamps}
				<div class="col-time-head">{tr(loc, 'Время', 'Time')}</div>
			{/if}
			<div class="col-dep-src-head">{tr(loc, 'Pod / Контейнер', 'Pod / Container')}</div>
			<div class="col-msg-head">{tr(loc, 'Сообщение', 'Message')}</div>
		</div>

		<div
			class="logs-viewport"
			class:nowrap={!isWrap}
			bind:this={viewportElem}
			onscroll={handleScroll}
		>
			{#each visibleLines as entry (entry.id)}
				{@const isExpanded = expandedIDs.has(entry.id)}
				{@const srcColorIdx = entry.source ? (sourceColorMap.get(entry.source.key) ?? 0) : 0}
				<div class="log-row-railway" class:expanded={isExpanded}>
					<div
						class="log-row-main"
						role="button"
						tabindex="0"
						aria-expanded={isExpanded}
						onclick={() => handleRowClick(entry.id)}
						onkeydown={(e) => {
							if (e.key === 'Enter' || e.key === ' ') {
								e.preventDefault();
								toggleRowExpand(entry.id);
							}
						}}
					>
						{#if showTimestamps}
							<span class="col-time">{formatTimestamp(entry.timestamp)}</span>
						{/if}
						<span
							class={`col-dep-src dep-src-color-${srcColorIdx}`}
							title={entry.source ? `${entry.source.podName} (${entry.source.podUid}) / ${entry.source.container}` : tr(loc, 'Буфер', 'Buffer')}
						>
							{#if entry.source}
								<span class="col-dep-pod">{entry.source.podName}</span>
								<span class="col-dep-slash">/</span>
								<span class="col-dep-cont">{entry.source.container}</span>
							{:else}
								<span class="col-dep-system">buffer</span>
							{/if}
						</span>
						<span class="col-msg">
							{#if entry.isGap}
								<span class="col-msg-gap">{entry.text}</span>
							{:else if filterQuery && filterQuery.trim() !== ''}
								{@const q = filterQuery.toLowerCase()}
								{@const idx = entry.text.toLowerCase().indexOf(q)}
								{#if idx >= 0}
									{entry.text.slice(0, idx)}<mark>{entry.text.slice(idx, idx + filterQuery.trim().length)}</mark>{entry.text.slice(idx + filterQuery.trim().length)}
								{:else}
									{entry.text}
								{/if}
							{:else}
								{entry.text}
							{/if}
						</span>
					</div>

					{#if isExpanded}
						<div class="log-inline-details">
							<div class="log-detail-line">
								<span class="log-detail-key">{tr(loc, 'Время', 'Time')}:</span>
								<span class="log-detail-val">{entry.timestamp || '—'}</span>
							</div>
							{#if entry.source}
								<div class="log-detail-line">
									<span class="log-detail-key">Pod:</span>
									<span class="log-detail-val">{entry.source.podName} (UID: {entry.source.podUid})</span>
								</div>
								<div class="log-detail-line">
									<span class="log-detail-key">{tr(loc, 'Контейнер', 'Container')}:</span>
									<span class="log-detail-val">{entry.source.container}</span>
								</div>
							{/if}
							<div class="log-detail-line">
								<span class="log-detail-key">{tr(loc, 'Длина строки', 'Line length')}:</span>
								<span class="log-detail-val">{entry.raw.length} {pluralizeLocale(loc, entry.raw.length, ['символ', 'символа', 'символов'], ['char', 'chars'])}</span>
							</div>
						</div>
					{/if}
				</div>
			{/each}
		</div>
	{/if}
</div>

<style>
	.dep-logs-shell {
		display: flex;
		flex-direction: column;
		flex: 1;
		height: 100%;
		min-height: 0;
		min-width: 0;
		overflow: hidden;
	}

	.dep-sources-panel {
		max-height: 48%;
		overflow-y: auto;
		flex-shrink: 0;
		background: var(--bg-sidebar);
		border-bottom: 1px solid var(--border);
		display: flex;
		flex-direction: column;
	}

	.dep-sources-bar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 6px 12px;
		padding: 6px 16px;
		min-height: 38px;
	}

	.dep-sources-summary {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 10px;
		min-width: 0;
	}

	.dep-limit-note {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.dep-sources-actions {
		display: flex;
		align-items: center;
		gap: 8px;
	}

	.dep-active-chips {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
		padding: 0 16px 8px;
	}

	.dep-source-chip {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		padding: 3px 8px;
		border-radius: var(--radius-sm);
		border: 1px solid var(--border);
		background: var(--bg-card);
		font-size: 11.5px;
		max-width: 100%;
	}

	.dep-source-chip-error {
		border-color: var(--status-error);
		background: var(--badge-danger-bg);
	}

	.dep-source-chip-warn {
		border-color: var(--status-warn);
	}

	.dep-source-dot {
		width: 7px;
		height: 7px;
		border-radius: 50%;
		flex-shrink: 0;
		background: var(--src-color, var(--accent));
	}

	.dep-source-label {
		font-family: var(--font-mono);
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.dep-source-state {
		color: var(--text-muted);
		font-size: 11px;
		white-space: nowrap;
	}

	.dep-source-gap {
		color: var(--status-warn);
		font-weight: 600;
		font-size: 11px;
	}

	.dep-source-remove {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 18px;
		height: 18px;
		border-radius: var(--radius-xs);
		color: var(--text-muted);
		cursor: pointer;
	}

	.dep-source-remove:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.dep-candidates-body {
		border-top: 1px solid var(--border-subtle);
		padding: 8px 16px 10px;
		max-height: 185px;
		overflow-y: auto;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.dep-sources-msg {
		font-size: 12px;
		color: var(--text-muted);
		padding: 4px 0;
	}

	.dep-sources-alert {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.dep-limit-banner {
		font-size: 11.5px;
		color: var(--status-warn);
	}

	.dep-candidate-list {
		list-style: none;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.dep-candidate-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 4px 12px;
		padding: 4px 8px;
		border-radius: var(--radius-sm);
		border: 1px solid var(--border-subtle);
		background: var(--bg-card);
	}

	.dep-candidate-row.dep-candidate-selected {
		border-color: var(--accent);
		background: var(--bg-selected);
	}

	.dep-candidate-toggle {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		cursor: pointer;
		min-width: 0;
		font-size: 12px;
	}

	.dep-candidate-toggle input[type='checkbox'] {
		accent-color: var(--accent);
		width: 14px;
		height: 14px;
		flex-shrink: 0;
		cursor: pointer;
	}

	.dep-candidate-toggle input[type='checkbox']:disabled {
		cursor: not-allowed;
	}

	.dep-candidate-name {
		font-family: var(--font-mono);
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.dep-candidate-sep {
		color: var(--text-dim);
		margin: 0 2px;
	}

	.dep-candidate-container {
		color: var(--link);
		font-weight: 500;
	}

	.dep-candidate-meta {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px 10px;
		font-size: 11.5px;
	}

	.dep-candidate-status {
		font-weight: 500;
	}

	.dep-candidate-unavail {
		color: var(--text-muted);
	}

	.dep-candidate-link {
		font-size: 11.5px;
	}

	.dep-mono {
		font-family: var(--font-mono);
		color: var(--text-bright);
	}

	.dep-order-note {
		color: var(--text-dim);
	}

	.col-dep-src-head {
		width: 220px;
		min-width: 160px;
		flex-shrink: 0;
	}

	.col-dep-src {
		width: 220px;
		min-width: 160px;
		flex-shrink: 0;
		display: inline-flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 2px 3px;
		font-size: 11.5px;
		color: var(--src-color, var(--logs-accent));
		user-select: none;
		overflow-wrap: anywhere;
	}

	.col-dep-pod {
		font-weight: 500;
	}

	.col-dep-slash {
		color: var(--logs-text-muted);
	}

	.col-dep-cont {
		opacity: 0.92;
	}

	.col-dep-system {
		color: var(--logs-text-muted);
		font-style: italic;
	}

	.dep-src-color-0 {
		--src-color: #79b4eb;
	}
	.dep-src-color-1 {
		--src-color: #5ddbb2;
	}
	.dep-src-color-2 {
		--src-color: #b5a3f0;
	}
	.dep-src-color-3 {
		--src-color: #e3b341;
	}

	:global(:root[data-theme='light']) .dep-source-chip.dep-src-color-0 {
		--src-color: #2a5783;
	}
	:global(:root[data-theme='light']) .dep-source-chip.dep-src-color-1 {
		--src-color: #11693a;
	}
	:global(:root[data-theme='light']) .dep-source-chip.dep-src-color-2 {
		--src-color: #5842a4;
	}
	:global(:root[data-theme='light']) .dep-source-chip.dep-src-color-3 {
		--src-color: #7a4f00;
	}

	@media (max-width: 680px) {
		.dep-sources-bar {
			padding: 6px 12px;
		}
		.dep-active-chips,
		.dep-candidates-body {
			padding-left: 12px;
			padding-right: 12px;
		}
		.col-dep-src-head,
		.col-dep-src {
			width: 128px;
			min-width: 110px;
		}
		.dep-order-note {
			display: none;
		}
	}
</style>
