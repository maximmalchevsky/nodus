import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';

import { getClusterHealth, type HealthSnapshot } from '../../api/clusterHealth';
import HealthView from './HealthView.svelte';
import { localeStore } from '../../i18n';

let target: HTMLDivElement | undefined;
let app: ReturnType<typeof mount> | undefined;

function jsonResponse(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

function allOkSources(): HealthSnapshot['sources'] {
	return {
		nodes: 'ok',
		pods: 'ok',
		deployments: 'ok',
		statefulsets: 'ok',
		jobs: 'ok',
		persistentvolumeclaims: 'ok'
	};
}

async function waitForTick() {
	await new Promise((r) => setTimeout(r, 0));
	flushSync();
}

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	target?.remove();
	target = undefined;
	vi.restoreAllMocks();
	localeStore.set('en');
});

describe('getClusterHealth validation', () => {
	it('accepts valid contract payloads and rejects malformed responses', async () => {
		const valid: HealthSnapshot = {
			asOf: 1766500000000,
			sources: allOkSources(),
			issues: [
				{
					resource: 'nodes',
					namespace: '',
					name: 'node-1',
					uid: 'uid-n1',
					reason: 'NotReady',
					severity: 'critical'
				}
			],
			restarts: [{ namespace: 'apps', name: 'api-0', uid: 'uid-p1', count: 3 }]
		};
		vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse(valid));
		const snap = await getClusterHealth('c 1', new AbortController().signal);
		expect(snap).toEqual(valid);

		// Reject node with non-empty namespace.
		vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
			jsonResponse({
				...valid,
				issues: [{ ...valid.issues[0], namespace: 'default' }]
			})
		);
		await expect(getClusterHealth('c1', new AbortController().signal)).rejects.toMatchObject({
			code: 'INVALID_HEALTH_SUMMARY'
		});
	});
});

describe('HealthView', () => {
	it('renders prioritized issues, filters, exact diagnostic links, restarts, and RU/EN labels', async () => {
		localeStore.set('en');
		const snap: HealthSnapshot = {
			asOf: 1766500000000,
			sources: allOkSources(),
			issues: [
				{
					resource: 'persistentvolumeclaims',
					namespace: 'db',
					name: 'data-0',
					uid: 'pvc-1',
					reason: 'PendingStuck',
					severity: 'warning'
				},
				{
					resource: 'pods',
					namespace: 'apps',
					name: 'api-0',
					uid: 'pod-1',
					reason: 'CrashLoopBackOff',
					severity: 'critical'
				},
				{
					resource: 'nodes',
					namespace: '',
					name: 'worker-1',
					uid: 'node-1',
					reason: 'NotReady',
					severity: 'critical'
				}
			],
			restarts: [
				{ namespace: 'apps', name: 'api-0', uid: 'pod-1', count: 7 },
				{ namespace: 'apps', name: 'steady-0', uid: 'pod-2', count: 2 }
			]
		};
		const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(jsonResponse(snap)));

		target = document.createElement('div');
		document.body.append(target);
		app = mount(HealthView, { target, props: { clusterId: 'c1' } });
		await waitForTick();

		expect(fetchSpy).toHaveBeenCalledWith(
			'/api/v1/clusters/c1/health-summary',
			expect.objectContaining({ cache: 'no-store' })
		);

		const links = Array.from(target.querySelectorAll<HTMLAnchorElement>('[data-health-link]'));
		expect(links.map((a) => a.getAttribute('href'))).toEqual([
			'/c/c1/resources/nodes/_cluster/worker-1',
			'/c/c1/resources/pods/apps/api-0',
			'/c/c1/resources/persistentvolumeclaims/db/data-0'
		]);
		expect(target.textContent).toContain('7 restarts');
		expect(target.textContent).toContain('steady-0');

		// Keyboard navigation across rows.
		links[0].focus();
		links[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
		expect(document.activeElement).toBe(links[1]);

		// Filter by severity.
		const warnBtn = Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Warning');
		expect(warnBtn).toBeDefined();
		warnBtn!.click();
		flushSync();
		expect(target.querySelectorAll('[data-health-link]').length).toBe(1);

		// Switch locale to RU.
		localeStore.set('ru');
		flushSync();
		expect(target.textContent).toContain('Состояние кластера');
		expect(target.textContent).toContain('Предупреждение');
	});

	it('never shows fake healthy when sources are incomplete or unavailable', async () => {
		localeStore.set('en');
		const partial: HealthSnapshot = {
			asOf: 1766500000000,
			sources: {
				nodes: 'ok',
				pods: 'forbidden',
				deployments: 'limit',
				statefulsets: 'ok',
				jobs: 'unavailable',
				persistentvolumeclaims: 'ok'
			},
			issues: [],
			restarts: []
		};
		vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse(partial));

		target = document.createElement('div');
		document.body.append(target);
		app = mount(HealthView, { target, props: { clusterId: 'c1' } });
		await waitForTick();

		expect(target.textContent).not.toContain('No active issues detected');
		expect(target.textContent).toContain('not confirmed');
		expect(target.textContent).toContain('forbidden');
		expect(target.textContent).toContain('limit');
		expect(target.textContent).toContain('unavailable');
	});

	it('shows confirmed healthy only when all six sources are ok and shows safe errors on failure', async () => {
		localeStore.set('en');
		const fetchSpy = vi
			.spyOn(globalThis, 'fetch')
			.mockResolvedValueOnce(
				jsonResponse({
					asOf: 1766500000000,
					sources: allOkSources(),
					issues: [],
					restarts: []
				})
			)
			.mockResolvedValueOnce(
				jsonResponse(
					{ error: { code: 'INTERNAL', message: 'secret-raw-upstream-trace' } },
					503
				)
			);

		target = document.createElement('div');
		document.body.append(target);
		app = mount(HealthView, { target, props: { clusterId: 'c1' } });
		await waitForTick();

		expect(target.textContent).toContain('No active issues detected');

		// Manual refresh hits error; raw upstream message must never appear.
		const refreshBtn = target.querySelector<HTMLButtonElement>('button[aria-label="Refresh health summary"]');
		expect(refreshBtn).not.toBeNull();
		refreshBtn!.click();
		await waitForTick();

		expect(fetchSpy).toHaveBeenCalledTimes(2);
		expect(target.textContent).toContain('currently unavailable');
		expect(target.textContent).not.toContain('secret-raw-upstream-trace');
	});
});

