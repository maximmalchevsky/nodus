import { afterEach, describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { flushSync, mount, unmount } from 'svelte';
import Inspector from '../lib/components/inspector/Inspector.svelte';
import OverviewTab from '../lib/components/inspector/OverviewTab.svelte';
import type { RawResource } from '../lib/api/types';

vi.mock(import('../lib/api/telemetry'), async (original) => ({
	...(await original()),
	getMetrics: vi.fn().mockResolvedValue({
		timestamp: '2026-11-20T12:00:00Z',
		window: '30s',
		usage: {},
		partial: true
	})
}));

let app: Record<string, any> | undefined;
let target: HTMLDivElement;

afterEach(async () => {
	if (app) await unmount(app);
	app = undefined;
	target?.remove();
});

describe('Technical metadata labels without decorative boxes', () => {
	it('renders plain monospace k8s-tag metadata in Inspector and OverviewTab without pill fills or borders', () => {
		const css = readFileSync(resolve(process.cwd(), 'src/lib/styles/nodus.css'), 'utf8');
		const k8sTagBlock = css.match(/\.k8s-tag\s*\{([^}]*)\}/)?.[1] ?? '';
		expect(k8sTagBlock).toContain('background: transparent');
		expect(k8sTagBlock).toContain('border: 0');
		expect(k8sTagBlock).toContain('padding: 0');
		expect(k8sTagBlock).toContain('font-family: var(--font-mono)');
		expect(css).toContain('.label-tags-wrap .k8s-tag:not(:last-child)::after');
		expect(css).toContain('.badge-success');
		expect(css).toContain('.pause-pill');

		const pod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: {
				name: 'diag-crashloop',
				namespace: 'apps',
				uid: 'pod-uid-1',
				labels: { app: 'api', tier: 'backend' },
				annotations: { 'example.io/owner': 'platform', 'example.io/tier': 'core' },
				ownerReferences: [{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'api-rs', uid: 'rs-1' }]
			},
			spec: {
				containers: [{ name: 'api', image: 'example.invalid/api:v1' }],
				volumes: [{ name: 'cache', emptyDir: {} }]
			}
		};

		target = document.createElement('div');
		document.body.append(target);
		app = mount(Inspector, {
			target,
			props: { clusterId: 'c1', kind: 'pods', resource: pod }
		});
		flushSync();

		const nsTag = target.querySelector('.detail-sub-meta span.k8s-tag');
		expect(nsTag?.textContent?.trim()).toBe('apps');

		const ownerKind = target.querySelector('.owner-ref-item .k8s-tag.k8s-tag-muted');
		expect(ownerKind?.textContent?.trim()).toBe('ReplicaSet');

		const labelTags = target.querySelectorAll('.label-tags-wrap .k8s-tag');
		expect(labelTags).toHaveLength(4);
	});

	it('renders ConfigMap binaryData marker with muted k8s-tag', () => {
		const cm: RawResource = {
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: { name: 'cfg', namespace: 'apps', uid: 'cm-1' },
			binaryData: { 'blob.bin': 'AA==' }
		} as RawResource;

		target = document.createElement('div');
		document.body.append(target);
		app = mount(OverviewTab, {
			target,
			props: { clusterId: 'c1', kind: 'configmaps', resource: cm }
		});
		flushSync();

		const binaryMarker = target.querySelector('.k8s-tag.k8s-tag-muted');
		expect(binaryMarker?.textContent?.trim()).toBe('binaryData');
	});
});
