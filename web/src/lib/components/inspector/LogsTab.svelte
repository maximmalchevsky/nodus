<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import type { RawResource } from '../../api/types';
	import { currentLogAvailability } from '../../resources/podDiagnostics';
	import { type LogEntry } from '../../api/logBuffer';
	import { acquirePodLogStream, type PodLogStreamHandle } from '../../stores/logStreams';
	import { lokiEnabled } from '../../stores/features';
	import { localeStore, pluralizeLocale, tr } from '../../i18n';
	import {
		Search,
		Pause,
		Play,
		ChevronDown,
		FileText,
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

	// Settings popover & focus targets
	let settingsOpen = $state(false);
	let settingsControlElem: HTMLDivElement | null = $state(null);
	let settingsBtnElem: HTMLButtonElement | null = $state(null);
	let filterInputElem: HTMLInputElement | null = $state(null);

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

	function clearFilter() {
		filterQuery = '';
		streamHandle?.saveMeta({ isPaused, filterQuery, showTimestamps });
		refreshVisibleLines();
		filterInputElem?.focus();
	}

	function jumpToLatest() {
		follow = true;
		if (!viewportElem) return;
		if (viewportElem.scrollHeight > viewportElem.clientHeight) {
			viewportElem.scrollTop = viewportElem.scrollHeight;
		} else {
			const dockBody = viewportElem.closest('.bottom-dock-body') as HTMLElement | null;
			if (dockBody) {
				dockBody.scrollTop = dockBody.scrollHeight;
			}
		}
	}

	interface HighlightSegment {
		text: string;
		match: boolean;
	}

	const MAX_HIGHLIGHTS_PER_LINE = 128;

	function splitHighlightSegments(
		text: string,
		query: string,
		queryLower: string
	): HighlightSegment[] | null {
		if (!queryLower || !text) return null;

		const textLower = text.toLowerCase();
		const canCaseFoldSlice = textLower.length === text.length && queryLower.length === query.length;
		const haystack = canCaseFoldSlice ? textLower : text;
		const needle = canCaseFoldSlice ? queryLower : query;
		const needleLen = needle.length;
		if (needleLen === 0) return null;

		let idx = haystack.indexOf(needle);
		if (idx === -1) return null;

		const segments: HighlightSegment[] = [];
		let cursor = 0;
		let markCount = 0;

		while (idx !== -1 && markCount < MAX_HIGHLIGHTS_PER_LINE) {
			// Merge contiguous matches into a single <mark> node to avoid DOM bloat.
			const matchStart = idx;
			let matchEnd = idx + needleLen;
			while (haystack.startsWith(needle, matchEnd)) {
				matchEnd += needleLen;
			}

			if (matchStart > cursor) {
				segments.push({ text: text.slice(cursor, matchStart), match: false });
			}
			segments.push({ text: text.slice(matchStart, matchEnd), match: true });
			markCount += 1;
			cursor = matchEnd;
			idx = haystack.indexOf(needle, cursor);
		}

		if (cursor < text.length) {
			segments.push({ text: text.slice(cursor), match: false });
		}

		return segments;
	}

	// Look for an explicit level field or a log prefix, never keywords in the message body.
	function detectLogSeverity(entry: LogEntry): 'error' | 'warn' | 'debug' | null {
		if (entry.isGap || !entry.text) return null;
		const head = entry.text.slice(0, 320);
		const klog = /^([EW])\d{4}\s+\d{2}:\d{2}:\d{2}/.exec(head);
		if (klog) return klog[1] === 'E' ? 'error' : 'warn';
		if (/^Traceback \(most recent call last\):/.test(head)) return 'error';

		const field = /(?:^|[\s{,])["']?(?:level|severity|lvl)["']?\s*[:=]\s*["']?([a-z]+)\b/i.exec(head);
		const prefix = head.replace(/^\[?(?:\d{4}[-/]\d\d[-/]\d\d[T ])?\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?\]?\s+/, '');
		const level = field?.[1] ?? /^(?:\[|\()?\s*([a-z]+)(?=[\]\):\s|]|$)/i.exec(prefix)?.[1];
		switch (level?.toLowerCase()) {
			case 'fatal': case 'panic': case 'emerg': case 'alert':
			case 'critical': case 'crit': case 'error': case 'err':
				return 'error';
			case 'warn': case 'warning': case 'wrn':
				return 'warn';
			case 'debug': case 'dbg': case 'trace':
				return 'debug';
			default:
				return null;
		}
	}

	let hasActiveFilter = $derived(filterQuery.trim() !== '');
	let filterLower = $derived(hasActiveFilter ? filterQuery.toLowerCase() : '');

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

	let lokiHref = $derived.by<string | null>(() => {
		if (!$lokiEnabled || !clusterId || !pod.metadata?.name) return null;
		const params = new URLSearchParams();
		const ns = pod.metadata.namespace?.trim();
		if (ns && ns !== '*' && ns !== '_cluster') {
			params.set('ns', ns);
		}
		params.set('pod', pod.metadata.name);
		if (selectedContainer) {
			params.set('container', selectedContainer);
		}
		return `/c/${encodeURIComponent(clusterId)}/logs?${params.toString()}`;
	});

	onDestroy(() => {
		stopSubscription();
	});
</script>

<div class="log-tab-shell">
	<!-- RAILWAY LOG TOOLBAR -->
	<div class="railway-log-toolbar">
		<div class="log-toolbar-main">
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
				<span class="log-search-icon" aria-hidden="true">
					<Search size={13} />
				</span>
				<input
					bind:this={filterInputElem}
					type="search"
					placeholder={tr(loc, 'Фильтр логов…', 'Filter logs…')}
					aria-label={tr(loc, 'Поиск по логам', 'Search logs')}
					value={filterQuery}
					oninput={handleSearchInput}
					onkeydown={(e) => {
						if (e.key === 'Escape' && filterQuery) {
							e.preventDefault();
							e.stopPropagation();
							clearFilter();
						}
					}}
				/>
				{#if filterQuery}
					<button
						type="button"
						class="btn-ghost"
						aria-label={tr(loc, 'Очистить фильтр', 'Clear filter')}
						title={tr(loc, 'Очистить фильтр', 'Clear filter')}
						onclick={clearFilter}
					>
						<X size={12} aria-hidden="true" />
					</button>
				{/if}
			</div>

			<div class="log-toolbar-actions">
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
						<Play size={13} aria-hidden="true" />
					{:else}
						<Pause size={13} aria-hidden="true" />
					{/if}
				</button>

				<!-- Jump to latest / resume follow -->
				<button
					type="button"
					class="tool-icon-btn"
					class:active={!follow && !isPaused && visibleLines.length > 0}
					disabled={visibleLines.length === 0}
					onclick={jumpToLatest}
					title={follow ? tr(loc, 'Автопрокрутка к новым строкам', 'Following latest lines') : tr(loc, 'Перейти к последним строкам', 'Jump to latest lines')}
					aria-label={tr(loc, 'Перейти к последним строкам', 'Jump to latest lines')}
				>
					<ChevronDown size={14} aria-hidden="true" />
				</button>

				{#if lokiHref}
					<a
						class="tool-icon-btn loki-history-link"
						href={lokiHref}
						title={tr(loc, 'Искать в Loki', 'Search in Loki')}
						aria-label={tr(loc, 'Открыть поиск в Loki для этого Pod', 'Open Loki search for this Pod')}
					>
						<FileText size={13} aria-hidden="true" />
						<span class="loki-link-text">Loki</span>
					</a>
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
						<SettingsIcon size={13} aria-hidden="true" />
					</button>

					{#if settingsOpen}
						<div class="settings-popover open" role="group" aria-label={tr(loc, 'Настройки логов', 'Log settings')}>
							<label class="pop-item">
								<input
									type="checkbox"
									bind:checked={isWrap}
								/>
								<span>{tr(loc, 'Перенос строк', 'Wrap lines')}</span>
							</label>
							<label class="pop-item">
								<input
									type="checkbox"
									bind:checked={showTimestamps}
									onchange={refreshVisibleLines}
								/>
								<span>{tr(loc, 'Время', 'Timestamps')}</span>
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
			</div>
		</div>

		<!-- Status & Counts -->
		<div class="log-toolbar-meta">
			{#if isPaused}
				<span class="pause-pill">{tr(loc, 'ПАУЗА', 'PAUSED')}</span>
			{/if}
			<span class="log-meta-tag log-line-count">
				{#if hasActiveFilter}
					{visibleLines.length}/{lineCount} {pluralizeLocale(loc, lineCount, ['строка', 'строки', 'строк'], ['line', 'lines'])}
				{:else}
					{lineCount} {pluralizeLocale(loc, lineCount, ['строка', 'строки', 'строк'], ['line', 'lines'])}
				{/if}
			</span>
			<span class="log-meta-sep" aria-hidden="true">·</span>
			<span
				class="log-meta-tag log-status-tag"
				class:status-live={statusTone === 'muted' && !streamFinished}
				class:status-eof={statusTone === 'muted' && streamFinished}
				class:status-error={statusTone === 'error'}
				class:status-warn={statusTone === 'warn'}
			>
				{statusText}
			</span>
		</div>
	</div>

	<!-- Notices -->
	{#if subscriptionError}
		<div class="log-inline-notice log-inline-notice-error" role="alert">
			<div style="display:flex; align-items:center; gap:8px;">
				<AlertTriangle size={14} style="flex-shrink:0;" aria-hidden="true" />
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
		<div class="logs-header-cols" class:is-nowrap={!isWrap}>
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
				{@const severity = detectLogSeverity(entry)}
				<div
					class="log-row-railway"
					class:expanded={isExpanded}
					class:is-gap={Boolean(entry.isGap)}
					data-severity={severity ?? undefined}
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
							<span class="col-time" title={entry.timestamp || undefined}>{formatTimestamp(entry.timestamp)}</span>
						{/if}
						{#if showContainerCol}
							<span class="col-cont" title={selectedContainer}>{selectedContainer}</span>
						{/if}
						<span class="col-msg">
							{#if entry.isGap}
								<span class="col-msg-gap">{entry.text}</span>
							{:else if filterLower}
								{@const segments = splitHighlightSegments(entry.text, filterQuery, filterLower)}
								{#if segments}
									{#each segments as seg}{#if seg.match}<mark>{seg.text}</mark>{:else}{seg.text}{/if}{/each}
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

<style>
	.log-tab-shell {
		display: flex;
		flex-direction: column;
		flex: 1;
		width: 100%;
		height: 100%;
		min-width: 0;
		min-height: 0;
		overflow: hidden;
		container-type: inline-size;
		container-name: log-pane;
	}

	/* Toolbar */
	.railway-log-toolbar {
		min-height: 38px;
		padding: 5px 16px;
		gap: 6px 12px;
		flex-wrap: nowrap;
		justify-content: space-between;
		background: var(--bg-sidebar);
		border-bottom: 1px solid var(--border);
	}

	.log-toolbar-main {
		display: flex;
		align-items: center;
		gap: 6px;
		flex: 1 1 auto;
		min-width: 0;
	}

	.log-container-picker {
		height: 26px;
		max-width: 180px;
		min-width: 96px;
		flex: 0 1 auto;
		font-size: 12px;
		padding: 0 22px 0 8px;
	}

	.filter-logs-input-wrap {
		height: 26px;
		flex: 1 1 140px;
		min-width: 120px;
		max-width: 460px;
		padding: 0 6px 0 8px;
		gap: 6px;
	}

	.log-search-icon {
		display: inline-flex;
		align-items: center;
		color: var(--text-muted);
		flex-shrink: 0;
	}

	.filter-logs-input-wrap input {
		height: 100%;
		font-size: 12px;
		color: var(--text-bright);
	}

	.filter-logs-input-wrap input[type='search']::-webkit-search-cancel-button,
	.filter-logs-input-wrap input[type='search']::-webkit-search-decoration {
		-webkit-appearance: none;
		appearance: none;
	}

	.filter-logs-input-wrap .btn-ghost {
		width: 18px;
		height: 18px;
		min-height: 0;
	}

	.log-toolbar-actions {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		flex-shrink: 0;
	}

	.tool-icon-btn {
		width: 26px;
		height: 26px;
		min-height: 0;
	}

	.loki-history-link {
		width: auto;
		padding: 0 7px;
		gap: 4px;
		display: inline-flex;
		align-items: center;
		font-size: 11px;
		text-decoration: none;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.loki-history-link:hover {
		color: var(--text-bright);
	}

	.settings-popover {
		padding: 5px 0;
		width: 220px;
		max-width: calc(100cqi - 24px);
	}

	.pop-item {
		padding: 5px 12px;
		gap: 8px;
		font-size: 12px;
	}

	.pop-action-btn {
		padding: 5px 12px;
		font-size: 12px;
	}

	.log-toolbar-meta {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
		margin-left: auto;
		min-width: 0;
	}

	.pause-pill {
		font-size: 10.5px;
		letter-spacing: 0.04em;
		margin-right: 2px;
	}

	.log-meta-tag {
		font-size: 11.5px;
		color: var(--text-muted);
		line-height: 1.2;
	}

	.log-line-count {
		font-variant-numeric: tabular-nums;
	}

	.log-meta-sep {
		color: var(--text-dim);
		font-size: 11px;
		user-select: none;
	}

	.log-status-tag {
		margin-left: 0;
		display: inline-flex;
		align-items: center;
		gap: 5px;
	}

	.log-status-tag::before {
		content: '';
		width: 5px;
		height: 5px;
		border-radius: 50%;
		flex-shrink: 0;
		background: currentColor;
	}

	.log-status-tag.status-live::before {
		background: var(--status-running);
	}

	.log-status-tag.status-eof::before {
		background: transparent;
		border: 1px solid var(--text-dim);
	}

	/* Notices */
	.log-inline-notice {
		padding: 6px 16px;
		border-left-width: 2px;
	}

	/* Column headers & viewport (always dark via --bg-logs in both themes) */
	.logs-header-cols {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 5px 16px;
		background: var(--bg-logs);
		border-bottom: 1px solid var(--logs-border);
		font-size: 10.5px;
		font-weight: 500;
		letter-spacing: 0.02em;
		color: var(--logs-text-muted);
	}

	.logs-viewport {
		padding: 0 0 12px;
		font-size: 12px;
		line-height: 1.48;
		scrollbar-width: thin;
		scrollbar-color: rgba(255, 255, 255, 0.16) transparent;
	}

	.col-time-head,
	.col-time {
		width: 104px;
		min-width: 104px;
		padding-right: 10px;
		border-right: 1px solid rgba(255, 255, 255, 0.06);
		flex-shrink: 0;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.col-time {
		font-size: 11px;
		font-variant-numeric: tabular-nums;
		color: #9ea3ae;
	}

	.col-cont-head,
	.col-cont {
		width: 112px;
		min-width: 112px;
		padding-right: 10px;
		border-right: 1px solid rgba(255, 255, 255, 0.06);
		flex-shrink: 0;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.col-cont {
		font-size: 11px;
		color: var(--logs-accent);
		opacity: 0.88;
	}

	.col-msg-head {
		flex: 1;
		min-width: 0;
	}

	/* Rows & understated severity cues */
	.log-row-railway {
		padding: 2.5px 16px;
		border-bottom: 1px solid rgba(255, 255, 255, 0.045);
		transition: background-color 0.08s ease;
	}

	.log-row-railway:last-child {
		border-bottom-color: transparent;
	}

	.logs-viewport.nowrap .log-row-railway {
		min-width: 100%;
		width: max-content;
	}

	.log-row-railway:hover {
		background: rgba(255, 255, 255, 0.035);
	}

	.log-row-railway.expanded {
		background: rgba(255, 255, 255, 0.03);
	}

	.log-row-railway.is-gap {
		box-shadow: inset 2px 0 0 rgba(227, 179, 65, 0.48);
		background: rgba(227, 179, 65, 0.03);
	}

	.log-row-railway[data-severity='error'] {
		box-shadow: inset 2px 0 0 var(--logs-error);
		background: rgba(248, 165, 173, 0.055);
	}

	.log-row-railway[data-severity='error']:hover {
		background: rgba(248, 165, 173, 0.095);
	}

	.log-row-railway[data-severity='warn'] {
		box-shadow: inset 2px 0 0 var(--logs-warn);
		background: rgba(227, 179, 65, 0.045);
	}

	.log-row-railway[data-severity='warn']:hover {
		background: rgba(227, 179, 65, 0.085);
	}

	.log-row-main {
		gap: 10px;
		align-items: baseline;
		border-radius: 2px;
	}

	.log-row-main:focus-visible {
		outline: 2px solid var(--logs-accent);
		outline-offset: -2px;
		background: rgba(255, 255, 255, 0.05);
	}

	.col-msg {
		color: #ededf0;
		font-variant-ligatures: none;
	}

	.log-row-railway[data-severity='error'] .col-msg {
		color: #f6e7e9;
	}

	.log-row-railway[data-severity='warn'] .col-msg {
		color: #f5efd9;
	}

	.log-row-railway[data-severity='debug'] .col-msg {
		color: #a1a6b0;
	}

	.col-msg mark {
		background: rgba(227, 179, 65, 0.32);
		color: #ffffff;
		border-radius: 2px;
		padding: 0;
	}

	/* Expanded row metadata */
	.log-inline-details {
		margin: 4px 0 2px;
		padding: 6px 12px;
		background: rgba(255, 255, 255, 0.025);
		border-top: 1px solid rgba(255, 255, 255, 0.06);
		border-left: 2px solid var(--logs-accent);
		font-size: 11.5px;
		gap: 3px;
	}

	.logs-viewport.nowrap .log-inline-details {
		position: sticky;
		left: 16px;
		max-width: calc(100cqi - 32px);
	}

	.log-detail-key {
		width: 104px;
		color: var(--logs-text-muted);
	}

	.log-detail-val {
		color: #ededf0;
		font-variant-numeric: tabular-nums;
	}

	/* Pane-width responsive adaptation (split inspector & bottom panel) */
	@container log-pane (max-width: 760px) {
		.railway-log-toolbar {
			flex-wrap: wrap;
			padding: 6px 14px;
			gap: 6px 8px;
		}

		.log-toolbar-main {
			flex: 1 1 100%;
		}

		.filter-logs-input-wrap {
			max-width: none;
		}

		.log-toolbar-meta {
			flex: 1 1 100%;
			margin-left: 0;
			flex-wrap: wrap;
			gap: 2px 6px;
		}
	}

	@container log-pane (max-width: 680px) {
		.logs-header-cols {
			padding: 5px 12px;
			gap: 8px;
		}

		.log-row-railway {
			padding: 2.5px 12px;
		}

		.log-row-main {
			gap: 8px;
		}

		.log-inline-notice {
			padding: 6px 12px;
		}

		.col-time-head,
		.col-time {
			width: 94px;
			min-width: 94px;
			padding-right: 8px;
			font-size: 10.5px;
		}

		.col-cont-head,
		.col-cont {
			width: 84px;
			min-width: 84px;
			padding-right: 8px;
			font-size: 10.5px;
		}

		.logs-viewport.nowrap .log-inline-details {
			left: 12px;
			max-width: calc(100cqi - 24px);
		}
	}

	@container log-pane (max-width: 520px) {
		.railway-log-toolbar {
			padding: 6px 12px;
		}

		.log-toolbar-main {
			flex-wrap: wrap;
			gap: 6px;
		}

		.log-container-picker {
			flex: 1 0 100%;
			width: 100%;
			max-width: 100%;
		}

		.filter-logs-input-wrap {
			flex: 1 1 120px;
			min-width: 0;
			max-width: none;
		}

		.log-settings-control {
			position: static;
		}

		.railway-log-toolbar .settings-popover {
			top: calc(100% + 4px);
			right: 12px;
			left: auto;
			width: 220px;
			max-width: calc(100% - 24px);
		}
	}

	@container log-pane (max-width: 480px) {
		.logs-header-cols:not(.is-nowrap) {
			display: none;
		}

		.logs-viewport:not(.nowrap) .log-row-railway {
			padding: 5px 12px;
		}

		.logs-viewport:not(.nowrap) .log-row-main {
			flex-wrap: wrap;
			gap: 2px 10px;
		}

		.logs-viewport:not(.nowrap) .col-time,
		.logs-viewport:not(.nowrap) .col-cont {
			width: auto;
			min-width: 0;
			max-width: 100%;
			padding-right: 0;
			border-right: 0;
			font-size: 10.5px;
		}

		.logs-viewport:not(.nowrap) .col-time:empty {
			display: none;
		}

		.logs-viewport:not(.nowrap) .col-msg {
			flex: 1 0 100%;
		}
	}

	@container log-pane (max-width: 360px) {
		.railway-log-toolbar .settings-popover {
			left: 12px;
			right: 12px;
			width: auto;
			max-width: none;
		}
	}

	/* Mobile touch targets aligned with global 768px breakpoint */
	@media (max-width: 768px) {
		.railway-log-toolbar {
			padding: 8px 12px;
			flex-wrap: wrap;
		}

		.log-toolbar-main {
			flex: 1 1 100%;
			flex-wrap: wrap;
			gap: 6px;
		}

		.log-container-picker {
			flex: 1 0 100%;
			width: 100%;
			max-width: 100%;
			height: 40px;
		}

		.filter-logs-input-wrap {
			order: 0;
			flex: 1 1 120px;
			min-width: 0;
			max-width: none;
			height: 40px;
		}

		.filter-logs-input-wrap .btn-ghost {
			width: 28px;
			height: 28px;
			min-height: 0;
		}

		.tool-icon-btn {
			width: 40px;
			height: 40px;
		}

		.log-settings-control {
			position: static;
		}

		.railway-log-toolbar .settings-popover {
			top: calc(100% + 4px);
			left: 12px;
			right: 12px;
			width: auto;
			max-width: none;
		}

		.log-toolbar-meta {
			flex: 1 1 100%;
			margin-left: 0;
			flex-wrap: wrap;
		}
	}

	@media (prefers-reduced-motion: reduce) {
		.log-row-railway {
			transition: none;
		}
	}
</style>
