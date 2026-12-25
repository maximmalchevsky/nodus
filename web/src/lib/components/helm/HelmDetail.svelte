<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import { get } from 'svelte/store';
	import { beforeNavigate } from '$app/navigation';
	import {
		AlertTriangle,
		ArrowLeft,
		Clock,
		Eye,
		EyeOff,
		GitCompare,
		Lock,
		RefreshCw,
		RotateCcw,
		ShieldAlert,
		Trash2,
		Upload
	} from '@lucide/svelte';
	import { ApiClientError } from '../../api/client';
	import {
		getHelmHistory,
		revealHelm,
		type HelmAction,
		type HelmAnyAction,
		type HelmRelease
	} from '../../api/helm';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '../../stores/clusters';
	import { activeClusterProtection } from '../../stores/protection';
	import { computeYamlDiff, type YamlDiffLine, type YamlDiffResult } from '../../resources/yamlDiff';
	import { localeStore, tr } from '../../i18n';
	import HelmActionDialog from './HelmActionDialog.svelte';
	import HelmChartDialog from './HelmChartDialog.svelte';
	import {
		HELM_MAX_DIFF_DISPLAY_LINES,
		HELM_REVEAL_TTL_MS,
		backToHelmListHref,
		canRollbackHelm,
		canUninstallHelm,
		canUpgradeHelm,
		formatHelmChart,
		formatHelmUpdated,
		helmDiffScopeKey,
		helmErrorMessage,
		helmRevealScopeKey,
		helmStatusClass,
		isHelmCurrentActionable,
		isValidTimestamp,
		pickDiffRevisions,
		pickSelectedRevision,
		sortHelmHistoryLatestFirst,
		type HelmDetailTab,
		type HelmSection
	} from './helmDetail';

	interface Props {
		clusterId: string;
		namespace: string;
		name: string;
		listNamespace?: string | null;
	}

	interface RevealedState {
		key: string;
		section: HelmSection;
		revision: number;
		yaml: string;
		expiresAt: number;
		timeLeft: number;
	}

	interface RevealedDiffState {
		key: string;
		section: HelmSection;
		fromRevision: number;
		toRevision: number;
		result: YamlDiffResult;
		expiresAt: number;
		timeLeft: number;
	}

	interface DialogState {
		scopeKey: string;
		action: HelmAction;
		current: HelmRelease;
		target: HelmRelease | null;
	}

	interface UpgradeDialogState {
		scopeKey: string;
		current: HelmRelease;
	}

	const TABS: readonly HelmDetailTab[] = ['values', 'manifest', 'diff'];

	let { clusterId, namespace, name, listNamespace = null }: Props = $props();

	let loc = $derived($localeStore);
	let hasValidParams = $derived(Boolean(clusterId && namespace && name));
	let backHref = $derived(backToHelmListHref(clusterId, namespace, listNamespace));

	let history = $state<HelmRelease[]>([]);
	let historyScopeKey = $state('');
	let actionsAllowed = $state(false);
	let loading = $state(true);
	let historyErrorRaw = $state<unknown>(null);
	let historyError = $derived(
		historyErrorRaw ? helmErrorMessage(historyErrorRaw, loc, 'history') : null
	);
	let lastActionDone = $state<HelmAnyAction | null>(null);

	let selectedRevision = $state<number | null>(null);
	let activeTab = $state<HelmDetailTab>('values');
	let wrapYaml = $state(true);

	let diffSection = $state<HelmSection>('values');
	let diffFromRevision = $state<number | null>(null);
	let diffToRevision = $state<number | null>(null);

	// Strictly local in-memory state. Never persisted, cached, or placed in stores/URLs.
	let revealed = $state<RevealedState | null>(null);
	let revealing = $state(false);
	let revealErrorRaw = $state<unknown>(null);
	let revealError = $derived(
		revealErrorRaw ? helmErrorMessage(revealErrorRaw, loc, 'reveal') : null
	);

	let revealedDiff = $state<RevealedDiffState | null>(null);
	let revealingDiff = $state(false);
	let diffErrorRaw = $state<unknown>(null);
	let diffError = $derived(
		diffErrorRaw ? helmErrorMessage(diffErrorRaw, loc, 'reveal') : null
	);

	let dialogState = $state<DialogState | null>(null);
	let upgradeDialogState = $state<UpgradeDialogState | null>(null);

	let historyTableEl = $state<HTMLDivElement | null>(null);
	let dialogTriggerEl: HTMLElement | null = null;
	let disposed = false;
	let historyGen = 0;
	let historyController: AbortController | null = null;
	let revealGen = 0;
	let revealController: AbortController | null = null;
	let diffGen = 0;
	let diffController: AbortController | null = null;
	let clearTimer: ReturnType<typeof setTimeout> | null = null;
	let tickInterval: ReturnType<typeof setInterval> | null = null;
	let diffClearTimer: ReturnType<typeof setTimeout> | null = null;
	let diffTickInterval: ReturnType<typeof setInterval> | null = null;
	let lastRouteKey = '';

	let clusterProtected = $derived($activeClusterProtection?.protected === true);
	let currentRouteKey = $derived(JSON.stringify([clusterId, namespace, name]));
	let inCurrentScope = $derived(hasValidParams && historyScopeKey === currentRouteKey);
	let currentRelease = $derived<HelmRelease | null>(inCurrentScope ? (history[0] ?? null) : null);
	let selectedRelease = $derived<HelmRelease | null>(
		inCurrentScope
			? (history.find((item) => item.revision === selectedRevision) ?? history[0] ?? null)
			: null
	);
	let diffFromRelease = $derived<HelmRelease | null>(
		inCurrentScope && diffFromRevision !== null
			? (history.find((item) => item.revision === diffFromRevision) ?? null)
			: null
	);
	let diffToRelease = $derived<HelmRelease | null>(
		inCurrentScope && diffToRevision !== null
			? (history.find((item) => item.revision === diffToRevision) ?? null)
			: null
	);
	let showActionsColumn = $derived(actionsAllowed && isHelmCurrentActionable(currentRelease));
	let uninstallAllowed = $derived(canUninstallHelm(actionsAllowed, currentRelease));
	let upgradeAllowed = $derived(canUpgradeHelm(actionsAllowed, currentRelease));
	let activeSection = $derived<HelmSection>(activeTab === 'manifest' ? 'manifest' : 'values');
	let currentScopeKey = $derived(
		selectedRelease && activeTab !== 'diff'
			? helmRevealScopeKey(clusterId, selectedRelease, activeSection)
			: ''
	);
	let currentDiffScopeKey = $derived(
		diffFromRelease && diffToRelease && diffFromRelease.revision !== diffToRelease.revision
			? helmDiffScopeKey(clusterId, diffFromRelease, diffToRelease, diffSection)
			: ''
	);
	let activeRevealed = $derived(
		inCurrentScope && !loading && revealed && currentScopeKey && revealed.key === currentScopeKey
			? revealed
			: null
	);
	let activeRevealedDiff = $derived(
		inCurrentScope &&
			!loading &&
			revealedDiff &&
			currentDiffScopeKey &&
			revealedDiff.key === currentDiffScopeKey
			? revealedDiff
			: null
	);
	let displayedDiffHunks = $derived.by(() => {
		const res = activeRevealedDiff?.result;
		if (!res || res.status !== 'changed') {
			return { hunks: [] as { header: string; lines: YamlDiffLine[] }[], truncated: false, total: 0 };
		}
		const hunks: { header: string; lines: YamlDiffLine[] }[] = [];
		let shown = 0;
		let total = 0;
		for (const hunk of res.hunks) {
			total += hunk.lines.length;
			if (shown < HELM_MAX_DIFF_DISPLAY_LINES) {
				const sliceLen = HELM_MAX_DIFF_DISPLAY_LINES - shown;
				hunks.push({
					header: `@@ -${hunk.leftStart},${hunk.leftCount} +${hunk.rightStart},${hunk.rightCount} @@`,
					lines: hunk.lines.slice(0, sliceLen)
				});
				shown += Math.min(hunk.lines.length, sliceLen);
			}
		}
		return { hunks, truncated: total > HELM_MAX_DIFF_DISPLAY_LINES, total };
	});
	let activeTabLabel = $derived(activeSection === 'values' ? 'Values' : 'Manifest');
	let diffSectionLabel = $derived(diffSection === 'values' ? 'Values' : 'Manifest');
	let historyNotFound = $derived(
		historyErrorRaw instanceof ApiClientError && historyErrorRaw.status === 404
	);

	function clearRevealTimers() {
		if (clearTimer !== null) {
			clearTimeout(clearTimer);
			clearTimer = null;
		}
		if (tickInterval !== null) {
			clearInterval(tickInterval);
			tickInterval = null;
		}
	}

	function clearDiffTimers() {
		if (diffClearTimer !== null) {
			clearTimeout(diffClearTimer);
			diffClearTimer = null;
		}
		if (diffTickInterval !== null) {
			clearInterval(diffTickInterval);
			diffTickInterval = null;
		}
	}

	function clearRevealedDiff() {
		diffGen++;
		if (diffController) {
			diffController.abort();
			diffController = null;
		}
		clearDiffTimers();
		revealedDiff = null;
		revealingDiff = false;
		diffErrorRaw = null;
	}

	function clearRevealedYaml() {
		revealGen++;
		if (revealController) {
			revealController.abort();
			revealController = null;
		}
		clearRevealTimers();
		revealed = null;
		revealing = false;
		revealErrorRaw = null;
		clearRevealedDiff();
	}

	function checkRevealExpiry() {
		if (revealed) {
			const remainingMs = revealed.expiresAt - Date.now();
			if (remainingMs <= 0) {
				revealGen++;
				if (revealController) {
					revealController.abort();
					revealController = null;
				}
				clearRevealTimers();
				revealed = null;
				revealing = false;
				revealErrorRaw = null;
			} else {
				const nextLeft = Math.max(1, Math.ceil(remainingMs / 1000));
				if (revealed.timeLeft !== nextLeft) {
					revealed = { ...revealed, timeLeft: nextLeft };
				}
			}
		} else {
			clearRevealTimers();
		}
		if (revealedDiff) {
			const remainingMs = revealedDiff.expiresAt - Date.now();
			if (remainingMs <= 0) {
				clearRevealedDiff();
			} else {
				const nextLeft = Math.max(1, Math.ceil(remainingMs / 1000));
				if (revealedDiff.timeLeft !== nextLeft) {
					revealedDiff = { ...revealedDiff, timeLeft: nextLeft };
				}
			}
		} else {
			clearDiffTimers();
		}
	}

	function isDocumentHidden(): boolean {
		return (
			typeof document !== 'undefined' &&
			(document.hidden || document.visibilityState === 'hidden')
		);
	}

	async function loadHistory(options: { preferLatest?: boolean; preserveActionNotice?: boolean } = {}) {
		const reqClusterId = clusterId;
		const reqNamespace = namespace;
		const reqName = name;
		const reqRouteKey = JSON.stringify([reqClusterId, reqNamespace, reqName]);
		const reqValidParams = Boolean(reqClusterId && reqNamespace && reqName);

		clearRevealedYaml();
		dialogState = null;
		upgradeDialogState = null;
		dialogTriggerEl = null;
		if (!options.preserveActionNotice) {
			lastActionDone = null;
		}
		if (!reqValidParams || disposed) {
			historyGen++;
			historyController?.abort();
			historyController = null;
			history = [];
			historyScopeKey = '';
			actionsAllowed = false;
			selectedRevision = null;
			diffFromRevision = null;
			diffToRevision = null;
			historyErrorRaw = null;
			loading = false;
			return;
		}
		const gen = ++historyGen;
		historyController?.abort();
		const controller = new AbortController();
		historyController = controller;
		loading = true;
		historyErrorRaw = null;

		try {
			const res = await getHelmHistory(reqClusterId, reqNamespace, reqName, controller.signal);
			if (
				disposed ||
				gen !== historyGen ||
				controller.signal.aborted ||
				reqRouteKey !== currentRouteKey
			) {
				return;
			}
			const sorted = sortHelmHistoryLatestFirst(res.items ?? []);
			history = sorted;
			historyScopeKey = reqRouteKey;
			actionsAllowed = Boolean(res.actions);
			selectedRevision = pickSelectedRevision(
				sorted,
				selectedRevision,
				Boolean(options.preferLatest)
			);
			const nextDiff = pickDiffRevisions(
				sorted,
				diffFromRevision,
				diffToRevision,
				Boolean(options.preferLatest)
			);
			diffFromRevision = nextDiff.from;
			diffToRevision = nextDiff.to;
		} catch (err: unknown) {
			if (
				disposed ||
				gen !== historyGen ||
				controller.signal.aborted ||
				reqRouteKey !== currentRouteKey
			) {
				return;
			}
			if (err instanceof Error && err.name === 'AbortError') return;
			history = [];
			historyScopeKey = reqRouteKey;
			actionsAllowed = false;
			selectedRevision = null;
			diffFromRevision = null;
			diffToRevision = null;
			historyErrorRaw = err;
		} finally {
			if (!disposed && gen === historyGen) {
				clearRevealedYaml();
				dialogState = null;
				upgradeDialogState = null;
				dialogTriggerEl = null;
				historyController = null;
				loading = false;
			}
		}
	}

	function selectRevision(revision: number) {
		if (selectedRevision === revision) return;
		clearRevealedYaml();
		selectedRevision = revision;
	}

	function selectTab(next: HelmDetailTab) {
		if (activeTab === next) return;
		clearRevealedYaml();
		activeTab = next;
	}

	function setDiffSection(next: HelmSection) {
		if (diffSection === next) return;
		clearRevealedDiff();
		diffSection = next;
	}

	function setDiffFromRevision(value: string) {
		const parsed = Number.parseInt(value, 10);
		if (!Number.isFinite(parsed) || diffFromRevision === parsed) return;
		clearRevealedDiff();
		diffFromRevision = parsed;
	}

	function setDiffToRevision(value: string) {
		const parsed = Number.parseInt(value, 10);
		if (!Number.isFinite(parsed) || diffToRevision === parsed) return;
		clearRevealedDiff();
		diffToRevision = parsed;
	}

	async function executeReveal() {
		if (activeTab === 'diff') return;
		const release = selectedRelease;
		const section: HelmSection = activeTab;
		const reqClusterId = clusterId;
		const reqRouteKey = currentRouteKey;
		if (
			disposed ||
			!hasValidParams ||
			loading ||
			!inCurrentScope ||
			!release ||
			!reqClusterId ||
			revealing
		) {
			return;
		}
		if (isDocumentHidden()) {
			clearRevealedYaml();
			return;
		}
		const expectedKey = helmRevealScopeKey(reqClusterId, release, section);
		clearRevealedYaml();
		const gen = revealGen;
		const controller = new AbortController();
		revealController = controller;
		revealing = true;
		revealErrorRaw = null;

		try {
			const res = await revealHelm(reqClusterId, release, section, controller.signal);
			if (disposed || gen !== revealGen || controller.signal.aborted) return;
			if (loading || !hasValidParams || !inCurrentScope || isDocumentHidden()) {
				clearRevealedYaml();
				return;
			}
			if (
				reqRouteKey !== currentRouteKey ||
				!selectedRelease ||
				activeTab !== section ||
				helmRevealScopeKey(clusterId, selectedRelease, activeTab) !== expectedKey
			) {
				clearRevealedYaml();
				return;
			}
			const expiresAt = Date.now() + HELM_REVEAL_TTL_MS;
			revealed = {
				key: expectedKey,
				section,
				revision: release.revision,
				yaml: typeof res.yaml === 'string' ? res.yaml : '',
				expiresAt,
				timeLeft: Math.ceil(HELM_REVEAL_TTL_MS / 1000)
			};
			clearTimer = setTimeout(() => {
				if (gen === revealGen) clearRevealedYaml();
			}, HELM_REVEAL_TTL_MS);
			tickInterval = setInterval(() => {
				if (gen === revealGen) checkRevealExpiry();
			}, 1000);
		} catch (err: unknown) {
			if (disposed || gen !== revealGen || controller.signal.aborted) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			revealErrorRaw = err;
		} finally {
			if (!disposed && gen === revealGen) {
				revealController = null;
				revealing = false;
			}
		}
	}

	async function executeDiffReveal() {
		const fromRel = diffFromRelease;
		const toRel = diffToRelease;
		const section = diffSection;
		const reqClusterId = clusterId;
		const reqRouteKey = currentRouteKey;
		if (
			disposed ||
			!hasValidParams ||
			loading ||
			!inCurrentScope ||
			!fromRel ||
			!toRel ||
			fromRel.revision === toRel.revision ||
			!reqClusterId ||
			revealingDiff
		) {
			return;
		}
		if (isDocumentHidden()) {
			clearRevealedDiff();
			return;
		}
		const expectedKey = helmDiffScopeKey(reqClusterId, fromRel, toRel, section);
		clearRevealedDiff();
		const gen = diffGen;
		const controller = new AbortController();
		diffController = controller;
		revealingDiff = true;
		diffErrorRaw = null;

		try {
			const [fromRes, toRes] = await Promise.all([
				revealHelm(reqClusterId, fromRel, section, controller.signal),
				revealHelm(reqClusterId, toRel, section, controller.signal)
			]);
			if (disposed || gen !== diffGen || controller.signal.aborted) return;
			if (loading || !hasValidParams || !inCurrentScope || isDocumentHidden()) {
				clearRevealedDiff();
				return;
			}
			if (
				reqRouteKey !== currentRouteKey ||
				diffSection !== section ||
				currentDiffScopeKey !== expectedKey
			) {
				clearRevealedDiff();
				return;
			}
			// Compute diff immediately and avoid keeping raw YAML strings in component state.
			const result = computeYamlDiff(
				typeof fromRes.yaml === 'string' ? fromRes.yaml : '',
				typeof toRes.yaml === 'string' ? toRes.yaml : ''
			);
			const expiresAt = Date.now() + HELM_REVEAL_TTL_MS;
			revealedDiff = {
				key: expectedKey,
				section,
				fromRevision: fromRel.revision,
				toRevision: toRel.revision,
				result,
				expiresAt,
				timeLeft: Math.ceil(HELM_REVEAL_TTL_MS / 1000)
			};
			diffClearTimer = setTimeout(() => {
				if (gen === diffGen) clearRevealedDiff();
			}, HELM_REVEAL_TTL_MS);
			diffTickInterval = setInterval(() => {
				if (gen === diffGen) checkRevealExpiry();
			}, 1000);
		} catch (err: unknown) {
			controller.abort();
			clearDiffTimers();
			revealedDiff = null;
			if (disposed || gen !== diffGen) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			diffErrorRaw = err;
			diffClearTimer = setTimeout(() => {
				if (gen === diffGen && !revealedDiff) {
					diffErrorRaw = null;
				}
			}, HELM_REVEAL_TTL_MS);
		} finally {
			if (!disposed && gen === diffGen) {
				diffController = null;
				revealingDiff = false;
			}
		}
	}

	function openRollbackDialog(target: HelmRelease, event: MouseEvent) {
		event.stopPropagation();
		if (
			disposed ||
			!hasValidParams ||
			loading ||
			clusterProtected ||
			!inCurrentScope ||
			!canRollbackHelm(actionsAllowed, currentRelease, target) ||
			!currentRelease
		) {
			return;
		}
		clearRevealedYaml();
		upgradeDialogState = null;
		dialogTriggerEl = event.currentTarget as HTMLElement | null;
		dialogState = {
			scopeKey: currentRouteKey,
			action: 'rollback',
			current: currentRelease,
			target
		};
	}

	function openUninstallDialog(event: MouseEvent) {
		if (
			disposed ||
			!hasValidParams ||
			loading ||
			clusterProtected ||
			!inCurrentScope ||
			!canUninstallHelm(actionsAllowed, currentRelease) ||
			!currentRelease
		) {
			return;
		}
		clearRevealedYaml();
		upgradeDialogState = null;
		dialogTriggerEl = event.currentTarget as HTMLElement | null;
		dialogState = {
			scopeKey: currentRouteKey,
			action: 'uninstall',
			current: currentRelease,
			target: null
		};
	}

	function openUpgradeDialog(event: MouseEvent) {
		if (
			disposed ||
			!hasValidParams ||
			loading ||
			clusterProtected ||
			!inCurrentScope ||
			!canUpgradeHelm(actionsAllowed, currentRelease) ||
			!currentRelease
		) {
			return;
		}
		clearRevealedYaml();
		dialogState = null;
		dialogTriggerEl = event.currentTarget as HTMLElement | null;
		upgradeDialogState = {
			scopeKey: currentRouteKey,
			current: currentRelease
		};
	}

	function restoreDialogFocus() {
		const el = dialogTriggerEl;
		dialogTriggerEl = null;
		if (el && el.isConnected) {
			void tick().then(() => {
				if (el.isConnected) el.focus({ preventScroll: true });
			});
		}
	}

	function handleDialogClose() {
		dialogState = null;
		restoreDialogFocus();
	}

	function handleUpgradeDialogClose() {
		upgradeDialogState = null;
		restoreDialogFocus();
	}

	function handleDialogDone() {
		const completedAction = dialogState?.action ?? null;
		dialogState = null;
		dialogTriggerEl = null;
		lastActionDone = completedAction;
		void loadHistory({ preferLatest: true, preserveActionNotice: true });
	}

	function handleUpgradeDialogDone() {
		upgradeDialogState = null;
		dialogTriggerEl = null;
		lastActionDone = 'upgrade';
		void loadHistory({ preferLatest: true, preserveActionNotice: true });
	}

	async function handleTabKeydown(tab: HelmDetailTab, event: KeyboardEvent) {
		const idx = TABS.indexOf(tab);
		if (idx === -1) return;
		let nextIdx = -1;
		if (event.key === 'ArrowRight') nextIdx = (idx + 1) % TABS.length;
		else if (event.key === 'ArrowLeft') nextIdx = (idx - 1 + TABS.length) % TABS.length;
		else if (event.key === 'Home') nextIdx = 0;
		else if (event.key === 'End') nextIdx = TABS.length - 1;
		if (nextIdx === -1) return;
		event.preventDefault();
		const nextTab = TABS[nextIdx];
		selectTab(nextTab);
		await tick();
		document.getElementById(`helm-tab-${nextTab}`)?.focus({ preventScroll: true });
	}

	function handleRevisionKeydown(idx: number, event: KeyboardEvent) {
		if (!history.length) return;
		let nextIdx = -1;
		if (event.key === 'ArrowDown') nextIdx = Math.min(history.length - 1, idx + 1);
		else if (event.key === 'ArrowUp') nextIdx = Math.max(0, idx - 1);
		else if (event.key === 'Home') nextIdx = 0;
		else if (event.key === 'End') nextIdx = history.length - 1;
		if (nextIdx === -1) return;
		event.preventDefault();
		const target = history[nextIdx];
		if (!target) return;
		selectRevision(target.revision);
		const buttons = historyTableEl?.querySelectorAll<HTMLButtonElement>('button[data-helm-rev-btn]');
		buttons?.[nextIdx]?.focus({ preventScroll: true });
	}

	beforeNavigate(() => {
		clearRevealedYaml();
		upgradeDialogState = null;
	});

	$effect(() => {
		if (clusterProtected) {
			dialogState = null;
			upgradeDialogState = null;
		}
	});

	$effect(() => {
		const id = clusterId;
		if (!id || get(activeClusterId) !== id) {
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
		}
		if (id) {
			activeClusterId.set(id);
		}
		activeResourceCount.set(null);
		isCurrentResourceClusterScoped.set(true);
		return () => {
			isCurrentResourceClusterScoped.set(false);
		};
	});

	$effect(() => {
		const routeKey = currentRouteKey;
		if (routeKey === lastRouteKey) return;
		lastRouteKey = routeKey;
		untrack(() => {
			dialogState = null;
			upgradeDialogState = null;
			dialogTriggerEl = null;
			lastActionDone = null;
			history = [];
			historyScopeKey = '';
			actionsAllowed = false;
			selectedRevision = null;
			diffFromRevision = null;
			diffToRevision = null;
			historyErrorRaw = null;
			void loadHistory({ preferLatest: true });
		});
	});

	onMount(() => {
		const onVisibilityChange = () => {
			if (isDocumentHidden()) {
				clearRevealedYaml();
			} else {
				checkRevealExpiry();
			}
		};
		const onPageHide = () => {
			clearRevealedYaml();
		};
		document.addEventListener('visibilitychange', onVisibilityChange);
		window.addEventListener('pagehide', onPageHide);
		return () => {
			document.removeEventListener('visibilitychange', onVisibilityChange);
			window.removeEventListener('pagehide', onPageHide);
		};
	});

	onDestroy(() => {
		disposed = true;
		historyGen++;
		historyController?.abort();
		historyController = null;
		clearRevealedYaml();
	});
