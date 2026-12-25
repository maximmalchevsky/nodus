import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';

vi.mock('../lib/api/resourceActions', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../lib/api/resourceActions')>();
	return {
		...actual,
		previewResourceAction: vi.fn(),
		commitResourceAction: vi.fn()
	};
});

import BulkWorkloadDialog from '../lib/components/resources/BulkWorkloadDialog.svelte';
import { ApiClientError } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';
import {
	commitResourceAction,
	previewResourceAction,
	type ResourceActionPreview
} from '../lib/api/resourceActions';
import { clustersStore } from '../lib/stores/clusters';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

const previewMock = vi.mocked(previewResourceAction);
const commitMock = vi.mocked(commitResourceAction);

function makeWorkload(
	resource: 'deployments' | 'statefulsets',
	namespace: string,
	name: string,
	uid: string,
	rv: string,
	replicas = 2
): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: resource === 'deployments' ? 'Deployment' : 'StatefulSet',
		metadata: { namespace, name, uid, resourceVersion: rv },
		spec: { replicas }
	};
}

function makePreview(
	clusterId: string,
	resource: 'deployments' | 'statefulsets',
	item: RawResource,
	previewId: string,
	before: unknown,
	after: unknown,
	ttlMs = 60_000
): ResourceActionPreview {
	return {
		previewId,
		expiresAt: new Date(Date.now() + ttlMs).toISOString(),
		target: {
			clusterId,
			resource,
			kind: resource === 'deployments' ? 'Deployment' : 'StatefulSet',
			namespace: item.metadata.namespace!,
			name: item.metadata.name
		},
		effect: 'dry-run ok',
		before,
		after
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

let legacyView: ReturnType<typeof createClassComponent> | undefined;
let host: HTMLDivElement;

async function paint() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
	}
	flushSync();
	await tick();
	flushSync();
}

