import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import OverviewTab from '../lib/components/inspector/OverviewTab.svelte';

let app: Record<string, any> | undefined;
let target: HTMLDivElement;
afterEach(async () => { if (app) await unmount(app); app = undefined; target?.remove(); });

describe('Overview typed reference links', () => {
	it('links known GVK owners and the node, but never guesses unsupported owner routes', () => {
		target = document.createElement('div');
		document.body.append(target);
		app = mount(OverviewTab, { target, props: {
			clusterId: 'cluster/one', kind: 'pods', resource: {
				apiVersion: 'v1', kind: 'Pod', metadata: {
					name: 'pod', namespace: 'test ns', ownerReferences: [
						{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'owner/name', uid: 'owner-uid' },
						{ apiVersion: 'unknown/v1', kind: 'ReplicaSet', name: 'unsupported-version', uid: 'unknown-uid' }
					]
				}, spec: { nodeName: 'worker 1' }
			}
		} });
		flushSync();
		const hrefs = [...target.querySelectorAll('a')].map(a => a.getAttribute('href'));
		expect(hrefs).toContain('/c/cluster%2Fone/resources/nodes/_cluster/worker%201');
		expect(hrefs).toContain('/c/cluster%2Fone/resources/replicasets/test%20ns/owner%2Fname');
		expect(hrefs.some(h => h?.includes('unsupported-version'))).toBe(false);
		expect(target.textContent).toContain('unsupported-version');
	});
});

// Telemetry lifecycle is covered separately; this suite makes no network calls.
vi.mock(import('../lib/api/telemetry'), async original => ({
	...await original(),
	getMetrics: vi.fn().mockResolvedValue({ timestamp: '2026-11-20T12:00:00Z', window: '30s', usage: {}, partial: true })
}));
