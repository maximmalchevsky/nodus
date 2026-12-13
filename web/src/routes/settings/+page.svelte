<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import { ArrowLeft, ExternalLink, Globe, Keyboard, Monitor, Moon, RotateCcw, Rows2, Rows3, Sun } from '@lucide/svelte';
	import { settingsStore, settingsLoading, settingsError, saveSettings } from '$lib/stores/settings';
	import { localeStore, setLocale, t, type AppLocale } from '$lib/i18n';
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
		event.preventDefault();
		event.stopPropagation();
		event.stopImmediatePropagation?.();
		if (event.key === 'Escape') {
			cancelEditingKeybinding();
			return;
		}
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
	}

	function handleResetAll() {
		resetAllKeybindings();
		editingAction = null;
		keybindingError = null;
	}
</script>

<div class="settings-scroll">
	<div class="settings-content">
		<header class="page-header-row">
			<h1 class="page-title">{t(loc, 'settings')}</h1>
			<a href="/clusters" class="hdr-btn hdr-btn-quiet">
				<ArrowLeft size={14} aria-hidden="true" />{t(loc, 'backToConnections')}
			</a>
		</header>

		<div class="setting-row" role="group" aria-labelledby="locale-legend">
			<span id="locale-legend" class="row-legend"><Globe size={14} aria-hidden="true" />{t(loc, 'languageLegend')}</span>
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

		<form onsubmit={handleSubmit} onchange={() => (saved = false)}>
			<fieldset class="settings-fieldset" disabled={$settingsLoading}>
				<legend class="sr-only">{t(loc, 'themeLegend')}</legend>
				<div class="setting-row" role="group" aria-labelledby="theme-legend">
					<span id="theme-legend" class="row-legend">{t(loc, 'themeLegend')}</span>
					<div class="options">
						{#each themes as theme (theme.value)}
							<label>
								<input type="radio" name="theme" value={theme.value} bind:group={formTheme} />
								<span><theme.icon size={16} aria-hidden="true" />{theme.label}</span>
							</label>
						{/each}
					</div>
				</div>
			</fieldset>

			<fieldset class="settings-fieldset" disabled={$settingsLoading}>
				<legend class="sr-only">{t(loc, 'densityLegend')}</legend>
				<div class="setting-row" role="group" aria-labelledby="density-legend">
					<span id="density-legend" class="row-legend">{t(loc, 'densityLegend')}</span>
					<div class="options">
						{#each densities as density (density.value)}
							<label>
								<input type="radio" name="density" value={density.value} bind:group={formDensity} />
								<span><density.icon size={16} aria-hidden="true" />{density.label}</span>
							</label>
						{/each}
					</div>
				</div>
			</fieldset>

			<div class="actions">
				{#if $settingsError}
					<p role="alert">{$settingsError}</p>
				{:else}
					<p role="status">{saved && !changed ? t(loc, 'settingsSaved') : ''}</p>
				{/if}
				<button type="submit" class="btn btn-primary" disabled={$settingsLoading || !changed}>
					{$settingsLoading ? t(loc, 'saving') : t(loc, 'save')}
				</button>
			</div>
		</form>

		<section class="shortcuts-section" aria-labelledby="shortcuts-title">
			<div class="shortcuts-header">
				<div>
					<h2 id="shortcuts-title"><Keyboard size={14} aria-hidden="true" />{t(loc, 'shortcutsTitle')}</h2>
					<p class="shortcuts-desc">{t(loc, 'shortcutsDesc')}</p>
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
					<div class="shortcut-row" role="listitem" data-shortcut-action={action.id}>
						<div class="shortcut-meta">
							<div class="shortcut-name">{loc === 'en' ? action.labelEn : action.labelRu}</div>
							<div class="shortcut-hint">{loc === 'en' ? action.hintEn : action.hintRu}</div>
						</div>
						<div class="shortcut-controls">
							<kbd class="shortcut-kbd" class:recording={isEditing}>
								{isEditing ? t(loc, 'shortcutPressKeys') : formatShortcut(current, isMac)}
							</kbd>
							{#if isEditing}
								<button
									type="button"
									class="hdr-btn hdr-btn-quiet"
									onclick={cancelEditingKeybinding}
								>
									{t(loc, 'shortcutCancel')}
								</button>
							{:else}
								<button
									type="button"
									class="hdr-btn"
									data-testid={`edit-shortcut-${action.id}`}
									onclick={() => startEditingKeybinding(action.id)}
								>
									{t(loc, 'shortcutChange')}
								</button>
							{/if}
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
						</div>
					</div>
				{/each}
			</div>
		</section>

		<section aria-labelledby="about-title">
			<h2 id="about-title">{t(loc, 'aboutNodusTitle')}</h2>
			<p>{t(loc, 'aboutNodusDesc')}</p>
			<a href="/licenses/lucide.txt" target="_blank" rel="noreferrer" class="res-link">
				{t(loc, 'lucideLicenses')}
				<ExternalLink size={12} aria-hidden="true" />
			</a>
		</section>
	</div>
</div>

<style>
	.settings-scroll {
		min-height: 0;
		overflow-y: auto;
		padding: 16px 20px 32px;
	}

	.settings-content {
		max-width: 720px;
	}

	header {
		padding-bottom: 12px;
		border-bottom: 1px solid var(--border);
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
		gap: 12px;
		min-width: 0;
		padding: 16px 0;
		border-bottom: 1px solid var(--border-subtle);
	}

	.row-legend {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-weight: 500;
		color: var(--text-bright);
		flex-shrink: 0;
	}

	.options {
		display: flex;
		border: 1px solid var(--border);
		border-radius: var(--radius-md);
		padding: 2px;
		gap: 2px;
	}

	label {
		position: relative;
		flex: 1;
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
		gap: 6px;
		padding: 0 12px;
		min-height: 28px;
		border-radius: var(--radius-sm);
		font-size: 12px;
		color: var(--text-muted);
	}

	input:hover + span {
		background: var(--bg-hover);
	}

	input:checked + span {
		background: var(--bg-selected);
		color: var(--text-bright);
		font-weight: 500;
	}

	input:focus-visible + span {
		outline: 2px solid var(--focus-color);
	}

	.actions {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: 12px;
		padding: 16px 0 20px;
		font-size: 12px;
	}

	[role="status"] { color: var(--status-running); }
	[role="alert"] { color: var(--status-error); overflow-wrap: anywhere; }

	.btn:disabled {
		background: var(--bg-subtle);
		border-color: var(--border);
		color: var(--text-muted);
		opacity: 1;
	}

	.shortcuts-section {
		margin-bottom: 20px;
	}

	.shortcuts-header {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}

	.shortcuts-header h2 {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		margin-bottom: 4px;
	}

	.shortcuts-desc {
		font-size: 12px;
		color: var(--text-muted);
	}

	.shortcut-error {
		font-size: 12px;
		margin: 4px 0;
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
		gap: 12px;
		padding: 10px 0;
		border-bottom: 1px solid var(--border-subtle);
		flex-wrap: wrap;
	}

	.shortcut-meta {
		min-width: 180px;
		flex: 1;
	}

	.shortcut-name {
		font-size: 12.5px;
		font-weight: 500;
		color: var(--text-bright);
	}

	.shortcut-hint {
		font-size: 11.5px;
		color: var(--text-dim);
		margin-top: 2px;
	}

	.shortcut-controls {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.shortcut-kbd {
		font-family: var(--font-mono);
		font-size: 11.5px;
		padding: 3px 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		color: var(--text-bright);
		min-width: 68px;
		text-align: center;
	}

	.shortcut-kbd.recording {
		border-color: var(--accent);
		box-shadow: 0 0 0 2px var(--focus-ring);
	}

	section {
		display: grid;
		gap: 8px;
		padding-top: 20px;
		border-top: 1px solid var(--border);
		font-size: 12px;
		color: var(--text-muted);
	}

	h2 {
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.res-link {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		justify-self: start;
	}

	@media (max-width: 768px) {
		.settings-scroll { padding: 12px 16px 24px; }
		label span { min-height: 40px; padding: 0 8px; }
	}

	@media (max-width: 560px) {
		.setting-row {
			flex-direction: column;
			align-items: stretch;
			gap: 8px;
		}

		label span {
			flex-direction: column;
			gap: 4px;
			padding: 8px 4px;
		}
	}
</style>
