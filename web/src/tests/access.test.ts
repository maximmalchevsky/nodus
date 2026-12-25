import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { get } from 'svelte/store';
import Harness from './ComponentHarness.svelte';
import { resolveNamespaceChangePath } from '../lib/components/shell/Header.svelte';
import { ApiClientError, api } from '../lib/api/client';
import AccessView from '../lib/components/access/AccessView.svelte';
import * as client from '../lib/api/client';
import * as accessApi from '../lib/api/access';
import {
	accessErrorMessage,
	getAccess,
	isValidAccessNamespace,
	validateAccessSnapshot,
	type AccessSnapshot
} from '../lib/api/access';
import {
	bindingsForPod,
	degradedSources,
	filterAccessPods,
	formatApiGroups,
	policyCoverageState
} from '../lib/resources/accessModel';
import {
	activeClusterId,
	activeResourceCount,
	availableNamespacesStore,
	isCurrentResourceClusterScoped,
	namespacesForbiddenStore
} from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const gotoMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock('$app/navigation', () => ({ goto: gotoMock }));

const AS_OF = 1_700_000_000_000;

function makeSnapshot(overrides: Partial<AccessSnapshot> = {}): AccessSnapshot {
	return {
		namespace: 'apps',
		asOf: AS_OF,
		pods: [
			{
				name: 'web-frontend-7f98d',
				serviceAccount: 'frontend-sa',
				hostNetwork: true,
				ingress: ['default-deny-ingress'],
				egress: ['frontend-egress']
			},
			{
				name: 'backend-api-54a8b',
				serviceAccount: 'backend-sa',
				hostNetwork: false,
				ingress: ['allow-backend-ingress', 'default-deny-ingress'],
				egress: []
			}
		],
		policies: [
			{
				name: 'default-deny-ingress',
				selector: '{}',
				types: ['Ingress'],
				ingress: [],
				egress: []
			},
			{
				name: 'allow-backend-ingress',
				selector: 'app=backend',
				types: ['Ingress'],
				ingress: [{ peers: ['podSelector: app=frontend'], ports: ['TCP/8080'] }],
				egress: []
			},
			{
				name: 'frontend-egress',
				selector: 'app=frontend',
				types: ['Egress'],
				ingress: [],
				egress: [{ peers: [], ports: [] }]
			}
		],
		bindings: [
			{
				name: 'frontend-rb',
				kind: 'RoleBinding',
				roleKind: 'ClusterRole',
				roleName: 'view-pods',
				subjects: ['frontend-sa'],
				resolved: true,
				rules: [
					{
						verbs: ['get', 'list'],
						apiGroups: ['', '*'],
						resources: ['configmaps'],
						resourceNames: ['app-cfg'],
						nonResourceURLs: ['/healthz']
					}
				]
			},
			{
				name: 'backend-unresolved',
				kind: 'RoleBinding',
				roleKind: 'Role',
				roleName: 'backend-role',
				subjects: ['backend-sa'],
				resolved: false,
				rules: []
			}
		],
		sources: {
			policies: 'ok',
			roleBindings: 'ok',
			clusterRoleBindings: 'ok',
			roles: 'ok',
			clusterRoles: 'ok'
		},
		...overrides
	};
}

function deferred<T>() {
	let resolve!: (value: T | PromiseLike<T>) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

let container: HTMLDivElement;
let app: ReturnType<typeof mount> | undefined;

async function paint() {
	for (let i = 0; i < 6; i++) await Promise.resolve();
	flushSync();
	await tick();
	flushSync();
}

beforeEach(() => {
	vi.clearAllMocks();
	setLocale('en');
	activeClusterId.set(null);
	isCurrentResourceClusterScoped.set(true);
	activeResourceCount.set(99);
	availableNamespacesStore.set(['stale-ns']);
	namespacesForbiddenStore.set(true);
	container = document.createElement('div');
	document.body.append(container);
	vi.spyOn(api, 'getAllResources').mockResolvedValue({
		items: [
			{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } },
			{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'default' } }
		],
		resourceVersion: '1'
	});
});

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	container?.remove();
	activeClusterId.set(null);
	isCurrentResourceClusterScoped.set(false);
	activeResourceCount.set(null);
	availableNamespacesStore.set([]);
	namespacesForbiddenStore.set(false);
	resetLocaleForTests();
	vi.restoreAllMocks();
});

