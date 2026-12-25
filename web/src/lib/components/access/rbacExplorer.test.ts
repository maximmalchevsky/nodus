import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import RBACExplorer from './RBACExplorer.svelte';
import AccessView from './AccessView.svelte';
import * as client from '$lib/api/client';
import { ApiClientError, api } from '$lib/api/client';
import * as rbacApi from './rbacExplorer';
import {
	filterRBACBindings,
	getRBACExplorer,
	rbacExplorerErrorMessage,
	validateRBACExplorerParams,
	validateRBACExplorerSnapshot,
	type RBACExplorerSnapshot
} from './rbacExplorer';
import { resetLocaleForTests, setLocale } from '$lib/i18n';

vi.mock('$app/navigation', () => ({ goto: vi.fn().mockResolvedValue(undefined) }));

function makeSnapshot(overrides: Partial<RBACExplorerSnapshot> = {}): RBACExplorerSnapshot {
	return {
		namespace: 'apps',
		asOf: 1_700_000_000_000,
		subject: {
			kind: 'ServiceAccount',
			name: 'deployer-sa',
			namespace: 'ops',
			builtinGroups: [
				'system:authenticated',
				'system:serviceaccounts',
				'system:serviceaccounts:ops'
			]
		},
		bindings: [
			{
				name: 'ops-deployer-rb',
				kind: 'RoleBinding',
				scope: 'namespace',
				namespace: 'apps',
				roleKind: 'ClusterRole',
				roleName: 'apps-editor',
				matchedVia: [
					{
						kind: 'ServiceAccount',
						name: 'deployer-sa',
						namespace: 'ops',
						reason: 'direct'
					}
				],
				resolved: true,
				resolutionStatus: 'resolved',
				hasWildcard: false,
				ignoredNonResourceRules: 1,
				rules: [
					{
						verbs: ['get', 'list'],
						apiGroups: [''],
						resources: ['pods', 'pods/log'],
						subresources: ['pods/log'],
						resourceNames: ['web-0'],
						nonResourceURLs: [],
						hasWildcard: false
					}
				]
			},
			{
				name: 'ops-cluster-crb',
				kind: 'ClusterRoleBinding',
				scope: 'cluster',
				roleKind: 'ClusterRole',
				roleName: 'cluster-all',
				matchedVia: [
					{
						kind: 'Group',
						name: 'system:serviceaccounts:ops',
						reason: 'builtin-group'
					}
				],
				resolved: true,
				resolutionStatus: 'resolved',
				hasWildcard: true,
				rules: [
					{
						verbs: ['*'],
						apiGroups: ['*'],
						resources: ['*'],
						subresources: [],
						resourceNames: [],
						nonResourceURLs: ['/metrics/*'],
						hasWildcard: true
					}
				]
			},
			{
				name: 'dangling-rb',
				kind: 'RoleBinding',
				scope: 'namespace',
				namespace: 'apps',
				roleKind: 'Role',
				roleName: 'gone-role',
				matchedVia: [
					{
						kind: 'ServiceAccount',
						name: 'deployer-sa',
						namespace: 'ops',
						reason: 'direct'
					}
				],
				resolved: false,
				resolutionStatus: 'missing',
				hasWildcard: false,
				rules: []
			}
		],
		sources: {
			roleBindings: 'ok',
			clusterRoleBindings: 'ok',
			roles: 'ok',
			clusterRoles: 'forbidden'
		},
		truncated: true,
		hasWildcard: true,
		skippedRoleRefs: 0,
		disclaimers: [
			'local-projection',
			'no-access-review',
			'no-impersonation',
			'no-arbitrary-groups',
			'api-server-aggregation',
			'cross-namespace-subject',
			'partial-sources',
			'truncated',
			'missing-role'
		],
		...overrides
	};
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
	container = document.createElement('div');
	document.body.append(container);
	vi.spyOn(api, 'getAllResources').mockResolvedValue({
		items: [{ apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'apps' } }],
		resourceVersion: '1'
	});
});

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	container?.remove();
	resetLocaleForTests();
	vi.restoreAllMocks();
});

