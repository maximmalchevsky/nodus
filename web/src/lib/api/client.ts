import type {
	ClusterSummary,
	CommitImportRequest,
	ImportPreview,
	MountItem,
	RawResource,
	ResourceKind,
	ResourceListResponse,
	SessionResponse,
	Settings,
	APIErrorResponse,
	APIErrorCode,
	APIErrorSource,
	SecretRevealRequest,
	SecretRevealResponse
} from './types';

function parseErrorSource(raw: unknown): APIErrorSource | undefined {
	if (raw === 'kubernetes' || raw === 'session' || raw === 'nodus') {
		return raw;
	}
	return undefined;
}

export class ApiClientError extends Error {
	status: number;
	code: APIErrorCode | string;
	requestId?: string;
	source?: APIErrorSource;

	constructor(status: number, code: string, message: string, requestId?: string, source?: APIErrorSource) {
		super(message);
		this.name = 'ApiClientError';
		this.status = status;
		this.code = code;
		this.requestId = requestId;
		this.source = source;
	}
}

let inMemoryCsrfToken: string | null = null;
let sessionPromise: Promise<string> | null = null;

export function getStoredCsrfToken(): string | null {
	return inMemoryCsrfToken;
}

export function setStoredCsrfToken(token: string | null): void {
	inMemoryCsrfToken = token;
}

export function invalidateSession(): void {
	inMemoryCsrfToken = null;
	sessionPromise = null;
}

export async function ensureSession(forceRefresh = false): Promise<string> {
	if (forceRefresh) {
		invalidateSession();
	}

	if (inMemoryCsrfToken) {
		return inMemoryCsrfToken;
	}

	if (!sessionPromise) {
		sessionPromise = (async () => {
			try {
				const res = await fetch('/api/v1/session', {
					method: 'GET',
					headers: { Accept: 'application/json' },
					cache: 'no-store'
				});
				if (!res.ok) {
					const err = await parseErrorResponse(res);
					throw err;
				}
				const data = (await res.json()) as SessionResponse;
				inMemoryCsrfToken = data.csrfToken;
				return inMemoryCsrfToken;
			} finally {
				sessionPromise = null;
			}
		})();
	}
	return sessionPromise;
}

async function parseErrorResponse(res: Response): Promise<ApiClientError> {
	let code = 'INTERNAL';
	let message = `HTTP ${res.status}: ${res.statusText}`;
	let requestId: string | undefined;
	let source: APIErrorSource | undefined;

	try {
		const text = await res.text();
		if (text) {
			const json = JSON.parse(text) as APIErrorResponse;
			if (json.error) {
				code = json.error.code || code;
				message = json.error.message || message;
				requestId = json.error.requestId;
				source = parseErrorSource(json.error.source);
			}
		}
	} catch {
		// Non-JSON or empty response
	}

	return new ApiClientError(res.status, code, message, requestId, source);
}

export async function request<T>(
	url: string,
	options: RequestInit = {},
	requiresCsrf = false,
	retried = false
): Promise<T> {
	const headers = new Headers(options.headers || {});
	headers.set('Accept', 'application/json');

	if (requiresCsrf) {
		const token = await ensureSession();
		headers.set('X-CSRF-Token', token);
	}

	const res = await fetch(url, {
		...options,
		headers,
		cache: 'no-store'
	});

	if (!res.ok) {
		const err = await parseErrorResponse(res);
		// Single retry only for expired session / auth failures, never for 403/FORBIDDEN or non-session sources.
		if (
			requiresCsrf &&
			!retried &&
			res.status !== 403 &&
			err.code !== 'FORBIDDEN' &&
			err.source !== 'kubernetes' &&
			err.source !== 'nodus' &&
			(res.status === 401 || err.code === 'UNAUTHORIZED' || err.code === 'INVALID_REQUEST')
		) {
			invalidateSession();
			await ensureSession(true);
			return request<T>(url, options, requiresCsrf, true);
		}
		throw err;
	}

	if (res.status === 204) {
		return undefined as unknown as T;
	}

	const contentType = res.headers.get('content-type') || '';
	if (contentType.includes('application/json')) {
		return (await res.json()) as T;
	}
	return (await res.text()) as unknown as T;
}

