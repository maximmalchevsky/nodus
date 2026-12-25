<script module lang="ts">
	let nextChartDialogId = 0;
</script>

<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import {
		AlertTriangle,
		Check,
		Clock,
		FileArchive,
		RefreshCw,
		ShieldAlert,
		Upload,
		X
	} from '@lucide/svelte';
	import { clustersStore } from '../../stores/clusters';
	import { ApiClientError } from '../../api/client';
	import {
		commitHelmChart,
		installIdentity,
		previewHelmChart,
		type HelmChartAction,
		type HelmIdentity,
		type HelmRelease
	} from '../../api/helm';
	import { localeStore, tr } from '../../i18n';
	import {
		HELM_MAX_CHART_BYTES,
		HELM_MAX_VALUES_BYTES,
		formatByteSize,
		isValidHelmNamespace,
		isValidHelmReleaseName,
		readChartFile,
		utf8ByteLength,
		type ChartReadErrorCode
	} from './helmChart';

	interface Props {
		clusterId: string;
		action: HelmChartAction;
		initialNamespace?: string;
		availableNamespaces?: string[];
		current?: HelmRelease | null;
		clusterProtected?: boolean;
		onClose: () => void;
		onDone: (result: { namespace: string; name: string }) => void;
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
		contentVersion: number;
	}

	type ErrorState =
		| { kind: 'invalid-preview-id' }
		| { kind: 'invalid-expiry' }
		| { kind: 'expired'; error?: unknown }
		| { kind: 'commit-unknown'; error?: unknown }
		| { kind: 'preview' | 'commit'; error: unknown };

	const MAX_TIMEOUT_MS = 2_147_483_647;
	const instanceId = ++nextChartDialogId;
	const titleId = `helm-chart-title-${instanceId}`;
	const descId = `helm-chart-desc-${instanceId}`;
	const nsInputId = `helm-chart-ns-${instanceId}`;
	const nsListId = `helm-chart-ns-list-${instanceId}`;
	const nameInputId = `helm-chart-name-${instanceId}`;
	const fileInputId = `helm-chart-file-${instanceId}`;
	const valuesInputId = `helm-chart-values-${instanceId}`;
	const valuesHintId = `helm-chart-values-hint-${instanceId}`;
	const confirmInputId = `helm-chart-confirm-${instanceId}`;
	const confirmHintId = `helm-chart-confirm-hint-${instanceId}`;

	function normalizeInitialNs(raw: string | undefined): string {
		const trimmed = (raw ?? '').trim();
		if (!trimmed || trimmed === '*' || trimmed === '_cluster') return '';
		return trimmed;
	}

	let {
		clusterId,
		action,
		initialNamespace = '',
		availableNamespaces = [],
		current = null,
		clusterProtected = false,
		onClose,
		onDone
	}: Props = $props();

	let loc = $derived($localeStore);
	let isInstall = $derived(action === 'install');

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let previewBtnEl = $state<HTMLButtonElement | null>(null);
	let confirmInputEl = $state<HTMLInputElement | null>(null);
	let cancelBtnEl = $state<HTMLButtonElement | null>(null);
	let fileInputEl = $state<HTMLInputElement | null>(null);

	let installNamespace = $state(untrack(() => normalizeInitialNs(initialNamespace)));
	let installName = $state('');

	// Strictly local in-memory state. Never persisted, cached, logged, or placed in stores/URLs.
	let chartBase64 = $state('');
	let selectedFileName = $state('');
	let selectedFileSize = $state(0);
	let readingFile = $state(false);
	let chartErrorCode = $state<ChartReadErrorCode | null>(null);
	let valuesYaml = $state('');

	let phase = $state<DialogPhase>('idle');
	let preview = $state<PreviewState | null>(null);
	let typedName = $state('');
	let remainingSeconds = $state(0);
	let errorState = $state<ErrorState | null>(null);
	let contentVersion = $state(0);

	let activeController: AbortController | null = null;
	let expiryTimer: ReturnType<typeof setTimeout> | null = null;
	let tickInterval: ReturnType<typeof setInterval> | null = null;
	let requestGeneration = 0;
	let fileReadGeneration = 0;
	let destroyed = false;
	let closeNotified = false;

	let effectiveNamespace = $derived(
		isInstall ? installNamespace.trim() : (current?.namespace ?? '')
	);
	let effectiveName = $derived(isInstall ? installName.trim() : (current?.name ?? ''));
	let valuesBytes = $derived(utf8ByteLength(valuesYaml));
	let valuesTooLarge = $derived(valuesBytes > HELM_MAX_VALUES_BYTES);

	let contextKey = $derived(
		JSON.stringify([
			clusterId,
			action,
			isInstall ? null : current?.namespace ?? null,
			isInstall ? null : current?.name ?? null,
			isInstall ? 0 : current?.revision ?? null,
			isInstall ? '' : current?.uid ?? null,
			isInstall ? '' : current?.resourceVersion ?? null
		])
	);

	let namespaceInvalid = $derived(
		isInstall && installNamespace.trim().length > 0 && !isValidHelmNamespace(installNamespace.trim())
	);
	let nameInvalid = $derived(
		isInstall && installName.trim().length > 0 && !isValidHelmReleaseName(installName.trim())
	);

	let upgradeCurrentInvalid = $derived(
		!isInstall &&
			(!current ||
				!current.namespace ||
				!current.name ||
				!(current.revision > 0) ||
				!current.uid ||
				!current.resourceVersion ||
				(current.status !== 'deployed' && current.status !== 'failed'))
	);

	let formValid = $derived.by(() => {
		if (clusterProtected) return false;
		if (isInstall) {
			if (!isValidHelmNamespace(effectiveNamespace)) return false;
			if (!isValidHelmReleaseName(effectiveName)) return false;
		} else if (upgradeCurrentInvalid) {
			return false;
		}
		if (!chartBase64 || readingFile) return false;
		if (valuesTooLarge) return false;
		return true;
	});

	let nameMatches = $derived(effectiveName.length > 0 && typedName === effectiveName);
	let canPreview = $derived(
		formValid && (phase === 'idle' || phase === 'ready' || phase === 'expired')
	);
	let canConfirm = $derived(
		formValid &&
			phase === 'ready' &&
			preview !== null &&
			preview.contextKey === contextKey &&
			preview.contentVersion === contentVersion &&
			nameMatches
	);
	let isBusy = $derived(phase === 'previewing' || phase === 'committing' || readingFile);
	let canDismiss = $derived(phase !== 'committing');
	let inputsLocked = $derived(phase === 'committing' || phase === 'unknown' || phase === 'done');

	let dialogTitle = $derived(
		isInstall
			? tr(loc, 'Установка Helm-чарта', 'Install Helm chart')
			: tr(loc, 'Обновление Helm-релиза', 'Upgrade Helm release')
	);

	let behaviorNote = $derived(
		isInstall
			? tr(
					loc,
					'Локальный standalone .tgz (до 1 МиБ, без зависимостей и вложенных архивов). Релиз должен отсутствовать в namespace. Хуки отключены.',
					'Trusted local standalone .tgz (max 1 MiB; no declared dependencies or nested archives). Release must be absent in namespace. Hooks disabled.'
				)
			: tr(
					loc,
					'Локальный standalone .tgz (до 1 МиБ, без зависимостей и вложенных архивов). Сохраняет overrides (--reuse-values) и применяет YAML ниже. Хуки отключены.',
					'Trusted local standalone .tgz (max 1 MiB; no declared dependencies or nested archives). Preserves overrides (--reuse-values) and applies YAML below. Hooks disabled.'
				)
	);

	let previewCaveat = $derived(
		tr(
			loc,
			'Проверка без сохранения релиза. Временные файлы передаются Helm CLI; релизы хранятся в Kubernetes. Используйте только проверенные чарты.',
			'Simulates without saving the release. Temporary files are passed to the Helm CLI; release records are stored in Kubernetes. Use trusted charts only.'
		)
	);

	let chartErrorText = $derived.by(() => {
		if (!chartErrorCode) return null;
		switch (chartErrorCode) {
			case 'invalid-type':
				return tr(
					loc,
					'Выберите локальный архив Helm-чарта (.tgz или .tar.gz). URL, пути и registry не поддерживаются.',
					'Select a local packaged Helm chart (.tgz or .tar.gz). URLs, paths, and registries are not supported.'
				);
			case 'empty':
				return tr(loc, 'Выбранный файл пуст.', 'The selected file is empty.');
			case 'too-large':
				return tr(
					loc,
					`Размер архива превышает лимит ${formatByteSize(HELM_MAX_CHART_BYTES, loc)}.`,
					`Chart archive exceeds the ${formatByteSize(HELM_MAX_CHART_BYTES, loc)} limit.`
				);
			default:
				return tr(loc, 'Не удалось прочитать выбранный файл.', 'Failed to read the selected file.');
		}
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
				'Не удалось подтвердить результат операции. Возможно, операция уже завершилась. Обновите список релизов перед повтором.',
				'Could not confirm the operation result. The operation may have already completed. Refresh releases before retrying.'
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
				return isInstall
					? tr(
							loc,
							'Релиз с таким именем уже существует или состояние изменилось. Обновите список и повторите dry run.',
							'A release with this name already exists or state changed. Refresh the list and run dry run again.'
						)
					: tr(
							loc,
							'Релиз изменился в кластере. Обновите историю и повторите dry run.',
							'Release changed in the cluster. Refresh history and run dry run again.'
						);
			}
			if (err.status === 403 || err.code === 'FORBIDDEN') {
				return tr(
					loc,
					'Недостаточно прав для выполнения операции.',
					'Insufficient permissions for this operation.'
				);
			}
			if (err.status === 422 || err.code === 'HELM_PREVIEW_FAILED') {
				return tr(
					loc,
					'Helm dry run завершился ошибкой. Проверьте чарт, overrides и права Kubernetes.',
					'Helm dry run failed. Check the chart, overrides, and Kubernetes permissions.'
				);
			}
			if (err.status === 429 || err.code === 'LIMIT_EXCEEDED') {
				return tr(
					loc,
					'Слишком много активных предпросмотров. Повторите позже.',
					'Too many active previews. Try again later.'
				);
			}
			if (err.status === 400 || err.code === 'INVALID_REQUEST') {
				return tr(
					loc,
					'Некорректные параметры чарта, overrides или имени релиза.',
					'Invalid chart, overrides, or release parameters.'
				);
			}
		}
		return errorState.kind === 'preview'
			? tr(loc, 'Не удалось выполнить Helm dry run.', 'Failed to run Helm dry run.')
			: tr(loc, 'Не удалось выполнить операцию Helm.', 'Failed to complete Helm action.');
	});

	let dryRunStatusText = $derived.by(() => {
		if (phase === 'previewing') return tr(loc, 'выполняется…', 'running…');
		if (phase === 'ready' && preview) return tr(loc, 'готов', 'ready');
		if (phase === 'committing') return tr(loc, 'применение…', 'applying…');
		if (phase === 'expired') return tr(loc, 'истёк', 'expired');
		if (phase === 'unknown') return tr(loc, 'результат неизвестен', 'outcome unknown');
		if (phase === 'done') return tr(loc, 'выполнено', 'completed');
		return tr(loc, 'не выполнен', 'not run');
	});

	let dryRunButtonLabel = $derived.by(() => {
		if (phase === 'previewing') return tr(loc, 'Выполняется dry run…', 'Running dry run…');
		if (phase === 'ready') return tr(loc, 'Повторить dry run', 'Re-run dry run');
		if (phase === 'expired') return tr(loc, 'Запустить новый dry run', 'Run new dry run');
		return tr(loc, 'Запустить dry run', 'Run dry run');
	});

	let confirmButtonLabel = $derived.by(() => {
		if (phase === 'committing') {
			return isInstall
				? tr(loc, 'Установка…', 'Installing…')
				: tr(loc, 'Обновление…', 'Upgrading…');
		}
		return isInstall
			? tr(loc, 'Подтвердить установку', 'Confirm install')
			: tr(loc, 'Подтвердить обновление', 'Confirm upgrade');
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

	function buildIdentity(): HelmIdentity {
		if (isInstall) {
			return installIdentity(effectiveNamespace, effectiveName);
		}
		const rel = current!;
		return {
			namespace: rel.namespace,
			name: rel.name,
			revision: rel.revision,
			uid: rel.uid,
			resourceVersion: rel.resourceVersion
		};
	}

	function ensureDialogOpen() {
		if (destroyed || closeNotified || !dialogEl || !dialogEl.isConnected || dialogEl.open) {
			return;
		}
		try {
			dialogEl.showModal();
		} catch {
			// Keep waiting for the in-flight commit even if the browser blocks reopening.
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

	function clearChartState() {
		fileReadGeneration++;
		readingFile = false;
		chartBase64 = '';
		selectedFileName = '';
		selectedFileSize = 0;
		chartErrorCode = null;
		if (fileInputEl) {
			fileInputEl.value = '';
		}
	}

	function clearSensitiveState() {
		clearChartState();
		valuesYaml = '';
		preview = null;
		typedName = '';
		remainingSeconds = 0;
		errorState = null;
	}

	function invalidatePreview() {
		if (phase === 'committing' || phase === 'unknown' || phase === 'done') return;
		contentVersion++;
		requestGeneration++;
		abortPending();
		stopExpiryTimers();
		preview = null;
		typedName = '';
		remainingSeconds = 0;
		errorState = null;
		phase = 'idle';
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
		contentVersion++;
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

	$effect(() => {
		if (clusterProtected && (phase === 'ready' || phase === 'previewing')) {
			untrack(() => {
				invalidatePreview();
			});
		}
	});

	async function handleFileChange(event: Event) {
		const input = event.currentTarget as HTMLInputElement;
		const file = input.files?.[0] ?? null;
		invalidatePreview();
		chartErrorCode = null;
		if (!file) {
			clearChartState();
			return;
		}

		const gen = ++fileReadGeneration;
		chartBase64 = '';
		selectedFileName = '';
		selectedFileSize = 0;
		readingFile = true;

		const result = await readChartFile(file);
		if (destroyed || gen !== fileReadGeneration) {
			return;
		}
		readingFile = false;
		if (!result.ok) {
			chartErrorCode = result.code;
			chartBase64 = '';
			selectedFileName = '';
			selectedFileSize = 0;
			if (fileInputEl) fileInputEl.value = '';
			return;
		}

		chartBase64 = result.chartBase64;
		selectedFileName = result.fileName;
		selectedFileSize = result.sizeBytes;
		contentVersion++;
	}

	function handleRemoveFile() {
		if (inputsLocked) return;
		clearChartState();
		invalidatePreview();
	}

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
		const reqContentVersion = contentVersion;
		const reqClusterId = clusterId;
		const reqAction = action;
		const reqIdentity = buildIdentity();
		const reqPayload = { chartBase64, valuesYaml };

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
			const res = await previewHelmChart(
				reqClusterId,
				reqAction,
				reqIdentity,
				reqPayload,
				controller.signal
			);
			if (
				destroyed ||
				gen !== requestGeneration ||
				reqContextKey !== contextKey ||
				reqContentVersion !== contentVersion ||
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
				contextKey: reqContextKey,
				contentVersion: reqContentVersion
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
				reqContentVersion !== contentVersion ||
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
		const reqContentVersion = contentVersion;
		const reqClusterId = clusterId;
		const reqAction = action;
		const reqIdentity = buildIdentity();
		const reqPayload = { chartBase64, valuesYaml };
		const reqPreviewId = preview.previewId;
		const reqTypedName = typedName;

		abortPending();
		stopExpiryTimers();
		errorState = null;
		phase = 'committing';

		const controller = new AbortController();
		activeController = controller;

		try {
			await commitHelmChart(
				reqClusterId,
				reqAction,
				reqIdentity,
				reqPayload,
				reqPreviewId,
				reqTypedName,
				controller.signal
			);
			if (
				destroyed ||
				gen !== requestGeneration ||
				reqContextKey !== contextKey ||
				reqContentVersion !== contentVersion ||
				controller.signal.aborted
			) {
				return;
			}
			clearSensitiveState();
			phase = 'done';
			onDone({ namespace: reqIdentity.namespace, name: reqIdentity.name });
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
		clearSensitiveState();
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
		clearSensitiveState();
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

		return () => {
			destroyed = true;
			document.removeEventListener('visibilitychange', onVisibilityChange);
			requestGeneration++;
			abortPending();
			stopExpiryTimers();
			clearSensitiveState();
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
		clearSensitiveState();
	});
</script>

<dialog
	bind:this={dialogEl}
	class="helm-chart-dialog"
	aria-modal="true"
	aria-labelledby={titleId}
	aria-describedby={descId}
	oncancel={handleDialogCancel}
	onclose={handleDialogClose}
>
	<div class="helm-dialog-shell">
		<header class="helm-dialog-header">
			<div class="helm-dialog-heading">
				<span class="helm-dialog-icon" aria-hidden="true">
					<Upload size={15} />
				</span>
				<div class="helm-dialog-titles">
					<h2 id={titleId} class="helm-dialog-title">{dialogTitle}</h2>
					<span class="helm-dialog-release mono">
						{#if effectiveNamespace && effectiveName}
							{effectiveNamespace}/{effectiveName}
						{:else if effectiveName}
							{effectiveName}
						{:else}
							{$clustersStore.find((c) => c.id === clusterId)?.displayName || clusterId}
						{/if}
					</span>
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
			<p id={descId} class="helm-dialog-note">
				{behaviorNote}
			</p>

			{#if clusterProtected}
				<div class="helm-banner helm-banner-warn" role="alert">
					<ShieldAlert size={14} aria-hidden="true" />
					<span>
						{tr(
							loc,
							'Кластер защищён от изменений. Отключите защиту в параметрах подключения.',
							'This cluster is protected against changes. Unlock it in connection settings.'
						)}
					</span>
				</div>
			{/if}

			{#if isInstall}
				<div class="helm-field-grid">
					<div class="helm-field">
						<label class="helm-label" for={nsInputId}>Namespace</label>
						<input
							id={nsInputId}
							type="text"
							class="input mono"
							list={nsListId}
							autocomplete="off"
							autocapitalize="off"
							spellcheck="false"
							placeholder="default"
							disabled={inputsLocked}
							aria-invalid={namespaceInvalid ? 'true' : undefined}
							bind:value={installNamespace}
							oninput={invalidatePreview}
						/>
						{#if availableNamespaces.length > 0}
							<datalist id={nsListId}>
								{#each availableNamespaces as ns (ns)}
									<option value={ns}></option>
								{/each}
							</datalist>
						{/if}
						{#if namespaceInvalid}
							<p class="helm-field-error">
								{tr(
									loc,
									'Укажите корректный DNS-1123 label (строчные буквы, цифры, дефис, до 63 символов).',
									'Enter a valid DNS-1123 label (lowercase letters, digits, hyphens, up to 63 chars).'
								)}
							</p>
						{/if}
					</div>

					<div class="helm-field">
						<label class="helm-label" for={nameInputId}>
							{tr(loc, 'Имя релиза', 'Release name')}
						</label>
						<input
							id={nameInputId}
							type="text"
							class="input mono"
							autocomplete="off"
							autocapitalize="off"
							spellcheck="false"
							placeholder="my-release"
							disabled={inputsLocked}
							aria-invalid={nameInvalid ? 'true' : undefined}
							bind:value={installName}
							oninput={invalidatePreview}
						/>
						{#if nameInvalid}
							<p class="helm-field-error">
								{tr(
									loc,
									'Укажите корректное имя Helm-релиза (DNS-1123 subdomain, до 53 символов).',
									'Enter a valid Helm release name (DNS-1123 subdomain, up to 53 chars).'
								)}
							</p>
						{/if}
					</div>
				</div>
			{:else if current}
				<dl class="helm-meta-list">
					<div class="helm-meta-row">
						<dt>{tr(loc, 'Кластер', 'Cluster')}</dt>
						<dd class="mono" title={clusterId}>
							{$clustersStore.find((c) => c.id === clusterId)?.displayName || clusterId}
						</dd>
					</div>
					<div class="helm-meta-row">
						<dt>Namespace</dt>
						<dd class="mono">{current.namespace}</dd>
					</div>
					<div class="helm-meta-row">
						<dt>{tr(loc, 'Релиз', 'Release')}</dt>
						<dd class="mono">{current.name}</dd>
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
				</dl>
				{#if upgradeCurrentInvalid}
					<div class="helm-banner helm-banner-error" role="alert">
						<AlertTriangle size={14} aria-hidden="true" />
						<span>
							{tr(
								loc,
								'Обновление доступно только для текущей ревизии в статусе deployed или failed.',
								'Upgrade is only available when the current revision is deployed or failed.'
							)}
						</span>
					</div>
				{/if}
			{/if}

			<section class="helm-section" aria-label={tr(loc, 'Локальный архив чарта', 'Local chart archive')}>
				<div class="helm-field">
					<label class="helm-label" for={fileInputId}>
						{tr(loc, 'Архив чарта (.tgz, до 1 МиБ)', 'Chart archive (.tgz, max 1 MiB)')}
					</label>
					<div class="helm-file-row">
						<input
							bind:this={fileInputEl}
							id={fileInputId}
							type="file"
							class="helm-file-input"
							accept=".tgz,.tar.gz,application/gzip,application/x-compressed-tar"
							disabled={inputsLocked}
							onchange={handleFileChange}
						/>
						{#if selectedFileName}
							<div class="helm-file-chip">
								<FileArchive size={13} aria-hidden="true" />
								<span class="mono helm-file-name" title={selectedFileName}>{selectedFileName}</span>
								<span class="helm-file-size tabular-num">{formatByteSize(selectedFileSize, loc)}</span>
								<button
									type="button"
									class="helm-file-remove"
									aria-label={tr(loc, 'Убрать выбранный файл', 'Remove selected file')}
									disabled={inputsLocked}
									onclick={handleRemoveFile}
								>
									<X size={12} aria-hidden="true" />
								</button>
							</div>
						{/if}
					</div>
					<p class="helm-hint">
						{tr(
							loc,
							'Только локальный .tgz. URL, пути и registry отключены.',
							'Local .tgz only. URLs, paths, and registries are disabled.'
						)}
					</p>
					{#if readingFile}
						<p class="helm-hint" role="status">
							{tr(loc, 'Чтение файла…', 'Reading file…')}
						</p>
					{/if}
					{#if chartErrorText}
						<p class="helm-field-error" role="alert">{chartErrorText}</p>
					{/if}
				</div>

				<div class="helm-field">
					<div class="helm-label-row">
						<label class="helm-label" for={valuesInputId}>
							{tr(loc, 'Values overrides (YAML, необязательно)', 'Values overrides (YAML, optional)')}
						</label>
						<span
							class="helm-byte-counter tabular-num"
							class:over-limit={valuesTooLarge}
						>
							{formatByteSize(valuesBytes, loc)} / {formatByteSize(HELM_MAX_VALUES_BYTES, loc)}
						</span>
					</div>
					<textarea
						id={valuesInputId}
						class="input mono helm-values-textarea"
						rows="6"
						autocomplete="off"
						autocapitalize="off"
						spellcheck="false"
						placeholder={isInstall
							? tr(loc, '# Необязательные overrides в формате YAML', '# Optional YAML overrides')
							: tr(
									loc,
									'# Только изменяемые значения (текущие overrides сохраняются)',
									'# Additional overrides only (existing overrides are reused)'
								)}
						aria-describedby={valuesHintId}
						aria-invalid={valuesTooLarge ? 'true' : undefined}
						disabled={inputsLocked}
						bind:value={valuesYaml}
						oninput={invalidatePreview}
					></textarea>
					<p id={valuesHintId} class="helm-hint" class:over-limit={valuesTooLarge}>
						{#if valuesTooLarge}
							{tr(
								loc,
								`Размер YAML превышает лимит ${formatByteSize(HELM_MAX_VALUES_BYTES, loc)} UTF-8.`,
								`Values YAML exceeds the ${formatByteSize(HELM_MAX_VALUES_BYTES, loc)} UTF-8 limit.`
							)}
						{:else}
							{tr(
								loc,
								'Поля формы в браузере очищаются при закрытии.',
								'Browser fields are cleared when closed.'
							)}
						{/if}
					</p>
				</div>
			</section>

			<dl class="helm-summary-grid" aria-label={tr(loc, 'Сводка операции', 'Operation summary')}>
				<div class="helm-summary-cell">
					<dt>Namespace</dt>
					<dd class="mono">{effectiveNamespace || '—'}</dd>
				</div>
				<div class="helm-summary-cell">
					<dt>{tr(loc, 'Релиз', 'Release')}</dt>
					<dd class="mono">{effectiveName || '—'}</dd>
				</div>
				<div class="helm-summary-cell">
					<dt>{tr(loc, 'Файл', 'Chart file')}</dt>
					<dd class="mono">{selectedFileName || tr(loc, 'не выбран', 'not selected')}</dd>
				</div>
				<div class="helm-summary-cell">
					<dt>Dry run</dt>
					<dd>{dryRunStatusText}</dd>
				</div>
			</dl>

			<section class="helm-section" aria-label={tr(loc, 'Предпросмотр Helm dry run', 'Helm dry run preview')}>
				<div class="helm-section-head">
					<span class="helm-section-title">
						{tr(loc, '1. Предпросмотр (dry run)', '1. Preview (dry run)')}
					</span>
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
									'Не удалось подтвердить результат операции. Возможно, операция уже завершилась. Обновите список релизов перед повтором.',
									'Could not confirm the operation result. The operation may have already completed. Refresh releases before retrying.'
								)}
						</span>
					</div>
				{:else if phase === 'done'}
					<div class="helm-state helm-state-ready" role="status" aria-live="polite">
						<Check size={14} aria-hidden="true" />
						<span>
							{isInstall
								? tr(loc, 'Установка выполнена.', 'Install completed.')
								: tr(loc, 'Обновление выполнено.', 'Upgrade completed.')}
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

			{#if (phase === 'ready' || phase === 'committing') && !clusterProtected}
				<section class="helm-section" aria-label={tr(loc, 'Подтверждение имени релиза', 'Confirm release name')}>
					<label class="helm-confirm-label" for={confirmInputId}>
						{tr(loc, '2. Введите точное имя релиза', '2. Type exact release name')}:
						<code class="helm-code">{effectiveName}</code>
					</label>
					<input
						bind:this={confirmInputEl}
						id={confirmInputId}
						type="text"
						class="input mono helm-confirm-input"
						autocomplete="off"
						autocapitalize="off"
						spellcheck="false"
						placeholder={effectiveName}
						aria-describedby={confirmHintId}
						aria-invalid={typedName.length > 0 && !nameMatches ? 'true' : undefined}
						disabled={phase !== 'ready'}
						bind:value={typedName}
						onkeydown={handleConfirmInputKeydown}
					/>
					<p
						id={confirmHintId}
						class="helm-confirm-hint"
						class:mismatch={typedName.length > 0 && !nameMatches}
					>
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
					class="btn btn-primary"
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
	.helm-chart-dialog {
		width: min(580px, calc(100vw - 24px));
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

	.helm-chart-dialog::backdrop {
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

	.helm-field-grid {
		display: grid;
		grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
		gap: 10px;
	}

	.helm-field {
		display: flex;
		flex-direction: column;
		gap: 5px;
		min-width: 0;
	}

	.helm-label-row {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
	}

	.helm-label {
		font-size: 12px;
		font-weight: 500;
		color: var(--text-bright);
	}

	.helm-byte-counter {
		font-size: 11px;
		color: var(--text-muted);
		font-family: var(--font-mono);
	}

	.helm-byte-counter.over-limit,
	.helm-hint.over-limit,
	.helm-field-error {
		color: var(--status-error);
	}

	.helm-field-error {
		font-size: 11.5px;
		line-height: 1.35;
	}

	.helm-hint {
		font-size: 11.5px;
		line-height: 1.35;
		color: var(--text-muted);
	}

	.helm-file-row {
		display: flex;
		flex-direction: column;
		gap: 6px;
		min-width: 0;
	}

	.helm-file-input {
		font-size: 12px;
		color: var(--text);
		width: 100%;
		min-width: 0;
	}

	.helm-file-chip {
		display: flex;
		align-items: center;
		gap: 6px;
		padding: 5px 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		font-size: 12px;
		min-width: 0;
	}

	.helm-file-name {
		color: var(--text-bright);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		min-width: 0;
		flex: 1 1 auto;
	}

	.helm-file-size {
		color: var(--text-muted);
		font-size: 11px;
		white-space: nowrap;
		flex-shrink: 0;
	}

	.helm-file-remove {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 20px;
		border-radius: var(--radius-xs);
		color: var(--text-muted);
		cursor: pointer;
		flex-shrink: 0;
	}

	.helm-file-remove:hover:not(:disabled) {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.helm-file-remove:disabled {
		opacity: 0.45;
		cursor: not-allowed;
	}

	.helm-values-textarea {
		width: 100%;
		min-height: 108px;
		max-height: 240px;
		resize: vertical;
		line-height: 1.4;
		padding: 8px 10px;
	}

	.helm-meta-list {
		display: flex;
		flex-direction: column;
		border-top: 1px solid var(--border-subtle);
		min-width: 0;
	}

	.helm-meta-row {
		display: grid;
		grid-template-columns: 96px minmax(0, 1fr);
		gap: 8px 12px;
		padding: 6px 0;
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

	.helm-summary-grid {
		display: grid;
		grid-template-columns: repeat(4, minmax(0, 1fr));
		gap: 8px;
		padding: 8px 10px;
		border: 1px solid var(--border-subtle);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
	}

	.helm-summary-cell {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}

	.helm-summary-cell dt {
		font-size: 10.5px;
		color: var(--text-muted);
	}

	.helm-summary-cell dd {
		font-size: 11.5px;
		color: var(--text-bright);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.mono {
		font-family: var(--font-mono);
		font-size: 12px;
	}

	.helm-section {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding-top: 10px;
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

	@media (max-width: 600px) {
		.helm-chart-dialog {
			width: calc(100vw - 16px);
			max-height: calc(100dvh - 16px);
		}

		.helm-dialog-shell {
			max-height: calc(100dvh - 18px);
		}

		.helm-field-grid {
			grid-template-columns: minmax(0, 1fr);
		}

		.helm-summary-grid {
			grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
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
