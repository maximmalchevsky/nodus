import { ApiClientError } from '../api/client';
import type { APIErrorSource } from '../api/types';
import { tr, type AppLocale } from '../i18n';

export interface ForbiddenContext {
	verb: string;
	resource: string;
	subresource?: string;
	namespace?: string;
}

export interface ForbiddenExplanation {
	title: string;
	message: string;
	source?: APIErrorSource;
	showRetry: boolean;
}

function formatResourceTarget(ctx: ForbiddenContext): string {
	return ctx.subresource ? `${ctx.resource}/${ctx.subresource}` : ctx.resource;
}

function formatScopeLabel(ctx: ForbiddenContext, loc: AppLocale): string {
	const ns = ctx.namespace?.trim() || '';
	if (!ns || ns === '_cluster') {
		return tr(loc, 'на уровне кластера', 'at cluster scope');
	}
	if (ns === '*') {
		return tr(loc, 'во всех namespace (*)', 'across all namespaces (*)');
	}
	return tr(loc, `в namespace «${ns}»`, `in namespace "${ns}"`);
}

function verbHint(ctx: ForbiddenContext, loc: AppLocale): string {
	const ns = ctx.namespace?.trim() || '';
	if (ctx.verb === 'list' && ns === '*') {
		return tr(
			loc,
			'Выберите конкретный доступный namespace вручную или проверьте права RBAC на list на уровне кластера.',
			'Select an accessible namespace manually or check cluster-scoped RBAC permission for list.'
		);
	}
	if (ctx.verb === 'list') {
		return tr(
			loc,
			'Проверьте RoleBinding/ClusterRoleBinding с правом list для указанного ресурса.',
			'Check the RoleBinding/ClusterRoleBinding granting list for this resource.'
		);
	}
	if (ctx.verb === 'get') {
		return tr(
			loc,
			'Проверьте RoleBinding/ClusterRoleBinding с правом get для указанного ресурса.',
			'Check the RoleBinding/ClusterRoleBinding granting get for this resource.'
		);
	}
	return tr(
		loc,
		`Проверьте RoleBinding/ClusterRoleBinding с правом ${ctx.verb} для указанного ресурса.`,
		`Check the RoleBinding/ClusterRoleBinding granting ${ctx.verb} for this resource.`
	);
}

export function shouldOfferRetryOnForbidden(err: unknown): boolean {
	if (!(err instanceof ApiClientError)) return true;
	if (err.source === 'session' || err.source === 'nodus') return false;
	return true;
}

export function explainForbiddenError(
	err: unknown,
	ctx: ForbiddenContext,
	loc: AppLocale
): ForbiddenExplanation {
	const apiErr = err instanceof ApiClientError ? err : null;
	const source = apiErr?.source;
	const target = formatResourceTarget(ctx);
	const scope = formatScopeLabel(ctx, loc);

	if (source === 'kubernetes') {
		return {
			title: tr(loc, '403 · Недостаточно прав Kubernetes', '403 · Kubernetes RBAC denied'),
			message: tr(
				loc,
				`Kubernetes отклонил запрос ${ctx.verb} для ${target} ${scope}. ${verbHint(ctx, loc)} Nodus не изменяет права доступа.`,
				`Kubernetes denied ${ctx.verb} for ${target} ${scope}. ${verbHint(ctx, loc)} Nodus does not modify permissions.`
			),
			source,
			showRetry: true
		};
	}

	if (source === 'session') {
		return {
			title: tr(loc, '403 · Ошибка проверки сессии', '403 · Session verification failed'),
			message: tr(
				loc,
				'Проверка сессии браузера или CSRF-токена не прошла. Это не ошибка прав Kubernetes — обновите страницу, чтобы получить новую сессию.',
				'Browser session or CSRF verification failed. This is not a Kubernetes RBAC error — reload the page to start a fresh session.'
			),
			source,
			showRetry: false
		};
	}

	if (source === 'nodus') {
		if (apiErr?.code === 'CLUSTER_PROTECTED') {
			return {
				title: tr(loc, '403 · Кластер защищён', '403 · Cluster protected'),
				message: tr(
					loc,
					'Локальная защита Nodus заблокировала запрос к этому кластеру. Изменить режим защиты можно в настройках подключения.',
					'Nodus local protection blocked this request for the cluster. You can change the protection setting in connection settings.'
				),
				source,
				showRetry: false
			};
		}
		return {
			title: tr(loc, '403 · Отклонено защитой Nodus', '403 · Blocked by Nodus guard'),
			message: tr(
				loc,
				'Локальная проверка Origin/Host или политика Nodus отклонила запрос. Это не ошибка прав Kubernetes — проверьте адрес браузера и настройки Nodus.',
				'Nodus local Origin/Host check or policy guard rejected this request. This is not a Kubernetes RBAC error — verify the browser URL and Nodus settings.'
			),
			source,
			showRetry: false
		};
	}

	return {
		title: tr(loc, '403 · Доступ запрещён', '403 · Access denied'),
		message: tr(
			loc,
			`Причину ответа 403 для ${ctx.verb} ${target} ${scope} не удалось определить автоматически. Это может быть ограничение RBAC в Kubernetes, сбой сессии/CSRF или локальная политика Nodus. Nodus не изменяет права доступа.`,
			`The cause of the 403 response for ${ctx.verb} ${target} ${scope} could not be determined automatically. It may be Kubernetes RBAC, a session/CSRF check, or a local Nodus policy guard. Nodus does not modify permissions.`
		),
		source: undefined,
		showRetry: true
	};
}
