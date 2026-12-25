import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type ClusterEnvironment = '' | 'development' | 'staging' | 'production';

export interface ClusterProtection {
	environment: ClusterEnvironment;
	protected: boolean;
}

const ENVIRONMENTS: readonly ClusterEnvironment[] = ['', 'development', 'staging', 'production'];

function invalidProtection(message = 'Invalid cluster protection response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_PROTECTION', message);
}

export function validateClusterProtection(raw: unknown): ClusterProtection {
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
		throw invalidProtection();
	}
	const data = raw as Record<string, unknown>;
	if (typeof data.environment !== 'string' || !ENVIRONMENTS.includes(data.environment as ClusterEnvironment)) {
		throw invalidProtection('Invalid cluster environment');
	}
	if (typeof data.protected !== 'boolean') {
		throw invalidProtection('Invalid cluster protection flag');
	}
	return {
		environment: data.environment as ClusterEnvironment,
		protected: data.protected
	};
}

export async function getClusterProtection(
	clusterId: string,
	signal?: AbortSignal
): Promise<ClusterProtection> {
	if (!clusterId.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/protection`,
		signal ? { signal } : undefined
	);
	return validateClusterProtection(raw);
}

export async function updateClusterProtection(
	clusterId: string,
	next: ClusterProtection
): Promise<ClusterProtection> {
	if (!clusterId.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const validated = validateClusterProtection(next);
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/protection`,
		{
			method: 'PUT',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify(validated)
		},
		true
	);
	return validateClusterProtection(raw);
}

export function isClusterProtectedError(error: unknown): boolean {
	return (
		error instanceof ApiClientError &&
		error.status === 403 &&
		error.code === 'CLUSTER_PROTECTED'
	);
}

export function clusterEnvironmentLabel(env: ClusterEnvironment, loc: AppLocale): string {
	switch (env) {
		case 'production':
			return tr(loc, 'Production', 'Production');
		case 'staging':
			return tr(loc, 'Staging', 'Staging');
		case 'development':
			return tr(loc, 'Development', 'Development');
		default:
			return tr(loc, 'Не указана', 'Unset');
	}
}

export function protectionErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (isClusterProtectedError(error)) {
		return tr(
			loc,
			'Кластер защищён от изменений. Отключите защиту в параметрах подключения.',
			'This cluster is protected against changes. Unlock it in connection settings.'
		);
	}
	if (error instanceof ApiClientError) {
		if (error.status === 403) {
			return tr(loc, 'Изменение защиты запрещено (403).', 'Protection update forbidden (403).');
		}
		if (error.status === 400) {
			return tr(loc, 'Некорректное значение среды или защиты.', 'Invalid environment or protection setting.');
		}
		if (error.status === 404) {
			return tr(loc, 'Подключение не найдено.', 'Connection not found.');
		}
	}
	return tr(loc, 'Не удалось обновить защиту кластера.', 'Failed to update cluster protection.');
}
