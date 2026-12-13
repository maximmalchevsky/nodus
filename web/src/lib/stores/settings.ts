import { get, writable } from 'svelte/store';
import { api, ApiClientError } from '../api/client';
import type { Settings } from '../api/types';
import { localeStore, tr } from '../i18n';

const STORAGE_KEY_THEME = 'nodus_theme';
const STORAGE_KEY_DENSITY = 'nodus_density';

function getInitialSettings(): Settings {
	if (
		typeof window === 'undefined' ||
		typeof localStorage === 'undefined' ||
		typeof localStorage.getItem !== 'function'
	) {
		return { theme: 'system', density: 'comfortable' };
	}
	try {
		const theme = (localStorage.getItem(STORAGE_KEY_THEME) as Settings['theme']) || 'system';
		const density = (localStorage.getItem(STORAGE_KEY_DENSITY) as Settings['density']) || 'comfortable';
		return {
			theme: theme === 'light' || theme === 'dark' || theme === 'system' ? theme : 'system',
			density: density === 'compact' || density === 'comfortable' ? density : 'comfortable'
		};
	} catch {
		return { theme: 'system', density: 'comfortable' };
	}
}

export const settingsStore = writable<Settings>(getInitialSettings());
export const settingsError = writable<string | null>(null);
export const settingsLoading = writable<boolean>(false);

export function applyThemeAndDensity(settings: Settings): void {
	if (typeof document === 'undefined') return;

	let effectiveTheme: 'light' | 'dark' = 'dark';
	if (settings.theme === 'system') {
		const prefersDark =
			typeof window !== 'undefined' &&
			typeof window.matchMedia === 'function' &&
			window.matchMedia('(prefers-color-scheme: dark)').matches;
		effectiveTheme = prefersDark ? 'dark' : 'light';
	} else {
		effectiveTheme = settings.theme;
	}

	document.documentElement.setAttribute('data-theme', effectiveTheme);
	document.documentElement.setAttribute('data-density', settings.density);
}

export async function initSettings(): Promise<void> {
	if (typeof window === 'undefined') return;

	// Initial apply from cache
	const initial = getInitialSettings();
	applyThemeAndDensity(initial);

	// Watch system theme change if theme is system
	if (typeof window.matchMedia === 'function') {
		const mediaQuery = window.matchMedia('(prefers-color-scheme: dark)');
		const handleMediaChange = () => {
			settingsStore.update((s) => {
				if (s.theme === 'system') {
					applyThemeAndDensity(s);
				}
				return s;
			});
		};
		mediaQuery.addEventListener('change', handleMediaChange);
	}

	// Load from API
	try {
		const serverSettings = await api.getSettings();
		settingsStore.set(serverSettings);
		applyThemeAndDensity(serverSettings);

		// Cache to localStorage
		if (typeof localStorage !== 'undefined' && typeof localStorage.setItem === 'function') {
			localStorage.setItem(STORAGE_KEY_THEME, serverSettings.theme);
			localStorage.setItem(STORAGE_KEY_DENSITY, serverSettings.density);
		}
	} catch (err) {
		// Keep local cache if offline or server not ready
	}
}

export async function saveSettings(newSettings: Settings): Promise<boolean> {
	settingsLoading.set(true);
	settingsError.set(null);

	// Optimistic UI state
	applyThemeAndDensity(newSettings);

	try {
		const saved = await api.updateSettings(newSettings);
		settingsStore.set(saved);
		applyThemeAndDensity(saved);

		if (typeof localStorage !== 'undefined' && typeof localStorage.setItem === 'function') {
			localStorage.setItem(STORAGE_KEY_THEME, saved.theme);
			localStorage.setItem(STORAGE_KEY_DENSITY, saved.density);
		}
		return true;
	} catch (err) {
		let msg = tr(get(localeStore), 'Не удалось сохранить настройки на сервере', 'Failed to save settings on server');
		if (err instanceof ApiClientError) {
			msg = `${msg}: ${err.message}`;
		}
		settingsError.set(msg);

		// Roll back to previous server state if failed
		try {
			const current = await api.getSettings();
			settingsStore.set(current);
			applyThemeAndDensity(current);
		} catch {
			// ignore rollback error
		}
		return false;
	} finally {
		settingsLoading.set(false);
	}
}
