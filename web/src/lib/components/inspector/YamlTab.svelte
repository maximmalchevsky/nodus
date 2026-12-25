<script module lang="ts">
	let nextInstanceId = 0;
</script>

<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import { api, ApiClientError } from '../../api/client';
	import type { ResourceKind } from '../../api/types';
	import ErrorState from '../common/ErrorState.svelte';
	import YamlDraftPanel from './YamlDraftPanel.svelte';
	import YamlConfigHistoryPanel from './YamlConfigHistoryPanel.svelte';
	import { isDraftAllowedResource } from '../../api/draftCheck';
	import { isValidConfigHistoryTarget } from '../../stores/resourceConfigHistory';
	import { explainForbiddenError } from '../../resources/forbiddenHelp';
	import { localeStore, t, tr } from '../../i18n';
	import { getSchema } from '../../resources/schemaRegistry';
	import {
		computeYamlDiff,
		mergeTokensWithMatches,
		tokenizeYaml,
		type YamlDiffHunk,
		type YamlDiffLine,
		type YamlDiffResult,
		type YamlDisplayPiece
	} from '../../resources/yamlDiff';
	import { availableNamespacesStore } from '../../stores/clusters';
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
		apiVersion?: string;
		resourceKindName?: string;
		loader?: (signal: AbortSignal) => Promise<string>;
		identity?: string;
		namespace?: string;
		name: string;
		resourceUid?: string;
		resourceVersion?: string;
		actionsEnabled?: boolean;
		clusterProtected?: boolean;
		onOpenDraftPreview?: (draft: { yaml: string; uid: string; resourceVersion: string }) => void;
		onClearDraftPreview?: () => void;
	}

	interface YamlMatch {
		start: number;
		end: number;
	}

	interface CompareCandidate {
		key: string;
		namespace: string;
		name: string;
		label: string;
	}

	interface DisplayedHunk {
		header: string;
		lines: YamlDiffLine[];
	}

	const MAX_RENDERED_MARKS = 200;
	const MAX_COMPARE_CANDIDATES = 500;
	const MAX_RENDERED_DIFF_LINES = 1500;
	const TARGET_KEY_SEP = '\u0000';

	const instanceId = ++nextInstanceId;

	let {
		clusterId,
		kind,
		apiVersion,
		resourceKindName,
		namespace = '_cluster',
		name,
		loader,
		identity = '',
		resourceUid,
		resourceVersion,
		actionsEnabled = false,
		clusterProtected = false,
		onOpenDraftPreview,
		onClearDraftPreview
	}: Props = $props();
	let generation = 0;
	let controller: AbortController | undefined;
	let compareListGeneration = 0;
	let compareListController: AbortController | undefined;
	let compareYamlGeneration = 0;
	let compareYamlController: AbortController | undefined;
	let copyTimer: ReturnType<typeof setTimeout> | undefined;

	let yamlContent = $state<string>('');
	let loading = $state<boolean>(true);
	let error = $state<string | null>(null);
	let errorType = $state<'forbidden' | 'error'>('error');
	let errorForbidden = $state<{ err: ApiClientError; namespace: string; resource: string } | null>(null);
	let isPodView = $derived(kind === 'pods');
	let isSecretKind = $derived(kind === 'secrets');
	let canCompare = $derived(Boolean(kind && !loader && kind !== 'secrets'));
	let schema = $derived(kind ? getSchema(kind) : null);
	let isNamespacedKind = $derived(schema?.scope === 'Namespaced');
	let copied = $state<boolean>(false);
	let isWrap = $state<boolean>(true);
	let isMac = $state<boolean>(false);
	let loc = $derived($localeStore);
	let errorInfo = $derived(
		errorType === 'forbidden' && errorForbidden
			? explainForbiddenError(
					errorForbidden.err,
					{ verb: 'get', resource: errorForbidden.resource, namespace: errorForbidden.namespace },
					loc
				)
			: null
	);
	let displayedError = $derived(errorInfo ? errorInfo.message : error);
	let displayedErrorTitle = $derived(
		errorInfo ? errorInfo.title : errorType === 'forbidden' ? t(loc, 'forbiddenTitle') : t(loc, 'yamlLoadErr')
	);
	let displayedErrorRetryable = $derived(errorInfo ? errorInfo.showRetry : true);
	let canDraft = $derived(
		!loader &&
			!isSecretKind &&
			isDraftAllowedResource(kind) &&
			Boolean(resourceUid && resourceVersion && namespace && namespace !== '_cluster' && namespace !== '*')
	);
	let canConfigHistory = $derived(
		!loader &&
			isValidConfigHistoryTarget({
				clusterId,
				kind,
				namespace,
				name,
				uid: resourceUid
			})
	);
	let kb = $derived($keybindingsStore);
	let availableNamespaces = $derived($availableNamespacesStore);
	let findShortcutHint = $derived(formatShortcut(kb.yamlSearch, isMac));

	// Ephemeral contextual YAML search (never persisted to localStorage)
	let searchOpen = $state<boolean>(false);
	let searchQuery = $state<string>('');
	let activeMatchIdx = $state<number>(0);
	let containerEl = $state<HTMLDivElement | null>(null);
	let searchInputEl = $state<HTMLInputElement | null>(null);
	let searchToggleEl = $state<HTMLButtonElement | null>(null);
	let compareToggleEl = $state<HTMLButtonElement | null>(null);
	let compareNsInputEl = $state<HTMLInputElement | null>(null);
	let compareSelectEl = $state<HTMLSelectElement | null>(null);
	let yamlPreEl = $state<HTMLPreElement | null>(null);

	// Ephemeral YAML compare state (never persisted to storage or URL)
	let compareOpen = $state<boolean>(false);
	let compareNamespace = $state<string>('');
	let compareLoadedListScope = $state<string>('');
	let compareCandidates = $state<CompareCandidate[]>([]);
	let compareCandidatesTruncated = $state<boolean>(false);
	let compareListLoading = $state<boolean>(false);
	let compareListError = $state<string | null>(null);
	let compareListForbidden = $state<boolean>(false);
	let compareSelectedKey = $state<string>('');
	let compareManualName = $state<string>('');
	let compareManualError = $state<string | null>(null);
	let compareLoadedTarget = $state<{ namespace: string; name: string } | null>(null);
	let compareYamlContent = $state<string>('');
	let compareYamlLoading = $state<boolean>(false);
	let compareYamlError = $state<string | null>(null);
	let compareYamlErrorType = $state<'forbidden' | 'error'>('error');
	let compareYamlForbidden = $state<{ err: ApiClientError; namespace: string; resource: string } | null>(null);
	let compareYamlInfo = $derived(
		compareYamlErrorType === 'forbidden' && compareYamlForbidden
			? explainForbiddenError(
					compareYamlForbidden.err,
					{ verb: 'get', resource: compareYamlForbidden.resource, namespace: compareYamlForbidden.namespace },
					loc
				)
			: null
	);
	let displayedCompareError = $derived(compareYamlInfo ? compareYamlInfo.message : compareYamlError);
	let displayedCompareTitle = $derived(
		compareYamlInfo
			? compareYamlInfo.title
			: compareYamlErrorType === 'forbidden'
				? t(loc, 'forbiddenTitle')
				: t(loc, 'yamlLoadErr')
	);
	let displayedCompareRetryable = $derived(compareYamlInfo ? compareYamlInfo.showRetry : true);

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

	let yamlTokens = $derived.by(() => {
		if (!yamlContent) return [];
		return tokenizeYaml(yamlContent);
	});

	let displayPieces = $derived.by<YamlDisplayPiece[] | null>(() => {
		if (!searchOpen || !normalizedQuery || matches.length === 0 || yamlTokens.length === 0) {
			return null;
		}
		const total = matches.length;
		const center = Math.max(0, safeActiveMatchIdx);
		const winStart = Math.max(0, center - Math.floor(MAX_RENDERED_MARKS / 2));
		const winEnd = Math.min(total, winStart + MAX_RENDERED_MARKS);
		const adjustedStart = Math.max(0, winEnd - MAX_RENDERED_MARKS);
		return mergeTokensWithMatches(yamlTokens, matches, adjustedStart, winEnd);
	});

	let diffResult = $derived.by<YamlDiffResult | null>(() => {
		if (
			!compareOpen ||
			!canCompare ||
			!compareLoadedTarget ||
			loading ||
			compareYamlLoading ||
			error ||
			compareYamlError
		) {
			return null;
		}
		return computeYamlDiff(yamlContent, compareYamlContent);
	});

	let displayedDiff = $derived.by<{
		hunks: DisplayedHunk[];
		truncated: boolean;
		totalLines: number;
	}>(() => {
		if (!diffResult || diffResult.status !== 'changed') {
			return { hunks: [], truncated: false, totalLines: 0 };
		}
		const hunks: DisplayedHunk[] = [];
		let rendered = 0;
		let totalLines = 0;
		for (const hunk of diffResult.hunks as YamlDiffHunk[]) {
			totalLines += hunk.lines.length;
			if (rendered >= MAX_RENDERED_DIFF_LINES) continue;
			const remaining = MAX_RENDERED_DIFF_LINES - rendered;
			const lines = hunk.lines.length > remaining ? hunk.lines.slice(0, remaining) : hunk.lines;
			hunks.push({
				header: `@@ -${hunk.leftStart},${hunk.leftCount} +${hunk.rightStart},${hunk.rightCount} @@`,
				lines
			});
			rendered += lines.length;
		}
		return { hunks, truncated: totalLines > MAX_RENDERED_DIFF_LINES, totalLines };
	});

	let currentDisplayLabel = $derived(
		isNamespacedKind && namespace && namespace !== '_cluster' ? `${namespace}/${name}` : name
	);

	let targetDisplayLabel = $derived.by(() => {
		if (!compareLoadedTarget) return '';
		return isNamespacedKind && compareLoadedTarget.namespace && compareLoadedTarget.namespace !== '_cluster'
			? `${compareLoadedTarget.namespace}/${compareLoadedTarget.name}`
			: compareLoadedTarget.name;
	});

	let diffLimitMessage = $derived.by(() => {
		if (!diffResult || diffResult.status !== 'too-large') return '';
		if (diffResult.reason === 'char-limit') {
			return tr(
				loc,
				`Сравнение остановлено: размер YAML (${diffResult.actual} симв.) превышает лимит ${diffResult.limit}.`,
				`Comparison stopped: YAML size (${diffResult.actual} chars) exceeds limit of ${diffResult.limit}.`
			);
		}
		if (diffResult.reason === 'line-limit') {
			return tr(
				loc,
				`Сравнение остановлено: число строк (${diffResult.actual}+) превышает лимит ${diffResult.limit}.`,
				`Comparison stopped: line count (${diffResult.actual}+) exceeds limit of ${diffResult.limit}.`
			);
		}
		return tr(
			loc,
			`Сравнение остановлено: слишком много различий для безопасного расчёта в браузере (лимит ${diffResult.limit}).`,
			`Comparison stopped: too many differences to compute safely in the browser (limit ${diffResult.limit}).`
		);
	});

	let compareNsInputId = `yaml-compare-ns-${instanceId}`;
	let compareNsListId = `yaml-compare-ns-list-${instanceId}`;
	let compareTargetSelectId = `yaml-compare-target-${instanceId}`;
	let compareManualInputId = `yaml-compare-manual-${instanceId}`;

	function makeTargetKey(ns: string, resName: string): string {
		return `${ns}${TARGET_KEY_SEP}${resName}`;
	}

	function parseTargetKey(key: string): { namespace: string; name: string } | null {
		const idx = key.indexOf(TARGET_KEY_SEP);
		if (idx === -1) return null;
		const ns = key.slice(0, idx);
		const resName = key.slice(idx + 1);
		if (!resName) return null;
		return { namespace: ns || '_cluster', name: resName };
	}

	function resetCompareTarget() {
		compareYamlGeneration++;
		compareYamlController?.abort();
		compareYamlController = undefined;
		compareSelectedKey = '';
		compareManualError = null;
		compareLoadedTarget = null;
		compareYamlContent = '';
		compareYamlLoading = false;
		compareYamlError = null;
		compareYamlForbidden = null;
		compareYamlErrorType = 'error';
	}

	function resetCompareState() {
		compareListGeneration++;
		compareListController?.abort();
		compareListController = undefined;
		resetCompareTarget();
		compareOpen = false;
		compareNamespace = '';
		compareLoadedListScope = '';
		compareCandidates = [];
		compareCandidatesTruncated = false;
		compareListLoading = false;
		compareListError = null;
		compareListForbidden = false;
		compareManualName = '';
	}

	async function loadYaml() {
		const current = ++generation;
		controller?.abort();
		controller = new AbortController();
		if (copyTimer) {
			clearTimeout(copyTimer);
			copyTimer = undefined;
		}
		yamlContent = '';
		copied = false;
		loading = true;
		error = null;
		errorForbidden = null;
		try {
			const text = loader
				? await loader(controller.signal)
				: await api.getResourceYaml(clusterId, kind!, namespace, name, controller.signal);
			if (current !== generation) return;
			yamlContent = text;
		} catch (err: any) {
			if (current !== generation || err?.name === 'AbortError') return;
			if (err instanceof ApiClientError && err.status === 403) {
				errorType = 'forbidden';
				errorForbidden = { err, resource: kind || 'resource', namespace };
				error = explainForbiddenError(
					err,
					{ verb: 'get', resource: kind || 'resource', namespace },
					$localeStore
				).message;
			} else {
				errorType = 'error';
				errorForbidden = null;
				error = err?.message || tr($localeStore, 'Не удалось загрузить YAML', 'Failed to load YAML');
			}
		} finally {
			if (current === generation) loading = false;
		}
	}

	async function loadCompareCandidates(force = false) {
		if (!canCompare || !kind) return;
		const queryNs = isNamespacedKind ? compareNamespace.trim() || '*' : '_cluster';
		if (isNamespacedKind && compareNamespace !== queryNs) {
			compareNamespace = queryNs;
		}
		const scopeKey = `${clusterId}:${kind}:${queryNs}`;
		const scopeChanged = compareLoadedListScope !== scopeKey;
		if (!force && !scopeChanged) return;

		if (scopeChanged) {
			resetCompareTarget();
		}
		compareLoadedListScope = scopeKey;
		const current = ++compareListGeneration;
		compareListController?.abort();
		compareListController = new AbortController();
		compareListLoading = true;
		compareListError = null;
		compareListForbidden = false;
		compareManualError = null;

		try {
			const pageRes = await api.getResourcesPage(
				clusterId,
				kind,
				queryNs,
				'',
				compareListController.signal
			);
			if (current !== compareListGeneration) return;

			const selfNs = isNamespacedKind ? (namespace === '_cluster' ? '' : namespace) : '';
			const items = pageRes.items || [];
			const filtered: CompareCandidate[] = [];
			for (const item of items) {
				const itemName = item.metadata?.name;
				if (!itemName) continue;
				const itemNs = isNamespacedKind ? item.metadata?.namespace || '' : '';
				if (itemName === name && itemNs === selfNs) continue;
				const resolvedNs = isNamespacedKind ? itemNs || '_cluster' : '_cluster';
				filtered.push({
					key: makeTargetKey(resolvedNs, itemName),
					namespace: resolvedNs,
					name: itemName,
					label:
						isNamespacedKind && queryNs === '*' && itemNs ? `${itemNs}/${itemName}` : itemName
				});
			}

			filtered.sort((a, b) => a.namespace.localeCompare(b.namespace) || a.name.localeCompare(b.name));
			const truncated = Boolean(pageRes.continue) || filtered.length > MAX_COMPARE_CANDIDATES;
			compareCandidates = truncated ? filtered.slice(0, MAX_COMPARE_CANDIDATES) : filtered;
			compareCandidatesTruncated = truncated;
		} catch (err: any) {
			if (current !== compareListGeneration || err?.name === 'AbortError') return;
			compareCandidates = [];
			compareCandidatesTruncated = false;
			if (err instanceof ApiClientError && err.status === 403) {
				compareListForbidden = true;
				compareListError = explainForbiddenError(
					err,
					{ verb: 'list', resource: kind || 'resource', namespace: queryNs },
					$localeStore
				).message;
			} else {
				compareListForbidden = false;
				compareListError =
					err?.message ||
					tr(
						$localeStore,
						'Не удалось загрузить список ресурсов для сравнения',
						'Failed to load resource list for comparison'
					);
			}
		} finally {
			if (current === compareListGeneration) compareListLoading = false;
		}
	}

	async function loadCompareYaml(targetNs: string, targetName: string) {
		if (!canCompare || !kind) return;
		const cleanName = targetName.trim();
		if (!cleanName) {
			resetCompareTarget();
			return;
		}
		const cleanNs = isNamespacedKind ? targetNs.trim() : '_cluster';
		if (isNamespacedKind && (!cleanNs || cleanNs === '*')) {
			compareManualError = tr(
				$localeStore,
				'Укажите конкретный namespace для загрузки ресурса по имени.',
				'Enter a specific namespace to load a resource by name.'
			);
			return;
		}

		compareManualError = null;
		const current = ++compareYamlGeneration;
		compareYamlController?.abort();
		compareYamlController = new AbortController();
		compareLoadedTarget = { namespace: cleanNs, name: cleanName };
		compareYamlContent = '';
		compareYamlLoading = true;
		compareYamlError = null;
		compareYamlForbidden = null;
		compareYamlErrorType = 'error';

		try {
			const text = await api.getResourceYaml(
				clusterId,
				kind,
				cleanNs,
				cleanName,
				compareYamlController.signal
			);
			if (current !== compareYamlGeneration) return;
			compareYamlContent = text;
		} catch (err: any) {
			if (current !== compareYamlGeneration || err?.name === 'AbortError') return;
			compareYamlContent = '';
			if (err instanceof ApiClientError && err.status === 403) {
				compareYamlErrorType = 'forbidden';
				compareYamlForbidden = { err, resource: kind || 'resource', namespace: cleanNs };
				compareYamlError = explainForbiddenError(
					err,
					{ verb: 'get', resource: kind || 'resource', namespace: cleanNs },
					$localeStore
				).message;
			} else {
				compareYamlErrorType = 'error';
				compareYamlForbidden = null;
				compareYamlError =
					err?.message ||
					tr(
						$localeStore,
						'Не удалось загрузить YAML ресурса для сравнения',
						'Failed to load comparison YAML manifest'
					);
			}
		} finally {
			if (current === compareYamlGeneration) compareYamlLoading = false;
		}
	}

	function handleRefresh() {
		void loadYaml();
		if (compareOpen && canCompare && compareLoadedTarget) {
			void loadCompareYaml(compareLoadedTarget.namespace, compareLoadedTarget.name);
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
			untrack(() => {
				resetCompareState();
				void loadYaml();
			});
		}
	});

	$effect(() => {
		if (!canCompare && compareOpen) {
			untrack(() => resetCompareState());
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
		if (idx < 0 || !searchOpen || compareOpen || !yamlPreEl) return;
		void tick().then(() => {
			if (!yamlPreEl?.isConnected) return;
			const activeEl = yamlPreEl.querySelector<HTMLElement>('[data-yaml-match-active="true"]');
			activeEl?.scrollIntoView?.({ block: 'center', inline: 'nearest' });
		});
	});

	function openSearch() {
		if (compareOpen) return;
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

	function openCompare() {
		if (!canCompare) return;
		searchOpen = false;
		compareOpen = true;
		compareNamespace = isNamespacedKind ? (namespace && namespace !== '_cluster' ? namespace : '*') : '_cluster';
		void tick().then(() => {
			if (isNamespacedKind) {
				compareNsInputEl?.focus({ preventScroll: true });
			} else {
				compareSelectEl?.focus({ preventScroll: true });
			}
		});
		void loadCompareCandidates(true);
	}

	function closeCompare(restoreFocus = true) {
		resetCompareState();
		if (restoreFocus) {
			void tick().then(() => {
				compareToggleEl?.focus({ preventScroll: true });
			});
		}
	}

	function handleCompareNsKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			e.preventDefault();
			void loadCompareCandidates(true);
			return;
		}
		if (e.key === 'Escape' && !e.defaultPrevented) {
			e.preventDefault();
			e.stopPropagation();
			closeCompare(true);
		}
	}

	function handleCompareTargetChange(e: Event) {
		const value = (e.currentTarget as HTMLSelectElement).value;
		compareSelectedKey = value;
		if (!value) {
			resetCompareTarget();
			return;
		}
		const parsed = parseTargetKey(value);
		if (!parsed) {
			resetCompareTarget();
			return;
		}
		compareManualName = parsed.name;
		void loadCompareYaml(parsed.namespace, parsed.name);
	}

	function handleCompareManualSubmit() {
		const cleanName = compareManualName.trim();
		if (!cleanName) {
			compareManualError = tr(
				loc,
				'Введите имя ресурса для сравнения.',
				'Enter a resource name to compare.'
			);
			return;
		}
		const targetNs = isNamespacedKind ? compareNamespace.trim() : '_cluster';
		if (isNamespacedKind && (!targetNs || targetNs === '*')) {
			compareManualError = tr(
				loc,
				'Укажите конкретный namespace для загрузки ресурса по имени.',
				'Enter a specific namespace to load a resource by name.'
			);
			return;
		}
		compareSelectedKey = '';
		void loadCompareYaml(targetNs, cleanName);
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
		if (e.key !== 'Escape' || e.defaultPrevented) return;
		if (searchOpen) {
			e.preventDefault();
			e.stopPropagation();
			closeSearch(true);
			return;
		}
		if (compareOpen && !(e.target instanceof HTMLSelectElement)) {
			e.preventDefault();
			e.stopPropagation();
			closeCompare(true);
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
				if (compareOpen) return;
				if (isEditableTarget(e.target) && !containerEl?.contains(e.target as Node)) {
					return;
				}
				e.preventDefault();
				e.stopPropagation();
				openSearch();
				return;
			}

			if (e.key === 'Escape') {
				if (searchOpen) {
					e.preventDefault();
					e.stopPropagation();
					closeSearch(true);
				} else if (compareOpen && !(e.target instanceof HTMLSelectElement)) {
					e.preventDefault();
					e.stopPropagation();
					closeCompare(true);
				}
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
		if (copyTimer) {
			clearTimeout(copyTimer);
			copyTimer = undefined;
		}
		resetCompareState();
		yamlContent = '';
		searchQuery = '';
		searchOpen = false;
	});

	async function handleCopy() {
		try {
			await navigator.clipboard.writeText(yamlContent);
			copied = true;
			if (copyTimer) clearTimeout(copyTimer);
			copyTimer = setTimeout(() => {
				copied = false;
				copyTimer = undefined;
			}, 2000);
		} catch {
			// Clipboard API might be restricted in some environments
		}
	}
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="yaml-content" class:yaml-console={isPodView} bind:this={containerEl} onkeydown={handleContainerKeydown}>
	{#if isSecretKind}
		<div class="alert alert-warning" style="margin-bottom: 12px; display:flex; align-items:center; gap:8px;">
			<Lock size={14} />
			<span>
				{t(loc, 'yamlSecretNotice')}
			</span>
		</div>
	{/if}

	<div class="yaml-toolbar">
		<div class="yaml-toolbar-title">
			{tr(loc, 'Только чтение', 'Read only')}
		</div>
		<div class="yaml-toolbar-actions">
			{#if canCompare || isSecretKind}
				<button
					type="button"
					bind:this={compareToggleEl}
					class="hdr-btn"
					class:active={compareOpen}
					aria-pressed={compareOpen}
					disabled={!canCompare}
					data-testid="yaml-compare-toggle"
					onclick={() => (compareOpen ? closeCompare(false) : openCompare())}
					title={isSecretKind
						? tr(loc, 'Сравнение отключено для Secrets', 'Compare is disabled for Secrets')
						: tr(loc, 'Сравнить с другим ресурсом того же типа', 'Compare with another resource of the same kind')}
				>
					<svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
						<path d="M8 2.5v5M5.5 5h5M5.5 11.5h5" />
					</svg>
					<span>{tr(loc, 'Сравнить', 'Compare')}</span>
				</button>
			{/if}
			<button
				type="button"
				bind:this={searchToggleEl}
				class="hdr-btn"
				class:active={searchOpen}
				aria-pressed={searchOpen}
				disabled={compareOpen}
				aria-label={t(loc, 'yamlSearchBtn')}
				data-testid="yaml-search-toggle"
				onclick={() => (searchOpen ? closeSearch(false) : openSearch())}
				title={compareOpen
					? tr(loc, 'Поиск отключён в режиме сравнения', 'Find is disabled in compare mode')
					: `${t(loc, 'yamlSearchAria')} (${findShortcutHint})`}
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
				<span>{tr(loc, 'Перенос', 'Wrap')}</span>
			</button>
			<button
				type="button"
				class="hdr-btn"
				aria-label={copied ? t(loc, 'copied') : t(loc, 'copy')}
				onclick={handleCopy}
				disabled={loading || !!error || !yamlContent}
				title={t(loc, 'copy') + ' YAML'}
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
				aria-label={t(loc, 'refresh')}
				onclick={handleRefresh}
				disabled={loading || compareYamlLoading}
				title={t(loc, 'refresh')}
			>
				<RefreshCw size={13} class={loading || compareYamlLoading ? 'spinning' : ''} />
				<span>{t(loc, 'refresh')}</span>
			</button>
		</div>
	</div>

	{#if compareOpen && canCompare}
		<div class="yaml-compare-bar" role="region" aria-label={tr(loc, 'Параметры сравнения YAML', 'YAML compare controls')}>
			{#if isNamespacedKind}
				<div class="yaml-compare-field">
					<label class="yaml-compare-label" for={compareNsInputId}>Namespace</label>
					<div class="yaml-compare-ns-wrap">
						<input
							bind:this={compareNsInputEl}
							id={compareNsInputId}
							list={compareNsListId}
							type="text"
							class="yaml-compare-input"
							placeholder="*"
							aria-label={tr(loc, 'Namespace для сравнения', 'Comparison namespace')}
							data-testid="yaml-compare-ns"
							bind:value={compareNamespace}
							onchange={() => void loadCompareCandidates(false)}
							onkeydown={handleCompareNsKeydown}
						/>
						<datalist id={compareNsListId}>
							<option value="*"></option>
							{#each availableNamespaces as ns (ns)}
								<option value={ns}></option>
							{/each}
						</datalist>
						<button
							type="button"
							class="hdr-btn hdr-btn-quiet yaml-compare-icon-btn"
							disabled={compareListLoading}
							aria-label={tr(loc, 'Загрузить список ресурсов', 'Load resource list')}
							title={tr(loc, 'Загрузить список ресурсов', 'Load resource list')}
							onclick={() => void loadCompareCandidates(true)}
						>
							<RefreshCw size={12} class={compareListLoading ? 'spinning' : ''} aria-hidden="true" />
						</button>
					</div>
				</div>
			{/if}

			<div class="yaml-compare-field yaml-compare-field-grow">
				<label class="yaml-compare-label" for={compareTargetSelectId}>
					{schema?.displayName || kind}
				</label>
				<select
					bind:this={compareSelectEl}
					id={compareTargetSelectId}
					class="yaml-compare-select"
					aria-label={tr(loc, 'Ресурс для сравнения', 'Resource to compare')}
					data-testid="yaml-compare-target"
					disabled={compareListLoading || (compareCandidates.length === 0 && !compareSelectedKey)}
					value={compareSelectedKey}
					onchange={handleCompareTargetChange}
				>
					<option value="">
						{#if compareListLoading}
							{tr(loc, 'Загрузка списка...', 'Loading list...')}
						{:else if compareCandidates.length === 0}
							{tr(loc, 'Нет других ресурсов', 'No other resources')}
						{:else}
							{tr(loc, 'Выберите ресурс...', 'Select resource...')}
						{/if}
					</option>
					{#each compareCandidates as cand (cand.key)}
						<option value={cand.key}>{cand.label}</option>
					{/each}
				</select>
			</div>

			<button
				type="button"
				class="hdr-btn hdr-btn-quiet yaml-compare-icon-btn"
				aria-label={tr(loc, 'Закрыть сравнение', 'Close comparison')}
				title={`${tr(loc, 'Закрыть сравнение', 'Close comparison')} (Esc)`}
				onclick={() => closeCompare(true)}
			>
				<X size={13} aria-hidden="true" />
			</button>

			{#if compareListError || compareCandidatesTruncated}
				<div class="yaml-compare-subrow">
					{#if compareListError}
						<span class="yaml-compare-hint yaml-compare-hint-error" role="alert">
							{compareListForbidden
								? tr(loc, 'Список недоступен (403): введите имя ресурса вручную.', 'List forbidden (403): enter resource name manually.')
								: compareListError}
						</span>
					{:else if compareCandidatesTruncated}
						<span class="yaml-compare-hint" role="status">
							{tr(
								loc,
								`Показаны первые ${MAX_COMPARE_CANDIDATES} ресурсов — можно ввести точное имя вручную.`,
								`Showing first ${MAX_COMPARE_CANDIDATES} resources — you can enter an exact name manually.`
							)}
						</span>
					{/if}
					<div class="yaml-compare-manual">
						<label class="sr-only" for={compareManualInputId}>
							{tr(loc, 'Имя ресурса для сравнения', 'Comparison resource name')}
						</label>
						<input
							id={compareManualInputId}
							type="text"
							class="yaml-compare-input yaml-compare-manual-input"
							placeholder={tr(loc, 'Имя ресурса...', 'Resource name...')}
							bind:value={compareManualName}
							onkeydown={(e) => {
								if (e.key === 'Enter') {
									e.preventDefault();
									handleCompareManualSubmit();
								}
							}}
						/>
						<button
							type="button"
							class="hdr-btn"
							disabled={compareYamlLoading || !compareManualName.trim()}
							onclick={handleCompareManualSubmit}
						>
							{tr(loc, 'Загрузить', 'Load')}
						</button>
					</div>
				</div>
			{/if}

			{#if compareManualError}
				<div class="yaml-compare-subrow">
					<span class="yaml-compare-hint yaml-compare-hint-error" role="alert">{compareManualError}</span>
				</div>
			{/if}
		</div>
	{/if}

	{#if searchOpen && !compareOpen}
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

	{#if canDraft && kind && isDraftAllowedResource(kind) && resourceUid && resourceVersion}
		<YamlDraftPanel
			{clusterId}
			resource={kind}
			{apiVersion}
			kindName={resourceKindName}
			{namespace}
			{name}
			currentUid={resourceUid}
			currentResourceVersion={resourceVersion}
			{actionsEnabled}
			{clusterProtected}
			onEditStart={onClearDraftPreview}
			onOpenPreview={onOpenDraftPreview}
		/>
	{/if}

	{#if canConfigHistory && kind}
		<YamlConfigHistoryPanel
			{clusterId}
			{kind}
			{apiVersion}
			kindName={resourceKindName}
			{namespace}
			{name}
			currentUid={resourceUid}
			currentResourceVersion={resourceVersion}
		/>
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
					<span>{displayedErrorTitle}</span>
				</div>
				<div class="yaml-error-msg">{displayedError}</div>
				{#if displayedErrorRetryable}
					<button type="button" class="hdr-btn" aria-label={t(loc, 'refresh')}
					onclick={handleRefresh}>
						{t(loc, 'retryShort')}
					</button>
				{/if}
			</div>
		{:else}
			<ErrorState
				type={errorType}
				title={errorInfo ? displayedErrorTitle : undefined}
				message={displayedError || undefined}
				actionLabel={displayedErrorRetryable ? t(loc, 'retryShort') : undefined}
				onAction={displayedErrorRetryable ? handleRefresh : undefined}
			/>
		{/if}
	{:else if compareOpen && canCompare}
		{#if !compareLoadedTarget}
			<div class="yaml-state" role="status">
				{#if compareListLoading}
					{tr(loc, 'Загрузка списка ресурсов...', 'Loading resource list...')}
				{:else if compareCandidates.length === 0 && !compareListError}
					{tr(
						loc,
						isNamespacedKind
							? 'В этом namespace нет других ресурсов этого типа. Измените namespace для сравнения.'
							: 'В кластере нет других ресурсов этого типа для сравнения.',
						isNamespacedKind
							? 'No other resources of this kind in this namespace. Change namespace to compare.'
							: 'No other resources of this kind in this cluster to compare.'
					)}
				{:else}
					{tr(loc, 'Выберите ресурс выше для сравнения YAML.', 'Select a resource above to compare YAML.')}
				{/if}
			</div>
		{:else if compareYamlLoading}
			<div class="yaml-state" role="status">
				{tr(loc, 'Загрузка YAML для сравнения...', 'Loading comparison YAML...')}
			</div>
		{:else if compareYamlError}
			<div class="yaml-error-banner" role="alert">
				<div class="yaml-error-head">
					<AlertTriangle size={15} style="flex-shrink: 0;" />
					<span>{displayedCompareTitle}</span>
				</div>
				<div class="yaml-error-msg">{displayedCompareError}</div>
				{#if displayedCompareRetryable}
					<button
						type="button"
						class="hdr-btn"
						onclick={() => compareLoadedTarget && void loadCompareYaml(compareLoadedTarget.namespace, compareLoadedTarget.name)}
					>
						{t(loc, 'retryShort')}
					</button>
				{/if}
			</div>
		{:else if diffResult}
			<div class="yaml-diff-shell" data-testid="yaml-diff-view">
				<div class="yaml-diff-summary" data-testid="yaml-compare-summary" role="status" aria-live="polite">
					<div class="yaml-diff-pair">
						<span class="yaml-diff-side yaml-diff-side-left" title={currentDisplayLabel}>
							<span class="yaml-diff-side-mark" aria-hidden="true">-</span>
							<span class="sr-only">{tr(loc, 'Текущий:', 'Current:')}</span>
							<span class="yaml-diff-side-name">{currentDisplayLabel}</span>
						</span>
						<span class="yaml-diff-arrow" aria-hidden="true">→</span>
						<span class="yaml-diff-side yaml-diff-side-right" title={targetDisplayLabel}>
							<span class="yaml-diff-side-mark" aria-hidden="true">+</span>
							<span class="sr-only">{tr(loc, 'Сравниваемый:', 'Target:')}</span>
							<span class="yaml-diff-side-name">{targetDisplayLabel}</span>
						</span>
					</div>
					{#if diffResult.status !== 'too-large'}
						<div class="yaml-diff-counts tabular-num">
							<span class="yaml-diff-stat yaml-diff-stat-add" data-testid="yaml-diff-added">
								+{diffResult.addedCount}<span class="sr-only"> {tr(loc, 'добавлено', 'added')}</span>
							</span>
							<span class="yaml-diff-stat yaml-diff-stat-rem" data-testid="yaml-diff-removed">
								-{diffResult.removedCount}<span class="sr-only"> {tr(loc, 'удалено', 'removed')}</span>
							</span>

						</div>
					{/if}
				</div>

				{#if diffResult.status === 'equal'}
					<div class="yaml-state" role="status">
						{tr(
							loc,
							`Различий не найдено (${diffResult.leftLineCount} строк).`,
							`No differences found (${diffResult.leftLineCount} lines).`
						)}
					</div>
				{:else if diffResult.status === 'too-large'}
					<div class="yaml-diff-notice" role="status">
						<AlertTriangle size={14} aria-hidden="true" />
						<span>{diffLimitMessage}</span>
					</div>
				{:else}
					<div class="yaml-diff-scroll" role="region" aria-label={tr(loc, 'Построчное сравнение YAML', 'Line-by-line YAML diff')}>
						<table class="yaml-diff-table">
							<thead class="sr-only">
								<tr>
									<th scope="col">{tr(loc, 'Строка текущего YAML', 'Current YAML line')}</th>
									<th scope="col">{tr(loc, 'Строка сравниваемого YAML', 'Target YAML line')}</th>
									<th scope="col">{tr(loc, 'Изменение', 'Change')}</th>
									<th scope="col">{tr(loc, 'Содержимое', 'Content')}</th>
								</tr>
							</thead>
							<tbody>
								{#each displayedDiff.hunks as hunk, hIdx (hIdx)}
									<tr class="yaml-diff-hunk">
										<td colspan="4">{hunk.header}</td>
									</tr>
									{#each hunk.lines as line, lIdx (lIdx)}
										<tr
											class="yaml-diff-row"
											class:yaml-diff-added={line.type === 'added'}
											class:yaml-diff-removed={line.type === 'removed'}
											class:yaml-diff-context={line.type === 'context'}
											data-diff-type={line.type}
										>
											<td class="yaml-diff-ln">{line.leftLine ?? ''}</td>
											<td class="yaml-diff-ln">{line.rightLine ?? ''}</td>
											<td class="yaml-diff-mark">
												{#if line.type === 'added'}
													<span aria-hidden="true">+</span>
													<span class="sr-only">{tr(loc, 'Добавлено', 'Added')}</span>
												{:else if line.type === 'removed'}
													<span aria-hidden="true">-</span>
													<span class="sr-only">{tr(loc, 'Удалено', 'Removed')}</span>
												{:else}
													<span class="sr-only">{tr(loc, 'Контекст', 'Context')}</span>
												{/if}
											</td>
											<td class="yaml-diff-code" class:yaml-diff-wrap={isWrap}>{line.text}</td>
										</tr>
									{/each}
								{/each}
							</tbody>
						</table>
					</div>
					{#if displayedDiff.truncated}
						<div class="yaml-diff-truncated" role="status">
							{tr(
								loc,
								`Отображены первые ${MAX_RENDERED_DIFF_LINES} из ${displayedDiff.totalLines} строк diff.`,
								`Showing first ${MAX_RENDERED_DIFF_LINES} of ${displayedDiff.totalLines} diff lines.`
							)}
						</div>
					{/if}
				{/if}
			</div>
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
		>{#if displayPieces}{#each displayPieces as piece, idx (idx)}{#if piece.matchIndex !== null}<mark
						class="yaml-match"
						class:active={piece.matchIndex === safeActiveMatchIdx}
						data-yaml-match-active={piece.matchIndex === safeActiveMatchIdx ? 'true' : undefined}
					>{#each piece.tokens as tok, tIdx (tIdx)}{#if tok.kind === 'plain'}{tok.text}{:else}<span
								class:yaml-tok-key={tok.kind === 'key'}
								class:yaml-tok-string={tok.kind === 'string'}
								class:yaml-tok-number={tok.kind === 'number'}
								class:yaml-tok-boolean={tok.kind === 'boolean'}
								class:yaml-tok-null={tok.kind === 'null'}
								class:yaml-tok-comment={tok.kind === 'comment'}
								class:yaml-tok-punctuation={tok.kind === 'punctuation'}
								class:yaml-tok-directive={tok.kind === 'directive'}
							>{tok.text}</span>{/if}{/each}</mark>{:else if piece.kind === 'plain'}{piece.text}{:else}<span
						class:yaml-tok-key={piece.kind === 'key'}
						class:yaml-tok-string={piece.kind === 'string'}
						class:yaml-tok-number={piece.kind === 'number'}
						class:yaml-tok-boolean={piece.kind === 'boolean'}
						class:yaml-tok-null={piece.kind === 'null'}
						class:yaml-tok-comment={piece.kind === 'comment'}
						class:yaml-tok-punctuation={piece.kind === 'punctuation'}
						class:yaml-tok-directive={piece.kind === 'directive'}
					>{piece.text}</span>{/if}{/each}{:else}{#each yamlTokens as tok, idx (idx)}{#if tok.kind === 'plain'}{tok.text}{:else}<span
						class:yaml-tok-key={tok.kind === 'key'}
						class:yaml-tok-string={tok.kind === 'string'}
						class:yaml-tok-number={tok.kind === 'number'}
						class:yaml-tok-boolean={tok.kind === 'boolean'}
						class:yaml-tok-null={tok.kind === 'null'}
						class:yaml-tok-comment={tok.kind === 'comment'}
						class:yaml-tok-punctuation={tok.kind === 'punctuation'}
						class:yaml-tok-directive={tok.kind === 'directive'}
					>{tok.text}</span>{/if}{/each}{/if}</pre>
	{/if}
</div>

<style>
	.yaml-content { container: yaml / inline-size; }
	.yaml-toolbar-actions { gap: 4px; }
	.yaml-toolbar-actions .hdr-btn:not([aria-pressed='true']) { background: transparent; border-color: transparent; }
	.yaml-toolbar-actions .hdr-btn:not(:disabled):hover { background: var(--bg-hover); }
	@container yaml (max-width: 650px) {
		.yaml-toolbar-title { display: none; }
		.yaml-toolbar-actions .hdr-btn { padding-inline: 6px; }
		.yaml-toolbar-actions .hdr-btn:last-child span { display: none; }
	}
	@container yaml (max-width: 405px) {
		.yaml-toolbar-actions .hdr-btn:has(svg):not([data-testid="yaml-compare-toggle"]) span { display: none; }
	}

	/* Safe syntax tokens tuned for --bg-logs (always dark surface in light & dark themes) */
	.yaml-tok-key {
		color: var(--logs-accent);
	}

	.yaml-tok-string {
		color: #9cd6be;
	}

	.yaml-tok-number {
		color: var(--logs-warn);
	}

	.yaml-tok-boolean {
		color: #a792e8;
	}

	.yaml-tok-null {
		color: var(--logs-text-muted);
		font-style: italic;
	}

	.yaml-tok-comment {
		color: var(--logs-text-muted);
		font-style: italic;
	}

	.yaml-tok-punctuation {
		color: var(--logs-text-muted);
	}

	.yaml-tok-directive {
		color: var(--logs-error);
	}

	mark.yaml-match.active span {
		color: inherit;
		font-style: inherit;
	}

	/* Compact neutral YAML compare bar & diff view (theme tokens for dark/light) */
	.yaml-compare-bar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 8px;
		padding: 6px 12px;
		background: var(--bg-subtle);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		margin-bottom: 8px;
		min-width: 0;
	}

	.yaml-console .yaml-compare-bar {
		margin-bottom: 0;
		padding: 6px 16px;
		border: 0;
		border-radius: 0;
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}

	.yaml-compare-field {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		min-width: 0;
		max-width: 100%;
	}

	.yaml-compare-field-grow {
		flex: 1 1 190px;
	}

	.yaml-compare-label {
		font-size: 11.5px;
		color: var(--text-muted);
		white-space: nowrap;
		flex-shrink: 0;
	}

	.yaml-compare-ns-wrap {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		min-width: 0;
	}

	.yaml-compare-input,
	.yaml-compare-select {
		height: 26px;
		min-width: 0;
		padding: 0 8px;
		background: var(--bg-main);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-bright);
		font-family: var(--font-mono);
		font-size: 12px;
		outline: none;
	}

	.yaml-compare-input {
		width: 136px;
		max-width: 100%;
	}

	.yaml-compare-select {
		flex: 1 1 140px;
		width: 100%;
		max-width: 340px;
		cursor: pointer;
	}

	.yaml-compare-select:disabled {
		opacity: 0.55;
		cursor: not-allowed;
	}

	.yaml-compare-input:focus-visible,
	.yaml-compare-select:focus-visible {
		border-color: var(--focus-color);
		box-shadow: 0 0 0 2px var(--focus-ring);
	}

	.yaml-compare-icon-btn {
		padding: 0 6px;
		min-width: 26px;
		height: 26px;
		flex-shrink: 0;
	}

	.yaml-compare-subrow {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 6px 8px;
		flex: 1 0 100%;
		min-width: 0;
		padding-top: 4px;
		border-top: 1px solid var(--border-subtle);
	}

	.yaml-compare-hint {
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
	}

	.yaml-compare-hint-error {
		color: var(--status-error);
	}

	.yaml-compare-manual {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		min-width: 0;
		flex: 0 1 260px;
	}

	.yaml-compare-manual-input {
		flex: 1 1 140px;
		width: auto;
	}

	.yaml-diff-shell {
		display: flex;
		flex-direction: column;
		min-width: 0;
		min-height: 0;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		background: var(--bg-main);
		overflow: hidden;
	}

	.yaml-console .yaml-diff-shell {
		flex: 1;
		border: 0;
		border-radius: 0;
	}

	.yaml-diff-summary {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 6px 12px;
		padding: 6px 12px;
		background: var(--bg-subtle);
		border-bottom: 1px solid var(--border-subtle);
		font-size: 11.5px;
		flex-shrink: 0;
	}

	.yaml-console .yaml-diff-summary {
		padding: 6px 16px;
	}

	.yaml-diff-pair {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px 6px;
		min-width: 0;
		font-family: var(--font-mono);
	}

	.yaml-diff-side {
		display: inline-flex;
		align-items: baseline;
		gap: 4px;
		min-width: 0;
		max-width: 100%;
	}

	.yaml-diff-side-name {
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.yaml-diff-side-left .yaml-diff-side-mark {
		color: var(--status-error);
		font-weight: 600;
	}

	.yaml-diff-side-right .yaml-diff-side-mark {
		color: var(--status-running);
		font-weight: 600;
	}

	.yaml-diff-arrow {
		color: var(--text-dim);
	}

	.yaml-diff-counts {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.yaml-diff-stat { font: 500 11.5px var(--font-mono); }
	.yaml-diff-stat-add { color: var(--status-running); }
	.yaml-diff-stat-rem { color: var(--status-error); }

	.yaml-diff-notice {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 12px 16px;
		color: var(--status-warn);
		font-size: 12px;
	}

	.yaml-diff-scroll {
		flex: 1;
		min-width: 0;
		min-height: 0;
		overflow: auto;
	}

	.yaml-diff-table {
		width: 100%;
		border-collapse: collapse;
		font-family: var(--font-mono);
		font-size: 12px;
		line-height: 1.45;
		color: var(--text);
	}

	.yaml-diff-hunk td {
		padding: 3px 10px;
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 11px;
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border-subtle);
		user-select: none;
	}

	.yaml-diff-hunk:first-child td {
		border-top: 0;
	}

	.yaml-diff-context .yaml-diff-ln:first-child {
		border-left: 2px solid transparent;
	}

	.yaml-diff-added {
		background: var(--badge-success-bg);
		color: var(--text-bright);
	}

	.yaml-diff-added .yaml-diff-ln:first-child {
		border-left: 2px solid var(--status-running);
	}

	.yaml-diff-added .yaml-diff-mark {
		color: var(--status-running);
	}

	.yaml-diff-removed {
		background: var(--badge-danger-bg);
		color: var(--text-bright);
	}

	.yaml-diff-removed .yaml-diff-ln:first-child {
		border-left: 2px solid var(--status-error);
	}

	.yaml-diff-removed .yaml-diff-mark {
		color: var(--status-error);
	}

	.yaml-diff-ln {
		width: 1%;
		min-width: 38px;
		padding: 0 6px;
		text-align: right;
		font-variant-numeric: tabular-nums;
		color: var(--text-dim);
		background: var(--bg-subtle);
		border-right: 1px solid var(--border-subtle);
		user-select: none;
		vertical-align: top;
	}

	.yaml-diff-ln::before {
		content: '\200b';
	}

	.yaml-diff-mark {
		width: 1%;
		min-width: 20px;
		padding: 0 4px;
		text-align: center;
		font-weight: 600;
		user-select: none;
		vertical-align: top;
	}

	.yaml-diff-code {
		padding: 0 10px 0 4px;
		white-space: pre;
		vertical-align: top;
		user-select: text;
	}

	.yaml-diff-code.yaml-diff-wrap {
		white-space: pre-wrap;
		overflow-wrap: anywhere;
	}

	.yaml-diff-truncated {
		padding: 6px 12px;
		font-size: 11.5px;
		color: var(--text-muted);
		background: var(--bg-subtle);
		border-top: 1px solid var(--border-subtle);
		flex-shrink: 0;
	}

	@media (max-width: 768px) {
		.yaml-compare-field {
			flex: 1 1 100%;
		}

		.yaml-compare-ns-wrap,
		.yaml-compare-input,
		.yaml-compare-select,
		.yaml-compare-manual {
			flex: 1 1 auto;
			max-width: 100%;
		}

		.yaml-compare-input,
		.yaml-compare-select {
			min-height: 36px;
		}
	}
</style>
