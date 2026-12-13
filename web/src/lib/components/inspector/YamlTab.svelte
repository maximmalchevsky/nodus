<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import { api, ApiClientError } from '../../api/client';
	import type { ResourceKind } from '../../api/types';
	import ErrorState from '../common/ErrorState.svelte';
	import { localeStore, t, tr } from '../../i18n';
	import {
		detectIsMac,
		formatShortcut,
		hasOpenModalOrMenu,
		isEditableTarget,
		isKeybindingCaptureActive,
		keybindingsStore,
		matchesShortcutEvent
	} from '../../stores/keybindings';
	import {
		AlertTriangle,
		Check,
		ChevronDown,
		ChevronUp,
		Copy,
		Lock,
		RefreshCw,
		Search,
		X
	} from '@lucide/svelte';

	interface Props {
		clusterId: string;
		kind?: ResourceKind;
		loader?: (signal: AbortSignal) => Promise<string>;
		identity?: string;
		namespace?: string;
		name: string;
	}

	interface YamlMatch {
		start: number;
		end: number;
	}

	interface YamlSegment {
		text: string;
		matchIndex: number | null;
	}

	const MAX_RENDERED_MARKS = 200;

	let { clusterId, kind, namespace = '_cluster', name, loader, identity = '' }: Props = $props();
	let generation = 0;
	let controller: AbortController | undefined;

	let yamlContent = $state<string>('');
	let loading = $state<boolean>(true);
	let error = $state<string | null>(null);
	let errorType = $state<'forbidden' | 'error'>('error');
	let isPodView = $derived(kind === 'pods');
	let copied = $state<boolean>(false);
	let isWrap = $state<boolean>(true);
	let isMac = $state<boolean>(false);
	let loc = $derived($localeStore);
	let kb = $derived($keybindingsStore);
	let findShortcutHint = $derived(formatShortcut(kb.yamlSearch, isMac));

	// Ephemeral contextual YAML search (never persisted to localStorage)
	let searchOpen = $state<boolean>(false);
	let searchQuery = $state<string>('');
	let activeMatchIdx = $state<number>(0);
	let containerEl = $state<HTMLDivElement | null>(null);
	let searchInputEl = $state<HTMLInputElement | null>(null);
	let searchToggleEl = $state<HTMLButtonElement | null>(null);
	let yamlPreEl = $state<HTMLPreElement | null>(null);

	let normalizedQuery = $derived(searchQuery.trim().toLowerCase());

	let matches = $derived.by<YamlMatch[]>(() => {
		const q = normalizedQuery;
		if (!q || !yamlContent) return [];
		const lower = yamlContent.toLowerCase();
		const qLen = q.length;
		const out: YamlMatch[] = [];
		let pos = 0;
		while (pos <= lower.length - qLen) {
			const idx = lower.indexOf(q, pos);
			if (idx === -1) break;
			out.push({ start: idx, end: idx + qLen });
			pos = idx + Math.max(1, qLen);
		}
		return out;
	});

	let safeActiveMatchIdx = $derived.by(() => {
		if (matches.length === 0) return -1;
		return Math.max(0, Math.min(matches.length - 1, activeMatchIdx));
	});

	let matchCountLabel = $derived.by(() => {
		if (!normalizedQuery) return '';
		if (matches.length === 0) return '0 / 0';
		return `${safeActiveMatchIdx + 1} / ${matches.length}`;
	});

	let renderedSegments = $derived.by<YamlSegment[] | null>(() => {
		if (!searchOpen || !normalizedQuery || matches.length === 0) return null;
		const total = matches.length;
		const center = Math.max(0, safeActiveMatchIdx);
		const winStart = Math.max(0, center - Math.floor(MAX_RENDERED_MARKS / 2));
		const winEnd = Math.min(total, winStart + MAX_RENDERED_MARKS);
		const adjustedStart = Math.max(0, winEnd - MAX_RENDERED_MARKS);

		const segments: YamlSegment[] = [];
		let cursor = 0;
		for (let i = adjustedStart; i < winEnd; i++) {
			const m = matches[i];
			if (m.start > cursor) {
				segments.push({ text: yamlContent.slice(cursor, m.start), matchIndex: null });
			}
			segments.push({ text: yamlContent.slice(m.start, m.end), matchIndex: i });
			cursor = m.end;
		}
		if (cursor < yamlContent.length) {
			segments.push({ text: yamlContent.slice(cursor), matchIndex: null });
		}
		return segments;
	});

	async function loadYaml() {
		const current = ++generation;
		controller?.abort();
		controller = new AbortController();
		yamlContent = '';
		copied = false;
		loading = true;
		error = null;
		try {
			const text = loader ? await loader(controller.signal) : await api.getResourceYaml(clusterId, kind!, namespace, name, controller.signal);
			if (current !== generation) return;
			yamlContent = text;
		} catch (err: any) {
			if (current !== generation || err?.name === 'AbortError') return;
			if (err instanceof ApiClientError && err.status === 403) {
				errorType = 'forbidden';
				error = err.message || tr($localeStore, '403: Недостаточно прав для чтения YAML манифеста', '403: Insufficient permissions to read YAML manifest');
			} else {
				errorType = 'error';
				error = err?.message || tr($localeStore, 'Не удалось загрузить YAML', 'Failed to load YAML');
			}
		} finally {
			if (current === generation) loading = false;
		}
	}

	let prevTargetIdentity = '';
	$effect(() => {
		const targetIdentity = JSON.stringify([clusterId, kind, namespace, name, identity]);
		if (targetIdentity !== prevTargetIdentity) {
			const hadPrev = prevTargetIdentity !== '';
			prevTargetIdentity = targetIdentity;
			if (hadPrev) {
				searchOpen = false;
				searchQuery = '';
				activeMatchIdx = 0;
			}
			untrack(() => loadYaml());
		}
	});

	$effect(() => {
		const q = normalizedQuery;
		const len = matches.length;
		void q;
		if (len === 0) {
			activeMatchIdx = 0;
		} else if (activeMatchIdx >= len || activeMatchIdx < 0) {
			activeMatchIdx = 0;
		}
	});

	$effect(() => {
		const idx = safeActiveMatchIdx;
		if (idx < 0 || !searchOpen || !yamlPreEl) return;
		void tick().then(() => {
			if (!yamlPreEl?.isConnected) return;
			const activeEl = yamlPreEl.querySelector<HTMLElement>('[data-yaml-match-active="true"]');
			activeEl?.scrollIntoView?.({ block: 'center', inline: 'nearest' });
		});
	});

	function openSearch() {
		searchOpen = true;
		void tick().then(() => {
			searchInputEl?.focus({ preventScroll: true });
			searchInputEl?.select();
		});
	}

	function closeSearch(restoreFocus = true) {
		searchOpen = false;
		if (restoreFocus) {
			void tick().then(() => {
				searchToggleEl?.focus({ preventScroll: true });
			});
		}
	}

	function nextMatch() {
		if (matches.length === 0) return;
		activeMatchIdx = (safeActiveMatchIdx + 1) % matches.length;
	}

	function prevMatch() {
		if (matches.length === 0) return;
		activeMatchIdx = (safeActiveMatchIdx - 1 + matches.length) % matches.length;
	}

	function handleSearchInputKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			e.preventDefault();
			if (e.shiftKey) {
				prevMatch();
			} else {
				nextMatch();
			}
			return;
		}
		if (e.key === 'Escape') {
			e.preventDefault();
			e.stopPropagation();
			closeSearch(true);
		}
	}

	function handleContainerKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && searchOpen) {
			e.preventDefault();
			e.stopPropagation();
			closeSearch(true);
		}
	}

	onMount(() => {
		isMac = detectIsMac();

		function onWindowKeydown(e: KeyboardEvent) {
			if (e.defaultPrevented || isKeybindingCaptureActive()) return;
			if (hasOpenModalOrMenu()) {
				return;
			}
			const isFindShortcut = matchesShortcutEvent(e, kb.yamlSearch, isMac);

			if (isFindShortcut) {
				if (isEditableTarget(e.target) && !containerEl?.contains(e.target as Node)) {
					return;
				}
				e.preventDefault();
				e.stopPropagation();
				openSearch();
				return;
			}

			if (e.key === 'Escape' && searchOpen) {
				e.preventDefault();
				e.stopPropagation();
				closeSearch(true);
			}
		}

		window.addEventListener('keydown', onWindowKeydown, true);
		return () => {
			window.removeEventListener('keydown', onWindowKeydown, true);
		};
	});

	onDestroy(() => {
		generation++;
		controller?.abort();
		yamlContent = '';
		searchQuery = '';
		searchOpen = false;
	});

	async function handleCopy() {
		try {
			await navigator.clipboard.writeText(yamlContent);
			copied = true;
			setTimeout(() => {
				copied = false;
			}, 2000);
		} catch {
			// Clipboard API might be restricted in some environments
		}
	}
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="yaml-content" class:yaml-console={isPodView} bind:this={containerEl} onkeydown={handleContainerKeydown}>
	{#if kind === 'secrets'}
		<div class="alert alert-warning" style="margin-bottom: 12px; display:flex; align-items:center; gap:8px;">
			<Lock size={14} />
			<span>
				{t(loc, 'yamlSecretNotice')}
			</span>
		</div>
	{/if}

	<div class="yaml-toolbar">
		<div class="yaml-toolbar-title">
			Kubernetes YAML (read-only)
		</div>
		<div class="yaml-toolbar-actions">
			<button
				type="button"
				bind:this={searchToggleEl}
				class="hdr-btn"
				class:active={searchOpen}
				aria-pressed={searchOpen}
				data-testid="yaml-search-toggle"
				onclick={() => (searchOpen ? closeSearch(false) : openSearch())}
				title={`${t(loc, 'yamlSearchAria')} (${findShortcutHint})`}
			>
				<Search size={13} aria-hidden="true" />
				<span>{t(loc, 'yamlSearchBtn')}</span>
			</button>
			<button
				type="button"
				class="hdr-btn"
				class:active={isWrap}
				aria-pressed={isWrap}
				data-testid="yaml-wrap-toggle"
				onclick={() => (isWrap = !isWrap)}
				title={t(loc, 'yamlToggleWrap')}
			>
				<span>{isWrap ? t(loc, 'yamlNoWrap') : t(loc, 'yamlWrap')}</span>
			</button>
			<button
				type="button"
				class="hdr-btn"
				onclick={handleCopy}
				disabled={loading || !!error || !yamlContent}
				title="YAML"
			>
				{#if copied}
					<Check size={13} style="color: var(--status-running);" />
					<span>{t(loc, 'copied')}</span>
				{:else}
					<Copy size={13} />
					<span>{t(loc, 'copy')}</span>
				{/if}
			</button>
			<button
				type="button"
				class={isPodView ? 'hdr-btn hdr-btn-quiet' : 'hdr-btn'}
				onclick={loadYaml}
				disabled={loading}
				title={t(loc, 'refresh')}
			>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} />
				<span>{t(loc, 'refresh')}</span>
			</button>
		</div>
	</div>

	{#if searchOpen}
		<div class="yaml-search-bar" role="search" aria-label={t(loc, 'yamlSearchBarAria')}>
			<div class="yaml-search-input-wrap">
				<Search size={13} class="yaml-search-icon" aria-hidden="true" />
				<input
					bind:this={searchInputEl}
					id="yaml-search-input"
					type="search"
					class="yaml-search-input"
					placeholder={t(loc, 'yamlSearchPlaceholder')}
					aria-label={t(loc, 'yamlSearchAria')}
					bind:value={searchQuery}
					oninput={() => {
						activeMatchIdx = 0;
					}}
					onkeydown={handleSearchInputKeydown}
				/>
				{#if searchQuery}
					<button
						type="button"
						class="yaml-search-clear"
						aria-label={t(loc, 'clearSearch')}
						title={t(loc, 'clearSearch')}
						onclick={() => {
							searchQuery = '';
							activeMatchIdx = 0;
							searchInputEl?.focus({ preventScroll: true });
						}}
					>
						<X size={12} aria-hidden="true" />
					</button>
				{/if}
			</div>
			{#if matchCountLabel}
				<span class="yaml-search-count tabular-num" data-testid="yaml-search-count" role="status" aria-live="polite">
					{matchCountLabel}
				</span>
			{/if}
			<div class="yaml-search-nav-group">
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet yaml-search-nav"
					disabled={matches.length === 0}
					aria-label={t(loc, 'yamlSearchPrev')}
					title={`${t(loc, 'yamlSearchPrev')} (Shift+Enter)`}
					onclick={prevMatch}
				>
					<ChevronUp size={13} aria-hidden="true" />
				</button>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet yaml-search-nav"
					disabled={matches.length === 0}
					aria-label={t(loc, 'yamlSearchNext')}
					title={`${t(loc, 'yamlSearchNext')} (Enter)`}
					onclick={nextMatch}
				>
					<ChevronDown size={13} aria-hidden="true" />
				</button>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet yaml-search-close"
					aria-label={t(loc, 'yamlSearchClose')}
					title={`${t(loc, 'yamlSearchClose')} (Esc)`}
					onclick={() => closeSearch(true)}
				>
					<X size={13} aria-hidden="true" />
				</button>
			</div>
		</div>
	{/if}

	{#if loading}
		<div
			role="status"
			class={isPodView ? 'yaml-state' : ''}
			style={isPodView ? undefined : 'padding: 32px; text-align: center; color: var(--text-muted); font-size: 12px;'}
		>
			{t(loc, 'yamlLoading')}
		</div>
	{:else if error}
		{#if isPodView}
			<div class="yaml-error-banner" role="alert">
				<div class="yaml-error-head">
					<AlertTriangle size={15} style="flex-shrink: 0;" />
					<span>{errorType === 'forbidden' ? t(loc, 'forbiddenTitle') : t(loc, 'yamlLoadErr')}</span>
				</div>
				<div class="yaml-error-msg">{error}</div>
				<button type="button" class="hdr-btn" onclick={loadYaml}>
					{t(loc, 'retryShort')}
				</button>
			</div>
		{:else}
			<ErrorState
				type={errorType}
				message={error}
				actionLabel={t(loc, 'retryShort')}
				onAction={loadYaml}
			/>
		{/if}
	{:else if !yamlContent.trim()}
		<div class="yaml-state" role="status">
			{t(loc, 'yamlEmpty')}
		</div>
	{:else}
		<pre
			bind:this={yamlPreEl}
			class="yaml-pre"
			style={isWrap ? 'white-space: pre-wrap; overflow-wrap: anywhere;' : 'white-space: pre;'}
		>{#if renderedSegments}{#each renderedSegments as seg, idx (idx)}{#if seg.matchIndex !== null}<mark
						class="yaml-match"
						class:active={seg.matchIndex === safeActiveMatchIdx}
						data-yaml-match-active={seg.matchIndex === safeActiveMatchIdx ? 'true' : undefined}
					>{seg.text}</mark>{:else}{seg.text}{/if}{/each}{:else}{yamlContent}{/if}</pre>
	{/if}
</div>
