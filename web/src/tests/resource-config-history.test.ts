import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Harness from './ComponentHarness.svelte';
import YamlTab from '../lib/components/inspector/YamlTab.svelte';
import YamlConfigHistoryPanel from '../lib/components/inspector/YamlConfigHistoryPanel.svelte';
import { api, ApiClientError } from '../lib/api/client';
import type { RawResource, ResourceKind } from '../lib/api/types';
import { resetLocaleForTests, setLocale } from '../lib/i18n';
import {
	clearConfigHistoryForTarget,
	clearConfigHistoryForTests,
	computeConfigSnapshotDiff,
	configHistoryKey,
	deleteConfigSnapshot,
	formatConfigHistoryFetchError,
	formatSnapshotSize,
	getConfigHistoryStats,
	getSnapshotsForTarget,
	isConfigHistorySupported,
	MAX_HISTORY_PER_OBJECT,
	MAX_HISTORY_TOTAL,
	MAX_HISTORY_TOTAL_BYTES,
	MAX_SNAPSHOT_BYTES,
	MAX_SNAPSHOT_LABEL_LENGTH,
	normalizeSnapshotLabel,
	projectResourceConfigYaml,
	saveConfigSnapshot,
	verifyConfigHistoryResource
} from '../lib/stores/resourceConfigHistory';

function createDeferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (r?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

async function flushUi(rounds = 5) {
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
			data.set(key, String(value));
		}
	};
}

function makeDeployment(overrides: {
	name?: string;
	namespace?: string;
	uid?: string;
	resourceVersion?: string;
	replicas?: number;
	image?: string;
	extraAnnotations?: Record<string, string>;
	status?: Record<string, unknown>;
	managedFields?: unknown[];
	generation?: number;
	creationTimestamp?: string;
} = {}): RawResource {
	return {
		apiVersion: 'apps/v1',
		kind: 'Deployment',
		metadata: {
			name: overrides.name ?? 'web',
			namespace: overrides.namespace ?? 'apps',
			uid: overrides.uid ?? 'uid-1',
			resourceVersion: overrides.resourceVersion ?? '10',
			generation: overrides.generation ?? 1,
			creationTimestamp: overrides.creationTimestamp ?? '2026-01-01T00:00:00Z',
			managedFields: overrides.managedFields ?? [{ manager: 'kubectl' }],
			labels: { app: 'web' },
			annotations: {
				'kubectl.kubernetes.io/last-applied-configuration': '{"kind":"Deployment"}',
				'deployment.kubernetes.io/revision': '3',
				'team/owner': 'platform',
				...overrides.extraAnnotations
			},
			ownerReferences: [
				{
					apiVersion: 'example.io/v1',
					kind: 'App',
					name: 'web-app',
					uid: 'owner-uid-99'
				}
			]
		},
		spec: {
			replicas: overrides.replicas ?? 2,
			template: {
				spec: {
					containers: [
						{
							name: 'app',
							image: overrides.image ?? 'ghcr.io/example/web:1.0.0'
						}
					]
				}
			}
		},
		status: overrides.status ?? {
			readyReplicas: 2,
			availableReplicas: 2
		}
	};
}

let target: HTMLDivElement;
let instance: Record<string, any> | undefined;

beforeEach(() => {
	vi.stubGlobal('localStorage', makeMemoryStorage());
	vi.stubGlobal('sessionStorage', makeMemoryStorage());
	clearConfigHistoryForTests();
	resetLocaleForTests();
	setLocale('en');
	target = document.createElement('div');
	document.body.appendChild(target);
});

