import { describe, it, expect, vi, beforeEach } from 'vitest';
import { get } from 'svelte/store';
import { settingsStore, settingsError, applyThemeAndDensity, saveSettings } from '../lib/stores/settings';
import { api, ApiClientError, setStoredCsrfToken } from '../lib/api/client';

describe('Settings Store & Error Rollback', () => {
	beforeEach(() => {
		setStoredCsrfToken('test-csrf-token');
		settingsError.set(null);
		vi.restoreAllMocks();
	});

	it('should apply data-theme and data-density to documentElement', () => {
		const docElement = document.documentElement;

		applyThemeAndDensity({ theme: 'light', density: 'compact' });
		expect(docElement.getAttribute('data-theme')).toBe('light');
		expect(docElement.getAttribute('data-density')).toBe('compact');

		applyThemeAndDensity({ theme: 'dark', density: 'comfortable' });
		expect(docElement.getAttribute('data-theme')).toBe('dark');
		expect(docElement.getAttribute('data-density')).toBe('comfortable');
	});

	it('should roll back and return false if saving settings fails', async () => {
		settingsStore.set({ theme: 'light', density: 'comfortable' });

		// Mock updateSettings failure
		vi.spyOn(api, 'updateSettings').mockRejectedValue(
			new ApiClientError(500, 'INTERNAL', 'Disk failure')
		);
		// Mock getSettings to return original state
		vi.spyOn(api, 'getSettings').mockResolvedValue({ theme: 'light', density: 'comfortable' });

		const success = await saveSettings({ theme: 'dark', density: 'compact' });

		expect(success).toBe(false);
		expect(get(settingsError)).toContain('Disk failure');
		// Store should be rolled back to original
		expect(get(settingsStore).theme).toBe('light');
	});

	it('should return true and update store on successful save', async () => {
		vi.spyOn(api, 'updateSettings').mockResolvedValue({
			theme: 'dark',
			density: 'compact'
		});

		const success = await saveSettings({ theme: 'dark', density: 'compact' });

		expect(success).toBe(true);
		expect(get(settingsError)).toBeNull();
		expect(get(settingsStore)).toEqual({ theme: 'dark', density: 'compact' });
	});
});
