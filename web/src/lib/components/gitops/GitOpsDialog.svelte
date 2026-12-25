<script module lang="ts">let nextId = 0;</script>

<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import { AlertTriangle, Check, Clock, RefreshCw, X } from '@lucide/svelte';
	import { clustersStore } from '../../stores/clusters';
	import { ApiClientError } from '../../api/client';
	import { commitGitOps, gitOpsActionLabel, previewGitOps, type GitOpsAction, type GitOpsItem } from '../../api/gitops';
	import { localeStore, tr } from '../../i18n';

	interface Props {
		clusterId: string;
		item: GitOpsItem;
		action: GitOpsAction;
		onClose: () => void;
		onDone: () => void;
	}
	type Phase = 'idle' | 'previewing' | 'ready' | 'committing' | 'expired' | 'unknown' | 'done';
	type Preview = { previewId: string; expiresAt: string; expiresAtMs: number; before: string; after: string; scopeKey: string };
	type ErrState = { kind: 'invalid-id' | 'invalid-expiry' | 'expired' | 'unknown' } | { kind: 'preview' | 'commit'; error: unknown };

	const IMPLICATIONS: Record<GitOpsAction, [string, string]> = {
		refresh: ['Запрашивает обычное обновление статуса.', 'Requests a normal status refresh.'],
		sync: ['Запрашивает выкат зафиксированной ревизии; может запускать хуки и менять ресурсы.', 'Requests a pinned revision rollout; can run hooks and change resources.'],
		reconcile: ['Запускает reconciliation сейчас и может развернуть изменения.', 'Triggers reconciliation now and may deploy changes.'],
		suspend: ['Приостанавливает работу контроллера для этого объекта.', 'Pauses reconciliation for this object.'],
		resume: ['Возобновляет работу контроллера и может развернуть изменения.', 'Restarts reconciliation and may deploy changes.']
	};
	const MAX_TIMEOUT_MS = 2_147_483_647;
	const uid = ++nextId;

	let { clusterId, item, action, onClose, onDone }: Props = $props();
	let loc = $derived($localeStore);
	let dialogEl = $state<HTMLDialogElement | null>(null);
	let previewBtnEl = $state<HTMLButtonElement | null>(null);
	let inputEl = $state<HTMLInputElement | null>(null);
	let cancelBtnEl = $state<HTMLButtonElement | null>(null);
	let phase = $state<Phase>('idle');
	let preview = $state<Preview | null>(null);
	let typedName = $state('');
	let remainingSec = $state(0);
	let errorState = $state<ErrState | null>(null);

	let controller: AbortController | null = null;
	let expiryTimer: ReturnType<typeof setTimeout> | null = null;
	let tickTimer: ReturnType<typeof setInterval> | null = null;
	let reqGen = 0;
	let destroyed = false;
	let closeNotified = false;
	let commitGuard = false;

	let actionAvailable = $derived(Array.isArray(item.actions) && item.actions.includes(action));
	let scopeKey = $derived(JSON.stringify([clusterId, action, item.group, item.version, item.resource, item.kind, item.provider, item.namespace, item.name, item.uid, item.resourceVersion, item.suspended, actionAvailable]));
	let clusterLabel = $derived.by(() => {
		const c = $clustersStore.find((x) => x.id === clusterId);
		return c?.displayName || c?.context || clusterId;
	});
	let actionLabel = $derived(gitOpsActionLabel(action, loc));
	let nameMatches = $derived(typedName === item.name);
	let canPreview = $derived(actionAvailable && (phase === 'idle' || phase === 'ready' || phase === 'expired'));
	let canConfirm = $derived(actionAvailable && phase === 'ready' && preview !== null && preview.scopeKey === scopeKey && nameMatches);
	let isBusy = $derived(phase === 'previewing' || phase === 'committing');
	let canDismiss = $derived(phase !== 'committing');
	let dryRunLabel = $derived(phase === 'previewing' ? tr(loc, 'Dry run…', 'Running…') : phase === 'ready' ? tr(loc, 'Повторить dry run', 'Re-run dry run') : phase === 'expired' ? tr(loc, 'Новый dry run', 'New dry run') : tr(loc, 'Запустить dry run', 'Run dry run'));
	let errorText = $derived.by(() => {
		if (!errorState) return null;
		if (errorState.kind === 'invalid-id') return tr(loc, 'Сервер не вернул previewId. Запустите dry run снова.', 'Server did not return a preview ID. Run dry run again.');
		if (errorState.kind === 'invalid-expiry') return tr(loc, 'Некорректный срок действия предпросмотра.', 'Invalid preview expiration time.');
		if (errorState.kind === 'expired') return tr(loc, 'Предпросмотр истёк. Запустите dry run снова.', 'Preview expired. Run dry run again.');
		if (errorState.kind === 'unknown') return tr(loc, 'Не удалось подтвердить результат. Операция могла уже выполниться — обновите список перед повтором.', 'Could not confirm the outcome. The action may have already run — refresh the list before retrying.');
		const err = 'error' in errorState ? errorState.error : undefined;
		if (err instanceof ApiClientError) {
			if (err.status === 410 || /EXPIRED/i.test(err.code)) return tr(loc, 'Предпросмотр истёк. Запустите dry run снова.', 'Preview expired. Run dry run again.');
			if (err.status === 409 || err.code === 'RESOURCE_CHANGED') return tr(loc, 'Объект изменился в кластере. Обновите данные и повторите dry run.', 'Object changed in the cluster. Refresh and run dry run again.');
			if (err.status === 403 || err.code === 'FORBIDDEN') return tr(loc, 'Недостаточно прав для выполнения операции.', 'Insufficient permissions for this operation.');
			if (err.message) return err.message;
		}
		return err instanceof Error && err.message ? err.message : tr(loc, 'Не удалось выполнить запрос.', 'Request failed.');
	});

	const fmtRemaining = (sec: number) => { const s = Math.max(0, Math.floor(sec)); return s >= 60 ? `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}` : loc === 'en' ? `${s}s` : `${s} с`; };
	const fmtTime = (iso: string) => { const ts = Date.parse(iso); return Number.isFinite(ts) ? new Date(ts).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : iso; };
	const isExpiredErr = (err: unknown) => err instanceof ApiClientError && (err.status === 410 || /EXPIRED/i.test(err.code));
	const isUnknownCommitErr = (err: unknown) => !(err instanceof ApiClientError) || err.status === 0 || err.status === 408 || err.status >= 500 || /UNKNOWN/i.test(err.code);
	function ensureOpen() { if (!destroyed && !closeNotified && dialogEl?.isConnected && !dialogEl.open) try { dialogEl.showModal(); } catch { /* wait for settle */ } }
	function clearTimers() { if (expiryTimer !== null) clearTimeout(expiryTimer); if (tickTimer !== null) clearInterval(tickTimer); expiryTimer = null; tickTimer = null; }
	function clearPreview() { clearTimers(); preview = null; typedName = ''; remainingSec = 0; }
	function abortActive() { const c = controller; controller = null; c?.abort(); }
	function expire() { clearPreview(); phase = 'expired'; errorState = { kind: 'expired' }; }
	function checkExpiry(): boolean {
		if (phase !== 'ready' || !preview) return false;
		const left = preview.expiresAtMs - Date.now();
		if (left <= 0) { expire(); return true; }
		remainingSec = Math.max(0, Math.ceil(left / 1000));
		return false;
	}
	function startTimers(expiresAtMs: number) {
		clearTimers();
		const left = expiresAtMs - Date.now();
		if (left <= 0) { expire(); return; }
		remainingSec = Math.max(0, Math.ceil(left / 1000));
		expiryTimer = setTimeout(() => { if (!destroyed) checkExpiry(); }, Math.min(left, MAX_TIMEOUT_MS));
		tickTimer = setInterval(() => { if (!destroyed) checkExpiry(); }, 1000);
	}
	function resetState() { reqGen++; commitGuard = false; abortActive(); clearPreview(); errorState = null; phase = 'idle'; }
	async function focusEl(el: HTMLElement | null) { await tick(); if (!destroyed && phase !== 'committing') el?.focus({ preventScroll: true }); }

	let lastScope = untrack(() => scopeKey);
	$effect(() => { const next = scopeKey; if (next === lastScope) return; lastScope = next; untrack(resetState); });

	async function runPreview() {
		if (destroyed || !canPreview) return;
		const gen = ++reqGen, key = scopeKey, cId = clusterId, curItem = item, curAct = action;
		abortActive(); clearPreview(); errorState = null; phase = 'previewing';
		const ctrl = new AbortController(); controller = ctrl;
		try {
			const res = await previewGitOps(cId, curItem, curAct, ctrl.signal);
			if (destroyed || gen !== reqGen || key !== scopeKey || ctrl.signal.aborted) return;
			const previewId = typeof res?.previewId === 'string' ? res.previewId.trim() : '';
			const expiresAt = typeof res?.expiresAt === 'string' ? res.expiresAt : '';
			const expiresAtMs = Date.parse(expiresAt);
			if (!previewId) { phase = 'idle'; errorState = { kind: 'invalid-id' }; void focusEl(previewBtnEl); return; }
			if (!Number.isFinite(expiresAtMs)) { phase = 'idle'; errorState = { kind: 'invalid-expiry' }; void focusEl(previewBtnEl); return; }
			if (expiresAtMs <= Date.now()) { expire(); void focusEl(previewBtnEl); return; }
			preview = { previewId, expiresAt, expiresAtMs, scopeKey: key, before: typeof res.before === 'string' ? res.before : '', after: typeof res.after === 'string' ? res.after : '' };
			phase = 'ready'; startTimers(expiresAtMs);
			await tick();
			if (!destroyed && gen === reqGen && phase === 'ready') inputEl?.focus({ preventScroll: true });
		} catch (err) {
			if (destroyed || gen !== reqGen || key !== scopeKey || ctrl.signal.aborted || (err as { name?: string })?.name === 'AbortError') return;
			clearPreview();
			if (isExpiredErr(err)) expire();
			else { phase = 'idle'; errorState = { kind: 'preview', error: err }; }
			void focusEl(previewBtnEl);
		} finally { if (controller === ctrl) controller = null; }
	}

	async function confirmAction() {
		if (destroyed || commitGuard || !canConfirm || !preview) return;
		if (checkExpiry()) { void focusEl(previewBtnEl); return; }
		commitGuard = true;
		const gen = ++reqGen, key = scopeKey, cId = clusterId, curItem = item, curAct = action, pvId = preview.previewId, name = typedName;
		abortActive(); clearTimers(); errorState = null; phase = 'committing';
		const ctrl = new AbortController(); controller = ctrl;
		try {
			await commitGitOps(cId, curItem, curAct, pvId, name, ctrl.signal);
			if (destroyed || gen !== reqGen || key !== scopeKey || ctrl.signal.aborted) return;
			clearPreview(); phase = 'done'; onDone();
		} catch (err) {
			if (destroyed || gen !== reqGen || key !== scopeKey || ctrl.signal.aborted) return;
			clearPreview();
			if (isExpiredErr(err)) { expire(); ensureOpen(); void focusEl(previewBtnEl); }
			else if (isUnknownCommitErr(err)) { phase = 'unknown'; errorState = { kind: 'unknown' }; ensureOpen(); void focusEl(cancelBtnEl); }
			else { phase = 'idle'; errorState = { kind: 'commit', error: err }; ensureOpen(); void focusEl(previewBtnEl); }
		} finally {
			if (gen === reqGen) commitGuard = false;
			if (controller === ctrl) controller = null;
		}
	}

	function notifyClose() { if (!destroyed && !closeNotified) { closeNotified = true; onClose(); } }
	function requestClose() { if (!canDismiss) return; reqGen++; abortActive(); clearTimers(); if (dialogEl?.open) dialogEl.close(); notifyClose(); }
	function handleClose() { if (!destroyed && phase === 'committing') { ensureOpen(); return; } reqGen++; abortActive(); clearTimers(); notifyClose(); }

	onMount(() => {
		if (dialogEl && !dialogEl.open) dialogEl.showModal();
		const onVis = () => { if (document.visibilityState === 'visible') checkExpiry(); };
		document.addEventListener('visibilitychange', onVis);
		void tick().then(() => { if (!destroyed) (previewBtnEl && !previewBtnEl.disabled ? previewBtnEl : cancelBtnEl)?.focus({ preventScroll: true }); });
		return () => { destroyed = true; document.removeEventListener('visibilitychange', onVis); reqGen++; abortActive(); clearTimers(); if (dialogEl?.open) dialogEl.close(); };
	});
	onDestroy(() => { destroyed = true; reqGen++; abortActive(); clearPreview(); });
