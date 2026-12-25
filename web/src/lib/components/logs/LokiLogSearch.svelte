<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { get } from 'svelte/store';
	import { AlertTriangle, Check, Copy, Search, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		isValidContainerName,
		isValidNamespace,
		isValidPodName,
		LOKI_LIMITS,
		LOKI_RANGES,
		LOKI_TEXT_MAX_BYTES,
		lokiErrorMessage,
		searchLokiLogs,
		splitLiteralMatches,
		utf8ByteLength,
		validateLokiSearchInput,
		type LokiLimit,
		type LokiRange,
		type LokiSearchResult
	} from '$lib/api/loki';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '$lib/stores/clusters';
	import { capabilitiesLoaded, lokiEnabled } from '$lib/stores/features';
	import { localeStore, tr } from '$lib/i18n';

	interface Props {
		clusterId: string;
		initialNamespace?: string;
		initialPod?: string;
		initialContainer?: string;
	}

	let {
		clusterId,
		initialNamespace = '',
		initialPod = '',
		initialContainer = ''
	}: Props = $props();
	let loc = $derived($localeStore);

	const cleanNs = (raw: string) => {
		const trimmed = raw.trim();
		return isValidNamespace(trimmed) ? trimmed : '';
	};
	const cleanPod = (raw: string, ns: string) => {
		if (!ns) return '';
		const trimmed = raw.trim();
		return isValidPodName(trimmed) ? trimmed : '';
	};
	const cleanContainer = (raw: string, ns: string) => {
		if (!ns) return '';
		const trimmed = raw.trim();
		return isValidContainerName(trimmed) ? trimmed : '';
	};

	let startNs = untrack(() => cleanNs(initialNamespace));
	let startPod = untrack(() => cleanPod(initialPod, startNs));
	let startContainer = untrack(() => cleanContainer(initialContainer, startNs));

	let namespace = $state(startNs);
	let pod = $state(startPod);
	let container = $state(startContainer);
	let text = $state('');
	let range = $state<LokiRange>('1h');
	let limit = $state<LokiLimit>(200);
	let wrapLines = $state(true);

	let loading = $state(false);
	let validationError = $state('');
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(validationError || (rawError ? lokiErrorMessage(rawError, loc) : ''));
	let result = $state<LokiSearchResult | null>(null);
	let appliedText = $state('');
	let copiedKey = $state<string | null>(null);

	let textBytes = $derived(utf8ByteLength(text));
	let nsSuggestions = $derived($availableNamespacesStore);

	let searchController: AbortController | null = null;
	let searchGen = 0;
	let nsController: AbortController | null = null;
	let nsRequestGen = 0;
	let loadedNsClusterId = '';
	let copyTimer: ReturnType<typeof setTimeout> | null = null;
	let lastClusterId = untrack(() => clusterId);
	let lastInitialNs = startNs;
	let lastInitialPod = startPod;
	let lastInitialContainer = startContainer;

	const nsListId = 'loki-ns-suggestions';

	function abortSearch() {
		searchGen++;
		searchController?.abort();
		searchController = null;
		loading = false;
	}

	function clearResults() {
		abortSearch();
		result = null;
		appliedText = '';
		rawError = null;
		validationError = '';
		copiedKey = null;
	}

	function onFilterChange() {
		clearResults();
	}

	function handleClear() {
		abortSearch();
		pod = '';
		container = '';
		text = '';
		result = null;
		appliedText = '';
		rawError = null;
		validationError = '';
		copiedKey = null;
	}

	async function loadNamespaceSuggestions(cId: string) {
		const gen = ++nsRequestGen;
		nsController?.abort();
		const ac = new AbortController();
		nsController = ac;
		try {
			const res = await api.getAllResources(cId, 'namespaces', '_cluster', ac.signal);
			if (gen !== nsRequestGen || ac.signal.aborted) return;
			const names = Array.from(
				new Set(res.items.map((item) => item.metadata?.name?.trim() || '').filter(Boolean))
			).sort((a, b) => a.localeCompare(b));
			availableNamespacesStore.set(names);
			namespacesForbiddenStore.set(false);
		} catch (err: unknown) {
			if (gen !== nsRequestGen || ac.signal.aborted) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			availableNamespacesStore.set([]);
			if (err instanceof ApiClientError && err.status === 403) {
				namespacesForbiddenStore.set(true);
			} else {
				namespacesForbiddenStore.set(false);
			}
		} finally {
			if (nsController === ac) nsController = null;
		}
	}

	async function handleSubmit(event?: SubmitEvent) {
		event?.preventDefault();
		if (!$lokiEnabled || !clusterId) return;
		clearResults();
		const checked = validateLokiSearchInput({ namespace, pod, container, text, range, limit }, loc);
		if (checked.error || !checked.payload) {
			validationError = checked.error || tr(loc, 'Некорректные параметры поиска.', 'Invalid search parameters.');
			return;
		}
		const myGen = searchGen;
		const ac = new AbortController();
		searchController = ac;
		loading = true;
		const submittedText = checked.payload.text ?? '';
		try {
			const next = await searchLokiLogs(clusterId, checked.payload, ac.signal);
			if (ac.signal.aborted || myGen !== searchGen) return;
			appliedText = submittedText;
			result = next;
		} catch (e) {
			if (ac.signal.aborted || myGen !== searchGen) return;
			rawError = e;
		} finally {
			if (searchController === ac && myGen === searchGen) {
				searchController = null;
				loading = false;
			}
		}
	}

	function formatTimestampMs(ms: number): string {
		const d = new Date(ms);
		if (Number.isNaN(d.getTime())) return '—';
		const p2 = (n: number) => String(n).padStart(2, '0');
		const p3 = (n: number) => String(n).padStart(3, '0');
		return `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())} ${p2(d.getHours())}:${p2(d.getMinutes())}:${p2(d.getSeconds())}.${p3(d.getMilliseconds())}`;
	}

	async function copyText(key: string, value: string) {
		const writeText = navigator.clipboard?.writeText;
		if (typeof writeText !== 'function') {
			copiedKey = null;
			return;
		}
		try {
			await writeText.call(navigator.clipboard, value);
			copiedKey = key;
			if (copyTimer) clearTimeout(copyTimer);
			copyTimer = setTimeout(() => {
				if (copiedKey === key) copiedKey = null;
			}, 1500);
		} catch {
			copiedKey = null;
		}
	}

	function copyAllEntries() {
		if (!result || result.entries.length === 0) return;
		const joined = result.entries
			.map((e) => `${formatTimestampMs(e.time)} ${e.pod}/${e.container} ${e.line}`)
			.join('\n');
		void copyText('all', joined);
	}

	$effect(() => {
		const cId = clusterId;
		const incomingNs = cleanNs(initialNamespace);
		const incomingPod = cleanPod(initialPod, incomingNs);
		const incomingContainer = cleanContainer(initialContainer, incomingNs);
		if (cId !== lastClusterId) {
			lastClusterId = cId;
			lastInitialNs = incomingNs;
			lastInitialPod = incomingPod;
			lastInitialContainer = incomingContainer;
			clearResults();
			namespace = incomingNs;
			pod = incomingPod;
			container = incomingContainer;
			text = '';
			range = '1h';
			limit = 200;
		} else if (incomingNs !== lastInitialNs) {
			// Clear pod/container when header changes namespace while retaining old params.
			const retainedFromHeader =
				Boolean(lastInitialNs) &&
				incomingPod === lastInitialPod &&
				incomingContainer === lastInitialContainer;
			lastInitialNs = incomingNs;
			lastInitialPod = incomingPod;
			lastInitialContainer = incomingContainer;
			clearResults();
			namespace = incomingNs;
			pod = retainedFromHeader ? '' : incomingPod;
			container = retainedFromHeader ? '' : incomingContainer;
			text = '';
		} else if (incomingPod !== lastInitialPod || incomingContainer !== lastInitialContainer) {
			lastInitialPod = incomingPod;
			lastInitialContainer = incomingContainer;
			clearResults();
			pod = incomingPod;
			container = incomingContainer;
			text = '';
		}
	});

	$effect(() => {
		const cId = clusterId;
		if (!cId) {
			nsRequestGen++;
			nsController?.abort();
			nsController = null;
			loadedNsClusterId = '';
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
			activeResourceCount.set(null);
			return;
		}
		if (get(activeClusterId) !== cId) {
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
		}
		activeClusterId.set(cId);
		isCurrentResourceClusterScoped.set(false);
		activeResourceCount.set(null);
		return () => {
			nsRequestGen++;
			nsController?.abort();
			nsController = null;
		};
	});

	$effect(() => {
		const cId = clusterId;
		const enabled = $lokiEnabled;
		if (!cId || !enabled) {
			loadedNsClusterId = '';
			nsRequestGen++;
			nsController?.abort();
			nsController = null;
			return;
		}
		if (loadedNsClusterId === cId) return;
		loadedNsClusterId = cId;
		untrack(() => {
			void loadNamespaceSuggestions(cId);
		});
	});

	$effect(() => {
		if (!$lokiEnabled) {
			clearResults();
		}
	});

	onDestroy(() => {
		abortSearch();
		nsRequestGen++;
		nsController?.abort();
		nsController = null;
		if (copyTimer) clearTimeout(copyTimer);
		result = null;
		appliedText = '';
		text = '';
	});
