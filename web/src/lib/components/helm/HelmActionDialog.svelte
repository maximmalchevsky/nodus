<script module lang="ts">
	let nextDialogId = 0;
</script>

<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import { AlertTriangle, Check, Clock, RefreshCw, RotateCcw, Trash2, X } from '@lucide/svelte';
	import { clustersStore } from '../../stores/clusters';
	import { ApiClientError } from '../../api/client';
	import { commitHelm, previewHelm, type HelmAction, type HelmRelease } from '../../api/helm';
	import { localeStore, tr } from '../../i18n';

	interface Props {
		clusterId: string;
		action: HelmAction;
		current: HelmRelease;
		target: HelmRelease | null;
		onClose: () => void;
		onDone: () => void;
	}

	type DialogPhase =
		| 'idle'
		| 'previewing'
		| 'ready'
		| 'committing'
		| 'expired'
		| 'unknown'
		| 'done';

	interface PreviewState {
		previewId: string;
		expiresAt: string;
		expiresAtMs: number;
		contextKey: string;
	}

	type ErrorState =
		| { kind: 'invalid-preview-id' }
		| { kind: 'invalid-expiry' }
		| { kind: 'expired'; error?: unknown }
		| { kind: 'commit-unknown'; error?: unknown }
		| { kind: 'preview' | 'commit'; error: unknown };

	const MAX_TIMEOUT_MS = 2_147_483_647;
	const instanceId = ++nextDialogId;
	const titleId = `helm-action-title-${instanceId}`;
	const descId = `helm-action-desc-${instanceId}`;
	const confirmInputId = `helm-action-confirm-input-${instanceId}`;
	const confirmHintId = `helm-action-confirm-hint-${instanceId}`;

	let { clusterId, action, current, target, onClose, onDone }: Props = $props();
	let loc = $derived($localeStore);

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let previewBtnEl = $state<HTMLButtonElement | null>(null);
	let confirmInputEl = $state<HTMLInputElement | null>(null);
	let cancelBtnEl = $state<HTMLButtonElement | null>(null);

	let phase = $state<DialogPhase>('idle');
	let preview = $state<PreviewState | null>(null);
	let typedName = $state('');
	let remainingSeconds = $state(0);
	let errorState = $state<ErrorState | null>(null);

	let activeController: AbortController | null = null;
	let expiryTimer: ReturnType<typeof setTimeout> | null = null;
	let tickInterval: ReturnType<typeof setInterval> | null = null;
	let requestGeneration = 0;
	let destroyed = false;
	let closeNotified = false;

	let effectiveTarget = $derived(action === 'uninstall' ? null : target);
	let isUninstall = $derived(action === 'uninstall');
	let contextKey = $derived(
		JSON.stringify([
			clusterId,
			action,
			current.namespace,
			current.name,
			current.revision,
			current.uid,
			current.resourceVersion,
			current.chart,
			current.chartVersion,
			effectiveTarget?.namespace ?? null,
			effectiveTarget?.name ?? null,
			effectiveTarget?.revision ?? null,
			effectiveTarget?.uid ?? null,
			effectiveTarget?.resourceVersion ?? null,
			effectiveTarget?.chart ?? null,
			effectiveTarget?.chartVersion ?? null
		])
	);

	let targetMismatch = $derived.by(() => {
		if (action !== 'rollback') return null;
		if (!effectiveTarget) return 'missing' as const;
		if (
			effectiveTarget.namespace !== current.namespace ||
			effectiveTarget.name !== current.name
		) {
			return 'identity' as const;
		}
		if (effectiveTarget.revision === current.revision) return 'same-revision' as const;
		if (!(effectiveTarget.revision < current.revision)) return 'newer-revision' as const;
		if (current.status !== 'deployed' && current.status !== 'failed') {
			return 'current-status' as const;
		}
		if (effectiveTarget.status !== 'deployed' && effectiveTarget.status !== 'superseded') {
			return 'target-status' as const;
		}
		return null;
	});

	let isValidOperation = $derived(targetMismatch === null);
	let nameMatches = $derived(typedName === current.name);
	let canPreview = $derived(
		isValidOperation && (phase === 'idle' || phase === 'ready' || phase === 'expired')
	);
	let canConfirm = $derived(
		isValidOperation &&
			phase === 'ready' &&
			preview !== null &&
			preview.contextKey === contextKey &&
			nameMatches
	);
	let isBusy = $derived(phase === 'previewing' || phase === 'committing');
	let canDismiss = $derived(phase !== 'committing');

	let dialogTitle = $derived(
		isUninstall
			? tr(loc, 'Удаление Helm-релиза', 'Uninstall Helm release')
			: tr(loc, 'Откат Helm-релиза', 'Roll back Helm release')
	);

	let operationLabel = $derived(
		isUninstall
			? tr(loc, 'Удаление (uninstall)', 'Uninstall')
			: tr(loc, 'Откат (rollback)', 'Rollback')
	);

	let behaviorNote = $derived(
		isUninstall
			? tr(
					loc,
					'Helm удалит ресурсы релиза и сохранит историю. Хуки отключены.',
					'Removes managed resources while keeping release history. Runs without hooks.'
				)
			: tr(
					loc,
					'Helm создаст новую ревизию по выбранному манифесту. Хуки отключены.',
					"Restores the selected revision's manifest as a new revision. Runs without hooks."
				)
	);

	let previewCaveat = $derived(
		tr(
			loc,
			'Helm проверит операцию без сохранения. Проверка не гарантирует успешное применение.',
			'Helm simulates the operation without saving changes. It may still fail when applied.'
		)
	);

	let targetErrorText = $derived.by(() => {
		if (targetMismatch === 'missing') {
			return tr(loc, 'Для отката выберите целевую ревизию.', 'Select a target revision to roll back.');
		}
		if (targetMismatch === 'identity') {
			return tr(
				loc,
				'Целевая ревизия не относится к этому релизу.',
				'The target revision does not belong to this release.'
			);
		}
		if (targetMismatch === 'same-revision') {
			return tr(
				loc,
				'Нельзя откатиться на текущую ревизию. Выберите другую.',
				'Cannot roll back to the current revision. Pick a different revision.'
			);
		}
		if (targetMismatch === 'newer-revision') {
			return tr(
				loc,
				'Нельзя откатиться на более новую ревизию. Выберите более раннюю.',
				'Cannot roll back to a newer revision. Pick an earlier revision.'
			);
		}
		if (targetMismatch === 'current-status') {
			return tr(
				loc,
				'Откат доступен только для текущей ревизии в статусе deployed или failed.',
				'Rollback is only available when the current revision is deployed or failed.'
			);
		}
		if (targetMismatch === 'target-status') {
			return tr(
				loc,
				'Откат возможен только на ревизию в статусе deployed или superseded.',
				'Can only roll back to a revision with status deployed or superseded.'
			);
		}
		return null;
	});

	let errorText = $derived.by(() => {
		if (!errorState) return null;
		if (errorState.kind === 'invalid-preview-id') {
			return tr(
				loc,
				'Сервер не вернул идентификатор предпросмотра. Повторите dry run.',
				'Server did not return a preview ID. Run dry run again.'
			);
		}
		if (errorState.kind === 'invalid-expiry') {
			return tr(
				loc,
				'Некорректный срок действия предпросмотра. Повторите dry run.',
				'Invalid preview expiration time. Run dry run again.'
			);
		}
		if (errorState.kind === 'expired') {
			return tr(
				loc,
				'Срок действия предпросмотра истёк. Запустите dry run снова.',
				'Preview expired. Run dry run again.'
			);
		}
		if (errorState.kind === 'commit-unknown') {
			return tr(
				loc,
				'Не удалось подтвердить результат операции. Возможно, операция уже завершилась. Обновите историю релиза перед повтором.',
				'Could not confirm the operation result. The operation may have already completed. Refresh release history before retrying.'
			);
		}
		const err = errorState.error;
		if (err instanceof ApiClientError) {
			if (err.status === 403 && err.code === 'CLUSTER_PROTECTED') {
				return tr(
					loc,
					'Кластер защищён от изменений. Отключите защиту в параметрах подключения.',
					'This cluster is protected against changes. Unlock it in connection settings.'
				);
			}
			if (err.status === 410 || /EXPIRED/i.test(err.code)) {
				return tr(
					loc,
					'Срок действия предпросмотра истёк. Запустите dry run снова.',
					'Preview expired. Run dry run again.'
				);
			}
			if (err.status === 409 && err.code === 'HELM_BUSY') {
				return tr(
					loc,
					'Другая операция Helm уже выполняется. Дождитесь завершения и повторите попытку.',
					'Another Helm operation is already in progress. Wait and try again.'
				);
			}
			if (err.status === 409 || err.code === 'RESOURCE_CHANGED') {
				return tr(
					loc,
					'Релиз изменился в кластере. Обновите данные и повторите dry run.',
					'Release changed in the cluster. Refresh and run dry run again.'
				);
			}
			if (err.status === 403 || err.code === 'FORBIDDEN') {
				return tr(
					loc,
					'Недостаточно прав для выполнения операции.',
					'Insufficient permissions for this operation.'
				);
			}
			if (err.message) return err.message;
		}
		if (err instanceof Error && err.message) return err.message;
		return errorState.kind === 'preview'
			? tr(loc, 'Не удалось выполнить Helm dry run.', 'Failed to run Helm dry run.')
			: tr(loc, 'Не удалось выполнить операцию Helm.', 'Failed to complete Helm action.');
	});

	let dryRunButtonLabel = $derived.by(() => {
		if (phase === 'previewing') return tr(loc, 'Выполняется dry run…', 'Running dry run…');
		if (phase === 'ready') return tr(loc, 'Повторить dry run', 'Re-run dry run');
		if (phase === 'expired') return tr(loc, 'Запустить новый dry run', 'Run new dry run');
		return tr(loc, 'Запустить dry run', 'Run dry run');
	});

	let confirmButtonLabel = $derived.by(() => {
		if (phase === 'committing') {
			return isUninstall
				? tr(loc, 'Удаление…', 'Uninstalling…')
				: tr(loc, 'Откат…', 'Rolling back…');
		}
		return isUninstall
			? tr(loc, 'Подтвердить удаление', 'Confirm uninstall')
			: tr(loc, 'Подтвердить откат', 'Confirm rollback');
	});

	function formatChartSummary(release: HelmRelease): string {
		const chart = release.chart?.trim() || '';
		const version = release.chartVersion?.trim() || '';
		const base = chart && version ? `${chart}:${version}` : chart || version || '—';
		const app = release.appVersion?.trim() || '';
		return app ? `${base} (app ${app})` : base;
	}

	function formatRemaining(seconds: number): string {
		const clamped = Math.max(0, Math.floor(seconds));
		if (clamped >= 60) {
			const mins = Math.floor(clamped / 60);
			const secs = clamped % 60;
			return `${mins}:${String(secs).padStart(2, '0')}`;
		}
		return loc === 'en' ? `${clamped}s` : `${clamped} с`;
	}

	function formatClockTime(iso: string): string {
		const ts = Date.parse(iso);
		if (!Number.isFinite(ts)) return iso;
		return new Date(ts).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit'
		});
	}

	function isAbortError(err: unknown): boolean {
		return Boolean(
			err &&
				typeof err === 'object' &&
				'name' in err &&
				(err as { name?: unknown }).name === 'AbortError'
		);
	}

	function isExpiredApiError(err: unknown): boolean {
		return err instanceof ApiClientError && (err.status === 410 || /EXPIRED/i.test(err.code));
	}

	function isUnknownCommitError(err: unknown): boolean {
		if (err instanceof ApiClientError) {
			return (
				err.code === 'HELM_RESULT_UNKNOWN' ||
				err.status === 0 ||
				err.status === 408 ||
				err.status >= 500
			);
		}
		return true;
	}

	function ensureDialogOpen() {
		if (destroyed || closeNotified || !dialogEl || !dialogEl.isConnected || dialogEl.open) {
			return;
		}
		try {
			dialogEl.showModal();
		} catch {
			// Wait for the in-flight operation even if the browser refuses to reopen synchronously.
		}
	}

	function abortPending() {
		if (activeController) {
			const ctrl = activeController;
			activeController = null;
			ctrl.abort();
		}
	}

	function stopExpiryTimers() {
		if (expiryTimer !== null) {
			clearTimeout(expiryTimer);
			expiryTimer = null;
		}
		if (tickInterval !== null) {
			clearInterval(tickInterval);
			tickInterval = null;
		}
	}

	function markExpired(err?: unknown) {
		stopExpiryTimers();
		preview = null;
		typedName = '';
		remainingSeconds = 0;
		phase = 'expired';
		errorState = err ? { kind: 'expired', error: err } : null;
	}

	function checkExpiry(): boolean {
		if (phase !== 'ready' || !preview) return false;
		const leftMs = preview.expiresAtMs - Date.now();
		if (leftMs <= 0) {
			markExpired();
			return true;
		}
		remainingSeconds = Math.max(0, Math.ceil(leftMs / 1000));
		return false;
	}

	function startExpiryTimers(expiresAtMs: number) {
		stopExpiryTimers();
		const leftMs = expiresAtMs - Date.now();
		if (leftMs <= 0) {
			markExpired();
			return;
		}
		remainingSeconds = Math.max(0, Math.ceil(leftMs / 1000));
		expiryTimer = setTimeout(() => {
			if (!destroyed) checkExpiry();
		}, Math.min(leftMs, MAX_TIMEOUT_MS));
		tickInterval = setInterval(() => {
			if (!destroyed) checkExpiry();
		}, 1000);
	}

	function resetForContextChange() {
		requestGeneration++;
		abortPending();
		stopExpiryTimers();
		preview = null;
		typedName = '';
		remainingSeconds = 0;
		errorState = null;
		phase = 'idle';
	}

	let lastContextKey = untrack(() => contextKey);
	$effect(() => {
		const nextKey = contextKey;
		if (nextKey === lastContextKey) return;
		lastContextKey = nextKey;
		untrack(() => {
			resetForContextChange();
		});
	});

	async function focusPreviewButton() {
		await tick();
		if (destroyed || phase === 'committing') return;
		previewBtnEl?.focus({ preventScroll: true });
	}

	async function focusCancelButton() {
		await tick();
		if (destroyed || phase === 'committing') return;
		cancelBtnEl?.focus({ preventScroll: true });
	}

	async function handleRunPreview() {
		if (destroyed || !canPreview) return;
		const gen = ++requestGeneration;
		const reqContextKey = contextKey;
		const reqClusterId = clusterId;
		const reqAction = action;
		const reqCurrent = current;
		const reqTarget = effectiveTarget;

		abortPending();
		stopExpiryTimers();
		preview = null;
		typedName = '';
		remainingSeconds = 0;
		errorState = null;
		phase = 'previewing';

		const controller = new AbortController();
		activeController = controller;

		try {
			const res = await previewHelm(
				reqClusterId,
				reqAction,
				reqCurrent,
				reqTarget,
				controller.signal
			);
			if (
				destroyed ||
				gen !== requestGeneration ||
				reqContextKey !== contextKey ||
				controller.signal.aborted
			) {
				return;
			}
			const previewId = typeof res?.previewId === 'string' ? res.previewId.trim() : '';
			if (!previewId) {
				phase = 'idle';
				errorState = { kind: 'invalid-preview-id' };
				void focusPreviewButton();
				return;
			}
			const expiresAt = typeof res?.expiresAt === 'string' ? res.expiresAt : '';
			const expiresAtMs = Date.parse(expiresAt);
			if (!Number.isFinite(expiresAtMs)) {
				phase = 'idle';
				errorState = { kind: 'invalid-expiry' };
				void focusPreviewButton();
				return;
			}
			if (expiresAtMs <= Date.now()) {
				markExpired();
				void focusPreviewButton();
				return;
			}

			preview = {
				previewId,
				expiresAt,
				expiresAtMs,
				contextKey: reqContextKey
			};
			phase = 'ready';
			startExpiryTimers(expiresAtMs);

			await tick();
			if (!destroyed && gen === requestGeneration && phase === 'ready') {
				confirmInputEl?.focus({ preventScroll: true });
			}
		} catch (err: unknown) {
			if (
				destroyed ||
				gen !== requestGeneration ||
				reqContextKey !== contextKey ||
				controller.signal.aborted ||
				isAbortError(err)
			) {
				return;
			}
			stopExpiryTimers();
			preview = null;
			typedName = '';
			remainingSeconds = 0;
			phase = 'idle';
			errorState = { kind: 'preview', error: err };
			void focusPreviewButton();
		} finally {
			if (activeController === controller) {
				activeController = null;
			}
		}
	}

	async function handleConfirm() {
		if (destroyed || !canConfirm || !preview) return;
		if (checkExpiry()) {
			void focusPreviewButton();
			return;
		}

		const gen = ++requestGeneration;
		const reqContextKey = contextKey;
		const reqClusterId = clusterId;
		const reqAction = action;
		const reqCurrent = current;
		const reqTarget = effectiveTarget;
		const reqPreviewId = preview.previewId;
		const reqTypedName = typedName;

		abortPending();
		stopExpiryTimers();
		errorState = null;
		phase = 'committing';

		const controller = new AbortController();
		activeController = controller;

		try {
			await commitHelm(
				reqClusterId,
				reqAction,
				reqCurrent,
				reqTarget,
				reqPreviewId,
				reqTypedName,
				controller.signal
			);
			if (
				destroyed ||
				gen !== requestGeneration ||
				reqContextKey !== contextKey ||
				controller.signal.aborted
			) {
				return;
			}
			preview = null;
			typedName = '';
			remainingSeconds = 0;
			phase = 'done';
			onDone();
		} catch (err: unknown) {
			if (
				destroyed ||
				gen !== requestGeneration ||
				reqContextKey !== contextKey ||
				controller.signal.aborted
			) {
				return;
			}
			stopExpiryTimers();
			preview = null;
			typedName = '';
			remainingSeconds = 0;
			if (isExpiredApiError(err)) {
				phase = 'expired';
				errorState = { kind: 'expired', error: err };
				ensureDialogOpen();
				void focusPreviewButton();
			} else if (isUnknownCommitError(err)) {
				phase = 'unknown';
				errorState = { kind: 'commit-unknown', error: err };
				ensureDialogOpen();
				void focusCancelButton();
			} else {
				phase = 'idle';
				errorState = { kind: 'commit', error: err };
				ensureDialogOpen();
				void focusPreviewButton();
			}
		} finally {
			if (activeController === controller) {
				activeController = null;
			}
		}
	}

	function handleConfirmInputKeydown(event: KeyboardEvent) {
		if (event.key === 'Enter') {
			// Require an explicit click on the confirm button rather than Enter submission.
			event.preventDefault();
		}
	}

	function notifyCloseOnce() {
		if (destroyed || closeNotified) return;
		closeNotified = true;
		onClose();
	}

	function requestClose() {
		if (!canDismiss) return;
		requestGeneration++;
		abortPending();
		stopExpiryTimers();
		if (dialogEl?.open) dialogEl.close();
		notifyCloseOnce();
	}

	function handleDialogCancel(event: Event) {
		event.preventDefault();
		if (!canDismiss) return;
		requestClose();
	}

	function handleDialogClose() {
		if (!destroyed && phase === 'committing') {
			ensureDialogOpen();
			return;
		}
		requestGeneration++;
		abortPending();
		stopExpiryTimers();
		notifyCloseOnce();
	}

	onMount(() => {
		if (dialogEl && !dialogEl.open) {
			dialogEl.showModal();
		}
		const onVisibilityChange = () => {
			if (document.visibilityState === 'visible') {
				checkExpiry();
			}
		};
		document.addEventListener('visibilitychange', onVisibilityChange);

		void tick().then(() => {
			if (destroyed) return;
			if (previewBtnEl && !previewBtnEl.disabled) {
				previewBtnEl.focus({ preventScroll: true });
			} else {
				cancelBtnEl?.focus({ preventScroll: true });
			}
		});

		return () => {
			destroyed = true;
			document.removeEventListener('visibilitychange', onVisibilityChange);
			requestGeneration++;
			abortPending();
			stopExpiryTimers();
			if (dialogEl?.open) {
				dialogEl.close();
			}
		};
	});

	onDestroy(() => {
		destroyed = true;
		requestGeneration++;
		abortPending();
		stopExpiryTimers();
		preview = null;
		typedName = '';
	});