</script>

<dialog bind:this={dialogEl} class="gitops-dialog" aria-modal="true" aria-labelledby={`gitops-title-${uid}`} aria-describedby={`gitops-desc-${uid}`} oncancel={(e) => { e.preventDefault(); requestClose(); }} onclose={handleClose}>
	<div class="gitops-shell">
		<header class="gitops-head">
			<div class="gitops-titles"><h2 id={`gitops-title-${uid}`} class="gitops-title">{actionLabel}</h2><span class="gitops-sub mono">{item.provider} · {item.kind} · {item.name}</span></div>
			<button type="button" class="gitops-close" aria-label={tr(loc, 'Закрыть', 'Close')} disabled={!canDismiss} onclick={requestClose}><X size={15} aria-hidden="true" /></button>
		</header>
		<div class="gitops-body">
			<p id={`gitops-desc-${uid}`} class="gitops-note">{tr(loc, IMPLICATIONS[action][0], IMPLICATIONS[action][1])}</p>
			<dl class="gitops-meta">
				<div><dt>{tr(loc, 'Кластер', 'Cluster')}</dt><dd title={clusterId}>{clusterLabel}</dd></div>
				<div><dt>Namespace</dt><dd class="mono">{item.namespace || '—'}</dd></div>
				<div><dt>{tr(loc, 'Тип', 'Kind')}</dt><dd>{item.kind}</dd></div>
				<div><dt>{tr(loc, 'Объект', 'Object')}</dt><dd class="mono">{item.name}</dd></div>
			</dl>
			{#if !actionAvailable}
				<div class="alert alert-warning gitops-banner" role="alert"><AlertTriangle size={14} aria-hidden="true" /><span>{tr(loc, 'Действие недоступно для этого объекта.', 'This action is unavailable for this object.')}</span></div>
			{/if}
			<section class="gitops-sec" aria-label={tr(loc, 'Предпросмотр dry run', 'Dry run preview')}>
				<div class="gitops-sec-head"><span class="gitops-sec-title">{tr(loc, '1. Dry run', '1. Dry run')}</span><button bind:this={previewBtnEl} type="button" class={phase === 'ready' ? 'btn btn-sm' : 'btn btn-sm btn-primary'} disabled={!canPreview} onclick={() => void runPreview()}><RefreshCw size={12} class={phase === 'previewing' ? 'spinning' : ''} aria-hidden="true" /><span>{dryRunLabel}</span></button></div>
				<p class="gitops-caveat">{tr(loc, 'Dry run проверяет только патч Kubernetes, не результат контроллера.', 'Dry run validates the Kubernetes patch only, not controller outcomes.')}</p>
				{#if phase === 'previewing'}
					<div class="alert alert-info gitops-banner" role="status" aria-live="polite">{tr(loc, 'Выполняется dry run…', 'Running dry run…')}</div>
				{:else if phase === 'ready' && preview}
					<div class="gitops-ready" role="status" aria-live="polite"><Check size={13} aria-hidden="true" /><span>{tr(loc, 'Dry run завершён.', 'Dry run ready.')}</span><span class="gitops-expiry tabular-num"><Clock size={12} aria-hidden="true" />{fmtRemaining(remainingSec)} (<time datetime={preview.expiresAt}>{fmtTime(preview.expiresAt)}</time>)</span></div>
				{:else if phase === 'done'}
					<div class="gitops-ready" role="status" aria-live="polite"><Check size={13} aria-hidden="true" /><span>{tr(loc, 'Операция выполнена:', 'Action completed:')} {actionLabel}</span></div>
				{/if}
				{#if errorText}
					<div class={phase === 'expired' || phase === 'unknown' ? 'alert alert-warning gitops-banner' : 'alert alert-danger gitops-banner'} role="alert"><AlertTriangle size={14} aria-hidden="true" /><span>{errorText}</span></div>
				{/if}
				{#if preview && (phase === 'ready' || phase === 'committing')}
					<div class="gitops-diff"><div class="gitops-excerpt"><span>{tr(loc, 'До', 'Before')}</span><pre class="mono">{preview.before || '—'}</pre></div><div class="gitops-excerpt"><span>{tr(loc, 'После', 'After')}</span><pre class="mono">{preview.after || '—'}</pre></div></div>
				{/if}
			</section>
			{#if phase === 'ready' || phase === 'committing'}
				<section class="gitops-sec" aria-label={tr(loc, 'Подтверждение имени', 'Confirm object name')}>
					<label class="gitops-label" for={`gitops-name-${uid}`}>{tr(loc, '2. Введите имя объекта', '2. Type exact name')}: <code class="mono">{item.name}</code></label>
					<input bind:this={inputEl} id={`gitops-name-${uid}`} type="text" class="input mono gitops-input" autocomplete="off" autocapitalize="off" spellcheck="false" placeholder={item.name} aria-describedby={`gitops-hint-${uid}`} aria-invalid={typedName.length > 0 && !nameMatches ? 'true' : undefined} disabled={phase !== 'ready'} bind:value={typedName} onkeydown={(e) => { if (e.key === 'Enter') e.preventDefault(); }} />
					<p id={`gitops-hint-${uid}`} class="gitops-hint" class:warn={typedName.length > 0 && !nameMatches}>{typedName.length > 0 && !nameMatches ? tr(loc, 'Имя не совпадает: проверьте регистр и пробелы.', 'Name does not match — check case and spaces.') : tr(loc, 'Проверьте кластер и namespace.', 'Check cluster and namespace.')}</p>
				</section>
			{/if}
		</div>
		<footer class="gitops-foot">
			<button bind:this={cancelBtnEl} type="button" class="btn" disabled={!canDismiss} onclick={requestClose}>{phase === 'done' || phase === 'unknown' ? tr(loc, 'Закрыть', 'Close') : tr(loc, 'Отмена', 'Cancel')}</button>
			{#if phase !== 'done' && phase !== 'unknown'}
				<button type="button" class="btn btn-primary" disabled={!canConfirm || isBusy} onclick={() => void confirmAction()}>{#if phase === 'committing'}<RefreshCw size={12} class="spinning" aria-hidden="true" />{/if}<span>{phase === 'committing' ? tr(loc, 'Отправка…', 'Applying…') : actionLabel}</span></button>
			{/if}
		</footer>
	</div>
</dialog>

<style>
	.gitops-dialog { width: min(500px, calc(100vw - 24px)); max-height: calc(100dvh - 24px); margin: auto; padding: 0; border: 1px solid var(--border); border-radius: var(--radius-md); background: var(--bg-card); color: var(--text); box-shadow: var(--shadow-popover); overflow: hidden; }
	.gitops-dialog::backdrop { background: rgb(0 0 0 / 50%); }
	.gitops-shell, .gitops-titles, .gitops-body, .gitops-meta, .gitops-sec, .gitops-excerpt { display: flex; flex-direction: column; min-width: 0; }
	.gitops-shell { max-height: calc(100dvh - 26px); } .gitops-body { padding: 12px 14px; gap: 10px; overflow-y: auto; min-height: 0; }
	.gitops-head, .gitops-foot { display: flex; align-items: center; gap: 8px; background: var(--bg-sidebar); flex-shrink: 0; }
	.gitops-head { justify-content: space-between; padding: 10px 12px 10px 14px; border-bottom: 1px solid var(--border); } .gitops-foot { justify-content: flex-end; padding: 9px 14px; border-top: 1px solid var(--border); flex-wrap: wrap; }
	.gitops-title { font-size: 13.5px; font-weight: 600; color: var(--text-bright); line-height: 1.25; } .gitops-sub { font-size: 11.5px; color: var(--text-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.gitops-close { width: 26px; height: 26px; display: inline-flex; align-items: center; justify-content: center; border-radius: var(--radius-sm); color: var(--text-muted); cursor: pointer; flex-shrink: 0; }
	.gitops-close:hover:not(:disabled) { background: var(--bg-hover); color: var(--text-bright); } .gitops-close:disabled, .gitops-input:disabled { opacity: 0.5; cursor: not-allowed; }
	.gitops-note { font-size: 12px; line-height: 1.4; padding: 7px 9px; border: 1px solid var(--border-subtle); border-left: 2px solid var(--accent); border-radius: var(--radius-sm); background: var(--bg-subtle); }
	.gitops-meta { border-top: 1px solid var(--border-subtle); } .gitops-meta > div { display: grid; grid-template-columns: 88px minmax(0, 1fr); gap: 8px; padding: 5px 0; border-bottom: 1px solid var(--border-subtle); font-size: 12px; align-items: baseline; }
	.gitops-meta dt, .gitops-caveat, .gitops-hint, .gitops-excerpt > span { color: var(--text-muted); } .gitops-meta dd { color: var(--text-bright); overflow-wrap: anywhere; min-width: 0; }
	.mono { font-family: var(--font-mono); font-size: 11.5px; } .gitops-sec { gap: 7px; padding-top: 10px; border-top: 1px solid var(--border); }
	.gitops-sec-head, .gitops-ready { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 8px; } .gitops-sec-head { justify-content: space-between; }
	.gitops-sec-title, .gitops-label { font-size: 12px; font-weight: 600; color: var(--text-bright); overflow-wrap: anywhere; } .gitops-label { font-weight: 500; }
	.gitops-caveat, .gitops-hint { font-size: 11.5px; line-height: 1.35; } .gitops-hint.warn { color: var(--status-warn); }
	.gitops-banner { display: flex; align-items: flex-start; gap: 7px; padding: 7px 9px; line-height: 1.35; overflow-wrap: anywhere; } .gitops-banner :global(svg) { flex-shrink: 0; margin-top: 1px; }
	.gitops-ready { padding: 6px 9px; border: 1px solid var(--status-running); border-radius: var(--radius-sm); background: var(--badge-success-bg); color: var(--status-running); font-size: 12px; }
	.gitops-expiry { display: inline-flex; align-items: center; gap: 4px; margin-left: auto; color: var(--text); font-size: 11.5px; }
	.gitops-diff { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; } .gitops-excerpt { gap: 3px; } .gitops-excerpt > span { font-size: 11px; font-weight: 500; }
	.gitops-excerpt pre { margin: 0; padding: 6px 8px; max-height: 132px; overflow: auto; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--bg-subtle); color: var(--text-bright); white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.35; user-select: text; }
	.gitops-label code { padding: 1px 4px; border: 1px solid var(--border); border-radius: var(--radius-xs); background: var(--bg-subtle); } .gitops-input { width: 100%; min-width: 0; }
	@media (max-width: 560px) {
		.gitops-dialog { width: calc(100vw - 16px); max-height: calc(100dvh - 16px); } .gitops-shell { max-height: calc(100dvh - 18px); }
		.gitops-meta > div, .gitops-diff { grid-template-columns: minmax(0, 1fr); gap: 2px; } .gitops-expiry { margin-left: 0; }
		.gitops-foot .btn { flex: 1 1 auto; min-height: 38px; } .gitops-close { width: 34px; height: 34px; }
	}
</style>
