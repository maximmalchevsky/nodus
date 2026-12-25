import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { getClusterAudit, filterAuditEntries, type AuditEntry } from '../lib/api/audit';
import { ApiClientError, invalidateSession, setStoredCsrfToken } from '../lib/api/client';
import AuditView from '../lib/components/audit/AuditView.svelte';
import { buildSectionEntries, matchPaletteEntries, resolvePaletteHref } from '../lib/resources/commandPaletteItems';
import { localeStore } from '../lib/i18n';

let target: HTMLDivElement | undefined;
let app: ReturnType<typeof mount> | undefined;

async function paint() {
	flushSync();
	await tick();
	await Promise.resolve();
	flushSync();
	await Promise.resolve();
	flushSync();
}

beforeEach(() => {
	invalidateSession();
	localeStore.set('en');
});

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	target?.remove();
	target = undefined;
	vi.restoreAllMocks();
	invalidateSession();
	localeStore.set('ru');
});

describe('audit API client and helpers', () => {
	it('ensures session, encodes cluster id, uses no-store, and normalizes items', async () => {
		const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
			const url = String(input);
			if (url === '/api/v1/session') {
				expect(init?.cache).toBe('no-store');
				return new Response(JSON.stringify({ csrfToken: 'tok-1' }), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				});
			}
			expect(url).toBe('/api/v1/clusters/cluster%201/audit');
			expect(init?.method).toBe('GET');
			expect(init?.cache).toBe('no-store');
			return new Response(
				JSON.stringify({
					items: [
						{ timestamp: 2000, action: 'helm/upgrade', resource: 'helm', namespace: 'apps', name: 'gw', outcome: 'accepted', status: 200 },
						{ timestamp: 1000, action: 'scale', resource: 'deployments', namespace: 'apps', name: 'api', outcome: 'unexpected', status: 502 }
					]
				}),
				{ status: 200, headers: { 'Content-Type': 'application/json' } }
			);
		});

		const items = await getClusterAudit('cluster 1');
		expect(fetchSpy).toHaveBeenCalledTimes(2);
		expect(items).toEqual([
			{ timestamp: 2000, action: 'helm/upgrade', resource: 'helm', namespace: 'apps', name: 'gw', outcome: 'accepted', status: 200 },
			{ timestamp: 1000, action: 'scale', resource: 'deployments', namespace: 'apps', name: 'api', outcome: 'unknown', status: 502 }
		]);
	});

	it('retries once on 401 session error', async () => {
		setStoredCsrfToken('expired');
		let auditCalls = 0;
		vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
			const url = String(input);
			if (url === '/api/v1/session') {
				return new Response(JSON.stringify({ csrfToken: 'fresh' }), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				});
			}
			auditCalls++;
			if (auditCalls === 1) {
				return new Response(
					JSON.stringify({ error: { code: 'UNAUTHORIZED', message: 'expired', source: 'session', requestId: 'r1' } }),
					{ status: 401, headers: { 'Content-Type': 'application/json' } }
				);
			}
			return new Response(JSON.stringify({ items: [] }), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			});
		});

		const items = await getClusterAudit('c1');
		expect(items).toEqual([]);
		expect(auditCalls).toBe(2);
	});

	it('filters entries by query tokens and outcome', () => {
		const sample: AuditEntry[] = [
			{ timestamp: 3, action: 'helm/install', resource: 'helm', namespace: 'apps', name: 'web', outcome: 'accepted', status: 200 },
			{ timestamp: 2, action: 'gitops/sync', resource: 'applications', namespace: 'argocd', name: 'api', outcome: 'failed', status: 409 },
			{ timestamp: 1, action: 'scale', resource: 'deployments', namespace: 'apps', name: 'worker', outcome: 'unknown', status: 502 }
		];
		expect(filterAuditEntries(sample, { outcome: 'failed' }).map((e) => e.name)).toEqual(['api']);
		expect(filterAuditEntries(sample, { query: 'apps helm' }).map((e) => e.name)).toEqual(['web']);
		expect(filterAuditEntries(sample, { query: '502', outcome: 'unknown' }).map((e) => e.name)).toEqual(['worker']);
	});
});

