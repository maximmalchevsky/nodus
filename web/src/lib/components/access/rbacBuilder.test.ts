import { describe, expect, it } from 'vitest';
import { buildRBAC, newRBACDraft, type BuilderDraft, type BuilderRule } from './rbacBuilder';

function rule(fields: Partial<BuilderRule> = {}): BuilderRule {
	return { apiGroup: '', resource: 'pods', verbs: ['get', 'list'], resourceNames: [], ...fields };
}

function draft(fields: Partial<BuilderDraft> = {}): BuilderDraft {
	return {
		...newRBACDraft('apps'),
		roleName: 'pod-reader',
		subjects: [{ kind: 'User', name: 'Alice@example.com', namespace: 'ignored' }],
		rules: [rule()],
		...fields
	};
}

describe('RBAC manifest builder', () => {
	it('starts with no permissions and refuses to export incomplete drafts', () => {
		const blank = newRBACDraft('apps');
		expect(blank.rules).toEqual([]);
		expect(blank.subjects).toEqual([{ kind: 'User', name: '', namespace: '' }]);
		expect(buildRBAC(blank, 'ru').yaml).toBe('');
		expect(buildRBAC(blank, 'ru').errors.join(' ')).toContain('Добавьте правило');
		expect(buildRBAC(blank, 'en').errors.join(' ')).toContain('Add a rule');
	});

	it('exports a deterministic Role and matching RoleBinding with the default binding name', () => {
		const input = draft();
		const result = buildRBAC(input, 'en');
		expect(result.errors).toEqual([]);
		expect(result.warnings).toEqual([]);
		expect(result.yaml).toBe(`apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: "pod-reader"
  namespace: "apps"
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get","list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: "pod-reader"
  namespace: "apps"
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: "pod-reader"
subjects:
  - kind: User
    name: "Alice@example.com"
    apiGroup: rbac.authorization.k8s.io
`);
		expect(buildRBAC(input, 'ru').yaml).toBe(result.yaml);
		expect(input).toEqual(draft());
	});

	it('binds a reusable ClusterRole in one namespace to an external SA and a group', () => {
		const { yaml } = buildRBAC(draft({
			scope: 'reusable',
			bindingName: 'ops-read',
			subjects: [
				{ kind: 'ServiceAccount', name: 'release.bot', namespace: 'ops' },
				{ kind: 'Group', name: 'Team A, Team B', namespace: '' }
			]
		}), 'en');
		const [role, binding] = yaml.split('\n---\n');
		expect(role).toContain('kind: ClusterRole\n');
		expect(role).not.toContain('namespace:');
		expect(binding).toContain('kind: RoleBinding\nmetadata:\n  name: "ops-read"\n  namespace: "apps"');
		expect(binding).toContain('  kind: ClusterRole\n  name: "pod-reader"');
		expect(binding).toContain('kind: ServiceAccount\n    name: "release.bot"\n    namespace: "ops"\n  - kind: Group');
		expect(binding).toContain('name: "Team A, Team B"\n    apiGroup: rbac.authorization.k8s.io');
	});

	it('ignores inactive fields in single-document modes', () => {
		const binding = buildRBAC(draft({
			mode: 'binding', scope: 'cluster', roleName: 'system:discovery', namespace: '*', rules: [rule({ verbs: [] })]
		}), 'en');
		expect(binding.yaml).toContain('kind: ClusterRoleBinding');
		expect(binding.yaml).toContain('  kind: ClusterRole\n  name: "system:discovery"');
		expect(binding.yaml).not.toMatch(/namespace:|---|rules:/);
		expect(binding.warnings.join(' ')).toContain('cluster-wide');
		const role = buildRBAC(draft({
			mode: 'role', scope: 'reusable', namespace: '', bindingName: '/', subjects: [], rules: [rule({ resource: 'nodes' })]
		}), 'en');
		expect(role.yaml).toContain('kind: ClusterRole');
		expect(role.yaml).not.toMatch(/namespace:|---|subjects:|roleRef:/);
	});

	it('quotes scalar-like names and protects YAML syntax without altering identities', () => {
		const name = 'Zoë "QA": [#team] &anchor \\ !tag';
		const { yaml } = buildRBAC(draft({
			roleName: 'null', bindingName: '001',
			subjects: [{ kind: 'User', name, namespace: '' }],
			rules: [rule({ apiGroup: 'custom.example.org', resource: 'widgets/status', verbs: ['get'], resourceNames: ['on', '123'] })]
		}), 'ru');
		expect(yaml).toContain('name: "null"');
		expect(yaml).toContain('name: "001"');
		expect(yaml).toContain('name: ' + JSON.stringify(name));
		expect(yaml).toContain('resourceNames: ["on","123"]');
	});

	it('blocks invalid identifiers, controls, duplicate subjects and malformed or duplicate permissions', () => {
		const cases: Partial<BuilderDraft>[] = [
			{ roleName: '../other' }, { roleName: 'bad%name' }, { bindingName: 'bad\n---' },
			{ namespace: 'A' }, { namespace: 'n'.repeat(64) }, { namespace: '*' }, { subjects: [] },
			{ subjects: [{ kind: 'ServiceAccount', name: 'bad name', namespace: 'apps' }] },
			{ subjects: [{ kind: 'ServiceAccount', name: 'worker', namespace: '' }] },
			{ subjects: [draft().subjects[0], { ...draft().subjects[0], namespace: 'different' }] },
			...['a\n---\nkind: ClusterRole', 'a\u0085b', '\u2028', 'a\x00b', ' Alice', '*'].map((name) =>
				({ subjects: [{ kind: 'User' as const, namespace: '', name }] })),
			{ rules: [rule(), rule({ verbs: ['list'] })] },
			...[
				{ apiGroup: 'apps/v1' }, { apiGroup: 'v1' }, { apiGroup: '*' }, { apiGroup: 'x..y' },
				{ resource: 'pods/x/y' }, { resource: 'pods/*' }, { resource: '*' }, { resource: 'nodes/status' },
				{ verbs: [] }, { verbs: ['*'] }, { verbs: ['get', 'get'] }, { verbs: ['unexpected'] },
				{ resourceNames: [''] }, { resourceNames: ['x', 'x'] }, { resourceNames: ['*'] },
				{ resourceNames: ['a'], verbs: ['create'] }, { resourceNames: ['a'], verbs: ['deletecollection'] }
			].map((fields) => ({ rules: [rule(fields)] }))
		];
		for (const fields of cases) {
			const result = buildRBAC(draft(fields), 'en');
			expect(result.errors, JSON.stringify(fields)).not.toHaveLength(0);
			expect(result.yaml).toBe('');
		}
	});

	it('does not count unfinished resource names as grants for all names', () => {
		const unfinished = rule({ verbs: ['get'], resourceNames: [''] });
		for (const other of [rule(), rule({ verbs: ['get'], resourceNames: ['api'] })]) {
			for (const rules of [[unfinished, other], [other, unfinished]]) {
				const result = buildRBAC(draft({ rules }), 'en');
				expect(result.yaml).toBe('');
				expect(result.errors).toHaveLength(1);
				expect(result.errors[0]).toContain('resource names');
				expect(result.warnings).toEqual([]);
			}
		}
		expect(buildRBAC(draft({ rules: [rule({ apiGroup: 'core' })] }), 'en').yaml).toBe('');
	});

	it('flags a second grant that makes a name restriction ineffective, in either order', () => {
		const named = rule({ verbs: ['get'], resourceNames: ['worker'] });
		for (const rules of [[named, rule()], [rule(), named]]) {
			const { errors, warnings } = buildRBAC(draft({ rules }), 'en');
			expect(errors).toEqual([]);
			expect(warnings.join(' ')).toContain('all names');
		}
	});

	it('warns about broad grants and allows named create on subresources', () => {
		const result = buildRBAC(draft({
			scope: 'cluster',
			subjects: [{ kind: 'Group', name: 'system:authenticated', namespace: '' }],
			rules: [
				rule({ resource: 'pods/exec', resourceNames: ['worker'], verbs: ['create'] }),
				rule({ verbs: ['create'] }),
				rule({ resource: 'secrets', resourceNames: ['settings'] }),
				rule({ apiGroup: 'rbac.authorization.k8s.io', resource: 'roles', verbs: ['update'] })
			]
		}), 'en');
		expect(result.errors).toEqual([]);
		expect(result.yaml).toContain('resourceNames: ["worker"]');
		for (const text of ['cluster-wide', 'system user', 'interactive', 'code execution', 'credentials', 'metadata.name', 'RBAC']) {
			expect(result.warnings.join(' ')).toContain(text);
		}
	});
});