</script>

<dialog
	bind:this={dialogEl}
	class="helm-action-dialog"
	aria-modal="true"
	aria-labelledby={titleId}
	aria-describedby={descId}
	oncancel={handleDialogCancel}
	onclose={handleDialogClose}
>
	<div class="helm-dialog-shell">
		<header class="helm-dialog-header">
			<div class="helm-dialog-heading">
				<span class="helm-dialog-icon" class:danger={isUninstall} aria-hidden="true">
					{#if isUninstall}
						<Trash2 size={15} />
					{:else}
						<RotateCcw size={15} />
					{/if}
				</span>
				<div class="helm-dialog-titles">
					<h2 id={titleId} class="helm-dialog-title">{dialogTitle}</h2>
					<span class="helm-dialog-release mono">{current.name}</span>
				</div>
			</div>
			<button
				type="button"
				class="helm-dialog-close"
				aria-label={tr(loc, 'Закрыть', 'Close')}
				disabled={!canDismiss}
				onclick={requestClose}
			>
				<X size={15} aria-hidden="true" />
			</button>
		</header>

		<div class="helm-dialog-body">
			<p id={descId} class="helm-dialog-note" class:danger={isUninstall}>
				{behaviorNote}
			</p>

			<dl class="helm-meta-list">
				<div class="helm-meta-row">
					<dt>{tr(loc, 'Операция', 'Operation')}</dt>
					<dd class:danger-text={isUninstall}>{operationLabel}</dd>
				</div>
				<div class="helm-meta-row">
					<dt>{tr(loc, 'Кластер', 'Cluster')}</dt>
					<dd class="mono" title={clusterId}>{$clustersStore.find(c => c.id === clusterId)?.displayName || clusterId}</dd>
				</div>
				<div class="helm-meta-row">
					<dt>Namespace</dt>
					<dd class="mono">{current.namespace}</dd>
				</div>
				<div class="helm-meta-row">
					<dt>{tr(loc, 'Текущая', 'Current')}</dt>
					<dd class="helm-meta-value">
						<span class="mono tabular-num">#{current.revision}</span>
						<span class="helm-meta-sep" aria-hidden="true">·</span>
						<span class="mono">{formatChartSummary(current)}</span>
						{#if current.status}
							<span class="helm-meta-sep" aria-hidden="true">·</span>
							<span class="helm-meta-status">{current.status}</span>
						{/if}
					</dd>
				</div>
				<div class="helm-meta-row">
					<dt>{tr(loc, 'Целевая', 'Target')}</dt>
					<dd class="helm-meta-value">
						{#if isUninstall}
							<span class="helm-muted">
								— {tr(loc, '(удаление релиза)', '(uninstall release)')}
							</span>
						{:else if effectiveTarget}
							<span class="mono tabular-num">#{effectiveTarget.revision}</span>
							<span class="helm-meta-sep" aria-hidden="true">·</span>
							<span class="mono">{formatChartSummary(effectiveTarget)}</span>
							{#if effectiveTarget.status}
								<span class="helm-meta-sep" aria-hidden="true">·</span>
								<span class="helm-meta-status">{effectiveTarget.status}</span>
							{/if}
						{:else}
							<span class="helm-muted">—</span>
						{/if}
					</dd>
				</div>
			</dl>

			{#if targetErrorText}
				<div class="helm-banner helm-banner-error" role="alert">
					<AlertTriangle size={14} aria-hidden="true" />
					<span>{targetErrorText}</span>
				</div>
			{/if}

			<section class="helm-section" aria-label={tr(loc, 'Предпросмотр Helm dry run', 'Helm dry run preview')}>
				<div class="helm-section-head">
					<span class="helm-section-title">{tr(loc, '1. Предпросмотр (dry run)', '1. Preview (dry run)')}</span>
					<button
						bind:this={previewBtnEl}
						type="button"
						class={phase === 'ready' ? 'btn btn-sm' : 'btn btn-sm btn-primary'}
						disabled={!canPreview}
						onclick={() => void handleRunPreview()}
					>
						<RefreshCw
							size={13}
							class={phase === 'previewing' ? 'spinning' : ''}
							aria-hidden="true"
						/>
						<span>{dryRunButtonLabel}</span>
					</button>
				</div>

				<p class="helm-caveat">{previewCaveat}</p>

				{#if phase === 'previewing'}
					<div class="helm-state helm-state-info" role="status" aria-live="polite">
						<span>{tr(loc, 'Выполняется запрос Helm dry run…', 'Running Helm dry run request…')}</span>
					</div>
				{:else if phase === 'ready' && preview}
					<div class="helm-state helm-state-ready" role="status" aria-live="polite">
						<Check size={14} aria-hidden="true" />
						<span class="helm-state-text">
							{tr(loc, 'Dry run завершён.', 'Dry run completed.')}
						</span>
						<span class="helm-expiry tabular-num">
							<Clock size={12} aria-hidden="true" />
							<span>
								{tr(loc, 'Истекает через', 'Expires in')} {formatRemaining(remainingSeconds)}
								(<time datetime={preview.expiresAt}>{formatClockTime(preview.expiresAt)}</time>)
							</span>
						</span>
					</div>
				{:else if phase === 'expired'}
					<div class="helm-banner helm-banner-warn" role="alert">
						<AlertTriangle size={14} aria-hidden="true" />
						<span>
							{errorText ||
								tr(
									loc,
									'Предпросмотр истёк. Запустите dry run снова, чтобы подтвердить действие.',
									'Preview expired. Run dry run again to confirm.'
								)}
						</span>
					</div>
				{:else if phase === 'unknown'}
					<div class="helm-banner helm-banner-warn" role="alert">
						<AlertTriangle size={14} aria-hidden="true" />
						<span>
							{errorText ||
								tr(
									loc,
									'Не удалось подтвердить результат операции. Возможно, операция уже завершилась. Обновите историю релиза перед повтором.',
									'Could not confirm the operation result. The operation may have already completed. Refresh release history before retrying.'
								)}
						</span>
					</div>
				{:else if phase === 'done'}
					<div class="helm-state helm-state-ready" role="status" aria-live="polite">
						<Check size={14} aria-hidden="true" />
						<span>
							{isUninstall
								? tr(loc, 'Удаление выполнено.', 'Uninstall completed.')
								: tr(loc, 'Откат выполнен.', 'Rollback completed.')}
						</span>
					</div>
				{/if}

				{#if errorText && phase !== 'expired' && phase !== 'unknown'}
					<div class="helm-banner helm-banner-error" role="alert">
						<AlertTriangle size={14} aria-hidden="true" />
						<span>{errorText}</span>
					</div>
				{/if}
			</section>

			{#if phase === 'ready' || phase === 'committing'}
				<section class="helm-section" aria-label={tr(loc, 'Подтверждение имени релиза', 'Confirm release name')}>
					<label class="helm-confirm-label" for={confirmInputId}>
						{tr(loc, '2. Введите точное имя релиза', '2. Type exact release name')}:
						<code class="helm-code">{current.name}</code>
					</label>
					<input
						bind:this={confirmInputEl}
						id={confirmInputId}
						type="text"
						class="input mono helm-confirm-input"
						autocomplete="off"
						autocapitalize="off"
						spellcheck="false"
						placeholder={current.name}
						aria-describedby={confirmHintId}
						aria-invalid={typedName.length > 0 && !nameMatches ? 'true' : undefined}
						disabled={phase !== 'ready'}
						bind:value={typedName}
						onkeydown={handleConfirmInputKeydown}
					/>
					<p id={confirmHintId} class="helm-confirm-hint" class:mismatch={typedName.length > 0 && !nameMatches}>
						{#if typedName.length > 0 && !nameMatches}
							{tr(
								loc,
								'Проверьте регистр и пробелы в имени.',
								'Name does not match — check case and spaces.'
							)}
						{:else}
							{tr(
								loc,
								'Убедитесь, что выбрали нужный кластер и namespace.',
								'Check the selected cluster and namespace.'
							)}
						{/if}
					</p>
				</section>
			{/if}
		</div>

		<footer class="helm-dialog-footer">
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
					class={isUninstall ? 'btn btn-danger' : 'btn btn-primary'}
					disabled={!canConfirm || isBusy}
					onclick={() => void handleConfirm()}
				>
					{#if phase === 'committing'}
						<RefreshCw size={13} class="spinning" aria-hidden="true" />
					{/if}
					<span>{confirmButtonLabel}</span>
				</button>
			{/if}
		</footer>
	</div>
</dialog>

<style>
	.helm-action-dialog {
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

	.helm-action-dialog::backdrop {
		background: rgb(0 0 0 / 50%);
	}

	.helm-dialog-shell {
		display: flex;
		flex-direction: column;
		max-height: calc(100dvh - 26px);
		min-width: 0;
	}

	.helm-dialog-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 10px 12px 10px 16px;
		background: var(--bg-sidebar);
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}

	.helm-dialog-heading {
		display: flex;
		align-items: center;
		gap: 10px;
		min-width: 0;
	}

	.helm-dialog-icon {
		width: 26px;
		height: 26px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-card);
		color: var(--text-bright);
		flex-shrink: 0;
	}

	.helm-dialog-icon.danger {
		color: var(--status-error);
		background: var(--badge-danger-bg);
		border-color: var(--status-error);
	}

	.helm-dialog-titles {
		display: flex;
		flex-direction: column;
		min-width: 0;
	}

	.helm-dialog-title {
		font-size: 13.5px;
		font-weight: 600;
		line-height: 1.25;
		color: var(--text-bright);
	}

	.helm-dialog-release {
		font-size: 11.5px;
		color: var(--text-muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.helm-dialog-close {
		width: 28px;
		height: 28px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		cursor: pointer;
		flex-shrink: 0;
	}

	.helm-dialog-close:hover:not(:disabled) {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.helm-dialog-close:disabled {
		opacity: 0.45;
		cursor: not-allowed;
	}

	.helm-dialog-body {
		padding: 14px 16px;
		display: flex;
		flex-direction: column;
		gap: 12px;
		overflow-y: auto;
		min-height: 0;
	}

	.helm-dialog-note {
		font-size: 12px;
		line-height: 1.45;
		color: var(--text);
		padding: 8px 10px;
		border: 1px solid var(--border-subtle);
		border-left: 2px solid var(--accent);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
	}

	.helm-dialog-note.danger {
		border-left-color: var(--status-error);
		background: var(--badge-danger-bg);
	}

	.helm-meta-list {
		display: flex;
		flex-direction: column;
		border-top: 1px solid var(--border-subtle);
		min-width: 0;
	}

	.helm-meta-row {
		display: grid;
		grid-template-columns: 100px minmax(0, 1fr);
		gap: 8px 12px;
		padding: 7px 0;
		border-bottom: 1px solid var(--border-subtle);
		font-size: 12px;
		align-items: baseline;
	}

	.helm-meta-row dt {
		color: var(--text-muted);
	}

	.helm-meta-row dd {
		color: var(--text-bright);
		overflow-wrap: anywhere;
		min-width: 0;
	}

	.helm-meta-value {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: 2px 6px;
	}

	.helm-meta-sep {
		color: var(--text-dim);
	}

	.helm-meta-status {
		color: var(--text-muted);
		font-size: 11.5px;
	}

	.danger-text {
		color: var(--status-error);
		font-weight: 500;
	}

	.helm-muted {
		color: var(--text-muted);
	}

	.mono {
		font-family: var(--font-mono);
		font-size: 12px;
	}

	.helm-section {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding-top: 12px;
		border-top: 1px solid var(--border);
		min-width: 0;
	}

	.helm-section-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		flex-wrap: wrap;
	}

	.helm-section-title {
		font-size: 12.5px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.helm-caveat {
		font-size: 11.5px;
		line-height: 1.4;
		color: var(--text-muted);
	}

	.helm-state {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 8px;
		padding: 8px 10px;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-sm);
		font-size: 12px;
		line-height: 1.4;
	}

	.helm-state-info {
		background: var(--badge-info-bg);
		color: var(--link);
		border-color: var(--border);
	}

	.helm-state-ready {
		background: var(--badge-success-bg);
		color: var(--status-running);
		border-color: var(--status-running);
	}

	.helm-state-text {
		font-weight: 500;
	}

	.helm-expiry {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		margin-left: auto;
		color: var(--text);
		font-size: 11.5px;
	}

	.helm-banner {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		padding: 8px 10px;
		border: 1px solid;
		border-radius: var(--radius-sm);
		font-size: 12px;
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.helm-banner :global(svg) {
		flex-shrink: 0;
		margin-top: 2px;
	}

	.helm-banner-warn {
		background: var(--badge-warning-bg);
		border-color: var(--status-warn);
		color: var(--status-warn);
	}

	.helm-banner-error {
		background: var(--badge-danger-bg);
		border-color: var(--status-error);
		color: var(--status-error);
	}

	.helm-confirm-label {
		font-size: 12px;
		font-weight: 500;
		color: var(--text-bright);
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.helm-code {
		display: inline-block;
		margin-left: 4px;
		padding: 1px 5px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		background: var(--bg-subtle);
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--text-bright);
	}

	.helm-confirm-input {
		width: 100%;
		min-width: 0;
	}

	.helm-confirm-input:disabled {
		opacity: 0.55;
		cursor: not-allowed;
	}

	.helm-confirm-hint {
		font-size: 11.5px;
		color: var(--text-muted);
		line-height: 1.35;
	}

	.helm-confirm-hint.mismatch {
		color: var(--status-warn);
	}

	.helm-dialog-footer {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: 8px;
		padding: 10px 16px;
		background: var(--bg-sidebar);
		border-top: 1px solid var(--border);
		flex-shrink: 0;
		flex-wrap: wrap;
	}

	@media (max-width: 560px) {
		.helm-action-dialog {
			width: calc(100vw - 16px);
			max-height: calc(100dvh - 16px);
		}

		.helm-dialog-shell {
			max-height: calc(100dvh - 18px);
		}

		.helm-meta-row {
			grid-template-columns: minmax(0, 1fr);
			gap: 2px;
		}

		.helm-expiry {
			margin-left: 0;
		}

		.helm-dialog-footer .btn {
			flex: 1 1 auto;
			min-height: 40px;
		}

		.helm-dialog-close {
			width: 36px;
			height: 36px;
		}
	}
</style>
