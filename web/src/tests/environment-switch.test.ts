import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import EnvironmentSwitch from '../lib/components/inspector/EnvironmentSwitch.svelte';
import { api, ApiClientError } from '../lib/api/client';
import { clustersStore } from '../lib/stores/clusters';
import {
	clearEnvironmentMapping,
	getEnvironmentMapping,
	resetEnvironmentMappingsForTests,
	setEnvironmentMapping
} from '../lib/stores/environmentMapping';
import type { ClusterSummary } from '../lib/api/types';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const gotoMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock('$app/navigation', () => ({ goto: gotoMock }));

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

async function flushAsync() {
	await Promise.resolve();
	await new Promise((r) => setTimeout(r, 10));
	flushSync();
}

function memoryStorage(): Storage {
	const data = new Map<string, string>();
	return {
		get length() {
			return data.size;
		},
		clear: () => data.clear(),
		getItem: (key: string) => (data.has(key) ? data.get(key)! : null),
		key: (index: number) => Array.from(data.keys())[index] ?? null,
		removeItem: (key: string) => {
			data.delete(key);
		},
		setItem: (key: string, value: string) => {
			data.set(key, String(value));
		}
	};
}

let mounted: Record<string, any>[] = [];
let container: HTMLDivElement;

beforeEach(() => {
	vi.stubGlobal('localStorage', memoryStorage());
	resetLocaleForTests();
	resetEnvironmentMappingsForTests();
	gotoMock.mockClear();
	clustersStore.set([
		makeCluster('c-dev', 'dev', 'ctx-dev'),
		makeCluster('c-prod', 'prod', 'ctx-prod')
	]);
	container = document.createElement('div');
	document.body.append(container);
});

afterEach(async () => {
	while (mounted.length > 0) {
		await unmount(mounted.pop()!);
	}
	container.remove();
	vi.restoreAllMocks();
	resetEnvironmentMappingsForTests();
	resetLocaleForTests();
	vi.unstubAllGlobals();
});

describe('environmentMapping store', () => {
	it('persists only validated cluster id and namespace pairs and rejects invalid or identical mappings', () => {
		expect(
			setEnvironmentMapping({
				sourceClusterId: 'c-dev',
				sourceNamespace: 'apps',
				targetClusterId: 'c-dev',
				targetNamespace: 'apps'
			})
		).toEqual({ ok: false, reason: 'same_target' });

		expect(
			setEnvironmentMapping({
				sourceClusterId: 'c-dev',
				sourceNamespace: '*',
				targetClusterId: 'c-prod',
				targetNamespace: 'apps'
			})
		).toEqual({ ok: false, reason: 'invalid' });

		const saved = setEnvironmentMapping({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'prod-apps'
		});
		expect(saved.ok).toBe(true);
		expect(getEnvironmentMapping('c-dev', 'apps')).toEqual({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'prod-apps'
		});

		const raw = JSON.parse(localStorage.getItem('nodus.envMappings.v1') || '[]');
		expect(raw).toEqual([
			{
				sourceClusterId: 'c-dev',
				sourceNamespace: 'apps',
				targetClusterId: 'c-prod',
				targetNamespace: 'prod-apps'
			}
		]);

		clearEnvironmentMapping('c-dev', 'apps');
		expect(getEnvironmentMapping('c-dev', 'apps')).toBeNull();
	});

	it('rejects save and clear on localStorage failure and preserves previous mapping', () => {
		expect(
			setEnvironmentMapping({
				sourceClusterId: 'c-dev',
				sourceNamespace: 'apps',
				targetClusterId: 'c-prod',
				targetNamespace: 'prod-apps'
			}).ok
		).toBe(true);

		vi.spyOn(globalThis.localStorage, 'setItem').mockImplementation(() => {
			throw new DOMException('QuotaExceededError', 'QuotaExceededError');
		});

		expect(
			setEnvironmentMapping({
				sourceClusterId: 'c-dev',
				sourceNamespace: 'apps',
				targetClusterId: 'c-prod',
				targetNamespace: 'other-apps'
			})
		).toEqual({ ok: false, reason: 'storage' });
		expect(getEnvironmentMapping('c-dev', 'apps')?.targetNamespace).toBe('prod-apps');

		expect(clearEnvironmentMapping('c-dev', 'apps')).toEqual({ ok: false, reason: 'storage' });
		expect(getEnvironmentMapping('c-dev', 'apps')?.targetNamespace).toBe('prod-apps');
	});
});

