<script lang="ts">
	import { onMount, tick } from 'svelte';
	import {
		AlertTriangle,
		Bell,
		CheckCheck,
		Info,
		RefreshCw,
		RotateCw,
		Trash2,
		X
	} from '@lucide/svelte';
	import { getClusterHealth } from '../../api/clusterHealth';
	import { localeStore, tr } from '../../i18n';
	import {
		createNotificationController,
		formatHealthError,
		formatNotificationKindLabel,
		formatNotificationTarget,
		formatResourceLabel,
		formatSourceStatusLabel,
		type HealthNotification,
		type NotificationCenterController,
		type NotificationCenterViewState
	} from './notificationCenter';

	interface Props {
		clusterId: string;
	}

	let { clusterId }: Props = $props();
	let loc = $derived($localeStore);

	let open = $state(false);
	let rootEl = $state<HTMLDivElement | null>(null);
	let triggerBtn = $state<HTMLButtonElement | null>(null);
	let toggleBtn = $state<HTMLButtonElement | null>(null);

	let controller: NotificationCenterController | null = null;
	let viewState = $state<NotificationCenterViewState>({
		clusterId: '',
		enabled: false,
		checking: false,
		pausedByVisibility: false,
		hasBaseline: false,
		items: [],
		unreadCount: 0,
		lastCheckAt: null,
		lastAsOf: 0,
		lastSources: null,
		partialSources: [],
		lastErrorCode: null
	});

	let panelId = $derived(`notif-popover-${clusterId.replace(/[^a-zA-Z0-9_-]/g, '_') || 'active'}`);

	$effect(() => {
		const cid = clusterId;
		if (!cid) {
			viewState = {
				clusterId: '',
				enabled: false,
				checking: false,
				pausedByVisibility: false,
				hasBaseline: false,
				items: [],
				unreadCount: 0,
				lastCheckAt: null,
				lastAsOf: 0,
				lastSources: null,
				partialSources: [],
				lastErrorCode: null
			};
			return;
		}

		const nextController = createNotificationController(cid, {
			fetcher: (id, signal) => getClusterHealth(id, signal)
		});
		controller = nextController;
		const unsubscribe = nextController.state.subscribe((snapshot) => {
			viewState = snapshot;
		});
		nextController.start();

		return () => {
			unsubscribe();
			nextController.destroy();
			if (controller === nextController) {
				controller = null;
			}
			open = false;
		};
	});

	function formatTime(ms: number | null): string {
		if (!ms || !Number.isFinite(ms)) return '—';
		try {
			return new Date(ms).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit'
			});
		} catch {
			return '—';
		}
	}

	function isoTime(ms: number): string | undefined {
		if (!ms || !Number.isFinite(ms)) return undefined;
		try {
			return new Date(ms).toISOString();
		} catch {
			return undefined;
		}
	}

	function formatBadgeCount(count: number): string {
		return count > 99 ? '99+' : String(count);
	}

	function severityLabel(item: HealthNotification): string {
		if (item.severity === 'critical') return tr(loc, 'Критично', 'Critical');
		if (item.severity === 'warning') return tr(loc, 'Предупреждение', 'Warning');
		return tr(loc, 'Инфо', 'Info');
	}

	async function togglePopover() {
		if (open) {
			closePopover(true);
			return;
		}
		open = true;
		await tick();
		toggleBtn?.focus();
	}

	function closePopover(restoreFocus = false) {
		if (!open) return;
		open = false;
		if (restoreFocus) {
			triggerBtn?.focus();
		}
	}

	function handleToggleEnabled() {
		controller?.setEnabled(!viewState.enabled);
	}

	function handleCheckNow() {
		void controller?.checkNow();
	}

	function handleMarkAllRead() {
		controller?.markAllRead();
	}

	function handleClear() {
		controller?.clearItems();
	}

	function handleItemClick(id: string) {
		controller?.markRead(id);
		open = false;
	}

	function handleKeydown(event: KeyboardEvent) {
		if (!open) return;
		if (event.key === 'Escape') {
			event.preventDefault();
			event.stopPropagation();
			closePopover(true);
		}
	}

	function handlePointerDown(event: PointerEvent) {
		if (!open) return;
		const target = event.target as Node | null;
		if (target && rootEl && !rootEl.contains(target)) {
			closePopover(false);
		}
	}

	onMount(() => {
		window.addEventListener('keydown', handleKeydown);
		document.addEventListener('pointerdown', handlePointerDown);
		return () => {
			window.removeEventListener('keydown', handleKeydown);
			document.removeEventListener('pointerdown', handlePointerDown);
		};
	});

	let triggerAriaLabel = $derived.by(() => {
		const base = tr(loc, 'Уведомления о состоянии кластера', 'Cluster health notifications');
		if (!viewState.enabled) {
			return `${base} (${tr(loc, 'выключено', 'disabled')})`;
		}
		if (viewState.unreadCount > 0) {
			return `${base}: ${viewState.unreadCount} ${tr(loc, 'непрочитанных', 'unread')}`;
		}
		return base;
	});
