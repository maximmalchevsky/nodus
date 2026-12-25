import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type YamlCheckStatus = 'available' | 'missing' | 'unknown';

export interface YamlCheckResult {
	apiVersion: string;
	kind: string;
	status: YamlCheckStatus;
	alternatives: string[];
}

export const MAX_YAML_CHECK_BYTES = 256 * 1024;

const STATUSES: readonly YamlCheckStatus[] = ['available', 'missing', 'unknown'];

function invalidYamlCheck(message = 'Invalid YAML check response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_YAML_CHECK', message);
}

export function validateYamlCheckResult(raw: unknown): YamlCheckResult {
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
		throw invalidYamlCheck();
	}
	const data = raw as Record<string, unknown>;
	if (typeof data.apiVersion !== 'string' || typeof data.kind !== 'string') {
		throw invalidYamlCheck('apiVersion and kind must be strings');
	}
	if (typeof data.status !== 'string' || !STATUSES.includes(data.status as YamlCheckStatus)) {
		throw invalidYamlCheck('invalid check status');
	}
	if (!Array.isArray(data.alternatives)) {
		throw invalidYamlCheck('alternatives must be an array');
	}
	for (const alt of data.alternatives) {
		if (typeof alt !== 'string') throw invalidYamlCheck('alternatives must be strings');
	}
	return {
		apiVersion: data.apiVersion,
		kind: data.kind,
		status: data.status as YamlCheckStatus,
		alternatives: data.alternatives as string[]
	};
}

export async function checkManifestYaml(
	clusterId: string,
	yaml: string,
	signal: AbortSignal
): Promise<YamlCheckResult> {
	if (!clusterId.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const bytes = new TextEncoder().encode(yaml).length;
	if (bytes === 0 || !yaml.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'YAML manifest is required');
	}
	if (bytes > MAX_YAML_CHECK_BYTES) {
		throw new ApiClientError(400, 'YAML_TOO_LARGE', 'YAML exceeds 256 KiB limit');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/yaml-check`,
		{
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ yaml }),
			signal
		},
		true
	);
	return validateYamlCheckResult(raw);
}

export function yamlCheckErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'YAML_TOO_LARGE') {
			return tr(loc, 'Размер манифеста превышает 256 КиБ.', 'Manifest exceeds the 256 KiB limit.');
		}
		if (error.status === 400 || error.code === 'INVALID_REQUEST') {
			return tr(
				loc,
				'Укажите один корректный YAML-документ с полями apiVersion и kind (до 256 КиБ).',
				'Provide a single valid YAML document containing apiVersion and kind (up to 256 KiB).'
			);
		}
		if (error.status === 401 || error.code === 'UNAUTHORIZED') {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.status === 403 || error.code === 'FORBIDDEN') {
			return tr(loc, 'Недостаточно прав для чтения discovery API.', 'Insufficient permissions to read API discovery.');
		}
		if (error.status === 404 || error.code === 'NOT_FOUND') {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.code === 'INVALID_YAML_CHECK') {
			return tr(loc, 'Сервер вернул некорректный результат проверки.', 'Server returned an invalid check result.');
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Проверка API сейчас недоступна.', 'API discovery check is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось проверить apiVersion и kind.', 'Failed to check apiVersion and kind.');
}
