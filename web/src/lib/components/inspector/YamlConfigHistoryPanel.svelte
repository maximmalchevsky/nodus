<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import {
		AlertTriangle,
		CheckCircle2,
		ChevronDown,
		ChevronRight,
		GitCompare,
		History,
		RefreshCw,
		Save,
		Trash2,
		X
	} from '@lucide/svelte';
	import { api } from '../../api/client';
	import type { ResourceKind } from '../../api/types';
	import { localeStore, tr } from '../../i18n';
	import { isAbortError, type EnvironmentConfigDiff } from '../../resources/environmentCompare';
	import type { YamlDiffHunk, YamlDiffLine } from '../../resources/yamlDiff';
	import {
		clearConfigHistoryForTarget,
		computeConfigSnapshotDiff,
		configHistoryKey,
		deleteConfigSnapshot,
		formatConfigHistoryFetchError,
		formatConfigHistoryVerifyError,
		formatSnapshotSize,
		formatSnapshotTimestamp,
		getConfigHistoryStats,
		getSnapshotsForTarget,
		isValidConfigHistoryTarget,
		MAX_HISTORY_PER_OBJECT,
		MAX_HISTORY_TOTAL,
		MAX_RENDERED_HISTORY_DIFF_LINES,
		MAX_SNAPSHOT_BYTES,
		MAX_SNAPSHOT_LABEL_LENGTH,
		projectResourceConfigYaml,
		resourceConfigHistoryStore,
		saveConfigSnapshot,
		verifyConfigHistoryResource,
		type ConfigSnapshot
	} from '../../stores/resourceConfigHistory';

	const LIVE_TARGET_ID = '__live__';

	interface Props {
		clusterId: string;
		kind: ResourceKind;
		apiVersion?: string;
		kindName?: string;
		namespace: string;
		name: string;
		currentUid?: string;
		currentResourceVersion?: string;
	}

	let {
		clusterId,
		kind,
		apiVersion,
		kindName,
		namespace,
		name,
		currentUid = '',
		currentResourceVersion = ''
	}: Props = $props();

	const instanceId = $props.id();
	const bodyId = `yaml-history-body-${instanceId}`;
	const labelInputId = `yaml-history-label-${instanceId}`;
	const baseSelectId = `yaml-history-base-${instanceId}`;
	const targetSelectId = `yaml-history-target-${instanceId}`;

	let loc = $derived($localeStore);
	let effectiveUid = $derived(currentUid.trim());
	let effectiveRv = $derived(currentResourceVersion.trim());
	let eligible = $derived(
		isValidConfigHistoryTarget({
			clusterId,
			kind,
			namespace,
			name,
			uid: effectiveUid
		})
	);
	let targetKey = $derived(
		eligible ? configHistoryKey(clusterId, kind, namespace, name, effectiveUid) : ''
	);
	let snapshots = $derived(
		eligible
			? getSnapshotsForTarget(
					clusterId,
					kind,
					namespace,
					name,
					effectiveUid,
					$resourceConfigHistoryStore
				)
			: []
	);
	let totalStats = $derived(getConfigHistoryStats($resourceConfigHistoryStore));
	let canSave = $derived(eligible && Boolean(effectiveRv));

	let expanded = $state(false);
	let toggleEl = $state<HTMLButtonElement | null>(null);
	let labelInput = $state('');
	let saveState = $state<'idle' | 'saving'>('idle');
	let statusMessage = $state('');
	let errorMessage = $state('');
	let confirmClear = $state(false);

	let compareBaseId = $state('');
	let compareTargetId = $state('');
	let compareLoading = $state(false);
	let compareError = $state('');
	let compareResult = $state<EnvironmentConfigDiff | null>(null);
	let compareLeftLabel = $state('');
	let compareRightLabel = $state('');
	let compareIsLive = $state(false);
	let compareLiveRv = $state('');
	let compareLiveInspectorRv = $state('');
	let compareLiveStale = $state(false);
	let compareStaleMessage = $state('');
	let userChangedCompareSelection = $state(false);

	let saveController: AbortController | null = null;
	let saveGen = 0;
	let liveCompareController: AbortController | null = null;
	let liveCompareGen = 0;
	let lastTargetKey = '';
	let lastObservedRv = '';
	let unmounted = false;

	interface DisplayedHunk {
		header: string;
		lines: YamlDiffLine[];
	}

	let displayedDiff = $derived.by<{
		hunks: DisplayedHunk[];
		truncated: boolean;
		totalLines: number;
	}>(() => {
		if (!compareResult || compareResult.diff.status !== 'changed') {
			return { hunks: [], truncated: false, totalLines: 0 };
		}
		const hunks: DisplayedHunk[] = [];
		let rendered = 0;
		let totalLines = 0;
		for (const hunk of compareResult.diff.hunks as YamlDiffHunk[]) {
			totalLines += hunk.lines.length;
			if (rendered >= MAX_RENDERED_HISTORY_DIFF_LINES) continue;
			const remaining = MAX_RENDERED_HISTORY_DIFF_LINES - rendered;
			const lines = hunk.lines.length > remaining ? hunk.lines.slice(0, remaining) : hunk.lines;
			hunks.push({
				header: `@@ -${hunk.leftStart},${hunk.leftCount} +${hunk.rightStart},${hunk.rightCount} @@`,
				lines
			});
			rendered += lines.length;
		}
		return {
			hunks,
			truncated: totalLines > MAX_RENDERED_HISTORY_DIFF_LINES,
			totalLines
		};
	});

	let diffLimitMessage = $derived.by(() => {
		if (!compareResult || compareResult.diff.status !== 'too-large') return '';
		const d = compareResult.diff;
		if (d.reason === 'char-limit') {
			return tr(
				loc,
				`Сравнение остановлено: размер конфигурации (${d.actual} симв.) превышает лимит ${d.limit}.`,
				`Comparison stopped: config size (${d.actual} chars) exceeds limit of ${d.limit}.`
			);
		}
		if (d.reason === 'line-limit') {
			return tr(
				loc,
				`Сравнение остановлено: число строк (${d.actual}+) превышает лимит ${d.limit}.`,
				`Comparison stopped: line count (${d.actual}+) exceeds limit of ${d.limit}.`
			);
		}
		return tr(
			loc,
			`Сравнение остановлено: объём изменений превышает лимит (${d.limit}).`,
			`Comparison stopped: diff complexity exceeds limit (${d.limit}).`
		);
	});

	let selectedBaseSnap = $derived(snapshots.find((s) => s.id === compareBaseId) ?? null);
	let selectedTargetSnap = $derived(
		compareTargetId && compareTargetId !== LIVE_TARGET_ID
			? (snapshots.find((s) => s.id === compareTargetId) ?? null)
			: null
	);
	let canRunCompare = $derived(
		Boolean(
			selectedBaseSnap &&
				(compareTargetId === LIVE_TARGET_ID || Boolean(selectedTargetSnap))
		)
	);

	function snapshotDisplayTitle(snap: ConfigSnapshot): string {
		return snap.label || formatSnapshotTimestamp(snap.savedAt, loc);
	}

	function snapshotOptionLabel(snap: ConfigSnapshot): string {
		const base = snap.label
			? `${snap.label} (${formatSnapshotTimestamp(snap.savedAt, loc)})`
			: formatSnapshotTimestamp(snap.savedAt, loc);
		return `${base} · rv=${snap.resourceVersion}`;
	}

	function snapshotShortLabel(snap: ConfigSnapshot): string {
		return `${snapshotDisplayTitle(snap)} (rv=${snap.resourceVersion})`;
	}

	function abortSave() {
		saveGen += 1;
		if (saveController) {
			saveController.abort();
			saveController = null;
		}
		saveState = 'idle';
	}

	function abortLiveCompare() {
		liveCompareGen += 1;
		if (liveCompareController) {
			liveCompareController.abort();
			liveCompareController = null;
		}
		compareLoading = false;
	}

	function clearDiffView() {
		abortLiveCompare();
		compareResult = null;
		compareError = '';
		compareLeftLabel = '';
		compareRightLabel = '';
		compareIsLive = false;
		compareLiveRv = '';
		compareLiveInspectorRv = '';
		compareLiveStale = false;
		compareStaleMessage = '';
	}

	function resetAllForTargetChange() {
		abortSave();
		clearDiffView();
		expanded = false;
		labelInput = '';
		statusMessage = '';
		errorMessage = '';
		confirmClear = false;
		compareBaseId = '';
		compareTargetId = '';
		userChangedCompareSelection = false;
	}

	function handleWatchVersionUpdate(newRv: string) {
		if (saveState === 'saving') {
			abortSave();
			statusMessage = '';
			errorMessage = tr(
				loc,
				`Версия объекта изменилась (rv=${newRv || '—'}) — сохранение отменено. Повторите попытку.`,
				`Resource version changed (rv=${newRv || '—'}) — save cancelled. Please retry.`
			);
		}
		if (compareIsLive && (compareLoading || compareResult !== null)) {
			abortLiveCompare();
			compareResult = null;
			compareLiveStale = true;
			compareStaleMessage = tr(
				loc,
				`Объект обновился в кластере (rv=${newRv || '—'}). Нажмите «Обновить live», чтобы пересчитать сравнение.`,
				`Resource updated in cluster (rv=${newRv || '—'}). Click "Refresh live" to re-read.`
			);
		}
	}

	function ensureDefaultSelections(list: ConfigSnapshot[]) {
		if (list.length === 0) {
			compareBaseId = '';
			compareTargetId = '';
			userChangedCompareSelection = false;
			return;
		}
		if (!userChangedCompareSelection) {
			compareBaseId = list.length >= 2 ? list[1].id : list[0].id;
			compareTargetId = list.length >= 2 ? list[0].id : LIVE_TARGET_ID;
			return;
		}
		if (!compareBaseId || !list.some((s) => s.id === compareBaseId)) {
			compareBaseId = list.length >= 2 ? list[1].id : list[0].id;
		}
		if (
			!compareTargetId ||
			(compareTargetId !== LIVE_TARGET_ID && !list.some((s) => s.id === compareTargetId))
		) {
			compareTargetId = list.length >= 2 ? list[0].id : LIVE_TARGET_ID;
		}
	}

	$effect(() => {
		const key = targetKey;
		const rv = effectiveRv;
		if (key !== lastTargetKey) {
			const hadPrev = lastTargetKey !== '';
			lastTargetKey = key;
			lastObservedRv = rv;
			if (hadPrev) {
				untrack(() => resetAllForTargetChange());
			}
			return;
		}
		if (rv !== lastObservedRv) {
			const prevRv = lastObservedRv;
			lastObservedRv = rv;
			if (prevRv !== '') {
				untrack(() => handleWatchVersionUpdate(rv));
			}
		}
	});

	$effect(() => {
		const list = snapshots;
		untrack(() => ensureDefaultSelections(list));
	});

	async function handleSaveSnapshot() {
		if (!eligible || saveState === 'saving') return;
		if (!effectiveRv) {
			statusMessage = '';
			errorMessage = tr(
				loc,
				'Невозможно сохранить снимок: отсутствует resourceVersion в инспекторе.',
				'Cannot save snapshot: inspector is missing resourceVersion.'
			);
			return;
		}

		const reqKey = targetKey;
		const reqRv = effectiveRv;
		const reqUid = effectiveUid;
		const reqClusterId = clusterId;
		const reqKind = kind;
		const reqApiVersion = apiVersion;
		const reqKindName = kindName;
		const reqNamespace = namespace;
		const reqName = name;
		const reqLabel = labelInput;

		abortSave();
		const gen = ++saveGen;
		const ac = new AbortController();
		saveController = ac;
		saveState = 'saving';
		statusMessage = '';
		errorMessage = '';
		confirmClear = false;

		const stillCurrent = () =>
			!unmounted &&
			gen === saveGen &&
			!ac.signal.aborted &&
			targetKey === reqKey &&
			effectiveRv === reqRv;

		try {
			const fresh = await api.getResource(reqClusterId, reqKind, reqNamespace, reqName, ac.signal);
			if (!stillCurrent()) return;

			const verified = verifyConfigHistoryResource(fresh, {
				kind: reqKind,
				apiVersion: reqApiVersion,
				kindName: reqKindName,
				namespace: reqNamespace,
				name: reqName,
				expectedUid: reqUid,
				expectedResourceVersion: reqRv,
				requireResourceVersionMatch: true
			});
			if (!verified.ok) {
				errorMessage = formatConfigHistoryVerifyError(
					verified,
					reqKind,
					reqNamespace,
					reqName,
					loc
				);
				return;
			}

			const projected = projectResourceConfigYaml(verified.resource, MAX_SNAPSHOT_BYTES);
			if (!projected.ok) {
				if (projected.reason === 'too_large') {
					errorMessage = tr(
						loc,
						`Снимок не сохранён: размер конфигурации превышает лимит ${formatSnapshotSize(projected.limit, loc)}.`,
						`Snapshot not saved: config size exceeds limit of ${formatSnapshotSize(projected.limit, loc)}.`
					);
				} else {
					errorMessage = tr(
						loc,
						'Снимок не сохранён: после фильтрации конфигурация пуста.',
						'Snapshot not saved: projected configuration is empty.'
					);
				}
				return;
			}

			const saved = saveConfigSnapshot({
				clusterId: reqClusterId,
				kind: reqKind,
				namespace: reqNamespace,
				name: reqName,
				uid: verified.uid,
				resourceVersion: verified.resourceVersion,
				configYaml: projected.configYaml,
				label: reqLabel
			});
			if (!saved.ok) {
				if (saved.reason === 'too_large') {
					errorMessage = tr(
						loc,
						`Снимок не сохранён: размер превышает лимит ${formatSnapshotSize(saved.limit ?? MAX_SNAPSHOT_BYTES, loc)}.`,
						`Snapshot not saved: size exceeds limit of ${formatSnapshotSize(saved.limit ?? MAX_SNAPSHOT_BYTES, loc)}.`
					);
				} else {
					errorMessage = tr(
						loc,
						'Не удалось сохранить снимок конфигурации.',
						'Failed to save configuration snapshot.'
					);
				}
				return;
			}

			labelInput = '';
			const sizeText = formatSnapshotSize(saved.snapshot.byteSize, loc);
			let msg = saved.unchangedFromLatest
				? tr(
						loc,
						`Снимок сохранён (rv=${saved.snapshot.resourceVersion}, ${sizeText}). Конфигурация совпадает с предыдущим снимком.`,
						`Snapshot saved (rv=${saved.snapshot.resourceVersion}, ${sizeText}). Configuration matches the previous snapshot.`
					)
				: tr(
						loc,
						`Снимок сохранён (rv=${saved.snapshot.resourceVersion}, ${sizeText}).`,
						`Snapshot saved (rv=${saved.snapshot.resourceVersion}, ${sizeText}).`
					);
			if (saved.evictedCount > 0) {
				msg += tr(
					loc,
					` Удалено старых снимков: ${saved.evictedCount}.`,
					` Evicted old snapshots: ${saved.evictedCount}.`
				);
			}
			statusMessage = msg;
		} catch (err) {
			if (!stillCurrent() || isAbortError(err)) return;
			errorMessage = formatConfigHistoryFetchError(err, reqKind, reqNamespace, reqName, loc);
		} finally {
			if (saveController === ac) {
				saveController = null;
			}
			if (gen === saveGen) {
				saveState = 'idle';
			}
		}
	}

	function runSavedCompare(baseSnap: ConfigSnapshot, targetSnap: ConfigSnapshot) {
		abortLiveCompare();
		compareError = '';
		compareIsLive = false;
		compareLiveRv = '';
		compareLiveInspectorRv = '';
		compareLiveStale = false;
		compareStaleMessage = '';
		compareLeftLabel = snapshotShortLabel(baseSnap);
		compareRightLabel = snapshotShortLabel(targetSnap);
		compareResult = computeConfigSnapshotDiff(baseSnap.configYaml, targetSnap.configYaml);
	}

	async function runLiveCompare(baseSnap: ConfigSnapshot) {
		if (!eligible) return;
		const reqKey = targetKey;
		const reqClusterId = clusterId;
		const reqKind = kind;
		const reqApiVersion = apiVersion;
		const reqKindName = kindName;
		const reqNamespace = namespace;
		const reqName = name;
		const reqUid = effectiveUid;
		const reqInspectorRv = effectiveRv;

		abortLiveCompare();
		const gen = ++liveCompareGen;
		const ac = new AbortController();
		liveCompareController = ac;
		compareLoading = true;
		compareError = '';
		compareResult = null;
		compareIsLive = true;
		compareLiveStale = false;
		compareStaleMessage = '';
		compareLiveRv = '';
		compareLiveInspectorRv = reqInspectorRv;
		compareLeftLabel = snapshotShortLabel(baseSnap);
		compareRightLabel = tr(loc, 'Live (свежее чтение)', 'Live (fresh read)');

		const stillCurrent = () =>
			!unmounted && gen === liveCompareGen && !ac.signal.aborted && targetKey === reqKey;

		try {
			const fresh = await api.getResource(reqClusterId, reqKind, reqNamespace, reqName, ac.signal);
			if (!stillCurrent()) return;

			const verified = verifyConfigHistoryResource(fresh, {
				kind: reqKind,
				apiVersion: reqApiVersion,
				kindName: reqKindName,
				namespace: reqNamespace,
				name: reqName,
				expectedUid: reqUid,
				requireResourceVersionMatch: false
			});
			if (!verified.ok) {
				compareError = formatConfigHistoryVerifyError(
					verified,
					reqKind,
					reqNamespace,
					reqName,
					loc
				);
				return;
			}

			const projected = projectResourceConfigYaml(verified.resource, MAX_SNAPSHOT_BYTES);
			if (!projected.ok) {
				compareError =
					projected.reason === 'too_large'
						? tr(
								loc,
								`Live-сравнение остановлено: размер конфигурации превышает лимит ${formatSnapshotSize(projected.limit, loc)}.`,
								`Live comparison stopped: config size exceeds limit of ${formatSnapshotSize(projected.limit, loc)}.`
							)
						: tr(
								loc,
								'Live-сравнение не выполнено: после фильтрации конфигурация пуста.',
								'Live comparison unavailable: projected configuration is empty.'
							);
				return;
			}

			compareLiveRv = verified.resourceVersion;
			compareRightLabel = `Live (rv=${verified.resourceVersion})`;
			compareResult = computeConfigSnapshotDiff(baseSnap.configYaml, projected.configYaml);
		} catch (err) {
			if (!stillCurrent() || isAbortError(err)) return;
			compareError = formatConfigHistoryFetchError(err, reqKind, reqNamespace, reqName, loc);
		} finally {
			if (liveCompareController === ac) {
				liveCompareController = null;
			}
			if (gen === liveCompareGen) {
				compareLoading = false;
			}
		}
	}

	function handleCompareSubmit() {
		if (!selectedBaseSnap) return;
		if (compareTargetId === LIVE_TARGET_ID) {
			void runLiveCompare(selectedBaseSnap);
			return;
		}
		if (selectedTargetSnap) {
			runSavedCompare(selectedBaseSnap, selectedTargetSnap);
		}
	}

	function handleQuickLiveCompare(snap: ConfigSnapshot) {
		userChangedCompareSelection = true;
		compareBaseId = snap.id;
		compareTargetId = LIVE_TARGET_ID;
		void runLiveCompare(snap);
	}

	function handleDeleteSnapshot(snap: ConfigSnapshot) {
		if (!targetKey) return;
		confirmClear = false;
		const affectsActiveDiff = compareBaseId === snap.id || compareTargetId === snap.id;
		deleteConfigSnapshot(targetKey, snap.id);
		if (affectsActiveDiff) {
			clearDiffView();
			if (compareBaseId === snap.id) compareBaseId = '';
			if (compareTargetId === snap.id) compareTargetId = '';
		}
		statusMessage = '';
	}

	function handleConfirmClearAll() {
		if (!targetKey) return;
		const removed = clearConfigHistoryForTarget(targetKey);
		confirmClear = false;
		clearDiffView();
		compareBaseId = '';
		compareTargetId = '';
		errorMessage = '';
		statusMessage =
			removed > 0
				? tr(
						loc,
						`История объекта очищена (удалено: ${removed}).`,
						`Object history cleared (removed: ${removed}).`
					)
				: '';
	}

	function handleLabelKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			e.preventDefault();
			void handleSaveSnapshot();
		}
	}

	function handlePanelKeydown(e: KeyboardEvent) {
		if (e.key !== 'Escape' || e.defaultPrevented || !expanded) return;
		if (e.target instanceof HTMLSelectElement) return;
		if (confirmClear) {
			e.preventDefault();
			e.stopPropagation();
			confirmClear = false;
			return;
		}
		e.preventDefault();
		e.stopPropagation();
		expanded = false;
		void tick().then(() => {
			toggleEl?.focus({ preventScroll: true });
		});
	}

	function toggleExpanded() {
		expanded = !expanded;
		confirmClear = false;
	}

	onDestroy(() => {
		unmounted = true;
		abortSave();
		abortLiveCompare();
	});
