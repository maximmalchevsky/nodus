import { get } from 'svelte/store';
import { ApiClientError, request } from '$lib/api/client';
import { isValidAccessNamespace } from '$lib/api/access';
import { localeStore, tr, type AppLocale } from '$lib/i18n';

export type RBACSubjectKind = 'User' | 'Group' | 'ServiceAccount';
export type RBACSourceStatus = 'ok' | 'forbidden' | 'unavailable' | 'limit' | 'skipped';
export type RBACMatchReason = 'direct' | 'user-alias' | 'sa-alias' | 'builtin-group';
export type RBACResolutionStatus = 'resolved' | 'missing' | 'forbidden' | 'unavailable' | 'limit';
export type RBACBindingScope = 'namespace' | 'cluster';

export interface RBACSubjectAlias {
	kind: 'ServiceAccount';
	name: string;
	namespace: string;
}

export interface RBACExplorerSubject {
	kind: RBACSubjectKind;
	name: string;
	namespace?: string;
	alias?: RBACSubjectAlias;
	builtinGroups: string[];
}

export interface RBACMatchedVia {
	kind: RBACSubjectKind;
	name: string;
	namespace?: string;
	reason: RBACMatchReason;
}

export interface RBACExplorerRule {
	verbs: string[];
	apiGroups: string[];
	resources: string[];
	subresources: string[];
	resourceNames: string[];
	nonResourceURLs: string[];
	hasWildcard: boolean;
}

export interface RBACExplorerBinding {
	name: string;
	kind: 'RoleBinding' | 'ClusterRoleBinding';
	scope: RBACBindingScope;
	namespace?: string;
	roleKind: 'Role' | 'ClusterRole';
	roleName: string;
	matchedVia: RBACMatchedVia[];
	resolved: boolean;
	resolutionStatus: RBACResolutionStatus;
	hasWildcard: boolean;
	ignoredNonResourceRules?: number;
	rules: RBACExplorerRule[];
}

export interface RBACExplorerSources {
	roleBindings: RBACSourceStatus;
	clusterRoleBindings: RBACSourceStatus;
	roles: RBACSourceStatus;
	clusterRoles: RBACSourceStatus;
}

export interface RBACExplorerSnapshot {
	namespace: string;
	asOf: number;
	subject: RBACExplorerSubject;
	bindings: RBACExplorerBinding[];
	sources: RBACExplorerSources;
	truncated: boolean;
	hasWildcard: boolean;
	skippedRoleRefs: number;
	disclaimers: string[];
}

export interface RBACExplorerParams {
	namespace: string;
	kind: RBACSubjectKind;
	name: string;
	subjectNamespace?: string;
}

export interface RBACExplorerFilter {
	query: string;
	scope: 'all' | 'namespace' | 'cluster';
	wildcardsOnly: boolean;
	subresourcesOnly: boolean;
	unresolvedOnly: boolean;
}

const VALID_KINDS: readonly RBACSubjectKind[] = ['User', 'Group', 'ServiceAccount'];
const VALID_SOURCE_STATUSES: readonly RBACSourceStatus[] = [
	'ok',
	'forbidden',
	'unavailable',
	'limit',
	'skipped'
];
const VALID_MATCH_REASONS: readonly RBACMatchReason[] = [
	'direct',
	'user-alias',
	'sa-alias',
	'builtin-group'
];
const VALID_RESOLUTION_STATUSES: readonly RBACResolutionStatus[] = [
	'resolved',
	'missing',
	'forbidden',
	'unavailable',
	'limit'
];

const DNS_SUBDOMAIN_RE =
	/^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;

function invalidRBAC(): ApiClientError {
	return new ApiClientError(502, 'INVALID_RBAC_EXPLORER', 'Invalid RBAC explorer response');
}

function asStringArray(raw: unknown): string[] {
	if (!Array.isArray(raw)) throw invalidRBAC();
	for (const item of raw) {
		if (typeof item !== 'string') throw invalidRBAC();
	}
	return raw as string[];
}

function asSourceStatus(raw: unknown): RBACSourceStatus {
	if (typeof raw !== 'string' || !VALID_SOURCE_STATUSES.includes(raw as RBACSourceStatus)) {
		throw invalidRBAC();
	}
	return raw as RBACSourceStatus;
}

