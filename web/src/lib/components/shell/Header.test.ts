import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';

const mocks = vi.hoisted(() => ({
	pageUrl: null as URL | null,
	pageParams: {} as Record<string, string>,
	goto: vi.fn(),
	bellMounts: [] as string[]
}));

vi.mock('$app/navigation', () => ({ goto: mocks.goto }));
vi.mock('../notifications/NotificationBell.svelte', () => ({
	default: (anchor: Node, props: { clusterId: string }) => {
		mocks.bellMounts.push(props.clusterId);
		const el = document.createElement('span');
		el.setAttribute('data-testid', 'notification-bell-mock');
		el.setAttribute('data-cluster-id', props.clusterId);
		el.textContent = `bell:${props.clusterId}`;
		anchor.parentNode?.insertBefore(el, anchor);
	}
}));
vi.mock('$app/state', async () => {
	const { SvelteURL } = await import('svelte/reactivity');
	mocks.pageUrl = new SvelteURL('http://localhost/clusters');
	return {
		page: {
			get url() {
				return mocks.pageUrl!;
			},
			get params() {
				return mocks.pageParams;
			}
		}
	};
});

import Header, { formatClusterOptionLabels, resolveClusterSwitchPath, resolveNamespaceChangePath } from './Header.svelte';
import { activeClusterId, clustersStore } from '../../stores/clusters';
import { localeStore } from '../../i18n';
import type { ClusterSummary } from '../../api/types';

function makeCluster(overrides: Partial<ClusterSummary> & { id: string }): ClusterSummary {
	return {
		displayName: '',
		context: '',
		server: '',
		source: 'upload',
		insecureTLS: false,
		status: 'unknown',
		...overrides
	};
}

let target: HTMLDivElement | undefined;
let app: ReturnType<typeof mount> | undefined;

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	target?.remove();
	target = undefined;
	mocks.goto.mockReset();
	mocks.bellMounts.length = 0;
	mocks.pageParams = {};
	if (mocks.pageUrl) mocks.pageUrl.href = 'http://localhost/clusters';
	activeClusterId.set(null);
	clustersStore.set([]);
	localeStore.set('ru');
});

describe('resolveClusterSwitchPath', () => {
	it('preserves cluster section routes and drops query strings', () => {
		expect(resolveClusterSwitchPath('b', '/c/a')).toBe('/c/b');
		expect(resolveClusterSwitchPath('b', '/c/a/')).toBe('/c/b');
		expect(resolveClusterSwitchPath('b', '/c/a/topology?ns=prod')).toBe('/c/b/topology');
		expect(resolveClusterSwitchPath('b', '/c/a/health?ns=prod')).toBe('/c/b/health');
		expect(resolveClusterSwitchPath('b', '/c/a/health/')).toBe('/c/b/health');
		expect(resolveClusterSwitchPath('b', '/c/a/certificates/?ns=default')).toBe('/c/b/certificates');
		expect(resolveClusterSwitchPath('b', '/c/a/audit?outcome=failed&q=helm')).toBe('/c/b/audit');
		expect(resolveClusterSwitchPath('b', '/c/a/audit/')).toBe('/c/b/audit');
		expect(resolveClusterSwitchPath('b', '/c/a/port-forward?x=1')).toBe('/c/b/port-forward');
		expect(resolveClusterSwitchPath('b', '/c/a/logs')).toBe('/c/b/logs');
		expect(resolveClusterSwitchPath('b', '/c/a/logs/?ns=apps&pod=web&container=app')).toBe('/c/b/logs');
		expect(resolveClusterSwitchPath('b', '/c/a/api')).toBe('/c/b/api');
	});

	it('preserves built-in resource lists and drops detail namespace, name, and query', () => {
		expect(resolveClusterSwitchPath('b', '/c/a/resources/deployments')).toBe('/c/b/resources/deployments');
		expect(resolveClusterSwitchPath('b', '/c/a/resources/deployments?ns=team-a')).toBe('/c/b/resources/deployments');
		expect(
			resolveClusterSwitchPath('b', '/c/a/resources/deployments/prod/web-api?tab=logs&container=app')
		).toBe('/c/b/resources/deployments');
		expect(resolveClusterSwitchPath('b', '/c/a/resources/nodes/_cluster/worker-1')).toBe('/c/b/resources/nodes');
		expect(resolveClusterSwitchPath('b', '/c/a/resources/secrets/prod/db-pass?tab=yaml')).toBe('/c/b/resources/secrets');
	});

	it('preserves validated generic API resource lists and drops detail segments', () => {
		expect(resolveClusterSwitchPath('b', '/c/a/api/_core/v1/pods')).toBe('/c/b/api/_core/v1/pods');
		expect(
			resolveClusterSwitchPath('b', '/c/a/api/cert-manager.io/v1/certificates/prod/edge-tls?ns=prod')
		).toBe('/c/b/api/cert-manager.io/v1/certificates');
	});

	it('falls back to pods for non-cluster, unknown, or unsafe paths', () => {
		expect(resolveClusterSwitchPath('b', '/clusters')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/settings')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/clusters/add')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/clusters/a/connection')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '//evil.com/c/a/topology')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', 'https://evil.com/c/a/topology')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/c/a/resources/..%2f..%2fsettings')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/c/a/resources/not-a-kind')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/c/a/resources/pods/ns/name/extra')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/c/a/api/..%2fetc/v1/passwd')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/c/a/api/bad..group/v1/items')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/c/a/topology\\..\\secrets')).toBe('/c/b/resources/pods');
		expect(resolveClusterSwitchPath('b', '/c/%E0%A4%A/topology')).toBe('/c/b/resources/pods');
	});

	it('encodes target cluster id and rejects sentinel target ids', () => {
		expect(resolveClusterSwitchPath('cluster b/1', '/c/a/topology')).toBe('/c/cluster%20b%2F1/topology');
		expect(resolveClusterSwitchPath('cluster b/1', '/c/a/audit?q=1')).toBe('/c/cluster%20b%2F1/audit');
		expect(resolveClusterSwitchPath('', '/c/a/topology')).toBe('/clusters');
		expect(resolveClusterSwitchPath('__all__', '/c/a/topology')).toBe('/clusters');
		expect(resolveClusterSwitchPath('..', '/c/a/topology')).toBe('/clusters');
	});
});

