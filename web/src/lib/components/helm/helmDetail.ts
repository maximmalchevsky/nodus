import { ApiClientError } from '../../api/client';
import { helmPath, type HelmRelease } from '../../api/helm';
import { tr, type AppLocale } from '../../i18n';

export type HelmSection = 'values' | 'manifest';
export type HelmDetailTab = HelmSection | 'diff';
export type HelmStatusClass = 'status-running' | 'status-error' | 'status-warn' | 'status-muted';

export const HELM_REVEAL_TTL_MS = 30_000;
export const HELM_MAX_DIFF_DISPLAY_LINES = 600;

export function backToHelmListHref(
	clusterId: string,
	releaseNamespace: string,
	queryNs?: string | null
): string {
	const base = helmPath(clusterId);
	const rawQuery = queryNs?.trim() ?? '';
	if (rawQuery && rawQuery !== '_cluster') {
		return `${base}?ns=${encodeURIComponent(rawQuery)}`;
	}
	const fallbackNs = releaseNamespace.trim();
	if (fallbackNs && fallbackNs !== '*' && fallbackNs !== '_cluster') {
		return `${base}?ns=${encodeURIComponent(fallbackNs)}`;
	}
	return base;
}

export function sortHelmHistoryLatestFirst(items: readonly HelmRelease[]): HelmRelease[] {
	return [...items].sort((a, b) => b.revision - a.revision);
}

export function pickSelectedRevision(
	items: readonly HelmRelease[],
	previousRevision: number | null,
	preferLatest: boolean
): number | null {
	if (items.length === 0) return null;
	if (!preferLatest && previousRevision !== null) {
		if (items.some((item) => item.revision === previousRevision)) {
			return previousRevision;
		}
	}
	return items[0].revision;
}

export function helmStatusClass(status: string): HelmStatusClass {
	const normalized = status.trim().toLowerCase();
	if (normalized === 'deployed') return 'status-running';
	if (normalized === 'failed') return 'status-error';
	if (normalized.startsWith('pending') || normalized === 'uninstalling') return 'status-warn';
	return 'status-muted';
}

export function isHelmCurrentActionable(release: HelmRelease | null | undefined): boolean {
	if (!release) return false;
	const normalized = release.status.trim().toLowerCase();
	return normalized === 'deployed' || normalized === 'failed';
}

export function isHelmRollbackTarget(
	release: HelmRelease | null | undefined,
	current: HelmRelease | null | undefined
): boolean {
	if (!release || !current) return false;
	if (release.revision >= current.revision) return false;
	if (release.namespace !== current.namespace || release.name !== current.name) return false;
	const normalized = release.status.trim().toLowerCase();
	return normalized === 'deployed' || normalized === 'superseded';
}

export function canRollbackHelm(
	actions: boolean,
	current: HelmRelease | null | undefined,
	target: HelmRelease | null | undefined
): boolean {
	return actions && isHelmCurrentActionable(current) && isHelmRollbackTarget(target, current);
}

export function canUninstallHelm(
	actions: boolean,
	current: HelmRelease | null | undefined
): boolean {
	return actions && isHelmCurrentActionable(current);
}

export function canUpgradeHelm(
	actions: boolean,
	current: HelmRelease | null | undefined
): boolean {
	return actions && isHelmCurrentActionable(current);
}

export function pickDiffRevisions(
	items: readonly HelmRelease[],
	prevFrom: number | null,
	prevTo: number | null,
	preferDefault: boolean
): { from: number | null; to: number | null } {
	if (items.length < 2) {
		return { from: null, to: null };
	}
	const has = (rev: number | null) =>
		rev !== null && items.some((item) => item.revision === rev);
	if (!preferDefault && has(prevFrom) && has(prevTo) && prevFrom !== prevTo) {
		return { from: prevFrom, to: prevTo };
	}
	return { from: items[1].revision, to: items[0].revision };
}

export function helmDiffScopeKey(
	clusterId: string,
	fromRelease: HelmRelease,
	toRelease: HelmRelease,
	section: HelmSection
): string {
	return JSON.stringify([
		clusterId,
		'diff',
		section,
		fromRelease.namespace,
		fromRelease.name,
		fromRelease.revision,
		fromRelease.uid,
		fromRelease.resourceVersion,
		toRelease.namespace,
		toRelease.name,
		toRelease.revision,
		toRelease.uid,
		toRelease.resourceVersion
	]);
}

export function formatHelmChart(release: Pick<HelmRelease, 'chart' | 'chartVersion'>): string {
	const chart = release.chart.trim();
	const version = release.chartVersion.trim();
	if (!chart && !version) return '—';
	if (!version) return chart;
	if (!chart) return version;
	return `${chart}-${version}`;
}

export function formatHelmUpdated(updated: string | undefined, loc: AppLocale): string {
	if (!updated) return '—';
	const parsed = Date.parse(updated);
	if (!Number.isFinite(parsed)) return '—';
	try {
		return new Intl.DateTimeFormat(loc === 'en' ? 'en-US' : 'ru-RU', {
			dateStyle: 'short',
			timeStyle: 'short'
		}).format(new Date(parsed));
	} catch {
		return updated;
	}
}

export function isValidTimestamp(value: string | undefined): boolean {
	return Boolean(value && Number.isFinite(Date.parse(value)));
}

export function helmRevealScopeKey(
	clusterId: string,
	release: HelmRelease,
	section: HelmSection
): string {
	return JSON.stringify([
		clusterId,
		release.namespace,
		release.name,
		release.revision,
		release.uid,
		release.resourceVersion,
		section
	]);
}

export function helmErrorMessage(
	error: unknown,
	loc: AppLocale,
	context: 'history' | 'reveal'
): string {
	if (error instanceof ApiClientError) {
		if (error.status === 401) {
			return tr(
				loc,
				'Kubernetes не подтвердил подключение.',
				'Kubernetes did not authenticate the connection.'
			);
		}
		if (error.status === 403) {
			return context === 'reveal'
				? tr(
						loc,
						'Недостаточно прав для раскрытия данных релиза.',
						'Insufficient permissions to reveal release data.'
					)
				: tr(
						loc,
						'Недостаточно прав для чтения истории Helm-релиза.',
						'Insufficient permissions to read Helm release history.'
					);
		}
		if (error.status === 404) {
			return context === 'reveal'
				? tr(
						loc,
						'Ревизия релиза не найдена. Обновите историю.',
						'Release revision was not found. Refresh history.'
					)
				: tr(
						loc,
						'Helm-релиз не найден в указанном namespace.',
						'Helm release was not found in this namespace.'
					);
		}
		if (error.status === 409) {
			return tr(
				loc,
				'Ревизия релиза изменилась. Обновите историю и повторите попытку.',
				'Release revision changed. Refresh history and try again.'
			);
		}
		if (context === 'reveal') {
			return tr(loc, 'Не удалось раскрыть данные релиза.', 'Failed to reveal release data.');
		}
		if (error.message) {
			return error.message;
		}
	}
	if (context !== 'reveal' && error instanceof Error && error.message) {
		return error.message;
	}
	return context === 'reveal'
		? tr(loc, 'Не удалось раскрыть данные релиза.', 'Failed to reveal release data.')
		: tr(loc, 'Не удалось загрузить историю Helm-релиза.', 'Failed to load Helm release history.');
}
