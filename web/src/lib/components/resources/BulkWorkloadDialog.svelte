<script module lang="ts">
	let nextBulkId = 0;
</script>

<script lang="ts">
	import { onDestroy, onMount, untrack } from 'svelte';
	import { AlertTriangle, Check, Clock, Layers, RefreshCw, RotateCcw, X } from '@lucide/svelte';
	import { ApiClientError } from '../../api/client';
	import {
		commitResourceAction,
		previewResourceAction,
		type ResourceActionIntent,
		type ResourceActionPreview
	} from '../../api/resourceActions';
	import type { RawResource } from '../../api/types';
	import { clustersStore } from '../../stores/clusters';
	import { localeStore, tr } from '../../i18n';

	interface Props {
		clusterId: string;
		resource: 'deployments' | 'statefulsets';
		action: 'scale' | 'restart';
		targets: RawResource[];
		items: RawResource[];
		onClose: (attempted: boolean) => void;
	}

	type Phase = 'idle' | 'previewing' | 'ready' | 'committing' | 'expired' | 'stopped' | 'done';
	type PreviewState = 'idle' | 'previewing' | 'valid' | 'error' | 'expired' | 'stale';
	type CommitState = 'not_attempted' | 'committing' | 'accepted' | 'failed' | 'unknown';
	type StopReason = 'failed' | 'unknown' | 'expired' | 'stale' | 'scope' | null;

	interface TargetSnapshot {
		key: string;
		namespace: string;
		name: string;
		uid: string;
		resourceVersion: string;
		kind: string;
		deletionTimestamp: string;
		currentReplicas: number | null;
	}

	interface TargetRow {
		target: TargetSnapshot;
		previewState: PreviewState;
		previewError: string;
		previewId: string | null;
		intent: ResourceActionIntent | null;
		before: unknown;
		after: unknown;
		expiresAt: string;
		expiresAtMs: number;
		commitState: CommitState;
		commitError: string;
		staleReason: string;
	}

	const MAX_TARGETS = 10;
	const MAX_REPLICAS = 2_147_483_647;
	const MAX_TIMEOUT_MS = 2_147_483_647;
	const dialogUid = ++nextBulkId;
	const titleId = `bulk-workload-title-${dialogUid}`;
	const descId = `bulk-workload-desc-${dialogUid}`;
	const replicasInputId = `bulk-workload-replicas-${dialogUid}`;
	const replicasHintId = `bulk-workload-replicas-hint-${dialogUid}`;
	const countInputId = `bulk-workload-count-${dialogUid}`;
	const countHintId = `bulk-workload-count-hint-${dialogUid}`;

	let { clusterId, resource, action, targets, items, onClose }: Props = $props();
	let loc = $derived($localeStore);

	const initialClusterId = untrack(() => clusterId);
	const initialResource = untrack(() => resource);
	const initialAction = untrack(() => action);
	const validResource = initialResource === 'deployments' || initialResource === 'statefulsets';
	const validAction = initialAction === 'scale' || initialAction === 'restart';
	const expectedKind = initialResource === 'deployments' ? 'Deployment' : 'StatefulSet';

	function snapshotTargets(list: RawResource[]): TargetSnapshot[] {
		if (!Array.isArray(list)) return [];
		return list.map((item, idx) => {
			const meta = item?.metadata;
			const spec = item?.spec as Record<string, unknown> | undefined;
			const rawReplicas = spec?.replicas;
			return {
				key: `${idx}:${meta?.namespace ?? ''}/${meta?.name ?? ''}:${meta?.uid ?? ''}`,
				namespace: typeof meta?.namespace === 'string' ? meta.namespace : '',
				name: typeof meta?.name === 'string' ? meta.name : '',
				uid: typeof meta?.uid === 'string' ? meta.uid : '',
				resourceVersion: typeof meta?.resourceVersion === 'string' ? meta.resourceVersion : '',
				kind: typeof item?.kind === 'string' ? item.kind : '',
				deletionTimestamp: typeof meta?.deletionTimestamp === 'string' ? meta.deletionTimestamp : '',
				currentReplicas: typeof rawReplicas === 'number' && Number.isInteger(rawReplicas) ? rawReplicas : null
			};
		});
	}

	function createRows(snapshots: TargetSnapshot[]): TargetRow[] {
		return snapshots.map((target) => ({
			target,
			previewState: 'idle',
			previewError: '',
			previewId: null,
			intent: null,
			before: undefined,
			after: undefined,
			expiresAt: '',
			expiresAtMs: 0,
			commitState: 'not_attempted',
			commitError: '',
			staleReason: ''
		}));
	}

	const launchSnapshots = untrack(() => snapshotTargets(targets));

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let replicasInputEl = $state<HTMLInputElement | null>(null);
	let previewBtnEl = $state<HTMLButtonElement | null>(null);

	let rows = $state<TargetRow[]>(createRows(launchSnapshots));
	let replicasText = $state('');
	let typedCount = $state('');
	let phase = $state<Phase>('idle');
	let bannerError = $state('');
	let stopReason = $state<StopReason>(null);
	let nowMs = $state(Date.now());
	let attempted = $state(false);
	let previewController: AbortController | null = null;
	let expiryTimer: ReturnType<typeof setTimeout> | null = null;
	let tickTimer: ReturnType<typeof setInterval> | null = null;
	let reqGen = 0;
	let previewGuard = false;
	let commitGuard = false;
	let disposed = false;
	let closeNotified = false;
	let invalidatedByStale = $state(false);
	let usedPreviewIds = new Set<string>();

	let scopeChanged = $derived(
		clusterId !== initialClusterId || resource !== initialResource || action !== initialAction
	);

	let clusterLabel = $derived.by(() => {
		const found = $clustersStore.find((c) => c.id === initialClusterId);
		const name = found?.displayName || found?.context || '';
		return name && name !== initialClusterId ? `${name} (${initialClusterId})` : initialClusterId;
	});

	let resourcePluralLabel = $derived(
		initialResource === 'deployments'
			? tr(loc, 'Deployment', 'Deployments')
			: tr(loc, 'StatefulSet', 'StatefulSets')
	);

	function ruResGen(count: number): string {
		const mod100 = count % 100;
		const mod10 = count % 10;
		return mod10 === 1 && mod100 !== 11 ? 'ресурса' : 'ресурсов';
	}

	let showExpiryCol = $derived(phase !== 'done' && phase !== 'stopped');
	let showEditGuidance = $derived(phase !== 'committing' && phase !== 'done' && phase !== 'stopped');

	let actionLabel = $derived(
		initialAction === 'scale'
			? tr(loc, 'Масштабирование', 'Scale')
			: initialAction === 'restart'
				? tr(loc, 'Перезапуск', 'Restart')
				: String(initialAction)
	);

	let namespacesSummary = $derived.by(() => {
		const set = new Set<string>();
		for (const row of rows) {
			if (row.target.namespace) set.add(row.target.namespace);
		}
		return [...set].sort().join(', ') || '—';
	});

	function parseReplicas(raw: string): number | null {
		const trimmed = raw.trim();
		if (!/^\d+$/.test(trimmed)) return null;
		const parsed = Number(trimmed);
		if (!Number.isSafeInteger(parsed) || parsed < 0 || parsed > MAX_REPLICAS) return null;
		return parsed;
	}

	let parsedReplicas = $derived(initialAction === 'scale' ? parseReplicas(replicasText) : null);
	let scaleZero = $derived(initialAction === 'scale' && parsedReplicas === 0);

	function staleReasonFor(t: TargetSnapshot, liveItems: RawResource[]): string {
		if (!Array.isArray(liveItems)) {
			return tr(loc, 'Список ресурсов недоступен.', 'Live resource list is unavailable.');
		}
		const matches = liveItems.filter(
			(item) => item?.metadata?.namespace === t.namespace && item?.metadata?.name === t.name
		);
		if (matches.length === 0) {
			return tr(loc, 'Ресурс удалён или пропал из таблицы.', 'Resource is missing from the live table.');
		}
		if (matches.length > 1) {
			return tr(loc, 'Обнаружены дубликаты ресурса в таблице.', 'Duplicate entries found in the live table.');
		}
		const live = matches[0];
		if (typeof live.metadata?.deletionTimestamp === 'string' && live.metadata.deletionTimestamp.length > 0) {
			return tr(loc, 'Ресурс удаляется.', 'Resource is terminating.');
		}
		if (!live.metadata?.uid || live.metadata.uid !== t.uid) {
			return tr(loc, 'UID ресурса изменился (ресурс пересоздан).', 'Resource UID changed (object replaced).');
		}
		if (!live.metadata?.resourceVersion || live.metadata.resourceVersion !== t.resourceVersion) {
			return tr(loc, 'resourceVersion изменился. Закройте окно и обновите выбор.', 'resourceVersion changed. Close and refresh selection.');
		}
		if (live.kind && live.kind !== expectedKind) {
			return tr(loc, 'Тип ресурса не совпадает.', 'Resource kind mismatch.');
		}
		return '';
	}

	function staticValidationError(): string {
		if (!initialClusterId) {
			return tr(loc, 'Не указан идентификатор кластера.', 'Cluster ID is missing.');
		}
		if (!validResource) {
			return tr(loc, 'Массовые операции доступны только для Deployment и StatefulSet.', 'Bulk actions support only Deployments and StatefulSets.');
		}
		if (!validAction) {
			return tr(loc, 'Поддерживаются только масштабирование и перезапуск.', 'Only scale and restart are supported.');
		}
		if (launchSnapshots.length === 0) {
			return tr(loc, 'Не выбран ни один ресурс.', 'No resources selected.');
		}
		if (launchSnapshots.length > MAX_TARGETS) {
			return tr(
				loc,
				`Выбрано ${launchSnapshots.length} ресурсов. Максимум за одну операцию — ${MAX_TARGETS}.`,
				`${launchSnapshots.length} resources selected. Maximum per bulk operation is ${MAX_TARGETS}.`
			);
		}
		const seenNames = new Set<string>();
		const seenUids = new Set<string>();
		for (const t of launchSnapshots) {
			if (!t.namespace || t.namespace === '*' || t.namespace === '_cluster' || !t.name || !t.uid || !t.resourceVersion) {
				return tr(
					loc,
					'У выбранных ресурсов должны быть конкретный namespace, имя, UID и resourceVersion.',
					'Every resource must have a specific namespace, name, UID, and resourceVersion.'
				);
			}
			if (t.kind && t.kind !== expectedKind) {
				return tr(loc, `Ожидался тип ${expectedKind}, получен ${t.kind}.`, `Expected kind ${expectedKind}, got ${t.kind}.`);
			}
			if (t.deletionTimestamp) {
				return tr(loc, `${t.namespace}/${t.name} уже удаляется.`, `${t.namespace}/${t.name} is terminating.`);
			}
			const nameKey = `${t.namespace}/${t.name}`;
			if (seenNames.has(nameKey) || seenUids.has(t.uid)) {
				return tr(loc, 'В выборе есть дублирующиеся ресурсы.', 'Selection contains duplicate resources.');
			}
			seenNames.add(nameKey);
			seenUids.add(t.uid);
		}
		return '';
	}

	let launchError = $derived(staticValidationError());

	let liveStaleMap = $derived.by(() => {
		const map = new Map<string, string>();
		if (launchError) return map;
		for (const row of rows) {
			if (row.commitState === 'accepted') continue;
			const reason = staleReasonFor(row.target, items);
			if (reason) map.set(row.target.key, reason);
		}
		return map;
	});

	let hasStaleRemaining = $derived(liveStaleMap.size > 0);
	let allPreviewsValid = $derived(
		rows.length > 0 &&
			rows.every(
				(r) =>
					r.previewState === 'valid' &&
					Boolean(r.previewId) &&
					r.intent !== null &&
					r.expiresAtMs > nowMs
			)
	);
	let earliestExpiryMs = $derived.by(() => {
		const valid = rows.filter((r) => r.previewState === 'valid' && r.expiresAtMs > 0);
		return valid.length > 0 ? Math.min(...valid.map((r) => r.expiresAtMs)) : 0;
	});
	let remainingSec = $derived(earliestExpiryMs > 0 ? Math.max(0, Math.ceil((earliestExpiryMs - nowMs) / 1000)) : 0);

	let countTarget = $derived(String(rows.length));
	let countMatches = $derived(rows.length > 0 && typedCount === countTarget);
	let acceptedCount = $derived(rows.filter((r) => r.commitState === 'accepted').length);
	let failedCount = $derived(rows.filter((r) => r.commitState === 'failed').length);
	let unknownCount = $derived(rows.filter((r) => r.commitState === 'unknown').length);
	let notAttemptedCount = $derived(rows.filter((r) => r.commitState === 'not_attempted').length);

	let canPreview = $derived(
		!scopeChanged &&
			!launchError &&
			!hasStaleRemaining &&
			!invalidatedByStale &&
			phase !== 'previewing' &&
			phase !== 'committing' &&
			phase !== 'done' &&
			phase !== 'stopped' &&
			(initialAction !== 'scale' || parsedReplicas !== null)
	);

	let canCommit = $derived(
		!scopeChanged &&
			!launchError &&
			!invalidatedByStale &&
			phase === 'ready' &&
			allPreviewsValid &&
			!hasStaleRemaining &&
			countMatches
	);

	let canDismiss = $derived(phase !== 'committing');

	$effect(() => {
		if (phase === 'ready' && hasStaleRemaining) {
			invalidateForStale();
		}
	});

	$effect(() => {
		if (scopeChanged && (phase === 'previewing' || phase === 'ready')) {
			reqGen++;
			previewGuard = false;
			previewController?.abort();
			previewController = null;
			clearTimers();
			clearPreviewTokens();
			typedCount = '';
			phase = 'idle';
			bannerError = tr(
				loc,
				'Контекст окна изменился. Закройте диалог и запустите операцию заново.',
				'Dialog context changed. Close and reopen the operation.'
			);
		}
	});

	onMount(() => {
		dialogEl?.showModal();
		if (initialAction === 'scale') {
			replicasInputEl?.focus();
		} else {
			previewBtnEl?.focus();
		}
	});

	onDestroy(() => {
		disposed = true;
		reqGen++;
		previewController?.abort();
		previewController = null;
		clearTimers();
	});

	function clearTimers() {
		if (expiryTimer) {
			clearTimeout(expiryTimer);
			expiryTimer = null;
		}
		if (tickTimer) {
			clearInterval(tickTimer);
			tickTimer = null;
		}
	}

	function armExpiryTimers(targetExpiryMs: number) {
		clearTimers();
		if (targetExpiryMs <= 0 || disposed) return;
		nowMs = Date.now();
		if (nowMs >= targetExpiryMs) {
			expirePreviews();
			return;
		}
		const delay = Math.min(Math.max(0, targetExpiryMs - nowMs), MAX_TIMEOUT_MS);
		expiryTimer = setTimeout(() => {
			if (disposed || phase !== 'ready') return;
			if (Date.now() >= targetExpiryMs) {
				expirePreviews();
			} else {
				armExpiryTimers(targetExpiryMs);
			}
		}, delay);
		tickTimer = setInterval(() => {
			if (disposed || phase !== 'ready') {
				clearTimers();
				return;
			}
			nowMs = Date.now();
			if (nowMs >= targetExpiryMs) {
				expirePreviews();
			}
		}, 1000);
	}

	function clearPreviewTokens() {
		for (const row of rows) {
			row.previewId = null;
			row.intent = null;
		}
	}

	function expirePreviews() {
		clearTimers();
		nowMs = Date.now();
		for (const row of rows) {
			if (row.previewState === 'valid' && row.expiresAtMs <= nowMs) {
				row.previewState = 'expired';
			}
			row.previewId = null;
			row.intent = null;
		}
		typedCount = '';
		phase = 'expired';
		bannerError = tr(
			loc,
			'Срок одного или нескольких подтверждений истёк. Запросите новый предпросмотр.',
			'One or more preview tokens expired. Request a new preview.'
		);
	}

	function invalidateForStale() {
		clearTimers();
		invalidatedByStale = true;
		clearPreviewTokens();
		typedCount = '';
		for (const row of rows) {
			if (row.commitState === 'accepted') continue;
			const reason = staleReasonFor(row.target, items);
			if (reason) {
				row.staleReason = reason;
				row.previewState = 'stale';
			}
		}
		phase = 'idle';
		bannerError = tr(
			loc,
			'Оставшиеся ресурсы изменились после запуска. Закройте окно, обновите таблицу и выберите ресурсы заново.',
			'Remaining resources changed after launch. Close, refresh the table, and reselect resources.'
		);
	}

	function resetPreviews() {
		reqGen++;
		previewGuard = false;
		previewController?.abort();
		previewController = null;
		clearTimers();
		typedCount = '';
		bannerError = '';
		stopReason = null;
		invalidatedByStale = false;
		for (const row of rows) {
			row.previewState = 'idle';
			row.previewError = '';
			row.previewId = null;
			row.intent = null;
			row.before = undefined;
			row.after = undefined;
			row.expiresAt = '';
			row.expiresAtMs = 0;
			row.staleReason = '';
		}
		phase = 'idle';
	}

	function handleReplicasInput() {
		if (phase === 'committing' || phase === 'done' || phase === 'stopped') return;
		if (phase !== 'idle' || rows.some((r) => r.previewState !== 'idle')) {
			resetPreviews();
		} else {
			typedCount = '';
			bannerError = '';
		}
	}

	function requestClose() {
		if (!canDismiss || closeNotified) return;
		closeNotified = true;
		reqGen++;
		previewController?.abort();
		previewController = null;
		clearTimers();
		onClose(attempted);
	}

	function formatActionError(e: unknown, fallback: string): string {
		if (!(e instanceof ApiClientError)) return fallback;
		if (e.status === 409) {
			return tr(
				loc,
				'Ресурс изменился или подтверждение недействительно.',
				'Resource changed or confirmation is no longer valid.'
			);
		}
		if (e.status === 403) {
			return tr(
				loc,
				'Операция запрещена. Проверьте режим Nodus, сессию и права Kubernetes.',
				'Operation denied. Check Nodus mode, session, and Kubernetes permissions.'
			);
		}
		if (e.status === 429) {
			return tr(loc, 'Превышен лимит запросов. Повторите позже.', 'Rate limit exceeded. Try again later.');
		}
		return e.message || fallback;
	}

	function isValidReplicaCount(value: unknown): value is number {
		return typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= MAX_REPLICAS;
	}

	function validatePreviewReply(
		result: ResourceActionPreview,
		row: TargetRow,
		intent: ResourceActionIntent,
		seenIds: Set<string>
	): string {
		if (!result || typeof result !== 'object' || !result.target || typeof result.target !== 'object') {
			return tr(loc, 'Сервер вернул некорректный предпросмотр.', 'Server returned a malformed preview.');
		}
		const t = result.target;
		if (
			t.clusterId !== initialClusterId ||
			t.resource !== initialResource ||
			t.kind !== expectedKind ||
			t.namespace !== row.target.namespace ||
			t.name !== row.target.name
		) {
			return tr(loc, 'Сервер вернул предпросмотр для другого ресурса.', 'Server returned a preview for a different resource.');
		}
		if (
			typeof result.previewId !== 'string' ||
			result.previewId.trim().length === 0 ||
			result.previewId.trim() !== result.previewId ||
			seenIds.has(result.previewId)
		) {
			return tr(loc, 'Сервер вернул некорректный или повторяющийся токен подтверждения.', 'Server returned a missing, whitespace, or duplicate preview token.');
		}
		const expMs = typeof result.expiresAt === 'string' && result.expiresAt.trim().length > 0
			? Date.parse(result.expiresAt)
			: NaN;
		if (!Number.isFinite(expMs)) {
			return tr(loc, 'Сервер вернул некорректный срок действия предпросмотра.', 'Server returned an invalid preview expiry.');
		}
		if (expMs <= Date.now()) {
			return tr(loc, 'Срок действия предпросмотра уже истёк.', 'Preview token is already expired.');
		}
		if (initialAction === 'scale') {
			if (!isValidReplicaCount(result.before) || !isValidReplicaCount(result.after)) {
				return tr(loc, 'Сервер вернул некорректные значения реплик в предпросмотре.', 'Server returned invalid replica counts in preview.');
			}
			if (result.after !== intent.replicas) {
				return tr(loc, 'Предпросмотр не совпадает с запрошенным числом реплик.', 'Preview does not match the requested replica count.');
			}
		} else if (
			typeof result.before !== 'string' ||
			typeof result.after !== 'string' ||
			result.after.trim().length === 0
		) {
			return tr(loc, 'Сервер вернул некорректную сводку перезапуска в предпросмотре.', 'Server returned an invalid restart summary in preview.');
		}
		return '';
	}

	async function runPreviews(event?: SubmitEvent) {
		event?.preventDefault();
		if (previewGuard || commitGuard || !canPreview) return;
		const myGen = ++reqGen;
		previewGuard = true;
		clearTimers();
		typedCount = '';
		bannerError = '';
		stopReason = null;
		const ac = new AbortController();
		previewController = ac;
		phase = 'previewing';

		const desiredReplicas = initialAction === 'scale' ? parseReplicas(replicasText) : null;
		if (initialAction === 'scale' && desiredReplicas === null) {
			previewGuard = false;
			phase = 'idle';
			bannerError = tr(
				loc,
				'Укажите целое число реплик от 0 до 2 147 483 647.',
				'Enter an integer replica count from 0 to 2,147,483,647.'
			);
			return;
		}

		for (const row of rows) {
			row.previewState = 'idle';
			row.previewError = '';
			row.previewId = null;
			row.intent = null;
			row.before = undefined;
			row.after = undefined;
			row.expiresAt = '';
			row.expiresAtMs = 0;
			row.staleReason = '';
		}

		const seenIds = new Set<string>();
		let allOk = true;
		let hitStale = false;

		try {
			for (let idx = 0; idx < rows.length; idx++) {
				if (disposed || reqGen !== myGen || ac.signal.aborted || scopeChanged) return;
				const row = rows[idx];
				const stale = staleReasonFor(row.target, items);
				if (stale) {
					row.staleReason = stale;
					row.previewState = 'stale';
					allOk = false;
					hitStale = true;
					continue;
				}
				const intent: ResourceActionIntent = {
					action: initialAction,
					resource: initialResource,
					namespace: row.target.namespace,
					name: row.target.name,
					expectedUid: row.target.uid,
					...(initialAction === 'scale' ? { replicas: desiredReplicas! } : {})
				};
				row.previewState = 'previewing';
				try {
					const result = await previewResourceAction(initialClusterId, intent, ac.signal);
					if (disposed || reqGen !== myGen || ac.signal.aborted || scopeChanged) return;
					const afterStale = staleReasonFor(row.target, items);
					if (afterStale) {
						row.staleReason = afterStale;
						row.previewState = 'stale';
						allOk = false;
						hitStale = true;
						continue;
					}
					const mismatch = validatePreviewReply(result, row, intent, seenIds);
					if (mismatch) {
						row.previewState = 'error';
						row.previewError = mismatch;
						allOk = false;
						continue;
					}
					seenIds.add(result.previewId);
					row.previewState = 'valid';
					row.previewId = result.previewId;
					row.intent = intent;
					row.before = result.before;
					row.after = result.after;
					row.expiresAt = result.expiresAt;
					row.expiresAtMs = Date.parse(result.expiresAt);
				} catch (e) {
					if (disposed || reqGen !== myGen || ac.signal.aborted) return;
					row.previewState = 'error';
					row.previewError = formatActionError(
						e,
						tr(loc, 'Не удалось получить предпросмотр.', 'Failed to generate preview.')
					);
					allOk = false;
				}
			}

			if (disposed || reqGen !== myGen || ac.signal.aborted) return;
			nowMs = Date.now();
			if (hitStale) {
				invalidateForStale();
				return;
			}
			if (allOk) {
				const minExp = Math.min(...rows.map((r) => r.expiresAtMs));
				if (minExp <= nowMs) {
					expirePreviews();
					return;
				}
				phase = 'ready';
				armExpiryTimers(minExp);
			} else {
				clearPreviewTokens();
				phase = 'idle';
				bannerError = tr(
					loc,
					'Не все предпросмотры успешны. Применение заблокировано, пока все ресурсы не пройдут проверку.',
					'Not all previews succeeded. Commit is blocked until every resource passes dry-run.'
				);
			}
		} finally {
			if (reqGen === myGen) {
				previewController = null;
				previewGuard = false;
			}
		}
	}

	async function runCommits(event?: SubmitEvent) {
		event?.preventDefault();
		if (commitGuard || previewGuard || phase !== 'ready' || !canCommit) return;

		nowMs = Date.now();
		if (scopeChanged) {
			bannerError = tr(
				loc,
				'Контекст окна изменился. Закройте диалог и запустите операцию заново.',
				'Dialog context changed. Close and reopen the operation.'
			);
			return;
		}
		if (rows.some((r) => r.previewState !== 'valid' || !r.previewId || !r.intent || r.expiresAtMs <= nowMs)) {
			expirePreviews();
			return;
		}
		if (hasStaleRemaining) {
			invalidateForStale();
			return;
		}

		commitGuard = true;
		clearTimers();
		bannerError = '';
		stopReason = null;
		phase = 'committing';

		const queue = rows.map((row, index) => ({
			index,
			previewId: row.previewId!,
			intent: row.intent!,
			expiresAtMs: row.expiresAtMs
		}));
		clearPreviewTokens();

		try {
			for (const entry of queue) {
				if (disposed) return;
				if (scopeChanged) {
					stopReason = 'scope';
					phase = 'stopped';
					bannerError = tr(
						loc,
						'Контекст окна изменился; оставшиеся ресурсы не отправлялись.',
						'Dialog context changed; remaining resources were not attempted.'
					);
					return;
				}
				const now = Date.now();
				nowMs = now;
				if (now >= entry.expiresAtMs) {
					rows[entry.index].previewState = 'expired';
					rows[entry.index].previewError = tr(
						loc,
						'Срок подтверждения истёк до отправки.',
						'Preview expired before submission.'
					);
					stopReason = 'expired';
					phase = 'stopped';
					bannerError = tr(
						loc,
						`Срок подтверждения истёк перед ${rows[entry.index].target.namespace}/${rows[entry.index].target.name}. Оставшиеся ресурсы не отправлялись.`,
						`Preview expired before ${rows[entry.index].target.namespace}/${rows[entry.index].target.name}. Remaining resources were not attempted.`
					);
					return;
				}
				const staleRow = rows.find((r) => {
					if (r.commitState === 'accepted') return false;
					return Boolean(staleReasonFor(r.target, items));
				});
				if (staleRow) {
					const reason = staleReasonFor(staleRow.target, items);
					staleRow.staleReason = reason;
					staleRow.previewState = 'stale';
					stopReason = 'stale';
					phase = 'stopped';
					bannerError = tr(
						loc,
						`Остановка: ${staleRow.target.namespace}/${staleRow.target.name} устарел (${reason}). Оставшиеся ресурсы не отправлялись.`,
						`Stopped: ${staleRow.target.namespace}/${staleRow.target.name} became stale (${reason}). Remaining resources were not attempted.`
					);
					return;
				}
				if (usedPreviewIds.has(entry.previewId)) {
					stopReason = 'failed';
					phase = 'stopped';
					bannerError = tr(
						loc,
						'Повторное использование токена подтверждения заблокировано.',
						'Duplicate preview token submission blocked.'
					);
					return;
				}
				usedPreviewIds.add(entry.previewId);

				const row = rows[entry.index];
				row.commitState = 'committing';
				attempted = true;

				try {
					const res = await commitResourceAction(initialClusterId, entry.previewId, entry.intent);
					if (disposed) return;
					if (res?.accepted !== true) {
						row.commitState = 'unknown';
						row.commitError = tr(
							loc,
							'Ответ сервера не подтвердил запись. Проверьте состояние ресурса.',
							'Server reply did not confirm acceptance. Inspect the resource state.'
						);
						stopReason = 'unknown';
						phase = 'stopped';
						bannerError = tr(
							loc,
							`Результат для ${row.target.namespace}/${row.target.name} неизвестен. Выполнение остановлено; предыдущие изменения остаются.`,
							`Outcome for ${row.target.namespace}/${row.target.name} is unknown. Execution stopped; earlier changes remain.`
						);
						return;
					}
					row.commitState = 'accepted';
				} catch (e) {
					if (disposed) return;
					const isUnknown =
						!(e instanceof ApiClientError) ||
						e.status === 0 ||
						e.status === 408 ||
						e.status >= 500 ||
						e.code === 'OUTCOME_UNKNOWN';
					if (isUnknown) {
						row.commitState = 'unknown';
						row.commitError = tr(
							loc,
							'Результат записи неизвестен. Перечитайте данные перед повторным действием.',
							'Write outcome is unknown. Reload resource state before taking another action.'
						);
						stopReason = 'unknown';
						bannerError = tr(
							loc,
							`Результат для ${row.target.namespace}/${row.target.name} неизвестен. Выполнение остановлено; предыдущие изменения остаются.`,
							`Outcome for ${row.target.namespace}/${row.target.name} is unknown. Execution stopped; earlier changes remain.`
						);
					} else {
						row.commitState = 'failed';
						row.commitError = formatActionError(
							e,
							tr(loc, 'Запрос отклонён.', 'Request rejected.')
						);
						stopReason = 'failed';
						bannerError = tr(
							loc,
							`Ошибка при применении ${row.target.namespace}/${row.target.name}. Выполнение остановлено; предыдущие изменения остаются.`,
							`Failed applying ${row.target.namespace}/${row.target.name}. Execution stopped; earlier changes remain.`
						);
					}
					phase = 'stopped';
					return;
				}
			}

			if (!disposed) {
				phase = 'done';
			}
		} finally {
			commitGuard = false;
		}
	}

	function formatValue(value: unknown): string {
		if (value === undefined || value === null) return '—';
		if (typeof value === 'string') return value === '' ? tr(loc, 'не задано', 'unset') : value;
		if (typeof value === 'number' || typeof value === 'boolean') return String(value);
		try {
			return JSON.stringify(value);
		} catch {
			return '—';
		}
	}

	function formatRowExpiry(row: TargetRow): string {
		if (!row.expiresAtMs || row.previewState !== 'valid') return '—';
		const sec = Math.max(0, Math.ceil((row.expiresAtMs - nowMs) / 1000));
		return loc === 'ru' ? `${sec} с` : `${sec}s`;
	}

	function statusBadgeLabel(row: TargetRow): string {
		if (phase === 'committing' || phase === 'stopped' || phase === 'done') {
			switch (row.commitState) {
				case 'accepted':
					return tr(loc, 'Принято', 'Accepted');
				case 'failed':
					return tr(loc, 'Ошибка', 'Failed');
				case 'unknown':
					return tr(loc, 'Неизвестно', 'Unknown');
				case 'committing':
					return tr(loc, 'Отправка…', 'Submitting…');
				default:
					return tr(loc, 'Не выполнялось', 'Not attempted');
			}
		}
		if (row.staleReason) return tr(loc, 'Устарело', 'Stale');
		switch (row.previewState) {
			case 'valid':
				return tr(loc, 'Готово', 'Ready');
			case 'previewing':
				return tr(loc, 'Проверка…', 'Validating…');
			case 'error':
				return tr(loc, 'Ошибка', 'Error');
			case 'expired':
				return tr(loc, 'Истекло', 'Expired');
			case 'stale':
				return tr(loc, 'Устарело', 'Stale');
			default:
				return tr(loc, 'Ожидание', 'Pending');
		}
	}

	function statusBadgeClass(row: TargetRow): string {
		if (phase === 'committing' || phase === 'stopped' || phase === 'done') {
			switch (row.commitState) {
				case 'accepted':
					return 'bw-badge bw-ok';
				case 'failed':
					return 'bw-badge bw-err';
				case 'unknown':
					return 'bw-badge bw-warn';
				case 'committing':
					return 'bw-badge bw-info';
				default:
					return 'bw-badge bw-muted';
			}
		}
		if (row.staleReason) return 'bw-badge bw-warn';
		switch (row.previewState) {
			case 'valid':
				return 'bw-badge bw-ok';
			case 'previewing':
				return 'bw-badge bw-info';
			case 'error':
				return 'bw-badge bw-err';
			case 'expired':
			case 'stale':
				return 'bw-badge bw-warn';
			default:
				return 'bw-badge bw-muted';
		}
	}

	function handleFormSubmit(event: SubmitEvent) {
		event.preventDefault();
		if (phase === 'ready') {
			void runCommits(event);
		} else if (phase === 'idle' || phase === 'expired') {
			void runPreviews(event);
		}
	}