describe('Header audit breadcrumb and cluster switch', () => {
	it('renders localized /audit breadcrumbs and keeps /audit without old query on cluster change', () => {
		vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ environment: '', protected: false }), { status: 200 }));
		clustersStore.set([
			makeCluster({ id: 'c1', displayName: 'Cluster A', context: 'ctx-a', server: 'https://a:6443', status: 'connected' }),
			makeCluster({ id: 'c2', displayName: 'Cluster B', context: 'ctx-b', server: 'https://b:6443', status: 'connected' })
		]);
		activeClusterId.set('c1');
		mocks.pageParams = { id: 'c1' };
		mocks.pageUrl!.href = 'http://localhost/c/c1/audit?ns=apps&outcome=failed';
		localeStore.set('en');

		target = document.createElement('div');
		document.body.append(target);
		app = mount(Header, { target });
		flushSync();

		expect(target.textContent).toContain('Action journal');
		expect(target.querySelector('a[href="/c/c1"]')).not.toBeNull();

		localeStore.set('ru');
		flushSync();
		expect(target.textContent).toContain('Журнал действий');

		const select = target.querySelector<HTMLSelectElement>('select#cluster-select');
		expect(select).not.toBeNull();
		select!.value = 'c2';
		select!.dispatchEvent(new Event('change', { bubbles: true }));
		expect(mocks.goto).toHaveBeenCalledWith('/c/c2/audit');
	});

	it('renders localized /health breadcrumbs, switches to /c/:id/health, and scopes NotificationBell to /c/:id routes', async () => {
		vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify({ environment: '', protected: false }), { status: 200 }));
		clustersStore.set([
			makeCluster({ id: 'c1', displayName: 'Cluster A', context: 'ctx-a', server: 'https://a:6443', status: 'connected' }),
			makeCluster({ id: 'c2', displayName: 'Cluster B', context: 'ctx-b', server: 'https://b:6443', status: 'connected' })
		]);
		activeClusterId.set('c1');
		mocks.pageParams = { id: 'c1' };
		mocks.pageUrl!.href = 'http://localhost/c/c1/health?ns=apps';
		localeStore.set('en');

		target = document.createElement('div');
		document.body.append(target);
		app = mount(Header, { target });
		flushSync();

		expect(target.textContent).toContain('Cluster health');
		expect(target.querySelector('a[href="/c/c1"]')).not.toBeNull();
		expect(target.querySelector('[data-testid="notification-bell-mock"]')?.getAttribute('data-cluster-id')).toBe('c1');

		localeStore.set('ru');
		flushSync();
		expect(target.textContent).toContain('Состояние кластера');

		const select = target.querySelector<HTMLSelectElement>('select#cluster-select');
		expect(select).not.toBeNull();
		select!.value = 'c2';
		select!.dispatchEvent(new Event('change', { bubbles: true }));
		expect(mocks.goto).toHaveBeenCalledWith('/c/c2/health');

		// Non-cluster route (/clusters/:id/connection) must NOT mount NotificationBell even with page.params.id set.
		await unmount(app);
		app = undefined;
		target.remove();
		mocks.bellMounts.length = 0;
		mocks.pageParams = { id: 'c1' };
		mocks.pageUrl!.href = 'http://localhost/clusters/c1/connection';
		target = document.createElement('div');
		document.body.append(target);
		app = mount(Header, { target });
		flushSync();
		expect(target.querySelector('[data-testid="notification-bell-mock"]')).toBeNull();
		expect(mocks.bellMounts).toEqual([]);
	});
});