describe('Health scopes and paging', () => {
	async function showSnapshot(data: Partial<HealthSnapshot>) {
		const snapshot: HealthSnapshot = {
			asOf: 1766500000000, sources: allOkSources(), issues: [], restarts: [], ...data
		};
		localeStore.set('en');
		const request = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(jsonResponse(snapshot));
		target = document.createElement('div');
		document.body.append(target);
		app = mount(HealthView, { target, props: { clusterId: 'c1' } });
		await waitForTick();
		const root = target;
		const change = (selector: string, value: string) => {
			const field = root.querySelector<HTMLInputElement | HTMLSelectElement>(selector)!;
			field.value = value;
			field.dispatchEvent(new Event(field instanceof HTMLInputElement ? 'input' : 'change', { bubbles: true }));
			flushSync();
		};
		const click = (label: string, parent = '.health-toolbar') => {
			Array.from(root.querySelectorAll<HTMLButtonElement>(parent + ' button'))
				.find((button) => button.textContent?.trim() === label)!.click();
			flushSync();
		};
		return { root, request, snapshot, change, click };
	}

	it('scopes both lists exactly, including nodes and namespaces visible only in restarts', async () => {
		const { root, change, click, request } = await showSnapshot({
			issues: [
				{ resource: 'nodes', name: 'node-1', uid: 'n', namespace: '', severity: 'critical', reason: 'NotReady' },
				{ resource: 'pods', name: 'api', uid: 'a', namespace: 'apps', severity: 'critical', reason: 'CrashLoopBackOff' },
				{ resource: 'pods', name: 'api', uid: 'b', namespace: 'apps-dev', severity: 'warning', reason: 'NotReady' }
			],
			restarts: [
				{ namespace: 'apps', name: 'api', uid: 'a', count: 8 },
				{ namespace: 'apps-dev', name: 'api', uid: 'b', count: 2 },
				{ namespace: 'infra', name: 'proxy', uid: 'c', count: 1 }
			]
		});
		const names = Array.from(root.querySelectorAll<HTMLOptionElement>('.health-namespace option'), o => o.value);
		expect(names).toEqual(['', '_cluster', 'apps', 'apps-dev', 'infra']);
		change('.health-namespace', 'apps');
		expect(root.querySelectorAll('[data-health-link]')).toHaveLength(1);
		expect(root.querySelector('.health-count-critical .tabular-num')?.textContent).toBe('1');
		expect(root.querySelector('.health-count-warning .tabular-num')?.textContent).toBe('0');
		expect(root.querySelectorAll('.health-restarts tbody tr')).toHaveLength(1);
		expect(root.querySelector('.health-restarts a')?.getAttribute('href')).toBe('/c/c1/resources/pods/apps/api');
		click('Warning');
		change('.health-toolbar select', 'deployments');
		expect(root.querySelector('[data-health-link]')).toBeNull();
		expect(root.querySelector('.health-restarts a')?.textContent).toContain('api');
		click('Reset');
		change('.health-namespace', '_cluster');
		expect(root.querySelectorAll('[data-health-link]')).toHaveLength(1);
		expect(root.querySelector('[data-health-link]')?.textContent).toContain('node-1');
		expect(root.querySelector('.health-restarts')).toBeNull();
		change('.health-namespace', 'infra');
		expect(root.querySelector('.health-restarts a')?.textContent).toContain('proxy');
		expect(root.querySelector('.health-empty-ok')).toBeNull();
		click('Reset');
		change('input[type=search]', 'APPS-Dev api');
		expect(root.querySelectorAll('[data-health-link]')).toHaveLength(1);
		expect(root.querySelectorAll('.health-restarts tbody tr')).toHaveLength(1);
		change('input[type=search]', 'CrashLoopBackOff');
		expect(root.querySelectorAll('[data-health-link]')).toHaveLength(1);
		expect(root.querySelector('.health-no-restarts')).not.toBeNull();
		expect(request).toHaveBeenCalledTimes(1);
	});

	it('keeps the namespace on refresh with missing entries and never infers health from incomplete data', async () => {
		const { root, change, click, request, snapshot } = await showSnapshot({
			restarts: [{ namespace: 'batch', name: 'worker', uid: 'w', count: 2 }]
		});
		change('.health-namespace', 'batch');
		change('input[type=search]', 'WORKER');
		expect(root.querySelector('.health-restarts a')?.textContent).toContain('worker');
		request.mockResolvedValueOnce(jsonResponse({
			...snapshot,
			asOf: snapshot.asOf + 60000,
			sources: { ...snapshot.sources, pods: 'forbidden' },
			restarts: []
		}));
		click('Refresh', '.health-header');
		await waitForTick();
		expect(root.querySelector<HTMLSelectElement>('.health-namespace')?.value).toBe('batch');
		expect(root.querySelector('.health-restarts')).toBeNull();
		expect(root.querySelector('.health-notice-warn')).not.toBeNull();
		expect(root.querySelector('.health-empty-ok')).toBeNull();
		click('Reset');
		expect(root.querySelector<HTMLSelectElement>('.health-namespace')?.value).toBe('');
		expect(root.querySelector('.health-empty-warn')).not.toBeNull();
	});

	it('bounds rendered rows, pages independently, and resets keyboard entry and paging when filtered', async () => {
		const pods = Array.from({ length: 102 }, (_, i) => ({
			uid: 'u' + i, namespace: 'apps', name: 'api-' + String(i).padStart(3, '0')
		}));
		const { root, click, change } = await showSnapshot({
			issues: pods.map(p => ({ ...p, resource: 'pods', severity: 'critical', reason: 'NotReady' })),
			restarts: pods.map((p, i) => ({ ...p, count: 102 - i }))
		});
		const issues = () => root.querySelectorAll<HTMLAnchorElement>('[data-health-link]');
		const restarts = () => root.querySelectorAll('.health-restarts tbody tr');
		expect(issues()).toHaveLength(100);
		expect(restarts()).toHaveLength(100);
		click('Next', 'nav[aria-label="Issues"]');
		expect(issues()).toHaveLength(2);
		expect(issues()[1].textContent).toContain('api-101');
		expect(restarts()).toHaveLength(100);
		click('Next', 'nav[aria-label="Restarts"]');
		expect(restarts()).toHaveLength(2);
		expect(restarts()[1].textContent).toContain('api-101');
		issues()[1].focus();
		flushSync();
		click('Critical');
		expect(issues()).toHaveLength(100);
		expect(issues()[0].tabIndex).toBe(0);
		expect(restarts()).toHaveLength(2);
		change('input[type=search]', 'api-001');
		expect(issues()).toHaveLength(1);
		expect(restarts()).toHaveLength(1);
		expect(issues()[0].tabIndex).toBe(0);
		click('Reset');
		expect(issues()[0].textContent).toContain('api-000');
		expect(restarts()[0].textContent).toContain('api-000');
	});
});
