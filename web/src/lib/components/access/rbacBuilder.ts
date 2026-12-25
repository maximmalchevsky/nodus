import { tr, type AppLocale } from '../../i18n';
import { isClusterResource, ruleVerbs } from './rbacRuleCatalog';

export interface BuilderSubject {
	kind: 'User' | 'Group' | 'ServiceAccount';
	name: string;
	namespace: string;
	/** Draft-only. A manually edited ServiceAccount namespace stays independent. */
	followBindingNamespace?: boolean;
}

export interface BuilderRule {
	apiGroup: string;
	resource: string;
	verbs: string[];
	resourceNames: string[];
}

export interface BuilderDraft {
	mode: 'both' | 'role' | 'binding';
	scope: 'namespace' | 'reusable' | 'cluster';
	namespace: string;
	roleName: string;
	bindingName: string;
	subjects: BuilderSubject[];
	rules: BuilderRule[];
}

export function newRBACDraft(namespace: string): BuilderDraft {
	return {
		mode: 'both',
		scope: 'namespace',
		namespace,
		roleName: '',
		bindingName: '',
		subjects: [{ kind: 'User', name: '', namespace: '' }],
		rules: []
	};
}

const rbacGroup = 'rbac.authorization.k8s.io';
const control = /[\p{Cc}\p{Cs}\p{Zl}\p{Zp}\u202a-\u202e\u2066-\u2069]/u;

function dnsLabel(value: string) {
	return value.length <= 63 && /^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$/.test(value);
}

function dnsName(value: string) {
	return value.length <= 253 && value.split('.').every(dnsLabel);
}

export function validAPIGroup(value: string) {
	return value === '' || (value !== 'core' && dnsName(value) && !/^v\d+((alpha|beta)\d+)?$/.test(value));
}

// RBAC names are URL path segments. In particular, built-in roles can contain ':'.
function validName(value: string) {
	return Boolean(value) && value !== '.' && value !== '..' && !/[\s/%*]/.test(value) && !control.test(value);
}

export function validResource(resource: string) {
	const parts = resource.split('/');
	return parts.length <= 2 && parts.every((part) => /^[a-z]/.test(part) && dnsLabel(part));
}

