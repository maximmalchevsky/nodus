import { afterEach, expect, it, vi } from 'vitest';
import { getStoredCsrfToken, invalidateSession, setStoredCsrfToken } from './client';
import {
	commitHelm,
	commitHelmChart,
	installIdentity,
	previewHelm,
	previewHelmChart,
	revealHelm
} from './helm';

const release = {
	namespace: 'apps', name: 'gateway', revision: 3, uid: 'uid', resourceVersion: 'rv',
	chart: 'sample', chartVersion: '1', appVersion: '1', status: 'deployed', updated: ''
};
const signal = new AbortController().signal;
const denied = () => Response.json({error: {code: 'FORBIDDEN'}}, {status: 403});
afterEach(() => {
	invalidateSession();
	vi.unstubAllGlobals();
});

it('does not disturb a session when preview has been cancelled', async () => {
	setStoredCsrfToken('active');
	const fetcher = vi.fn();
	vi.stubGlobal('fetch', fetcher);
	const abort = new AbortController();
	abort.abort();
	await expect(previewHelm('id', 'uninstall', release, null, abort.signal)).rejects.toMatchObject({name:'AbortError'});
	expect(getStoredCsrfToken()).toBe('active');
	expect(fetcher).not.toHaveBeenCalled();
});

it('retries a reveal only when the local session changed', async () => {
	setStoredCsrfToken('expired');
	const fetcher = vi.fn().mockResolvedValueOnce(denied())
		.mockResolvedValueOnce(Response.json({csrfToken: 'fresh'}))
		.mockResolvedValueOnce(Response.json({yaml: 'sample'}));
	vi.stubGlobal('fetch',fetcher);
	await expect(revealHelm('id', release, 'values', signal)).resolves.toEqual({yaml:'sample'});
	expect(fetcher).toHaveBeenCalledTimes(3);
	expect(fetcher.mock.calls[2][1].headers.get('X-CSRF-Token')).toBe('fresh');
});

it('does not retry a Kubernetes denial or a Helm commit', async () => {
	setStoredCsrfToken('active');
	const fetcher = vi.fn().mockResolvedValueOnce(denied())
		.mockResolvedValueOnce(Response.json({csrfToken:'active'}))
		.mockResolvedValueOnce(denied());
	vi.stubGlobal('fetch',fetcher);
	await expect(previewHelm('id','uninstall',release,null,signal)).rejects.toMatchObject({status:403});
	expect(fetcher).toHaveBeenCalledTimes(2);
	await expect(commitHelm('id','uninstall',release,null,'once','gateway',signal)).rejects.toMatchObject({status:403});
	expect(fetcher).toHaveBeenCalledTimes(3);
});

it('sends exact install and upgrade chart intent payloads without retrying commit', async () => {
	setStoredCsrfToken('active');
	const fetcher = vi.fn()
		.mockResolvedValueOnce(Response.json({previewId: 'pv-inst', expiresAt: '2026-12-23T20:00:00Z'}))
		.mockResolvedValueOnce(Response.json({accepted: true}))
		.mockResolvedValueOnce(denied())
		.mockResolvedValueOnce(denied())
		.mockResolvedValueOnce(Response.json({csrfToken: 'active'}));
	vi.stubGlobal('fetch', fetcher);

	const installId = installIdentity('apps', 'new-app');
	expect(installId).toEqual({namespace: 'apps', name: 'new-app', revision: 0, uid: '', resourceVersion: ''});
	const payload = {chartBase64: 'H4sI', valuesYaml: 'replicaCount: 2\n'};

	await expect(previewHelmChart('id', 'install', installId, payload, signal))
		.resolves.toEqual({previewId: 'pv-inst', expiresAt: '2026-12-23T20:00:00Z'});
	expect(fetcher.mock.calls[0][0]).toBe('/api/v1/clusters/id/resource-actions/helm/preview');
	expect(JSON.parse(String(fetcher.mock.calls[0][1].body))).toEqual({
		action: 'install',
		current: {namespace: 'apps', name: 'new-app', revision: 0, uid: '', resourceVersion: ''},
		target: null,
		chartBase64: 'H4sI',
		valuesYaml: 'replicaCount: 2\n'
	});

	await commitHelmChart('id', 'install', installId, payload, 'pv-inst', 'new-app', signal);
	expect(fetcher.mock.calls[1][0]).toBe('/api/v1/clusters/id/resource-actions/helm/commit');
	expect(JSON.parse(String(fetcher.mock.calls[1][1].body))).toEqual({
		intent: {
			action: 'install',
			current: {namespace: 'apps', name: 'new-app', revision: 0, uid: '', resourceVersion: ''},
			target: null,
			chartBase64: 'H4sI',
			valuesYaml: 'replicaCount: 2\n'
		},
		previewId: 'pv-inst',
		typedName: 'new-app',
		confirmed: true
	});

	// Upgrade sends exact current identity and never retries commit on 403.
	await expect(commitHelmChart('id', 'upgrade', release, payload, 'pv-upg', 'gateway', signal))
		.rejects.toMatchObject({status: 403});
	expect(fetcher).toHaveBeenCalledTimes(3);
	expect(JSON.parse(String(fetcher.mock.calls[2][1].body))).toEqual({
		intent: {
			action: 'upgrade',
			current: {namespace: 'apps', name: 'gateway', revision: 3, uid: 'uid', resourceVersion: 'rv'},
			target: null,
			chartBase64: 'H4sI',
			valuesYaml: 'replicaCount: 2\n'
		},
		previewId: 'pv-upg',
		typedName: 'gateway',
		confirmed: true
	});

	// Preview still checks session refresh once and stops if token unchanged.
	await expect(previewHelmChart('id', 'upgrade', release, payload, signal))
		.rejects.toMatchObject({status: 403});
	expect(fetcher).toHaveBeenCalledTimes(5);
});