export const api = {
	async getSession(forceRefresh = false): Promise<string> {
		return ensureSession(forceRefresh);
	},

	invalidateSession(): void {
		invalidateSession();
	},

	async getHealth(): Promise<{ status: string }> {
		return request<{ status: string }>('/api/v1/health');
	},

	async getReady(): Promise<{ status: string }> {
		return request<{ status: string }>('/api/v1/ready');
	},

	async getSettings(): Promise<Settings> {
		return request<Settings>('/api/v1/settings');
	},

	async updateSettings(settings: Settings): Promise<Settings> {
		return request<Settings>(
			'/api/v1/settings',
			{
				method: 'PUT',
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify(settings)
			},
			true
		);
	},

	async getClusters(signal?: AbortSignal): Promise<ClusterSummary[]> {
		const res = await request<{ items: ClusterSummary[] }>(
			'/api/v1/clusters',
			signal ? { signal } : undefined
		);
		return res.items || [];
	},

	async getCluster(id: string): Promise<ClusterSummary> {
		const res = await request<{ cluster: ClusterSummary }>(`/api/v1/clusters/${encodeURIComponent(id)}`);
		return res.cluster;
	},

	async deleteCluster(id: string): Promise<void> {
		await request<void>(
			`/api/v1/clusters/${encodeURIComponent(id)}`,
			{ method: 'DELETE' },
			true
		);
	},

	async getMounts(): Promise<MountItem[]> {
		const res = await request<{ items: MountItem[] }>('/api/v1/mounts');
		return res.items || [];
	},

	async uploadKubeconfig(file: File | Blob): Promise<ImportPreview> {
		let token = await ensureSession();
		let res = await fetch('/api/v1/imports/upload', {
			method: 'POST',
			headers: {
				'Content-Type': 'application/yaml',
				'X-CSRF-Token': token,
				Accept: 'application/json'
			},
			body: file,
			cache: 'no-store'
		});

		if (!res.ok && res.status === 401) {
			invalidateSession();
			token = await ensureSession(true);
			res = await fetch('/api/v1/imports/upload', {
				method: 'POST',
				headers: {
					'Content-Type': 'application/yaml',
					'X-CSRF-Token': token,
					Accept: 'application/json'
				},
				body: file,
				cache: 'no-store'
			});
		}

		if (!res.ok) {
			throw await parseErrorResponse(res);
		}
		return (await res.json()) as ImportPreview;
	},

	async mountKubeconfig(mountId: string): Promise<ImportPreview> {
		return request<ImportPreview>(
			'/api/v1/imports/mount',
			{
				method: 'POST',
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify({ mountId })
			},
			true
		);
	},

	async commitImport(id: string, req: CommitImportRequest): Promise<ClusterSummary> {
		const res = await request<{ cluster: ClusterSummary }>(
			`/api/v1/imports/${encodeURIComponent(id)}/commit`,
			{
				method: 'POST',
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify(req)
			},
			true
		);
		return res.cluster;
	},

	async getResourcesPage(
		clusterId: string,
		resource: ResourceKind,
		namespace?: string,
		continueToken?: string,
		signal?: AbortSignal
	): Promise<ResourceListResponse> {
		const params = new URLSearchParams();
		if (namespace) {
			params.set('namespace', namespace);
		}
		if (continueToken) {
			params.set('continue', continueToken);
		}
		const qs = params.toString() ? `?${params.toString()}` : '';
		return request<ResourceListResponse>(
			`/api/v1/clusters/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(resource)}${qs}`,
			{ signal }
		);
	},

	async getAllResources(
		clusterId: string,
		resource: ResourceKind,
		namespace?: string,
		signal?: AbortSignal
	): Promise<{ items: RawResource[]; resourceVersion: string }> {
		const allItems: RawResource[] = [];
		let continueToken: string | undefined = undefined;
		let finalRv = '';

		do {
			if (signal?.aborted) {
				throw new DOMException('Aborted', 'AbortError');
			}
			const page: ResourceListResponse = await this.getResourcesPage(
				clusterId,
				resource,
				namespace,
				continueToken,
				signal
			);
			if (page.items) {
				allItems.push(...page.items);
			}
			finalRv = page.resourceVersion || finalRv;
			continueToken = page.continue && page.continue.trim() !== '' ? page.continue : undefined;
		} while (continueToken);

		return { items: allItems, resourceVersion: finalRv };
	},

	async getResource(
		clusterId: string,
		resource: ResourceKind,
		namespace: string,
		name: string,
		signal?: AbortSignal
	): Promise<RawResource> {
		const ns = namespace || '_cluster';
		const res = await request<{ item: RawResource }>(
			`/api/v1/clusters/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(resource)}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`,
			{ signal }
		);
		return res.item;
	},

	async getResourceYaml(
		clusterId: string,
		resource: ResourceKind,
		namespace: string,
		name: string,
		signal?: AbortSignal
	): Promise<string> {
		const ns = namespace || '_cluster';
		const headers = new Headers();
		headers.set('Accept', 'application/yaml, text/plain');
		const res = await fetch(
			`/api/v1/clusters/${encodeURIComponent(clusterId)}/resources/${encodeURIComponent(resource)}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/yaml`,
			{ signal, headers, cache: 'no-store' }
		);
		if (!res.ok) {
			throw await parseErrorResponse(res);
		}
		return res.text();
	},

	async revealSecret(
		clusterId: string,
		namespace: string,
		name: string,
		req: SecretRevealRequest,
		signal?: AbortSignal
	): Promise<SecretRevealResponse> {
		return request<SecretRevealResponse>(
			`/api/v1/clusters/${encodeURIComponent(clusterId)}/resources/secrets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/reveal`,
			{
				method: 'POST',
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify(req),
				signal
			},
			true
		);
	}
};
