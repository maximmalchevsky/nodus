<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { currentLogAvailability } from '../../resources/podDiagnostics';
	import { type LogEntry } from '../../api/logBuffer';
	import { acquirePodLogStream, type PodLogStreamHandle } from '../../stores/logStreams';
	import { localeStore, pluralizeLocale, tr } from '../../i18n';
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
	let loc = $derived($localeStore);

	let streamHandle: PodLogStreamHandle | null = null;
	let latestEntries: LogEntry[] = [];
	let totalBufferCount = 0;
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
	let logAvailability = $derived(currentLogAvailability(pod, selectedContainer, loc));
	let containerReady = $derived(logAvailability.available);
	let containerNotReadyReason = $derived(logAvailability.available ? null : logAvailability.reason);

	function refreshVisibleLines() {
		const source = isPaused && pausedSnapshot !== null ? pausedSnapshot : latestEntries;
		if (!filterQuery || filterQuery.trim() === '') {
			visibleLines = source;
		} else {
			const q = filterQuery.toLowerCase();
			visibleLines = source.filter((e) => e.raw.toLowerCase().includes(q));
		}

		lineCount = isPaused && pausedSnapshot !== null ? pausedSnapshot.length : totalBufferCount;

		// Clean up trimmed expanded IDs (only when evicted from the underlying buffer, not when temporarily filtered out)
		if (expandedIDs.size > 0) {
			const bufferIds = new Set(source.map((e) => e.id));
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

	function stopSubscription() {
		if (streamHandle) {
			streamHandle.saveMeta({ isPaused, filterQuery, showTimestamps });
			streamHandle.release();
			streamHandle = null;
		}
	}

	function activateTarget(container: string) {
		stopSubscription();

		latestEntries = [];
		totalBufferCount = 0;
		pausedSnapshot = null;
		isPaused = false;
		isCurrentlyCleared = false;
		subscriptionError = null;
		cacheNotice = null;
		streamFinished = false;

		if (!container || !pod.metadata.name) {
			refreshVisibleLines();
			return;
		}

		const podNamespace = pod.metadata.namespace || 'default';
		const podName = pod.metadata.name;
		const podUid = pod.metadata.uid || '';
		let initializedMeta = false;

		streamHandle = acquirePodLogStream(
			{
				clusterId,
				namespace: podNamespace,
				name: podName,
				uid: podUid,
				container,
				ready: containerReady
			},
			(snap) => {
				latestEntries = snap.entries;
				totalBufferCount = snap.totalCount;
				streamFinished = snap.streamFinished;
				subscriptionError = snap.subscriptionError;
				cacheNotice = snap.cacheNotice;
				isCurrentlyCleared = snap.cleared;
				if (!initializedMeta && snap.restoredMeta) {
					initializedMeta = true;
					isPaused = snap.restoredMeta.isPaused;
					filterQuery = snap.restoredMeta.filterQuery;
					showTimestamps = snap.restoredMeta.showTimestamps;
					pausedSnapshot = isPaused ? [...snap.entries] : null;
				}
				refreshVisibleLines();
			}
		);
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
			pausedSnapshot = null;
			isPaused = false;
		} else {
			pausedSnapshot = [...latestEntries];
			isPaused = true;
		}
		streamHandle?.saveMeta({ isPaused, filterQuery, showTimestamps });
		refreshVisibleLines();
	}

	function handleClear() {
		latestEntries = [];
		totalBufferCount = 0;
		pausedSnapshot = isPaused ? [] : null;
		visibleLines = [];
		lineCount = 0;
		expandedIDs = new Set();
		isCurrentlyCleared = true;
		settingsOpen = false;
		streamHandle?.clear({ isPaused, filterQuery, showTimestamps });
	}

	function handleSearchInput(e: Event) {
		const target = e.target as HTMLInputElement;
		filterQuery = target.value;
		streamHandle?.saveMeta({ isPaused, filterQuery, showTimestamps });
		refreshVisibleLines();
	}

	$effect(() => {
		const meta = { isPaused, filterQuery, showTimestamps };
		streamHandle?.saveMeta(meta);
	});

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
		if (!selectedContainer || !containerReady) return tr(loc, 'Поток недоступен', 'Stream unavailable');
		if (subscriptionError) return tr(loc, 'Ошибка соединения', 'Connection error');
		if (streamFinished) return tr(loc, 'Поток завершён (EOF)', 'Stream ended (EOF)');
		if (isPaused) return tr(loc, 'Отображение на паузе', 'Paused');
		return tr(loc, 'Поток активен', 'Streaming');
	});

	let statusTone = $derived.by<'error' | 'warn' | 'muted'>(() => {
		if (subscriptionError) return 'error';
		if (!selectedContainer || !containerReady || isPaused) return 'warn';
		return 'muted';
	});

	onDestroy(() => {
		stopSubscription();
	});
