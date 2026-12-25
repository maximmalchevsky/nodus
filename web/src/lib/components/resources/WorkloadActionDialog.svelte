<script module lang="ts">
	let nextId = 0;
</script>

<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import { AlertTriangle, Check, Clock, ExternalLink, Play, RefreshCw, RotateCcw, X } from '@lucide/svelte';
	import { clustersStore } from '../../stores/clusters';
	import { ApiClientError } from '../../api/client';
	import type { RawResource } from '../../api/types';
	import {
		buildRollbackIntent,
		buildRunJobIntent,
		commitWorkloadAction,
		JOB_NAME_MAX_LENGTH,
		previewWorkloadAction,
		suggestManualJobName,
		validateManualJobName,
		workloadActionLabel,
		type WorkloadActionIntent,
		type WorkloadActionKind,
		type WorkloadReplicaSetRef
	} from '../../api/workloadActions';
	import { resourceReferencePath } from '../../resources/resourceLinks';
	import { localeStore, tr } from '../../i18n';

	export interface WorkloadActionAccepted {
		action: WorkloadActionKind;
		jobName?: string;
		replicaSet?: WorkloadReplicaSetRef;
	}

	interface Props {
		clusterId: string;
		action: WorkloadActionKind;
		source: RawResource;
		replicaSet?: WorkloadReplicaSetRef | null;
		targetEligible?: boolean;
		onClose: () => void;
		onAccepted: (info: WorkloadActionAccepted) => void;
		onRefresh?: () => void;
	}

	type Phase = 'idle' | 'previewing' | 'ready' | 'committing' | 'expired' | 'unknown' | 'done';

	interface PreviewState {
		previewId: string;
		expiresAt: string;
		expiresAtMs: number;
		before: string;
		after: string;
		intent: WorkloadActionIntent;
		scopeKey: string;
	}

	type ErrState =
		| { kind: 'invalid-id' | 'invalid-expiry' | 'expired' | 'unknown' | 'invalidated' }
		| { kind: 'preview' | 'commit'; error: unknown };

	const MAX_TIMEOUT_MS = 2_147_483_647;
	const uid = ++nextId;
	const titleId = `workload-action-title-${uid}`;
	const descId = `workload-action-desc-${uid}`;
	const jobNameId = `workload-job-name-${uid}`;
	const jobHintId = `workload-job-hint-${uid}`;
	const confirmInputId = `workload-confirm-name-${uid}`;
	const confirmHintId = `workload-confirm-hint-${uid}`;

	let {
		clusterId,
		action,
		source,
		replicaSet = null,
		targetEligible = true,
		onClose,
		onAccepted,
		onRefresh
	}: Props = $props();

	let loc = $derived($localeStore);

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let jobNameInputEl = $state<HTMLInputElement | null>(null);
	let previewBtnEl = $state<HTMLButtonElement | null>(null);
	let confirmInputEl = $state<HTMLInputElement | null>(null);
	let cancelBtnEl = $state<HTMLButtonElement | null>(null);
	let jobLinkEl = $state<HTMLAnchorElement | null>(null);

	let jobName = $state(
		untrack(() => (action === 'runJob' ? suggestManualJobName(source.metadata?.name || '') : ''))
	);
	let phase = $state<Phase>('idle');
	let preview = $state<PreviewState | null>(null);
	let typedName = $state('');
	let remainingSec = $state(0);
	let errorState = $state<ErrState | null>(null);
	let acceptedSnapshot = $state<{
		clusterId: string;
		namespace: string;
		sourceName: string;
		action: WorkloadActionKind;
		jobName?: string;
		replicaSet?: WorkloadReplicaSetRef;
	} | null>(null);

	let controller: AbortController | null = null;
	let expiryTimer: ReturnType<typeof setTimeout> | null = null;
	let tickTimer: ReturnType<typeof setInterval> | null = null;
	let reqGen = 0;
	let destroyed = false;
	let closeNotified = false;
	let commitGuard = false;

	let isRunJob = $derived(action === 'runJob');
	let sourceKind = $derived(isRunJob ? 'CronJob' : 'Deployment');
	let sourceNamespace = $derived(source.metadata?.namespace || '');
	let sourceName = $derived(source.metadata?.name || '');
	let sourceUid = $derived(source.metadata?.uid || '');
	let sourceRv = $derived(source.metadata?.resourceVersion || '');
	let isCronJobSuspended = $derived(
		isRunJob && Boolean((source.spec as Record<string, unknown> | undefined)?.suspend === true)
	);

	let clusterLabel = $derived.by(() => {
		const c = $clustersStore.find((x) => x.id === clusterId);
		return c?.displayName || c?.context || clusterId;
	});

	let jobNameValid = $derived(!isRunJob || validateManualJobName(jobName));
	let currentIntent = $derived.by<WorkloadActionIntent | null>(() => {
		if (!targetEligible) return null;
		return isRunJob
			? buildRunJobIntent(source, jobName)
			: buildRollbackIntent(source, replicaSet);
	});

	let identityKey = $derived(
		JSON.stringify([clusterId, action, sourceNamespace, sourceName, sourceUid])
	);
	let commitScopeKey = $derived(
		JSON.stringify([
			clusterId,
			action,
			sourceNamespace,
			sourceName,
			sourceUid,
			isRunJob ? jobName : (replicaSet?.uid ?? null)
		])
	);
	let scopeKey = $derived(
		JSON.stringify([
			clusterId,
			action,
			sourceNamespace,
			sourceName,
			sourceUid,
			sourceRv,
			targetEligible,
			isRunJob ? jobName : null,
			isRunJob ? null : (replicaSet?.name ?? null),
			isRunJob ? null : (replicaSet?.uid ?? null),
			isRunJob ? null : (replicaSet?.resourceVersion ?? null),
			isRunJob ? null : (replicaSet?.revision ?? null)
		])
	);

	let actionLabel = $derived(workloadActionLabel(action, loc));
	let impactText = $derived(
		isRunJob
			? tr(
					loc,
					'Будет создан независимый Job из шаблона CronJob. Он запускается вне расписания и не меняет последующие запуски по расписанию.',
					'Creates an independent Job from the CronJob template. It runs independently of the schedule and does not alter future scheduled runs.'
				)
			: tr(
					loc,
					'Откат применит весь шаблон Pod выбранной ReplicaSet — могут измениться не только образы, но и переменные, ресурсы, метки и другие поля.',
					"Rolling back applies the selected ReplicaSet's full Pod template — this can change more than images (env vars, resources, labels, and other fields)."
				)
	);

	let nameMatches = $derived(sourceName.length > 0 && typedName === sourceName);
	let canPreview = $derived(
		targetEligible &&
			currentIntent !== null &&
			(phase === 'idle' || phase === 'ready' || phase === 'expired')
	);
	let canConfirm = $derived(
		targetEligible &&
			phase === 'ready' &&
			preview !== null &&
			preview.scopeKey === scopeKey &&
			nameMatches
	);
	let isBusy = $derived(phase === 'previewing' || phase === 'committing');
	let canDismiss = $derived(phase !== 'committing');
	let createdJobHref = $derived(
		acceptedSnapshot?.action === 'runJob' && acceptedSnapshot.jobName
			? resourceReferencePath(
					acceptedSnapshot.clusterId,
					{ apiVersion: 'batch/v1', kind: 'Job', name: acceptedSnapshot.jobName },
					acceptedSnapshot.namespace
				)
			: null
	);

	let dryRunLabel = $derived(
		phase === 'previewing'
			? tr(loc, 'Dry run…', 'Running…')
			: phase === 'ready'
				? tr(loc, 'Повторить dry run', 'Re-run dry run')
				: phase === 'expired'
					? tr(loc, 'Новый dry run', 'New dry run')
					: tr(loc, 'Запустить dry run', 'Run dry run')
	);

	let confirmLabel = $derived(
		phase === 'committing'
			? tr(loc, 'Отправка…', 'Submitting…')
			: isRunJob
				? tr(loc, 'Запустить Job', 'Run Job')
				: tr(loc, 'Подтвердить откат', 'Confirm rollback')
	);

	let errorText = $derived.by(() => {
		const state = errorState;
		if (!state) return null;
		if (state.kind === 'invalidated') {
			return tr(
				loc,
				'Предпросмотр сброшен: параметры или объект изменились. Запустите dry run снова.',
				'Preview invalidated because inputs or resource changed. Run dry run again.'
			);
		}
		if (state.kind === 'invalid-id') {
			return tr(
				loc,
				'Сервер не вернул previewId. Запустите dry run снова.',
				'Server did not return a preview ID. Run dry run again.'
			);
		}
		if (state.kind === 'invalid-expiry') {
			return tr(
				loc,
				'Некорректный срок действия предпросмотра.',
				'Invalid preview expiration time.'
			);
		}
		if (state.kind === 'expired') {
			return tr(
				loc,
				'Предпросмотр истёк. Запустите dry run снова.',
				'Preview expired. Run dry run again.'
			);
		}
		if (state.kind === 'unknown') {
			return tr(
				loc,
				'Не удалось подтвердить результат. Операция могла уже выполниться — не повторяйте автоматически; обновите данные и проверьте состояние.',
				'Could not confirm the outcome. The action may have already run — do not retry blindly; refresh and verify the current state.'
			);
		}
		if (state.kind !== 'preview' && state.kind !== 'commit') {
			return null;
		}
		const err = state.error;
		if (err instanceof ApiClientError) {
			if (err.status === 410 || /EXPIRED/i.test(err.code)) {
				return tr(
					loc,
					'Предпросмотр истёк. Запустите dry run снова.',
					'Preview expired. Run dry run again.'
				);
			}
			if (err.status === 409 || err.code === 'RESOURCE_CHANGED') {
				return isRunJob
					? tr(
							loc,
							'Конфликт: CronJob изменился или Job с таким именем уже существует. Обновите данные и запустите новый dry run.',
							'Conflict: the CronJob changed or a Job with that name already exists. Refresh and run a new dry run.'
						)
					: tr(
							loc,
							'Конфликт: Deployment или ReplicaSet изменились в кластере. Обновите данные и запустите новый dry run.',
							'Conflict: the Deployment or ReplicaSet changed in the cluster. Refresh and run a new dry run.'
						);
			}
			if (err.status === 403 || err.code === 'FORBIDDEN') {
				return tr(
					loc,
					'Недостаточно прав для выполнения операции.',
					'Insufficient permissions for this operation.'
				);
			}
			if (err.status === 401 || err.code === 'UNAUTHORIZED') {
				return tr(
					loc,
					'Сессия не подтверждена (401). Повторите dry run.',
					'Session is not authenticated (401). Run dry run again.'
				);
			}
			if (err.message) return err.message;
		}
		return err instanceof Error && err.message
			? err.message
			: tr(loc, 'Не удалось выполнить запрос.', 'Request failed.');
	});

	const fmtRemaining = (sec: number) => {
		const s = Math.max(0, Math.floor(sec));
		return s >= 60
			? `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
			: loc === 'en'
				? `${s}s`
				: `${s} с`;
	};
	const fmtTime = (iso: string) => {
		const ts = Date.parse(iso);
		return Number.isFinite(ts)
			? new Date(ts).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
					hour: '2-digit',
					minute: '2-digit',
					second: '2-digit'
				})
			: iso;
	};
	const isExpiredErr = (err: unknown) =>
		err instanceof ApiClientError && (err.status === 410 || /EXPIRED/i.test(err.code));
	const isUnknownCommitErr = (err: unknown) =>
		!(err instanceof ApiClientError) ||
		err.status === 0 ||
		err.status === 408 ||
		err.status >= 500 ||
		/UNKNOWN/i.test(err.code);

	function ensureOpen() {
		if (!destroyed && !closeNotified && dialogEl?.isConnected && !dialogEl.open) {
			try {
				dialogEl.showModal();
			} catch {
				// Wait for settle if browser blocks synchronous reopen
			}
		}
	}
	function clearTimers() {
		if (expiryTimer !== null) clearTimeout(expiryTimer);
		if (tickTimer !== null) clearInterval(tickTimer);
		expiryTimer = null;
		tickTimer = null;
	}
	function clearPreview() {
		clearTimers();
		preview = null;
		typedName = '';
		remainingSec = 0;
	}
	function abortActive() {
		const c = controller;
		controller = null;
		c?.abort();
	}
	function expire() {
		clearPreview();
		phase = 'expired';
		errorState = { kind: 'expired' };
	}
	function checkExpiry(): boolean {
		if (phase !== 'ready' || !preview) return false;
		const left = preview.expiresAtMs - Date.now();
		if (left <= 0) {
			expire();
			return true;
		}
		remainingSec = Math.max(0, Math.ceil(left / 1000));
		return false;
	}
	function startTimers(expiresAtMs: number) {
		clearTimers();
		const left = expiresAtMs - Date.now();
		if (left <= 0) {
			expire();
			return;
		}
		remainingSec = Math.max(0, Math.ceil(left / 1000));
		expiryTimer = setTimeout(() => {
			if (!destroyed) checkExpiry();
		}, Math.min(left, MAX_TIMEOUT_MS));
		tickTimer = setInterval(() => {
			if (!destroyed) checkExpiry();
		}, 1000);
	}
	function resetState(invalidated = false, regenerateJobName = false) {
		reqGen++;
		commitGuard = false;
		abortActive();
		clearPreview();
		acceptedSnapshot = null;
		errorState = invalidated ? { kind: 'invalidated' } : null;
		phase = 'idle';
		if (regenerateJobName && action === 'runJob') {
			jobName = suggestManualJobName(source.metadata?.name || '');
		}
	}
	async function focusEl(el: HTMLElement | null) {
		await tick();
		if (!destroyed && phase !== 'committing') {
			el?.focus({ preventScroll: true });
		}
	}

	let lastIdentity = untrack(() => identityKey);
	let lastCommitScope = untrack(() => commitScopeKey);
	let lastScope = untrack(() => scopeKey);

	$effect(() => {
		const nextIdentity = identityKey;
		const nextCommitScope = commitScopeKey;
		const nextScope = scopeKey;
		if (nextScope === lastScope && nextIdentity === lastIdentity && nextCommitScope === lastCommitScope) {
			return;
		}
		const identityChanged = nextIdentity !== lastIdentity;
		const commitScopeChanged = nextCommitScope !== lastCommitScope;
		lastIdentity = nextIdentity;
		lastCommitScope = nextCommitScope;
		lastScope = nextScope;

		untrack(() => {
			if (identityChanged) {
				resetState(false, true);
				return;
			}
			if (phase === 'done') {
				// Keep the accepted confirmation and created Job link visible across post-commit refreshes.
				return;
			}
			if (phase === 'committing') {
				// Only abort an in-flight commit if target identity changed; RV bumps during write are normal.
				if (commitScopeChanged) {
					resetState(true, false);
				}
				return;
			}
			if (phase === 'unknown') {
				// Preserve unknown-outcome warning for the same object to prevent blind retries.
				return;
			}
			const hadActive = phase === 'ready' || phase === 'previewing';
			resetState(hadActive, false);
		});
	});

	async function runPreview() {
		if (destroyed || !canPreview || !currentIntent) return;
		const gen = ++reqGen;
		const key = scopeKey;
		const cId = clusterId;
		const intentSnapshot = currentIntent;

		abortActive();
		clearPreview();
		errorState = null;
		phase = 'previewing';
		const ctrl = new AbortController();
		controller = ctrl;

		try {
			const res = await previewWorkloadAction(cId, intentSnapshot, ctrl.signal);
			if (destroyed || gen !== reqGen || key !== scopeKey || ctrl.signal.aborted) return;

			const previewId = typeof res?.previewId === 'string' ? res.previewId.trim() : '';
			const expiresAt = typeof res?.expiresAt === 'string' ? res.expiresAt : '';
			const expiresAtMs = Date.parse(expiresAt);
			if (!previewId) {
				phase = 'idle';
				errorState = { kind: 'invalid-id' };
				void focusEl(previewBtnEl);
				return;
			}
			if (!Number.isFinite(expiresAtMs)) {
				phase = 'idle';
				errorState = { kind: 'invalid-expiry' };
				void focusEl(previewBtnEl);
				return;
			}
			if (expiresAtMs <= Date.now()) {
				expire();
				void focusEl(previewBtnEl);
				return;
			}

			preview = {
				previewId,
				expiresAt,
				expiresAtMs,
				before: typeof res.before === 'string' ? res.before : '',
				after: typeof res.after === 'string' ? res.after : '',
				intent: intentSnapshot,
				scopeKey: key
			};
			phase = 'ready';
			startTimers(expiresAtMs);
			await tick();
			if (!destroyed && gen === reqGen && phase === 'ready') {
				confirmInputEl?.focus({ preventScroll: true });
			}
		} catch (err) {
			if (
				destroyed ||
				gen !== reqGen ||
				key !== scopeKey ||
				ctrl.signal.aborted ||
				(err as { name?: string })?.name === 'AbortError'
			) {
				return;
			}
			clearPreview();
			if (isExpiredErr(err)) expire();
			else {
				phase = 'idle';
				errorState = { kind: 'preview', error: err };
			}
			void focusEl(previewBtnEl);
		} finally {
			if (controller === ctrl) controller = null;
		}
	}

	async function confirmAction() {
		if (destroyed || commitGuard || !canConfirm || !preview) return;
		if (checkExpiry()) {
			void focusEl(previewBtnEl);
			return;
		}

		commitGuard = true;
		const gen = ++reqGen;
		const reqCommitScope = commitScopeKey;
		const cId = clusterId;
		const intentSnapshot = preview.intent;
		const pvId = preview.previewId;
		const name = typedName;
		const info: WorkloadActionAccepted =
			intentSnapshot.action === 'runJob'
				? { action: 'runJob', jobName: intentSnapshot.jobName }
				: { action: 'rollback', replicaSet: intentSnapshot.replicaSet };

		abortActive();
		clearTimers();
		errorState = null;
		phase = 'committing';
		const ctrl = new AbortController();
		controller = ctrl;

		try {
			const result = await commitWorkloadAction(cId, intentSnapshot, pvId, name, ctrl.signal);
			if (destroyed || gen !== reqGen || reqCommitScope !== commitScopeKey || ctrl.signal.aborted) {
				return;
			}
			if (result?.accepted !== true) {
				clearPreview();
				phase = 'unknown';
				errorState = { kind: 'unknown' };
				ensureOpen();
				void focusEl(cancelBtnEl);
				return;
			}
			clearPreview();
			acceptedSnapshot = {
				clusterId: cId,
				namespace: intentSnapshot.namespace,
				sourceName: intentSnapshot.name,
				action: intentSnapshot.action,
				jobName: info.jobName,
				replicaSet: info.replicaSet
			};
			phase = 'done';
			onAccepted(info);
			await tick();
			if (!destroyed && phase === 'done') {
				(info.action === 'runJob' && jobLinkEl ? jobLinkEl : cancelBtnEl)?.focus({
					preventScroll: true
				});
			}
		} catch (err) {
			if (destroyed || gen !== reqGen || reqCommitScope !== commitScopeKey || ctrl.signal.aborted) {
				return;
			}
			clearPreview();
			if (isExpiredErr(err)) {
				expire();
				ensureOpen();
				void focusEl(previewBtnEl);
			} else if (isUnknownCommitErr(err)) {
				phase = 'unknown';
				errorState = { kind: 'unknown' };
				ensureOpen();
				void focusEl(cancelBtnEl);
			} else {
				phase = 'idle';
				errorState = { kind: 'commit', error: err };
				ensureOpen();
				void focusEl(previewBtnEl);
			}
		} finally {
			if (gen === reqGen) commitGuard = false;
			if (controller === ctrl) controller = null;
		}
	}

	function regenerateName() {
		if (phase === 'committing' || phase === 'done' || phase === 'unknown') return;
		jobName = suggestManualJobName(source.metadata?.name || '');
	}

	function notifyClose() {
		if (!destroyed && !closeNotified) {
			closeNotified = true;
			onClose();
		}
	}
	function requestClose() {
		if (!canDismiss) return;
		reqGen++;
		abortActive();
		clearTimers();
		if (dialogEl?.open) dialogEl.close();
		notifyClose();
	}
	function handleClose() {
		if (!destroyed && phase === 'committing') {
			ensureOpen();
			return;
		}
		reqGen++;
		abortActive();
		clearTimers();
		notifyClose();
	}

	onMount(() => {
		if (dialogEl && !dialogEl.open) dialogEl.showModal();
		const onVis = () => {
			if (document.visibilityState === 'visible') checkExpiry();
		};
		document.addEventListener('visibilitychange', onVis);
		void tick().then(() => {
			if (destroyed) return;
			const target =
				isRunJob && jobNameInputEl && !jobNameInputEl.disabled
					? jobNameInputEl
					: previewBtnEl && !previewBtnEl.disabled
						? previewBtnEl
						: cancelBtnEl;
			target?.focus({ preventScroll: true });
		});
		return () => {
			destroyed = true;
			document.removeEventListener('visibilitychange', onVis);
			reqGen++;
			abortActive();
			clearTimers();
			if (dialogEl?.open) dialogEl.close();
		};
	});

	onDestroy(() => {
		destroyed = true;
		reqGen++;
		abortActive();
		clearPreview();
	});
</script>

<dialog
	bind:this={dialogEl}
	class="workload-dialog"
	aria-modal="true"
	aria-labelledby={titleId}
	aria-describedby={descId}
	oncancel={(e) => {
		e.preventDefault();
		requestClose();
	}}
	onclose={handleClose}
>
	<div class="wl-shell">
		<header class="wl-head">
			<div class="wl-heading">
				<span class="wl-icon" aria-hidden="true">
					{#if isRunJob}
						<Play size={14} />
					{:else}
						<RotateCcw size={14} />
					{/if}
				</span>
				<div class="wl-titles">
					<h2 id={titleId} class="wl-title">{actionLabel}</h2>
					<span class="wl-sub mono">{sourceKind} · {sourceName}</span>
				</div>
			</div>
			<button
				type="button"
				class="wl-close"
				aria-label={tr(loc, 'Закрыть', 'Close')}
				disabled={!canDismiss}
				onclick={requestClose}
			>
				<X size={15} aria-hidden="true" />
			</button>
		</header>

		<div class="wl-body">
			<p id={descId} class="wl-note">
				{impactText}
				{#if isCronJobSuspended}
					{' '}
					<strong>
						{tr(
							loc,
							'CronJob приостановлен, но ручной Job всё равно будет создан.',
							'CronJob is suspended, but the manual Job will still be created.'
						)}
					</strong>
				{/if}
			</p>

			<dl class="wl-meta">
				<div>
					<dt>{tr(loc, 'Кластер', 'Cluster')}</dt>
					<dd title={clusterId}>{clusterLabel}</dd>
				</div>
				<div>
					<dt>Namespace</dt>
					<dd class="mono">{sourceNamespace || '—'}</dd>
				</div>
				<div>
					<dt>{sourceKind}</dt>
					<dd class="mono">{sourceName || '—'}</dd>
				</div>
				{#if !isRunJob && replicaSet}
					<div>
						<dt>ReplicaSet</dt>
						<dd class="mono">{replicaSet.name} (rev {replicaSet.revision})</dd>
					</div>
				{/if}
			</dl>

			{#if !targetEligible && phase !== 'done' && phase !== 'committing' && phase !== 'unknown'}
				<div class="alert alert-warning wl-banner" role="alert">
					<AlertTriangle size={14} aria-hidden="true" />
					<span>
						{isRunJob
							? tr(
									loc,
									'Операция недоступна для этого CronJob. Обновите данные.',
									'This action is unavailable for this CronJob. Refresh the resource.'
								)
							: tr(
									loc,
									'Откат недоступен для выбранной ReplicaSet или Deployment (приостановлен, удаляется, либо данные устарели).',
									'Rollback is unavailable for this ReplicaSet or Deployment (paused, terminating, or stale/missing data).'
								)}
					</span>
				</div>
			{/if}

			{#if isRunJob && phase !== 'done' && phase !== 'unknown'}
				<section class="wl-sec" aria-label={tr(loc, 'Имя ручного Job', 'Manual Job name')}>
					<div class="wl-sec-head">
						<label class="wl-label" for={jobNameId}>
							{tr(loc, 'Имя создаваемого Job', 'New Job name')}
						</label>
						<button
							type="button"
							class="btn btn-sm"
							disabled={isBusy || !targetEligible}
							onclick={regenerateName}
						>
							{tr(loc, 'Новое имя', 'Regenerate')}
						</button>
					</div>
					<input
						bind:this={jobNameInputEl}
						id={jobNameId}
						type="text"
						class="input mono wl-input"
						maxlength={JOB_NAME_MAX_LENGTH}
						autocomplete="off"
						autocapitalize="off"
						spellcheck="false"
						aria-describedby={jobHintId}
						aria-invalid={jobName.length > 0 && !jobNameValid ? 'true' : undefined}
						disabled={isBusy || !targetEligible}
						bind:value={jobName}
						onkeydown={(e) => {
							if (e.key === 'Enter') e.preventDefault();
						}}
					/>
					<p id={jobHintId} class="wl-hint" class:warn={!jobNameValid}>
						{!jobNameValid
							? tr(
									loc,
									'Допустимы строчные латинские буквы, цифры и «-», длина до 63 символов, начало с «manual-», окончание на букву или цифру.',
									'Must start with "manual-", be up to 63 chars, use lowercase letters, digits, or "-", and end with a letter or digit.'
								)
							: tr(
									loc,
									'Уникальное DNS-1123 имя с префиксом manual-. Изменение имени сбросит dry run.',
									'Unique DNS-1123 label starting with manual-. Editing resets dry run.'
								)}
					</p>
				</section>
			{/if}

			<section class="wl-sec" aria-label={tr(loc, 'Предпросмотр dry run', 'Dry run preview')}>
				<div class="wl-sec-head">
					<span class="wl-sec-title">{tr(loc, '1. Dry run', '1. Dry run')}</span>
					<button
						bind:this={previewBtnEl}
						type="button"
						class={phase === 'ready' ? 'btn btn-sm' : 'btn btn-sm btn-primary'}
						disabled={!canPreview}
						onclick={() => void runPreview()}
					>
						<RefreshCw size={12} class={phase === 'previewing' ? 'spinning' : ''} aria-hidden="true" />
						<span>{dryRunLabel}</span>
					</button>
				</div>
				<p class="wl-caveat">
					{tr(
						loc,
						'Dry run проверяет запрос в Kubernetes без записи. Результат выполнения проверяйте после принятия.',
						'Dry run validates the request in Kubernetes without writing. Verify workload status after acceptance.'
					)}
				</p>

				{#if phase === 'previewing'}
					<div class="alert alert-info wl-banner" role="status" aria-live="polite">
						{tr(loc, 'Выполняется dry run…', 'Running dry run…')}
					</div>
				{:else if phase === 'ready' && preview}
					<div class="wl-ready" role="status" aria-live="polite">
						<Check size={13} aria-hidden="true" />
						<span>{tr(loc, 'Dry run завершён.', 'Dry run ready.')}</span>
						<span class="wl-expiry tabular-num">
							<Clock size={12} aria-hidden="true" />
							{fmtRemaining(remainingSec)} (<time datetime={preview.expiresAt}>{fmtTime(preview.expiresAt)}</time>)
						</span>
					</div>
				{:else if phase === 'done' && acceptedSnapshot}
					<div class="wl-ready wl-accepted" role="status" aria-live="polite">
						<div class="wl-accepted-copy">
							<Check size={13} aria-hidden="true" />
							<span>
								{#if acceptedSnapshot.action === 'runJob' && acceptedSnapshot.jobName}
									{tr(
										loc,
										`Запрос принят: Job ${acceptedSnapshot.jobName} поставлен на создание. Принятие не означает завершение Job.`,
										`Request accepted: Job ${acceptedSnapshot.jobName} submitted. Acceptance does not mean the Job has finished.`
									)}
								{:else if acceptedSnapshot.replicaSet}
									{tr(
										loc,
										`Запрос на откат принят для ${acceptedSnapshot.sourceName} (ReplicaSet ${acceptedSnapshot.replicaSet.name}, rev ${acceptedSnapshot.replicaSet.revision}). Принятие не означает завершение rollout.`,
										`Rollback request accepted for ${acceptedSnapshot.sourceName} (ReplicaSet ${acceptedSnapshot.replicaSet.name}, rev ${acceptedSnapshot.replicaSet.revision}). Acceptance does not mean rollout has finished.`
									)}
								{:else}
									{tr(loc, 'Запрос принят.', 'Request accepted.')}
								{/if}
							</span>
						</div>
						{#if createdJobHref && acceptedSnapshot.jobName}
							<a
								bind:this={jobLinkEl}
								class="btn btn-sm btn-primary wl-job-link"
								href={createdJobHref}
								onclick={requestClose}
							>
								<ExternalLink size={12} aria-hidden="true" />
								<span>{tr(loc, 'Открыть Job', 'Open Job')}</span>
							</a>
						{/if}
					</div>
				{/if}

				{#if errorText}
					<div
						class={phase === 'expired' || phase === 'unknown' || errorState?.kind === 'invalidated'
							? 'alert alert-warning wl-banner'
							: 'alert alert-danger wl-banner'}
						role="alert"
					>
						<AlertTriangle size={14} aria-hidden="true" />
						<span>{errorText}</span>
					</div>
				{/if}

				{#if preview && (phase === 'ready' || phase === 'committing')}
					<div class="wl-diff">
						<div class="wl-excerpt">
							<span>{tr(loc, 'До', 'Before')}</span>
							<pre class="mono">{preview.before || '—'}</pre>
						</div>
						<div class="wl-excerpt">
							<span>{tr(loc, 'После', 'After')}</span>
							<pre class="mono">{preview.after || '—'}</pre>
						</div>
					</div>
				{/if}
			</section>

			{#if phase === 'ready' || phase === 'committing'}
				<section class="wl-sec" aria-label={tr(loc, 'Подтверждение имени', 'Confirm resource name')}>
					<label class="wl-label" for={confirmInputId}>
						{tr(loc, '2. Введите точное имя', '2. Type exact name')} ({sourceKind}):
						<code class="mono">{sourceName}</code>
					</label>
					<input
						bind:this={confirmInputEl}
						id={confirmInputId}
						type="text"
						class="input mono wl-input"
						autocomplete="off"
						autocapitalize="off"
						spellcheck="false"
						placeholder={sourceName}
						aria-describedby={confirmHintId}
						aria-invalid={typedName.length > 0 && !nameMatches ? 'true' : undefined}
						disabled={phase !== 'ready'}
						bind:value={typedName}
						onkeydown={(e) => {
							if (e.key === 'Enter') e.preventDefault();
						}}
					/>
					<p id={confirmHintId} class="wl-hint" class:warn={typedName.length > 0 && !nameMatches}>
						{typedName.length > 0 && !nameMatches
							? tr(
									loc,
									'Имя не совпадает: проверьте регистр и пробелы.',
									'Name does not match — check case and spaces.'
								)
							: tr(
									loc,
									'Проверьте кластер, namespace и сводку выше перед подтверждением.',
									'Verify cluster, namespace, and summary above before confirming.'
								)}
					</p>
				</section>
			{/if}
		</div>

		<footer class="wl-foot">
			{#if phase === 'unknown' && onRefresh}
				<button type="button" class="btn" onclick={() => onRefresh?.()}>
					<RefreshCw size={12} aria-hidden="true" />
					<span>{tr(loc, 'Обновить данные', 'Refresh data')}</span>
				</button>
			{/if}
			<button
				bind:this={cancelBtnEl}
				type="button"
				class="btn"
				disabled={!canDismiss}
				onclick={requestClose}
			>
				{phase === 'done' || phase === 'unknown'
					? tr(loc, 'Закрыть', 'Close')
					: tr(loc, 'Отмена', 'Cancel')}
			</button>
			{#if phase !== 'done' && phase !== 'unknown'}
				<button
					type="button"
					class="btn btn-primary"
					disabled={!canConfirm || isBusy}
					onclick={() => void confirmAction()}
				>
					{#if phase === 'committing'}
						<RefreshCw size={12} class="spinning" aria-hidden="true" />
					{/if}
					<span>{confirmLabel}</span>
				</button>
			{/if}
		</footer>
	</div>
</dialog>

<style>
	.workload-dialog {
		width: min(520px, calc(100vw - 24px));
		max-height: calc(100dvh - 24px);
		margin: auto;
		padding: 0;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		background: var(--bg-card);
		color: var(--text);
		box-shadow: var(--shadow-popover);
		overflow: hidden;
	}
	.workload-dialog::backdrop {
		background: rgb(0 0 0 / 50%);
	}
	.wl-shell,
	.wl-titles,
	.wl-body,
	.wl-meta,
	.wl-sec,
	.wl-excerpt {
		display: flex;
		flex-direction: column;
		min-width: 0;
	}
	.wl-shell {
		max-height: calc(100dvh - 26px);
	}
	.wl-body {
		padding: 12px 14px;
		gap: 10px;
		overflow-y: auto;
		min-height: 0;
	}
	.wl-head,
	.wl-foot {
		display: flex;
		align-items: center;
		gap: 8px;
		background: var(--bg-sidebar);
		flex-shrink: 0;
	}
	.wl-head {
		justify-content: space-between;
		padding: 10px 12px 10px 14px;
		border-bottom: 1px solid var(--border);
	}
	.wl-heading {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.wl-icon {
		width: 26px;
		height: 26px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius-sm);
		border: 1px solid var(--border);
		background: var(--bg-subtle);
		color: var(--text-bright);
		flex-shrink: 0;
	}
	.wl-foot {
		justify-content: flex-end;
		padding: 9px 14px;
		border-top: 1px solid var(--border);
		flex-wrap: wrap;
	}
	.wl-title {
		font-size: 13.5px;
		font-weight: 600;
		color: var(--text-bright);
		line-height: 1.25;
	}
	.wl-sub {
		font-size: 11.5px;
		color: var(--text-muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.wl-close {
		width: 26px;
		height: 26px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		cursor: pointer;
		flex-shrink: 0;
	}
	.wl-close:hover:not(:disabled) {
		background: var(--bg-hover);
		color: var(--text-bright);
	}
	.wl-close:disabled,
	.wl-input:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}
	.wl-note {
		font-size: 12px;
		line-height: 1.4;
		padding: 7px 9px;
		border: 1px solid var(--border-subtle);
		border-left: 2px solid var(--accent);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
	}
	.wl-meta {
		border-top: 1px solid var(--border-subtle);
	}
	.wl-meta > div {
		display: grid;
		grid-template-columns: 92px minmax(0, 1fr);
		gap: 8px;
		padding: 5px 0;
		border-bottom: 1px solid var(--border-subtle);
		font-size: 12px;
		align-items: baseline;
	}
	.wl-meta dt,
	.wl-caveat,
	.wl-hint,
	.wl-excerpt > span {
		color: var(--text-muted);
	}
	.wl-meta dd {
		color: var(--text-bright);
		overflow-wrap: anywhere;
		min-width: 0;
	}
	.mono {
		font-family: var(--font-mono);
		font-size: 11.5px;
	}
	.wl-sec {
		gap: 7px;
		padding-top: 10px;
		border-top: 1px solid var(--border);
	}
	.wl-sec-head,
	.wl-ready {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 8px;
	}
	.wl-sec-head {
		justify-content: space-between;
	}
	.wl-sec-title,
	.wl-label {
		font-size: 12px;
		font-weight: 600;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}
	.wl-label {
		font-weight: 500;
	}
	.wl-caveat,
	.wl-hint {
		font-size: 11.5px;
		line-height: 1.35;
	}
	.wl-hint.warn {
		color: var(--status-warn);
	}
	.wl-banner {
		display: flex;
		align-items: flex-start;
		gap: 7px;
		padding: 7px 9px;
		line-height: 1.35;
		overflow-wrap: anywhere;
	}
	.wl-banner :global(svg) {
		flex-shrink: 0;
		margin-top: 1px;
	}
	.wl-ready {
		padding: 6px 9px;
		border: 1px solid var(--status-running);
		border-radius: var(--radius-sm);
		background: var(--badge-success-bg);
		color: var(--status-running);
		font-size: 12px;
	}
	.wl-accepted {
		justify-content: space-between;
	}
	.wl-accepted-copy {
		display: flex;
		align-items: flex-start;
		gap: 6px;
		min-width: 0;
		flex: 1 1 240px;
		overflow-wrap: anywhere;
	}
	.wl-accepted-copy :global(svg) {
		flex-shrink: 0;
		margin-top: 2px;
	}
	.wl-job-link {
		text-decoration: none;
		display: inline-flex;
		align-items: center;
		gap: 5px;
		flex-shrink: 0;
	}
	.wl-expiry {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		margin-left: auto;
		color: var(--text);
		font-size: 11.5px;
	}
	.wl-diff {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 8px;
	}
	.wl-excerpt {
		gap: 3px;
	}
	.wl-excerpt > span {
		font-size: 11px;
		font-weight: 500;
	}
	.wl-excerpt pre {
		margin: 0;
		padding: 6px 8px;
		max-height: 132px;
		overflow: auto;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		color: var(--text-bright);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		line-height: 1.35;
		user-select: text;
	}
	.wl-label code {
		padding: 1px 4px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
	}
	.wl-input {
		width: 100%;
		min-width: 0;
	}
	@media (max-width: 560px) {
		.workload-dialog {
			width: calc(100vw - 16px);
			max-height: calc(100dvh - 16px);
		}
		.wl-shell {
			max-height: calc(100dvh - 18px);
		}
		.wl-meta > div,
		.wl-diff {
			grid-template-columns: minmax(0, 1fr);
			gap: 2px;
		}
		.wl-expiry {
			margin-left: 0;
		}
		.wl-foot .btn {
			flex: 1 1 auto;
			min-height: 38px;
		}
		.wl-close {
			width: 34px;
			height: 34px;
		}
	}
</style>