export function buildRBAC(draft: BuilderDraft, loc: AppLocale) {
	const { mode, scope, roleName, namespace } = draft;
	const role = mode !== 'binding';
	const binding = mode !== 'role';
	const bindingName = draft.bindingName || roleName;
	const errors: string[] = [];
	const warnings = new Set<string>();
	const msg = (ru: string, en: string) => tr(loc, ru, en);
	const warn = (ru: string, en: string) => warnings.add(msg(ru, en));

	if (!['role', 'binding', 'both'].includes(mode) || !['namespace', 'reusable', 'cluster'].includes(scope)) {
		errors.push(msg('Выберите режим и область действия.', 'Select a mode and scope.'));
	}
	if ((scope === 'namespace' || (binding && scope === 'reusable')) && !dnsLabel(namespace)) {
		errors.push(msg('Укажите namespace в формате DNS-1123.', 'Enter a DNS-1123 namespace.'));
	}
	if (!validName(roleName)) errors.push(msg('Проверьте имя роли.', 'Enter a valid role name.'));
	if (binding && draft.bindingName && !validName(bindingName)) {
		errors.push(msg('Проверьте имя привязки.', 'Enter a valid binding name.'));
	}
	if (binding && scope === 'cluster') {
		warn('ClusterRoleBinding распространяет права на весь кластер.', 'ClusterRoleBinding grants access cluster-wide.');
	}
	if (!role) {
		warn('Проверьте права существующей роли перед выдачей доступа.', 'Review the existing role before granting access.');
	}
	if (roleName.startsWith('system:') || roleName === 'cluster-admin') {
		warn('Проверьте системную или административную роль.', 'Review this system or administrative role.');
	}

	const subjects = new Set<string>();
	if (binding && !draft.subjects.length) errors.push(msg('Добавьте субъекта.', 'Add a subject.'));
	if (binding) draft.subjects.forEach(({ kind, name, namespace: ns }, i) => {
		const sa = kind === 'ServiceAccount';
		const id = JSON.stringify([kind, name, sa ? ns : '']);
		const prefix = msg('Субъект', 'Subject') + ' ' + (i + 1) + '. ';
		if (!['User', 'Group', 'ServiceAccount'].includes(kind)) {
			errors.push(prefix + msg('Выберите тип.', 'Select a kind.'));
		} else if (sa && (!dnsName(name) || !dnsLabel(ns))) {
			errors.push(prefix + msg('Проверьте имя и namespace ServiceAccount.', 'Check the ServiceAccount name and namespace.'));
		} else if (!name || name !== name.trim() || name.includes('*') || control.test(name)) {
			errors.push(prefix + msg('Укажите точное имя.', 'Enter an exact name.'));
		} else if (sa && scope !== 'cluster' && dnsLabel(namespace) && ns !== namespace) {
			warn(`ServiceAccount ${ns}/${name} получит права в другом namespace (${namespace}).`,
				`ServiceAccount ${ns}/${name} will receive access in another namespace (${namespace}).`);
		}
		if (subjects.has(id)) errors.push(prefix + msg('Субъект уже добавлен.', 'Duplicate subject.'));
		subjects.add(id);
		if (!sa && name.startsWith('system:')) {
			warn('Проверьте системного пользователя или группу. Доступ может получить большой круг субъектов.',
				'Review the system user or group. Access may extend to many identities.');
		}
	});

	const permissions = new Map<string, Set<string>>();
	if (role && !draft.rules.length) errors.push(msg('Добавьте правило.', 'Add a rule.'));
	if (role) draft.rules.forEach(({ apiGroup, resource, verbs, resourceNames }, i) => {
		const prefix = msg('Правило', 'Rule') + ' ' + (i + 1) + '. ';
		const error = (ru: string, en: string) => errors.push(prefix + msg(ru, en));
		if ([apiGroup, resource, ...verbs, ...resourceNames].some((value) => value.includes('*'))) {
			error('Укажите конкретные права без маски *.', 'Specify permissions without wildcards.');
			return;
		}
		if (!validAPIGroup(apiGroup)) {
			error('Укажите группу API без версии.', 'Enter an API group without a version.');
		}
		if (!validResource(resource)) {
			error('Проверьте ресурс и подресурс.', 'Check the resource and subresource.');
		} else if ((scope === 'namespace' || (scope === 'reusable' && binding)) && isClusterResource(apiGroup, resource)) {
			error('Для этого ресурса нужна привязка на уровне кластера.', 'This resource needs a cluster-wide binding.');
		}
		const allowed = ruleVerbs(apiGroup, resource);
		if (!verbs.length || verbs.some((v) => !allowed.includes(v))) {
			error('Выберите допустимые действия.', 'Select valid verbs.');
		}
		if (!resourceNames.every(validName) || new Set(resourceNames).size !== resourceNames.length) {
			error('Проверьте имена ресурсов и удалите повторы.', 'Check resource names and remove duplicates.');
			return;
		}
		const names = [...resourceNames].sort().join('/');
		let repeated = false;
		for (const verb of verbs) {
			const key = JSON.stringify([apiGroup, resource, verb]);
			const grants = permissions.get(key) ?? new Set<string>();
			if (grants.has(names)) repeated = true;
			grants.add(names);
			permissions.set(key, grants);
			if (grants.size > 1 && grants.has('')) {
				warn('Другое правило разрешает это действие для всех имён. Права RBAC суммируются.',
					'Another rule grants this action for all names. RBAC permissions are additive.');
			}
		}
		if (repeated) error('Разрешение уже добавлено.', 'Duplicate permission.');
		if (resourceNames.length) {
			if (verbs.includes('deletecollection') || (verbs.includes('create') && !resource.includes('/'))) {
				error('Имена не ограничивают create основного ресурса и deletecollection.',
					'Names cannot restrict top-level create or deletecollection.');
			}
			if (verbs.includes('list') || verbs.includes('watch')) {
				warn('Для list и watch укажите селектор metadata.name в запросе.',
					'For list and watch, supply a metadata.name field selector in the request.');
			}
		}
		if (apiGroup === rbacGroup) {
			warn('Проверьте права на роли и привязки RBAC.', 'Review access to RBAC roles and bindings.');
		}
		if (apiGroup === '') {
			if (resource === 'secrets') warn('Secrets могут содержать учётные данные.', 'Secrets can contain credentials.');
			if (resource === 'serviceaccounts/token') {
				warn('Правило позволяет запрашивать токены ServiceAccount.', 'This rule allows requesting ServiceAccount tokens.');
			}
			if (resource === 'pods' && verbs.includes('create')) {
				warn('Создание Pod позволяет запускать код.', 'Creating Pods allows code execution.');
			}
			if (['pods/exec', 'pods/attach', 'pods/portforward', 'pods/ephemeralcontainers'].includes(resource)) {
				warn('Проверьте интерактивный доступ к Pod.', 'Review interactive access to Pods.');
			}
		}
	});

	return { errors, warnings: [...warnings], yaml: errors.length ? '' : render(draft, bindingName) };
}

function render(draft: BuilderDraft, bindingName: string): string {
	const { scope, mode, roleName, namespace } = draft;
	const roleKind = scope === 'namespace' ? 'Role' : 'ClusterRole';
	const docs: string[] = [];
	const quote = JSON.stringify;
	function header(kind: string, name: string, namespaced: boolean) {
		const lines = ['apiVersion: ' + rbacGroup + '/v1', 'kind: ' + kind, 'metadata:', '  name: ' + quote(name)];
		if (namespaced) lines.push('  namespace: ' + quote(namespace));
		return lines;
	}
	if (mode !== 'binding') {
		const lines = header(roleKind, roleName, scope === 'namespace');
		lines.push('rules:');
		for (const { apiGroup, resource, verbs, resourceNames } of draft.rules) {
			lines.push('  - apiGroups: ' + quote([apiGroup]), '    resources: ' + quote([resource]), '    verbs: ' + quote(verbs));
			if (resourceNames.length) lines.push('    resourceNames: ' + quote(resourceNames));
		}
		docs.push(lines.join('\n'));
	}
	if (mode !== 'role') {
		const lines = header(scope === 'cluster' ? 'ClusterRoleBinding' : 'RoleBinding', bindingName, scope !== 'cluster');
		lines.push('roleRef:', '  apiGroup: ' + rbacGroup, '  kind: ' + roleKind, '  name: ' + quote(roleName), 'subjects:');
		for (const subject of draft.subjects) {
			lines.push('  - kind: ' + subject.kind, '    name: ' + quote(subject.name));
			if (subject.kind === 'ServiceAccount') lines.push('    namespace: ' + quote(subject.namespace));
			else lines.push('    apiGroup: ' + rbacGroup);
		}
		docs.push(lines.join('\n'));
	}
	return docs.join('\n---\n') + '\n';
}
