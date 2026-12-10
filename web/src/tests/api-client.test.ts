import { describe, it, expect, vi, beforeEach } from 'vitest';
import { api, ApiClientError, setStoredCsrfToken, getStoredCsrfToken, ensureSession, invalidateSession } from '../lib/api/client';

describe('API Client & CSRF Token Security', () => {
	beforeEach(() => {
		invalidateSession();
		vi.restoreAllMocks();
	});

	it('should store CSRF token only in memory and fetch via /api/v1/session', async () => {
		const mockFetch = vi.fn().mockResolvedValue({
			ok: true,
			status: 200,
			json: async () => ({ csrfToken: 'secret-csrf-token-123' })
		});
		// @ts-ignore
		globalThis.fetch = mockFetch;

		const token = await ensureSession();
		expect(token).toBe('secret-csrf-token-123');
		expect(getStoredCsrfToken()).toBe('secret-csrf-token-123');
		expect(mockFetch).toHaveBeenCalledWith('/api/v1/session', expect.anything());
	});

	it('should attach X-CSRF-Token header to unsafe PUT requests', async () => {
		setStoredCsrfToken('in-memory-token-abc');

		const mockFetch = vi.fn().mockResolvedValue({
			ok: true,
			status: 200,
			headers: new Headers({ 'content-type': 'application/json' }),
			json: async () => ({ theme: 'dark', density: 'compact' })
		});
		// @ts-ignore
		globalThis.fetch = mockFetch;

		await api.updateSettings({ theme: 'dark', density: 'compact' });

		expect(mockFetch).toHaveBeenCalledTimes(1);
		const call = mockFetch.mock.calls[0];
		expect(call[0]).toBe('/api/v1/settings');
		expect(call[1].method).toBe('PUT');
		const headers = call[1].headers as Headers;
		expect(headers.get('X-CSRF-Token')).toBe('in-memory-token-abc');
	});

	it('should refresh session token once and retry request if backend returned 401 (e.g. after backend restart)', async () => {
		setStoredCsrfToken('old-stale-token');

		const mockFetch = vi.fn()
			// 1. Initial PUT fails with 401 unauthorized
			.mockResolvedValueOnce({
				ok: false,
				status: 401,
				statusText: 'Unauthorized',
				text: async () => JSON.stringify({ error: { code: 'UNAUTHORIZED', message: 'Session expired' } }),
				headers: new Headers({ 'content-type': 'application/json' })
			})
			// 2. ensureSession(true) fetches fresh session
			.mockResolvedValueOnce({
				ok: true,
				status: 200,
				json: async () => ({ csrfToken: 'new-refreshed-token' })
			})
			// 3. Retried PUT succeeds with fresh token
			.mockResolvedValueOnce({
				ok: true,
				status: 200,
				headers: new Headers({ 'content-type': 'application/json' }),
				json: async () => ({ theme: 'light', density: 'comfortable' })
			});
		// @ts-ignore
		globalThis.fetch = mockFetch;

		const res = await api.updateSettings({ theme: 'light', density: 'comfortable' });

		expect(res).toEqual({ theme: 'light', density: 'comfortable' });
		expect(mockFetch).toHaveBeenCalledTimes(3);

		// Verify third call used the new token
		const thirdCall = mockFetch.mock.calls[2];
		const headers = thirdCall[1].headers as Headers;
		expect(headers.get('X-CSRF-Token')).toBe('new-refreshed-token');
	});

	it('should parse error response with code, message and requestId', async () => {
		const errorBody = {
			error: {
				code: 'FORBIDDEN',
				message: 'Недостаточно прав для чтения Pods',
				requestId: 'req-xyz-789'
			}
		};

		const mockFetch = vi.fn().mockResolvedValue({
			ok: false,
			status: 403,
			statusText: 'Forbidden',
			text: async () => JSON.stringify(errorBody),
			headers: new Headers({ 'content-type': 'application/json' })
		});
		// @ts-ignore
		globalThis.fetch = mockFetch;

		try {
			await api.getClusters();
			expect.fail('Should have thrown an error');
		} catch (err: any) {
			expect(err).toBeInstanceOf(ApiClientError);
			expect(err.status).toBe(403);
			expect(err.code).toBe('FORBIDDEN');
			expect(err.message).toBe('Недостаточно прав для чтения Pods');
			expect(err.requestId).toBe('req-xyz-789');
		}
	});

	it('should paginate getAllResources until continue token is empty', async () => {
		const mockFetch = vi.fn()
			.mockResolvedValueOnce({
				ok: true,
				status: 200,
				headers: new Headers({ 'content-type': 'application/json' }),
				json: async () => ({
					items: [{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'pod-1' } }],
					resourceVersion: '10',
					continue: 'cont-token-1'
				})
			})
			.mockResolvedValueOnce({
				ok: true,
				status: 200,
				headers: new Headers({ 'content-type': 'application/json' }),
				json: async () => ({
					items: [{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'pod-2' } }],
					resourceVersion: '11',
					continue: ''
				})
			});
		// @ts-ignore
		globalThis.fetch = mockFetch;

		const result = await api.getAllResources('c1', 'pods', '*');

		expect(mockFetch).toHaveBeenCalledTimes(2);
		expect(result.items).toHaveLength(2);
		expect(result.items[0].metadata.name).toBe('pod-1');
		expect(result.items[1].metadata.name).toBe('pod-2');
		expect(result.resourceVersion).toBe('11');
	});
});
