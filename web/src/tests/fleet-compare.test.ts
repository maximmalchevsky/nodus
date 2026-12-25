import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import FleetCompare from '../lib/components/fleet/FleetCompare.svelte';
import { ApiClientError } from '../lib/api/client';
import type { FleetDeployment, FleetSnapshot } from '../lib/api/fleet';
import type { ClusterSummary } from '../lib/api/types';
import {
	clusterOptionLabel,
	diffFleetFields,
	extractInventorySuggestions,
	isSameFleetTarget,
	isValidFleetDeploymentName,
	isValidFleetNamespace
} from '../lib/resources/fleetDiff';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const getFleetDeploymentMock = vi.hoisted(() => vi.fn());

vi.mock('$lib/api/fleet', () => ({
	getFleetDeployment: getFleetDeploymentMock
}));

function makeCluster(id: string, displayName: string, context: string): ClusterSummary {
	return {
		id,
		displayName,
		context,
		server: `https://${id}.local:6443`,
		source: 'upload',
		insecureTLS: false,
		status: 'connected'
	};
}

function makeSnapshot(
	depStatus: FleetSnapshot['sources']['deployments'] = 'ok',
	items: FleetSnapshot['items'] = []
): FleetSnapshot {
	return {
		asOf: 1_700_000_000_000,
		sources: { nodes: 'ok', pods: 'ok', deployments: depStatus, services: 'ok' },
		items
	};
}

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

async function flushAsync() {
	await Promise.resolve();
	await new Promise((r) => setTimeout(r, 10));
	flushSync();
}

let mounted: Record<string, any>[] = [];
let container: HTMLDivElement;

beforeEach(() => {
	resetLocaleForTests();
	getFleetDeploymentMock.mockReset();
	container = document.createElement('div');
	document.body.append(container);
});

afterEach(async () => {
	while (mounted.length > 0) {
		await unmount(mounted.pop()!);
	}
	container.remove();
	vi.restoreAllMocks();
	resetLocaleForTests();
});

function setSelect(el: HTMLSelectElement, value: string) {
	el.value = value;
	el.dispatchEvent(new Event('change', { bubbles: true }));
	flushSync();
}

