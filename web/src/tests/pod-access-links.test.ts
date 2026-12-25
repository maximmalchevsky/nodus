import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import Inspector from '../lib/components/inspector/Inspector.svelte';
import TopologyPage from '../routes/c/[id]/topology/+page.svelte';
import { api } from '../lib/api/client';
import type { RawResource, ResourceKind } from '../lib/api/types';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const mocks = vi.hoisted(() => ({
	page: {
		params: { id: 'c/1' },
		url: new URL('http://localhost/c/c%2F1/topology?ns=*')
	}
}));

vi.mock('$app/state', () => ({ page: mocks.page }));
vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: vi.fn().mockResolvedValue(false),
	listForwardCandidates: vi.fn().mockResolvedValue([]),
	listForwardSessions: vi.fn().mockResolvedValue([])
}));
vi.mock(import('../lib/api/telemetry'), async (original) => ({
	...(await original()),
	getMetrics: vi.fn().mockResolvedValue({
		timestamp: '2026-12-20T12:00:00Z',
		window: '30s',
		usage: {},
		partial: true
	})
}));

let mounted: Record<string, any>[] = [];
let container: HTMLDivElement;

function mountComp(component: any, props: Record<string, any>) {
	const app = mount(component, { target: container, props });
	mounted.push(app);
	flushSync();
	return app;
}

async function flushAsync() {
	await new Promise((r) => setTimeout(r, 20));
	flushSync();
}

beforeEach(() => {
	resetLocaleForTests();
	container = document.createElement('div');
	document.body.append(container);
	mocks.page.params = { id: 'c/1' };
	mocks.page.url = new URL('http://localhost/c/c%2F1/topology?ns=*');
	Element.prototype.scrollIntoView = vi.fn();
	vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [], resourceVersion: '1' });
	vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [], resourceVersion: '1', continue: '' });
});

afterEach(async () => {
	while (mounted.length > 0) {
		await unmount(mounted.pop()!);
	}
	container.remove();
	vi.restoreAllMocks();
	resetLocaleForTests();
});