function asSubjectKind(raw: unknown): RBACSubjectKind {
	if (typeof raw !== 'string' || !VALID_KINDS.includes(raw as RBACSubjectKind)) {
		throw invalidRBAC();
	}
	return raw as RBACSubjectKind;
}

function hasControlChars(value: string): boolean {
	for (let i = 0; i < value.length; i++) {
		const code = value.charCodeAt(i);
		if (code < 0x20 || code === 0x7f) return true;
	}
	return false;
}

export function validateRBACExplorerParams(
	params: RBACExplorerParams,
	loc: AppLocale = get(localeStore)
): string {
	if (!isValidAccessNamespace(params.namespace)) {
		return tr(
			loc,
			'Укажите корректный целевой namespace (DNS-1123, без *).',
			'Enter a valid target namespace (DNS-1123, no *).'
		);
	}
	if (!VALID_KINDS.includes(params.kind)) {
		return tr(
			loc,
			'Выберите тип субъекта: User, Group или ServiceAccount.',
			'Choose a subject kind: User, Group, or ServiceAccount.'
		);
	}
	if (params.name.length === 0 || params.name !== params.name.trim() || hasControlChars(params.name)) {
		return tr(
			loc,
			'Укажите точное имя субъекта без ведущих/хвостовых пробелов и управляющих символов.',
			'Enter an exact subject name without leading/trailing whitespace or control characters.'
		);
	}
	if (params.kind === 'ServiceAccount') {
		if (params.name.length > 253 || !DNS_SUBDOMAIN_RE.test(params.name)) {
			return tr(
				loc,
				'Имя ServiceAccount должно быть корректным DNS-1123 subdomain.',
				'ServiceAccount name must be a valid DNS-1123 subdomain.'
			);
		}
		if (params.subjectNamespace && !isValidAccessNamespace(params.subjectNamespace)) {
			return tr(
				loc,
				'subjectNamespace должен быть корректным DNS-1123 label.',
				'subjectNamespace must be a valid DNS-1123 label.'
			);
		}
	} else {
		if (params.name.length > 512) {
			return tr(
				loc,
				'Имя User/Group превышает лимит 512 символов.',
				'User/Group name exceeds the 512 character limit.'
			);
		}
		if (params.subjectNamespace) {
			return tr(
				loc,
				'subjectNamespace применяется только к ServiceAccount.',
				'subjectNamespace applies only to ServiceAccount.'
			);
		}
	}
	return '';
}

