import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import YamlTab from '../lib/components/inspector/YamlTab.svelte';
import YamlDraftPanel from '../lib/components/inspector/YamlDraftPanel.svelte';
import ResourceActionDialog from '../lib/components/resources/ResourceActionDialog.svelte';
import { ApiClientError, api, request, setStoredCsrfToken, invalidateSession } from '../lib/api/client';
import * as draftCheckApi from '../lib/api/draftCheck';
import {
	checkYamlDraft,
	DRAFT_MAX_BYTES,
	formatDraftCheckError,
	isDraftAllowedResource
} from '../lib/api/draftCheck';
import * as resourceActionsApi from '../lib/api/resourceActions';
import type { RawResource } from '../lib/api/types';
import { explainForbiddenError } from '../lib/resources/forbiddenHelp';
import {
	clearYamlDraftsForTests,
	deleteYamlDraft,
	getYamlDraft,
	MAX_YAML_DRAFTS,
	saveYamlDraft
} from '../lib/stores/yamlDrafts';
import { resetLocaleForTests, setLocale } from '../lib/i18n';

vi.mock('$app/navigation', () => ({ goto: vi.fn().mockResolvedValue(undefined) }));

function createDeferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (r?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

async function flushUi(rounds = 4) {
	flushSync();
	for (let i = 0; i < rounds; i += 1) {
		await Promise.resolve();
		await tick();
	}
	flushSync();
}

function makeMemoryStorage(): Storage {
	const data = new Map<string, string>();
	return {
		get length() {
			return data.size;
		},
		clear() {
			data.clear();
		},
		getItem(key: string) {
			return data.get(key) ?? null;
		},
		key(index: number) {
			return Array.from(data.keys())[index] ?? null;
		},
		removeItem(key: string) {
			data.delete(key);
		},
		setItem(key: string, value: string) {
			data.set(key, value);
		}
	};
}

describe('Stage 25: 403 source parsing and explanations', () => {
	beforeEach(() => {
		invalidateSession();
		resetLocaleForTests();
		setLocale('en');
	});

	afterEach(() => {
		vi.restoreAllMocks();
		resetLocaleForTests();
	});

	it('parses valid error.source, ignores unknown source, and does not auto-retry 403/FORBIDDEN', async () => {
		setStoredCsrfToken('csrf-test');
		const mockFetch = vi
			.fn()
			.mockResolvedValueOnce({
				ok: false,
				status: 403,
				statusText: 'Forbidden',
				text: async () =>
					JSON.stringify({ error: { code: 'FORBIDDEN', message: 'raw secret detail', source: 'kubernetes' } }),
				headers: new Headers({ 'content-type': 'application/json' })
			})
			.mockResolvedValueOnce({
				ok: false,
				status: 403,
				statusText: 'Forbidden',
				text: async () =>
					JSON.stringify({ error: { code: 'FORBIDDEN', message: 'csrf bad', source: 'session' } }),
				headers: new Headers({ 'content-type': 'application/json' })
			})
			.mockResolvedValueOnce({
				ok: false,
				status: 403,
				statusText: 'Forbidden',
				text: async () =>
					JSON.stringify({ error: { code: 'FORBIDDEN', message: 'unknown', source: 'proxy-guess' } }),
				headers: new Headers({ 'content-type': 'application/json' })
			});
		globalThis.fetch = mockFetch;

		await expect(request('/api/v1/clusters/c1/resources/pods', {}, true)).rejects.toMatchObject({
			status: 403,
			code: 'FORBIDDEN',
			source: 'kubernetes'
		});
		await expect(request('/api/v1/clusters/c1/draft-check', { method: 'POST' }, true)).rejects.toMatchObject({
			status: 403,
			code: 'FORBIDDEN',
			source: 'session'
		});
		await expect(request('/api/v1/clusters/c1/resources/pods', {}, false)).rejects.toMatchObject({
			status: 403,
			source: undefined
		});
		expect(mockFetch).toHaveBeenCalledTimes(3);
	});

	it('explains kubernetes, session, nodus, and ambiguous 403 without leaking raw error text', () => {
		const rawSecret = 'DO-NOT-ECHO-RAW-API-TEXT';
		const k8s = explainForbiddenError(
			new ApiClientError(403, 'FORBIDDEN', rawSecret, 'r1', 'kubernetes'),
			{ verb: 'list', resource: 'pods', namespace: '*' },
			'en'
		);
		expect(k8s.title).toContain('Kubernetes RBAC');
		expect(k8s.message).toContain('list');
		expect(k8s.message).toContain('pods');
		expect(k8s.message).toContain('all namespaces');
		expect(k8s.message).not.toContain(rawSecret);
		expect(k8s.showRetry).toBe(true);

		const sess = explainForbiddenError(
			new ApiClientError(403, 'FORBIDDEN', rawSecret, 'r2', 'session'),
			{ verb: 'get', resource: 'configmaps', namespace: 'apps' },
			'en'
		);
		expect(sess.title).toContain('Session verification');
		expect(sess.message).toContain('not a Kubernetes RBAC error');
		expect(sess.message).not.toContain(rawSecret);
		expect(sess.showRetry).toBe(false);

		const guard = explainForbiddenError(
			new ApiClientError(403, 'FORBIDDEN', rawSecret, 'r3', 'nodus'),
			{ verb: 'get', resource: 'deployments', namespace: 'apps' },
			'ru'
		);
		expect(guard.title).toContain('защитой Nodus');
		expect(guard.message).toContain('не ошибка прав Kubernetes');
		expect(guard.message).not.toContain(rawSecret);
		expect(guard.showRetry).toBe(false);

		const ambiguous = explainForbiddenError(
			new ApiClientError(403, 'FORBIDDEN', rawSecret, 'r4'),
			{ verb: 'get', resource: 'services', namespace: 'apps' },
			'en'
		);
		expect(ambiguous.title).toBe('403 · Access denied');
		expect(ambiguous.message).toContain('could not be determined automatically');
		expect(ambiguous.message).not.toContain(rawSecret);
		expect(ambiguous.showRetry).toBe(true);
	});
});

describe('Stage 25 & 27 UI: YamlTab, YamlDraftPanel, volatile store, and draft-check', () => {
	let target: HTMLDivElement;
	let instance: Record<string, any> | null = null;
	let memLocal: Storage;
	let memSession: Storage;

	beforeEach(() => {
		target = document.createElement('div');
		document.body.appendChild(target);
		memLocal = makeMemoryStorage();
		memSession = makeMemoryStorage();
		vi.stubGlobal('localStorage', memLocal);
		vi.stubGlobal('sessionStorage', memSession);
		clearYamlDraftsForTests();
		invalidateSession();
		setLocale('en');
	});

	afterEach(() => {
		if (instance) {
			unmount(instance);
			instance = null;
		}
		target.remove();
		clearYamlDraftsForTests();
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
		resetLocaleForTests();
	});

	it('draftCheck enforces CSRF POST, size limit, secret exclusion, and sanitizes errors', async () => {
		expect(isDraftAllowedResource('deployments')).toBe(true);
		expect(isDraftAllowedResource('statefulsets')).toBe(true);
		expect(isDraftAllowedResource('services')).toBe(true);
		expect(isDraftAllowedResource('configmaps')).toBe(true);
		expect(isDraftAllowedResource('secrets')).toBe(false);
		expect(isDraftAllowedResource('pods')).toBe(false);

		await expect(
			checkYamlDraft('c1', {
				resource: 'secrets' as any,
				namespace: 'apps',
				name: 'sec',
				yaml: 'apiVersion: v1\nkind: Secret\n'
			})
		).rejects.toMatchObject({ status: 400 });

		await expect(
			checkYamlDraft('c1', {
				resource: 'configmaps',
				namespace: 'apps',
				name: 'cm',
				yaml: 'a'.repeat(DRAFT_MAX_BYTES + 1)
			})
		).rejects.toMatchObject({ status: 413 });

		setStoredCsrfToken('tok-draft');
		const mockFetch = vi.fn().mockResolvedValueOnce({
			ok: true,
			status: 200,
			headers: new Headers({ 'content-type': 'application/json' }),
			json: async () => ({ valid: true })
		});
		globalThis.fetch = mockFetch;

		await expect(
			checkYamlDraft('c/1', {
				resource: 'configmaps',
				namespace: 'apps',
				name: 'cm',
				yaml: 'apiVersion: v1\nkind: ConfigMap\n'
			})
		).resolves.toEqual({ valid: true });
		expect(mockFetch).toHaveBeenCalledWith(
			'/api/v1/clusters/c%2F1/draft-check',
			expect.objectContaining({ method: 'POST' })
		);
		expect((mockFetch.mock.calls[0][1].headers as Headers).get('X-CSRF-Token')).toBe('tok-draft');

		const canary = 'canary-yaml-secret-value';
		const msg400 = formatDraftCheckError(new ApiClientError(400, 'INVALID_REQUEST', canary), 'apps', 'en');
		expect(msg400).not.toContain(canary);
		const msg413 = formatDraftCheckError(new ApiClientError(413, 'LIMIT_EXCEEDED', canary), 'apps', 'en');
		expect(msg413).toContain('128 KiB');
		expect(msg413).not.toContain(canary);
	});

	it('yamlDrafts store is volatile-only, bounded, rejects secrets, and supports deletion', () => {
		const localSet = vi.spyOn(memLocal, 'setItem');
		const sessionSet = vi.spyOn(memSession, 'setItem');

		expect(
			saveYamlDraft({
				clusterId: 'c1',
				resource: 'secrets',
				namespace: 'apps',
				name: 'my-secret',
				uid: 'u1',
				resourceVersion: '1',
				yaml: 'secret: value'
			})
		).toEqual({ ok: false, reason: 'forbidden_kind' });
		expect(getYamlDraft('c1', 'secrets', 'apps', 'my-secret')).toBeNull();

		for (let i = 0; i < MAX_YAML_DRAFTS + 3; i += 1) {
			const res = saveYamlDraft({
				clusterId: 'c1',
				resource: 'configmaps',
				namespace: 'apps',
				name: `cm-${i}`,
				uid: `u-${i}`,
				resourceVersion: `${i + 1}`,
				yaml: `data:\n  k: "${i}"\n`
			});
			expect(res.ok).toBe(true);
		}
		expect(getYamlDraft('c1', 'configmaps', 'apps', 'cm-0')).toBeNull();
		expect(getYamlDraft('c1', 'configmaps', 'apps', `cm-${MAX_YAML_DRAFTS + 2}`)).toBeTruthy();

		expect(deleteYamlDraft('c1', 'configmaps', 'apps', `cm-${MAX_YAML_DRAFTS + 2}`)).toBe(true);
		expect(getYamlDraft('c1', 'configmaps', 'apps', `cm-${MAX_YAML_DRAFTS + 2}`)).toBeNull();
		expect(localSet).not.toHaveBeenCalled();
		expect(sessionSet).not.toHaveBeenCalled();
	});

	it('YamlTab explains 403 by source, hides retry on session 403, and never shows drafts for secrets', async () => {
		vi.spyOn(api, 'getResourceYaml')
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'raw-k8s-err', 'r1', 'kubernetes'))
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'raw-csrf-err', 'r2', 'session'));

		instance = mount(Harness, {
			target,
			props: {
				component: YamlTab,
				initial: {
					clusterId: 'c1',
					kind: 'secrets',
					namespace: 'apps',
					name: 'app-secret',
					resourceUid: 'sec-uid-1',
					resourceVersion: '10',
					actionsEnabled: true
				}
			}
		});
		await flushUi(6);
		expect(target.textContent).toContain('Kubernetes denied get for secrets in namespace "apps"');
		expect(target.textContent).not.toContain('raw-k8s-err');
		expect(target.querySelector('[data-testid="yaml-draft-panel"]')).toBeNull();
		expect(target.textContent).toContain('Retry');

		const retryBtn = Array.from(target.querySelectorAll('button')).find((b) =>
			b.textContent?.includes('Retry')
		) as HTMLButtonElement;
		retryBtn.click();
		await flushUi(6);
		expect(target.textContent).toContain('Session verification failed');
		expect(target.textContent).not.toContain('raw-csrf-err');
		expect(Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.includes('Retry'))).toBeUndefined();
	});

	const draftTarget = { clusterId: 'c1', resource: 'configmaps', namespace: 'apps', name: 'app-config' };
	const identity = { uid: 'uid-1', resourceVersion: '10' };
	const liveResource = {
		apiVersion: 'v1',
		kind: 'ConfigMap',
		metadata: { name: draftTarget.name, namespace: draftTarget.namespace, ...identity }
	};
	const starter = 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: "app-config"\n  namespace: "apps"\n';
	const fullExport = starter +
		'  uid: uid-1\n  resourceVersion: "10"\n  creationTimestamp: "2026-01-01T00:00:00Z"\n' +
		'  managedFields:\n    - manager: kubectl\ndata:\n  v: live-10\n';
	const savedPatch = { ...identity, yaml: starter + 'data:\n  v: saved\n' };

	function draftButton(label: string) {
		return Array.from(target.querySelectorAll('button')).find((b) => b.textContent?.trim() === label);
	}

	async function clickDraftButton(label: string) {
		const button = draftButton(label);
		expect(button?.disabled, label).toBe(false);
		button!.click();
		await flushUi();
	}

	async function mountDraftPanel() {
		const onOpenPreview = vi.fn();
		instance = mount(Harness, {
			target,
			props: {
				component: YamlDraftPanel,
				initial: {
					...draftTarget,
					currentUid: identity.uid,
					currentResourceVersion: identity.resourceVersion,
					actionsEnabled: true,
					onOpenPreview
				}
			}
		});
		await flushUi();
		return onOpenPreview;
	}

	async function restoreDraft() {
		expect(saveYamlDraft({ ...draftTarget, ...savedPatch }).ok).toBe(true);
		const fresh = createDeferred<RawResource>();
		const getResource = vi.spyOn(api, 'getResource').mockReturnValueOnce(fresh.promise);
		const onOpenPreview = await mountDraftPanel();
		expect(getResource).toHaveBeenCalledTimes(1);
		expect(getResource).toHaveBeenCalledWith(
			'c1', 'configmaps', 'apps', 'app-config', expect.any(AbortSignal)
		);
		expect(draftButton('Preview edit')).toBeUndefined();
		expect(draftButton('Edit draft')).toBeUndefined();
		expect(onOpenPreview).not.toHaveBeenCalled();
		return { fresh, getResource, onOpenPreview };
	}

	it('starts a new draft with only the target fields even when a full export is loaded', async () => {
		vi.spyOn(api, 'getResourceYaml').mockResolvedValue(fullExport);
		const check = vi.spyOn(draftCheckApi, 'checkYamlDraft').mockResolvedValue({ valid: true });
		const onOpenDraftPreview = vi.fn();
		instance = mount(Harness, {
			target,
			props: {
				component: YamlTab,
				initial: {
					clusterId: draftTarget.clusterId,
					kind: draftTarget.resource,
					namespace: draftTarget.namespace,
					name: draftTarget.name,
					resourceUid: identity.uid,
					resourceVersion: identity.resourceVersion,
					actionsEnabled: true,
					onOpenDraftPreview
				}
			}
		});
		await flushUi();
		expect(target.textContent).toContain('managedFields');
		expect(target.textContent).toContain('live-10');
		await clickDraftButton('New draft');
		expect(target.querySelector('textarea')?.value).toBe(starter);
		expect(check).not.toHaveBeenCalled();
		await clickDraftButton('Validate & save');
		expect(check).toHaveBeenCalledWith(
			'c1',
			{ resource: 'configmaps', namespace: 'apps', name: 'app-config', yaml: starter },
			expect.any(AbortSignal)
		);
		expect(getYamlDraft('c1', 'configmaps', 'apps', 'app-config')).toMatchObject({
			...identity, yaml: starter
		});
		expect(onOpenDraftPreview).not.toHaveBeenCalled();
	});

	it.each([
		{ phase: 'editing', change: { currentUid: 'uid-2' } },
		{ phase: 'editing', change: { currentResourceVersion: '11' } },
		{ phase: 'validating', change: { currentUid: 'uid-2' } },
		{ phase: 'validating', change: { currentResourceVersion: '11' } }
	])('preserves unsaved YAML and blocks stale saves while $phase after $change', async ({ phase, change }) => {
		const pending = createDeferred<{ valid: true }>();
		const check = vi.spyOn(draftCheckApi, 'checkYamlDraft').mockReturnValue(pending.promise);
		vi.spyOn(api, 'getResource').mockResolvedValue({
			...liveResource,
			metadata: {
				...liveResource.metadata,
				uid: change.currentUid ?? identity.uid,
				resourceVersion: change.currentResourceVersion ?? identity.resourceVersion
			},
			data: { v: 'changed-live' }
		});
		const onOpenPreview = await mountDraftPanel();
		await clickDraftButton('New draft');
		const textarea = target.querySelector('textarea')!;
		const edits = starter + 'data:\n  v: unsaved\n';
		textarea.value = edits;
		textarea.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		if (phase === 'validating') {
			await clickDraftButton('Validate & save');
			expect(check).toHaveBeenCalledTimes(1);
		}

		instance!.update(change);
		await flushUi();
		if (phase === 'validating') {
			expect(check.mock.calls[0][2]?.aborted).toBe(true);
			pending.resolve({ valid: true });
			await flushUi();
		}
		const conflict = target.querySelector('[data-testid="yaml-draft-editor-conflict"]');
		expect(conflict?.textContent).toContain('changed-live');
		expect(conflict?.querySelector('textarea')?.value).toBe(edits);
		expect(draftButton('Copy edits')?.disabled).toBe(false);
		expect(draftButton('Validate & save')?.disabled).toBe(true);
		expect(check).toHaveBeenCalledTimes(phase === 'validating' ? 1 : 0);
		expect(getYamlDraft('c1', 'configmaps', 'apps', 'app-config')).toBeNull();
		expect(onOpenPreview).not.toHaveBeenCalled();
	});

	it('restores a verified draft and previews it only on an explicit click outside the editor', async () => {
		const { fresh, onOpenPreview } = await restoreDraft();
		fresh.resolve(liveResource);
		await flushUi();
		expect(draftButton('Preview edit')?.disabled).toBe(false);
		await clickDraftButton('Edit draft');
		expect(target.querySelector('textarea')?.value).toBe(savedPatch.yaml);
		expect(draftButton('Preview edit')).toBeUndefined();
		await clickDraftButton('Cancel');
		expect(onOpenPreview).not.toHaveBeenCalled();
		await clickDraftButton('Preview edit');
		expect(onOpenPreview).toHaveBeenCalledTimes(1);
		expect(onOpenPreview).toHaveBeenCalledWith(savedPatch);
	});

	it.each([
		{ failure: 'failed GET', response: null },
		{ failure: 'missing kind', response: { apiVersion: 'v1', metadata: liveResource.metadata } },
		{ failure: 'wrong kind', response: { ...liveResource, kind: 'Secret' } },
		{ failure: 'missing uid', response: { ...liveResource, metadata: { ...liveResource.metadata, uid: undefined } } },
		{ failure: 'missing resourceVersion', response: { ...liveResource, metadata: { ...liveResource.metadata, resourceVersion: undefined } } },
		{ failure: 'wrong namespace', response: { ...liveResource, metadata: { ...liveResource.metadata, namespace: 'other' } } },
		{ failure: 'wrong name', response: { ...liveResource, metadata: { ...liveResource.metadata, name: 'other' } } }
	])('blocks restored draft preview after $failure until a successful retry', async ({ response }) => {
		const { fresh, getResource, onOpenPreview } = await restoreDraft();
		if (response) {
			fresh.resolve(response as RawResource);
		} else {
			fresh.reject(new Error('raw-server-error'));
		}
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-draft-verify-error"]')).toBeTruthy();
		expect(target.textContent).not.toContain('raw-server-error');
		expect(draftButton('Preview edit')).toBeUndefined();
		expect(draftButton('Edit draft')).toBeUndefined();
		getResource.mockResolvedValueOnce(liveResource);
		await clickDraftButton('Retry check');
		expect(getResource).toHaveBeenCalledTimes(2);
		expect(draftButton('Preview edit')?.disabled).toBe(false);
		expect(onOpenPreview).not.toHaveBeenCalled();
	});

	it.each([
		{ field: 'uid', value: 'uid-2' },
		{ field: 'resourceVersion', value: '11' }
	])('shows a conflict when the fresh GET differs only in $field', async ({ field, value }) => {
		const { fresh, onOpenPreview } = await restoreDraft();
		fresh.resolve({
			...liveResource,
			metadata: { ...liveResource.metadata, [field]: value },
			data: { v: 'fresh-from-server' }
		});
		await flushUi();
		const conflict = target.querySelector('[data-testid="yaml-draft-conflict"]');
		expect(conflict?.textContent).toContain(savedPatch.yaml);
		expect(conflict?.textContent).toContain('fresh-from-server');
		expect(conflict?.textContent).toContain(value);
		expect(draftButton('Preview edit')).toBeUndefined();
		expect(draftButton('Edit draft')).toBeUndefined();
		expect(onOpenPreview).not.toHaveBeenCalled();
	});

	it('ignores rejected and superseded checks, then previews only the saved edit', async () => {
		const pending = createDeferred<{ valid: true }>();
		const checkSpy = vi
			.spyOn(draftCheckApi, 'checkYamlDraft')
			.mockRejectedValueOnce(new ApiClientError(400, 'INVALID_REQUEST', 'bad-canary'))
			.mockReturnValueOnce(pending.promise)
			.mockResolvedValueOnce({ valid: true });
		const onOpenPreview = await mountDraftPanel();
		await clickDraftButton('New draft');
		const textarea = target.querySelector('textarea')!;
		textarea.value = 'invalid: yaml';
		textarea.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		await clickDraftButton('Validate & save');
		expect(getYamlDraft('c1', 'configmaps', 'apps', 'app-config')).toBeNull();
		expect(target.textContent).not.toContain('bad-canary');
		expect(onOpenPreview).not.toHaveBeenCalled();

		textarea.value = starter + 'data:\n  v: first-edit\n';
		textarea.dispatchEvent(new Event('input', { bubbles: true }));
		await flushUi();
		await clickDraftButton('Validate & save');
		textarea.value = savedPatch.yaml;
		textarea.dispatchEvent(new Event('input', { bubbles: true }));
		pending.resolve({ valid: true });
		await flushUi();
		expect(getYamlDraft('c1', 'configmaps', 'apps', 'app-config')).toBeNull();

		await clickDraftButton('Validate & save');
		expect(checkSpy).toHaveBeenCalledTimes(3);
		expect(getYamlDraft('c1', 'configmaps', 'apps', 'app-config')).toMatchObject(savedPatch);
		expect(onOpenPreview).not.toHaveBeenCalled();
		await clickDraftButton('Preview edit');
		expect(onOpenPreview).toHaveBeenCalledWith(savedPatch);
	});

	it('blocks preview on inspector identity changes and discards a conflicting draft', async () => {
		const { fresh, getResource, onOpenPreview } = await restoreDraft();
		fresh.resolve(liveResource);
		await flushUi();
		expect(draftButton('Preview edit')?.disabled).toBe(false);

		for (const change of [
			{ uid: 'uid-1', resourceVersion: '11', data: 'live-11' },
			{ uid: 'uid-recreated', resourceVersion: '10', data: 'recreated' }
		]) {
			getResource.mockResolvedValue({
				...liveResource,
				metadata: { ...liveResource.metadata, uid: change.uid, resourceVersion: change.resourceVersion },
				data: { v: change.data }
			});
			instance!.update({
				currentUid: change.uid,
				currentResourceVersion: change.resourceVersion
			});
			await flushUi();
			const conflict = target.querySelector('[data-testid="yaml-draft-conflict"]');
			expect(conflict?.textContent).toContain(change.data);
			expect(conflict?.textContent).toContain(savedPatch.yaml);
			expect(draftButton('Preview edit')).toBeUndefined();
		}
		expect(onOpenPreview).not.toHaveBeenCalled();
		await clickDraftButton('Discard draft');
		expect(getYamlDraft('c1', 'configmaps', 'apps', 'app-config')).toBeNull();
		expect(target.querySelector('[data-testid="yaml-draft-conflict"]')).toBeNull();
	});

	it('ResourceActionDialog forwards initialYaml and expectedResourceVersion on edit preview', async () => {
		const previewSpy = vi.spyOn(resourceActionsApi, 'previewResourceAction').mockResolvedValueOnce({
			previewId: 'pv-1',
			expiresAt: new Date(Date.now() + 60_000).toISOString(),
			target: { clusterId: 'c1', resource: 'configmaps', kind: 'ConfigMap', namespace: 'apps', name: 'app-config' },
			effect: 'update',
			before: { data: { k: 'old' } },
			after: { data: { k: 'new' } }
		});
		// jsdom lacks HTMLDialogElement.showModal
		if (!HTMLDialogElement.prototype.showModal) {
			HTMLDialogElement.prototype.showModal = function () {
				this.setAttribute('open', '');
			};
		}

		instance = mount(Harness, {
			target,
			props: {
				component: ResourceActionDialog,
				initial: {
					clusterId: 'c1',
					resource: 'configmaps',
					kind: 'ConfigMap',
					apiVersion: 'v1',
					action: 'edit',
					target: { namespace: 'apps', name: 'app-config', uid: 'uid-1' },
					initialYaml: 'apiVersion: v1\nkind: ConfigMap\ndata:\n  k: new\n',
					expectedResourceVersion: '10',
					onClose: vi.fn(),
					onAccepted: vi.fn(),
					onReload: vi.fn()
				}
			}
		});
		await flushUi();

		const form = target.querySelector('form') as HTMLFormElement;
		form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		await flushUi(5);
		expect(previewSpy).toHaveBeenCalledWith(
			'c1',
			expect.objectContaining({
				action: 'edit',
				resource: 'configmaps',
				namespace: 'apps',
				name: 'app-config',
				expectedUid: 'uid-1',
				expectedResourceVersion: '10',
				yaml: 'apiVersion: v1\nkind: ConfigMap\ndata:\n  k: new\n'
			}),
			expect.anything()
		);
	});
});