function setInput(selector: string, value: string) {
	const el = host.querySelector<HTMLInputElement>(selector)!;
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

async function submitForm() {
	host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
	await paint();
}

function openDialog(overrides: {
	clusterId?: string;
	resource?: 'deployments' | 'statefulsets';
	action?: 'scale' | 'restart' | 'delete';
	targets: RawResource[];
	items?: RawResource[];
	onClose?: (attempted: boolean) => void;
}) {
	const props = {
		clusterId: overrides.clusterId ?? 'prod-1',
		resource: overrides.resource ?? 'deployments',
		action: (overrides.action ?? 'scale') as 'scale' | 'restart',
		targets: overrides.targets,
		items: overrides.items ?? overrides.targets.map((t) => structuredClone(t)),
		onClose: overrides.onClose ?? vi.fn()
	};
	host = document.createElement('div');
	document.body.append(host);
	legacyView = createClassComponent({ component: BulkWorkloadDialog, target: host, props });
	flushSync();
	return legacyView;
}

function setPropsState(comp: ReturnType<typeof createClassComponent>, patch: Record<string, unknown>) {
	comp.$set(patch);
	flushSync();
}

function destroyView() {
	if (legacyView) {
		legacyView.$destroy();
		legacyView = undefined;
	}
	host?.remove();
}

beforeEach(() => {
	vi.clearAllMocks();
	setLocale('en');
	clustersStore.set([
		{
			id: 'prod-1',
			displayName: 'Production EU',
			context: 'prod-eu',
			server: 'https://example.invalid',
			source: 'upload',
			insecureTLS: false,
			status: 'connected'
		}
	]);
	vi.spyOn(HTMLDialogElement.prototype, 'showModal').mockImplementation(function (this: HTMLDialogElement) {
		this.open = true;
	});
	vi.spyOn(HTMLDialogElement.prototype, 'close').mockImplementation(function (this: HTMLDialogElement) {
		this.open = false;
	});
});

afterEach(async () => {
	destroyView();
	vi.useRealTimers();
	resetLocaleForTests();
	vi.restoreAllMocks();
});

describe('BulkWorkloadDialog validation and limits', () => {
	it('rejects more than 10 targets and unsupported delete action', () => {
		const eleven = Array.from({ length: 11 }, (_, i) =>
			makeWorkload('deployments', 'apps', `dep-${i}`, `uid-${i}`, '100')
		);
		openDialog({ targets: eleven });
		expect(host.textContent).toContain('Maximum per bulk operation is 10');
		expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true);
		destroyView();

		openDialog({
			targets: [makeWorkload('deployments', 'apps', 'dep-0', 'uid-0', '100')],
			action: 'delete'
		});
		expect(host.textContent).toContain('Only scale and restart are supported');
		expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true);
	});

	it('rejects duplicate targets and invalid replicas, warns on scale zero and non-atomic execution', () => {
		const a = makeWorkload('deployments', 'apps', 'api', 'u1', '1');
		openDialog({ targets: [a, a] });
		expect(host.textContent).toContain('duplicate');
		expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true);
		destroyView();

		openDialog({ targets: [a, makeWorkload('deployments', 'apps', 'web', 'u2', '2')] });
		expect(host.textContent).toContain('Requests run sequentially and stop on the first error');
		expect(host.textContent).toContain('Earlier changes remain');
		expect(host.textContent).toContain('nothing is retried automatically');
		expect(host.textContent).toContain('Production EU (prod-1)');
		expect(host.querySelector('.bw-meta')).toBeNull();
		// Cluster ID shown strictly once (no duplicate metadata rows)
		expect(host.textContent!.match(/prod-1/g)?.length).toBe(1);

		for (const bad of ['-1', '1.5', '1e2', '2147483648', 'abc']) {
			setInput('[name="replicas"]', bad);
			expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true);
		}
		setInput('[name="replicas"]', '0');
		expect(host.textContent).toContain('Scaling to 0 stops all desired replicas across 2 resources');
		expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(false);
	});

	it('keeps targets immutable snapshot in displayed order when caller mutates array', async () => {
		const a = makeWorkload('deployments', 'apps', 'first', 'u1', '10');
		const b = makeWorkload('deployments', 'apps', 'second', 'u2', '20');
		const list = [b, a];
		const comp = openDialog({ action: 'restart', targets: list, items: [a, b] });
		list.reverse();
		list.push(makeWorkload('deployments', 'apps', 'third', 'u3', '30'));
		setPropsState(comp, { targets: [] });
		await paint();

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'p-b', '', '2026-12-20T10:00:00Z'))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'p-a', '', '2026-12-20T10:00:00Z'));

		await submitForm();
		expect(previewMock.mock.calls.map((c) => c[1].name)).toEqual(['second', 'first']);
	});
});

