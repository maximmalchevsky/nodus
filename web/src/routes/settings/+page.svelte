<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import { ArrowLeft, ExternalLink, Globe, Keyboard, Monitor, Moon, RotateCcw, Rows2, Rows3, Sun } from '@lucide/svelte';
	import { settingsStore, settingsLoading, settingsError, saveSettings } from '$lib/stores/settings';
	import { localeStore, setLocale, t, tr, type AppLocale } from '$lib/i18n';
	import {
		DEFAULT_KEYBINDINGS,
		KEYBINDING_ACTIONS,
		bindingSignature,
		captureBindingFromEvent,
		describeBindingValidationError,
		detectIsMac,
		formatShortcut,
		keybindingsStore,
		resetAllKeybindings,
		resetKeybinding,
		setKeybinding,
		setKeybindingCaptureActive,
		type KeybindingActionId
	} from '$lib/stores/keybindings';
	import type { Settings } from '$lib/api/types';

	let loc = $derived($localeStore);
	let kb = $derived($keybindingsStore);
	let isMac = $state(false);

	onMount(() => {
		isMac = detectIsMac();
	});

	let themes = $derived([
		{ value: 'system' as const, label: t(loc, 'themeSystem'), icon: Monitor },
		{ value: 'light' as const, label: t(loc, 'themeLight'), icon: Sun },
		{ value: 'dark' as const, label: t(loc, 'themeDark'), icon: Moon }
	]);
	let densities = $derived([
		{ value: 'comfortable' as const, label: t(loc, 'densityComfortable'), icon: Rows2 },
		{ value: 'compact' as const, label: t(loc, 'densityCompact'), icon: Rows3 }
	]);
	let languages = $derived([
		{ value: 'ru' as AppLocale, label: t(loc, 'langRu') },
		{ value: 'en' as AppLocale, label: t(loc, 'langEn') }
	]);

	let formTheme = $derived<Settings['theme']>($settingsStore.theme);
	let formDensity = $derived<Settings['density']>($settingsStore.density);
	let changed = $derived(formTheme !== $settingsStore.theme || formDensity !== $settingsStore.density);
	let saved = $state(false);

	let editingAction = $state<KeybindingActionId | null>(null);
	let keybindingError = $state<string | null>(null);

	let hasCustomBindings = $derived(
		KEYBINDING_ACTIONS.some(
			(a) => bindingSignature(kb[a.id]) !== bindingSignature(DEFAULT_KEYBINDINGS[a.id])
		)
	);

	async function handleSubmit(event: SubmitEvent) {
		event.preventDefault();
		if ($settingsLoading || !changed) return;
		saved = await saveSettings({ theme: formTheme, density: formDensity });
	}

	function startEditingKeybinding(actionId: KeybindingActionId) {
		editingAction = actionId;
		keybindingError = null;
		void tick().then(() => {
			document.querySelector<HTMLElement>(`[data-shortcut-kbd="${actionId}"]`)?.focus({ preventScroll: true });
		});
	}

	function restoreEditFocus(actionId: KeybindingActionId) {
		void tick().then(() => {
			document.querySelector<HTMLButtonElement>(`[data-testid="edit-shortcut-${actionId}"]`)?.focus({ preventScroll: true });
		});
	}

	function cancelEditingKeybinding() {
		const prev = editingAction;
		editingAction = null;
		keybindingError = null;
		if (prev) restoreEditFocus(prev);
	}

	function handleCaptureKeydown(event: KeyboardEvent) {
		const targetAction = editingAction;
		if (!targetAction) return;
		if (event.key === 'Escape') {
			event.preventDefault();
			event.stopPropagation();
			event.stopImmediatePropagation?.();
			cancelEditingKeybinding();
			return;
		}
		if (event.key === 'Tab') {
			return;
		}
		if (
			event.target instanceof HTMLButtonElement &&
			!event.ctrlKey &&
			!event.metaKey &&
			!event.altKey &&
			(event.key === 'Enter' || event.key === ' ')
		) {
			return;
		}
		event.preventDefault();
		event.stopPropagation();
		event.stopImmediatePropagation?.();
		const captured = captureBindingFromEvent(event, isMac);
		if (!captured) return;

		const res = setKeybinding(targetAction, captured);
		if (!res.ok) {
			keybindingError = describeBindingValidationError(res, loc);
			return;
		}
		editingAction = null;
		keybindingError = null;
		restoreEditFocus(targetAction);
	}

	$effect(() => {
		if (!editingAction || typeof window === 'undefined') {
			setKeybindingCaptureActive(false);
			return;
		}
		setKeybindingCaptureActive(true);
		window.addEventListener('keydown', handleCaptureKeydown, true);
		return () => {
			setKeybindingCaptureActive(false);
			window.removeEventListener('keydown', handleCaptureKeydown, true);
		};
	});

	onDestroy(() => {
		setKeybindingCaptureActive(false);
	});

	function handleResetOne(actionId: KeybindingActionId) {
		const res = resetKeybinding(actionId);
		if (editingAction === actionId) {
			editingAction = null;
		}
		if (!res.ok) {
			keybindingError = describeBindingValidationError(res, loc);
			return;
		}
		keybindingError = null;
		restoreEditFocus(actionId);
	}

	function handleResetAll() {
		resetAllKeybindings();
		editingAction = null;
		keybindingError = null;
		restoreEditFocus(KEYBINDING_ACTIONS[0].id);
	}
