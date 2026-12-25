import { ApiClientError, request } from './client';
import { isActionResource, type ActionResource } from './resourceActions';
import type { ResourceKind } from './types';
import { explainForbiddenError } from '../resources/forbiddenHelp';
import { tr, type AppLocale } from '../i18n';

export const DRAFT_MAX_BYTES = 128 * 1024;

export interface DraftCheckRequest {
	resource: ActionResource;
	namespace: string;
	name: string;
	yaml: string;
}

export interface DraftCheckResult {
	valid: true;
}

const utf8Encoder = new TextEncoder();

export function utf8ByteLength(text: string): number {
	return utf8Encoder.encode(text).length;
}

export function isDraftAllowedResource(kind?: ResourceKind | string): kind is ActionResource {
	if (!kind || kind === 'secrets') return false;
	return isActionResource(kind as ResourceKind);
}

export async function checkYamlDraft(
	clusterId: string,
	req: DraftCheckRequest,
	signal?: AbortSignal
): Promise<DraftCheckResult> {
	const cid = clusterId.trim();
	const ns = req.namespace.trim();
	const name = req.name.trim();
	if (!cid || !isDraftAllowedResource(req.resource) || !ns || ns === '*' || ns === '_cluster' || !name) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Invalid draft check target');
	}
	if (!req.yaml.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Draft YAML is empty');
	}
	if (utf8ByteLength(req.yaml) > DRAFT_MAX_BYTES) {
		throw new ApiClientError(413, 'LIMIT_EXCEEDED', 'Draft YAML exceeds 128 KiB limit');
	}

	const res = await request<{ valid?: unknown }>(
		`/api/v1/clusters/${encodeURIComponent(cid)}/draft-check`,
		{
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				resource: req.resource,
				namespace: ns,
				name,
				yaml: req.yaml
			}),
			signal
		},
		true,
		true
	);

	if (res?.valid !== true) {
		throw new ApiClientError(500, 'INTERNAL', 'Invalid draft check response');
	}
	return { valid: true };
}

export function formatDraftCheckError(err: unknown, namespace: string, loc: AppLocale): string {
	if (err instanceof ApiClientError) {
		if (err.status === 413 || err.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Черновик превышает лимит 128 КиБ и не был сохранён.',
				'Draft exceeds the 128 KiB limit and was not saved.'
			);
		}
		if (err.status === 403) {
			return explainForbiddenError(
				err,
				{ verb: 'create', resource: 'draft-check', namespace },
				loc
			).message;
		}
		if (err.status === 404) {
			return tr(loc, 'Кластер не найден.', 'Cluster not found.');
		}
		if (err.status === 400 || err.status === 415 || err.code === 'INVALID_REQUEST') {
			return tr(
				loc,
				'Черновик не прошёл локальную проверку цели. Проверьте, что указан один YAML-документ с совпадающими kind, namespace и именем и только допустимые поля редактирования.',
				'Draft failed local target validation. Verify it is a single YAML document matching kind, namespace, and name with allowed edit fields only.'
			);
		}
	}
	return tr(
		loc,
		'Не удалось проверить черновик. Черновик не был сохранён.',
		'Failed to validate draft. The draft was not saved.'
	);
}