</script>

<div class="log-tab-shell" style="display:flex; flex-direction:column; flex:1; height:100%; min-height:0; overflow:hidden;">
	<!-- RAILWAY LOG TOOLBAR -->
	<div class="railway-log-toolbar">
		<!-- Single Container Select -->
		{#if containers.length > 0}
			<select
				class="log-container-picker"
				value={selectedContainer}
				onchange={handleContainerSelect}
				aria-label={tr(loc, 'Выбор контейнера', 'Select container')}
				title={tr(loc, 'Контейнер', 'Container')}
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
				placeholder={tr(loc, 'Фильтр сообщений логов...', 'Filter log messages...')}
				aria-label={tr(loc, 'Поиск по логам', 'Search logs')}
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

		<!-- Pause / Resume button -->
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

		<!-- Settings button & popover -->
		<div class="log-settings-control" bind:this={settingsControlElem}>
			<button
				type="button"
				bind:this={settingsBtnElem}
				class="tool-icon-btn"
				class:active={settingsOpen}
				onclick={() => (settingsOpen = !settingsOpen)}
				title={tr(loc, 'Настройки логов', 'Log settings')}
				aria-label={tr(loc, 'Настройки логов', 'Log settings')}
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
					<label class="pop-item">
						<input
							type="checkbox"
							bind:checked={showContainerCol}
						/>
						<span>{tr(loc, 'Колонка контейнера', 'Container column')}</span>
					</label>
					<div class="pop-divider"></div>
					<button type="button" class="pop-action-btn" onclick={handleClear}>
						{tr(loc, 'Очистить буфер', 'Clear buffer')}
					</button>
				</div>
			{/if}
		</div>

		<!-- Status & Counts -->
		<span class="log-meta-tag">{lineCount} {pluralizeLocale(loc, lineCount, ['строка', 'строки', 'строк'], ['line', 'lines'])}</span>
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
				{tr(loc, `Нет строк, соответствующих фильтру «${filterQuery}».`, `No lines match filter "${filterQuery}".`)}
			{:else if subscriptionError}
				{tr(loc, 'Не удалось загрузить поток логов.', 'Failed to load log stream.')}
			{:else}
				{tr(loc, 'Логи контейнера пока отсутствуют. Ожидание вывода…', 'No container logs yet. Waiting for output…')}
			{/if}
		</div>
	{:else}
		<!-- Column headers -->
		<div class="logs-header-cols">
			{#if showTimestamps}
				<div class="col-time-head">{tr(loc, 'Время', 'Time')}</div>
			{/if}
			{#if showContainerCol}
				<div class="col-cont-head">{tr(loc, 'Контейнер', 'Container')}</div>
			{/if}
			<div class="col-msg-head">{tr(loc, 'Сообщение', 'Message')}</div>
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
								<span class="log-detail-key">{tr(loc, 'Время', 'Time')}:</span>
								<span class="log-detail-val">{entry.timestamp || '—'}</span>
							</div>
							<div class="log-detail-line">
								<span class="log-detail-key">Pod:</span>
								<span class="log-detail-val">{pod.metadata.name} ({pod.metadata.namespace || 'default'})</span>
							</div>
							<div class="log-detail-line">
								<span class="log-detail-key">{tr(loc, 'Контейнер', 'Container')}:</span>
								<span class="log-detail-val">{selectedContainer}</span>
							</div>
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