</script>

{#if eligible}
	<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
	<section
		class="history-panel"
		data-testid="yaml-config-history-panel"
		aria-label={tr(loc, 'Локальная история конфигурации', 'Local config history')}
		onkeydown={handlePanelKeydown}
	>
		<div class="history-bar">
			<button
				type="button"
				bind:this={toggleEl}
				class="history-toggle"
				aria-expanded={expanded}
				aria-controls={bodyId}
				data-testid="yaml-history-toggle"
				onclick={toggleExpanded}
			>
				{#if expanded}
					<ChevronDown size={13} aria-hidden="true" />
				{:else}
					<ChevronRight size={13} aria-hidden="true" />
				{/if}
				<History size={13} aria-hidden="true" />
				<span class="history-toggle-title">{tr(loc, 'История снимков', 'Config history')}</span>
				<span class="history-count tabular-num" data-testid="yaml-history-count">
					{snapshots.length}/{MAX_HISTORY_PER_OBJECT}
				</span>
			</button>
			<span class="history-lifetime-short">
				{tr(loc, 'Только в памяти вкладки', 'Tab memory only')}
			</span>
		</div>

		{#if expanded}
			<div id={bodyId} class="history-body" data-testid="yaml-history-body">
				<p class="history-disclosure" data-testid="yaml-history-disclosure">
					{tr(
						loc,
						`Только в памяти вкладки — сбрасывается при перезагрузке. Без записи в кластер и автоматического отката. Лимит: ${MAX_HISTORY_PER_OBJECT} на объект, ${MAX_HISTORY_TOTAL} всего, ${formatSnapshotSize(MAX_SNAPSHOT_BYTES, loc)} на снимок (сейчас всего: ${totalStats.totalCount}/${MAX_HISTORY_TOTAL}).`,
						`In tab memory only — cleared on reload. Read-only: no cluster writes or automatic restore. Limits: ${MAX_HISTORY_PER_OBJECT} per object, ${MAX_HISTORY_TOTAL} total, ${formatSnapshotSize(MAX_SNAPSHOT_BYTES, loc)} per snapshot (stored globally: ${totalStats.totalCount}/${MAX_HISTORY_TOTAL}).`
					)}
				</p>

				<div class="history-save-row">
					<label class="sr-only" for={labelInputId}>
						{tr(loc, 'Метка снимка', 'Snapshot label')}
					</label>
					<input
						id={labelInputId}
						type="text"
						class="history-input"
						maxlength={MAX_SNAPSHOT_LABEL_LENGTH}
						placeholder={tr(loc, 'Метка снимка (необязательно)', 'Snapshot label (optional)')}
						aria-label={tr(loc, 'Метка снимка', 'Snapshot label')}
						data-testid="yaml-history-label-input"
						bind:value={labelInput}
						onkeydown={handleLabelKeydown}
						disabled={saveState === 'saving' || !canSave}
					/>
					<button
						type="button"
						class="hdr-btn history-save-btn"
						data-testid="yaml-history-save-btn"
						disabled={saveState === 'saving' || !canSave}
						onclick={() => void handleSaveSnapshot()}
					>
						{#if saveState === 'saving'}
							<RefreshCw size={12} class="spinning" aria-hidden="true" />
							<span>{tr(loc, 'Сохранение…', 'Saving…')}</span>
						{:else}
							<Save size={12} aria-hidden="true" />
							<span>{tr(loc, 'Сохранить снимок', 'Save snapshot')}</span>
						{/if}
					</button>
				</div>

				{#if !canSave && eligible}
					<p class="history-note" role="status">
						{tr(
							loc,
							'Сохранение недоступно: отсутствует resourceVersion объекта в инспекторе.',
							'Saving is unavailable: inspector is missing resourceVersion.'
						)}
					</p>
				{/if}

				{#if errorMessage}
					<p class="history-alert history-alert-error" role="alert" data-testid="yaml-history-error">
						{errorMessage}
					</p>
				{/if}
				{#if statusMessage}
					<p class="history-alert history-alert-ok" role="status" data-testid="yaml-history-status">
						{statusMessage}
					</p>
				{/if}

				{#if snapshots.length === 0}
					<p class="history-empty" role="status" data-testid="yaml-history-empty">
						{tr(
							loc,
							'Снимков для этого объекта (UID) пока нет. Нажмите «Сохранить снимок», чтобы зафиксировать конфигурацию без runtime-полей.',
							'No snapshots saved for this object (UID) yet. Click "Save snapshot" to record config without runtime fields.'
						)}
					</p>
				{:else}
					<ul class="history-list" aria-label={tr(loc, 'Сохранённые снимки', 'Saved snapshots')}>
						{#each snapshots as snap (snap.id)}
							<li class="history-item" data-testid="yaml-history-item" data-snapshot-id={snap.id}>
								<div class="history-item-main">
									<span class="history-item-title">{snapshotDisplayTitle(snap)}</span>
									<span class="history-item-meta tabular-num">
										{#if snap.label}
											<span>{formatSnapshotTimestamp(snap.savedAt, loc)}</span>
											<span aria-hidden="true">·</span>
										{/if}
										<span class="mono">rv={snap.resourceVersion}</span>
										<span aria-hidden="true">·</span>
										<span>{formatSnapshotSize(snap.byteSize, loc)}</span>
									</span>
								</div>
								<div class="history-item-actions">
									<button
										type="button"
										class="hdr-btn hdr-btn-quiet history-mini-btn"
										aria-label={tr(
											loc,
											`Сравнить снимок ${snapshotShortLabel(snap)} с live`,
											`Compare snapshot ${snapshotShortLabel(snap)} vs live`
										)}
										data-testid="yaml-history-vs-live-btn"
										disabled={compareLoading}
										onclick={() => handleQuickLiveCompare(snap)}
									>
										<GitCompare size={12} aria-hidden="true" />
										<span>{tr(loc, 'vs Live', 'vs Live')}</span>
									</button>
									<button
										type="button"
										class="hdr-btn hdr-btn-quiet history-icon-btn"
										aria-label={tr(
											loc,
											`Удалить снимок ${snapshotShortLabel(snap)}`,
											`Delete snapshot ${snapshotShortLabel(snap)}`
										)}
										title={tr(loc, 'Удалить снимок', 'Delete snapshot')}
										data-testid="yaml-history-delete-btn"
										onclick={() => handleDeleteSnapshot(snap)}
									>
										<Trash2 size={12} aria-hidden="true" />
									</button>
								</div>
							</li>
						{/each}
					</ul>

					<div class="history-compare-bar">
						<div class="history-compare-field">
							<label class="history-compare-label" for={baseSelectId}>
								{tr(loc, 'База', 'Base')}
							</label>
							<select
								id={baseSelectId}
								class="history-select"
								aria-label={tr(loc, 'Базовый снимок', 'Base snapshot')}
								data-testid="yaml-history-base-select"
								bind:value={compareBaseId}
								onchange={() => {
									userChangedCompareSelection = true;
									abortLiveCompare();
									compareResult = null;
									compareError = '';
									compareIsLive = false;
									compareLiveStale = false;
									compareStaleMessage = '';
								}}
							>
								{#each snapshots as snap (snap.id)}
									<option value={snap.id}>{snapshotOptionLabel(snap)}</option>
								{/each}
							</select>
						</div>

						<div class="history-compare-field">
							<label class="history-compare-label" for={targetSelectId}>
								{tr(loc, 'Сравнить с', 'Compare with')}
							</label>
							<select
								id={targetSelectId}
								class="history-select"
								aria-label={tr(loc, 'Цель сравнения', 'Comparison target')}
								data-testid="yaml-history-target-select"
								bind:value={compareTargetId}
								onchange={() => {
									userChangedCompareSelection = true;
									abortLiveCompare();
									compareResult = null;
									compareError = '';
									compareIsLive = false;
									compareLiveStale = false;
									compareStaleMessage = '';
								}}
							>
								<option value={LIVE_TARGET_ID}>
									{tr(loc, 'Live (свежее чтение)', 'Live (fresh read)')}
								</option>
								{#each snapshots as snap (snap.id)}
									<option value={snap.id}>{snapshotOptionLabel(snap)}</option>
								{/each}
							</select>
						</div>

						<div class="history-compare-actions">
							<button
								type="button"
								class="hdr-btn history-mini-btn"
								data-testid="yaml-history-compare-btn"
								disabled={!canRunCompare || compareLoading}
								onclick={handleCompareSubmit}
							>
								{#if compareLoading}
									<RefreshCw size={12} class="spinning" aria-hidden="true" />
									<span>{tr(loc, 'Загрузка…', 'Loading…')}</span>
								{:else if compareTargetId === LIVE_TARGET_ID && (compareLiveStale || compareResult)}
									<RefreshCw size={12} aria-hidden="true" />
									<span>{tr(loc, 'Обновить live', 'Refresh live')}</span>
								{:else}
									<GitCompare size={12} aria-hidden="true" />
									<span>{tr(loc, 'Сравнить', 'Compare')}</span>
								{/if}
							</button>

							{#if confirmClear}
								<button
									type="button"
									class="hdr-btn history-danger-btn history-mini-btn"
									data-testid="yaml-history-clear-confirm-btn"
									onclick={handleConfirmClearAll}
								>
									{tr(loc, 'Подтвердить очистку', 'Confirm clear')}
								</button>
								<button
									type="button"
									class="hdr-btn hdr-btn-quiet history-mini-btn"
									onclick={() => (confirmClear = false)}
								>
									{tr(loc, 'Отмена', 'Cancel')}
								</button>
							{:else}
								<button
									type="button"
									class="hdr-btn hdr-btn-quiet history-mini-btn"
									data-testid="yaml-history-clear-btn"
									onclick={() => (confirmClear = true)}
								>
									<Trash2 size={12} aria-hidden="true" />
									<span>{tr(loc, 'Очистить', 'Clear')}</span>
								</button>
							{/if}
						</div>
					</div>
				{/if}

				{#if compareLiveStale && compareStaleMessage}
					<p class="history-alert history-alert-warn" role="status" data-testid="yaml-history-stale">
						{compareStaleMessage}
					</p>
				{/if}

				{#if compareError}
					<p class="history-alert history-alert-error" role="alert" data-testid="yaml-history-compare-error">
						{compareError}
					</p>
				{/if}

				{#if compareResult}
					<div class="history-diff-shell" data-testid="yaml-history-diff-view">
						<div class="history-diff-header">
							<div class="history-diff-pair">
								<span class="history-diff-side history-diff-left">
									<span aria-hidden="true">−</span>
									<span class="mono">{compareLeftLabel}</span>
								</span>
								<span class="history-diff-arrow" aria-hidden="true">→</span>
								<span class="history-diff-side history-diff-right">
									<span aria-hidden="true">+</span>
									<span class="mono">{compareRightLabel}</span>
								</span>
								{#if compareIsLive && compareLiveRv && compareLiveInspectorRv && compareLiveRv !== compareLiveInspectorRv}
									<span class="history-rv-note tabular-num">
										{tr(
											loc,
											`(в инспекторе rv=${compareLiveInspectorRv})`,
											`(Inspector rv=${compareLiveInspectorRv})`
										)}
									</span>
								{/if}
							</div>
							<div class="history-diff-head-right">
								{#if compareResult.diff.status !== 'too-large'}
									<span class="history-diff-stat history-diff-stat-add tabular-num">
										+{compareResult.diff.addedCount}
									</span>
									<span class="history-diff-stat history-diff-stat-rem tabular-num">
										−{compareResult.diff.removedCount}
									</span>
								{/if}
								<button
									type="button"
									class="hdr-btn hdr-btn-quiet history-icon-btn"
									aria-label={tr(loc, 'Закрыть diff', 'Close diff')}
									title={tr(loc, 'Закрыть diff', 'Close diff')}
									onclick={clearDiffView}
								>
									<X size={12} aria-hidden="true" />
								</button>
							</div>
						</div>

						<div class="history-ignored">
							<span>{tr(loc, 'Исключены runtime-поля:', 'Ignored runtime fields:')}</span>
							<span class="mono">status, uid, resourceVersion, managedFields, namespace, timestamps, generation, ownerReferences[].uid, last-applied-configuration, deployment.kubernetes.io/revision</span>
						</div>

						{#if compareResult.diff.status === 'equal'}
							<div class="history-equal" role="status" data-testid="yaml-history-equal">
								<CheckCircle2 size={14} aria-hidden="true" />
								<span>
									{tr(
										loc,
										'Изменений конфигурации нет (после исключения runtime-полей).',
										'No configuration changes (after ignoring runtime fields).'
									)}
								</span>
							</div>
						{:else if compareResult.diff.status === 'too-large'}
							<div class="history-alert history-alert-warn" role="alert" data-testid="yaml-history-too-large">
								<AlertTriangle size={14} aria-hidden="true" />
								<span>{diffLimitMessage}</span>
							</div>
						{:else}
							<div
								class="history-diff-scroll"
								role="region"
								aria-label={tr(loc, 'Сравнение снимков конфигурации', 'Config snapshot diff')}
							>
								<table class="history-diff-table">
									<thead class="sr-only">
										<tr>
											<th scope="col">{tr(loc, 'Строка слева', 'Left line')}</th>
											<th scope="col">{tr(loc, 'Строка справа', 'Right line')}</th>
											<th scope="col">{tr(loc, 'Тип изменения', 'Change')}</th>
											<th scope="col">{tr(loc, 'Содержимое', 'Content')}</th>
										</tr>
									</thead>
									<tbody>
										{#each displayedDiff.hunks as hunk, hIdx (hIdx)}
											<tr class="history-diff-hunk">
												<td colspan="4">{hunk.header}</td>
											</tr>
											{#each hunk.lines as line, lIdx (lIdx)}
												<tr
													class="history-diff-row"
													class:history-diff-added={line.type === 'added'}
													class:history-diff-removed={line.type === 'removed'}
													data-diff-type={line.type}
												>
													<td class="history-diff-ln tabular-num">{line.leftLine ?? ''}</td>
													<td class="history-diff-ln tabular-num">{line.rightLine ?? ''}</td>
													<td class="history-diff-mark" aria-hidden="true">
														{line.type === 'added' ? '+' : line.type === 'removed' ? '−' : ''}
													</td>
													<td class="history-diff-code">{line.text}</td>
												</tr>
											{/each}
										{/each}
									</tbody>
								</table>
							</div>
							{#if displayedDiff.truncated}
								<div class="history-diff-truncated" role="status">
									{tr(
										loc,
										`Показаны первые ${MAX_RENDERED_HISTORY_DIFF_LINES} из ${displayedDiff.totalLines} строк diff.`,
										`Showing first ${MAX_RENDERED_HISTORY_DIFF_LINES} of ${displayedDiff.totalLines} diff lines.`
									)}
								</div>
							{/if}
						{/if}
					</div>
				{/if}
			</div>
		{/if}
	</section>
{/if}

<style>
	.history-panel {
		display: flex;
		flex-direction: column;
		min-width: 0;
		flex-shrink: 0;
		margin-bottom: 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		overflow: hidden;
	}

	.history-bar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 4px 10px;
		min-height: 30px;
		flex-wrap: wrap;
	}

	.history-toggle {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		padding: 2px 4px;
		border: 0;
		border-radius: var(--radius-xs);
		background: transparent;
		color: var(--text-bright);
		font-size: 12px;
		font-weight: 500;
		cursor: pointer;
	}

	.history-toggle:hover {
		background: var(--bg-hover);
	}

	.history-toggle:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.history-count {
		padding: 0 5px;
		border-radius: var(--radius-xs);
		background: var(--badge-info-bg);
		color: var(--accent);
		font-size: 11px;
		font-weight: 500;
		line-height: 1.5;
	}

	.history-lifetime-short {
		font-size: 11px;
		color: var(--text-dim);
	}

	.history-body {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 8px 10px 10px;
		border-top: 1px solid var(--border-subtle);
		min-width: 0;
	}

	.history-disclosure {
		margin: 0;
		font-size: 11px;
		color: var(--text-muted);
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.history-save-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
		min-width: 0;
	}

	.history-input,
	.history-select {
		height: 26px;
		min-width: 0;
		padding: 0 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		color: var(--text-bright);
		font-size: 12px;
		outline: none;
	}

	.history-input {
		flex: 1 1 180px;
	}

	.history-select {
		flex: 1 1 160px;
		max-width: 340px;
		font-family: var(--font-mono);
		font-size: 11.5px;
		cursor: pointer;
	}

	.history-input:focus-visible,
	.history-select:focus-visible {
		border-color: var(--focus-color);
		box-shadow: 0 0 0 2px var(--focus-ring);
	}

	.history-input:disabled,
	.history-select:disabled {
		opacity: 0.55;
		cursor: not-allowed;
	}

	.history-save-btn {
		height: 26px;
		flex-shrink: 0;
	}

	.history-note {
		margin: 0;
		font-size: 11px;
		color: var(--status-warn);
	}

	.history-alert {
		display: flex;
		align-items: flex-start;
		gap: 6px;
		margin: 0;
		padding: 5px 8px;
		border-left: 2px solid var(--border);
		font-size: 11.5px;
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.history-alert-error {
		border-left-color: var(--status-error);
		color: var(--status-error);
	}

	.history-alert-warn {
		border-left-color: var(--status-warn);
		color: var(--status-warn);
	}

	.history-alert-ok {
		border-left-color: var(--status-running);
		color: var(--status-running);
	}

	.history-empty {
		margin: 0;
		padding: 6px 0 2px;
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.history-list {
		list-style: none;
		margin: 0;
		padding: 0;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		max-height: 196px;
		overflow: auto;
	}

	.history-item {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 5px 8px;
		min-width: 0;
		border-bottom: 1px solid var(--border-subtle);
	}

	.history-item:last-child {
		border-bottom: 0;
	}

	.history-item-main {
		display: flex;
		flex-direction: column;
		gap: 1px;
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.history-item-title {
		font-size: 12px;
		font-weight: 500;
		color: var(--text-bright);
	}

	.history-item-meta {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px;
		font-size: 11px;
		color: var(--text-muted);
	}

	.history-item-actions {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		flex-shrink: 0;
	}

	.history-mini-btn {
		height: 24px;
		padding: 0 7px;
		font-size: 11.5px;
	}

	.history-icon-btn {
		height: 24px;
		min-width: 24px;
		padding: 0 5px;
	}

	.history-danger-btn {
		border-color: var(--status-error);
		color: var(--status-error);
	}

	.history-compare-bar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 8px;
		min-width: 0;
	}

	.history-compare-field {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		min-width: 0;
		max-width: 100%;
		flex: 1 1 200px;
	}

	.history-compare-label {
		font-size: 11px;
		color: var(--text-muted);
		white-space: nowrap;
		flex-shrink: 0;
	}

	.history-compare-actions {
		display: inline-flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px;
		flex-shrink: 0;
	}

	.history-diff-shell {
		display: flex;
		flex-direction: column;
		min-width: 0;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		overflow: hidden;
	}

	.history-diff-header {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 6px 10px;
		padding: 5px 8px;
		background: var(--bg-subtle);
		border-bottom: 1px solid var(--border-subtle);
		font-size: 11.5px;
	}

	.history-diff-pair {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px 6px;
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.history-diff-side {
		display: inline-flex;
		align-items: baseline;
		gap: 3px;
		color: var(--text-bright);
	}

	.history-diff-left > :first-child {
		color: var(--status-error);
		font-weight: 700;
	}

	.history-diff-right > :first-child {
		color: var(--status-running);
		font-weight: 700;
	}

	.history-diff-arrow {
		color: var(--text-dim);
	}

	.history-rv-note {
		font-size: 11px;
		color: var(--text-muted);
	}

	.history-diff-head-right {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.history-diff-stat {
		font-family: var(--font-mono);
		font-size: 11.5px;
		font-weight: 600;
	}

	.history-diff-stat-add {
		color: var(--status-running);
	}

	.history-diff-stat-rem {
		color: var(--status-error);
	}

	.history-ignored {
		display: flex;
		flex-wrap: wrap;
		gap: 2px 6px;
		padding: 4px 8px;
		font-size: 10.5px;
		color: var(--text-dim);
		border-bottom: 1px solid var(--border-subtle);
		overflow-wrap: anywhere;
	}

	.history-equal {
		display: flex;
		align-items: center;
		gap: 6px;
		padding: 10px;
		background: var(--badge-success-bg);
		color: var(--status-running);
		font-size: 12px;
		font-weight: 500;
	}

	.history-diff-scroll {
		max-height: 300px;
		overflow: auto;
	}

	.history-diff-table {
		width: 100%;
		border-collapse: collapse;
		font-family: var(--font-mono);
		font-size: 11.5px;
		line-height: 1.45;
		color: var(--text);
	}

	.history-diff-hunk td {
		padding: 2px 8px;
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 11px;
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border-subtle);
		user-select: none;
	}

	.history-diff-hunk:first-child td {
		border-top: 0;
	}

	.history-diff-added {
		background: var(--badge-success-bg);
		color: var(--text-bright);
	}

	.history-diff-added .history-diff-mark {
		color: var(--status-running);
	}

	.history-diff-removed {
		background: var(--badge-danger-bg);
		color: var(--text-bright);
	}

	.history-diff-removed .history-diff-mark {
		color: var(--status-error);
	}

	.history-diff-ln {
		width: 1%;
		min-width: 34px;
		padding: 0 5px;
		text-align: right;
		color: var(--text-dim);
		background: var(--bg-subtle);
		border-right: 1px solid var(--border-subtle);
		user-select: none;
		vertical-align: top;
	}

	.history-diff-mark {
		width: 1%;
		min-width: 18px;
		padding: 0 4px;
		text-align: center;
		font-weight: 600;
		user-select: none;
		vertical-align: top;
	}

	.history-diff-code {
		padding: 0 8px 0 4px;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		vertical-align: top;
		user-select: text;
	}

	.history-diff-truncated {
		padding: 5px 8px;
		font-size: 11px;
		color: var(--text-muted);
		background: var(--bg-subtle);
		border-top: 1px solid var(--border-subtle);
	}

	.mono {
		font-family: var(--font-mono);
	}
</style>