describe('EnvironmentSwitch component', () => {
	it('renders nothing for Secrets and cluster-scoped resources', () => {
		const secretApp = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'secrets', namespace: 'apps', name: 'app-secret' }
		});
		mounted.push(secretApp);
		flushSync();
		expect(container.querySelector('.env-switch')).toBeNull();

		const nodeApp = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'nodes', namespace: '', name: 'node-1' }
		});
		mounted.push(nodeApp);
		flushSync();
		expect(container.querySelector('.env-switch')).toBeNull();
	});

	it('configures mapping, verifies exact target on explicit click before goto, and supports RU/EN plus clear', async () => {
		const getSpy = vi.spyOn(api, 'getResource').mockResolvedValue({
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web-frontend', namespace: 'prod-apps', uid: 'dep-prod' }
		});

		const app = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'deployments', namespace: 'apps', name: 'web-frontend' }
		});
		mounted.push(app);
		flushSync();

		expect(getSpy).not.toHaveBeenCalled();

		// Open configuration panel.
		container.querySelector<HTMLButtonElement>('.env-config-btn')!.click();
		flushSync();
		const sel = container.querySelector<HTMLSelectElement>('select')!;
		sel.value = 'c-prod';
		sel.dispatchEvent(new Event('change', { bubbles: true }));
		const nsInput = container.querySelector<HTMLInputElement>('input')!;
		nsInput.value = 'prod-apps';
		nsInput.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();

		container.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		flushSync();
		expect(getEnvironmentMapping('c-dev', 'apps')?.targetNamespace).toBe('prod-apps');
		// Must not auto-fetch on save.
		expect(getSpy).not.toHaveBeenCalled();

		// Click explicit open button -> calls getResource -> navigates on exact identity match.
		container.querySelector<HTMLButtonElement>('.env-open-btn')!.click();
		await flushAsync();
		expect(getSpy).toHaveBeenCalledWith(
			'c-prod',
			'deployments',
			'prod-apps',
			'web-frontend',
			expect.any(AbortSignal)
		);
		expect(gotoMock).toHaveBeenCalledWith('/c/c-prod/resources/deployments/prod-apps/web-frontend');

		// Switch locale and clear mapping.
		setLocale('en');
		flushSync();
		container.querySelector<HTMLButtonElement>('.env-config-btn')!.click();
		flushSync();
		const clearBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.env-actions button')).find(
			(b) => b.textContent?.trim() === 'Clear'
		)!;
		clearBtn.click();
		flushSync();
		expect(getEnvironmentMapping('c-dev', 'apps')).toBeNull();
	});

	it('blocks navigation without fallback on 404, 403, missing cluster, and mismatched identity', async () => {
		setEnvironmentMapping({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'prod-apps'
		});

		const app = mount(EnvironmentSwitch, {
			target: container,
			props: { clusterId: 'c-dev', kind: 'deployments', namespace: 'apps', name: 'web-frontend' }
		});
		mounted.push(app);
		flushSync();

		// 404
		vi.spyOn(api, 'getResource').mockRejectedValueOnce(new ApiClientError(404, 'NOT_FOUND', 'missing'));
		container.querySelector<HTMLButtonElement>('.env-open-btn')!.click();
		await flushAsync();
		expect(gotoMock).not.toHaveBeenCalled();
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('404');

		// 403
		vi.spyOn(api, 'getResource').mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'denied'));
		container.querySelector<HTMLButtonElement>('.env-open-btn')!.click();
		await flushAsync();
		expect(gotoMock).not.toHaveBeenCalled();
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('403');

		// Identity mismatch (wrong namespace / name / kind)
		vi.spyOn(api, 'getResource').mockResolvedValueOnce({
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'other-deploy', namespace: 'prod-apps' }
		});
		container.querySelector<HTMLButtonElement>('.env-open-btn')!.click();
		await flushAsync();
		expect(gotoMock).not.toHaveBeenCalled();
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('не совпадает');

		// Identity mismatch (missing kind)
		vi.spyOn(api, 'getResource').mockResolvedValueOnce({
			apiVersion: 'apps/v1',
			kind: '',
			metadata: { name: 'web-frontend', namespace: 'prod-apps' }
		});
		container.querySelector<HTMLButtonElement>('.env-open-btn')!.click();
		await flushAsync();
		expect(gotoMock).not.toHaveBeenCalled();
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('не совпадает');

		// Storage failure in UI shows localized feedback and preserves previous mapping
		const setItemSpy = vi.spyOn(globalThis.localStorage, 'setItem').mockImplementation(() => {
			throw new DOMException('QuotaExceededError', 'QuotaExceededError');
		});
		container.querySelector<HTMLButtonElement>('.env-config-btn')!.click();
		flushSync();
		const nsInput = container.querySelector<HTMLInputElement>('input')!;
		nsInput.value = 'other-ns';
		nsInput.dispatchEvent(new Event('input', { bubbles: true }));
		container.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		flushSync();
		expect(container.querySelector('.env-panel [role="alert"]')?.textContent).toContain('хранилище');
		expect(getEnvironmentMapping('c-dev', 'apps')?.targetNamespace).toBe('prod-apps');

		const clearBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.env-actions button')).find(
			(b) => b.textContent?.trim() === 'Сбросить'
		)!;
		clearBtn.click();
		flushSync();
		expect(container.querySelector('.env-panel [role="alert"]')?.textContent).toContain('хранилище');
		expect(getEnvironmentMapping('c-dev', 'apps')?.targetNamespace).toBe('prod-apps');
		setItemSpy.mockRestore();

		// Mapping changed during pending GET must block stale navigation
		let resolvePending!: (v: any) => void;
		vi.spyOn(api, 'getResource').mockImplementationOnce(
			() =>
				new Promise((resolve) => {
					resolvePending = resolve;
				})
		);
		container.querySelector<HTMLButtonElement>('.env-open-btn')!.click();
		flushSync();
		expect(
			setEnvironmentMapping({
				sourceClusterId: 'c-dev',
				sourceNamespace: 'apps',
				targetClusterId: 'c-prod',
				targetNamespace: 'canary-apps'
			}).ok
		).toBe(true);
		resolvePending({
			apiVersion: 'apps/v1',
			kind: 'Deployment',
			metadata: { name: 'web-frontend', namespace: 'prod-apps' }
		});
		await flushAsync();
		expect(gotoMock).not.toHaveBeenCalled();
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('изменилось');

		// Restore mapping for missing target connection check
		setEnvironmentMapping({
			sourceClusterId: 'c-dev',
			sourceNamespace: 'apps',
			targetClusterId: 'c-prod',
			targetNamespace: 'prod-apps'
		});
		// Missing target connection in active clusters list
		clustersStore.set([makeCluster('c-dev', 'dev', 'ctx-dev')]);
		flushSync();
		container.querySelector<HTMLButtonElement>('.env-open-btn')!.click();
		await flushAsync();
		expect(gotoMock).not.toHaveBeenCalled();
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('не найдено');
	});
});
