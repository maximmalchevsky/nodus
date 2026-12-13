import { derived, get, writable } from 'svelte/store';
import type { AppLocale } from '../i18n';

export type KeybindingActionId =
	| 'commandPalette'
	| 'toggleSidebar'
	| 'prevResourceTab'
	| 'nextResourceTab'
	| 'pinResourceTab'
	| 'closeResourceTab'
	| 'yamlSearch';

export interface ShortcutBinding {
	code: string;
	mod: boolean;
	alt: boolean;
	shift: boolean;
}

export type KeybindingsMap = Record<KeybindingActionId, ShortcutBinding>;

export const KEYBINDING_ACTIONS: Array<{
	id: KeybindingActionId;
	labelRu: string;
	labelEn: string;
	hintRu: string;
	hintEn: string;
	allowInInputs?: boolean;
}> = [
	{
		id: 'commandPalette',
		labelRu: 'Палитра команд',
		labelEn: 'Command Palette',
		hintRu: 'Быстрый поиск разделов, объектов и команд',
		hintEn: 'Quick search for sections, resources, and commands',
		allowInInputs: true
	},
	{
		id: 'toggleSidebar',
		labelRu: 'Свернуть / развернуть боковую панель',
		labelEn: 'Toggle sidebar',
		hintRu: 'Переключение компактного режима навигации',
		hintEn: 'Toggle compact icon-only sidebar mode'
	},
	{
		id: 'prevResourceTab',
		labelRu: 'Предыдущая вкладка ресурса',
		labelEn: 'Previous resource tab',
		hintRu: 'Переключиться на соседнюю вкладку слева',
		hintEn: 'Switch to previous open resource tab'
	},
	{
		id: 'nextResourceTab',
		labelRu: 'Следующая вкладка ресурса',
		labelEn: 'Next resource tab',
		hintRu: 'Переключиться на соседнюю вкладку справа',
		hintEn: 'Switch to next open resource tab'
	},
	{
		id: 'pinResourceTab',
		labelRu: 'Закрепить / открепить вкладку',
		labelEn: 'Pin / unpin resource tab',
		hintRu: 'Превращает preview-вкладку в закреплённую',
		hintEn: 'Toggle pinned state for the active resource tab'
	},
	{
		id: 'closeResourceTab',
		labelRu: 'Закрыть активную вкладку',
		labelEn: 'Close active resource tab',
		hintRu: 'Закрывает текущую открытую вкладку объекта',
		hintEn: 'Close the active resource tab'
	},
	{
		id: 'yamlSearch',
		labelRu: 'Поиск в YAML',
		labelEn: 'Find in YAML',
		hintRu: 'Открывает контекстный поиск внутри вкладки YAML',
		hintEn: 'Open contextual search inside the YAML tab'
	}
];

export const DEFAULT_KEYBINDINGS: KeybindingsMap = {
	commandPalette: { code: 'KeyK', mod: true, alt: false, shift: false },
	toggleSidebar: { code: 'KeyB', mod: true, alt: false, shift: false },
	prevResourceTab: { code: 'BracketLeft', mod: false, alt: true, shift: true },
	nextResourceTab: { code: 'BracketRight', mod: false, alt: true, shift: true },
	pinResourceTab: { code: 'KeyP', mod: false, alt: true, shift: true },
	closeResourceTab: { code: 'KeyW', mod: false, alt: true, shift: true },
	yamlSearch: { code: 'KeyF', mod: true, alt: false, shift: false }
};

const STORAGE_KEYBINDINGS = 'nodus_keybindings_v1';

// Reserved browser/OS combinations that must not be captured as console hotkeys
const RESERVED_BROWSER_CODES = new Set([
	'mod:KeyW',
	'mod:KeyT',
	'mod:KeyN',
	'mod:KeyQ',
	'mod:KeyR',
	'mod:KeyL',
	'mod:KeyH',
	'mod:KeyJ'
]);

const MODIFIER_ONLY_CODES = new Set([
	'ShiftLeft',
	'ShiftRight',
	'ControlLeft',
	'ControlRight',
	'AltLeft',
	'AltRight',
	'MetaLeft',
	'MetaRight',
	'CapsLock',
	'NumLock',
	'ScrollLock'
]);

const CODE_LABELS: Record<string, string> = {
	BracketLeft: '[',
	BracketRight: ']',
	Backslash: '\\',
	Slash: '/',
	Semicolon: ';',
	Quote: "'",
	Comma: ',',
	Period: '.',
	Minus: '-',
	Equal: '=',
	Backquote: '`',
	ArrowLeft: '←',
	ArrowRight: '→',
	ArrowUp: '↑',
	ArrowDown: '↓',
	Space: 'Space',
	Enter: 'Enter',
	Backspace: 'Backspace'
};

