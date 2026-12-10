import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ClustersPage from '../routes/clusters/+page.svelte';
import { clustersStore, clustersLoading, clustersError, deleteCluster } from '../lib/stores/clusters';
import type { ClusterSummary } from '../lib/api/types';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('../lib/stores/clusters', async () => {
	const { writable } = await import('svelte/store');
	return {
		clustersStore: writable<ClusterSummary[]>([]), clustersLoading: writable(false), clustersError: writable<string | null>(null),
		activeClusterId: writable<string | null>(null), loadClusters: vi.fn(async () => []), deleteCluster: vi.fn(async () => true)
	};
});
const cluster: ClusterSummary = { id: 'test-connection', displayName: 'Test cluster', context: 'context', server: 'https://api.example.test:6443', source: 'upload', status: 'connected', insecureTLS: false };
let app: Record<string, any> | undefined;
let target: HTMLDivElement;
beforeEach(() => {
	vi.clearAllMocks(); clustersStore.set([cluster]); clustersLoading.set(false); clustersError.set(null);
	target = document.createElement('div'); document.body.append(target);
});
afterEach(async () => { if (app) await unmount(app); app = undefined; target.remove(); });
async function start() { app = mount(ClustersPage, { target }); flushSync(); await tick(); flushSync(); }

describe('Concise connections screen', () => {
	it('shows a compact identity and neutral actions without the old descriptive block', async () => {
		await start();
		expect(target.querySelector('h1')?.textContent).toBe('Подключения');
		expect(target.querySelector('.page-subtitle')).toBeNull();
		expect(target.querySelector('.connection-name')?.textContent).toBe('Test cluster');
		expect(target.querySelector('.connection-status')?.textContent).toBe('Подключён');
		expect(target.querySelector('.connection-endpoint')?.textContent).toBe(cluster.server);
		expect(target.querySelector('a[href="/clusters/add"]')?.textContent?.trim()).toBe('Добавить');
		expect(target.querySelector('a[href="/c/test-connection/resources/pods"]')?.textContent).toBe('Открыть');
		expect(target.querySelector('a[href="/clusters/test-connection/connection"]')?.textContent).toBe('Параметры');
		expect(target.querySelector('.connection-row .btn-primary')).toBeNull();
		expect(target.textContent).not.toMatch(/Локально сохранённые|API Сервер:|Источник:|Проверка CA включена/);
	});
	it('requires explicit confirmation and allows cancellation without deleting', async () => {
		await start(); (target.querySelector('.connection-delete') as HTMLButtonElement).click(); flushSync();
		const dialog = document.querySelector('[role="dialog"]')!;
		expect(dialog.textContent).toContain('Удалить подключение?');
		expect(dialog.textContent).toContain('Кластер не будет изменён.');
		expect(deleteCluster).not.toHaveBeenCalled();
		[...dialog.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Отмена')!.click(); flushSync();
		expect(document.querySelector('[role="dialog"]')).toBeNull();
		expect(deleteCluster).not.toHaveBeenCalled();
	});
	it('does not hide a failed local deletion behind a closed dialog', async () => {
		vi.mocked(deleteCluster).mockResolvedValueOnce(false);
		await start(); (target.querySelector('.connection-delete') as HTMLButtonElement).click(); flushSync();
		[...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent?.trim() === 'Удалить')!.click();
		await tick(); await Promise.resolve(); flushSync();
		expect(deleteCluster).toHaveBeenCalledWith(cluster.id);
		expect(document.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain('Не удалось удалить');
	});
	it('uses a short empty state', async () => {
		clustersStore.set([]); await start();
		expect(target.textContent).toContain('Нет подключений');
		expect(target.textContent).toContain('Добавьте kubeconfig.');
		expect(target.textContent).not.toContain('В Nodus пока не добавлено');
	});
	it('retains the insecure TLS warning without the metadata block', async () => {
		clustersStore.set([{ ...cluster, insecureTLS: true }]); await start();
		expect(target.querySelector('.connection-warning')?.textContent).toBe('TLS без проверки');
	});
});