describe('access API validation and model', () => {
	it('validates namespaces, URL encoding, and strict snapshot shape', async () => {
		expect(isValidAccessNamespace('apps')).toBe(true);
		expect(isValidAccessNamespace('*')).toBe(false);
		expect(isValidAccessNamespace('_cluster')).toBe(false);
		expect(isValidAccessNamespace('Bad_NS')).toBe(false);

		const reqSpy = vi.spyOn(client, 'request').mockResolvedValueOnce(makeSnapshot());
		const ac = new AbortController();
		await getAccess('prod/1', 'apps', ac.signal);
		expect(reqSpy).toHaveBeenCalledWith('/api/v1/clusters/prod%2F1/access?namespace=apps', { signal: ac.signal });

		const bad: unknown[] = [
			null,
			{ ...makeSnapshot(), namespace: 'other' },
			{ ...makeSnapshot(), asOf: -1 },
			{ ...makeSnapshot(), pods: null },
			{ ...makeSnapshot(), policies: null },
			{ ...makeSnapshot(), bindings: null },
			{ ...makeSnapshot(), sources: { ...makeSnapshot().sources, policies: 'bad' } },
			{ ...makeSnapshot(), policies: [{ ...makeSnapshot().policies[0], types: ['Both'] }] },
			{ ...makeSnapshot(), bindings: [{ ...makeSnapshot().bindings[0], kind: 'OtherBinding' }] },
			{ ...makeSnapshot(), bindings: [{ ...makeSnapshot().bindings[0], rules: [{ verbs: ['get'], apiGroups: null, resources: [], resourceNames: [], nonResourceURLs: [] }] }] }
		];
		for (const item of bad) {
			expect(() => validateAccessSnapshot(item, 'apps')).toThrow(ApiClientError);
		}
		expect(accessErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'raw-secret'), 'en')).not.toContain('raw-secret');
		expect(accessErrorMessage(new ApiClientError(502, 'LIMIT_EXCEEDED', 'too big'), 'en')).toContain('exceeded the allowed size limit');
		expect(accessErrorMessage(new ApiClientError(502, 'LIMIT_EXCEEDED', 'too big'), 'ru')).toContain('превысил допустимый лимит');
		expect(accessErrorMessage(new ApiClientError(429, 'LIMIT_EXCEEDED', 'slow'), 'en')).toContain('rate-limited');
		expect(resolveNamespaceChangePath('http://localhost/c/fixture/access?ns=apps&pod=web-frontend-7f98d', 'default')).toBe('/c/fixture/access?ns=default');
		expect(resolveNamespaceChangePath('http://localhost/c/fixture/access?ns=apps&pod=web-frontend-7f98d', '*')).toBe('/c/fixture/access');
	});

	it('computes coverage states, bindings per pod, degraded sources, and core apiGroup formatting', () => {
		const snap = makeSnapshot();
		expect(policyCoverageState(snap.pods[0], 'ingress', 'ok')).toBe('selected');
		expect(policyCoverageState(snap.pods[1], 'egress', 'ok')).toBe('none');
		expect(policyCoverageState(snap.pods[1], 'egress', 'forbidden')).toBe('unknown');
		expect(bindingsForPod(snap.bindings, snap.pods[0]).map((b) => b.name)).toEqual(['frontend-rb']);
		expect(bindingsForPod(snap.bindings, snap.pods[1]).map((b) => b.name)).toEqual(['backend-unresolved']);
		expect(filterAccessPods(snap.pods, 'frontend-egress').map((p) => p.name)).toEqual(['web-frontend-7f98d']);
		expect(formatApiGroups(['', '*'])).toBe('core (""), *');
		expect(degradedSources({ ...snap.sources, roles: 'forbidden', policies: 'limit' })).toEqual([
			{ key: 'policies', status: 'limit' },
			{ key: 'roles', status: 'forbidden' }
		]);
	});
});

