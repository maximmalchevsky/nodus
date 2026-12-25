import { afterEach, describe, expect, it, vi } from 'vitest';
import { recallHealthFilters, rememberHealthFilters, type HealthFilters } from './healthNavigation';

function filters(query: string): HealthFilters {
	return { query, namespaceFilter: 'private-ns', severityFilter: 'warning', resourceFilter: 'pods' };
}

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('health page history', () => {
	it('captures only an opaque token and keeps independent filters per entry and cluster', () => {
		const setItem = vi.fn();
		vi.stubGlobal('localStorage', { setItem });
		vi.stubGlobal('sessionStorage', { setItem });
		const first = filters('private-pod');
		const token = rememberHealthFilters('prod', first);
		first.query = 'later-search';
		const later = rememberHealthFilters('prod', first);

		expect(token).toMatch(/^[a-f0-9-]{36}$/i);
		expect(token).not.toBe(later);
		expect(recallHealthFilters('prod', token)).toEqual(filters('private-pod'));
		expect(recallHealthFilters('prod', later)).toEqual(filters('later-search'));
		expect(recallHealthFilters('staging', token)).toBeUndefined();
		expect(recallHealthFilters('prod', 'unknown')).toBeUndefined();
		expect(setItem).not.toHaveBeenCalled();
	});

	it('evicts the oldest entry after 60 captures, retaining the newest 60', () => {
		const tokens = Array.from({ length: 61 }, (_, i) => rememberHealthFilters('a', filters(String(i))));
		expect(recallHealthFilters('a', tokens[0])).toBeUndefined();
		expect(recallHealthFilters('a', tokens[1])).toEqual(filters('1'));
		expect(recallHealthFilters('a', tokens[60])).toEqual(filters('60'));
	});

	it('leaves navigation available when UUID generation is unavailable', () => {
		vi.stubGlobal('crypto', {});
		expect(rememberHealthFilters('prod', filters('private-pod'))).toBeNull();
		expect(recallHealthFilters('prod', null)).toBeUndefined();
	});
});
