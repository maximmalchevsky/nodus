import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import LogsTab from '../lib/components/inspector/LogsTab.svelte';
import PodLogsPanel from '../lib/components/inspector/PodLogsPanel.svelte';
import YamlTab from '../lib/components/inspector/YamlTab.svelte';
import { api, ApiClientError } from '../lib/api/client';
import { getSharedWebSocket } from '../lib/api/websocket';
import * as telemetry from '../lib/api/telemetry';
import type { RawResource } from '../lib/api/types';

let app: Record<string, any> | undefined;
let target: HTMLDivElement;

async function settle() {
	flushSync();
	await tick();
	await Promise.resolve();
	flushSync();
}

function makePod(overrides: Partial<RawResource> = {}): RawResource {
	return {
		apiVersion: 'v1',
		kind: 'Pod',
		metadata: { name: 'demo-pod', namespace: 'apps', uid: 'demo-uid', ...overrides.metadata },
		spec: { containers: [{ name: 'api' }], ...overrides.spec },
		status: {
			phase: 'Running',
			containerStatuses: [{ name: 'api', ready: true, state: { running: {} } }],
			...overrides.status
		}
	};
}

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	target?.remove();
	vi.restoreAllMocks();
});

describe('Pod Logs and YAML visual cleanup & states', () => {
	it('renders unavailable LogsTab state once without duplicate alert box and supports Escape on settings popover', async () => {
		const ws = getSharedWebSocket();
		const subSpy = vi.spyOn(ws, 'subscribeLogs').mockReturnValue('sub-1');

		const waitingPod = makePod({
			metadata: { name: 'wait-pod', namespace: 'apps', uid: 'wait-uid' },
			status: {
				phase: 'Pending',
				containerStatuses: [{ name: 'api', ready: false, state: { waiting: { reason: 'ImagePullBackOff' } } }]
			}
		});

		target = document.createElement('div');
		document.body.append(target);
		app = mount(LogsTab, {
			target,
			props: { clusterId: 'c1', pod: waitingPod, initialContainer: 'api' }
		});
		await settle();

		expect(subSpy).not.toHaveBeenCalled();
		expect(target.querySelector('.alert-warning')).toBeNull();
		expect(target.querySelector('.logs-header-cols')).toBeNull();
		const stateEl = target.querySelector('.log-panel-state');
		expect(stateEl).not.toBeNull();
		expect(stateEl?.classList.contains('log-panel-state-warn')).toBe(true);
		const occurrences = (target.textContent || '').split('ImagePullBackOff').length - 1;
		expect(occurrences).toBe(1);

		const settingsBtn = target.querySelector<HTMLButtonElement>('button[aria-label="Настройки логов"]')!;
		expect(settingsBtn.getAttribute('aria-expanded')).toBe('false');
		settingsBtn.click();
		await settle();
		expect(settingsBtn.getAttribute('aria-expanded')).toBe('true');
		expect(target.querySelector('.settings-popover.open')).not.toBeNull();

		window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await settle();
		expect(settingsBtn.getAttribute('aria-expanded')).toBe('false');
		expect(target.querySelector('.settings-popover.open')).toBeNull();
	});

	it('renders LogsTab error, empty filter, clear button, and skips row expand when text is selected', async () => {
		let callbacks!: Parameters<ReturnType<typeof getSharedWebSocket>['subscribeLogs']>[0];
		const ws = getSharedWebSocket();
		vi.spyOn(ws, 'subscribeLogs').mockImplementation((cfg) => {
			callbacks = cfg;
			return 'sub-err';
		});
		vi.spyOn(ws, 'unsubscribe').mockImplementation(() => {});

		target = document.createElement('div');
		document.body.append(target);
		app = mount(LogsTab, {
			target,
			props: { clusterId: 'c1', pod: makePod(), initialContainer: 'api' }
		});
		await settle();

		callbacks.onLines({ lines: ['2026-12-04T10:00:00Z first line', '2026-12-04T10:00:01Z second line'] });
		await settle();

		const rowMain = target.querySelector<HTMLElement>('.log-row-main')!;
		expect(rowMain.getAttribute('aria-expanded')).toBe('false');

		// Simulate active text selection while clicking to copy
		const getSelSpy = vi.spyOn(window, 'getSelection').mockReturnValue({ toString: () => 'first line' } as Selection);
		rowMain.click();
		await settle();
		expect(rowMain.getAttribute('aria-expanded')).toBe('false');
		expect(target.querySelector('.log-inline-details')).toBeNull();
		getSelSpy.mockRestore();

		// Filter with no matching lines shows clean empty state and clear button
		const search = target.querySelector<HTMLInputElement>('input[type="search"]')!;
		search.value = 'nomatch';
		search.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(target.querySelector('.log-panel-state')?.textContent).toContain('nomatch');
		const clearBtn = target.querySelector<HTMLButtonElement>('button[aria-label="Очистить фильтр"]')!;
		expect(clearBtn).not.toBeNull();
		clearBtn.click();
		await settle();
		expect(target.querySelectorAll('.log-row-main')).toHaveLength(2);

		// Subscription error shows semantic high-contrast error notice
		callbacks.onError?.({ message: 'WebSocket connection lost' });
		await settle();
		const errNotice = target.querySelector('.log-inline-notice-error');
		expect(errNotice?.getAttribute('role')).toBe('alert');
		expect(errNotice?.textContent).toContain('WebSocket connection lost');
	});

	it('renders PodLogsPanel previous loading, error, empty, and truncated snapshot states cleanly', async () => {
		let resolveSnap!: (v: telemetry.LogSnapshot) => void;
		let rejectSnap!: (e: unknown) => void;
		const getPrev = vi
			.spyOn(telemetry, 'getPreviousLogs')
			.mockImplementationOnce(() => new Promise((r) => { resolveSnap = r; }))
			.mockImplementationOnce(() => new Promise((_r, rej) => { rejectSnap = rej; }))
			.mockResolvedValueOnce({ text: '', truncated: false });

		target = document.createElement('div');
		document.body.append(target);
		app = mount(PodLogsPanel, {
			target,
			props: { clusterId: 'c1', pod: makePod(), currentContainer: 'api', logMode: 'previous' }
		});
		await settle();

		// Loading state
		expect(target.querySelector('.log-panel-state')?.textContent).toContain('Загрузка предыдущих логов');
		expect(target.querySelector('.previous-controls .log-container-picker')).not.toBeNull();
		expect(target.querySelector('.previous-controls .hdr-btn-quiet')).not.toBeNull();

		// Truncated snapshot renders inside .previous-viewport
		resolveSnap({ text: 'line-a\nline-b', truncated: true });
		await settle();
		expect(target.querySelector('.log-inline-notice-info')?.textContent).toContain('Часть логов обрезана');
		expect(target.querySelector('.previous-viewport pre')?.textContent).toBe('line-a\nline-b');

		// Refresh -> error state
		target.querySelector<HTMLButtonElement>('.previous-controls .hdr-btn-quiet')!.click();
		await settle();
		rejectSnap(new ApiClientError(404, 'PREVIOUS_LOGS_MISSING', 'missing'));
		await settle();
		expect(target.querySelector('.log-inline-notice-error')?.textContent).toContain('нет логов предыдущего запуска');

		// Refresh -> empty snapshot state
		target.querySelector<HTMLButtonElement>('.previous-controls .hdr-btn-quiet')!.click();
		await settle();
		expect(getPrev).toHaveBeenCalledTimes(3);
		expect(target.querySelector('.log-panel-state')?.textContent).toContain('Снимок пуст.');
	});

	it('scopes yaml-console to Pod YAML with loading, error, empty, wrap, and copy states while keeping Secret/non-Pod intact', async () => {
		let resolveYaml!: (v: string) => void;
		let rejectYaml!: (e: unknown) => void;
		vi.spyOn(api, 'getResourceYaml')
			.mockImplementationOnce(() => new Promise((r) => { resolveYaml = r; }))
			.mockImplementationOnce(() => new Promise((_r, rej) => { rejectYaml = rej; }))
			.mockResolvedValueOnce('   ')
			.mockResolvedValueOnce('apiVersion: v1\nkind: Secret\n');

		target = document.createElement('div');
		document.body.append(target);
		app = mount(YamlTab, {
			target,
			props: { clusterId: 'c1', kind: 'pods', namespace: 'apps', name: 'demo-pod' }
		});
		await settle();

		expect(target.querySelector('.yaml-content')?.classList.contains('yaml-console')).toBe(true);
		expect(target.querySelector('.yaml-state')?.textContent).toContain('Загрузка YAML');
		const copyBtn = Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.includes('Копировать'))!;
		expect(copyBtn.disabled).toBe(true);

		resolveYaml('apiVersion: v1\nkind: Pod\nmetadata:\n  name: demo-pod');
		await settle();
		expect(copyBtn.disabled).toBe(false);

		const wrapBtn = target.querySelector<HTMLButtonElement>('[data-testid="yaml-wrap-toggle"]')!;
		expect(wrapBtn.getAttribute('aria-pressed')).toBe('true');
		wrapBtn.click();
		await settle();
		expect(wrapBtn.getAttribute('aria-pressed')).toBe('false');
		expect(target.querySelector<HTMLElement>('.yaml-pre')?.style.whiteSpace).toBe('pre');

		// Refresh -> 403 error banner
		const refreshBtn = target.querySelector<HTMLButtonElement>('.hdr-btn-quiet')!;
		refreshBtn.click();
		await settle();
		rejectYaml(new ApiClientError(403, 'FORBIDDEN', 'RBAC denied'));
		await settle();
		const errBanner = target.querySelector('.yaml-error-banner');
		expect(errBanner).not.toBeNull();
		expect(errBanner?.textContent).toContain('403 · Доступ запрещён');
		expect(errBanner?.textContent).toContain('get pods в namespace «apps»');
		expect(target.textContent).not.toContain('RBAC denied');

		// Retry -> empty YAML state
		errBanner?.querySelector('button')!.click();
		await settle();
		expect(target.querySelector('.yaml-state')?.textContent).toContain('YAML манифест пуст.');

		// Secret YAML remains non-console with security notice
		await unmount(app);
		app = mount(YamlTab, {
			target,
			props: { clusterId: 'c1', kind: 'secrets', namespace: 'apps', name: 'app-secrets' }
		});
		await settle();
		expect(target.querySelector('.yaml-content')?.classList.contains('yaml-console')).toBe(false);
		expect(target.querySelector('.alert-warning')?.textContent).toContain('Безопасная проекция');
	});
});
