import { ApiClientError, ensureSession, getStoredCsrfToken, request } from './client';

export async function postAction<T>(url: string, payload: unknown, signal: AbortSignal, canRetry = true) {
	signal.throwIfAborted();
	const token = await ensureSession();
	const send = () => {
		signal.throwIfAborted();
		return request<T>(url, {
			method: 'POST', headers: {'Content-Type': 'application/json'}, signal, body: JSON.stringify(payload)
		}, true, true);
	};
	try {
		return await send();
	} catch (error) {
		// Local session expiry and Kubernetes RBAC both return 403. Retry a read
		// or a dry run once only if the local token changed. Never replay a commit.
		if (!canRetry || !(error instanceof ApiClientError) || ![401, 403].includes(error.status)) throw error;
		signal.throwIfAborted();
		const refreshed = await ensureSession(getStoredCsrfToken() === token);
		if (refreshed === token) throw error;
		return send();
	}
}