</script>

<section class="loki-page" aria-label={tr(loc, 'Поиск по логам (Loki)', 'Log search (Loki)')}>
	<header class="loki-header">
		<div class="loki-title-wrap">
			<h1 class="loki-title">{tr(loc, 'Поиск по логам', 'Log search')}</h1>
			<span class="loki-sep" aria-hidden="true">·</span>
			<span class="loki-source">{tr(loc, 'Источник: Loki', 'Source: Loki')}</span>
		</div>
	</header>

	{#if !$capabilitiesLoaded}
		<div class="loki-state" role="status">
			{tr(loc, 'Проверка доступности Loki…', 'Checking Loki availability…')}
		</div>
	{:else if !$lokiEnabled}
		<div class="loki-state loki-disabled" role="status">
			<AlertTriangle size={15} aria-hidden="true" />
			<span>
				{tr(
					loc,
					'Централизованный поиск по логам через Loki отключён на сервере.',
					'Centralized log search via Loki is disabled on the server.'
				)}
			</span>
			<a class="btn" href={`/c/${encodeURIComponent(clusterId)}`}>
				{tr(loc, 'К кластеру', 'Back to cluster')}
			</a>
		</div>
	{:else}
		<form class="loki-form" onsubmit={handleSubmit}>
			<div class="loki-form-top">
			<div class="loki-field loki-field-ns">
				<label for="loki-ns">Namespace <span class="loki-req" aria-hidden="true">*</span></label>
				<input
					id="loki-ns"
					name="namespace"
					type="text"
					class="input mono"
					list={nsListId}
					autocomplete="off"
					spellcheck="false"
					aria-required="true"
					placeholder="apps"
					bind:value={namespace}
					oninput={onFilterChange}
				/>
				<datalist id={nsListId}>
					{#each nsSuggestions as ns (ns)}
						<option value={ns}></option>
					{/each}
				</datalist>
			</div>

			<div class="loki-field loki-field-pod">
				<label for="loki-pod">Pod</label>
				<input
					id="loki-pod"
					name="pod"
					type="text"
					class="input mono"
					autocomplete="off"
					spellcheck="false"
					placeholder={tr(loc, 'точное имя', 'exact name')}
					bind:value={pod}
					oninput={onFilterChange}
				/>
			</div>

			<div class="loki-field loki-field-container">
				<label for="loki-container">{tr(loc, 'Контейнер', 'Container')}</label>
				<input
					id="loki-container"
					name="container"
					type="text"
					class="input mono"
					autocomplete="off"
					spellcheck="false"
					placeholder={tr(loc, 'точное имя', 'exact name')}
					bind:value={container}
					oninput={onFilterChange}
				/>
			</div>
			</div>

			<div class="loki-form-bottom">
			<div class="loki-field loki-field-text">
				<label class="loki-label-split" for="loki-text">
					<span>{tr(loc, 'Текст', 'Text')}</span>
					{#if textBytes > 0}
						<span class="loki-bytes tabular-num" class:warn={textBytes > LOKI_TEXT_MAX_BYTES}>
							{textBytes}/{LOKI_TEXT_MAX_BYTES} B
						</span>
					{/if}
				</label>
				<input
					id="loki-text"
					name="text"
					type="text"
					class="input mono"
					autocomplete="off"
					spellcheck="false"
					placeholder={tr(loc, 'подстрока, с учётом регистра', 'literal, case-sensitive')}
					bind:value={text}
					oninput={onFilterChange}
				/>
			</div>

			<div class="loki-field loki-field-range">
				<label for="loki-range">{tr(loc, 'Период', 'Range')}</label>
				<select id="loki-range" name="range" class="input" bind:value={range} onchange={onFilterChange}>
					{#each LOKI_RANGES as r (r)}
						<option value={r}>{r}</option>
					{/each}
				</select>
			</div>

			<div class="loki-field loki-field-limit">
				<label for="loki-limit">{tr(loc, 'Лимит', 'Limit')}</label>
				<select id="loki-limit" name="limit" class="input" bind:value={limit} onchange={onFilterChange}>
					{#each LOKI_LIMITS as l (l)}
						<option value={l}>{l}</option>
					{/each}
				</select>
			</div>

			<div class="loki-actions">
				<button type="submit" class="btn btn-primary" disabled={loading}>
					<Search size={13} aria-hidden="true" />
					<span>{tr(loc, 'Найти', 'Search')}</span>
				</button>
				{#if loading}
					<button type="button" class="btn" onclick={abortSearch}>
						<X size={13} aria-hidden="true" />
						<span>{tr(loc, 'Отменить', 'Cancel')}</span>
					</button>
				{/if}
				<button type="button" class="btn" onclick={handleClear}>
					{tr(loc, 'Очистить', 'Clear')}
				</button>
			</div>
			</div>
		</form>

		{#if errorMessage}
			<div class="alert alert-danger loki-alert" role="alert">
				<AlertTriangle size={14} aria-hidden="true" />
				<span>{errorMessage}</span>
			</div>
		{/if}

		{#if loading}
			<div class="loki-state" role="status">
				{tr(loc, 'Поиск по логам Loki…', 'Searching Loki logs…')}
			</div>
		{:else if result}
			<div class="loki-results-bar">
				<div class="loki-results-meta tabular-num" role="status">
					<span>{tr(loc, 'Найдено', 'Results')}: <strong>{result.entries.length}</strong></span>
					<span class="loki-sep" aria-hidden="true">·</span>
					<span class="mono">{formatTimestampMs(result.start)} – {formatTimestampMs(result.end)}</span>
					{#if result.truncated}
						<span class="loki-truncated">
							{tr(
								loc,
								'выборка ограничена — уточните фильтры',
								'truncated — narrow filters or range'
							)}
						</span>
					{/if}
				</div>
				<div class="loki-results-tools">
					<label class="loki-wrap-toggle">
						<input type="checkbox" bind:checked={wrapLines} />
						<span>{tr(loc, 'Перенос строк', 'Wrap lines')}</span>
					</label>
					{#if result.entries.length > 0}
						<button type="button" class="btn btn-sm" onclick={copyAllEntries}>
							{#if copiedKey === 'all'}
								<Check size={12} aria-hidden="true" />
								<span>{tr(loc, 'Скопировано', 'Copied')}</span>
							{:else}
								<Copy size={12} aria-hidden="true" />
								<span>{tr(loc, 'Копировать всё', 'Copy all')}</span>
							{/if}
						</button>
					{/if}
				</div>
			</div>

			{#if result.entries.length === 0}
				<div class="loki-state" role="status">
					{tr(loc, 'Совпадений не найдено.', 'No matching log entries found.')}
				</div>
			{:else}
				<div class="loki-log-surface" class:wrap={wrapLines}>
					<div class="loki-rows">
						{#each result.entries as entry, idx (idx)}
							{@const segments = splitLiteralMatches(entry.line, appliedText)}
							<div class="loki-row">
								<button
									type="button"
									class="loki-copy-btn"
									aria-label={tr(loc, 'Копировать строку', 'Copy line')}
									title={tr(loc, 'Копировать строку', 'Copy line')}
									onclick={() => void copyText(String(idx), entry.line)}
								>
									{#if copiedKey === String(idx)}
										<Check size={12} aria-hidden="true" />
									{:else}
										<Copy size={12} aria-hidden="true" />
									{/if}
								</button>
								<span class="loki-ts mono tabular-num">{formatTimestampMs(entry.time)}</span>
								<span class="loki-src mono" title={`${entry.pod}/${entry.container}`}>
									{entry.pod}/{entry.container}
								</span>
								<span class="loki-line mono">
									{#each segments as seg, sIdx (sIdx)}{#if seg.match}<mark class="loki-hit">{seg.text}</mark>{:else}{seg.text}{/if}{/each}
								</span>
							</div>
						{/each}
					</div>
				</div>
			{/if}
		{:else if !errorMessage}
			<div class="loki-state loki-idle">
				{tr(
					loc,
					'Укажите namespace и нажмите «Найти». Подстрока ищется буквально, без LogQL.',
					'Enter a namespace and click Search. Text matches literally without LogQL.'
				)}
			</div>
		{/if}
	{/if}
</section>

<style>
	.loki-page {
		container-type: inline-size;
		container-name: loki-page;
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 14px 16px;
		min-height: 0;
		flex: 1;
		overflow-y: auto;
		overflow-x: hidden;
		background: var(--bg-main);
		color: var(--text);
	}

	.loki-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		flex-shrink: 0;
	}

	.loki-title-wrap {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 6px;
		min-width: 0;
	}

	.loki-title {
		margin: 0;
		font-size: 16px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.loki-source {
		font-size: 12px;
		color: var(--text-muted);
	}

	.loki-form {
		display: flex;
		flex-direction: column;
		gap: 8px;
		flex-shrink: 0;
		padding: 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		background: var(--bg-card);
	}

	.loki-form-top {
		display: grid;
		grid-template-columns: repeat(3, minmax(0, 1fr));
		gap: 8px;
	}

	.loki-form-bottom {
		display: grid;
		grid-template-columns: minmax(0, 1fr) 82px 82px auto;
		gap: 8px;
		align-items: end;
	}

	.loki-field {
		display: flex;
		flex-direction: column;
		gap: 3px;
		min-width: 0;
	}

	.loki-field label {
		display: block;
		font-size: 11.5px;
		color: var(--text-muted);
		white-space: nowrap;
	}

	.loki-field label.loki-label-split {
		display: flex;
		justify-content: space-between;
		align-items: baseline;
		gap: 6px;
	}

	.loki-req {
		color: var(--status-error);
		margin-left: 2px;
	}

	.loki-bytes {
		font-size: 10.5px;
		color: var(--text-dim);
	}

	.loki-bytes.warn {
		color: var(--status-error);
	}

	.loki-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.loki-alert {
		display: flex;
		align-items: center;
		gap: 8px;
		margin: 0;
		flex-shrink: 0;
	}

	.loki-state {
		padding: 16px;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-md);
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 12.5px;
		flex-shrink: 0;
	}

	.loki-disabled {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 10px;
		color: var(--text);
	}

	.loki-results-bar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 6px 12px;
		font-size: 12px;
		color: var(--text-muted);
		flex-shrink: 0;
	}

	.loki-results-meta,
	.loki-results-tools {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 6px 10px;
	}

	.loki-sep {
		color: var(--text-dim);
	}

	.loki-truncated {
		color: var(--status-warn);
		font-weight: 500;
	}

	.loki-wrap-toggle {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		cursor: pointer;
		user-select: none;
	}

	.loki-log-surface {
		flex: 1 0 auto;
		min-height: 180px;
		max-height: max(180px, calc(100dvh - 280px));
		overflow: auto;
		border: 1px solid var(--logs-border);
		border-radius: var(--radius-md);
		background: var(--bg-logs);
		color: var(--logs-text);
		font-size: 12px;
		line-height: 1.45;
	}

	.loki-rows {
		width: max-content;
		min-width: 100%;
	}

	.loki-log-surface.wrap .loki-rows {
		width: 100%;
	}

	.loki-row {
		display: grid;
		grid-template-columns: 24px 164px minmax(130px, 240px) max-content;
		gap: 8px;
		align-items: start;
		padding: 3px 8px 3px 4px;
		border-bottom: 1px solid rgba(255, 255, 255, 0.05);
	}

	.loki-log-surface.wrap .loki-row {
		grid-template-columns: 24px 164px minmax(130px, 200px) minmax(0, 1fr);
	}

	.loki-row:last-child {
		border-bottom: 0;
	}

	.loki-ts {
		color: var(--logs-text-muted);
		white-space: nowrap;
	}

	.loki-src {
		color: var(--logs-accent);
		overflow-wrap: anywhere;
		min-width: 0;
	}

	.loki-line {
		white-space: pre;
		min-width: 0;
	}

	.loki-log-surface.wrap .loki-line {
		white-space: pre-wrap;
		overflow-wrap: anywhere;
	}

	.loki-hit {
		background: rgba(227, 179, 65, 0.3);
		color: #ffffff;
		border-radius: 2px;
		padding: 0 1px;
	}

	.loki-copy-btn {
		position: sticky;
		left: 4px;
		z-index: 1;
		width: 24px;
		height: 22px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border: 0;
		border-radius: var(--radius-xs);
		background: var(--bg-logs);
		color: var(--logs-text-muted);
		cursor: pointer;
	}

	.loki-copy-btn:hover {
		background: rgba(255, 255, 255, 0.1);
		color: var(--logs-text);
	}

	.loki-copy-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.btn-sm {
		height: 26px;
		padding: 0 8px;
		font-size: 11.5px;
	}

	@container loki-page (max-width: 720px) {
		.loki-form-top {
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}
		.loki-field-container {
			grid-column: 1 / -1;
		}
		.loki-form-bottom {
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}
		.loki-field-text,
		.loki-actions {
			grid-column: 1 / -1;
		}
		.loki-row,
		.loki-log-surface.wrap .loki-row {
			grid-template-columns: 24px minmax(0, 1fr);
			gap: 2px 6px;
		}
		.loki-copy-btn {
			grid-column: 1;
			grid-row: 1;
		}
		.loki-ts {
			grid-column: 2;
			grid-row: 1;
		}
		.loki-src,
		.loki-line {
			grid-column: 1 / -1;
		}
	}

	@container loki-page (max-width: 460px) {
		.loki-page {
			padding: 10px 12px;
		}
		.loki-form-top,
		.loki-form-bottom {
			grid-template-columns: 1fr;
		}
	}
</style>