function setInput(el: HTMLInputElement, value: string) {
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

function fillSide(
	side: 'left' | 'right',
	clusterId: string,
	namespace: string,
	name: string
) {
	const fs = container.querySelector<HTMLFieldSetElement>(`fieldset[data-side="${side}"]`)!;
	const select = fs.querySelector('select')!;
	const inputs = fs.querySelectorAll('input');
	setSelect(select, clusterId);
	setInput(inputs[0], namespace);
	setInput(inputs[1], name);
}

function submitCompare() {
	container.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
	flushSync();
}

describe('fleetDiff helpers', () => {
	it('computes sorted union diff and distinguishes absent from empty string', () => {
		const diff = diffFleetFields(
			{
				replicas: '2',
				'containers.frontend.image': 'ghcr.io/nodus/frontend:v1.0',
				'strategy.maxUnavailable': '25%',
				'empty.field': ''
			},
			{
				replicas: '4',
				'containers.frontend.image': 'ghcr.io/nodus/frontend:v1.0',
				'containers.frontend.requests.cpu': '250m',
				'empty.field': ''
			}
		);

		expect(diff.identical).toBe(false);
		expect(diff.added).toBe(1);
		expect(diff.removed).toBe(1);
		expect(diff.changed).toBe(1);
		expect(diff.unchanged).toBe(2);
		expect(diff.rows.map((r) => [r.path, r.status])).toEqual([
			['containers.frontend.image', 'unchanged'],
			['containers.frontend.requests.cpu', 'added'],
			['empty.field', 'unchanged'],
			['replicas', 'changed'],
			['strategy.maxUnavailable', 'removed']
		]);

		const absentVsEmpty = diffFleetFields({ a: '' }, {});
		expect(absentVsEmpty.rows[0]).toEqual({
			path: 'a',
			leftValue: '',
			rightValue: undefined,
			status: 'removed'
		});
	});

	it('disambiguates duplicate cluster display names and extracts filtered inventory suggestions', () => {
		const a = makeCluster('c-1', 'prod', 'eu-west');
		const b = makeCluster('c-2', 'prod', 'us-east');
		const c = makeCluster('c-3', 'prod', 'us-east');
		const all = [a, b, c];

		expect(clusterOptionLabel(a, all)).toBe('prod (eu-west)');
		expect(clusterOptionLabel(b, all)).toBe('prod (us-east · c-2)');
		expect(clusterOptionLabel(c, all)).toBe('prod (us-east · c-3)');

		const snap = makeSnapshot('ok', [
			{ kind: 'nodes', namespace: '', name: 'n1', status: 'Ready' },
			{ kind: 'deployments', namespace: 'apps', name: 'web-frontend', status: '2/2' },
			{ kind: 'deployments', namespace: 'staging', name: 'api', status: '1/1' }
		]);
		expect(extractInventorySuggestions(snap, 'apps')).toEqual({
			namespaces: ['apps', 'staging'],
			deployments: ['web-frontend'],
			status: 'ok'
		});
		expect(extractInventorySuggestions(makeSnapshot('forbidden'), 'apps').status).toBe('forbidden');
		expect(extractInventorySuggestions(undefined, 'apps').status).toBe('missing');

		expect(isValidFleetNamespace('apps')).toBe(true);
		expect(isValidFleetNamespace('*')).toBe(false);
		expect(isValidFleetNamespace('_cluster')).toBe(false);
		expect(isValidFleetDeploymentName('web-frontend')).toBe(true);
		expect(isValidFleetDeploymentName('Bad_Name')).toBe(false);
		expect(isSameFleetTarget('c1', 'apps', 'web', 'c1', ' apps ', 'web')).toBe(true);
		expect(isSameFleetTarget('c1', 'apps', 'web', 'c1', 'staging', 'web')).toBe(false);
		expect(isSameFleetTarget('c1', 'apps', 'web', 'c1', 'apps', 'api')).toBe(false);
		expect(isSameFleetTarget('c1', 'apps', 'web', 'c2', 'apps', 'web')).toBe(false);
	});
});

describe('FleetCompare component', () => {
	it('requires explicit Compare, handles duplicate display names, loads in parallel, renders non-color diff & unchanged toggle, and localizes RU/EN', async () => {
		const c1 = makeCluster('c1', 'prod', 'ctx-a');
		const c2 = makeCluster('c2', 'prod', 'ctx-b');
		const inventories: Record<string, FleetSnapshot> = {
			c1: makeSnapshot('ok', [
				{ kind: 'deployments', namespace: 'apps', name: 'web-frontend', status: '2/2' }
			]),
			c2: makeSnapshot('forbidden')
		};

		const d1 = deferred<FleetDeployment>();
		const d2 = deferred<FleetDeployment>();
		getFleetDeploymentMock
			.mockImplementationOnce(() => d1.promise)
			.mockImplementationOnce(() => d2.promise);

		const app = mount(FleetCompare, {
			target: container,
			props: { clusters: [c1, c2], inventories }
		});
		mounted.push(app);
		flushSync();

		// Duplicate display names are disambiguated in select options.
		const options = Array.from(container.querySelectorAll('fieldset[data-side="left"] option')).map(
			(o) => o.textContent
		);
		expect(options).toContain('prod (ctx-a)');
		expect(options).toContain('prod (ctx-b)');

		fillSide('left', 'c1', 'apps', 'web-frontend');
		fillSide('right', 'c2', 'apps', 'web-frontend');
		// Manual input works even when side B inventory is forbidden.
		expect(container.querySelector('fieldset[data-side="right"]')?.textContent).toContain('403');
		// Must NOT fetch before explicit Compare click.
		expect(getFleetDeploymentMock).not.toHaveBeenCalled();

		submitCompare();
		expect(getFleetDeploymentMock).toHaveBeenCalledTimes(2);
		expect(getFleetDeploymentMock.mock.calls[0].slice(0, 3)).toEqual(['c1', 'apps', 'web-frontend']);
		expect(getFleetDeploymentMock.mock.calls[1].slice(0, 3)).toEqual(['c2', 'apps', 'web-frontend']);

		d1.resolve({
			namespace: 'apps',
			name: 'web-frontend',
			fields: {
				replicas: '2',
				'containers.frontend.image': 'ghcr.io/nodus/frontend:v1.0',
				strategy: 'RollingUpdate'
			}
		});
		d2.resolve({
			namespace: 'apps',
			name: 'web-frontend',
			fields: {
				replicas: '4',
				'containers.frontend.image': 'ghcr.io/nodus/frontend:v2.0',
				'containers.frontend.probes.readiness.handler': 'httpGet',
				strategy: 'RollingUpdate'
			}
		});
		await flushAsync();

		// Exact Deployment links.
		const links = Array.from(container.querySelectorAll<HTMLAnchorElement>('.fleet-target-link')).map(
			(a) => a.getAttribute('href')
		);
		expect(links).toEqual([
			'/c/c1/resources/deployments/apps/web-frontend',
			'/c/c2/resources/deployments/apps/web-frontend'
		]);

		// Neutral rows with inline status text (no filled row classes or boxed pills).
		expect(container.querySelector('.row-added, .row-removed, .row-changed, .fleet-status-pill')).toBeNull();
		const probePathCell = Array.from(container.querySelectorAll('td.col-path')).find((td) =>
			td.textContent?.includes('probes.readiness.handler')
		);
		expect(probePathCell?.textContent).toBe('containers.frontend.probes.readiness.handler');
		expect(probePathCell?.querySelectorAll('wbr').length).toBe(4);

		// Unchanged hidden by default.
		let rows = container.querySelectorAll('.fleet-diff-table tbody tr');
		expect(rows).toHaveLength(3);
		const textRu = container.querySelector('.fleet-diff-table')?.textContent ?? '';
		expect(textRu).toContain('~');
		expect(textRu).toContain('Изменено');
		expect(textRu).toContain('+');
		expect(textRu).toContain('Добавлено');
		expect(textRu).not.toContain('strategy');

		// Show unchanged toggle reveals matching fields.
		container.querySelector<HTMLButtonElement>('.fleet-unchanged-toggle')!.click();
		flushSync();
		rows = container.querySelectorAll('.fleet-diff-table tbody tr');
		expect(rows).toHaveLength(4);
		expect(container.querySelector('.fleet-diff-table')?.textContent).toContain('Без изменений');

		// Switching locale updates labels immediately.
		setLocale('en');
		flushSync();
		expect(container.querySelector('.fleet-diff-table')?.textContent).toContain('Changed');
		expect(container.querySelector('.fleet-diff-table')?.textContent).toContain('Added');
		expect(container.querySelector('.fleet-diff-table')?.textContent).toContain('Unchanged');
	});

	it('rejects identical target before requests while allowing same cluster with different ns or name', async () => {
		const c1 = makeCluster('c1', 'shared', 'ctx-1');
		getFleetDeploymentMock.mockImplementation(async (_cid, ns, name) => ({
			namespace: ns,
			name,
			fields: { replicas: '2', strategy: 'RollingUpdate' }
		}));

		const app = mount(FleetCompare, {
			target: container,
			props: { clusters: [c1], inventories: {} }
		});
		mounted.push(app);
		flushSync();

		fillSide('left', 'c1', 'apps', 'web-frontend');
		fillSide('right', 'c1', 'apps', 'web-frontend');
		submitCompare();
		expect(getFleetDeploymentMock).not.toHaveBeenCalled();
		expect(container.querySelector('.fleet-actions-row [role="alert"]')?.textContent).toContain('разные объекты');

		setLocale('en');
		flushSync();
		expect(container.querySelector('.fleet-actions-row [role="alert"]')?.textContent).toContain('different targets');
		setLocale('ru');
		flushSync();

		// Same cluster, different Deployment name is allowed.
		fillSide('right', 'c1', 'apps', 'backend-api');
		submitCompare();
		await flushAsync();
		expect(getFleetDeploymentMock).toHaveBeenCalledTimes(2);
		expect(container.querySelector('.fleet-identical-state')?.textContent).toContain(
			'Различий в выбранных полях нет (2).'
		);
		expect(container.querySelector('.fleet-diff-table')).toBeNull();

		// Same cluster, different namespace is also allowed.
		getFleetDeploymentMock.mockClear();
		fillSide('right', 'c1', 'staging', 'web-frontend');
		submitCompare();
		await flushAsync();
		expect(getFleetDeploymentMock.mock.calls[0].slice(0, 3)).toEqual(['c1', 'apps', 'web-frontend']);
		expect(getFleetDeploymentMock.mock.calls[1].slice(0, 3)).toEqual(['c1', 'staging', 'web-frontend']);
		expect(container.querySelector('.fleet-identical-state')?.textContent).toContain(
			'Различий в выбранных полях нет (2).'
		);
	});

	it('shows side-specific error and rejects mismatched identity without partial diff', async () => {
		const c1 = makeCluster('c1', 'left', 'ctx-1');
		const c2 = makeCluster('c2', 'right', 'ctx-2');

		getFleetDeploymentMock
			.mockResolvedValueOnce({
				namespace: 'apps',
				name: 'web-frontend',
				fields: { replicas: '2' }
			})
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'forbidden'));

		const app = mount(FleetCompare, {
			target: container,
			props: { clusters: [c1, c2], inventories: {} }
		});
		mounted.push(app);
		flushSync();

		fillSide('left', 'c1', 'apps', 'web-frontend');
		fillSide('right', 'c2', 'apps', 'web-frontend');
		submitCompare();
		await flushAsync();

		expect(container.querySelector('[data-result-side="left"] .fleet-side-ok')?.textContent).toContain('1');
		expect(container.querySelector('[data-result-side="right"] .fleet-side-error')?.textContent).toContain('403');
		expect(container.querySelector('.fleet-diff-table')).toBeNull();

		// Mismatched response identity fails that side explicitly.
		getFleetDeploymentMock
			.mockResolvedValueOnce({
				namespace: 'apps',
				name: 'other-deploy',
				fields: { replicas: '9' }
			})
			.mockResolvedValueOnce({
				namespace: 'apps',
				name: 'web-frontend',
				fields: { replicas: '2' }
			});
		submitCompare();
		await flushAsync();
		expect(container.querySelector('[data-result-side="left"] .fleet-side-error')?.textContent).toContain('не соответствует');
		expect(container.querySelector('.fleet-diff-table')).toBeNull();
	});

	it('aborts in-flight requests and clears stale diff on edits or cluster removal', async () => {
		const c1 = makeCluster('c1', 'alpha', 'ctx-1');
		const c2 = makeCluster('c2', 'beta', 'ctx-2');
		const d1 = deferred<FleetDeployment>();
		const d2 = deferred<FleetDeployment>();
		let capturedSignal: AbortSignal | undefined;

		getFleetDeploymentMock.mockImplementation((_cid, _ns, _name, signal: AbortSignal) => {
			capturedSignal = signal;
			return _cid === 'c1' ? d1.promise : d2.promise;
		});

		const harness = mount(Harness, {
			target: container,
			props: {
				component: FleetCompare,
				initial: { clusters: [c1, c2], inventories: {} }
			}
		});
		mounted.push(harness);
		flushSync();

		fillSide('left', 'c1', 'apps', 'web-frontend');
		fillSide('right', 'c2', 'apps', 'web-frontend');
		submitCompare();
		expect(capturedSignal?.aborted).toBe(false);

		// Editing side B aborts the in-flight request and ignores late resolution.
		fillSide('right', 'c2', 'staging', 'web-frontend');
		expect(capturedSignal?.aborted).toBe(true);
		d1.resolve({ namespace: 'apps', name: 'web-frontend', fields: { replicas: '2' } });
		d2.resolve({ namespace: 'apps', name: 'web-frontend', fields: { replicas: '4' } });
		await flushAsync();
		expect(container.querySelector('.fleet-diff-table')).toBeNull();

		// Removing a selected cluster from props clears selection & invalidates result.
		getFleetDeploymentMock.mockReset();
		getFleetDeploymentMock.mockImplementation(async (_cid, ns, name) => ({
			namespace: ns,
			name,
			fields: { replicas: '2' }
		}));
		submitCompare();
		await flushAsync();
		expect(container.querySelector('.fleet-identical-state')).not.toBeNull();

		harness.update({ clusters: [c1] });
		flushSync();
		expect(container.querySelector<HTMLSelectElement>('fieldset[data-side="right"] select')?.value).toBe('');
		expect(container.querySelector('.fleet-identical-state')).toBeNull();
		expect(container.querySelector('.fleet-stale-note')).not.toBeNull();
	});
});