describe('formatClusterOptionLabels', () => {
	it('keeps unique cluster labels concise', () => {
		const labels = formatClusterOptionLabels([
			makeCluster({ id: '1', displayName: 'prod', context: 'prod-ctx', server: 'https://a:6443' }),
			makeCluster({ id: '2', displayName: 'staging', context: 'stg-ctx', server: 'https://b:6443' })
		]);
		expect(labels.get('1')).toBe('prod');
		expect(labels.get('2')).toBe('staging');
	});

	it('distinguishes same-name contexts by server host, then context/path, then id', () => {
		const byHost = formatClusterOptionLabels([
			makeCluster({ id: '1', displayName: 'default', context: 'default', server: 'https://127.0.0.1:6443' }),
			makeCluster({ id: '2', displayName: 'default', context: 'default', server: 'https://127.0.0.1:7443' })
		]);
		expect(byHost.get('1')).toBe('default (127.0.0.1:6443)');
		expect(byHost.get('2')).toBe('default (127.0.0.1:7443)');

		const byCtxAndPath = formatClusterOptionLabels([
			makeCluster({ id: '1', displayName: 'prod', context: 'eu', server: 'https://proxy.local:6443' }),
			makeCluster({ id: '2', displayName: 'prod', context: 'us', server: 'https://proxy.local:6443' }),
			makeCluster({ id: '3', displayName: 'prod', context: 'prod', server: 'https://edge.local:6443/a' }),
			makeCluster({ id: '4', displayName: 'prod', context: 'prod', server: 'https://edge.local:6443/b' })
		]);
		expect(byCtxAndPath.get('1')).toBe('prod (eu · proxy.local:6443)');
		expect(byCtxAndPath.get('2')).toBe('prod (us · proxy.local:6443)');
		expect(byCtxAndPath.get('3')).toBe('prod (edge.local:6443/a)');
		expect(byCtxAndPath.get('4')).toBe('prod (edge.local:6443/b)');

		const byId = formatClusterOptionLabels([
			makeCluster({ id: '12345678-aaa', displayName: 'same', context: 'same', server: 'https://k8s.local:6443' }),
			makeCluster({ id: '12345678-bbb', displayName: 'same', context: 'same', server: 'https://k8s.local:6443' })
		]);
		expect(byId.get('12345678-aaa')).toBe('same (k8s.local:6443 · 12345678-aaa)');
		expect(byId.get('12345678-bbb')).toBe('same (k8s.local:6443 · 12345678-bbb)');
	});
});

describe('resolveNamespaceChangePath', () => {
	it('removes pod and container params only on /c/:id/logs routes when changing namespace', () => {
		expect(
			resolveNamespaceChangePath(
				'http://localhost/c/c1/logs?ns=apps&pod=web-1&container=frontend',
				'default'
			)
		).toBe('/c/c1/logs?ns=default');
		expect(
			resolveNamespaceChangePath(
				'http://localhost/c/prod%2F1/logs/?ns=apps&pod=web-1&container=frontend',
				'*'
			)
		).toBe('/c/prod%2F1/logs/');
		expect(
			resolveNamespaceChangePath(
				'http://localhost/c/c1/resources/pods/apps/web-1?tab=logs&container=frontend&pod=web-1',
				'default'
			)
		).toBe('/c/c1/resources/pods/apps/web-1?tab=logs&container=frontend&pod=web-1&ns=default');
	});
});