// Map RU/EN characters to physical KeyboardEvent.code when synthetic events omit `code`
const CHAR_TO_CODE: Record<string, string> = {
	q: 'KeyQ', й: 'KeyQ',
	w: 'KeyW', ц: 'KeyW',
	e: 'KeyE', у: 'KeyE',
	r: 'KeyR', к: 'KeyR',
	t: 'KeyT', е: 'KeyT',
	y: 'KeyY', н: 'KeyY',
	u: 'KeyU', г: 'KeyU',
	i: 'KeyI', ш: 'KeyI',
	o: 'KeyO', щ: 'KeyO',
	p: 'KeyP', з: 'KeyP',
	a: 'KeyA', ф: 'KeyA',
	s: 'KeyS', ы: 'KeyS',
	d: 'KeyD', в: 'KeyD',
	f: 'KeyF', а: 'KeyF',
	g: 'KeyG', п: 'KeyG',
	h: 'KeyH', р: 'KeyH',
	j: 'KeyJ', о: 'KeyJ',
	k: 'KeyK', л: 'KeyK',
	l: 'KeyL', д: 'KeyL',
	z: 'KeyZ', я: 'KeyZ',
	x: 'KeyX', ч: 'KeyX',
	c: 'KeyC', с: 'KeyC',
	v: 'KeyV', м: 'KeyV',
	b: 'KeyB', и: 'KeyB',
	n: 'KeyN', т: 'KeyN',
	m: 'KeyM', ь: 'KeyM',
	'[': 'BracketLeft', х: 'BracketLeft',
	']': 'BracketRight', ъ: 'BracketRight',
	'/': 'Slash', '.': 'Period', ',': 'Comma', ';': 'Semicolon',
	'arrowleft': 'ArrowLeft',
	'arrowright': 'ArrowRight',
	'arrowup': 'ArrowUp',
	'arrowdown': 'ArrowDown'
};

function canUseStorage(): boolean {
	return (
		typeof window !== 'undefined' &&
		typeof localStorage !== 'undefined' &&
		typeof localStorage.getItem === 'function' &&
		typeof localStorage.setItem === 'function'
	);
}

