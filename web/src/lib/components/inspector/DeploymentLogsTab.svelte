<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { getSharedWebSocket, type WSConnectionStatus } from '../../api/websocket';
	import {
		BoundedLogBuffer,
		getUtf8Bytes,
		matchesLogFilter,
		type LogEntry,
		type LogEntrySource
	} from '../../api/logBuffer';
	import {
		MAX_DEPLOYMENT_LOG_SOURCES,
		SERVER_MAX_WS_SUBSCRIPTIONS,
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

	interface Props {
		clusterId: string;
		deployment: RawResource;
	}

	let { clusterId, deployment }: Props = $props();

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
	let unexpectedSourceError = $state<string | null>(null);
	let sourcePickerOpen = $state(true);
	let activeSources = $state<ActiveLogSourceState[]>([]);
	let wsReconnecting = $state(false);
	let reconcileNotice = $state<string | null>(null);
	let nextColorCursor = 0;

	let lastIdentity = '';
	let sourceRequestGen = 0;
	let sourceAbortController: AbortController | null = null;
	let ownedSubIds = new Set<string>();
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

	function unsubscribeOne(subId: string | null) {
		if (!subId) return;
		ownedSubIds.delete(subId);
		const ws = getSharedWebSocket();
		ws.unsubscribe(subId);
	}

	function unsubscribeAllOwned() {
		const ws = getSharedWebSocket();
		for (const id of Array.from(ownedSubIds)) {
			ws.unsubscribe(id);
		}
		ownedSubIds.clear();
		activeSources = [];
		wsReconnecting = false;
		reconcileNotice = null;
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

	function addSource(candidate: DeploymentLogCandidate) {
		if (!candidate.canStream || !candidate.podUid) return;
		if (activeSources.some((s) => s.key === candidate.key)) return;
		if (activeSources.length >= MAX_DEPLOYMENT_LOG_SOURCES) return;

		ensureWsListener();
		const colorIndex = nextColorCursor % 4;
		nextColorCursor += 1;

		const sourceMeta: LogEntrySource = {
			key: candidate.key,
			podName: candidate.podName,
			podUid: candidate.podUid,
			container: candidate.container
		};

		const initialState: ActiveLogSourceState = {
			key: candidate.key,
			podName: candidate.podName,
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

		const ws = getSharedWebSocket();
		let currentSubId = '';
		const isCurrentSub = () =>
			Boolean(currentSubId) &&
			ownedSubIds.has(currentSubId) &&
			activeSources.some((s) => s.key === candidate.key && s.subId === currentSubId);

		currentSubId = ws.subscribeLogs({
			clusterId,
			namespace: candidate.namespace,
			name: candidate.podName,
			uid: candidate.podUid,
			container: candidate.container,
			follow: true,
			tailLines: 200,
			timestamps: true,
			onSubscribed: () => {
				if (!isCurrentSub()) return;
				const current = activeSources.find((s) => s.key === candidate.key);
				const resumedFromReconnect = current?.status === 'reconnecting';
				updateSource(candidate.key, (src) =>
					src.subId === currentSubId
						? {
								...src,
								status: 'active',
								errorMessage: undefined,
								reconnectedWithPossibleGap: src.reconnectedWithPossibleGap || resumedFromReconnect
							}
						: src
				);
				if (resumedFromReconnect) {
					buffer.addNotice(
						'Соединение восстановлено (tailLines=0): за время разрыва возможен пропуск строк.',
						sourceMeta,
						'reconnect-gap'
					);
					refreshVisibleLines();
				}
			},
			onLines: (payload) => {
				if (!isCurrentSub()) return;
				updateSource(candidate.key, (src) =>
					src.subId === currentSubId
						? {
								...src,
								status: 'active',
								errorMessage: undefined,
								lineCount: src.lineCount + payload.lines.length
							}
						: src
				);
				buffer.addLines(payload.lines, sourceMeta);
				refreshVisibleLines();
			},
			onGap: (payload) => {
				if (!isCurrentSub()) return;
				updateSource(candidate.key, (src) =>
					src.subId === currentSubId
						? { ...src, droppedLines: src.droppedLines + payload.droppedLines }
						: src
				);
				buffer.addGap(payload.droppedLines, payload.reason, sourceMeta);
				refreshVisibleLines();
			},
			onEnd: () => {
				if (!isCurrentSub()) return;
				updateSource(candidate.key, (src) =>
					src.subId === currentSubId
						? { ...src, subId: null, status: 'eof' }
						: src
				);
				unsubscribeOne(currentSubId);
			},
			onError: (err) => {
				if (!isCurrentSub()) return;
				const message = formatLogStreamError(err);
				updateSource(candidate.key, (src) =>
					src.subId === currentSubId
						? { ...src, subId: null, status: 'error', errorMessage: message }
						: src
				);
				unsubscribeOne(currentSubId);
			}
		});

		ownedSubIds.add(currentSubId);
		updateSource(candidate.key, (src) => ({ ...src, subId: currentSubId }));
	}

	function removeSource(key: string) {
		const target = activeSources.find((s) => s.key === key);
		if (!target) return;
		unsubscribeOne(target.subId);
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
				reconcileNotice =
					'Список источников обновлён не полностью (ошибка доступа/сети или ограничение пагинации) — активные подписки сохранены.';
			}
			return;
		}
		reconcileNotice = null;

		const availableByKey = new Map(
			nextResult.candidates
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
				unsubscribeOne(src.subId);
				return {
					...src,
					subId: null,
					status: 'stale',
					errorMessage:
						'Источник больше не найден с прежним UID в цепочке Deployment (возможно, Pod пересоздан с новым UID).'
				};
			}
			return src;
		});
	}

	async function refreshSources(preserveExisting = false) {
		const generation = ++sourceRequestGen;
		if (sourceAbortController) {
			sourceAbortController.abort();
		}
		const controller = new AbortController();
		sourceAbortController = controller;
		loadingSources = true;
		unexpectedSourceError = null;
		if (!preserveExisting) {
			sourcesResult = null;
		}

		const targetCluster = clusterId;
		const targetDeployment = deployment;

		try {
			const next = await loadDeploymentLogSources(
				targetCluster,
				targetDeployment,
				controller.signal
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
			unexpectedSourceError = 'Не удалось загрузить источники логов Deployment.';
		} finally {
			if (generation === sourceRequestGen) {
				loadingSources = false;
			}
		}
	}

	// Deployment identity guard: ignore resourceVersion watch bumps on the same Deployment UID.
	$effect(() => {
		const identity = `${clusterId}:${deployment.metadata?.namespace || ''}:${deployment.metadata?.name || ''}:${deployment.metadata?.uid || ''}`;
		if (identity !== lastIdentity) {
			lastIdentity = identity;
			untrack(() => {
				unsubscribeAllOwned();
				buffer.clear();
				pausedSnapshot = null;
				isPaused = false;
				filterQuery = '';
				expandedIDs = new Set();
				sourcePickerOpen = true;
				nextColorCursor = 0;
				refreshVisibleLines();
				void refreshSources(false);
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

	function formatBytes(bytes: number): string {
		if (bytes < 1024) return `${bytes} Б`;
		if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} КиБ`;
		return `${(bytes / (1024 * 1024)).toFixed(2)} МиБ`;
	}

	function sourceStatusLabel(src: ActiveLogSourceState): string {
		switch (src.status) {
			case 'connecting':
				return 'Подключение…';
			case 'active':
				return 'Активен';
			case 'reconnecting':
				return 'Переподключение…';
			case 'eof':
				return 'EOF';
			case 'error':
				return 'Ошибка';
			case 'stale':
				return 'UID изменён';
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
	<section class="dep-sources-panel" aria-label="Источники логов Deployment">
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
					<span>Источники ({activeSources.length}/{MAX_DEPLOYMENT_LOG_SOURCES})</span>
				</button>
				<span class="dep-limit-note" title={`UI-лимит ${MAX_DEPLOYMENT_LOG_SOURCES} источников сохраняет запас под активные watch-подписки (лимит сессии WebSocket: ${SERVER_MAX_WS_SUBSCRIPTIONS}).`}>
					Лимит: {MAX_DEPLOYMENT_LOG_SOURCES} из {SERVER_MAX_WS_SUBSCRIPTIONS} WS-подписок
				</span>
			</div>

			<div class="dep-sources-actions">
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					disabled={loadingSources}
					onclick={() => refreshSources(true)}
					title="Обновить список Pod и контейнеров из цепочки владельцев"
				>
					<RefreshCw size={12} class={loadingSources ? 'spinning' : ''} aria-hidden="true" />
					<span>Обновить список</span>
				</button>
			</div>
		</div>

		{#if activeSources.length > 0}
			<div class="dep-active-chips" aria-label="Выбранные потоки">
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
						<span class="dep-source-state">{sourceStatusLabel(src)}</span>
						{#if src.droppedLines > 0}
							<span class="dep-source-gap tabular-num" title="Пропуски upstream">
								−{src.droppedLines}
							</span>
						{/if}
						<button
							type="button"
							class="dep-source-remove"
							aria-label={`Отключить источник ${src.podName}/${src.container}`}
							title={`Отключить ${src.podName}/${src.container}`}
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
						Загрузка связанных ReplicaSets и Pods...
					</div>
				{:else if unexpectedSourceError}
					<div class="alert alert-danger dep-sources-alert" role="alert">
						<span>{unexpectedSourceError}</span>
						<button type="button" class="hdr-btn" onclick={() => refreshSources(false)}>Повторить</button>
					</div>
				{:else if sourcesResult?.replicaSetsError}
					<div class="alert alert-danger dep-sources-alert" role="alert">
						<span>{sourcesResult.replicaSetsError.message}</span>
						<button type="button" class="hdr-btn" onclick={() => refreshSources(false)}>Повторить</button>
					</div>
				{:else if sourcesResult}
					{#if sourcesResult.replicaSetsTruncated || sourcesResult.podsTruncated}
						<div class="alert alert-warning dep-sources-alert" role="status">
							<span>
								{sourcesResult.replicaSetsTruncationReason || sourcesResult.podsTruncationReason}
							</span>
						</div>
					{/if}
					{#if sourcesResult.podsError}
						<div class="alert alert-warning dep-sources-alert" role="status">
							<span>{sourcesResult.podsError.message}</span>
							<button type="button" class="hdr-btn" onclick={() => refreshSources(true)}>Повторить</button>
						</div>
					{:else if sourcesResult.candidates.length === 0}
						<div class="dep-sources-msg">
							В namespace <span class="dep-mono">{sourcesResult.namespace || '—'}</span> нет Pod с контейнерами, принадлежащих этому Deployment.
						</div>
					{:else}
						{#if limitReached}
							<div class="dep-limit-banner" role="status">
								Выбрано максимум {MAX_DEPLOYMENT_LOG_SOURCES} источников. Чтобы подключить другой контейнер, отключите один из активных потоков.
							</div>
						{/if}
						<ul class="dep-candidate-list" aria-label="Доступные контейнеры Pod">
							{#each sourcesResult.candidates as candidate (candidate.key)}
								{@const isSelected = activeSources.some((s) => s.key === candidate.key)}
								{@const disabled = !candidate.canStream || (!isSelected && limitReached)}
								<li class="dep-candidate-row" class:dep-candidate-selected={isSelected}>
									<label class="dep-candidate-toggle" title={candidate.unavailableReason || (disabled ? `Достигнут лимит ${MAX_DEPLOYMENT_LOG_SOURCES} источников` : '')}>
										<input
											type="checkbox"
											checked={isSelected}
											{disabled}
											onchange={() => toggleCandidate(candidate)}
										/>
										<span class="dep-candidate-name">
											{candidate.podName}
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
												текущий поток недоступен
											</span>
										{/if}
										{#if candidate.previousLogPath}
											<a
												class="detail-sub-link dep-candidate-link"
												href={candidate.previousLogPath}
												title={candidate.previousLogReason || 'Открыть предыдущие логи контейнера'}
											>
												Предыдущие логи
											</a>
										{/if}
										{#if candidate.eventsPath}
											<a class="detail-sub-link dep-candidate-link" href={candidate.eventsPath}>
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
				placeholder="Фильтр по тексту, Pod или контейнеру..."
				aria-label="Поиск по объединённым логам"
				value={filterQuery}
				oninput={handleSearchInput}
			/>
			{#if filterQuery}
				<button
					type="button"
					class="btn-ghost"
					aria-label="Очистить фильтр"
					title="Очистить фильтр"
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
			title={isPaused ? 'Возобновить отображение' : 'Приостановить отображение'}
			aria-label={isPaused ? 'Возобновить отображение' : 'Приостановить отображение'}
		>
			{#if isPaused}
				<Play size={13} />
			{:else}
				<Pause size={13} />
			{/if}
		</button>

		{#if isPaused}
			<span class="pause-pill">PAUSED</span>
		{/if}

		<div class="log-settings-control" bind:this={settingsControlElem}>
			<button
				type="button"
				bind:this={settingsBtnElem}
				class="tool-icon-btn"
				class:active={settingsOpen}
				onclick={() => (settingsOpen = !settingsOpen)}
				title="Настройки отображения логов"
				aria-label="Настройки отображения логов"
				aria-haspopup="true"
				aria-expanded={settingsOpen}
			>
				<SettingsIcon size={14} />
			</button>

			{#if settingsOpen}
				<div class="settings-popover open">
					<label class="pop-item">
						<input type="checkbox" bind:checked={isWrap} />
						<span>Перенос строк (Wrap)</span>
					</label>
					<label class="pop-item">
						<input
							type="checkbox"
							bind:checked={showTimestamps}
							onchange={refreshVisibleLines}
						/>
						<span>Время (Timestamp)</span>
					</label>
					<div class="pop-divider"></div>
					<button type="button" class="pop-action-btn" onclick={handleClear}>
						Очистить буфер
					</button>
				</div>
			{/if}
		</div>

		<span class="log-meta-tag" title="Локальный кольцевой буфер ограничен 2000 строками и 2 МиБ">
			{lineCount} строк · {formatBytes(totalBytes)}
		</span>
		<span class="log-meta-tag dep-order-note" title="Строки разных источников добавляются в порядке получения по WebSocket; время берётся из RFC3339-метки Kubernetes, если она присутствует.">
			Порядок получения
		</span>
		<span
			class="log-meta-tag log-status-tag"
			class:status-error={failingSources.length > 0 && activeStreamingCount === 0}
			class:status-warn={wsReconnecting || isPaused || (failingSources.length > 0 && activeStreamingCount > 0)}
		>
			{#if wsReconnecting}
				Переподключение WS…
			{:else if isPaused}
				Пауза ({activeStreamingCount} поток.)
			{:else if activeStreamingCount > 0}
				Активно потоков: {activeStreamingCount}
			{:else if activeSources.length > 0}
				Потоки остановлены
			{:else}
				Выберите источники
			{/if}
		</span>
	</div>

	<!-- Notices for reconnect, partial failure, local eviction, upstream gaps -->
	{#if wsReconnecting}
		<div class="log-inline-notice log-inline-notice-warn" role="status">
			Соединение WebSocket потеряно — выполняется переподключение (возобновление с tailLines=0 и проверкой UID Pod).
		</div>
	{:else if reconnectedSourcesCount > 0}
		<div class="log-inline-notice log-inline-notice-warn" role="status">
			Соединение WebSocket восстанавливалось (tailLines=0): за время разрыва возможен пропуск строк по {reconnectedSourcesCount} источникам.
		</div>
	{/if}

	{#if reconcileNotice}
		<div class="log-inline-notice log-inline-notice-warn" role="status">
			{reconcileNotice}
		</div>
	{/if}

	{#each failingSources as failed (failed.key)}
		<div class="log-inline-notice log-inline-notice-error" role="alert">
			<div style="display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap;">
				<div style="display:flex; align-items:center; gap:8px;">
					<AlertTriangle size={14} style="flex-shrink:0;" />
					<span>
						<strong>{failed.podName} / {failed.container}</strong>: {failed.errorMessage || 'Ошибка потока'}
						{#if activeStreamingCount > 0}
							· остальные источники продолжают работу.
						{/if}
					</span>
				</div>
				<button type="button" class="hdr-btn" onclick={() => removeSource(failed.key)}>
					Убрать источник
				</button>
			</div>
		</div>
	{/each}

	{#if evictedCount > 0 || totalUpstreamDropped > 0}
		<div class="log-inline-notice log-inline-notice-info" role="status">
			{#if evictedCount > 0}
				<span>Локальное вытеснение: удалено {evictedCount} старых строк (буфер 2000 строк / 2 МиБ).</span>
			{/if}
			{#if evictedCount > 0 && totalUpstreamDropped > 0}
				<span> · </span>
			{/if}
			{#if totalUpstreamDropped > 0}
				<span>Upstream-пропуски: {totalUpstreamDropped} строк.</span>
			{/if}
		</div>
	{/if}

	<!-- Viewport -->
	{#if visibleLines.length === 0}
		<div class="log-panel-state" role="status">
			{#if activeSources.length === 0}
				Выберите от 1 до {MAX_DEPLOYMENT_LOG_SOURCES} доступных источников Pod + контейнер выше, чтобы запустить объединённый live-поток.
			{:else if filterQuery}
				Нет строк, соответствующих фильтру «{filterQuery}».
			{:else if failingSources.length > 0 && activeStreamingCount === 0}
				Выбранные потоки завершились с ошибкой.
			{:else}
				Ожидание строк от выбранных источников…
			{/if}
		</div>
	{:else}
		<div class="logs-header-cols">
			{#if showTimestamps}
				<div class="col-time-head">Время</div>
			{/if}
			<div class="col-dep-src-head">Pod / Контейнер</div>
			<div class="col-msg-head">Сообщение</div>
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
							title={entry.source ? `${entry.source.podName} (${entry.source.podUid}) / ${entry.source.container}` : 'Буфер'}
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
								<span class="log-detail-key">Timestamp:</span>
								<span class="log-detail-val">{entry.timestamp || '—'}</span>
							</div>
							{#if entry.source}
								<div class="log-detail-line">
									<span class="log-detail-key">Pod:</span>
									<span class="log-detail-val">{entry.source.podName} (UID: {entry.source.podUid})</span>
								</div>
								<div class="log-detail-line">
									<span class="log-detail-key">Container:</span>
									<span class="log-detail-val">{entry.source.container}</span>
								</div>
							{/if}
							<div class="log-detail-line">
								<span class="log-detail-key">Line length:</span>
								<span class="log-detail-val">{entry.raw.length} символов</span>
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