describe('Pod Access & policies links', () => {
	it('renders encoded RU/EN link in Inspector detail-sub-meta for valid Pod only', async () => {
		const pod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'web pod?a=1&b=2', namespace: 'apps', uid: 'pod-1' },
			spec: { containers: [{ name: 'web', image: 'nginx:1' }] }
		};

		mountComp(Inspector, { clusterId: 'prod/eu', kind: 'pods', resource: pod });
		const accessSelector = '.detail-sub-meta a[href*="/access?"]';
		const link = container.querySelector<HTMLAnchorElement>(accessSelector);
		expect(link).not.toBeNull();
		expect(link?.textContent?.trim()).toBe('Доступ и политики');
		expect(link?.getAttribute('href')).toBe('/c/prod%2Feu/access?ns=apps&pod=web%20pod%3Fa%3D1%26b%3D2');
		expect(link?.tabIndex).toBe(0);

		setLocale('en');
		flushSync();
		expect(link?.textContent?.trim()).toBe('Access & policies');
		await unmount(mounted.pop()!);

		const nonPods: Array<{ kind: ResourceKind; resource: RawResource }> = [
			{
				kind: 'deployments',
				resource: { apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: 'web', namespace: 'apps', uid: 'd1' } }
			},
			{
				kind: 'services',
				resource: { apiVersion: 'v1', kind: 'Service', metadata: { name: 'svc', namespace: 'apps', uid: 's1' } }
			},
			{
				kind: 'nodes',
				resource: { apiVersion: 'v1', kind: 'Node', metadata: { name: 'node-1', uid: 'n1' } }
			}
		];

		for (const item of nonPods) {
			mountComp(Inspector, { clusterId: 'c1', kind: item.kind, resource: item.resource });
			expect(container.querySelector(accessSelector)).toBeNull();
			if (item.kind === 'nodes') {
				const maintenance = container.querySelector('.detail-sub-meta a[href*="/maintenance?"]');
				expect(maintenance?.getAttribute('href')).toBe('/c/c1/maintenance?node=node-1');
				expect(maintenance?.textContent?.trim()).toBe('Node maintenance');
			}
			await unmount(mounted.pop()!);
		}
	});

	it('hides Inspector link for Pod with invalid, empty, or cluster namespace', async () => {
		const invalidNamespaces: Array<string | undefined> = [
			undefined,
			'',
			'   ',
			'*',
			'_cluster',
			'Apps',
			'bad/ns',
			'-lead',
			'trail-',
			'a'.repeat(64)
		];

		for (const ns of invalidNamespaces) {
			const pod: RawResource = {
				apiVersion: 'v1',
				kind: 'Pod',
				metadata: { name: 'web-1', namespace: ns, uid: 'pod-1' },
				spec: { containers: [{ name: 'web', image: 'nginx:1' }] }
			};
			mountComp(Inspector, { clusterId: 'c1', kind: 'pods', resource: pod });
			expect(container.querySelector('.detail-sub-meta a.detail-sub-link')).toBeNull();
			await unmount(mounted.pop()!);
		}

		// Empty clusterId or empty name also suppresses link.
		mountComp(Inspector, {
			clusterId: '   ',
			kind: 'pods',
			resource: { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'web-1', namespace: 'apps' } }
		});
		expect(container.querySelector('.detail-sub-meta a.detail-sub-link')).toBeNull();
	});

	it('renders encoded RU/EN Access & policies link in topology only for selected non-missing Pod with valid namespace', async () => {
		const validPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'web-1&x=2', namespace: 'apps', uid: 'pod-valid' },
			spec: { containers: [{ name: 'web', image: 'nginx:1' }] },
			status: { phase: 'Running', containerStatuses: [{ name: 'web', ready: true, restartCount: 0, state: { running: {} } }] }
		};
		const badNsPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'cluster-pod', namespace: '_cluster', uid: 'pod-bad' },
			spec: { containers: [{ name: 'c', image: 'busybox' }] },
			status: { phase: 'Running', containerStatuses: [{ name: 'c', ready: true, restartCount: 0, state: { running: {} } }] }
		};
		const dep: RawResource = {
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web-dep', namespace: 'apps', uid: 'dep-1' },
			spec: { replicas: 1, selector: { matchLabels: { app: 'web' } } },
			status: { readyReplicas: 1 }
		};

		vi.spyOn(api, 'getAllResources').mockResolvedValue({ items: [], resourceVersion: '1' });
		vi.spyOn(api, 'getResourcesPage').mockImplementation(async (_cid, resource) => {
			if (resource === 'pods') return { items: [validPod, badNsPod], resourceVersion: '1', continue: '' };
			if (resource === 'deployments') return { items: [dep], resourceVersion: '1', continue: '' };
			return { items: [], resourceVersion: '1', continue: '' };
		});

		mountComp(TopologyPage, {});
		await flushAsync();

		const findNodeButton = (labelPart: string) =>
			Array.from(container.querySelectorAll<HTMLButtonElement>('.standalone-row')).find((el) =>
				el.textContent?.includes(labelPart)
			)!;

		// Select valid Pod
		findNodeButton('web-1&x=2').click();
		flushSync();
		let link = container.querySelector<HTMLAnchorElement>('.topo-insp-actions a.topo-access-link');
		expect(link).not.toBeNull();
		expect(link?.textContent?.trim()).toBe('Доступ и политики');
		expect(link?.getAttribute('href')).toBe('/c/c%2F1/access?ns=apps&pod=web-1%26x%3D2');
		expect(link?.tabIndex).toBe(0);

		setLocale('en');
		flushSync();
		expect(link?.textContent?.trim()).toBe('Access & policies');

		// Select invalid/cluster namespace Pod -> no link
		findNodeButton('cluster-pod').click();
		flushSync();
		expect(container.querySelector('.topo-insp-actions a.topo-access-link')).toBeNull();

		// Select Deployment -> no link
		findNodeButton('web-dep').click();
		flushSync();
		expect(container.querySelector('.topo-insp-actions a.topo-access-link')).toBeNull();
	});
});