</script>

<div class="settings-scroll">
	<div class="settings-content">
		<header class="page-header-row settings-header">
			<h1 class="page-title">{t(loc, 'settings')}</h1>
			<a href="/clusters" class="hdr-btn hdr-btn-quiet">
				<ArrowLeft size={14} aria-hidden="true" />{t(loc, 'backToConnections')}
			</a>
		</header>

		<div class="setting-row" role="group" aria-labelledby="locale-legend">
			<span id="locale-legend" class="row-legend">
				<Globe size={14} aria-hidden="true" />
				<span>{tr(loc, 'Язык', 'Language')}</span>
				<span class="row-hint">{tr(loc, 'применяется сразу', 'applied immediately')}</span>
			</span>
			<div class="options">
				{#each languages as item (item.value)}
					<label>
						<input
							type="radio"
							name="locale"
							value={item.value}
							checked={loc === item.value}
							onchange={() => setLocale(item.value)}
						/>
						<span>{item.label}</span>
					</label>
				{/each}
			</div>
		</div>

		<form class="settings-form" onsubmit={handleSubmit} onchange={() => (saved = false)}>
			<fieldset class="settings-fieldset" disabled={$settingsLoading}>
				<legend class="sr-only">{t(loc, 'themeLegend')}</legend>
				<div class="setting-row" role="group" aria-labelledby="theme-legend">
					<span id="theme-legend" class="row-legend">{tr(loc, 'Тема', 'Theme')}</span>
					<div class="options">
						{#each themes as theme (theme.value)}
							<label>
								<input type="radio" name="theme" value={theme.value} bind:group={formTheme} />
								<span><theme.icon size={14} aria-hidden="true" />{theme.label}</span>
							</label>
						{/each}
					</div>
				</div>
			</fieldset>

			<fieldset class="settings-fieldset" disabled={$settingsLoading}>
				<legend class="sr-only">{t(loc, 'densityLegend')}</legend>
				<div class="setting-row" role="group" aria-labelledby="density-legend">
					<span id="density-legend" class="row-legend">{tr(loc, 'Плотность', 'Density')}</span>
					<div class="options">
						{#each densities as density (density.value)}
							<label>
								<input type="radio" name="density" value={density.value} bind:group={formDensity} />
								<span><density.icon size={14} aria-hidden="true" />{density.label}</span>
							</label>
						{/each}
					</div>
				</div>
			</fieldset>

			<div class="actions">
				{#if $settingsError}
					<p class="status-msg" role="alert">{$settingsError}</p>
				{:else}
					<p class="status-msg" role="status">{saved && !changed ? t(loc, 'settingsSaved') : ''}</p>
				{/if}
				<button type="submit" class="btn btn-primary" disabled={$settingsLoading || !changed}>
					{$settingsLoading ? t(loc, 'saving') : t(loc, 'save')}
				</button>
			</div>
		</form>

		<section class="shortcuts-section" aria-labelledby="shortcuts-title">
			<div class="shortcuts-header">
				<div class="shortcuts-head-text">
					<h2 id="shortcuts-title"><Keyboard size={14} aria-hidden="true" />{t(loc, 'shortcutsTitle')}</h2>
					<p class="shortcuts-desc">
						{tr(loc, 'Нажмите Esc, чтобы отменить запись сочетания.', 'Press Esc to cancel recording a shortcut.')}
					</p>
				</div>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					data-testid="reset-all-keybindings"
					disabled={!hasCustomBindings}
					onclick={handleResetAll}
				>
					<RotateCcw size={13} aria-hidden="true" />
					<span>{t(loc, 'shortcutResetAll')}</span>
				</button>
			</div>

			{#if keybindingError}
				<p class="shortcut-error" role="alert" data-testid="keybinding-error">{keybindingError}</p>
			{/if}

			<div class="shortcuts-list" role="list" aria-label={t(loc, 'shortcutsTitle')}>
				{#each KEYBINDING_ACTIONS as action (action.id)}
					{@const current = kb[action.id]}
					{@const isEditing = editingAction === action.id}
					{@const isModified = bindingSignature(current) !== bindingSignature(DEFAULT_KEYBINDINGS[action.id])}
					{@const actionLabel = loc === 'en' ? action.labelEn : action.labelRu}
					{@const actionHint = loc === 'en' ? action.hintEn : action.hintRu}
					<div class="shortcut-row" role="listitem" data-shortcut-action={action.id}>
						<div class="shortcut-meta" title={actionHint}>
							<span class="shortcut-name">{actionLabel}</span>
						</div>
						<div class="shortcut-controls">
							<kbd
								class="shortcut-kbd"
								class:recording={isEditing}
								data-shortcut-kbd={action.id}
								tabindex="-1"
								aria-live={isEditing ? 'polite' : undefined}
							>
								{isEditing ? t(loc, 'shortcutPressKeys') : formatShortcut(current, isMac)}
							</kbd>
							{#if isEditing}
								<button
									type="button"
									class="hdr-btn hdr-btn-quiet shortcut-action-btn"
									onclick={cancelEditingKeybinding}
								>
									{t(loc, 'shortcutCancel')}
								</button>
							{:else}
								<button
									type="button"
									class="hdr-btn shortcut-action-btn"
									data-testid={`edit-shortcut-${action.id}`}
									onclick={() => startEditingKeybinding(action.id)}
								>
									{t(loc, 'shortcutChange')}
								</button>
							{/if}
							<span class="shortcut-reset-slot">
								{#if isModified}
									<button
										type="button"
										class="hdr-btn hdr-btn-quiet"
										data-testid={`reset-shortcut-${action.id}`}
										onclick={() => handleResetOne(action.id)}
										title={t(loc, 'shortcutResetOne')}
									>
										{t(loc, 'shortcutResetOne')}
									</button>
								{/if}
							</span>
						</div>
					</div>
				{/each}
			</div>
		</section>

		<section class="about-section" aria-labelledby="about-title">
			<div class="about-row">
				<h2 id="about-title">{t(loc, 'aboutNodusTitle')}</h2>
				<p class="about-desc">{tr(loc, 'Локальная консоль Kubernetes.', 'Local Kubernetes console.')}</p>
				<a href="/licenses/lucide.txt" target="_blank" rel="noreferrer" class="res-link about-link">
					<span>{tr(loc, 'Лицензии Lucide', 'Lucide licenses')}</span>
					<ExternalLink size={12} aria-hidden="true" />
				</a>
				<a href="/licenses/xterm.txt" target="_blank" rel="noreferrer" class="res-link about-link">xterm.js <ExternalLink size={12} aria-hidden="true" /></a>
				<a href="/licenses/xterm-addon-fit.txt" target="_blank" rel="noreferrer" class="res-link about-link">FitAddon <ExternalLink size={12} aria-hidden="true" /></a>
			</div>
		</section>
	</div>
</div>

<style>
	.settings-scroll {
		flex: 1;
		min-width: 0;
		min-height: 0;
		overflow-y: auto;
		overflow-x: hidden;
		padding: 14px 16px 24px;
	}

	.settings-content {
		max-width: 680px;
		width: 100%;
		min-width: 0;
	}

	.settings-header {
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border);
	}

	.settings-form {
		min-width: 0;
	}

	.settings-fieldset {
		border: 0;
		margin: 0;
		padding: 0;
		min-width: 0;
	}

	.setting-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px 14px;
		min-width: 0;
		padding: 10px 0;
		border-bottom: 1px solid var(--border-subtle);
	}

	.row-legend {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 12.5px;
		font-weight: 500;
		color: var(--text-bright);
		min-width: 0;
		flex-shrink: 0;
	}

	.row-hint {
		font-size: 11px;
		font-weight: 400;
		color: var(--text-dim);
	}

	.options {
		display: inline-flex;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		padding: 2px;
		gap: 2px;
		max-width: 100%;
		min-width: 0;
	}

	label {
		position: relative;
		flex: 1 1 auto;
		min-width: 0;
	}

	input {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		opacity: 0;
		cursor: pointer;
	}

	label span {
		display: flex;
		align-items: center;
		justify-content: center;
		gap: 5px;
		padding: 0 10px;
		min-height: 26px;
		border-radius: var(--radius-sm);
		font-size: 12px;
		color: var(--text-muted);
		white-space: nowrap;
	}

	input:hover + span {
		background: var(--bg-hover);
		color: var(--text);
	}

	input:checked + span {
		background: var(--bg-selected);
		color: var(--text-bright);
		font-weight: 500;
	}

	input:focus-visible + span {
		outline: 2px solid var(--focus-color);
		outline-offset: -2px;
	}

	.actions {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: 10px;
		min-height: 44px;
		padding: 8px 0 12px;
		font-size: 12px;
	}

	.status-msg {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	[role='status'] {
		color: var(--status-running);
	}

	[role='alert'] {
		color: var(--status-error);
		overflow-wrap: anywhere;
	}

	.btn:disabled {
		background: var(--bg-subtle);
		border-color: var(--border);
		color: var(--text-muted);
		opacity: 1;
	}

	.shortcuts-section {
		padding-top: 14px;
		padding-bottom: 14px;
		border-top: 1px solid var(--border);
		min-width: 0;
	}

	.shortcuts-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
		flex-wrap: wrap;
		margin-bottom: 8px;
	}

	.shortcuts-head-text {
		min-width: 0;
		flex: 1 1 200px;
	}

	.shortcuts-header h2 {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		margin-bottom: 2px;
	}

	.shortcuts-desc {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.shortcut-error {
		font-size: 12px;
		margin: 0 0 6px;
		padding: 4px 8px;
		border-left: 2px solid var(--status-error);
		background: var(--badge-danger-bg);
	}

	.shortcuts-list {
		display: flex;
		flex-direction: column;
		border-top: 1px solid var(--border-subtle);
	}

	.shortcut-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px 12px;
		min-height: 36px;
		padding: 5px 0;
		border-bottom: 1px solid var(--border-subtle);
	}

	.shortcut-meta {
		min-width: 0;
		flex: 1 1 180px;
	}

	.shortcut-name {
		display: block;
		font-size: 12.5px;
		font-weight: 500;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.shortcut-controls {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
		min-width: 0;
	}

	.shortcut-kbd {
		font-family: var(--font-mono);
		font-size: 11.5px;
		padding: 3px 8px;
		color: var(--text-bright);
		min-width: 72px;
		max-width: 100%;
		text-align: center;
		white-space: nowrap;
	}

	.shortcut-kbd.recording {
		border-color: var(--accent);
		box-shadow: 0 0 0 2px var(--focus-ring);
		outline: none;
	}

	.shortcut-action-btn {
		min-width: 84px;
	}

	.shortcut-reset-slot {
		display: inline-flex;
		align-items: center;
		justify-content: flex-end;
		min-width: 62px;
	}

	.about-section {
		padding-top: 12px;
		border-top: 1px solid var(--border);
		font-size: 12px;
		color: var(--text-muted);
	}

	.about-row {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 4px 12px;
	}

	.about-desc {
		color: var(--text-muted);
		font-size: 12px;
	}

	.about-link {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		margin-left: auto;
		font-size: 12px;
		white-space: nowrap;
	}

	h2 {
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	@media (max-width: 768px) {
		.settings-scroll {
			padding: 12px 12px 20px;
		}

		label span {
			min-height: 40px;
			padding: 0 10px;
		}

		.actions .btn,
		.shortcuts-header .hdr-btn,
		.shortcut-controls .hdr-btn {
			min-height: 40px;
		}
	}

	@media (max-width: 560px) {
		.setting-row {
			flex-direction: column;
			align-items: stretch;
			gap: 6px;
		}

		.options {
			display: flex;
			width: 100%;
		}

		label span {
			padding: 0 6px;
		}

		.shortcut-row {
			flex-direction: column;
			align-items: stretch;
			gap: 6px;
			padding: 8px 0;
		}

		.shortcut-meta {
			flex: none;
		}

		.shortcut-controls {
			flex-wrap: wrap;
		}

		.shortcut-kbd {
			min-width: 96px;
		}

		.shortcut-reset-slot {
			min-width: 0;
		}

		.about-link {
			margin-left: 0;
		}
	}

	@media (max-width: 400px) {
		.options {
			flex-wrap: wrap;
		}

		label {
			flex: 1 1 90px;
		}
	}
</style>
