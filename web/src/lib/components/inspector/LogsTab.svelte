<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { currentLogAvailability } from '../../resources/podDiagnostics';
	import { getSharedWebSocket } from '../../api/websocket';
	import { BoundedLogBuffer, logLRUCache, type LogEntry } from '../../api/logBuffer';
	import {
		Search,
		Pause,
		Play,
		Settings as SettingsIcon,
		X,
		AlertTriangle
	} from '@lucide/svelte';

	interface Props {
		clusterId: string;
		pod: RawResource;
		initialContainer?: string;
		onContainerChange?: (c: string) => void;
	}

	let { clusterId, pod, initialContainer, onContainerChange }: Props = $props();

	let buffer = new BoundedLogBuffer();
	let visibleLines = $state<LogEntry[]>([]);
	let viewportElem: HTMLDivElement | null = $state(null);
	let follow = $state(true);
	let isPaused = $state(false);
	let showTimestamps = $state(true);
	let showContainerCol = $state(true);
	let isWrap = $state(true);
	let filterQuery = $state('');

	// Bounded expanded row IDs set
	let expandedIDs = $state<Set<number>>(new Set());
	const MAX_EXPANDED_IDS = 100;

	// Settings popover
	let settingsOpen = $state(false);
	let settingsControlElem: HTMLDivElement | null = $state(null);
	let settingsBtnElem: HTMLButtonElement | null = $state(null);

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

	// Reactive counters and status
	let lineCount = $state(0);
	let streamFinished = $state(false);
	let wsSubId: string | null = null;
	let subscriptionError = $state<string | null>(null);
	let cacheNotice = $state<string | null>(null);
	let isCurrentlyCleared = $state(false);

	// Frozen snapshot when paused
	let pausedSnapshot: LogEntry[] | null = null;

	// Extract available containers from pod spec
	let spec = $derived((pod.spec as Record<string, any>) || {});
	let containers = $derived.by<string[]>(() => {
		const list: string[] = [];
		if (Array.isArray(spec.containers)) {
			for (const c of spec.containers) {
				if (c.name) list.push(c.name);
			}
		}
		if (Array.isArray(spec.initContainers)) {
			for (const c of spec.initContainers) {
				if (c.name) list.push(c.name);
			}
		}
		return list;
	});

	let selectedContainer = $state<string>('');

	// URL navigation can change the requested container without remounting this view.
	// Do not track local selection here: a user change must survive until goto updates the URL.
	$effect(() => {
		const current = untrack(() => selectedContainer);
		if (initialContainer && containers.includes(initialContainer)) {
			selectedContainer = initialContainer;
		} else if (!containers.includes(current)) {
			selectedContainer = containers[0] || '';
		}
	});

	// Availability belongs to the selected regular/init container, not the Pod phase.
	let logAvailability = $derived(currentLogAvailability(pod, selectedContainer));
	let containerReady = $derived(logAvailability.available);
	let containerNotReadyReason = $derived(logAvailability.available ? null : logAvailability.reason);

	function refreshVisibleLines() {
		buffer.filterQuery = filterQuery;
		buffer.showTimestamps = showTimestamps;

		if (isPaused && pausedSnapshot !== null) {
			if (!filterQuery || filterQuery.trim() === '') {
				visibleLines = pausedSnapshot;
			} else {
				const q = filterQuery.toLowerCase();
				visibleLines = pausedSnapshot.filter((e) => e.raw.toLowerCase().includes(q));
			}
		} else {
			visibleLines = buffer.getVisibleEntries();
		}

		lineCount = isPaused && pausedSnapshot !== null ? pausedSnapshot.length : buffer.totalCount;

		// Clean up trimmed expanded IDs (only when evicted from the underlying buffer, not when temporarily filtered out)
		if (expandedIDs.size > 0) {
			const allBufferEntries = isPaused && pausedSnapshot !== null ? pausedSnapshot : buffer.snapshot();
			const bufferIds = new Set(allBufferEntries.map((e) => e.id));
			const nextExpanded = new Set<number>();
			for (const id of expandedIDs) {
				if (bufferIds.has(id)) {
					nextExpanded.add(id);
				}
			}
			expandedIDs = nextExpanded;
		}

		// Do not auto-scroll if user has expanded inline rows or scrolled up
		if (follow && !isPaused && expandedIDs.size === 0) {
			scrollToBottom();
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
		const atBottom =
			viewportElem.scrollHeight - viewportElem.scrollTop - viewportElem.clientHeight < 30;
		follow = atBottom;
	}

	let activeTargetKey = '';

	function cacheTarget(targetKey: string) {
		if (!targetKey) return;
		const parts = targetKey.split(':');
		if (parts.length === 5) {
			const [cId, ns, name, uid, container] = parts;
			const snapshotToSave = isPaused && pausedSnapshot !== null ? pausedSnapshot : buffer.snapshot();
			logLRUCache.set(
				cId,
				ns,
				name,
				uid,
				container,
				snapshotToSave,
				isCurrentlyCleared,
				{
					isPaused,
					filterQuery,
					showTimestamps
				}
			);
		}
	}

	function activateTarget(container: string) {
		if (activeTargetKey) {
			cacheTarget(activeTargetKey);
		}
		stopSubscription();

		subscriptionError = null;
		cacheNotice = null;
		streamFinished = false;

		if (!container || !pod.metadata.name) return;

		const podNamespace = pod.metadata.namespace || 'default';
		const podName = pod.metadata.name;
		const podUid = pod.metadata.uid || '';
		activeTargetKey = `${clusterId}:${podNamespace}:${podName}:${podUid}:${container}`;

		// Check LRU cache by pod UID and container
		const cached = logLRUCache.get(clusterId, podNamespace, podName, podUid, container);
		let tailLines = 200;

		if (cached) {
			isPaused = cached.isPaused;
			filterQuery = cached.filterQuery;
			showTimestamps = cached.showTimestamps;
			isCurrentlyCleared = cached.cleared;

			if (isPaused) {
				pausedSnapshot = [...cached.entries];
			} else {
				pausedSnapshot = null;
			}

			buffer.restore(cached.entries, {
				isPaused,
				filterQuery,
				showTimestamps
			});

			tailLines = 0; // tail 0 on cache return
			if (cached.cleared) {
				cacheNotice = 'Буфер был очищен пользователем. Чтение возобновлено с новых строк.';
			} else if (cached.entries.length > 0) {
				cacheNotice = 'Отображаются кэшированные строки. Во время отсутствия чтение логов было приостановлено.';
			}
			refreshVisibleLines();
		} else {
			buffer.clear();
			pausedSnapshot = null;
			isCurrentlyCleared = false;
			isPaused = false;
			refreshVisibleLines();
		}

		// Container Ready Guard
		if (!containerReady) {
			return;
		}

		const ws = getSharedWebSocket();
		wsSubId = ws.subscribeLogs({
			clusterId,
			namespace: podNamespace,
			name: podName,
			uid: podUid,
			container,
			follow: true,
			tailLines,
			timestamps: true,
			onLines: (payload) => {
				subscriptionError = null;
				buffer.addLines(payload.lines);
				refreshVisibleLines();
			},
			onGap: (payload) => {
				buffer.addGap(payload.droppedLines, payload.reason);
				refreshVisibleLines();
			},
			onEnd: () => {
				streamFinished = true;
			},
			onError: (err: any) => {
				subscriptionError = err?.message || 'Ошибка потока логов';
			}
		});
	}

	function stopSubscription() {
		if (wsSubId) {
			const ws = getSharedWebSocket();
			ws.unsubscribe(wsSubId);
			wsSubId = null;
		}
	}

	// Target Identity Guard:
	// Only changes in clusterId, namespace, pod name, pod UID, selectedContainer, or containerReady
	// will trigger target reload. Other metadata updates on the same Pod do NOT resubscribe!
	let lastTargetIdentity = '';

	$effect(() => {
		const currentIdentity = `${clusterId}:${pod.metadata?.namespace || 'default'}:${pod.metadata?.name || ''}:${pod.metadata?.uid || ''}:${selectedContainer}:${containerReady}`;

		if (currentIdentity !== lastTargetIdentity) {
			lastTargetIdentity = currentIdentity;
			untrack(() => {
				if (selectedContainer) {
					activateTarget(selectedContainer);
				}
			});
		}
	});

	function handleContainerSelect(e: Event) {
		const target = e.target as HTMLSelectElement;
		const newC = target.value;
		selectedContainer = newC;
		onContainerChange?.(newC);
	}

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
		visibleLines = [];
		lineCount = 0;
		expandedIDs = new Set();
		isCurrentlyCleared = true;
		settingsOpen = false;

		const podNamespace = pod.metadata.namespace || 'default';
		const podName = pod.metadata.name || '';
		const podUid = pod.metadata.uid || '';
		if (selectedContainer) {
			logLRUCache.markCleared(clusterId, podNamespace, podName, podUid, selectedContainer, {
				isPaused,
				filterQuery,
				showTimestamps
			});
		}
	}

	function handleSearchInput(e: Event) {
		const target = e.target as HTMLInputElement;
		filterQuery = target.value;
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
		if (!ts) return '';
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

	let statusText = $derived.by(() => {
		if (!selectedContainer || !containerReady) return 'Поток недоступен';
		if (subscriptionError) return 'Ошибка соединения';
		if (streamFinished) return 'Поток завершён (EOF)';
		if (isPaused) return 'Отображение на паузе';
		return 'Поток активен';
	});

	let statusTone = $derived.by<'error' | 'warn' | 'muted'>(() => {
		if (subscriptionError) return 'error';
		if (!selectedContainer || !containerReady || isPaused) return 'warn';
		return 'muted';
	});

	onDestroy(() => {
		if (activeTargetKey) {
			cacheTarget(activeTargetKey);
		}
		stopSubscription();
	});
</script>

<div style="display:flex; flex-direction:column; flex:1; height:100%; min-height:0; overflow:hidden;">
	<!-- RAILWAY LOG TOOLBAR -->
	<div class="railway-log-toolbar">
		<!-- Single Container Select -->
		{#if containers.length > 0}
			<select
				class="log-container-picker"
				value={selectedContainer}
				onchange={handleContainerSelect}
				aria-label="Выбор контейнера"
				title="Контейнер"
			>
				{#each containers as c}
					<option value={c}>{c}</option>
				{/each}
			</select>
		{/if}

		<!-- Filter search input -->
		<div class="filter-logs-input-wrap">
			<Search size={14} style="color:var(--text-muted); margin-right:6px; flex-shrink:0;" />
			<input
				type="search"
				placeholder="Фильтр сообщений логов..."
				aria-label="Поиск по логам"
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

		<!-- Pause / Resume button -->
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

		<!-- Settings button & popover -->
		<div class="log-settings-control" bind:this={settingsControlElem}>
			<button
				type="button"
				bind:this={settingsBtnElem}
				class="tool-icon-btn"
				class:active={settingsOpen}
				onclick={() => (settingsOpen = !settingsOpen)}
				title="Настройки логов"
				aria-label="Настройки логов"
				aria-haspopup="true"
				aria-expanded={settingsOpen}
			>
				<SettingsIcon size={14} />
			</button>

			{#if settingsOpen}
				<div class="settings-popover open">
					<label class="pop-item">
						<input
							type="checkbox"
							bind:checked={isWrap}
						/>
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
					<label class="pop-item">
						<input
							type="checkbox"
							bind:checked={showContainerCol}
						/>
						<span>Колонка контейнера</span>
					</label>
					<div class="pop-divider"></div>
					<button type="button" class="pop-action-btn" onclick={handleClear}>
						Очистить буфер
					</button>
				</div>
			{/if}
		</div>

		<!-- Status & Counts -->
		<span class="log-meta-tag">{lineCount} строк</span>
		<span
			class="log-meta-tag log-status-tag"
			class:status-error={statusTone === 'error'}
			class:status-warn={statusTone === 'warn'}
		>
			{statusText}
		</span>
	</div>

	<!-- Notices -->
	{#if subscriptionError}
		<div class="log-inline-notice log-inline-notice-error" role="alert">
			<div style="display:flex; align-items:center; gap:8px;">
				<AlertTriangle size={14} style="flex-shrink:0;" />
				<span>{subscriptionError}</span>
			</div>
		</div>
	{/if}

	{#if cacheNotice}
		<div class="log-inline-notice log-inline-notice-info" role="status">
			{cacheNotice}
		</div>
	{/if}

	{#if containerNotReadyReason && visibleLines.length > 0}
		<div class="log-inline-notice log-inline-notice-warn" role="status">
			{containerNotReadyReason}
		</div>
	{/if}

	{#if visibleLines.length === 0}
		<div
			class="log-panel-state"
			class:log-panel-state-warn={Boolean(containerNotReadyReason)}
			role="status"
		>
			{#if containerNotReadyReason}
				{containerNotReadyReason}
			{:else if filterQuery}
				Нет строк, соответствующих фильтру «{filterQuery}».
			{:else if subscriptionError}
				Не удалось загрузить поток логов.
			{:else}
				Логи контейнера пока отсутствуют. Ожидание вывода…
			{/if}
		</div>
	{:else}
		<!-- Column headers -->
		<div class="logs-header-cols">
			{#if showTimestamps}
				<div class="col-time-head">Время</div>
			{/if}
			{#if showContainerCol}
				<div class="col-cont-head">Контейнер</div>
			{/if}
			<div class="col-msg-head">Сообщение</div>
		</div>

		<!-- Log lines viewport -->
		<div
			class="logs-viewport"
			class:nowrap={!isWrap}
			bind:this={viewportElem}
			onscroll={handleScroll}
		>
			{#each visibleLines as entry (entry.id)}
				{@const isExpanded = expandedIDs.has(entry.id)}
				<div
					class="log-row-railway"
					class:expanded={isExpanded}
				>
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
						{#if showContainerCol}
							<span class="col-cont" title={selectedContainer}>{selectedContainer}</span>
						{/if}
						<span class="col-msg">
							{#if entry.isGap}
								<span class="col-msg-gap">{entry.text}</span>
							{:else if filterQuery && filterQuery.trim() !== ''}
								{@const q = filterQuery.toLowerCase()}
								{@const idx = entry.text.toLowerCase().indexOf(q)}
								{#if idx >= 0}
									{entry.text.slice(0, idx)}<mark>{entry.text.slice(idx, idx + filterQuery.length)}</mark>{entry.text.slice(idx + filterQuery.length)}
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
							<div class="log-detail-line">
								<span class="log-detail-key">Pod:</span>
								<span class="log-detail-val">{pod.metadata.name} ({pod.metadata.namespace || 'default'})</span>
							</div>
							<div class="log-detail-line">
								<span class="log-detail-key">Container:</span>
								<span class="log-detail-val">{selectedContainer}</span>
							</div>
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
