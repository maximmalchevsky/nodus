import { describe, expect, it } from 'vitest';
import type { RawResource } from '../lib/api/types';
import { summarizePodOverview } from '../lib/resources/podDiagnostics';

function pod(containerStatus: Record<string, unknown>, phase = 'Running'): RawResource {
	return {
		apiVersion: 'v1', kind: 'Pod', metadata: { name: 'worker', namespace: 'apps' },
		spec: { containers: [{ name: 'api', resources: { limits: { memory: '256Mi' } } }] },
		status: { phase, containerStatuses: [{ name: 'api', ...containerStatus }] }
	};
}

describe('Pod diagnosis guidance', () => {
	it('shows the termination ahead of Failed and uses the configured memory limit only for an explicit OOM', () => {
		const stopped = (reason: string) => pod({ state: { terminated: { exitCode: 137, reason } } }, 'Failed');
		const unknown = summarizePodOverview(stopped('Error'), 'en').observations[0];
		expect(unknown.title).toBe('api: Error · exit 137');
		expect(unknown.nextStep).toContain('137');
		expect(unknown.nextStep).not.toMatch(/OOM|memory|256Mi/i);
		const oom = summarizePodOverview(stopped('OOMKilled'), 'ru').observations[0];
		expect(oom.title).toContain('OOMKilled');
		expect(oom.nextStep).toContain('лимитом контейнера 256Mi');
	});

	it('uses the preceding termination for a crash loop without relabelling a recovered container', () => {
		const lastState = { terminated: { exitCode: 137, reason: 'OOMKilled' } };
		const crash = pod({ state: { waiting: { reason: 'CrashLoopBackOff' } }, lastState });
		const primary = summarizePodOverview(crash, 'en').observations[0];
		expect(primary.title).toBe('api: CrashLoopBackOff');
		expect(primary.nextStep).toContain('256Mi');
		const recovered = pod({ ready: true, state: { running: {} }, lastState });
		const summary = summarizePodOverview(recovered, 'en');
		expect(summary.healthKind).toBe('healthy');
		expect(summary.observations.every(o => !o.nextStep)).toBe(true);
		expect(summary.observations.some(o => o.title.includes('last termination'))).toBe(true);
	});

	it('distinguishes an image pull failure from a previous OOM and preserves registry evidence', () => {
		const p = pod({
			state: { waiting: { reason: 'ErrImagePull', message: 'manifest unknown' } },
			lastState: { terminated: { exitCode: 137, reason: 'OOMKilled' } }
		}, 'Pending');
		const primary = summarizePodOverview(p, 'en').observations[0];
		expect(primary.message).toBe('manifest unknown');
		expect(primary.nextStep).toContain('imagePullSecrets');
		expect(primary.nextStep).not.toContain('256Mi');
	});

	it('asks for probe evidence only for an unready container with a configured check', () => {
		const p = pod({ ready: false, state: { running: {} } });
		expect(summarizePodOverview(p, 'en').observations[0].nextStep).not.toContain('readinessProbe');
		p.spec = { containers: [{ name: 'api', readinessProbe: { exec: { command: ['private-check'] } } }] };
		const primary = summarizePodOverview(p, 'en').observations[0];
		expect(primary.title).toBe('api: NotReady');
		expect(primary.nextStep).toContain('Unhealthy');
		expect(primary.nextStep).not.toContain('private-check');
		expect(primary.message).not.toContain('probe');
	});

	it('keeps waiting and failing init containers distinct', () => {
		const p = pod({ state: { waiting: { reason: 'PodInitializing' } } }, 'Pending');
		p.spec = { ...p.spec, initContainers: [{ name: 'setup' }] };
		p.status = { ...p.status, initContainerStatuses: [{ name: 'setup', state: { running: {} } }] };
		const active = summarizePodOverview(p, 'en').observations[0];
		expect(active.severity).toBe('warning');
		expect(active.nextStep).toContain('logs of setup');
		p.status = { ...p.status, initContainerStatuses: [{ name: 'setup', state: { terminated: { exitCode: 2 } } }] };
		const primary = summarizePodOverview(p, 'en').observations[0];
		expect(primary.container).toBe('setup');
		expect(primary.nextStep).toContain('init container logs');
	});

	it('surfaces scheduler evidence only when PodScheduled explicitly reports Unschedulable', () => {
		const p = pod({}, 'Pending');
		expect(summarizePodOverview(p, 'en').observations[0].nextStep).toBeUndefined();
		p.status = {
			phase: 'Pending',
			conditions: [{ type: 'PodScheduled', status: 'False', reason: 'Unschedulable', message: 'Insufficient cpu' }]
		};
		const primary = summarizePodOverview(p, 'en').observations[0];
		expect(primary.message).toContain('Insufficient cpu');
		expect(primary.nextStep).toContain('FailedScheduling');
	});
});