</script>

<div class="notif-root" bind:this={rootEl}>
	<button
		bind:this={triggerBtn}
		type="button"
		class="hdr-btn hdr-btn-quiet notif-bell-btn"
		class:is-enabled={viewState.enabled}
		class:has-unread={viewState.unreadCount > 0}
		aria-haspopup="dialog"
		aria-expanded={open}
		aria-controls={open ? panelId : undefined}
		aria-label={triggerAriaLabel}
		title={triggerAriaLabel}
		onclick={togglePopover}
	>
		<Bell size={14} aria-hidden="true" />
		{#if viewState.unreadCount > 0}
			<span class="notif-badge tabular-num" aria-hidden="true">
				{formatBadgeCount(viewState.unreadCount)}
			</span>
		{/if}
	</button>

	{#if open}
		<div
			id={panelId}
			class="notif-popover"
			role="dialog"
			aria-modal="false"
			aria-label={tr(loc, 'Центр уведомлений', 'Notification center')}
		>
			<div class="notif-header">
				<div class="notif-title-group">
					<h2 class="notif-title">{tr(loc, 'Уведомления', 'Notifications')}</h2>
					{#if viewState.unreadCount > 0}
						<span class="notif-unread-pill tabular-num">
							{viewState.unreadCount} {tr(loc, 'нов.', 'unread')}
						</span>
					{/if}
				</div>
				<button
					type="button"
					class="notif-icon-btn"
					aria-label={tr(loc, 'Закрыть уведомления', 'Close notifications')}
					onclick={() => closePopover(true)}
				>
					<X size={14} aria-hidden="true" />
				</button>
			</div>

			<div class="notif-controls">
				<div class="notif-switch-row">
					<span class="notif-switch-label" id={`${panelId}-switch-label`}>
						{tr(loc, 'Отслеживать изменения кластера', 'Monitor cluster health changes')}
					</span>
					<button
						bind:this={toggleBtn}
						type="button"
						role="switch"
						aria-checked={viewState.enabled}
						aria-labelledby={`${panelId}-switch-label`}
						class="notif-switch"
						class:is-on={viewState.enabled}
						onclick={handleToggleEnabled}
					>
						<span class="notif-switch-thumb" aria-hidden="true"></span>
					</button>
				</div>
				<p class="notif-privacy-note">
					{tr(
						loc,
						'Только локально в этой вкладке (без запросов разрешений браузера). Сохраняется только флаг включения; список не пишется в хранилище.',
						'In-app only (no browser permission prompts). Only the enabled preference is saved locally; alert items stay in memory only.'
					)}
				</p>

				{#if viewState.enabled}
					<div class="notif-status-row" aria-live="polite">
						<span class="notif-status-text">
							{#if viewState.pausedByVisibility}
								{tr(loc, 'Пауза: вкладка скрыта', 'Paused while tab is hidden')}
							{:else if viewState.checking}
								{tr(loc, 'Проверка состояния…', 'Checking health…')}
							{:else if viewState.lastCheckAt}
								{tr(loc, 'Проверено в', 'Last check')}
								<span class="tabular-num">{formatTime(viewState.lastCheckAt)}</span>
							{:else}
								{tr(loc, 'Ожидание первой проверки', 'Waiting for baseline check')}
							{/if}
						</span>
						<button
							type="button"
							class="notif-text-btn"
							disabled={viewState.checking || viewState.pausedByVisibility}
							onclick={handleCheckNow}
						>
							<RefreshCw size={12} class={viewState.checking ? 'notif-spin' : ''} aria-hidden="true" />
							<span>{tr(loc, 'Проверить', 'Check now')}</span>
						</button>
					</div>
				{/if}
			</div>

			{#if viewState.lastErrorCode}
				<div class="notif-banner notif-banner-error" role="alert">
					<AlertTriangle size={13} aria-hidden="true" />
					<span>{formatHealthError(viewState.lastErrorCode, loc)}</span>
				</div>
			{/if}

			{#if viewState.partialSources.length > 0}
				<div class="notif-banner notif-banner-warn" role="status">
					<Info size={13} aria-hidden="true" />
					<div class="notif-banner-body">
						<strong>{tr(loc, 'Частичная сводка', 'Partial snapshot')}</strong>
						<span class="notif-partial-list">
							{viewState.partialSources
								.map((s) => `${formatResourceLabel(s.resource, loc)}: ${formatSourceStatusLabel(s.status, loc)}`)
								.join(', ')}
						</span>
						<span>
							{tr(
								loc,
								'Недоступные источники не означают исчезновение проблем.',
								'Unavailable sources do not mean issues are gone.'
							)}
						</span>
					</div>
				</div>
			{/if}

			{#if viewState.items.length > 0}
				<div class="notif-actions-bar">
					<button
						type="button"
						class="notif-text-btn"
						disabled={viewState.unreadCount === 0}
						onclick={handleMarkAllRead}
					>
						<CheckCheck size={12} aria-hidden="true" />
						<span>{tr(loc, 'Прочитать все', 'Mark all read')}</span>
					</button>
					<button type="button" class="notif-text-btn" onclick={handleClear}>
						<Trash2 size={12} aria-hidden="true" />
						<span>{tr(loc, 'Очистить', 'Clear')}</span>
					</button>
				</div>

				<ul class="notif-list" aria-label={tr(loc, 'Список уведомлений', 'Recent notifications')}>
					{#each viewState.items as item (item.id)}
						<li class="notif-item" class:is-unread={!item.read}>
							<a
								href={item.href}
								class="notif-item-link"
								onclick={() => handleItemClick(item.id)}
							>
								<span class="notif-item-icon sev-{item.severity}" aria-hidden="true">
									{#if item.kind === 'recovery'}
										<Info size={13} />
									{:else if item.kind === 'restart'}
										<RotateCw size={13} />
									{:else}
										<AlertTriangle size={13} />
									{/if}
								</span>
								<div class="notif-item-body">
									<div class="notif-item-top">
										<span class="notif-item-kind">{formatNotificationKindLabel(item.kind, loc)}</span>
										<span class="notif-sev-tag sev-{item.severity}">{severityLabel(item)}</span>
										{#if !item.read}
											<span class="notif-unread-dot" aria-label={tr(loc, 'Непрочитано', 'Unread')}></span>
										{/if}
									</div>
									<div class="notif-item-target mono">{formatNotificationTarget(item)}</div>
									{#if item.kind === 'recovery'}
										<div class="notif-item-note">
											{tr(
												loc,
												'Объект мог исчезнуть или сменить причину.',
												'Object may have disappeared or changed reason.'
											)}
										</div>
									{/if}
									<div class="notif-item-meta">
										<span class="notif-item-reason mono">
											{#if item.kind === 'restart' && item.previousCount !== undefined && item.count !== undefined}
												{tr(loc, 'Рестарты', 'Restarts')}: {item.previousCount} → {item.count}
											{:else}
												{item.reason}
											{/if}
										</span>
										<time class="notif-item-time tabular-num" datetime={isoTime(item.timestamp)}>
											{formatTime(item.timestamp)}
										</time>
									</div>
								</div>
							</a>
						</li>
					{/each}
				</ul>
			{:else}
				<p class="notif-empty" role="status">
					{#if !viewState.enabled}
						{tr(
							loc,
							'Уведомления выключены. Включите переключатель выше для опроса раз в 60 с.',
							'Notifications are off. Enable the toggle above to poll every 60s.'
						)}
					{:else if !viewState.hasBaseline}
						{tr(
							loc,
							'Первый успешный снимок задаст базовое состояние без массовых уведомлений.',
							'The first successful snapshot sets the baseline without flooding.'
						)}
					{:else}
						{tr(
							loc,
							'Новых проблем, сбоев развёртывания или роста рестартов не зафиксировано.',
							'No new issues, deployment failures, or restart increases detected.'
						)}
					{/if}
				</p>
			{/if}
		</div>
	{/if}
</div>

<style>
	.notif-root {
		position: relative;
		display: inline-flex;
		align-items: center;
		flex-shrink: 0;
	}

	.notif-bell-btn {
		position: relative;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		min-width: 28px;
		height: 28px;
		padding: 0 6px;
		gap: 4px;
		color: var(--text-muted);
	}

	.notif-bell-btn.is-enabled {
		color: var(--text-bright);
	}

	.notif-bell-btn.has-unread {
		color: var(--status-warn);
	}

	.notif-badge {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		min-width: 16px;
		height: 16px;
		padding: 0 4px;
		border-radius: 999px;
		background: var(--status-error);
		color: var(--danger-fg);
		font-size: 10px;
		font-weight: 700;
		line-height: 1;
	}

	.notif-popover {
		position: absolute;
		top: calc(100% + 6px);
		right: 0;
		z-index: 60;
		width: min(360px, calc(100vw - 16px));
		max-height: min(520px, calc(100vh - 72px));
		display: flex;
		flex-direction: column;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		box-shadow: var(--shadow-popover);
		color: var(--text);
		overflow: hidden;
	}

	.notif-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 8px 10px;
		border-bottom: 1px solid var(--border-subtle);
		background: var(--bg-subtle);
	}

	.notif-title-group {
		display: flex;
		align-items: center;
		gap: 6px;
		min-width: 0;
	}

	.notif-title {
		margin: 0;
		font-size: 12.5px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.notif-unread-pill {
		padding: 1px 6px;
		border-radius: var(--radius-xs);
		background: var(--badge-warning-bg);
		color: var(--status-warn);
		font-size: 10.5px;
		font-weight: 600;
	}

	.notif-icon-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 24px;
		height: 24px;
		padding: 0;
		border: 0;
		border-radius: var(--radius-xs);
		background: transparent;
		color: var(--text-muted);
		cursor: pointer;
	}

	.notif-icon-btn:hover {
		background: var(--bg-hover);
		color: var(--text-bright);
	}

	.notif-icon-btn:focus-visible,
	.notif-switch:focus-visible,
	.notif-text-btn:focus-visible,
	.notif-item-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
	}

	.notif-controls {
		display: flex;
		flex-direction: column;
		gap: 6px;
		padding: 8px 10px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.notif-switch-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
	}

	.notif-switch-label {
		font-size: 12px;
		font-weight: 500;
		color: var(--text-bright);
	}

	.notif-switch {
		position: relative;
		flex-shrink: 0;
		width: 34px;
		height: 18px;
		padding: 0;
		border: 1px solid var(--border);
		border-radius: 999px;
		background: var(--bg-hover);
		cursor: pointer;
		transition: background 0.15s ease, border-color 0.15s ease;
	}

	.notif-switch.is-on {
		background: var(--accent-bg);
		border-color: var(--accent-bg);
	}

	.notif-switch-thumb {
		position: absolute;
		top: 2px;
		left: 2px;
		width: 12px;
		height: 12px;
		border-radius: 999px;
		background: var(--text-bright);
		transition: transform 0.15s ease;
	}

	.notif-switch.is-on .notif-switch-thumb {
		background: var(--accent-fg);
		transform: translateX(16px);
	}

	.notif-privacy-note {
		margin: 0;
		font-size: 11px;
		line-height: 1.35;
		color: var(--text-dim);
	}

	.notif-status-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding-top: 2px;
	}

	.notif-status-text {
		font-size: 11px;
		color: var(--text-muted);
	}

	.notif-text-btn {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		padding: 2px 6px;
		border: 1px solid transparent;
		border-radius: var(--radius-xs);
		background: transparent;
		color: var(--link);
		font-size: 11px;
		font-weight: 500;
		cursor: pointer;
		white-space: nowrap;
	}

	.notif-text-btn:hover:not(:disabled) {
		background: var(--bg-hover);
		border-color: var(--border-subtle);
	}

	.notif-text-btn:disabled {
		opacity: 0.5;
		cursor: default;
	}

	.notif-banner {
		display: flex;
		align-items: flex-start;
		gap: 6px;
		margin: 8px 10px 0;
		padding: 6px 8px;
		border-radius: var(--radius-sm);
		font-size: 11px;
		line-height: 1.35;
	}

	.notif-banner-error {
		background: var(--badge-danger-bg);
		color: var(--status-error);
		border: 1px solid var(--status-error);
	}

	.notif-banner-warn {
		background: var(--badge-warning-bg);
		color: var(--status-warn);
		border: 1px solid var(--status-warn);
	}

	.notif-banner-body {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}

	.notif-partial-list {
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.notif-actions-bar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 6px 10px 4px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.notif-list {
		list-style: none;
		margin: 0;
		padding: 0;
		overflow-y: auto;
		flex: 1 1 auto;
		max-height: 300px;
	}

	.notif-item {
		border-bottom: 1px solid var(--border-subtle);
	}

	.notif-item:last-child {
		border-bottom: 0;
	}

	.notif-item.is-unread {
		background: var(--badge-info-bg);
	}

	.notif-item-link {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		padding: 8px 10px;
		color: inherit;
		text-decoration: none;
	}

	.notif-item-link:hover {
		background: var(--bg-hover);
	}

	.notif-item-icon {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		margin-top: 2px;
		flex-shrink: 0;
	}

	.notif-item-icon.sev-critical {
		color: var(--status-error);
	}

	.notif-item-icon.sev-warning {
		color: var(--status-warn);
	}

	.notif-item-icon.sev-info {
		color: var(--color-info);
	}

	.notif-item-body {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
		flex: 1;
	}

	.notif-item-top {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.notif-item-kind {
		font-size: 11.5px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.notif-sev-tag {
		padding: 0 5px;
		border-radius: var(--radius-xs);
		font-size: 10px;
		font-weight: 600;
		line-height: 1.5;
	}

	.notif-sev-tag.sev-critical {
		background: var(--badge-danger-bg);
		color: var(--status-error);
	}

	.notif-sev-tag.sev-warning {
		background: var(--badge-warning-bg);
		color: var(--status-warn);
	}

	.notif-sev-tag.sev-info {
		background: var(--badge-info-bg);
		color: var(--color-info);
	}

	.notif-unread-dot {
		margin-left: auto;
		width: 6px;
		height: 6px;
		border-radius: 999px;
		background: var(--accent);
	}

	.notif-item-target {
		font-size: 11.5px;
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.notif-item-note {
		font-size: 10.5px;
		line-height: 1.3;
		color: var(--text-dim);
	}

	.notif-item-meta {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		font-size: 10.5px;
		color: var(--text-muted);
	}

	.notif-item-reason {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.notif-item-time {
		flex-shrink: 0;
		color: var(--text-dim);
	}

	.notif-empty {
		margin: 0;
		padding: 16px 12px;
		text-align: center;
		font-size: 12px;
		line-height: 1.4;
		color: var(--text-muted);
	}

	.mono {
		font-family: var(--font-mono);
	}

	.tabular-num {
		font-variant-numeric: tabular-nums;
	}

	:global(.notif-spin) {
		animation: notif-spin-anim 0.9s linear infinite;
	}

	@keyframes notif-spin-anim {
		to {
			transform: rotate(360deg);
		}
	}
</style>