</script>

<dialog
	bind:this={dialogEl}
	class="bulk-workload-dialog"
	aria-labelledby={titleId}
	aria-describedby={descId}
	oncancel={(event) => {
		event.preventDefault();
		requestClose();
	}}
>
	<div class="bw-shell">
		<header class="bw-head">
			<div class="bw-heading">
				<span class="bw-icon" aria-hidden="true">
					{#if initialAction === 'scale'}
						<Layers size={14} />
					{:else}
						<RotateCcw size={14} />
					{/if}
				</span>
				<div class="bw-titles">
					<h2 class="bw-title" id={titleId}>
						{actionLabel}: {resourcePluralLabel}
					</h2>
					<span class="bw-sub mono" id={descId}>
						{clusterLabel} · {namespacesSummary} · {rows.length}/{MAX_TARGETS}
					</span>
				</div>
			</div>
			<button
				type="button"
				class="bw-close"
				aria-label={tr(loc, 'Закрыть', 'Close')}
				disabled={!canDismiss}
				onclick={requestClose}
			>
				<X size={15} aria-hidden="true" />
			</button>
		</header>

		<form class="bw-form" onsubmit={handleFormSubmit}>
			<div class="bw-body">
				<div class="alert alert-warning bw-banner" role="note">
					<AlertTriangle size={14} aria-hidden="true" />
					<span>
						{initialAction === 'restart'
							? tr(
									loc,
									'Запросы отправляются по очереди до первой ошибки, без ожидания готовности подов. Предыдущие изменения остаются, автоповторов нет.',
									'Requests run sequentially and stop on the first error, without waiting for pod readiness. Earlier changes remain and nothing is retried automatically.'
								)
							: tr(
									loc,
									'Запросы отправляются по очереди до первой ошибки. Предыдущие изменения остаются, автоповторов нет.',
									'Requests run sequentially and stop on the first error. Earlier changes remain and nothing is retried automatically.'
								)}
					</span>
				</div>

				{#if launchError}
					<div class="alert alert-danger bw-banner" role="alert">
						<AlertTriangle size={14} aria-hidden="true" />
						<span>{launchError}</span>
					</div>
				{:else if bannerError}
					<div
						class={phase === 'expired' || stopReason === 'unknown' || stopReason === 'stale' || invalidatedByStale
							? 'alert alert-warning bw-banner'
							: 'alert alert-danger bw-banner'}
						role="alert"
					>
						<AlertTriangle size={14} aria-hidden="true" />
						<span>{bannerError}</span>
					</div>
				{/if}

				{#if phase === 'done'}
					<div class="bw-summary bw-summary-ok" role="status">
						<Check size={14} aria-hidden="true" />
						<span>
							{tr(
								loc,
								`Принято: ${acceptedCount} из ${rows.length}.`,
								`Accepted: ${acceptedCount} of ${rows.length}.`
							)}
						</span>
					</div>
				{:else if phase === 'stopped'}
					<div class="bw-summary bw-summary-warn" role="status">
						<span>
							{tr(
								loc,
								`Принято: ${acceptedCount}, ошибка: ${failedCount}, неизвестно: ${unknownCount}, не выполнялось: ${notAttemptedCount}.`,
								`Accepted: ${acceptedCount}, failed: ${failedCount}, unknown: ${unknownCount}, not attempted: ${notAttemptedCount}.`
							)}
						</span>
					</div>
				{:else if phase === 'committing'}
					<div class="bw-summary bw-summary-info" role="status">
						<RefreshCw size={13} class="spinning" aria-hidden="true" />
						<span>
							{tr(
								loc,
								`Отправка… Принято ${acceptedCount} из ${rows.length}. Не закрывайте окно до завершения.`,
								`Submitting… Accepted ${acceptedCount} of ${rows.length}. Keep this dialog open until finished.`
							)}
						</span>
					</div>
				{/if}

				{#if initialAction === 'scale' && validResource && !launchError}
					{#if showEditGuidance}
						<div class="bw-field">
							<label class="bw-label" for={replicasInputId}>
								{tr(loc, 'Желаемое число реплик', 'Desired replicas')}
							</label>
							<input
								bind:this={replicasInputEl}
								id={replicasInputId}
								name="replicas"
								type="text"
								inputmode="numeric"
								class="input mono bw-input"
								autocomplete="off"
								spellcheck="false"
								placeholder="0..2147483647"
								aria-describedby={replicasHintId}
								aria-invalid={replicasText.trim().length > 0 && parsedReplicas === null ? 'true' : undefined}
								disabled={invalidatedByStale}
								bind:value={replicasText}
								oninput={handleReplicasInput}
							/>
							<p
								id={replicasHintId}
								class="bw-hint"
								class:warn={replicasText.trim().length > 0 && parsedReplicas === null}
							>
								{replicasText.trim().length > 0 && parsedReplicas === null
									? tr(
											loc,
											'Введите целое неотрицательное число (int32: от 0 до 2 147 483 647).',
											'Enter a nonnegative integer (int32: 0 to 2,147,483,647).'
										)
									: tr(
											loc,
											'Изменение значения сбрасывает предпросмотр.',
											'Editing this value resets the preview.'
										)}
							</p>
							{#if scaleZero}
								<div class="alert alert-warning bw-banner" role="alert">
									<AlertTriangle size={14} aria-hidden="true" />
									<span>
										{tr(
											loc,
											`Будут остановлены все реплики у ${rows.length} ${ruResGen(rows.length)}.`,
											`Scaling to 0 stops all desired replicas across ${rows.length} ${rows.length === 1 ? 'resource' : 'resources'}.`
										)}
									</span>
								</div>
							{/if}
						</div>
					{:else if parsedReplicas !== null}
						<p class="bw-hint mono">
							{tr(loc, 'Желаемые реплики', 'Desired replicas')}: {parsedReplicas}
						</p>
					{/if}
				{/if}

				{#if phase === 'ready' && earliestExpiryMs > 0}
					<div class="bw-expiry" role="status">
						<Clock size={12} aria-hidden="true" />
						<span>
							{tr(
								loc,
								`Предпросмотр истекает через ${remainingSec} с.`,
								`Preview expires in ${remainingSec}s.`
							)}
						</span>
					</div>
				{/if}

				<div class="bw-table-wrap">
					<table class="bw-table">
						<thead>
							<tr>
								<th scope="col">{tr(loc, 'Ресурс', 'Resource')}</th>
								<th scope="col">{tr(loc, 'До', 'Before')}</th>
								<th scope="col">{tr(loc, 'После', 'After')}</th>
								{#if showExpiryCol}
									<th scope="col">{tr(loc, 'Срок', 'Expiry')}</th>
								{/if}
								<th scope="col">{tr(loc, 'Статус', 'Status')}</th>
							</tr>
						</thead>
						<tbody>
							{#each rows as row (row.target.key)}
								{@const liveReason = liveStaleMap.get(row.target.key) || row.staleReason}
								{@const rowError = row.commitError || row.previewError || liveReason}
								<tr>
									<td class="mono bw-target-cell">
										<div>{row.target.namespace || '—'}/{row.target.name || '—'}</div>
										{#if rowError}
											<div class="bw-row-error">{rowError}</div>
										{/if}
									</td>
									<td class="mono">{formatValue(row.before)}</td>
									<td class="mono">{formatValue(row.after)}</td>
									{#if showExpiryCol}
										<td class="mono">{formatRowExpiry(row)}</td>
									{/if}
									<td>
										<span class={statusBadgeClass(row)}>{statusBadgeLabel(row)}</span>
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>

				{#if phase === 'ready'}
					<div class="bw-field">
						<label class="bw-label" for={countInputId}>
							{tr(
								loc,
								`Введите число ресурсов (${countTarget}) для подтверждения`,
								`Type the resource count (${countTarget}) to confirm`
							)}
						</label>
						<input
							id={countInputId}
							name="typedCount"
							type="text"
							inputmode="numeric"
							class="input mono bw-input"
							autocomplete="off"
							spellcheck="false"
							placeholder={countTarget}
							aria-describedby={countHintId}
							aria-invalid={typedCount.length > 0 && !countMatches ? 'true' : undefined}
							bind:value={typedCount}
						/>
						<p id={countHintId} class="bw-hint" class:warn={typedCount.length > 0 && !countMatches}>
							{typedCount.length > 0 && !countMatches
								? tr(
										loc,
										`Введите ровно "${countTarget}" без пробелов.`,
										`Type exactly "${countTarget}" with no spaces.`
									)
								: tr(
										loc,
										'Все предпросмотры прошли проверку. Подтвердите количество для последовательного применения.',
										'All previews passed dry-run. Confirm the resource count to commit sequentially.'
									)}
						</p>
					</div>
				{/if}
			</div>

			<footer class="bw-foot">
				<button
					type="button"
					class="btn"
					disabled={!canDismiss}
					onclick={requestClose}
				>
					{phase === 'done' || phase === 'stopped'
						? tr(loc, 'Закрыть', 'Close')
						: tr(loc, 'Отмена', 'Cancel')}
				</button>

				{#if phase === 'ready'}
					<button type="button" class="btn" onclick={resetPreviews}>
						{tr(loc, 'Назад', 'Back')}
					</button>
					<button type="submit" class="btn btn-primary" disabled={!canCommit}>
						{tr(loc, `Применить (${rows.length})`, `Apply (${rows.length})`)}
					</button>
				{:else if phase === 'committing'}
					<button type="button" class="btn btn-primary" disabled>
						<RefreshCw size={12} class="spinning" aria-hidden="true" />
						<span>{tr(loc, 'Применение…', 'Applying…')}</span>
					</button>
				{:else if phase !== 'done' && phase !== 'stopped'}
					<button
						bind:this={previewBtnEl}
						type="submit"
						class="btn btn-primary"
						disabled={!canPreview}
					>
						{#if phase === 'previewing'}
							<RefreshCw size={12} class="spinning" aria-hidden="true" />
							<span>{tr(loc, 'Проверка…', 'Validating…')}</span>
						{:else}
							<span>{tr(loc, 'Предпросмотр', 'Preview')}</span>
						{/if}
					</button>
				{/if}
			</footer>
		</form>
	</div>
</dialog>

<style>
	.bulk-workload-dialog {
		width: min(760px, calc(100vw - 24px));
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
	.bulk-workload-dialog:not([open]) {
		display: none;
	}
	.bulk-workload-dialog::backdrop {
		background: rgb(0 0 0 / 55%);
	}
	.bw-shell,
	.bw-form,
	.bw-titles,
	.bw-body,
	.bw-field {
		display: flex;
		flex-direction: column;
		min-width: 0;
	}
	.bw-shell {
		max-height: calc(100dvh - 26px);
	}
	.bw-form {
		overflow: hidden;
		min-height: 0;
	}
	.bw-head,
	.bw-foot {
		display: flex;
		align-items: center;
		gap: 8px;
		background: var(--bg-sidebar);
		flex-shrink: 0;
	}
	.bw-head {
		justify-content: space-between;
		padding: 10px 12px 10px 14px;
		border-bottom: 1px solid var(--border);
	}
	.bw-foot {
		justify-content: flex-end;
		padding: 9px 14px;
		border-top: 1px solid var(--border);
		flex-wrap: wrap;
	}
	.bw-heading {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.bw-icon {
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
	.bw-title {
		margin: 0;
		font-size: 13.5px;
		font-weight: 600;
		color: var(--text-bright);
		line-height: 1.25;
	}
	.bw-sub {
		font-size: 11.5px;
		color: var(--text-muted);
		overflow-wrap: anywhere;
		line-height: 1.3;
	}
	.bw-close {
		width: 26px;
		height: 26px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border: 0;
		background: transparent;
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		cursor: pointer;
	}
	.bw-close:hover:not(:disabled) {
		background: var(--bg-hover);
		color: var(--text-bright);
	}
	.bw-body {
		padding: 12px 14px;
		gap: 10px;
		overflow-y: auto;
		min-height: 0;
	}
	.bw-banner,
	.bw-summary,
	.bw-expiry {
		display: flex;
		align-items: flex-start;
		gap: 7px;
		font-size: 12px;
		line-height: 1.4;
		margin: 0;
	}
	.bw-summary {
		padding: 7px 10px;
		border-radius: var(--radius-sm);
		border: 1px solid var(--border);
		align-items: center;
	}
	.bw-summary-ok {
		background: var(--badge-success-bg);
		color: var(--color-success);
		border-color: var(--color-success);
	}
	.bw-summary-warn {
		background: var(--badge-warning-bg);
		color: var(--color-warning);
		border-color: var(--color-warning);
	}
	.bw-summary-info {
		background: var(--badge-info-bg);
		color: var(--color-info);
		border-color: var(--border);
	}
	.bw-expiry {
		color: var(--text-muted);
		align-items: center;
		font-size: 11.5px;
	}
	.bw-field {
		gap: 4px;
	}
	.bw-label {
		font-size: 12px;
		font-weight: 500;
		color: var(--text-bright);
	}
	.bw-input {
		max-width: 240px;
	}
	.bw-hint {
		margin: 0;
		font-size: 11.5px;
		color: var(--text-muted);
	}
	.bw-hint.warn {
		color: var(--color-warning);
	}
	.bw-table-wrap {
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		overflow: auto;
	}
	.bw-table {
		width: 100%;
		border-collapse: collapse;
		font-size: 12px;
	}
	.bw-table th,
	.bw-table td {
		text-align: left;
		padding: 6px 8px;
		border-bottom: 1px solid var(--border-subtle);
		vertical-align: top;
	}
	.bw-table th {
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-weight: 500;
		white-space: nowrap;
	}
	.bw-table tbody tr:last-child td {
		border-bottom: 0;
	}
	.bw-target-cell {
		overflow-wrap: anywhere;
		min-width: 160px;
	}
	.bw-row-error {
		margin-top: 2px;
		font-family: var(--font-sans);
		font-size: 11px;
		color: var(--color-danger);
		overflow-wrap: anywhere;
	}
	.bw-badge {
		display: inline-flex;
		align-items: center;
		padding: 2px 7px;
		border-radius: var(--radius-xs);
		font-size: 11px;
		font-weight: 500;
		line-height: 1.3;
		white-space: nowrap;
	}
	.bw-ok {
		background: var(--badge-success-bg);
		color: var(--color-success);
	}
	.bw-err {
		background: var(--badge-danger-bg);
		color: var(--color-danger);
	}
	.bw-warn {
		background: var(--badge-warning-bg);
		color: var(--color-warning);
	}
	.bw-info {
		background: var(--badge-info-bg);
		color: var(--color-info);
	}
	.bw-muted {
		background: var(--bg-subtle);
		color: var(--text-muted);
	}
	button:disabled {
		opacity: 0.55;
		cursor: not-allowed;
	}
	@media (max-width: 560px) {
		.bw-body,
		.bw-foot {
			padding: 10px 12px;
		}
		.bw-input {
			max-width: 100%;
		}
	}
</style>
