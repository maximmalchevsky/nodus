import { afterEach, describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { flushSync, mount, unmount } from 'svelte';
import Header from '../lib/components/shell/Header.svelte';
import ResourceTable from '../lib/components/resources/ResourceTable.svelte';
import { getSchema } from '../lib/resources/schemaRegistry';
import { activeClusterId, clustersStore } from '../lib/stores/clusters';
import type { ClusterSummary, RawResource } from '../lib/api/types';

let app: Record<string, any> | undefined;
let target: HTMLDivElement;

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	target?.remove();
	clustersStore.set([]);
	activeClusterId.set(null);
	vi.restoreAllMocks();
});

describe('Top bar and Pods list visual cleanup', () => {
	it('removes decorative fill and border from context-tag while preserving indicator and tooltip', () => {
		const css = readFileSync(resolve(process.cwd(), 'src/lib/styles/nodus.css'), 'utf8');
		const contextTagBlock = css.match(/\.context-tag\s*\{([^}]*)\}/)?.[1] ?? '';
		expect(contextTagBlock).toContain('background: transparent');
		expect(contextTagBlock).toContain('border: 0');
		expect(contextTagBlock).toContain('border-radius: 0');

		const cluster: ClusterSummary = {
			id: 'c1',
			displayName: 'Nodus Demo',
			context: 'nodus-fixture',
			server: 'https://127.0.0.1:8494',
			source: 'mount',
			status: 'connected',
			insecureTLS: false
		};
		clustersStore.set([cluster]);
		activeClusterId.set('c1');

		target = document.createElement('div');
		document.body.append(target);
		app = mount(Header, { target, props: {} });
		flushSync();

		const contextTag = target.querySelector<HTMLElement>('#context-tag');
		expect(contextTag).not.toBeNull();
		expect(contextTag?.getAttribute('title')).toBe('nodus-fixture · 127.0.0.1:8494');
		expect(contextTag?.querySelector('.context-dot.running')).not.toBeNull();
		expect(contextTag?.textContent?.trim()).toBe('nodus-fixture · 127.0.0.1:8494');
	});

	it('applies quiet secondary actions, technical alignment, and Pod hierarchy without altering non-Pod tables', async () => {
		const podsSchema = getSchema('pods');
		const lastRestartCol = podsSchema.columns.find((c) => c.id === 'lastRestart');
		expect(lastRestartCol?.align).toBe('right');

		const podError: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'diag-oomkilled', namespace: 'apps', uid: 'pod-oom' },
			spec: { nodeName: 'node-worker-1', containers: [{ name: 'api' }] },
			status: {
				phase: 'Running',
				containerStatuses: [
					{
						name: 'api',
						ready: false,
						restartCount: 3,
						lastState: { terminated: { finishedAt: new Date(Date.now() - 120_000).toISOString(), exitCode: 137, reason: 'OOMKilled' } },
						state: { terminated: { exitCode: 137, reason: 'OOMKilled' } }
					}
				]
			}
		};

		target = document.createElement('div');
		document.body.append(target);
		app = mount(ResourceTable, {
			target,
			props: {
				kind: 'pods',
				items: [podError],
				loading: false,
				onSelect: vi.fn(),
				onRefresh: vi.fn()
			}
		});
		flushSync();

		expect(target.querySelector('.res-view')).not.toBeNull();
		expect(target.querySelector('.res-table')).not.toBeNull();

		const colBtn = target.querySelector<HTMLButtonElement>('#btn-col-settings')!;
		expect(colBtn.classList.contains('hdr-btn-quiet')).toBe(true);
		expect(colBtn.getAttribute('aria-expanded')).toBe('false');
		colBtn.click();
		flushSync();
		expect(colBtn.getAttribute('aria-expanded')).toBe('true');

		const refreshBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('button')).find(
			(b) => b.textContent?.includes('Обновить')
		)!;
		expect(refreshBtn.classList.contains('hdr-btn-quiet')).toBe(true);
		expect(refreshBtn.disabled).toBe(false);

		expect(target.querySelector('.res-table td.status-error .resource-status-reason')?.textContent).toBe('OOMKilled');
		expect(target.querySelector('.res-table td.status-error .resource-status-reason')?.getAttribute('title')).toBe('OOMKilled');
		expect(target.querySelector('.res-table td.res-col-mono.res-col-muted')?.textContent?.trim()).toBe('apps');
		expect(target.querySelector('.res-table td.res-col-emphasis .tabular-num')?.textContent).toBe('3');

		await unmount(app);
		app = undefined;
		target.remove();

		const deployment: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web', namespace: 'apps', uid: 'dep-1' },
			spec: { replicas: 2 },
			status: { readyReplicas: 0, updatedReplicas: 0, availableReplicas: 0 }
		};
		target = document.createElement('div');
		document.body.append(target);
		app = mount(ResourceTable, {
			target,
			props: {
				kind: 'deployments',
				items: [deployment],
				loading: false,
				onSelect: vi.fn(),
				onRefresh: vi.fn(),
				onCreate: vi.fn()
			}
		});
		flushSync();

		expect(target.querySelector('.res-view')).not.toBeNull();
		expect(target.querySelector('.res-table')).not.toBeNull();

		const createBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('button')).find(
			(b) => b.textContent?.includes('Создать из YAML')
		)!;
		expect(createBtn.classList.contains('hdr-btn')).toBe(true);
		expect(createBtn.classList.contains('hdr-btn-quiet')).toBe(false);
		expect(target.querySelector('#btn-col-settings')?.classList.contains('hdr-btn-quiet')).toBe(true);
		const depRefreshBtn = Array.from(target.querySelectorAll<HTMLButtonElement>('button')).find(
			(b) => b.textContent?.includes('Обновить')
		)!;
		expect(depRefreshBtn.classList.contains('hdr-btn-quiet')).toBe(true);

		expect(target.querySelector('.page-count-badge')?.textContent?.trim()).toBe('1');
		expect(target.querySelector('.page-summary-alert')).toBeNull();
		expect(target.querySelector('.page-summary-line')).toBeNull();
		expect(target.querySelector('.status-filter-bar')?.textContent).toContain('Не готовы');
		expect(target.querySelector('.status-filter-bar')?.textContent).toContain('1');

		expect(target.querySelector('td.res-col-mono.res-col-muted')?.textContent?.trim()).toBe('apps');
		const readyHeader = Array.from(target.querySelectorAll('th')).find((th) => th.textContent?.trim() === 'Ready');
		expect(readyHeader?.getAttribute('style')).toContain('text-align: right');
		expect(target.querySelector('td.status-warn')?.getAttribute('style')).toContain('text-align: right');
	});

	it('distinguishes loading, empty, and single-line no-match search states with recovery and focus restoration', async () => {
		target = document.createElement('div');
		document.body.append(target);
		app = mount(ResourceTable, {
			target,
			props: {
				kind: 'deployments',
				items: [],
				loading: true,
				onSelect: vi.fn(),
				onRefresh: vi.fn()
			}
		});
		flushSync();

		expect(target.querySelector('.res-table-loading[role="status"]')?.textContent).toContain('Загрузка Deployments');
		expect(target.querySelector('.empty-state')).toBeNull();

		await unmount(app);
		app = mount(ResourceTable, {
			target,
			props: {
				kind: 'deployments',
				items: [],
				loading: false,
				onSelect: vi.fn(),
				onRefresh: vi.fn()
			}
		});
		flushSync();

		expect(target.querySelector('.res-table-empty')?.textContent).toContain('Нет объектов Deployments');
		expect(target.querySelector('.res-state-reset')).toBeNull();
		expect(target.querySelector('.page-summary-line')).toBeNull();

		await unmount(app);
		const deployment: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web-frontend', namespace: 'apps', uid: 'dep-web' },
			spec: { replicas: 1 },
			status: { readyReplicas: 1 }
		};
		app = mount(ResourceTable, {
			target,
			props: {
				kind: 'deployments',
				items: [deployment],
				loading: false,
				onSelect: vi.fn(),
				onRefresh: vi.fn()
			}
		});
		flushSync();

		const searchInput = target.querySelector<HTMLInputElement>('#res-search-input')!;
		searchInput.value = 'missing-app';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();

		expect(target.querySelector('.page-count-badge')?.textContent?.trim()).toBe('0/1');
		const noMatch = target.querySelector('.res-table-no-match')!;
		expect(noMatch).not.toBeNull();
		expect(noMatch.querySelector('.res-state-query')?.textContent).toBe('missing-app');
		expect(noMatch.textContent).not.toContain('0 из 1');
		expect(target.querySelector('.sr-only[role="status"]')?.textContent).toContain('missing-app');

		const resetBtn = target.querySelector<HTMLButtonElement>('.res-state-reset')!;
		resetBtn.click();
		flushSync();

		expect(searchInput.value).toBe('');
		expect(document.activeElement).toBe(searchInput);
		expect(target.querySelector('[data-resource-row="dep-web"]')).not.toBeNull();
		expect(target.querySelector('.sr-only[role="status"]')?.textContent).toContain('Фильтр сброшен');

		searchInput.value = 'nope';
		searchInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(target.querySelector('.res-table-no-match')).not.toBeNull();

		searchInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
		flushSync();
		expect(searchInput.value).toBe('');
		expect(document.activeElement).toBe(searchInput);
		expect(target.querySelector('[data-resource-row="dep-web"]')).not.toBeNull();
	});
});