describe('AccessView UI and lifecycle', () => {
	it('requires a concrete namespace before fetching, sets shell state, and navigates on selection', async () => {
		const accessSpy = vi.spyOn(accessApi, 'getAccess');
		app = mount(AccessView, { target: container, props: { clusterId: 'fixture', namespace: '*' } });
		await paint();

		expect(get(activeClusterId)).toBe('fixture');
		expect(get(isCurrentResourceClusterScoped)).toBe(false);
		expect(get(activeResourceCount)).toBeNull();
		expect(accessSpy).not.toHaveBeenCalled();
		expect(container.textContent).toContain('Select a single namespace');

		// Invalid manual namespace rejected without navigation
		const input = container.querySelector<HTMLInputElement>('input[name="namespace"]')!;
		input.value = '*';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		container.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		await paint();
		expect(gotoMock).not.toHaveBeenCalled();
		expect(container.textContent).toContain('valid namespace');

		// Clicking chip navigates to concrete namespace
		const appsChip = [...container.querySelectorAll<HTMLButtonElement>('button.acc-chip')].find((b) => b.textContent?.trim() === 'apps')!;
		appsChip.click();
		await paint();
		expect(gotoMock).toHaveBeenCalledWith('/c/fixture/access?ns=apps');
	});

	it('renders directional policy diagram, links, hostNetwork caveat, RBAC tab with unresolved role, and RU copy', async () => {
		vi.spyOn(accessApi, 'getAccess').mockResolvedValueOnce(makeSnapshot());
		app = mount(AccessView, { target: container, props: { clusterId: 'fixture', namespace: 'apps' } });
		await paint();

		// Selected first pod: web-frontend-7f98d (hostNetwork: true)
		expect(container.textContent).toContain('hostNetwork');
		expect(container.textContent).toContain('Pod uses hostNetwork');
		expect(container.textContent).toContain('default-deny-ingress');
		expect(container.textContent).toContain('frontend-egress');
		expect(container.textContent).toContain('No rules: adds no grants');
		expect(container.textContent).toContain('any');
		expect(container.querySelector('a[href="/c/fixture/resources/networkpolicies/apps/default-deny-ingress"]')).not.toBeNull();
		expect(container.querySelector('a[href="/c/fixture/resources/pods/apps/web-frontend-7f98d"]')).not.toBeNull();
		expect(container.querySelector('a[href="/c/fixture/topology?ns=apps"]')).not.toBeNull();

		// Switch to RBAC tab via keyboard
		const polTab = container.querySelector<HTMLButtonElement>('#acc-tab-policies')!;
		polTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
		await paint();
		expect(container.querySelector('#acc-tab-rbac')?.getAttribute('aria-selected')).toBe('true');
		expect(container.textContent).toContain('frontend-sa');
		expect(container.textContent).toContain('RoleBinding/frontend-rb');
		expect(container.textContent).toContain('core ("")');
		expect(container.textContent).toContain('app-cfg');
		expect(container.textContent).toContain('/healthz');

		// Select backend pod to inspect unresolved Role
		const backendBtn = [...container.querySelectorAll<HTMLButtonElement>('button.acc-pod-select')].find((b) =>
			b.textContent?.includes('backend-api-54a8b')
		)!;
		backendBtn.click();
		await paint();
		expect(container.textContent).toContain('backend-unresolved');
		expect(container.textContent).toContain('Role could not be loaded');

		// RU locale renders cleanly
		setLocale('ru');
		await paint();
		expect(container.textContent).toContain('Доступ и политики');
		expect(container.textContent).toContain('Роль не загружена');
	});

	it('marks degraded sources unknown (never unisolated) and aborts stale fetches on namespace switch', async () => {
		const partialSnap = makeSnapshot({
			sources: {
				policies: 'forbidden',
				roleBindings: 'ok',
				clusterRoleBindings: 'unavailable',
				roles: 'forbidden',
				clusterRoles: 'ok'
			},
			policies: [],
			pods: makeSnapshot().pods.map((p) => ({ ...p, ingress: [], egress: [] }))
		});
		const late = deferred<AccessSnapshot>();
		const spy = vi
			.spyOn(accessApi, 'getAccess')
			.mockReturnValueOnce(late.promise)
			.mockResolvedValueOnce(partialSnap);

		app = mount(Harness, {
			target: container,
			props: { component: AccessView, initial: { clusterId: 'fixture', namespace: 'default' } }
		});
		await paint();
		const firstSignal = spy.mock.calls[0][2];

		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({ namespace: 'apps' });
		await paint();
		expect(firstSignal.aborted).toBe(true);
		late.resolve(makeSnapshot({ namespace: 'default', pods: [{ name: 'stale-pod', serviceAccount: 'sa', hostNetwork: false, ingress: [], egress: [] }] }));
		await paint();

		expect(container.textContent).not.toContain('stale-pod');
		expect(container.textContent).toContain('Partial data');
		expect(container.textContent).toContain('NetworkPolicy: forbidden (403)');
		expect(container.textContent).toContain('ClusterRoleBinding: unavailable');
		expect(container.textContent).toContain('unknown');
		expect(container.textContent).not.toContain('No policies for Pod');
	});

	it('supports ?pod= preselection, syncs URL on click without refetch, hides filtered-out details, handles missing pod on load/refresh, and clears snapshot on refresh 401/403', async () => {
		const spy = vi
			.spyOn(accessApi, 'getAccess')
			.mockResolvedValueOnce(makeSnapshot())
			.mockResolvedValueOnce(makeSnapshot({ pods: [makeSnapshot().pods[0]] }))
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'revoked'));

		app = mount(Harness, {
			target: container,
			props: { component: AccessView, initial: { clusterId: 'fixture', namespace: 'apps', pod: 'backend-api-54a8b' } }
		});
		await paint();

		expect(spy).toHaveBeenCalledTimes(1);
		expect(container.textContent).toContain('allow-backend-ingress');
		expect(container.textContent).toContain('No policies for Pod');

		// Filter out selected Pod -> details must be hidden (never show filtered-out Pod)
		const search = container.querySelector<HTMLInputElement>('input[name="search"]')!;
		search.value = 'web-frontend';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(container.textContent).toContain('Selected Pod is filtered out');
		expect(container.textContent).not.toContain('allow-backend-ingress');

		// No matching results -> details hidden
		search.value = 'no-such-pod';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(container.textContent).toContain('No Pods match the filter');

		// Clear search, click web-frontend -> updates URL with replace:true, reset:false and does NOT refetch
		search.value = '';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		const frontendBtn = [...container.querySelectorAll<HTMLButtonElement>('button.acc-pod-select')].find((b) =>
			b.textContent?.includes('web-frontend-7f98d')
		)!;
		frontendBtn.click();
		await paint();
		expect(gotoMock).toHaveBeenCalledWith(
			'/c/fixture/access?ns=apps&pod=web-frontend-7f98d',
			{ replace: true, reset: false }
		);
		expect(spy).toHaveBeenCalledTimes(1);

		// Missing explicit ?pod= via prop explains clearly without falling back to unrelated Pod
		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({ pod: 'gone-pod' });
		await paint();
		expect(spy).toHaveBeenCalledTimes(1);
		expect(container.textContent).toContain('Pod "gone-pod" was not found');
		expect(container.textContent).not.toContain('frontend-egress');

		// Select backend, refresh where backend disappeared -> explains missing pod without silent fallback
		const backendBtn = [...container.querySelectorAll<HTMLButtonElement>('button.acc-pod-select')].find((b) =>
			b.textContent?.includes('backend-api-54a8b')
		)!;
		backendBtn.click();
		await paint();
		const refreshBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('Refresh'))!;
		refreshBtn.click();
		await paint();
		expect(spy).toHaveBeenCalledTimes(2);
		expect(container.textContent).toContain('Pod "backend-api-54a8b" was not found');
		expect(container.textContent).not.toContain('frontend-egress');

		// Refresh returning 403 clears previous snapshot completely
		refreshBtn.click();
		await paint();
		expect(spy).toHaveBeenCalledTimes(3);
		expect(container.textContent).toContain('Insufficient Kubernetes permissions');
		expect(container.querySelector('table')).toBeNull();
	});

	it('does not abort an in-flight refresh when initialPod prop changes via Pod click', async () => {
		const refreshDeferred = deferred<AccessSnapshot>();
		const spy = vi
			.spyOn(accessApi, 'getAccess')
			.mockResolvedValueOnce(makeSnapshot())
			.mockReturnValueOnce(refreshDeferred.promise);

		app = mount(Harness, {
			target: container,
			props: {
				component: AccessView,
				initial: { clusterId: 'fixture', namespace: 'apps', pod: 'web-frontend-7f98d' }
			}
		});
		await paint();

		const refreshBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('Refresh'))!;
		refreshBtn.click();
		await paint();
		expect(spy).toHaveBeenCalledTimes(2);
		const refreshSignal = spy.mock.calls[1][2];

		// Simulate Pod click + route updating ?pod= prop while refresh is still in flight
		const backendBtn = [...container.querySelectorAll<HTMLButtonElement>('button.acc-pod-select')].find((b) =>
			b.textContent?.includes('backend-api-54a8b')
		)!;
		backendBtn.click();
		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({ pod: 'backend-api-54a8b' });
		await paint();

		expect(refreshSignal.aborted).toBe(false);
		refreshDeferred.resolve(makeSnapshot());
		await paint();
		expect(container.textContent).toContain('allow-backend-ingress');
	});
});