export function validateRBACExplorerSnapshot(
	raw: unknown,
	expectedNamespace: string
): RBACExplorerSnapshot {
	if (!raw || typeof raw !== 'object') throw invalidRBAC();
	const data = raw as Record<string, unknown>;
	if (data.namespace !== expectedNamespace) throw invalidRBAC();
	if (typeof data.asOf !== 'number' || !Number.isSafeInteger(data.asOf) || data.asOf < 0) {
		throw invalidRBAC();
	}
	if (
		typeof data.truncated !== 'boolean' ||
		typeof data.hasWildcard !== 'boolean' ||
		typeof data.skippedRoleRefs !== 'number' ||
		!Number.isSafeInteger(data.skippedRoleRefs) ||
		data.skippedRoleRefs < 0
	) {
		throw invalidRBAC();
	}

	if (!data.subject || typeof data.subject !== 'object') throw invalidRBAC();
	const rawSubj = data.subject as Record<string, unknown>;
	const subjKind = asSubjectKind(rawSubj.kind);
	if (typeof rawSubj.name !== 'string' || rawSubj.name.length === 0) throw invalidRBAC();
	if (rawSubj.namespace !== undefined && typeof rawSubj.namespace !== 'string') throw invalidRBAC();
	let alias: RBACSubjectAlias | undefined;
	if (rawSubj.alias !== undefined && rawSubj.alias !== null) {
		if (typeof rawSubj.alias !== 'object') throw invalidRBAC();
		const a = rawSubj.alias as Record<string, unknown>;
		if (
			a.kind !== 'ServiceAccount' ||
			typeof a.name !== 'string' ||
			a.name.length === 0 ||
			typeof a.namespace !== 'string' ||
			a.namespace.length === 0
		) {
			throw invalidRBAC();
		}
		alias = { kind: 'ServiceAccount', name: a.name, namespace: a.namespace };
	}
	const subject: RBACExplorerSubject = {
		kind: subjKind,
		name: rawSubj.name,
		namespace: rawSubj.namespace as string | undefined,
		alias,
		builtinGroups: asStringArray(rawSubj.builtinGroups)
	};

	if (!data.sources || typeof data.sources !== 'object') throw invalidRBAC();
	const src = data.sources as Record<string, unknown>;
	const sources: RBACExplorerSources = {
		roleBindings: asSourceStatus(src.roleBindings),
		clusterRoleBindings: asSourceStatus(src.clusterRoleBindings),
		roles: asSourceStatus(src.roles),
		clusterRoles: asSourceStatus(src.clusterRoles)
	};

	if (!Array.isArray(data.bindings)) throw invalidRBAC();
	const bindings: RBACExplorerBinding[] = data.bindings.map((item) => {
		if (!item || typeof item !== 'object') throw invalidRBAC();
		const b = item as Record<string, unknown>;
		if (
			typeof b.name !== 'string' ||
			b.name.length === 0 ||
			(b.kind !== 'RoleBinding' && b.kind !== 'ClusterRoleBinding') ||
			(b.scope !== 'namespace' && b.scope !== 'cluster') ||
			(b.roleKind !== 'Role' && b.roleKind !== 'ClusterRole') ||
			typeof b.roleName !== 'string' ||
			b.roleName.length === 0 ||
			typeof b.resolved !== 'boolean' ||
			typeof b.hasWildcard !== 'boolean' ||
			typeof b.resolutionStatus !== 'string' ||
			!VALID_RESOLUTION_STATUSES.includes(b.resolutionStatus as RBACResolutionStatus)
		) {
			throw invalidRBAC();
		}
		if (b.namespace !== undefined && typeof b.namespace !== 'string') throw invalidRBAC();
		if (
			b.ignoredNonResourceRules !== undefined &&
			(typeof b.ignoredNonResourceRules !== 'number' ||
				!Number.isSafeInteger(b.ignoredNonResourceRules) ||
				b.ignoredNonResourceRules < 0)
		) {
			throw invalidRBAC();
		}
		if (!Array.isArray(b.matchedVia)) throw invalidRBAC();
		const matchedVia: RBACMatchedVia[] = b.matchedVia.map((m) => {
			if (!m || typeof m !== 'object') throw invalidRBAC();
			const mv = m as Record<string, unknown>;
			if (
				typeof mv.name !== 'string' ||
				mv.name.length === 0 ||
				typeof mv.reason !== 'string' ||
				!VALID_MATCH_REASONS.includes(mv.reason as RBACMatchReason)
			) {
				throw invalidRBAC();
			}
			if (mv.namespace !== undefined && typeof mv.namespace !== 'string') throw invalidRBAC();
			return {
				kind: asSubjectKind(mv.kind),
				name: mv.name,
				namespace: mv.namespace as string | undefined,
				reason: mv.reason as RBACMatchReason
			};
		});

		if (!Array.isArray(b.rules)) throw invalidRBAC();
		const rules: RBACExplorerRule[] = b.rules.map((r) => {
			if (!r || typeof r !== 'object') throw invalidRBAC();
			const rule = r as Record<string, unknown>;
			if (typeof rule.hasWildcard !== 'boolean') throw invalidRBAC();
			return {
				verbs: asStringArray(rule.verbs),
				apiGroups: asStringArray(rule.apiGroups),
				resources: asStringArray(rule.resources),
				subresources: asStringArray(rule.subresources),
				resourceNames: asStringArray(rule.resourceNames),
				nonResourceURLs: asStringArray(rule.nonResourceURLs),
				hasWildcard: rule.hasWildcard
			};
		});

		return {
			name: b.name,
			kind: b.kind,
			scope: b.scope,
			namespace: b.namespace as string | undefined,
			roleKind: b.roleKind,
			roleName: b.roleName,
			matchedVia,
			resolved: b.resolved,
			resolutionStatus: b.resolutionStatus as RBACResolutionStatus,
			hasWildcard: b.hasWildcard,
			ignoredNonResourceRules: b.ignoredNonResourceRules as number | undefined,
			rules
		};
	});

	return {
		namespace: expectedNamespace,
		asOf: data.asOf,
		subject,
		bindings,
		sources,
		truncated: data.truncated,
		hasWildcard: data.hasWildcard,
		skippedRoleRefs: data.skippedRoleRefs,
		disclaimers: asStringArray(data.disclaimers)
	};
}