afterEach(async () => {
	if (instance) {
		await unmount(instance);
		instance = undefined;
	}
	target?.remove();
	clearConfigHistoryForTests();
	resetLocaleForTests();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

describe('resourceConfigHistory store & helpers', () => {
	it('allows only supported built-in kinds and excludes secrets, pods, cluster kinds, and CRDs', () => {
		const supported: ResourceKind[] = [
			'deployments',
			'statefulsets',
			'daemonsets',
			'jobs',
			'cronjobs',
			'services',
			'ingresses',
			'networkpolicies',
			'configmaps',
			'persistentvolumeclaims'
		];
		for (const kind of supported) {
			expect(isConfigHistorySupported(kind), kind).toBe(true);
		}
		const excluded: (ResourceKind | string)[] = [
			'secrets',
			'pods',
			'nodes',
			'namespaces',
			'events',
			'replicasets',
			'persistentvolumes',
			'widgets.example.test'
		];
		for (const kind of excluded) {
			expect(isConfigHistorySupported(kind as ResourceKind), kind).toBe(false);
		}
	});

	it('normalizes labels safely and verifies exact target identity, UID, apiVersion, and resourceVersion', () => {
		expect(normalizeSnapshotLabel('  before\n\tscale\u0007   v2  ')).toBe('before scale v2');
		expect(normalizeSnapshotLabel('x'.repeat(MAX_SNAPSHOT_LABEL_LENGTH + 20)).length).toBe(
			MAX_SNAPSHOT_LABEL_LENGTH
		);

		const dep = makeDeployment({ uid: 'uid-1', resourceVersion: '10' });
		expect(
			verifyConfigHistoryResource(dep, {
				kind: 'deployments',
				namespace: 'apps',
				name: 'web',
				expectedUid: 'uid-1',
				expectedResourceVersion: '10',
				requireResourceVersionMatch: true
			}).ok
		).toBe(true);

		// Secret rejected
		expect(
			verifyConfigHistoryResource(
				{ apiVersion: 'v1', kind: 'Secret', metadata: { name: 'web', namespace: 'apps', uid: 'uid-1', resourceVersion: '10' } },
				{ kind: 'deployments', namespace: 'apps', name: 'web', expectedUid: 'uid-1', expectedResourceVersion: '10', requireResourceVersionMatch: true }
			)
		).toEqual({ ok: false, reason: 'secret' });

		// apiVersion mismatch rejected
		expect(
			verifyConfigHistoryResource(
				{ ...dep, apiVersion: 'extensions/v1beta1' },
				{ kind: 'deployments', namespace: 'apps', name: 'web', expectedUid: 'uid-1', expectedResourceVersion: '10', requireResourceVersionMatch: true }
			)
		).toEqual({ ok: false, reason: 'mismatch' });

		// UID mismatch rejected (recreated object)
		expect(
			verifyConfigHistoryResource(makeDeployment({ uid: 'uid-2', resourceVersion: '10' }), {
				kind: 'deployments',
				namespace: 'apps',
				name: 'web',
				expectedUid: 'uid-1',
				expectedResourceVersion: '10',
				requireResourceVersionMatch: true
			})
		).toEqual({
			ok: false,
			reason: 'uid_mismatch',
			actualUid: 'uid-2',
			actualResourceVersion: '10'
		});

		// RV mismatch rejected when saving, allowed when comparing vs live
		expect(
			verifyConfigHistoryResource(makeDeployment({ uid: 'uid-1', resourceVersion: '11' }), {
				kind: 'deployments',
				namespace: 'apps',
				name: 'web',
				expectedUid: 'uid-1',
				expectedResourceVersion: '10',
				requireResourceVersionMatch: true
			})
		).toEqual({
			ok: false,
			reason: 'version_mismatch',
			actualUid: 'uid-1',
			actualResourceVersion: '11'
		});
		expect(
			verifyConfigHistoryResource(makeDeployment({ uid: 'uid-1', resourceVersion: '11' }), {
				kind: 'deployments',
				namespace: 'apps',
				name: 'web',
				expectedUid: 'uid-1',
				expectedResourceVersion: '10',
				requireResourceVersionMatch: false
			}).ok
		).toBe(true);
	});

	it('projects config-only YAML without runtime noise, computes equal diff on noise-only changes, and enforces size caps', () => {
		const d1 = makeDeployment({
			resourceVersion: '10',
			generation: 1,
			creationTimestamp: '2026-01-01T00:00:00Z',
			status: { readyReplicas: 1 },
			managedFields: [{ manager: 'kubectl' }],
			extraAnnotations: { 'deployment.kubernetes.io/revision': '1' }
		});
		const d2 = makeDeployment({
			resourceVersion: '99',
			generation: 42,
			creationTimestamp: '2026-02-02T00:00:00Z',
			status: { readyReplicas: 2, availableReplicas: 2 },
			managedFields: [{ manager: 'helm' }],
			extraAnnotations: { 'deployment.kubernetes.io/revision': '9' }
		});

		const p1 = projectResourceConfigYaml(d1);
		const p2 = projectResourceConfigYaml(d2);
		expect(p1.ok).toBe(true);
		expect(p2.ok).toBe(true);
		if (!p1.ok || !p2.ok) return;

		expect(p1.configYaml).not.toContain('status:');
		expect(p1.configYaml).not.toContain('managedFields');
		expect(p1.configYaml).not.toContain('resourceVersion');
		expect(p1.configYaml).not.toContain('owner-uid-99');
		expect(p1.configYaml).not.toContain('last-applied-configuration');
		expect(p1.configYaml).not.toContain('deployment.kubernetes.io/revision');
		expect(p1.configYaml).toContain('"team/owner": platform');
		expect(p1.configYaml).toContain('web-app');

		expect(computeConfigSnapshotDiff(p1.configYaml, p2.configYaml).diff.status).toBe('equal');

		const d3 = makeDeployment({ replicas: 5 });
		const p3 = projectResourceConfigYaml(d3);
		expect(p3.ok).toBe(true);
		if (p3.ok) {
			const changed = computeConfigSnapshotDiff(p1.configYaml, p3.configYaml);
			expect(changed.diff.status).toBe('changed');
			expect(changed.diff.addedCount).toBeGreaterThan(0);
		}

		const huge = makeDeployment({
			extraAnnotations: { big: 'a'.repeat(MAX_SNAPSHOT_BYTES + 1024) }
		});
		expect(projectResourceConfigYaml(huge)).toMatchObject({ ok: false, reason: 'too_large' });
		expect(
			saveConfigSnapshot({
				clusterId: 'c1',
				kind: 'deployments',
				namespace: 'apps',
				name: 'web',
				uid: 'uid-1',
				resourceVersion: '1',
				configYaml: 'k: ' + 'z'.repeat(MAX_SNAPSHOT_BYTES)
			})
		).toMatchObject({ ok: false, reason: 'too_large' });
	});

	it('keys strictly by cluster+kind+namespace+name+UID and enforces per-object, global count, and total byte caps without storage or logging', () => {
		const localSet = vi.spyOn(globalThis.localStorage, 'setItem');
		const sessionSet = vi.spyOn(globalThis.sessionStorage, 'setItem');
		const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
		const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
		const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});

		// Same name/namespace, different UIDs are completely isolated
		const r1 = saveConfigSnapshot({
			clusterId: 'c1',
			kind: 'configmaps',
			namespace: 'apps',
			name: 'cfg',
			uid: 'uid-a',
			resourceVersion: '1',
			configYaml: 'data:\n  a: "1"',
			savedAt: 100
		});
		const r2 = saveConfigSnapshot({
			clusterId: 'c1',
			kind: 'configmaps',
			namespace: 'apps',
			name: 'cfg',
			uid: 'uid-b',
			resourceVersion: '1',
			configYaml: 'data:\n  a: "2"',
			savedAt: 101
		});
		expect(r1.ok && r2.ok).toBe(true);
		expect(getSnapshotsForTarget('c1', 'configmaps', 'apps', 'cfg', 'uid-a')).toHaveLength(1);
		expect(getSnapshotsForTarget('c1', 'configmaps', 'apps', 'cfg', 'uid-b')).toHaveLength(1);
		expect(getSnapshotsForTarget('c2', 'configmaps', 'apps', 'cfg', 'uid-a')).toHaveLength(0);

		// Per-object cap of 10 evicts oldest FIFO
		clearConfigHistoryForTests();
		for (let i = 1; i <= MAX_HISTORY_PER_OBJECT + 3; i += 1) {
			const res = saveConfigSnapshot({
				clusterId: 'c1',
				kind: 'deployments',
				namespace: 'apps',
				name: 'web',
				uid: 'uid-1',
				resourceVersion: String(i),
				configYaml: `spec:\n  replicas: ${i}`,
				savedAt: 1000 + i
			});
			expect(res.ok).toBe(true);
		}
		const snaps = getSnapshotsForTarget('c1', 'deployments', 'apps', 'web', 'uid-1');
		expect(snaps).toHaveLength(MAX_HISTORY_PER_OBJECT);
		expect(snaps.map((s) => s.resourceVersion)).toEqual([
			'13', '12', '11', '10', '9', '8', '7', '6', '5', '4'
		]);

		// Global cap of 50 evicts oldest globally
		clearConfigHistoryForTests();
		for (let i = 0; i < MAX_HISTORY_TOTAL + 5; i += 1) {
			const res = saveConfigSnapshot({
				clusterId: 'c1',
				kind: 'configmaps',
				namespace: 'apps',
				name: `cm-${i}`,
				uid: `uid-${i}`,
				resourceVersion: '1',
				configYaml: `data:\n  i: "${i}"`,
				savedAt: 2000 + i
			});
			expect(res.ok).toBe(true);
		}
		expect(getConfigHistoryStats().totalCount).toBe(MAX_HISTORY_TOTAL);
		expect(getSnapshotsForTarget('c1', 'configmaps', 'apps', 'cm-0', 'uid-0')).toHaveLength(0);
		expect(getSnapshotsForTarget('c1', 'configmaps', 'apps', `cm-${MAX_HISTORY_TOTAL + 4}`, `uid-${MAX_HISTORY_TOTAL + 4}`)).toHaveLength(1);

		// Global byte cap (4 MiB) evicts oldest snapshots
		clearConfigHistoryForTests();
		const chunkYaml = 'data:\n  blob: ' + 'x'.repeat(250 * 1024);
		for (let i = 0; i < 20; i += 1) {
			const res = saveConfigSnapshot({
				clusterId: 'c1',
				kind: 'configmaps',
				namespace: 'apps',
				name: `big-${i}`,
				uid: `big-uid-${i}`,
				resourceVersion: '1',
				configYaml: chunkYaml,
				savedAt: 3000 + i
			});
			expect(res.ok).toBe(true);
		}
		const stats = getConfigHistoryStats();
		expect(stats.totalBytes).toBeLessThanOrEqual(MAX_HISTORY_TOTAL_BYTES);
		expect(stats.totalCount).toBeLessThan(20);

		// Individual delete & clear target
		const key = configHistoryKey('c1', 'configmaps', 'apps', 'big-19', 'big-uid-19');
		const latestList = getSnapshotsForTarget('c1', 'configmaps', 'apps', 'big-19', 'big-uid-19');
		expect(latestList).toHaveLength(1);
		expect(deleteConfigSnapshot(key, latestList[0].id)).toBe(true);
		expect(getSnapshotsForTarget('c1', 'configmaps', 'apps', 'big-19', 'big-uid-19')).toHaveLength(0);

		const key18 = configHistoryKey('c1', 'configmaps', 'apps', 'big-18', 'big-uid-18');
		expect(clearConfigHistoryForTarget(key18)).toBe(1);
		expect(getSnapshotsForTarget('c1', 'configmaps', 'apps', 'big-18', 'big-uid-18')).toHaveLength(0);

		// Never touched storage or console
		expect(localSet).not.toHaveBeenCalled();
		expect(sessionSet).not.toHaveBeenCalled();
		expect(logSpy).not.toHaveBeenCalled();
		expect(warnSpy).not.toHaveBeenCalled();
		expect(errSpy).not.toHaveBeenCalled();
	});

	it('formats API errors safely without leaking raw server error text', () => {
		const msg = formatConfigHistoryFetchError(
			new ApiClientError(403, 'FORBIDDEN', 'sensitive-raw-secret-token', 'req-1', 'kubernetes'),
			'deployments',
			'apps',
			'web',
			'en'
		);
		expect(msg).toContain('403');
		expect(msg).not.toContain('sensitive-raw-secret-token');

		const msgRu = formatConfigHistoryFetchError(
			new Error('internal-stack-trace-leak'),
			'deployments',
			'apps',
			'web',
			'ru'
		);
		expect(msgRu).not.toContain('internal-stack-trace-leak');
		expect(formatSnapshotSize(512, 'en')).toBe('512 B');
		expect(formatSnapshotSize(2048, 'ru')).toContain('КиБ');
	});
});