describe('BulkWorkloadDialog sequential preview and commit guards', () => {
	it('previews sequentially with expectedUid, blocks commit on partial failure or reply mismatch, and resets on edit', async () => {
		const a = makeWorkload('deployments', 'apps', 'alpha', 'u1', '10', 2);
		const b = makeWorkload('deployments', 'apps', 'beta', 'u2', '20', 3);
		openDialog({ targets: [a, b] });

		const d1 = deferred<ResourceActionPreview>();
		const d2 = deferred<ResourceActionPreview>();
		previewMock.mockReturnValueOnce(d1.promise).mockReturnValueOnce(d2.promise);

		setInput('[name="replicas"]', '4');
		await submitForm();
		expect(previewMock).toHaveBeenCalledTimes(1);
		expect(previewMock).toHaveBeenNthCalledWith(
			1,
			'prod-1',
			{ action: 'scale', resource: 'deployments', namespace: 'apps', name: 'alpha', expectedUid: 'u1', replicas: 4 },
			expect.any(AbortSignal)
		);

		d1.resolve(makePreview('prod-1', 'deployments', a, 'prev-1', 2, 4));
		await paint();
		expect(previewMock).toHaveBeenCalledTimes(2);

		d2.reject(new ApiClientError(403, 'FORBIDDEN', 'denied'));
		await paint();
		expect(host.textContent).toContain('Not all previews succeeded');
		expect(host.textContent).toContain('2');
		expect(host.textContent).toContain('4');
		expect(host.textContent).toContain('Operation denied');
		expect(host.querySelector('[name="typedCount"]')).toBeNull();
		expect(commitMock).not.toHaveBeenCalled();

		// Duplicate previewId is rejected
		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'dup', 2, 4))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'dup', 3, 4));
		await submitForm();
		expect(host.textContent).toContain('whitespace, or duplicate preview token');
		expect(host.querySelector('[name="typedCount"]')).toBeNull();

		// Valid previews unlock confirmation, editing resets preview and typedCount
		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'ok-1', 2, 4))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'ok-2', 3, 4));
		await submitForm();
		expect(host.querySelector('[name="typedCount"]')).not.toBeNull();

		setInput('[name="typedCount"]', '2');
		setInput('[name="replicas"]', '5');
		expect(host.querySelector('[name="typedCount"]')).toBeNull();
		expect(host.textContent).toContain('Preview');
	});

	it('allows fresh preview after editing replicas during an in-flight preview', async () => {
		const a = makeWorkload('deployments', 'apps', 'alpha', 'u1', '10', 2);
		openDialog({ targets: [a] });

		const inflight = deferred<ResourceActionPreview>();
		previewMock.mockReturnValueOnce(inflight.promise);
		setInput('[name="replicas"]', '3');
		await submitForm();
		expect(previewMock).toHaveBeenCalledTimes(1);

		setInput('[name="replicas"]', '4');
		inflight.resolve(makePreview('prod-1', 'deployments', a, 'stale-prev', 2, 3));
		await paint();

		previewMock.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'fresh-prev', 2, 4));
		await submitForm();
		expect(previewMock).toHaveBeenCalledTimes(2);
		expect(host.querySelector('[name="typedCount"]')).not.toBeNull();
	});

	it('commits sequentially, ignores RV changes on already accepted targets, enforces typed count and duplicate guard', async () => {
		const a = makeWorkload('statefulsets', 'db', 'pg-a', 'u1', '10', 1);
		const b = makeWorkload('statefulsets', 'db', 'pg-b', 'u2', '20', 1);
		const onClose = vi.fn();
		const comp = openDialog({ resource: 'statefulsets', action: 'restart', targets: [a, b], onClose });

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'statefulsets', a, 'p1', '', '2026-12-20T10:00:00Z'))
			.mockResolvedValueOnce(makePreview('prod-1', 'statefulsets', b, 'p2', '', '2026-12-20T10:00:01Z'));
		await submitForm();

		for (const badCount of ['', '1', ' 2', '02', '2 ']) {
			setInput('[name="typedCount"]', badCount);
			expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true);
		}
		setInput('[name="typedCount"]', '2');
		expect(host.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(false);

		const c1 = deferred<{ accepted: boolean }>();
		const c2 = deferred<{ accepted: boolean }>();
		commitMock.mockReturnValueOnce(c1.promise).mockReturnValueOnce(c2.promise);

		// Double submit fires only one commit call for target 0
		const form = host.querySelector('form')!;
		form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		await paint();

		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(commitMock).toHaveBeenNthCalledWith(1, 'prod-1', 'p1', {
			action: 'restart',
			resource: 'statefulsets',
			namespace: 'db',
			name: 'pg-a',
			expectedUid: 'u1'
		});

		// Escape / cancel disabled while committing
		host.querySelector('dialog')!.dispatchEvent(new Event('cancel', { cancelable: true }));
		expect(onClose).not.toHaveBeenCalled();

		c1.resolve({ accepted: true });
		// Simulate live table refresh bumping RV of accepted target pg-a ONLY
		setPropsState(comp, { items: [makeWorkload('statefulsets', 'db', 'pg-a', 'u1', '11', 1), b] });
		await paint();

		// pg-b must NOT be invalidated by pg-a's updated RV
		expect(commitMock).toHaveBeenCalledTimes(2);
		expect(commitMock).toHaveBeenNthCalledWith(2, 'prod-1', 'p2', {
			action: 'restart',
			resource: 'statefulsets',
			namespace: 'db',
			name: 'pg-b',
			expectedUid: 'u2'
		});

		c2.resolve({ accepted: true });
		await paint();

		expect(host.textContent).toContain('Accepted: 2 of 2');
		host.querySelector<HTMLButtonElement>('footer button')!.click();
		expect(onClose).toHaveBeenCalledWith(true);
	});

	it('stops on first commit failure without retry or reversal and keeps per-target statuses', async () => {
		const a = makeWorkload('deployments', 'apps', 'one', 'u1', '1');
		const b = makeWorkload('deployments', 'apps', 'two', 'u2', '2');
		const c = makeWorkload('deployments', 'apps', 'three', 'u3', '3');
		openDialog({ action: 'restart', targets: [a, b, c] });

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'p1', '', 't1'))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'p2', '', 't2'))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', c, 'p3', '', 't3'));
		await submitForm();
		setInput('[name="typedCount"]', '3');

		commitMock
			.mockResolvedValueOnce({ accepted: true })
			.mockRejectedValueOnce(new ApiClientError(409, 'RESOURCE_CHANGED', 'conflict'));
		await submitForm();

		expect(commitMock).toHaveBeenCalledTimes(2);
		expect(host.textContent).toContain('Accepted: 1, failed: 1, unknown: 0, not attempted: 1');
		expect(host.textContent).toContain('earlier changes remain');
		expect(host.textContent).not.toContain('Expiry');
		expect(host.textContent).not.toContain('Editing this value resets');
	});

	it('stops on unknown outcome (502) and keeps remaining targets not attempted', async () => {
		const a = makeWorkload('deployments', 'apps', 'one', 'u1', '1');
		const b = makeWorkload('deployments', 'apps', 'two', 'u2', '2');
		openDialog({ action: 'restart', targets: [a, b] });

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'p1', '', 't1'))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'p2', '', 't2'));
		await submitForm();
		setInput('[name="typedCount"]', '2');

		commitMock.mockRejectedValueOnce(new ApiClientError(502, 'OUTCOME_UNKNOWN', 'unknown'));
		await submitForm();

		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(host.textContent).toContain('Accepted: 0, failed: 0, unknown: 1, not attempted: 1');
	});

	it('stops before committing a remaining target that became stale in live items', async () => {
		const a = makeWorkload('deployments', 'apps', 'one', 'u1', '1');
		const b = makeWorkload('deployments', 'apps', 'two', 'u2', '2');
		const comp = openDialog({ action: 'restart', targets: [a, b] });

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'p1', '', 't1'))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'p2', '', 't2'));
		await submitForm();
		setInput('[name="typedCount"]', '2');

		const c1 = deferred<{ accepted: boolean }>();
		commitMock.mockReturnValueOnce(c1.promise);
		await submitForm();

		// Both accepted target RV AND remaining target RV change
		setPropsState(comp, {
			items: [
				makeWorkload('deployments', 'apps', 'one', 'u1', '99'),
				makeWorkload('deployments', 'apps', 'two', 'u2', '22')
			]
		});
		c1.resolve({ accepted: true });
		await paint();

		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(host.textContent).toContain('Accepted: 1, failed: 0, unknown: 0, not attempted: 1');
		expect(host.textContent).toContain('became stale');
	});

	it('expires previews before commit and stops mid-batch if a later token expires', async () => {
		vi.useFakeTimers();
		const a = makeWorkload('deployments', 'apps', 'one', 'u1', '1');
		const b = makeWorkload('deployments', 'apps', 'two', 'u2', '2');
		const onClose = vi.fn();
		openDialog({ action: 'restart', targets: [a, b], onClose });

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'p1', '', 't1', 5_000))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'p2', '', 't2', 10_000));
		await submitForm();

		vi.advanceTimersByTime(6_000);
		await paint();
		expect(host.textContent).toContain('expired');
		expect(host.querySelector('[name="typedCount"]')).toBeNull();
		expect(commitMock).not.toHaveBeenCalled();

		// Re-preview and expire target 2 while target 1 is committing
		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'p3', '', 't3', 5_000))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'p4', '', 't4', 10_000));
		await submitForm();
		setInput('[name="typedCount"]', '2');

		const c1 = deferred<{ accepted: boolean }>();
		commitMock.mockReturnValueOnce(c1.promise);
		await submitForm();
		expect(commitMock).toHaveBeenCalledTimes(1);

		vi.advanceTimersByTime(11_000);
		c1.resolve({ accepted: true });
		await paint();
		expect(commitMock).toHaveBeenCalledTimes(1);
		expect(host.textContent).toContain('Preview expired before apps/two');
		expect(host.textContent).toContain('Accepted: 1, failed: 0, unknown: 0, not attempted: 1');
	});

	it('does not dispatch subsequent commits after unmount', async () => {
		const a = makeWorkload('deployments', 'apps', 'one', 'u1', '1');
		const b = makeWorkload('deployments', 'apps', 'two', 'u2', '2');
		openDialog({ action: 'restart', targets: [a, b] });

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'p1', '', 't1'))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'p2', '', 't2'));
		await submitForm();
		setInput('[name="typedCount"]', '2');

		const c1 = deferred<{ accepted: boolean }>();
		commitMock.mockReturnValueOnce(c1.promise);
		await submitForm();
		expect(commitMock).toHaveBeenCalledTimes(1);

		destroyView();
		c1.resolve({ accepted: true });
		await Promise.resolve();
		await Promise.resolve();

		expect(commitMock).toHaveBeenCalledTimes(1);
	});

	it('hides obsolete expiry and editing guidance on done/stopped, and rejects malformed scale and restart previews', async () => {
		const a = makeWorkload('deployments', 'apps', 'alpha', 'u1', '1', 2);
		openDialog({ action: 'scale', targets: [a] });
		setInput('[name="replicas"]', '4');

		const malformedScale: Partial<ResourceActionPreview>[] = [
			{ previewId: '   ', before: 2, after: 4 },
			{ previewId: ' pad ', before: 2, after: 4 },
			{ previewId: 'm1', before: undefined, after: 4 },
			{ previewId: 'm2', before: '2', after: 4 },
			{ previewId: 'm3', before: 2.5, after: 4 },
			{ previewId: 'm4', before: -1, after: 4 },
			{ previewId: 'm5', before: 2, after: undefined },
			{ previewId: 'm6', before: 2, after: '4' },
			{ previewId: 'm7', before: 2, after: 3 }
		];
		for (const bad of malformedScale) {
			previewMock.mockResolvedValueOnce({
				...makePreview('prod-1', 'deployments', a, 'ok', 2, 4),
				...bad
			});
			await submitForm();
			expect(host.querySelector('[name="typedCount"]')).toBeNull();
			expect(commitMock).not.toHaveBeenCalled();
		}

		// Valid scale preview and completion hides Expiry column and edit hint
		previewMock.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'ok-scale', 0, 4));
		await submitForm();
		expect(host.textContent).toContain('Expiry');
		expect(host.textContent).toContain('Editing this value resets');
		setInput('[name="typedCount"]', '1');
		commitMock.mockResolvedValueOnce({ accepted: true });
		await submitForm();
		expect(host.textContent).toContain('Accepted: 1 of 1');
		expect(host.textContent).not.toContain('Expiry');
		expect(host.textContent).not.toContain('Editing this value resets');
		expect(host.querySelector('[name="replicas"]')).toBeNull();
		expect(host.textContent).toContain('Desired replicas: 4');

		commitMock.mockClear();
		destroyView();

		// Restart preview validation: before must be string (empty OK), after must be nonempty string
		openDialog({ action: 'restart', targets: [a] });
		expect(host.textContent).toContain('without waiting for pod readiness');

		const malformedRestart: Partial<ResourceActionPreview>[] = [
			{ previewId: 'r1', before: undefined, after: '2026-12-20T10:00:00Z' },
			{ previewId: 'r2', before: 123, after: '2026-12-20T10:00:00Z' },
			{ previewId: 'r3', before: '', after: '' },
			{ previewId: 'r4', before: '', after: '   ' },
			{ previewId: 'r5', before: '', after: 42 },
			{ previewId: '   ', before: '', after: '2026-12-20T10:00:00Z' }
		];
		for (const bad of malformedRestart) {
			previewMock.mockResolvedValueOnce({
				...makePreview('prod-1', 'deployments', a, 'ok', '', '2026-12-20T10:00:00Z'),
				...bad
			});
			await submitForm();
			expect(host.querySelector('[name="typedCount"]')).toBeNull();
			expect(commitMock).not.toHaveBeenCalled();
		}

		// Empty string before + nonempty string after is accepted
		previewMock.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'r-ok', '', '2026-12-20T10:00:00Z'));
		await submitForm();
		expect(host.querySelector('[name="typedCount"]')).not.toBeNull();
	});

	it('classifies HTTP 408 and HTTP 0 commit failures as unknown and stops immediately', async () => {
		for (const status of [408, 0]) {
			const a = makeWorkload('deployments', 'apps', 'one', 'u1', '1');
			const b = makeWorkload('deployments', 'apps', 'two', 'u2', '2');
			openDialog({ action: 'restart', targets: [a, b] });
			previewMock
				.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, `p1-${status}`, '', 't1'))
				.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, `p2-${status}`, '', 't2'));
			await submitForm();
			setInput('[name="typedCount"]', '2');
			commitMock.mockRejectedValueOnce(new ApiClientError(status, 'TIMEOUT_OR_NET', 'lost'));
			await submitForm();
			expect(commitMock).toHaveBeenCalledTimes(1);
			expect(host.textContent).toContain('Accepted: 0, failed: 0, unknown: 1, not attempted: 1');
			expect(host.textContent).not.toContain('Expiry');
			commitMock.mockClear();
			destroyView();
		}
	});

	it('renders natural Russian copy with ресурсы, с for seconds, zero-replica warning, and restart readiness note', async () => {
		setLocale('ru');
		const a = makeWorkload('deployments', 'apps', 'api', 'u1', '1', 2);
		const b = makeWorkload('deployments', 'apps', 'web', 'u2', '2', 3);
		const onClose = vi.fn();
		openDialog({ action: 'scale', targets: [a, b], onClose });

		expect(host.textContent).toContain('Запросы отправляются по очереди до первой ошибки');
		expect(host.textContent).toContain('Предыдущие изменения остаются, автоповторов нет');
		expect(host.textContent).not.toMatch(/цел(?!о)/i);
		expect(host.querySelector('.bw-meta')).toBeNull();

		setInput('[name="replicas"]', '0');
		expect(host.textContent).toContain('Будут остановлены все реплики у 2 ресурсов.');

		previewMock
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', a, 'ru-1', 2, 0, 12_000))
			.mockResolvedValueOnce(makePreview('prod-1', 'deployments', b, 'ru-2', 3, 0, 12_000));
		await submitForm();
		expect(host.textContent).toMatch(/\d+ с/);
		expect(host.textContent).not.toMatch(/\d+s/);
		expect(host.textContent).not.toMatch(/цел(?!о)/i);

		host.querySelector<HTMLButtonElement>('footer button')!.click();
		expect(onClose).toHaveBeenCalledWith(false);

		destroyView();
		openDialog({ action: 'restart', targets: [a] });
		expect(host.textContent).toContain('Перезапуск');
		expect(host.textContent).toContain('без ожидания готовности подов');
		expect(host.textContent).not.toMatch(/цел(?!о)/i);
	});
});