describe('rbacExplorer helpers and validation', () => {
	it('validates params, encodes requests, validates responses, and filters bindings', async () => {
		expect(
			validateRBACExplorerParams({
				namespace: 'apps',
				kind: 'ServiceAccount',
				name: 'deployer-sa',
				subjectNamespace: 'ops'
			})
		).toBe('');
		expect(
			validateRBACExplorerParams({
				namespace: '*',
				kind: 'User',
				name: 'alice'
			})
		).not.toBe('');
		expect(
			validateRBACExplorerParams({
				namespace: 'apps',
				kind: 'User',
				name: 'alice',
				subjectNamespace: 'ops'
			})
		).not.toBe('');
		expect(
			validateRBACExplorerParams({
				namespace: 'apps',
				kind: 'User',
				name: ' alice '
			})
		).not.toBe('');

		const reqSpy = vi.spyOn(client, 'request').mockResolvedValueOnce(makeSnapshot());
		const ac = new AbortController();
		await getRBACExplorer(
			'prod/1',
			{ namespace: 'apps', kind: 'ServiceAccount', name: 'deployer-sa', subjectNamespace: 'ops' },
			ac.signal
		);
		expect(reqSpy).toHaveBeenCalledWith(
			'/api/v1/clusters/prod%2F1/rbac-explorer?namespace=apps&kind=ServiceAccount&name=deployer-sa&subjectNamespace=ops',
			{ signal: ac.signal }
		);

		const bad: unknown[] = [
			null,
			{ ...makeSnapshot(), namespace: 'other' },
			{ ...makeSnapshot(), sources: { ...makeSnapshot().sources, roles: 'weird' } },
			{ ...makeSnapshot(), subject: { kind: 'Pod', name: 'x', builtinGroups: [] } },
			{
				...makeSnapshot(),
				bindings: [{ ...makeSnapshot().bindings[0], scope: 'global' }]
			}
		];
		for (const item of bad) {
			expect(() => validateRBACExplorerSnapshot(item, 'apps')).toThrow(ApiClientError);
		}

		expect(
			rbacExplorerErrorMessage(new ApiClientError(403, 'FORBIDDEN', 'secret-raw'), 'en')
		).not.toContain('secret-raw');

		const snap = makeSnapshot();
		expect(
			filterRBACBindings(snap.bindings, {
				query: '',
				scope: 'cluster',
				wildcardsOnly: true,
				subresourcesOnly: false,
				unresolvedOnly: false
			}).map((b) => b.name)
		).toEqual(['ops-cluster-crb']);
		expect(
			filterRBACBindings(snap.bindings, {
				query: 'pods/log',
				scope: 'all',
				wildcardsOnly: false,
				subresourcesOnly: true,
				unresolvedOnly: false
			}).map((b) => b.name)
		).toEqual(['ops-deployer-rb']);
		expect(
			filterRBACBindings(snap.bindings, {
				query: '',
				scope: 'all',
				wildcardsOnly: false,
				subresourcesOnly: false,
				unresolvedOnly: true
			}).map((b) => b.name)
		).toEqual(['dangling-rb']);
	});
});

describe('RBACExplorer component', () => {
	it('submits cross-namespace SA query, renders uncertainty/wildcards/subresources, filters, and supports RU', async () => {
		const spy = vi.spyOn(rbacApi, 'getRBACExplorer').mockResolvedValueOnce(makeSnapshot());
		app = mount(RBACExplorer, {
			target: container,
			props: { clusterId: 'fixture', defaultNamespace: 'apps', nsSuggestions: ['apps', 'ops'] }
		});
		await paint();

		const nameInput = container.querySelector<HTMLInputElement>('input[name="rbacName"]')!;
		nameInput.value = 'deployer-sa';
		nameInput.dispatchEvent(new Event('input', { bubbles: true }));

		const subjNsInput = container.querySelector<HTMLInputElement>(
			'input[name="rbacSubjectNamespace"]'
		)!;
		subjNsInput.value = 'ops';
		subjNsInput.dispatchEvent(new Event('input', { bubbles: true }));

		container
			.querySelector('form')!
			.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		await paint();

		expect(spy).toHaveBeenCalledTimes(1);
		expect(container.textContent).toContain('ServiceAccount/ops/deployer-sa');
		expect(container.textContent).toContain('system:serviceaccounts:ops');
		expect(container.textContent).toContain('ClusterRole: forbidden (403)');
		expect(container.textContent).toContain('truncated');
		expect(container.textContent).toContain('role missing');
		expect(container.textContent).toContain('RoleBinding does not grant nonResourceURLs');
		expect(container.textContent).toContain('pods/log');
		expect(container.textContent).toContain('/metrics/*');

		// Filter to wildcards only
		const checks = container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
		checks[0].click();
		flushSync();
		expect(container.textContent).toContain('ops-cluster-crb');
		expect(container.textContent).not.toContain('ops-deployer-rb');

		// RU locale
		setLocale('ru');
		await paint();
		expect(container.textContent).toContain('Фактический доступ может отличаться.');
		expect(container.textContent).toContain('Найти правила');
		expect(container.textContent).toContain('RoleBinding: загружено');
		expect(container.textContent).toContain('нет прав (403)');
	});

	it.each(['', 'other-sa'])('clears previous rules when a new search fails for "%s"', async (name) => {
		const spy = vi.spyOn(rbacApi, 'getRBACExplorer')
			.mockResolvedValueOnce(makeSnapshot())
			.mockRejectedValueOnce(new ApiClientError(500, 'INTERNAL_ERROR', 'failed'));
		app = mount(RBACExplorer, {
			target: container,
			props: { clusterId: 'fixture', defaultNamespace: 'apps' }
		});
		await paint();

		async function search(value: string) {
			const input = container.querySelector<HTMLInputElement>('input[name="rbacName"]')!;
			input.value = value;
			input.dispatchEvent(new Event('input', { bubbles: true }));
			container.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
			await paint();
		}
		await search('deployer-sa');
		expect(container.textContent).toContain('ops-deployer-rb');
		await search(name);
		expect(spy).toHaveBeenCalledTimes(name ? 2 : 1);
		expect(container.querySelector('[role="alert"]')).not.toBeNull();
		expect(container.textContent).not.toContain('ops-deployer-rb');
		expect(container.textContent).not.toContain('ServiceAccount/ops/deployer-sa');
	});

	it('opens independently inside AccessView even when no namespace is selected', async () => {
		const spy = vi.spyOn(rbacApi, 'getRBACExplorer');
		app = mount(AccessView, {
			target: container,
			props: { clusterId: 'fixture', namespace: '*' }
		});
		await paint();

		const explorerBtn = [...container.querySelectorAll<HTMLButtonElement>('button')].find((b) =>
			b.textContent?.includes('RBAC explorer')
		)!;
		explorerBtn.click();
		await paint();

		expect(spy).not.toHaveBeenCalled();
		expect(container.querySelector('input[name="rbacName"]')).not.toBeNull();
		expect(container.textContent).toContain('Actual access may differ.');
	});
});