describe('YamlTab & YamlConfigHistoryPanel UI', () => {
	it('hides history panel for secrets, pods, generic CRDs, and missing UID', async () => {
		vi.spyOn(api, 'getResourceYaml').mockResolvedValue('apiVersion: v1\nkind: Secret\nmetadata:\n  name: s1\n');

		instance = mount(Harness, {
			target,
			props: {
				component: YamlTab,
				initial: {
					clusterId: 'c1',
					kind: 'secrets',
					namespace: 'apps',
					name: 's1',
					resourceUid: 'sec-1',
					resourceVersion: '1'
				}
			}
		});
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-config-history-panel"]')).toBeNull();

		instance.update({ kind: 'pods', name: 'pod-1', resourceUid: 'pod-uid', resourceVersion: '2' });
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-config-history-panel"]')).toBeNull();

		instance.update({
			kind: undefined,
			name: 'widget-1',
			resourceUid: 'w-uid',
			resourceVersion: '3',
			loader: async () => 'kind: Widget\n'
		});
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-config-history-panel"]')).toBeNull();

		instance.update({
			kind: 'deployments',
			name: 'web',
			resourceUid: '',
			resourceVersion: '4',
			loader: undefined
		});
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-config-history-panel"]')).toBeNull();
	});

	it('renders compact collapsed entry alongside drafts and YAML, expands with disclosure, supports RU/EN and Escape', async () => {
		vi.spyOn(api, 'getResourceYaml').mockResolvedValue('apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n');

		instance = mount(Harness, {
			target,
			props: {
				component: YamlTab,
				initial: {
					clusterId: 'c1',
					kind: 'deployments',
					apiVersion: 'apps/v1',
					resourceKindName: 'Deployment',
					namespace: 'apps',
					name: 'web',
					resourceUid: 'uid-1',
					resourceVersion: '10',
					actionsEnabled: true
				}
			}
		});
		await flushUi();

		expect(target.querySelector('[data-testid="yaml-draft-panel"]')).not.toBeNull();
		expect(target.querySelector('.yaml-pre')).not.toBeNull();

		const toggle = target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-toggle"]')!;
		expect(toggle).not.toBeNull();
		expect(toggle.getAttribute('aria-expanded')).toBe('false');
		expect(target.querySelector('[data-testid="yaml-history-body"]')).toBeNull();
		expect(target.textContent).toContain('Tab memory only');

		toggle.click();
		await flushUi();
		expect(toggle.getAttribute('aria-expanded')).toBe('true');
		expect(target.querySelector('[data-testid="yaml-history-disclosure"]')?.textContent).toContain('In tab memory only');
		expect(target.querySelector('[data-testid="yaml-history-empty"]')).not.toBeNull();

		// Switch to RU
		setLocale('ru');
		await flushUi();
		expect(toggle.textContent).toContain('История снимков');
		expect(target.querySelector('[data-testid="yaml-history-disclosure"]')?.textContent).toContain('Только в памяти вкладки');

		// Escape inside panel collapses it and restores focus to toggle
		const labelInput = target.querySelector<HTMLInputElement>('[data-testid="yaml-history-label-input"]')!;
		labelInput.focus();
		labelInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
		await flushUi();
		expect(toggle.getAttribute('aria-expanded')).toBe('false');
		expect(document.activeElement).toBe(toggle);
	});

	it('saves named & timestamped snapshots via fresh GET, compares two saved versions and vs live, shows equal no-change state, deletes and clears safely', async () => {
		const getResource = vi
			.spyOn(api, 'getResource')
			.mockResolvedValueOnce(makeDeployment({ resourceVersion: '10', replicas: 2, status: { readyReplicas: 1 } }))
			.mockResolvedValueOnce(makeDeployment({ resourceVersion: '11', replicas: 2, status: { readyReplicas: 2 } }))
			.mockResolvedValueOnce(makeDeployment({ resourceVersion: '12', replicas: 4, status: { readyReplicas: 4 } }))
			.mockResolvedValueOnce(makeDeployment({ resourceVersion: '13', replicas: 4, status: { readyReplicas: 3 } }))
			.mockResolvedValueOnce(makeDeployment({ resourceVersion: '13', replicas: 4, status: { readyReplicas: 3 } }));

		instance = mount(Harness, {
			target,
			props: {
				component: YamlConfigHistoryPanel,
				initial: {
					clusterId: 'c1',
					kind: 'deployments',
					apiVersion: 'apps/v1',
					kindName: 'Deployment',
					namespace: 'apps',
					name: 'web',
					currentUid: 'uid-1',
					currentResourceVersion: '10'
				}
			}
		});
		await flushUi();

		// No auto-fetch on mount or expand
		expect(getResource).not.toHaveBeenCalled();
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-toggle"]')!.click();
		await flushUi();
		expect(getResource).not.toHaveBeenCalled();

		// Save named snapshot at rv=10
		const labelInput = target.querySelector<HTMLInputElement>('[data-testid="yaml-history-label-input"]')!;
		labelInput.value = 'before-scale';
		labelInput.dispatchEvent(new Event('input', { bubbles: true }));
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-save-btn"]')!.click();
		await flushUi();

		expect(getResource).toHaveBeenCalledTimes(1);
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('1/10');
		expect(target.querySelector('[data-testid="yaml-history-item"]')?.textContent).toContain('before-scale');
		expect(target.querySelector('[data-testid="yaml-history-item"]')?.textContent).toContain('rv=10');

		// Save unnamed snapshot at rv=11 with identical config (only status/rv changed)
		instance.update({ currentResourceVersion: '11' });
		await flushUi();
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-save-btn"]')!.click();
		await flushUi();

		expect(target.querySelector('[data-testid="yaml-history-status"]')?.textContent).toContain(
			'matches the previous snapshot'
		);

		// Compare rv=10 vs rv=11 -> equal no-change state
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-compare-btn"]')!.click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-equal"]')).not.toBeNull();
		expect(target.querySelector('[data-testid="yaml-history-equal"]')?.textContent).toContain(
			'No configuration changes'
		);

		// Watch update to rv=12 does NOT clear saved-vs-saved diff
		instance.update({ currentResourceVersion: '12' });
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-equal"]')).not.toBeNull();

		// Save snapshot at rv=12 with replicas: 4
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-save-btn"]')!.click();
		await flushUi();

		// Compare rv=11 vs rv=12 -> changed diff (+replicas: 4 / -replicas: 2)
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-compare-btn"]')!.click();
		await flushUi();
		const diffView = target.querySelector('[data-testid="yaml-history-diff-view"]')!;
		expect(diffView.textContent).toContain('replicas: 2');
		expect(diffView.textContent).toContain('replicas: 4');
		expect(diffView.querySelector('[data-diff-type="added"]')).not.toBeNull();
		expect(diffView.querySelector('[data-diff-type="removed"]')).not.toBeNull();

		// Compare rv=12 (latest) vs Live (rv=13, same replicas: 4, different status) -> equal no-change
		const vsLiveBtns = target.querySelectorAll<HTMLButtonElement>('[data-testid="yaml-history-vs-live-btn"]');
		vsLiveBtns[0].click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-equal"]')).not.toBeNull();
		expect(target.querySelector('[data-testid="yaml-history-diff-view"]')?.textContent).toContain('Live (rv=13)');
		expect(target.querySelector('[data-testid="yaml-history-diff-view"]')?.textContent).toContain('Inspector rv=12');

		// Watch update clears stale live diff and displays refresh prompt
		instance.update({ currentResourceVersion: '13' });
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-diff-view"]')).toBeNull();
		expect(target.querySelector('[data-testid="yaml-history-stale"]')).not.toBeNull();

		// Refresh live re-fetches and displays fresh equal state
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-compare-btn"]')!.click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-equal"]')).not.toBeNull();

		// Delete individual snapshot referenced by active diff clears diff view
		const deleteBtns = target.querySelectorAll<HTMLButtonElement>('[data-testid="yaml-history-delete-btn"]');
		deleteBtns[0].click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-diff-view"]')).toBeNull();
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('2/10');

		// Clear all uses 2-step inline confirmation (Cancel preserves items, Confirm removes them)
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-clear-btn"]')!.click();
		await flushUi();
		const cancelClearBtn = Array.from(target.querySelectorAll('button')).find((b) =>
			b.textContent?.trim() === 'Cancel'
		)!;
		cancelClearBtn.click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('2/10');

		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-clear-btn"]')!.click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-clear-confirm-btn"]')).not.toBeNull();
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-clear-confirm-btn"]')!.click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('0/10');
		expect(target.querySelector('[data-testid="yaml-history-empty"]')).not.toBeNull();
	});

	it('handles stale version, UID mismatch, API error, abort on watch/target update, and UID isolation', async () => {
		const deferredSave = createDeferred<RawResource>();
		let abortedSignal: AbortSignal | undefined;
		const deferredLive = createDeferred<RawResource>();
		let liveSignal: AbortSignal | undefined;

		vi.spyOn(api, 'getResource')
			.mockResolvedValueOnce(makeDeployment({ resourceVersion: '99' })) // stale RV vs Inspector 10
			.mockResolvedValueOnce(makeDeployment({ uid: 'uid-other', resourceVersion: '10' })) // UID mismatch
			.mockRejectedValueOnce(new ApiClientError(403, 'FORBIDDEN', 'raw-secret-msg', 'r1', 'kubernetes'))
			.mockImplementationOnce((_c, _k, _n, _name, sig) => {
				abortedSignal = sig;
				return deferredSave.promise;
			})
			.mockResolvedValueOnce(makeDeployment({ resourceVersion: '11', replicas: 2 })) // valid save at rv=11
			.mockImplementationOnce((_c, _k, _n, _name, sig) => {
				liveSignal = sig;
				return deferredLive.promise;
			});

		instance = mount(Harness, {
			target,
			props: {
				component: YamlConfigHistoryPanel,
				initial: {
					clusterId: 'c1',
					kind: 'deployments',
					apiVersion: 'apps/v1',
					kindName: 'Deployment',
					namespace: 'apps',
					name: 'web',
					currentUid: 'uid-1',
					currentResourceVersion: '10'
				}
			}
		});
		await flushUi();
		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-toggle"]')!.click();
		await flushUi();

		const saveBtn = () => target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-save-btn"]')!;

		// 1. Stale version mismatch rejected
		saveBtn().click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-error"]')?.textContent).toContain('rv=99');
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('0/10');

		// 2. UID mismatch rejected
		saveBtn().click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-error"]')?.textContent).toContain('UID');

		// 3. API 403 error formatted without raw error leak
		saveBtn().click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-error"]')?.textContent).toContain('403');
		expect(target.querySelector('[data-testid="yaml-history-error"]')?.textContent).not.toContain('raw-secret-msg');

		// 4. In-flight save aborted on watch resourceVersion update
		saveBtn().click();
		await flushUi(2);
		instance.update({ currentResourceVersion: '11' });
		await flushUi(2);
		expect(abortedSignal?.aborted).toBe(true);
		deferredSave.resolve(makeDeployment({ resourceVersion: '10' }));
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('0/10');
		expect(target.querySelector('[data-testid="yaml-history-error"]')?.textContent).toContain('save cancelled');

		// 5. Valid save at rv=11, then in-flight live compare aborted on UID/target switch
		saveBtn().click();
		await flushUi();
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('1/10');

		target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-vs-live-btn"]')!.click();
		await flushUi(2);
		instance.update({ currentUid: 'uid-recreated', currentResourceVersion: '1' });
		await flushUi();
		expect(liveSignal?.aborted).toBe(true);
		deferredLive.resolve(makeDeployment({ resourceVersion: '12', replicas: 9 }));
		await flushUi();

		// Panel collapsed and isolated for new UID (0 snapshots, no stale diff)
		const toggle = target.querySelector<HTMLButtonElement>('[data-testid="yaml-history-toggle"]')!;
		expect(toggle.getAttribute('aria-expanded')).toBe('false');
		expect(target.querySelector('[data-testid="yaml-history-count"]')?.textContent?.trim()).toBe('0/10');
		expect(target.querySelector('[data-testid="yaml-history-diff-view"]')).toBeNull();
	});
});
