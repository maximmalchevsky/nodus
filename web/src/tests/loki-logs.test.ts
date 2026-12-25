import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import LokiLogSearch from '../lib/components/logs/LokiLogSearch.svelte';
import { ApiClientError, api } from '../lib/api/client';
import * as client from '../lib/api/client';
import * as lokiApi from '../lib/api/loki';
import {
	LOKI_MAX_HIGHLIGHTS_PER_LINE,
	lokiErrorMessage,
	searchLokiLogs,
	splitLiteralMatches,
	validateLokiSearchInput,
	validateLokiSearchResult,
	type LokiSearchResult
} from '../lib/api/loki';
import { get } from 'svelte/store';
import {
	activeClusterId,
	activeResourceCount,
	availableNamespacesStore,
	isCurrentResourceClusterScoped,
	namespacesForbiddenStore
} from '../lib/stores/clusters';
import { capabilitiesLoaded, lokiEnabled } from '../lib/stores/features';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const START_MS = 1_700_000_000_000;
const END_MS = START_MS + 3_600_000;

function makeResult(overrides: Partial<LokiSearchResult> = {}): LokiSearchResult {
	return {
		source: 'loki',
		start: START_MS,
		end: END_MS,
		truncated: false,
		entries: [
			{
				time: END_MS - 123,
				pod: 'web-frontend-7f98d',
				container: 'frontend',
				line: 'request timeout [500] <img src=x onerror=alert(1)>'
			},
			{
				time: END_MS - 5000,
				pod: 'backend-api-54a8b',
				container: 'api',
				line: 'retry timeout after 2s'
			}
		],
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

function setField(selector: string, value: string, event = 'input') {
	const el = container.querySelector<HTMLInputElement | HTMLSelectElement>(selector)!;
	el.value = value;
	el.dispatchEvent(new Event(event, { bubbles: true }));
	flushSync();
}

async function submitSearch() {
	container.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
	await paint();
}

beforeEach(() => {
	vi.clearAllMocks();
	capabilitiesLoaded.set(true);
	lokiEnabled.set(true);
	activeClusterId.set('fixture');
	isCurrentResourceClusterScoped.set(true);
	activeResourceCount.set(99);
	availableNamespacesStore.set(['apps', 'default']);
	namespacesForbiddenStore.set(false);
	setLocale('en');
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
	capabilitiesLoaded.set(false);
	lokiEnabled.set(false);
	activeClusterId.set(null);
	isCurrentResourceClusterScoped.set(false);
	activeResourceCount.set(null);
	availableNamespacesStore.set([]);
	namespacesForbiddenStore.set(false);
	resetLocaleForTests();
	vi.restoreAllMocks();
});

describe('loki API client and helpers', () => {
	it('sends POST with CSRF, AbortSignal, omits empty optionals, and preserves literal whitespace in text', async () => {
		const reqSpy = vi.spyOn(client, 'request').mockResolvedValueOnce(makeResult());
		const checked = validateLokiSearchInput({
			namespace: ' apps ',
			pod: '  ',
			container: '',
			text: ' timeout ',
			range: '1h',
			limit: 200
		});
		expect(checked.error).toBeUndefined();
		expect(checked.payload).toEqual({
			namespace: 'apps',
			text: ' timeout ',
			range: '1h',
			limit: 200
		});

		const ac = new AbortController();
		const res = await searchLokiLogs('prod/1', checked.payload!, ac.signal);
		expect(res.entries).toHaveLength(2);
		expect(reqSpy).toHaveBeenCalledWith(
			'/api/v1/clusters/prod%2F1/logs/search',
			{
				method: 'POST',
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify(checked.payload),
				signal: ac.signal
			},
			true
		);
	});

	it('validates namespace, pod, container, UTF-8 byte length, control chars, range, and limit', () => {
		const valid = validateLokiSearchInput({
			namespace: 'apps',
			pod: 'web-frontend-7f98d',
			container: 'frontend',
			text: 'error',
			range: '15m',
			limit: 100
		});
		expect(valid.payload).toBeDefined();

		const badInputs = [
			{ namespace: '', range: '1h' as const, limit: 200 as const },
			{ namespace: '*', range: '1h' as const, limit: 200 as const },
			{ namespace: '_cluster', range: '1h' as const, limit: 200 as const },
			{ namespace: 'Bad_NS', range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', pod: 'BAD_POD', range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', container: 'a.b', range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', text: 'line1\nline2', range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', text: 'a\x00b', range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', text: 'a\tb', range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', text: 'a\u0080b', range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', text: 'a\u009fb', range: '1h' as const, limit: 200 as const },
			// 129 Cyrillic characters = 258 UTF-8 bytes > 256
			{ namespace: 'apps', text: 'я'.repeat(129), range: '1h' as const, limit: 200 as const },
			{ namespace: 'apps', range: '2h' as '1h', limit: 200 as const },
			{ namespace: 'apps', range: '1h' as const, limit: 50 as 100 }
		];
		for (const bad of badInputs) {
			expect(validateLokiSearchInput(bad, 'en').error).toBeTruthy();
		}
		// Exactly 256 UTF-8 bytes (128 Cyrillic characters) succeeds
		expect(validateLokiSearchInput({ namespace: 'apps', text: 'я'.repeat(128), range: '1h', limit: 200 }).payload).toBeDefined();
	});

	it('strictly validates Loki search response shape, [start,end), newest-first ordering, and limit', () => {
		expect(validateLokiSearchResult(makeResult({ entries: [] }), 100).entries).toEqual([]);
		expect(validateLokiSearchResult(makeResult(), 100).entries).toHaveLength(2);

		const badResponses: unknown[] = [
			null,
			{ ...makeResult(), source: 'prometheus' },
			{ ...makeResult(), start: -1 },
			{ ...makeResult(), start: START_MS + 0.5 },
			{ ...makeResult(), end: START_MS },
			{ ...makeResult(), truncated: 'no' },
			{ ...makeResult(), entries: 'bad' },
			{ ...makeResult(), entries: [{ time: START_MS - 1, pod: 'p', container: 'c', line: 'x' }] },
			{ ...makeResult(), entries: [{ time: END_MS, pod: 'p', container: 'c', line: 'x' }] }, // end exclusive
			{ ...makeResult(), entries: [{ time: START_MS + 100, pod: 'p', container: 'c', line: 'a' }, { time: START_MS + 200, pod: 'p', container: 'c', line: 'b' }] }, // ascending
			{ ...makeResult(), entries: [{ time: START_MS + 0.5, pod: 'p', container: 'c', line: 'x' }] },
			{ ...makeResult(), entries: [{ time: START_MS, pod: 1, container: 'c', line: 'x' }] }
		];
		for (const bad of badResponses) {
			expect(() => validateLokiSearchResult(bad, 100)).toThrow(ApiClientError);
		}
		expect(() => validateLokiSearchResult(makeResult(), 1 as 100)).toThrow(ApiClientError);
	});

	it('highlights literal case-sensitive matches without regex or HTML and maps errors safely', () => {
		expect(splitLiteralMatches('Timeout [500] timeout [500]', 'timeout [500]')).toEqual([
			{ text: 'Timeout [500] ', match: false },
			{ text: 'timeout [500]', match: true }
		]);
		// Highlights bounded to 32 per line; remainder kept as plain text
		const repeated = 'x'.repeat(50);
		const segs = splitLiteralMatches(repeated, 'x');
		expect(segs.filter((s) => s.match)).toHaveLength(LOKI_MAX_HIGHLIGHTS_PER_LINE);
		expect(segs.map((s) => s.text).join('')).toBe(repeated);
		expect(segs.at(-1)).toEqual({ text: 'x'.repeat(50 - LOKI_MAX_HIGHLIGHTS_PER_LINE), match: false });
		const secret = 'http://monitoring/loki:3100/proxy?query={namespace="apps"}';
		expect(lokiErrorMessage(new ApiClientError(403, 'FORBIDDEN', secret), 'en')).not.toContain('loki:3100');
		expect(lokiErrorMessage(new ApiClientError(403, 'FORBIDDEN', secret), 'ru')).toContain('pods/log');
		expect(lokiErrorMessage(new ApiClientError(429, 'LIMIT_EXCEEDED', secret), 'en')).toContain('limit');
		expect(lokiErrorMessage(new ApiClientError(502, 'LOKI_UNAVAILABLE', secret), 'en')).toContain('unavailable');
		expect(lokiErrorMessage(new ApiClientError(502, 'INVALID_LOGS', secret), 'en')).toContain('invalid');
	});
});

describe('LokiLogSearch UI and lifecycle', () => {
	it('shows safe disabled deep-link and checking states without triggering searches', async () => {
		const searchSpy = vi.spyOn(lokiApi, 'searchLokiLogs');
		capabilitiesLoaded.set(false);
		lokiEnabled.set(false);
		app = mount(LokiLogSearch, { target: container, props: { clusterId: 'fixture', initialNamespace: 'apps' } });
		await paint();
		expect(container.textContent).toContain('Checking Loki availability');
		expect(searchSpy).not.toHaveBeenCalled();

		capabilitiesLoaded.set(true);
		await paint();
		expect(container.textContent).toContain('disabled on the server');
		expect(container.querySelector('form')).toBeNull();
		expect(searchSpy).not.toHaveBeenCalled();
	});

	it('adopts concrete namespace, requires namespace when empty, avoids auto-search, and submits defaults 1h/200', async () => {
		const searchSpy = vi.spyOn(lokiApi, 'searchLokiLogs').mockResolvedValueOnce(makeResult({ truncated: true }));
		app = mount(LokiLogSearch, { target: container, props: { clusterId: 'fixture', initialNamespace: 'apps' } });
		await paint();

		expect(searchSpy).not.toHaveBeenCalled();
		expect(container.querySelector<HTMLInputElement>('[name="namespace"]')?.value).toBe('apps');
		expect([...container.querySelectorAll('datalist option')].map((o) => o.getAttribute('value'))).toEqual(['apps', 'default']);
		expect(container.querySelector<HTMLSelectElement>('[name="range"]')?.value).toBe('1h');
		expect(container.querySelector<HTMLSelectElement>('[name="limit"]')?.value).toBe('200');

		setField('[name="text"]', 'timeout');
		await submitSearch();

		expect(searchSpy).toHaveBeenCalledTimes(1);
		expect(searchSpy).toHaveBeenCalledWith(
			'fixture',
			{ namespace: 'apps', text: 'timeout', range: '1h', limit: 200 },
			expect.any(AbortSignal)
		);
		expect(container.textContent).toContain('Results: 2');
		expect(container.textContent).toContain('truncated');
		expect(container.textContent).toContain('web-frontend-7f98d/frontend');
		// Millisecond timestamp formatted
		expect(container.textContent).toMatch(/\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3}/);
		// Safe literal highlight, zero raw HTML injection
		expect(container.querySelectorAll('mark.loki-hit')).toHaveLength(2);
		expect(container.querySelector('img')).toBeNull();
		expect(container.textContent).toContain('<img src=x onerror=alert(1)>');

		// Wrap toggle defaults to true and toggles off/on cleanly
		const wrapToggle = container.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
		expect(wrapToggle.checked).toBe(true);
		expect(container.querySelector('.loki-log-surface')?.classList.contains('wrap')).toBe(true);
		wrapToggle.checked = false;
		wrapToggle.dispatchEvent(new Event('change', { bubbles: true }));
		flushSync();
		expect(container.querySelector('.loki-log-surface')?.classList.contains('wrap')).toBe(false);

		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		const copyAllBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('Copy all'))!;
		copyAllBtn.click();
		await paint();
		expect(writeText).toHaveBeenCalledTimes(1);
		expect(writeText.mock.calls[0][0]).toContain('web-frontend-7f98d/frontend');

		// Editing filter clears stale results immediately
		setField('[name="namespace"]', '');
		expect(container.querySelector('.loki-log-surface')).toBeNull();
		await submitSearch();
		expect(container.textContent).toContain('single valid namespace');
		expect(searchSpy).toHaveBeenCalledTimes(1);
	});

	it('cancels in-flight requests, ignores late replies, handles cluster switch, empty results, clear, unmount, and RU copy', async () => {
		const late1 = deferred<LokiSearchResult>();
		const late2 = deferred<LokiSearchResult>();
		const searchSpy = vi
			.spyOn(lokiApi, 'searchLokiLogs')
			.mockReturnValueOnce(late1.promise)
			.mockResolvedValueOnce(makeResult({ entries: [] }))
			.mockReturnValueOnce(late2.promise);

		app = mount(Harness, {
			target: container,
			props: { component: LokiLogSearch, initial: { clusterId: 'c1', initialNamespace: 'apps' } }
		});
		await paint();

		setField('[name="text"]', 'timeout');
		await submitSearch();
		expect(container.textContent).toContain('Searching Loki logs');
		const cancelBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('Cancel'))!;
		cancelBtn.click();
		await paint();
		expect(searchSpy.mock.calls[0][2].aborted).toBe(true);
		late1.resolve(makeResult());
		await paint();
		expect(container.querySelector('.loki-log-surface')).toBeNull();

		// Empty result state + RU copy
		setLocale('ru');
		await submitSearch();
		expect(container.textContent).toContain('Совпадений не найдено.');
		expect(container.textContent).toContain('Найдено: 0');

		// Clear resets optional filters and results
		setField('[name="pod"]', 'web-frontend-7f98d');
		const clearBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('Очистить'))!;
		clearBtn.click();
		await paint();
		expect(container.querySelector<HTMLInputElement>('[name="pod"]')?.value).toBe('');
		expect(container.querySelector<HTMLInputElement>('[name="text"]')?.value).toBe('');

		// Cluster switch aborts in-flight and clears state
		setField('[name="text"]', 'secret-query');
		await submitSearch();
		const inflight = searchSpy.mock.calls[2][2];
		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({ clusterId: 'c2', initialNamespace: '' });
		await paint();
		expect(inflight.aborted).toBe(true);
		expect(container.querySelector<HTMLInputElement>('[name="text"]')?.value).toBe('');
		expect(container.querySelector<HTMLInputElement>('[name="namespace"]')?.value).toBe('');
		late2.resolve(makeResult());
		await paint();
		expect(container.querySelector('.loki-log-surface')).toBeNull();
	});

	it('prefills valid pod/container only with concrete ns, clears stale state on ns->all/other and pod/container switch, and never fakes clipboard success', async () => {
		const late = deferred<LokiSearchResult>();
		const searchSpy = vi
			.spyOn(lokiApi, 'searchLokiLogs')
			.mockResolvedValueOnce(makeResult())
			.mockReturnValueOnce(late.promise)
			.mockResolvedValueOnce(makeResult());

		app = mount(Harness, {
			target: container,
			props: {
				component: LokiLogSearch,
				initial: {
					clusterId: 'c1',
					initialNamespace: 'apps',
					initialPod: 'web-frontend-7f98d',
					initialContainer: 'frontend'
				}
			}
		});
		await paint();

		// Header has inline source label, no cluster hash or badge
		expect(container.querySelector('.loki-badge')).toBeNull();
		expect(container.querySelector('.loki-cluster')).toBeNull();
		expect(container.textContent).toContain('Source: Loki');
		expect(container.querySelector<HTMLInputElement>('[name="namespace"]')?.value).toBe('apps');
		expect(container.querySelector<HTMLInputElement>('[name="pod"]')?.value).toBe('web-frontend-7f98d');
		expect(container.querySelector<HTMLInputElement>('[name="container"]')?.value).toBe('frontend');
		expect(searchSpy).not.toHaveBeenCalled();

		// Submit once and test clipboard absence & rejection
		await submitSearch();
		expect(searchSpy).toHaveBeenCalledTimes(1);
		Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
		const copyAllBtn = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('Copy all'))!;
		copyAllBtn.click();
		await paint();
		expect(container.textContent).not.toContain('Copied');

		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
			configurable: true
		});
		copyAllBtn.click();
		await paint();
		expect(container.textContent).not.toContain('Copied');

		// Changing namespace in same cluster drops preserved old pod/container params and clears stale results
		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({
			initialNamespace: 'default',
			initialPod: 'web-frontend-7f98d',
			initialContainer: 'frontend'
		});
		await paint();
		expect(container.querySelector<HTMLInputElement>('[name="namespace"]')?.value).toBe('default');
		expect(container.querySelector<HTMLInputElement>('[name="pod"]')?.value).toBe('');
		expect(container.querySelector<HTMLInputElement>('[name="container"]')?.value).toBe('');
		expect(container.querySelector('.loki-log-surface')).toBeNull();

		// Changing from concrete namespace to all ('') aborts in-flight and clears results/filters
		await submitSearch();
		const inflight = searchSpy.mock.calls[1][2];
		harness.update({ initialNamespace: '', initialPod: 'stale-pod', initialContainer: 'stale-c' });
		await paint();
		expect(inflight.aborted).toBe(true);
		expect(container.querySelector<HTMLInputElement>('[name="namespace"]')?.value).toBe('');
		expect(container.querySelector<HTMLInputElement>('[name="pod"]')?.value).toBe('');
		expect(container.querySelector<HTMLInputElement>('[name="container"]')?.value).toBe('');
		late.resolve(makeResult());
		await paint();
		expect(container.querySelector('.loki-log-surface')).toBeNull();

		// Switching pod/container within the same concrete namespace prefills and clears stale results
		harness.update({
			initialNamespace: 'apps',
			initialPod: 'backend-api-54a8b',
			initialContainer: 'api'
		});
		await paint();
		expect(container.querySelector<HTMLInputElement>('[name="namespace"]')?.value).toBe('apps');
		expect(container.querySelector<HTMLInputElement>('[name="pod"]')?.value).toBe('backend-api-54a8b');
		expect(container.querySelector<HTMLInputElement>('[name="container"]')?.value).toBe('api');

		// Same namespace, new pod clears stale results
		await submitSearch();
		harness.update({
			initialNamespace: 'apps',
			initialPod: 'worker-0',
			initialContainer: 'worker'
		});
		await paint();
		expect(container.querySelector<HTMLInputElement>('[name="pod"]')?.value).toBe('worker-0');
		expect(container.querySelector<HTMLInputElement>('[name="container"]')?.value).toBe('worker');
		expect(container.querySelector('.loki-log-surface')).toBeNull();
	});

	it('initializes deep-link shell state, clears stale namespaces on cluster change, handles 403, and avoids empty-list loops', async () => {
		activeClusterId.set(null);
		isCurrentResourceClusterScoped.set(true);
		activeResourceCount.set(42);
		availableNamespacesStore.set(['stale-ns']);
		namespacesForbiddenStore.set(true);

		const lateNs = deferred<{ items: { apiVersion: string; kind: string; metadata: { name: string } }[]; resourceVersion: string }>();
		const nsSpy = vi
			.spyOn(api, 'getAllResources')
			.mockReturnValueOnce(lateNs.promise)
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'no ns list'))
			.mockResolvedValueOnce({ items: [], resourceVersion: '1' });

		app = mount(Harness, {
			target: container,
			props: { component: LokiLogSearch, initial: { clusterId: 'c1', initialNamespace: 'apps' } }
		});
		await paint();

		expect(get(activeClusterId)).toBe('c1');
		expect(get(isCurrentResourceClusterScoped)).toBe(false);
		expect(get(activeResourceCount)).toBeNull();
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(false);
		expect(nsSpy).toHaveBeenCalledTimes(1);
		const firstSignal = nsSpy.mock.calls[0][3]!;

		// Switching cluster aborts stale namespace fetch, ignores late reply, and records 403
		const harness = app as unknown as { update: (p: Record<string, unknown>) => void };
		harness.update({ clusterId: 'c2', initialNamespace: 'apps' });
		await paint();
		expect(firstSignal.aborted).toBe(true);
		lateNs.resolve({
			items: [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'from-c1' } }],
			resourceVersion: '1'
		});
		await paint();
		expect(get(activeClusterId)).toBe('c2');
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(true);
		expect(nsSpy).toHaveBeenCalledTimes(2);

		// Empty response on c3 loads once without looping
		harness.update({ clusterId: 'c3', initialNamespace: '' });
		await paint();
		expect(get(activeClusterId)).toBe('c3');
		expect(get(availableNamespacesStore)).toEqual([]);
		expect(get(namespacesForbiddenStore)).toBe(false);
		expect(nsSpy).toHaveBeenCalledTimes(3);
	});

	it('aborts in-flight search on unmount', async () => {
		const late = deferred<LokiSearchResult>();
		const searchSpy = vi.spyOn(lokiApi, 'searchLokiLogs').mockReturnValueOnce(late.promise);
		app = mount(LokiLogSearch, { target: container, props: { clusterId: 'fixture', initialNamespace: 'apps' } });
		await paint();
		await submitSearch();
		const signal = searchSpy.mock.calls[0][2];
		expect(signal.aborted).toBe(false);
		await unmount(app);
		app = undefined;
		expect(signal.aborted).toBe(true);
		late.resolve(makeResult());
		await Promise.resolve();
	});
});