describe('AuditView UI and navigation', () => {
	const sampleItems: AuditEntry[] = [
		{ timestamp: Date.UTC(2026, 11, 23, 15, 0, 0), action: 'helm/install', resource: 'helm', namespace: 'apps', name: 'ingress', outcome: 'accepted', status: 200 },
		{ timestamp: Date.UTC(2026, 11, 23, 14, 59, 0), action: 'delete', resource: 'pods', namespace: 'apps', name: 'stuck-pod', outcome: 'failed', status: 403 },
		{ timestamp: Date.UTC(2026, 11, 23, 14, 58, 0), action: 'custom/edit', resource: 'widgets', namespace: '_cluster', name: 'global-w', outcome: 'unknown', status: 502 }
	];

	function mockFetch(handler: (url: string) => Response | Promise<Response>) {
		return vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
			const url = String(input);
			if (url === '/api/v1/session') {
				return new Response(JSON.stringify({ csrfToken: 'tok' }), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				});
			}
			return handler(url);
		});
	}

	it('renders compact localized table, local-vs-external notice, filters, and refresh', async () => {
		let calls = 0;
		mockFetch(() => {
			calls++;
			return new Response(JSON.stringify({ items: sampleItems }), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			});
		});

		target = document.createElement('div');
		document.body.append(target);
		app = mount(AuditView, { target, props: { clusterId: 'c1' } });
		await vi.waitFor(() => {
			flushSync();
			expect(target!.querySelectorAll('tbody tr')).toHaveLength(3);
		});

		expect(calls).toBe(1);
		expect(target.textContent).toContain('Nodus action journal');
		expect(target.textContent).toContain('External Kubernetes changes');
		expect(target.textContent).toContain('apps/ingress');
		expect(target.textContent).toContain('global-w');
		expect(target.textContent).toContain('Accepted');
		expect(target.textContent).toContain('Failed');
		expect(target.textContent).toContain('Unknown');

		// Filter by outcome
		const select = target.querySelector<HTMLSelectElement>('select')!;
		select.value = 'failed';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		await paint();
		expect(target.querySelectorAll('tbody tr')).toHaveLength(1);
		expect(target.textContent).toContain('stuck-pod');

		// Filter by search yielding zero matches
		const input = target.querySelector<HTMLInputElement>('input[type="text"]')!;
		input.value = 'nonexistent-entry';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await paint();
		expect(target.querySelectorAll('tbody tr')).toHaveLength(0);
		expect(target.textContent).toContain('No entries match the current filter.');

		// Reset restores all rows
		const resetBtn = Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.includes('Reset'))!;
		resetBtn.click();
		await paint();
		expect(target.querySelectorAll('tbody tr')).toHaveLength(3);

		// Refresh re-fetches
		const refreshBtn = Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.includes('Refresh'))!;
		refreshBtn.click();
		await vi.waitFor(() => {
			flushSync();
			expect(calls).toBe(2);
		});

		// Switch locale to RU dynamically
		localeStore.set('ru');
		await paint();
		expect(target.textContent).toContain('Журнал действий Nodus');
		expect(target.textContent).toContain('вне Nodus');
		expect(target.textContent).toContain('Принято');
	});

	it('renders empty state cleanly', async () => {
		mockFetch(() => new Response(JSON.stringify({ items: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } }));

		target = document.createElement('div');
		document.body.append(target);
		app = mount(AuditView, { target, props: { clusterId: 'c1' } });
		await vi.waitFor(() => {
			flushSync();
			expect(target!.textContent).toContain('The local journal is empty.');
		});

		expect(target.querySelector('table')).toBeNull();
	});

	it('renders safe localized error state without leaking raw server text', async () => {
		vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
			const url = String(input);
			if (url === '/api/v1/session') {
				return new Response(JSON.stringify({ csrfToken: 'tok' }), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				});
			}
			throw new ApiClientError(503, 'INTERNAL', 'secret-db-path:/var/private/nodus.db');
		});

		target = document.createElement('div');
		document.body.append(target);
		app = mount(AuditView, { target, props: { clusterId: 'c1' } });
		await vi.waitFor(() => {
			flushSync();
			expect(target!.querySelector('[role="alert"]')).not.toBeNull();
		});

		const alert = target.querySelector('[role="alert"]');
		expect(alert?.textContent).toContain('temporarily unavailable');
		expect(alert?.textContent).not.toContain('secret-db-path');
	});

	it('exposes action journal entry in command palette without preserving namespace', () => {
		const sectionsEn = buildSectionEntries('c1', false, 'en');
		const auditEn = sectionsEn.find((e) => e.id === 'section:c1:audit')!;
		expect(auditEn).toMatchObject({
			category: 'section',
			title: 'Nodus action journal',
			href: '/c/c1/audit',
			preserveNamespace: false
		});
		expect(resolvePaletteHref(auditEn, 'c1', 'apps')).toBe('/c/c1/audit');
		expect(matchPaletteEntries(sectionsEn, 'audit journal', 10).map((e) => e.id)).toEqual(['section:c1:audit']);

		const sectionsRu = buildSectionEntries('c1', false, 'ru');
		expect(matchPaletteEntries(sectionsRu, 'журнал действий', 10).map((e) => e.id)).toEqual(['section:c1:audit']);
	});
});