export async function getRBACExplorer(
	clusterId: string,
	params: RBACExplorerParams,
	signal: AbortSignal
): Promise<RBACExplorerSnapshot> {
	const search = new URLSearchParams({
		namespace: params.namespace,
		kind: params.kind,
		name: params.name
	});
	if (params.kind === 'ServiceAccount' && params.subjectNamespace) {
		search.set('subjectNamespace', params.subjectNamespace);
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/rbac-explorer?${search}`,
		{ signal }
	);
	return validateRBACExplorerSnapshot(raw, params.namespace);
}

export function rbacExplorerErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения RBAC.',
				'Insufficient Kubernetes permissions to read RBAC.'
			);
		}
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(
				loc,
				'Kubernetes не подтвердил подключение.',
				'Kubernetes did not authenticate the connection.'
			);
		}
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(
				loc,
				'Проверьте namespace, тип субъекта, точное имя и subjectNamespace.',
				'Check namespace, subject kind, exact name, and subjectNamespace.'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Кластер не найден.', 'Cluster not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Запрос RBAC превысил лимит размера или частоты.',
				'RBAC explorer request exceeded size or rate limits.'
			);
		}
		if (error.code === 'INVALID_RBAC_EXPLORER') {
			return tr(
				loc,
				'Сервер вернул некорректные данные RBAC.',
				'The server returned invalid RBAC data.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Данные RBAC сейчас недоступны.', 'RBAC data is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить правила RBAC.', 'Failed to load RBAC rules.');
}

function ruleMatchesQuery(rule: RBACExplorerRule, q: string): boolean {
	return (
		rule.verbs.some((v) => v.toLowerCase().includes(q)) ||
		rule.apiGroups.some((g) => (g === '' ? 'core' : g).toLowerCase().includes(q)) ||
		rule.resources.some((r) => r.toLowerCase().includes(q)) ||
		rule.subresources.some((s) => s.toLowerCase().includes(q)) ||
		rule.resourceNames.some((n) => n.toLowerCase().includes(q)) ||
		rule.nonResourceURLs.some((u) => u.toLowerCase().includes(q))
	);
}

export function filterRBACBindings(
	bindings: readonly RBACExplorerBinding[],
	filter: RBACExplorerFilter
): RBACExplorerBinding[] {
	const q = filter.query.trim().toLowerCase();
	return bindings.filter((b) => {
		if (filter.scope !== 'all' && b.scope !== filter.scope) return false;
		if (filter.wildcardsOnly && !b.hasWildcard) return false;
		if (filter.unresolvedOnly && b.resolved) return false;
		if (filter.subresourcesOnly && !b.rules.some((r) => r.subresources.length > 0)) return false;
		if (!q) return true;
		if (
			b.name.toLowerCase().includes(q) ||
			b.kind.toLowerCase().includes(q) ||
			b.roleKind.toLowerCase().includes(q) ||
			b.roleName.toLowerCase().includes(q) ||
			b.matchedVia.some(
				(m) =>
					m.name.toLowerCase().includes(q) ||
					m.reason.toLowerCase().includes(q) ||
					m.kind.toLowerCase().includes(q)
			)
		) {
			return true;
		}
		return b.rules.some((r) => ruleMatchesQuery(r, q));
	});
}

export function rbacSourceLabel(key: keyof RBACExplorerSources): string {
	switch (key) {
		case 'roleBindings':
			return 'RoleBinding';
		case 'clusterRoleBindings':
			return 'ClusterRoleBinding';
		case 'roles':
			return 'Role';
		case 'clusterRoles':
			return 'ClusterRole';
	}
}

export function rbacSourceStatusText(status: RBACSourceStatus, loc: AppLocale): string {
	switch (status) {
		case 'ok':
			return tr(loc, 'загружено', 'loaded');
		case 'forbidden':
			return tr(loc, 'нет прав (403)', 'forbidden (403)');
		case 'unavailable':
			return tr(loc, 'недоступно', 'unavailable');
		case 'limit':
			return tr(loc, 'достигнут лимит', 'limit reached');
		case 'skipped':
			return tr(loc, 'не запрашивалось', 'skipped');
	}
}

export function rbacMatchReasonLabel(reason: RBACMatchReason, loc: AppLocale): string {
	switch (reason) {
		case 'direct':
			return tr(loc, 'прямое совпадение', 'direct');
		case 'user-alias':
			return tr(loc, 'алиас User', 'User alias');
		case 'sa-alias':
			return tr(loc, 'алиас SA', 'SA alias');
		case 'builtin-group':
			return tr(loc, 'встроенная группа SA', 'built-in SA group');
	}
}

export function rbacResolutionLabel(status: RBACResolutionStatus, loc: AppLocale): string {
	switch (status) {
		case 'resolved':
			return tr(loc, 'роль найдена', 'role found');
		case 'missing':
			return tr(loc, 'роль не найдена', 'role missing');
		case 'forbidden':
			return tr(loc, 'нет прав на чтение роли (403)', 'role read forbidden (403)');
		case 'unavailable':
			return tr(loc, 'роль недоступна', 'role unavailable');
		case 'limit':
			return tr(loc, 'превышен лимит', 'limit reached');
	}
}

export function rbacDisclaimerText(code: string, loc: AppLocale): string {
	switch (code) {
		case 'local-projection':
			return tr(
				loc,
				'Nodus сопоставляет привязки и роли локально. Решение о доступе принимает API-сервер.',
				'Nodus matches bindings to roles locally. The API server decides access.'
			);
		case 'no-access-review':
			return tr(
				loc,
				'SelfSubjectAccessReview / SubjectAccessReview не выполняются.',
				'SelfSubjectAccessReview / SubjectAccessReview are not performed.'
			);
		case 'no-impersonation':
			return tr(
				loc,
				'Имперсонация пользователей и групп не используется.',
				'User or group impersonation is not used.'
			);
		case 'no-arbitrary-groups':
			return tr(
				loc,
				'Учитываются только явные субъекты, алиас SA↔User и встроенные группы SA. Внешние группы (OIDC/X.509/webhook) не выводятся.',
				'Only exact subjects, SA↔User aliases, and built-in SA groups are matched. Arbitrary/external groups (OIDC/X.509/webhook) are not inferred.'
			);
		case 'api-server-aggregation':
			return tr(
				loc,
				'Для агрегированных ClusterRole показаны правила, которые уже вернул API-сервер.',
				'Aggregated ClusterRoles show the rules returned by the API server.'
			);
		case 'cross-namespace-subject':
			return tr(
				loc,
				'subjectNamespace отличается от целевого namespace: показаны RoleBinding целевого namespace (если явно ссылаются на этот SA) и ClusterRoleBinding.',
				'subjectNamespace differs from target namespace: showing target namespace RoleBindings (only if explicitly referencing this SA) and ClusterRoleBindings.'
			);
		case 'user-sa-alias':
			return tr(
				loc,
				'Имя User соответствует формату алиаса ServiceAccount — также учтены прямые ссылки на SA и встроенные группы SA.',
				'User name matches a ServiceAccount alias — direct SA subjects and built-in SA groups are also included.'
			);
		case 'partial-sources':
			return tr(
				loc,
				'Не все источники RBAC доступны — отсутствие привязки здесь не означает отсутствие прав.',
				'Not all RBAC sources were readable — missing bindings do not mean access is denied.'
			);
		case 'truncated':
			return tr(
				loc,
				'Результат усечён из-за лимита — часть привязок или правил может быть не показана.',
				'Result was truncated due to limits — some bindings or rules may be omitted.'
			);
		case 'missing-role':
			return tr(
				loc,
				'Одна или несколько привязок ссылаются на отсутствующую роль — их правила неизвестны.',
				'One or more bindings reference a missing role — their rules are unknown.'
			);
		case 'skipped-role-refs':
			return tr(
				loc,
				'Обнаружены привязки с некорректным roleRef — они пропущены.',
				'Some matching bindings had unsupported or malformed roleRef values and were skipped.'
			);
		default:
			return code;
	}
}

export function rbacFormatRuleValues(items: readonly string[]): string {
	return items.length === 0 ? '—' : items.join(', ');
}

export function rbacFormatApiGroups(apiGroups: readonly string[]): string {
	if (apiGroups.length === 0) return '—';
	return apiGroups.map((g) => (g === '' ? 'core ("")' : g)).join(', ');
}