export function detectIsMac(): boolean {
	if (typeof navigator === 'undefined') return false;
	const platform =
		(navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform ||
		navigator.platform ||
		'';
	return /mac/i.test(platform);
}

export function cloneDefaults(): KeybindingsMap {
	return {
		commandPalette: { ...DEFAULT_KEYBINDINGS.commandPalette },
		toggleSidebar: { ...DEFAULT_KEYBINDINGS.toggleSidebar },
		prevResourceTab: { ...DEFAULT_KEYBINDINGS.prevResourceTab },
		nextResourceTab: { ...DEFAULT_KEYBINDINGS.nextResourceTab },
		pinResourceTab: { ...DEFAULT_KEYBINDINGS.pinResourceTab },
		closeResourceTab: { ...DEFAULT_KEYBINDINGS.closeResourceTab },
		yamlSearch: { ...DEFAULT_KEYBINDINGS.yamlSearch }
	};
}

export function bindingSignature(b: ShortcutBinding): string {
	return `${b.mod ? 'M' : ''}${b.alt ? 'A' : ''}${b.shift ? 'S' : ''}:${b.code}`;
}

export function isValidCode(code: unknown): code is string {
	return (
		typeof code === 'string' &&
		code.length > 0 &&
		code.length <= 24 &&
		!MODIFIER_ONLY_CODES.has(code) &&
		code !== 'Escape' &&
		code !== 'Tab'
	);
}

export function isReservedBrowserShortcut(b: ShortcutBinding): boolean {
	if (b.mod && !b.alt && !b.shift && RESERVED_BROWSER_CODES.has(`mod:${b.code}`)) {
		return true;
	}
	if (!b.mod && b.alt && !b.shift && b.code === 'F4') return true;
	return false;
}

function sanitizeBinding(raw: unknown, fallback: ShortcutBinding): ShortcutBinding {
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return { ...fallback };
	const rec = raw as Record<string, unknown>;
	if (!isValidCode(rec.code)) return { ...fallback };
	const candidate: ShortcutBinding = {
		code: rec.code,
		mod: Boolean(rec.mod),
		alt: Boolean(rec.alt),
		shift: Boolean(rec.shift)
	};
	const isFnKey = /^F(?:[1-9]|1[0-2])$/.test(candidate.code) && candidate.code !== 'F5' && candidate.code !== 'F11' && candidate.code !== 'F12';
	if (!candidate.mod && !candidate.alt && !isFnKey) return { ...fallback };
	if (isReservedBrowserShortcut(candidate)) return { ...fallback };
	return candidate;
}

export function readKeybindings(): KeybindingsMap {
	const defaults = cloneDefaults();
	if (!canUseStorage()) return defaults;
	try {
		const raw = localStorage.getItem(STORAGE_KEYBINDINGS);
		if (!raw) return defaults;
		const parsed = JSON.parse(raw) as Record<string, unknown>;
		if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return defaults;

		const out = cloneDefaults();
		const used = new Set<string>();
		// First apply valid custom values avoiding collisions
		for (const action of KEYBINDING_ACTIONS) {
			const clean = sanitizeBinding(parsed[action.id], defaults[action.id]);
			const sig = bindingSignature(clean);
			if (!used.has(sig)) {
				out[action.id] = clean;
				used.add(sig);
			}
		}
		return out;
	} catch {
		return defaults;
	}
}

function writeKeybindings(map: KeybindingsMap): void {
	if (!canUseStorage()) return;
	try {
		localStorage.setItem(STORAGE_KEYBINDINGS, JSON.stringify(map));
	} catch {
		// Ignore quota errors
	}
}

export const keybindingsStore = writable<KeybindingsMap>(readKeybindings());

export function keyLabelForCode(code: string): string {
	if (code.startsWith('Key')) return code.slice(3).toUpperCase();
	if (code.startsWith('Digit')) return code.slice(5);
	return CODE_LABELS[code] || code;
}

export function formatShortcut(b: ShortcutBinding, isMac = detectIsMac()): string {
	const key = keyLabelForCode(b.code);
	if (isMac) {
		return `${b.mod ? '⌘' : ''}${b.alt ? '⌥' : ''}${b.shift ? '⇧' : ''}${key}`;
	}
	const parts: string[] = [];
	if (b.mod) parts.push('Ctrl');
	if (b.alt) parts.push('Alt');
	if (b.shift) parts.push('Shift');
	parts.push(key);
	return parts.join('+');
}

export function captureBindingFromEvent(e: KeyboardEvent, isMac = detectIsMac()): ShortcutBinding | null {
	if (MODIFIER_ONLY_CODES.has(e.code)) return null;
	const code =
		isValidCode(e.code)
			? e.code
			: CHAR_TO_CODE[e.key.toLowerCase()] || '';
	if (!isValidCode(code)) return null;

	const mod = isMac ? e.metaKey : e.ctrlKey;
	return {
		code,
		mod,
		alt: e.altKey,
		shift: e.shiftKey
	};
}

export type KeybindingValidationResult =
	| { ok: true; binding: ShortcutBinding }
	| { ok: false; reason: 'invalid' | 'needs-modifier' | 'reserved' | 'conflict'; conflictWith?: KeybindingActionId };

export function validateBindingAssignment(
	actionId: KeybindingActionId,
	binding: ShortcutBinding,
	currentMap: KeybindingsMap = get(keybindingsStore)
): KeybindingValidationResult {
	if (!isValidCode(binding.code)) {
		return { ok: false, reason: 'invalid' };
	}
	const isFnKey =
		/^F(?:[1-9]|1[0-2])$/.test(binding.code) &&
		binding.code !== 'F5' &&
		binding.code !== 'F11' &&
		binding.code !== 'F12';
	if (!binding.mod && !binding.alt && !isFnKey) {
		return { ok: false, reason: 'needs-modifier' };
	}
	if (isReservedBrowserShortcut(binding)) {
		return { ok: false, reason: 'reserved' };
	}
	const sig = bindingSignature(binding);
	for (const action of KEYBINDING_ACTIONS) {
		if (action.id === actionId) continue;
		if (bindingSignature(currentMap[action.id]) === sig) {
			return { ok: false, reason: 'conflict', conflictWith: action.id };
		}
	}
	return { ok: true, binding };
}

export function setKeybinding(
	actionId: KeybindingActionId,
	binding: ShortcutBinding
): KeybindingValidationResult {
	const current = get(keybindingsStore);
	const validation = validateBindingAssignment(actionId, binding, current);
	if (!validation.ok) return validation;
	const next: KeybindingsMap = {
		...current,
		[actionId]: { ...binding }
	};
	keybindingsStore.set(next);
	writeKeybindings(next);
	return validation;
}

export function resetKeybinding(actionId: KeybindingActionId): KeybindingValidationResult {
	return setKeybinding(actionId, { ...DEFAULT_KEYBINDINGS[actionId] });
}

export function resetAllKeybindings(): void {
	const defaults = cloneDefaults();
	keybindingsStore.set(defaults);
	if (canUseStorage()) {
		try {
			localStorage.removeItem(STORAGE_KEYBINDINGS);
		} catch {
			// Ignore
		}
	}
}

export function isEditableTarget(target: EventTarget | null): boolean {
	if (!target || typeof HTMLElement === 'undefined') return false;
	const el = target instanceof HTMLElement ? target : null;
	if (!el) return false;
	return Boolean(
		el.closest('input, textarea, select, [contenteditable="true"], [contenteditable=""]') ||
		el.isContentEditable
	);
}

export const keybindingCaptureActive = writable<boolean>(false);

export function setKeybindingCaptureActive(active: boolean): void {
	keybindingCaptureActive.set(active);
}

export function isKeybindingCaptureActive(): boolean {
	return get(keybindingCaptureActive);
}

export function isEditableFieldNavigationOrEditShortcut(b: ShortcutBinding): boolean {
	if (
		b.code === 'ArrowLeft' ||
		b.code === 'ArrowRight' ||
		b.code === 'ArrowUp' ||
		b.code === 'ArrowDown' ||
		b.code === 'Home' ||
		b.code === 'End' ||
		b.code === 'PageUp' ||
		b.code === 'PageDown' ||
		b.code === 'Backspace' ||
		b.code === 'Delete' ||
		b.code === 'Enter' ||
		b.code === 'Space'
	) {
		return true;
	}
	if (
		b.mod &&
		!b.alt &&
		!b.shift &&
		(b.code === 'KeyA' ||
			b.code === 'KeyC' ||
			b.code === 'KeyV' ||
			b.code === 'KeyX' ||
			b.code === 'KeyZ' ||
			b.code === 'KeyY')
	) {
		return true;
	}
	return false;
}

export function matchesShortcutEvent(
	e: KeyboardEvent,
	binding: ShortcutBinding,
	isMac = detectIsMac()
): boolean {
	if (e.isComposing || get(keybindingCaptureActive)) return false;
	const primaryPressed = isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
	if (binding.mod !== primaryPressed) return false;
	if (isMac && e.ctrlKey) return false;
	if (!isMac && e.metaKey) return false;
	if (binding.alt !== e.altKey) return false;
	if (binding.shift !== e.shiftKey) return false;

	if (e.code && e.code === binding.code) return true;
	const mapped = CHAR_TO_CODE[e.key.toLowerCase()];
	return Boolean(mapped && mapped === binding.code);
}

export function hasOpenModalOrMenu(excludeSelector?: string): boolean {
	if (typeof document === 'undefined') return false;
	const sel = excludeSelector
		? `[role="dialog"]:not(${excludeSelector}), dialog[open], .modal-overlay, [aria-modal="true"]:not(${excludeSelector}), .row-context-menu, .popover-menu.open`
		: '[role="dialog"], dialog[open], .modal-overlay, [aria-modal="true"], .row-context-menu, .popover-menu.open';
	return Boolean(document.querySelector(sel));
}

export function describeBindingValidationError(
	result: Exclude<KeybindingValidationResult, { ok: true }>,
	loc: AppLocale
): string {
	if (result.reason === 'conflict' && result.conflictWith) {
		const target = KEYBINDING_ACTIONS.find((a) => a.id === result.conflictWith);
		const targetLabel = target ? (loc === 'en' ? target.labelEn : target.labelRu) : result.conflictWith;
		return loc === 'en'
			? `Conflicts with "${targetLabel}"`
			: `Конфликт с действием «${targetLabel}»`;
	}
	if (result.reason === 'reserved') {
		return loc === 'en'
			? 'Reserved by browser — choose another modifier combination'
			: 'Сочетание зарезервировано браузером — выберите другую комбинацию';
	}
	if (result.reason === 'needs-modifier') {
		return loc === 'en'
			? 'Shortcut must include Ctrl/Cmd or Alt (or a function key)'
			: 'Сочетание должно включать Ctrl/Cmd или Alt (или F1–F10)';
	}
	return loc === 'en' ? 'Unsupported key' : 'Неподдерживаемая клавиша';
}

export const commandPaletteShortcutHint = derived(keybindingsStore, ($kb) =>
	formatShortcut($kb.commandPalette)
);
