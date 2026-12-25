import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

const navMocks = vi.hoisted(() => ({
	goto: vi.fn().mockResolvedValue(undefined),
	page: {
		params: { id: 'c1', resource: 'pods', namespace: 'apps', name: 'web-frontend-7f98d' },
		url: new URL('http://localhost/c/c1/resources/pods/apps/web-frontend-7f98d?ns=apps'),
		state: {}
	}
}));

vi.mock('$app/navigation', () => ({ goto: navMocks.goto }));
vi.mock('$app/state', () => ({ page: navMocks.page }));
vi.mock('../lib/api/portForward', () => ({ portForwardEnabled: vi.fn().mockResolvedValue(false) }));
vi.mock('../lib/stores/logStreams', () => ({
	acquirePodLogStream: vi.fn((_cfg: any, onSnap: any) => {
		onSnap({
			entries: [{ id: 1, timestamp: '2026-12-20T10:00:00Z', text: 'secret-runtime-line', raw: '2026-12-20T10:00:00Z secret-runtime-line' }],
			totalCount: 1,
			streamFinished: false,
			subscriptionError: null,
			cacheNotice: null,
			cleared: false,
			restoredMeta: null
		});
		return { saveMeta: vi.fn(), clear: vi.fn(), release: vi.fn() };
	})
}));

import CommandPalette from '../lib/components/shell/CommandPalette.svelte';
import LogsTab from '../lib/components/inspector/LogsTab.svelte';
import { activeClusterId, clustersStore } from '../lib/stores/clusters';
import { closeCommandPalette, openCommandPalette } from '../lib/stores/commandPalette';
import { lokiEnabled } from '../lib/stores/features';
import { api } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	flushSync();
	await tick();
}

const samplePod: RawResource = {
	apiVersion: 'v1',
	kind: 'Pod',
	metadata: { name: 'web-frontend-7f98d', namespace: 'apps', uid: 'pod-uid-1', resourceVersion: '10' },
	spec: {
		containers: [
			{ name: 'frontend', image: 'nginx:1' },
			{ name: 'sidecar', image: 'envoy:1' }
		]
	},
	status: {
		phase: 'Running',
		containerStatuses: [
			{ name: 'frontend', ready: true, state: { running: {} } },
			{ name: 'sidecar', ready: true, state: { running: {} } }
		]
	}
};

describe('Loki navigation integration', () => {
	let container: HTMLDivElement;
	let app: Record<string, any> | undefined;

	beforeEach(() => {
		container = document.createElement('div');
		document.body.append(container);
		setLocale('en');
		lokiEnabled.set(false);
		navMocks.goto.mockClear();
		navMocks.page.url = new URL('http://localhost/c/c1/resources/pods/apps/web-frontend-7f98d?ns=apps');
		clustersStore.set([
			{
				id: 'c1',
				displayName: 'Cluster 1',
				context: 'c1',
				server: 'https://c1.local',
				source: 'upload',
				insecureTLS: false,
				status: 'connected'
			}
		]);
		activeClusterId.set('c1');
		vi.spyOn(api, 'getResourcesPage').mockResolvedValue({ items: [], resourceVersion: '1' });
	});

	afterEach(async () => {
		closeCommandPalette();
		if (app) await unmount(app);
		app = undefined;
		container.remove();
		lokiEnabled.set(false);
		activeClusterId.set(null);
		clustersStore.set([]);
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('exposes Loki utility in CommandPalette only when enabled and preserves concrete namespace', async () => {
		app = mount(CommandPalette, { target: container });
		openCommandPalette('loki');
		await settle();
		expect(container.querySelector('#cmd-opt-section\\:c1\\:logs')).toBeNull();

		lokiEnabled.set(true);
		await settle();
		const option = container.querySelector<HTMLButtonElement>('#cmd-opt-section\\:c1\\:logs');
		expect(option).toBeTruthy();
		option!.click();
		await settle();
		expect(navMocks.goto).toHaveBeenCalledWith('/c/c1/logs?ns=apps');

		// Wildcard namespace is omitted.
		navMocks.goto.mockClear();
		navMocks.page.url = new URL('http://localhost/c/c1/resources/pods');
		openCommandPalette('loki');
		await settle();
		container.querySelector<HTMLButtonElement>('#cmd-opt-section\\:c1\\:logs')!.click();
		await settle();
		expect(navMocks.goto).toHaveBeenCalledWith('/c/c1/logs');
	});

	it('shows compact Loki link in LogsTab only when enabled, tracks container, and never leaks filter/line text', async () => {
		app = mount(LogsTab, {
			target: container,
			props: { clusterId: 'prod/1', pod: samplePod }
		});
		await settle();
		expect(container.querySelector('a.loki-history-link')).toBeNull();

		lokiEnabled.set(true);
		await settle();
		const filterInput = container.querySelector<HTMLInputElement>('input[type="search"]')!;
		filterInput.value = 'secret-runtime-line';
		filterInput.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();

		const link = container.querySelector<HTMLAnchorElement>('a.loki-history-link');
		expect(link?.getAttribute('href')).toBe(
			'/c/prod%2F1/logs?ns=apps&pod=web-frontend-7f98d&container=frontend'
		);
		expect(link?.getAttribute('href')).not.toContain('secret-runtime-line');
		expect(link?.getAttribute('href')).not.toContain('text=');

		// Switching container updates query param.
		const select = container.querySelector<HTMLSelectElement>('select.log-container-picker')!;
		select.value = 'sidecar';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		expect(link?.getAttribute('href')).toBe(
			'/c/prod%2F1/logs?ns=apps&pod=web-frontend-7f98d&container=sidecar'
		);
	});
});