</script>

<section class="helm-detail" aria-labelledby="helm-detail-title">
	<header class="helm-header">
		<div class="helm-header-row">
			<div class="helm-heading-group">
				<a
					class="btn-back helm-back-link"
					href={backHref}
					aria-label={tr(loc, 'Назад к списку Helm-релизов', 'Back to Helm releases list')}
					title={tr(loc, 'Назад к списку Helm-релизов', 'Back to Helm releases list')}
				>
					<ArrowLeft size={14} aria-hidden="true" />
					<span>{tr(loc, 'К списку', 'Releases')}</span>
				</a>
				<h1 id="helm-detail-title" class="helm-title">{name || tr(loc, 'Helm-релиз', 'Helm release')}</h1>
				{#if namespace}
					<span class="helm-ns-tag">{namespace}</span>
				{/if}
			</div>

			<div class="helm-header-actions">
				{#if upgradeAllowed}
					<button
						type="button"
						class="btn btn-sm btn-primary helm-upgrade-btn"
						disabled={loading || clusterProtected}
						title={clusterProtected
							? tr(
									loc,
									'Кластер защищён от изменений. Отключите защиту в параметрах подключения.',
									'This cluster is protected against changes. Unlock it in connection settings.'
								)
							: tr(loc, 'Обновить релиз из локального .tgz', 'Upgrade release from local .tgz')}
						onclick={openUpgradeDialog}
					>
						<Upload size={13} aria-hidden="true" />
						<span>{tr(loc, 'Обновить чарт', 'Upgrade')}</span>
					</button>
				{/if}
				{#if uninstallAllowed}
					<button
						type="button"
						class="hdr-btn helm-uninstall-btn"
						disabled={loading || clusterProtected}
						title={clusterProtected
							? tr(
									loc,
									'Кластер защищён от изменений. Отключите защиту в параметрах подключения.',
									'This cluster is protected against changes. Unlock it in connection settings.'
								)
							: undefined}
						onclick={openUninstallDialog}
					>
						<Trash2 size={13} aria-hidden="true" />
						<span>{tr(loc, 'Удалить', 'Uninstall')}</span>
					</button>
				{/if}
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					disabled={loading || !hasValidParams}
					aria-label={tr(loc, 'Обновить историю релиза', 'Refresh release history')}
					onclick={() => void loadHistory()}
				>
					<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
					<span>{tr(loc, 'Обновить', 'Refresh')}</span>
				</button>
			</div>
		</div>

		{#if currentRelease}
			<dl class="helm-meta-strip" aria-label={tr(loc, 'Текущая ревизия релиза', 'Current release revision')}>
				<div class="helm-meta-item">
					<dt>{tr(loc, 'Статус', 'Status')}</dt>
					<dd>
						<span class="resource-status-value {helmStatusClass(currentRelease.status)}">
							{currentRelease.status || 'unknown'}
						</span>
					</dd>
				</div>
				<div class="helm-meta-item">
					<dt>{tr(loc, 'Ревизия', 'Revision')}</dt>
					<dd class="mono tabular-num">{currentRelease.revision}</dd>
				</div>
				<div class="helm-meta-item">
					<dt>Chart</dt>
					<dd class="mono">{formatHelmChart(currentRelease)}</dd>
				</div>
				<div class="helm-meta-item">
					<dt>App</dt>
					<dd class="mono">{currentRelease.appVersion || '—'}</dd>
				</div>
				<div class="helm-meta-item">
					<dt>{tr(loc, 'Обновлено', 'Updated')}</dt>
					<dd class="tabular-num">
						{#if isValidTimestamp(currentRelease.updated)}
							<time datetime={currentRelease.updated} title={currentRelease.updated}>
								{formatHelmUpdated(currentRelease.updated, loc)}
							</time>
						{:else}
							—
						{/if}
					</dd>
				</div>
			</dl>
		{/if}
	</header>

	<div class="helm-body">
		{#if !hasValidParams}
			<div class="helm-state" role="alert">
				<AlertTriangle size={14} aria-hidden="true" />
				<span>{tr(loc, 'Некорректные параметры Helm-релиза в адресе.', 'Invalid Helm release route parameters.')}</span>
			</div>
		{:else if !inCurrentScope || (loading && history.length === 0)}
			<div class="helm-state" role="status">
				<RefreshCw size={14} class="spinning" aria-hidden="true" />
				<span>{tr(loc, 'Загрузка истории релиза…', 'Loading release history…')}</span>
			</div>
		{:else if historyError}
			<div class="helm-error-block">
				{#if lastActionDone === 'uninstall' && historyNotFound}
					<p class="helm-status-note" role="status">
						{tr(
							loc,
							'Операция удаления выполнена. Релиз больше не найден в истории.',
							'Uninstall completed. Release is no longer found in history.'
						)}
					</p>
				{:else}
					<div class="helm-error-line" role="alert">
						<AlertTriangle size={14} aria-hidden="true" />
						<span>{historyError}</span>
					</div>
				{/if}
				<div class="helm-error-actions">
					<button type="button" class="btn btn-sm" onclick={() => void loadHistory()}>
						{tr(loc, 'Повторить', 'Retry')}
					</button>
					<a class="btn btn-sm" href={backHref}>
						{tr(loc, 'К списку релизов', 'Back to list')}
					</a>
				</div>
			</div>
		{:else if history.length === 0}
			<div class="helm-state" role="status">
				<span>
					{lastActionDone === 'uninstall'
						? tr(loc, 'Релиз удалён. История пуста.', 'Release uninstalled. History is empty.')
						: tr(loc, 'История релиза пуста.', 'Release history is empty.')}
				</span>
			</div>
		{:else}
			{#if actionsAllowed && clusterProtected}
				<div class="helm-protected-bar" role="status">
					<ShieldAlert size={14} aria-hidden="true" />
					<span>
						{tr(
							loc,
							'Кластер защищён от изменений: обновление, откат и удаление отключены.',
							'Cluster is protected against changes: upgrade, rollback, and uninstall are disabled.'
						)}
					</span>
				</div>
			{/if}

			{#if lastActionDone === 'rollback'}
				<div class="helm-notice-bar" role="status">
					<span>
						{tr(
							loc,
							`Откат выполнен. Показана актуальная история (текущая ревизия: ${currentRelease?.revision ?? '—'}).`,
							`Rollback completed. Showing updated history (current revision: ${currentRelease?.revision ?? '—'}).`
						)}
					</span>
				</div>
			{:else if lastActionDone === 'upgrade'}
				<div class="helm-notice-bar" role="status">
					<span>
						{tr(
							loc,
							`Обновление выполнено. Показана актуальная история (текущая ревизия: ${currentRelease?.revision ?? '—'}).`,
							`Upgrade completed. Showing updated history (current revision: ${currentRelease?.revision ?? '—'}).`
						)}
					</span>
				</div>
			{:else if lastActionDone === 'uninstall'}
				<div class="helm-notice-bar" role="status">
					<span>
						{tr(loc, 'Удаление выполнено. История обновлена.', 'Uninstall completed. History refreshed.')}
					</span>
				</div>
			{/if}

			<section class="helm-history-section" aria-labelledby="helm-history-heading">
				<div class="helm-section-bar">
					<h2 id="helm-history-heading" class="helm-section-title">
						{tr(loc, 'История ревизий', 'Revision history')}
					</h2>
					<span class="helm-count tabular-num">{history.length}</span>
				</div>

				<div class="helm-table-wrap" bind:this={historyTableEl}>
					<table class="res-table helm-table" aria-label={tr(loc, 'История ревизий Helm-релиза', 'Helm release revision history')}>
						<thead>
							<tr>
								<th scope="col">{tr(loc, 'Ревизия', 'Revision')}</th>
								<th scope="col">{tr(loc, 'Статус', 'Status')}</th>
								<th scope="col">Chart</th>
								<th scope="col">App</th>
								<th scope="col">{tr(loc, 'Обновлено', 'Updated')}</th>
								{#if showActionsColumn}
									<th scope="col" class="helm-col-actions">{tr(loc, 'Действия', 'Actions')}</th>
								{/if}
							</tr>
						</thead>
						<tbody>
							{#each history as rev, idx (JSON.stringify([rev.revision, rev.uid, rev.resourceVersion]))}
								{@const isCurrent = idx === 0}
								{@const isSelected = selectedRelease?.revision === rev.revision}
								{@const rollbackAllowed = canRollbackHelm(actionsAllowed, currentRelease, rev)}
								<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
								<tr
									class="helm-rev-row"
									class:selected={isSelected}
									onclick={() => selectRevision(rev.revision)}
								>
									<td class="helm-cell-rev">
										<button
											type="button"
											data-helm-rev-btn
											class="helm-rev-btn mono tabular-num"
											aria-pressed={isSelected}
											aria-label={tr(
												loc,
												`Выбрать ревизию ${rev.revision}${isCurrent ? ' (текущая)' : ''}`,
												`Select revision ${rev.revision}${isCurrent ? ' (current)' : ''}`
											)}
											onclick={(e) => {
												e.stopPropagation();
												selectRevision(rev.revision);
											}}
											onkeydown={(e) => handleRevisionKeydown(idx, e)}
										>
											<span>#{rev.revision}</span>
											{#if isCurrent}
												<span class="helm-current-label">{tr(loc, 'текущая', 'current')}</span>
											{/if}
										</button>
									</td>
									<td>
										<span class="mobile-label" aria-hidden="true">{tr(loc, 'Статус', 'Status')}</span>
										<span class="resource-status-value {helmStatusClass(rev.status)}">
											{rev.status || 'unknown'}
										</span>
									</td>
									<td class="mono">
										<span class="mobile-label" aria-hidden="true">Chart</span>
										<span>{formatHelmChart(rev)}</span>
									</td>
									<td class="mono">
										<span class="mobile-label" aria-hidden="true">App</span>
										<span class:muted={!rev.appVersion}>{rev.appVersion || '—'}</span>
									</td>
									<td class="tabular-num muted">
										<span class="mobile-label" aria-hidden="true">{tr(loc, 'Обновлено', 'Updated')}</span>
										{#if isValidTimestamp(rev.updated)}
											<time datetime={rev.updated} title={rev.updated}>
												{formatHelmUpdated(rev.updated, loc)}
											</time>
										{:else}
											—
										{/if}
									</td>
									{#if showActionsColumn}
										<td class="helm-col-actions">
											<span class="mobile-label" aria-hidden="true">{tr(loc, 'Действия', 'Actions')}</span>
											{#if rollbackAllowed}
												<button
													type="button"
													class="btn btn-sm"
													disabled={loading || clusterProtected}
													aria-label={tr(
														loc,
														`Откатить релиз к ревизии ${rev.revision}`,
														`Rollback release to revision ${rev.revision}`
													)}
													onclick={(e) => openRollbackDialog(rev, e)}
												>
													<RotateCcw size={12} aria-hidden="true" />
													<span>{tr(loc, 'Откатить', 'Rollback')}</span>
												</button>
											{:else}
												<span class="muted">—</span>
											{/if}
										</td>
									{/if}
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			</section>

			{#if selectedRelease}
				<section class="helm-inspector" aria-label={tr(loc, 'Данные выбранной ревизии', 'Selected revision details')}>
					<div class="helm-tabs-bar">
						<div
							class="helm-tabs"
							role="tablist"
							aria-label={tr(loc, 'Секции выбранной ревизии', 'Selected revision sections')}
						>
							<button
								type="button"
								id="helm-tab-values"
								class="tab-item helm-tab"
								class:active={activeTab === 'values'}
								role="tab"
								aria-selected={activeTab === 'values'}
								aria-controls="helm-panel-values"
								tabindex={activeTab === 'values' ? 0 : -1}
								onclick={() => selectTab('values')}
								onkeydown={(e) => handleTabKeydown('values', e)}
							>
								Values
							</button>
							<button
								type="button"
								id="helm-tab-manifest"
								class="tab-item helm-tab"
								class:active={activeTab === 'manifest'}
								role="tab"
								aria-selected={activeTab === 'manifest'}
								aria-controls="helm-panel-manifest"
								tabindex={activeTab === 'manifest' ? 0 : -1}
								onclick={() => selectTab('manifest')}
								onkeydown={(e) => handleTabKeydown('manifest', e)}
							>
								Manifest
							</button>
							<button
								type="button"
								id="helm-tab-diff"
								class="tab-item helm-tab"
								class:active={activeTab === 'diff'}
								role="tab"
								aria-selected={activeTab === 'diff'}
								aria-controls="helm-panel-diff"
								tabindex={activeTab === 'diff' ? 0 : -1}
								onclick={() => selectTab('diff')}
								onkeydown={(e) => handleTabKeydown('diff', e)}
							>
								<GitCompare size={12} aria-hidden="true" />
								<span>Diff</span>
							</button>
						</div>

						{#if activeTab !== 'diff'}
							<div class="helm-selected-rev mono tabular-num">
								{tr(loc, `Ревизия #${selectedRelease.revision}`, `Revision #${selectedRelease.revision}`)}
								<span class="helm-sep" aria-hidden="true">·</span>
								<span class={helmStatusClass(selectedRelease.status)}>{selectedRelease.status || 'unknown'}</span>
							</div>
						{/if}
					</div>

					{#if activeTab === 'diff'}
						<div
							role="tabpanel"
							id="helm-panel-diff"
							aria-labelledby="helm-tab-diff"
							class="helm-tab-panel"
						>
							{#if history.length < 2}
								<p class="helm-empty-yaml" role="status">
									{tr(
										loc,
										'Для сравнения нужны минимум две ревизии в истории релиза.',
										'At least two revisions are required to compare.'
									)}
								</p>
							{:else}
								<div class="helm-diff-controls">
									<div class="helm-diff-group" role="group" aria-label={tr(loc, 'Секция сравнения', 'Section to compare')}>
										<button
											type="button"
											class="btn btn-sm"
											aria-pressed={diffSection === 'values'}
											onclick={() => setDiffSection('values')}
										>
											Values
										</button>
										<button
											type="button"
											class="btn btn-sm"
											aria-pressed={diffSection === 'manifest'}
											onclick={() => setDiffSection('manifest')}
										>
											Manifest
										</button>
									</div>

									<label class="helm-diff-select-label">
										<span>{tr(loc, 'От', 'From')}</span>
										<select
											class="input mono helm-diff-select"
											aria-label={tr(loc, 'Исходная ревизия', 'Base revision')}
											value={diffFromRevision ?? ''}
											onchange={(e) => setDiffFromRevision((e.currentTarget as HTMLSelectElement).value)}
										>
											{#each history as rev (JSON.stringify(['from', rev.revision, rev.uid, rev.resourceVersion]))}
												<option value={rev.revision}>#{rev.revision} ({rev.status || 'unknown'})</option>
											{/each}
										</select>
									</label>

									<label class="helm-diff-select-label">
										<span>{tr(loc, 'К', 'To')}</span>
										<select
											class="input mono helm-diff-select"
											aria-label={tr(loc, 'Сравниваемая ревизия', 'Compare revision')}
											value={diffToRevision ?? ''}
											onchange={(e) => setDiffToRevision((e.currentTarget as HTMLSelectElement).value)}
										>
											{#each history as rev (JSON.stringify(['to', rev.revision, rev.uid, rev.resourceVersion]))}
												<option value={rev.revision}>#{rev.revision} ({rev.status || 'unknown'})</option>
											{/each}
										</select>
									</label>
								</div>

								{#if activeRevealedDiff}
									<div class="helm-yaml-toolbar">
										<div class="helm-yaml-meta">
											<span class="helm-yaml-label">
												{activeRevealedDiff.section === 'values' ? 'Values' : 'Manifest'} ·
												#{activeRevealedDiff.fromRevision} → #{activeRevealedDiff.toRevision}
											</span>
											{#if activeRevealedDiff.result.status !== 'too-large'}
												<span class="helm-diff-stats tabular-num">
													<span class="helm-diff-add">+{activeRevealedDiff.result.addedCount}</span>
													<span class="helm-diff-rem">-{activeRevealedDiff.result.removedCount}</span>
												</span>
											{/if}
											<span class="secret-timer-badge" role="status" aria-live="off">
												<Clock size={11} class="inline-icon" aria-hidden="true" />
												{tr(
													loc,
													`скроется через ${activeRevealedDiff.timeLeft}с`,
													`clears in ${activeRevealedDiff.timeLeft}s`
												)}
											</span>
										</div>
										<div class="helm-yaml-actions">
											<button type="button" class="btn btn-sm" onclick={clearRevealedDiff}>
												<EyeOff size={13} aria-hidden="true" />
												<span>{tr(loc, 'Скрыть', 'Hide')}</span>
											</button>
										</div>
									</div>

									{#if activeRevealedDiff.result.status === 'equal'}
										<p class="helm-empty-yaml" role="status">
											{tr(
												loc,
												`Различий в ${activeRevealedDiff.section === 'values' ? 'Values' : 'Manifest'} между ревизиями #${activeRevealedDiff.fromRevision} и #${activeRevealedDiff.toRevision} нет.`,
												`No ${activeRevealedDiff.section === 'values' ? 'Values' : 'Manifest'} differences between revision #${activeRevealedDiff.fromRevision} and #${activeRevealedDiff.toRevision}.`
											)}
										</p>
									{:else if activeRevealedDiff.result.status === 'too-large'}
										<p class="helm-empty-yaml helm-diff-warn" role="status">
											{tr(
												loc,
												`Diff превышает безопасный лимит отображения (${activeRevealedDiff.result.limit}).`,
												`Diff exceeds safe browser display limit (${activeRevealedDiff.result.limit}).`
											)}
										</p>
									{:else}
										<div class="helm-diff-scroll">
											<table class="helm-diff-table" aria-label={tr(loc, 'Сравнение ревизий Helm', 'Helm revision diff')}>
												<thead class="sr-only">
													<tr>
														<th scope="col">-</th>
														<th scope="col">+</th>
														<th scope="col">{tr(loc, 'Тип', 'Type')}</th>
														<th scope="col">{tr(loc, 'Строка', 'Line')}</th>
													</tr>
												</thead>
												<tbody>
													{#each displayedDiffHunks.hunks as hunk, hIdx (hIdx)}
														<tr class="helm-diff-hunk">
															<td colspan="4">{hunk.header}</td>
														</tr>
														{#each hunk.lines as line, lIdx (`${hIdx}-${lIdx}`)}
															<tr
																class:helm-diff-row-add={line.type === 'added'}
																class:helm-diff-row-rem={line.type === 'removed'}
															>
																<td class="helm-diff-num tabular-num">{line.leftLine ?? ''}</td>
																<td class="helm-diff-num tabular-num">{line.rightLine ?? ''}</td>
																<td class="helm-diff-sigil" aria-hidden="true">
																	{line.type === 'added' ? '+' : line.type === 'removed' ? '-' : ' '}
																</td>
																<td class="helm-diff-text">{line.text}</td>
															</tr>
														{/each}
													{/each}
												</tbody>
											</table>
										</div>
										{#if displayedDiffHunks.truncated}
											<p class="helm-empty-yaml" role="status">
												{tr(
													loc,
													`Показаны первые ${HELM_MAX_DIFF_DISPLAY_LINES} из ${displayedDiffHunks.total} строк.`,
													`Showing first ${HELM_MAX_DIFF_DISPLAY_LINES} of ${displayedDiffHunks.total} lines.`
												)}
											</p>
										{/if}
									{/if}
								{:else}
									<div class="helm-reveal-gate">
										<div class="helm-reveal-warning" role="note">
											<Lock size={14} class="warn-icon" aria-hidden="true" />
											<div class="helm-reveal-copy">
												<p class="helm-reveal-title">
													{tr(
														loc,
														`Сравнение ${diffSectionLabel}: #${diffFromRevision ?? '—'} → #${diffToRevision ?? '—'}`,
														`${diffSectionLabel} diff for #${diffFromRevision ?? '—'} → #${diffToRevision ?? '—'} is hidden`
													)}
												</p>
												<p class="helm-reveal-desc">
													{tr(
														loc,
														'Обе ревизии могут содержать пароли и токены. Они запрашиваются через API раскрытия только после подтверждения и скрываются через 30 секунд или при смене вкладки, секции или ревизии.',
														'Both revisions may contain passwords and tokens. They are fetched via the reveal API only after confirmation and hidden after 30 seconds or when you switch tabs, sections, or revisions.'
													)}
												</p>
											</div>
										</div>

										{#if diffFromRevision !== null && diffFromRevision === diffToRevision}
											<div class="helm-error-line" role="alert">
												<AlertTriangle size={14} aria-hidden="true" />
												<span>
													{tr(
														loc,
														'Выберите две разные ревизии для сравнения.',
														'Select two different revisions to compare.'
													)}
												</span>
											</div>
										{/if}

										{#if diffError}
											<div class="helm-error-line" role="alert">
												<AlertTriangle size={14} aria-hidden="true" />
												<span>{diffError}</span>
											</div>
										{/if}

										<div class="helm-reveal-actions">
											<button
												type="button"
												class="btn btn-primary"
												disabled={revealingDiff ||
													loading ||
													!diffFromRelease ||
													!diffToRelease ||
													diffFromRevision === diffToRevision}
												onclick={() => void executeDiffReveal()}
											>
												{#if revealingDiff}
													<RefreshCw size={13} class="spinning" aria-hidden="true" />
													<span>{tr(loc, 'Загрузка…', 'Loading…')}</span>
												{:else}
													<Eye size={13} aria-hidden="true" />
													<span>
														{tr(
															loc,
															`Показать diff (${diffSectionLabel} · #${diffFromRevision ?? '—'} → #${diffToRevision ?? '—'})`,
															`Reveal diff (${diffSectionLabel} · #${diffFromRevision ?? '—'} → #${diffToRevision ?? '—'})`
														)}
													</span>
												{/if}
											</button>
										</div>
									</div>
								{/if}
							{/if}
						</div>
					{:else}
					<div
						role="tabpanel"
						id={`helm-panel-${activeTab}`}
						aria-labelledby={`helm-tab-${activeTab}`}
						class="helm-tab-panel"
					>
						{#if activeRevealed}
							<div class="helm-yaml-toolbar">
								<div class="helm-yaml-meta">
									<span class="helm-yaml-label">
										{activeTabLabel} · {tr(loc, `ревизия #${activeRevealed.revision}`, `revision #${activeRevealed.revision}`)}
									</span>
									<span class="secret-timer-badge" role="status" aria-live="off">
										<Clock size={11} class="inline-icon" aria-hidden="true" />
										{tr(
											loc,
											`скроется через ${activeRevealed.timeLeft}с`,
											`clears in ${activeRevealed.timeLeft}s`
										)}
									</span>
								</div>
								<div class="helm-yaml-actions">
									<button
										type="button"
										class="btn btn-sm"
										aria-pressed={wrapYaml}
										onclick={() => (wrapYaml = !wrapYaml)}
									>
										{wrapYaml ? tr(loc, 'Перенос вкл', 'Wrap on') : tr(loc, 'Без переноса', 'No wrap')}
									</button>
									<button
										type="button"
										class="btn btn-sm"
										onclick={clearRevealedYaml}
									>
										<EyeOff size={13} aria-hidden="true" />
										<span>{tr(loc, 'Скрыть', 'Hide')}</span>
									</button>
								</div>
							</div>

							{#if activeRevealed.yaml}
								<pre class="helm-yaml-pre" class:wrap={wrapYaml}>{activeRevealed.yaml}</pre>
							{:else}
								<p class="helm-empty-yaml" role="status">
									{tr(
										loc,
										`Секция ${activeTabLabel} пуста для ревизии #${activeRevealed.revision}.`,
										`${activeTabLabel} is empty for revision #${activeRevealed.revision}.`
									)}
								</p>
							{/if}
						{:else}
							<div class="helm-reveal-gate">
								<div class="helm-reveal-warning" role="note">
									<Lock size={14} class="warn-icon" aria-hidden="true" />
									<div class="helm-reveal-copy">
										<p class="helm-reveal-title">
											{tr(
												loc,
												`Ревизия #${selectedRelease.revision} · ${activeTabLabel}`,
												`${activeTabLabel} for revision #${selectedRelease.revision} is hidden`
											)}
										</p>
										<p class="helm-reveal-desc">
											{tr(
												loc,
												'YAML может содержать пароли и токены. Данные скроются через 30 секунд или при смене вкладки или ревизии.',
												'YAML may contain passwords and tokens. It is hidden after 30 seconds or when you switch tabs or revisions.'
											)}
										</p>
									</div>
								</div>

								{#if revealError}
									<div class="helm-error-line" role="alert">
										<AlertTriangle size={14} aria-hidden="true" />
										<span>{revealError}</span>
									</div>
								{/if}

								<div class="helm-reveal-actions">
									<button
										type="button"
										class="btn btn-primary"
										disabled={revealing || loading}
										onclick={() => void executeReveal()}
									>
										{#if revealing}
											<RefreshCw size={13} class="spinning" aria-hidden="true" />
											<span>{tr(loc, 'Загрузка…', 'Loading…')}</span>
										{:else}
											<Eye size={13} aria-hidden="true" />
											<span>
												{tr(
													loc,
													`Показать ${activeTabLabel} (рев. #${selectedRelease.revision})`,
													`Reveal ${activeTabLabel} (rev #${selectedRelease.revision})`
												)}
											</span>
										{/if}
									</button>
								</div>
							</div>
						{/if}
					</div>
					{/if}
				</section>
			{/if}
		{/if}
	</div>
</section>

{#if dialogState && !loading && !clusterProtected && inCurrentScope && actionsAllowed && dialogState.scopeKey === currentRouteKey}
	<HelmActionDialog
		{clusterId}
		action={dialogState.action}
		current={dialogState.current}
		target={dialogState.action === 'uninstall' ? null : dialogState.target}
		onClose={handleDialogClose}
		onDone={handleDialogDone}
	/>
{/if}

{#if upgradeDialogState && !loading && !clusterProtected && inCurrentScope && actionsAllowed && upgradeDialogState.scopeKey === currentRouteKey}
	<HelmChartDialog
		{clusterId}
		action="upgrade"
		current={upgradeDialogState.current}
		{clusterProtected}
		onClose={handleUpgradeDialogClose}
		onDone={handleUpgradeDialogDone}
	/>
{/if}

<style>
	.helm-detail {
		display: flex;
		flex-direction: column;
		flex: 1;
		min-height: 0;
		min-width: 0;
		overflow: hidden;
		background: var(--bg-main);
		color: var(--text);
	}

	.helm-header {
		padding: 10px 16px;
		border-bottom: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 8px;
		background: var(--bg-main);
		flex-shrink: 0;
	}

	.helm-header-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		flex-wrap: wrap;
	}

	.helm-heading-group {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
		flex-wrap: wrap;
	}

	.helm-back-link {
		flex-shrink: 0;
		height: 28px;
		padding: 0 8px;
	}

	.helm-title {
		font-family: var(--font-mono);
		font-size: 15px;
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
		min-width: 0;
	}

	.helm-ns-tag {
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.helm-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.helm-uninstall-btn {
		color: var(--status-error);
		border-color: var(--border);
		background: var(--bg-card);
	}

	.helm-uninstall-btn:hover:not(:disabled) {
		background: var(--badge-danger-bg);
		border-color: var(--status-error);
		color: var(--status-error);
	}

	.helm-meta-strip {
		display: flex;
		flex-wrap: wrap;
		gap: 6px 20px;
		padding-top: 8px;
		border-top: 1px solid var(--border-subtle);
		font-size: 12px;
	}

	.helm-meta-item {
		display: flex;
		align-items: baseline;
		gap: 6px;
		min-width: 0;
	}

	.helm-meta-item dt {
		color: var(--text-muted);
		font-size: 11.5px;
		flex-shrink: 0;
	}

	.helm-meta-item dd {
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.helm-body {
		flex: 1;
		min-height: 0;
		min-width: 0;
		overflow-y: auto;
		display: flex;
		flex-direction: column;
	}

	.helm-state {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 16px;
		font-size: 12.5px;
		color: var(--text-muted);
	}

	.helm-error-block {
		padding: 16px;
		border-bottom: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 10px;
	}

	.helm-error-line {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		color: var(--status-error);
		font-size: 12.5px;
		overflow-wrap: anywhere;
	}

	.helm-status-note {
		font-size: 12.5px;
		color: var(--text-bright);
	}

	.helm-error-actions {
		display: flex;
		flex-wrap: wrap;
		gap: 8px;
	}

	.helm-notice-bar {
		padding: 7px 16px;
		font-size: 12px;
		color: var(--text-bright);
		background: var(--bg-subtle);
		border-bottom: 1px solid var(--border);
	}

	.helm-protected-bar {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 7px 16px;
		font-size: 12px;
		color: var(--status-warn);
		background: var(--badge-warning-bg);
		border-bottom: 1px solid var(--border);
		border-left: 3px solid var(--status-warn);
	}

	.helm-diff-controls {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 8px 12px;
		padding: 8px 16px;
		background: var(--bg-sidebar);
		border-bottom: 1px solid var(--border-subtle);
	}

	.helm-diff-group {
		display: inline-flex;
		align-items: center;
		gap: 4px;
	}

	.helm-diff-group .btn[aria-pressed='true'] {
		background: var(--bg-selected);
		border-color: var(--accent);
		color: var(--text-bright);
	}

	.helm-diff-select-label {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 12px;
		color: var(--text-muted);
	}

	.helm-diff-select {
		height: 28px;
		padding: 0 8px;
		font-size: 12px;
	}

	.helm-diff-stats {
		display: inline-flex;
		gap: 8px;
		font-family: var(--font-mono);
		font-size: 11.5px;
	}

	.helm-diff-add {
		color: var(--status-running);
	}

	.helm-diff-rem {
		color: var(--status-error);
	}

	.helm-diff-warn {
		color: var(--status-warn);
	}

	.helm-diff-scroll {
		overflow: auto;
		max-height: 48vh;
		background: var(--bg-logs);
		border-bottom: 1px solid var(--logs-border);
	}

	.helm-diff-table {
		width: 100%;
		border-collapse: collapse;
		font-family: var(--font-mono);
		font-size: 12px;
		line-height: 1.45;
		color: var(--logs-text);
	}

	.helm-diff-hunk td {
		padding: 3px 12px;
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 11px;
		border-block: 1px solid var(--border-subtle);
	}

	.helm-diff-num {
		width: 44px;
		padding: 0 6px;
		text-align: right;
		color: var(--text-dim);
		user-select: none;
		vertical-align: top;
	}

	.helm-diff-sigil {
		width: 18px;
		padding: 0 4px;
		text-align: center;
		user-select: none;
		vertical-align: top;
	}

	.helm-diff-text {
		padding: 0 12px 0 2px;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		user-select: text;
	}

	.helm-diff-row-add {
		background: var(--badge-success-bg);
		color: var(--text-bright);
	}

	.helm-diff-row-add .helm-diff-sigil {
		color: var(--status-running);
	}

	.helm-diff-row-rem {
		background: var(--badge-danger-bg);
		color: var(--text-bright);
	}

	.helm-diff-row-rem .helm-diff-sigil {
		color: var(--status-error);
	}

	.helm-history-section {
		display: flex;
		flex-direction: column;
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}

	.helm-section-bar {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 7px 16px;
		background: var(--bg-subtle);
		border-bottom: 1px solid var(--border-subtle);
	}

	.helm-section-title {
		font-size: 12px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.helm-count {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.helm-table-wrap {
		max-height: 36vh;
		overflow: auto;
		min-width: 0;
		background: var(--bg-main);
	}

	.helm-table :is(th, td):first-child {
		padding-left: 16px;
	}

	.helm-table :is(th, td):last-child {
		padding-right: 16px;
	}

	.helm-table th {
		cursor: default;
		background: var(--bg-sidebar);
	}

	.helm-table th:hover {
		color: var(--text-muted);
	}

	.helm-table td {
		padding-top: var(--table-padding-y);
		padding-bottom: var(--table-padding-y);
		white-space: normal;
		overflow-wrap: anywhere;
	}

	.helm-rev-row {
		cursor: pointer;
	}

	.helm-rev-row:hover td {
		background: var(--bg-hover);
	}

	.helm-rev-row.selected td {
		background: var(--bg-selected);
		color: var(--text-bright);
	}

	.helm-rev-row.selected td.helm-cell-rev {
		box-shadow: inset 2px 0 0 var(--accent);
	}

	.helm-rev-btn {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		padding: 2px 4px;
		margin: -2px -4px;
		border-radius: var(--radius-xs);
		color: var(--text-bright);
		font-weight: 500;
		cursor: pointer;
		text-align: left;
	}

	.helm-rev-btn:hover {
		text-decoration: underline;
		text-underline-offset: 2px;
	}

	.helm-current-label {
		font-family: var(--font-sans);
		font-size: 10.5px;
		font-weight: 500;
		color: var(--text-muted);
	}

	.helm-col-actions {
		text-align: right;
		white-space: nowrap;
	}

	.helm-inspector {
		display: flex;
		flex-direction: column;
		flex: 1 0 auto;
		min-height: 220px;
		min-width: 0;
		background: var(--bg-main);
	}

	.helm-tabs-bar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 0 16px;
		border-bottom: 1px solid var(--border);
		background: var(--bg-main);
		flex-wrap: wrap;
	}

	.helm-tabs {
		display: flex;
		align-items: center;
		gap: 18px;
	}

	.helm-tab {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		padding: 9px 2px;
		font-size: 12.5px;
	}

	.helm-selected-rev {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 11.5px;
		color: var(--text-muted);
		padding: 6px 0;
	}

	.helm-sep {
		color: var(--text-dim);
	}

	.helm-tab-panel {
		display: flex;
		flex-direction: column;
		flex: 1;
		min-height: 0;
		min-width: 0;
	}

	.helm-reveal-gate {
		padding: 16px;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 12px;
	}

	.helm-reveal-warning {
		display: flex;
		align-items: flex-start;
		gap: 10px;
		max-width: 72ch;
		padding: 10px 12px;
		border: 1px solid var(--border);
		border-left: 2px solid var(--status-warn);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
	}

	.helm-reveal-warning :global(.warn-icon) {
		color: var(--status-warn);
		flex-shrink: 0;
		margin-top: 2px;
	}

	.helm-reveal-copy {
		display: flex;
		flex-direction: column;
		gap: 4px;
		min-width: 0;
	}

	.helm-reveal-title {
		font-size: 12.5px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.helm-reveal-desc {
		font-size: 12px;
		line-height: 1.45;
		color: var(--text-muted);
	}

	.helm-reveal-actions {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}

	.helm-yaml-toolbar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
		flex-wrap: wrap;
		padding: 6px 16px;
		background: var(--bg-sidebar);
		border-bottom: 1px solid var(--border);
	}

	.helm-yaml-meta {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
		font-size: 12px;
		color: var(--text-muted);
	}

	.helm-yaml-label {
		color: var(--text-bright);
		font-weight: 500;
	}

	.helm-yaml-meta :global(.inline-icon) {
		display: inline;
		vertical-align: -1px;
		margin-right: 3px;
	}

	.helm-yaml-actions {
		display: flex;
		align-items: center;
		gap: 6px;
	}

	.helm-yaml-pre {
		margin: 0;
		padding: 12px 16px 16px;
		background: var(--bg-logs);
		color: var(--logs-text);
		border-bottom: 1px solid var(--logs-border);
		font-family: var(--font-mono);
		font-size: 12px;
		line-height: 1.45;
		white-space: pre;
		overflow: auto;
		min-width: 0;
		max-width: 100%;
		user-select: text;
	}

	.helm-yaml-pre.wrap {
		white-space: pre-wrap;
		overflow-wrap: anywhere;
	}

	.helm-empty-yaml {
		padding: 16px;
		font-size: 12px;
		color: var(--text-muted);
	}

	.mono {
		font-family: var(--font-mono);
		font-size: 12px;
	}

	.muted {
		color: var(--text-muted);
	}

	.mobile-label {
		display: none;
		color: var(--text-muted);
		font-family: var(--font-sans);
		font-size: 11.5px;
	}

	@media (max-width: 768px) {
		.helm-header {
			padding: 10px 12px;
		}

		.helm-header-actions {
			width: 100%;
			justify-content: flex-end;
		}

		.helm-table-wrap {
			max-height: none;
		}

		.helm-table thead {
			position: absolute;
			clip-path: inset(50%);
		}

		.helm-table tbody,
		.helm-table tr {
			display: block;
		}

		.helm-table tr {
			padding: 10px 12px;
			border-bottom: 1px solid var(--border);
		}

		.helm-table tr.helm-rev-row:hover {
			background: var(--bg-hover);
		}

		.helm-table tr.selected,
		.helm-table tr.helm-rev-row.selected:hover {
			background: var(--bg-selected);
			box-shadow: inset 2px 0 0 var(--accent);
		}

		.helm-table tr.selected td.helm-cell-rev {
			box-shadow: none;
		}

		.helm-table tr.helm-rev-row:hover td,
		.helm-table tr.helm-rev-row.selected td,
		.helm-table td,
		.helm-table td:first-child,
		.helm-table td:last-child {
			display: grid;
			grid-template-columns: 96px minmax(0, 1fr);
			align-items: center;
			gap: 8px;
			height: auto;
			padding: 3px 0;
			border: 0;
			text-align: left;
			background: transparent;
		}

		.helm-table td.helm-cell-rev {
			display: flex;
			padding-bottom: 6px;
		}

		.helm-rev-btn {
			min-height: 40px;
			padding: 4px 8px;
			margin: 0;
		}

		.mobile-label {
			display: block;
		}

		.helm-back-link,
		.helm-header-actions .hdr-btn,
		.helm-reveal-actions .btn,
		.helm-yaml-actions .btn,
		.helm-col-actions .btn,
		.helm-error-actions .btn {
			min-height: 40px;
		}

		.helm-tabs-bar {
			padding: 0 12px;
		}

		.helm-reveal-gate {
			padding: 12px;
		}

		.helm-yaml-toolbar {
			padding: 8px 12px;
		}

		.helm-yaml-pre {
			padding: 12px;
		}
	}
</style>
