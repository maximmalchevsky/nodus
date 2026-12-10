import { describe, expect, it } from 'vitest';
import { currentLogAvailability, diagnosePod, eventContainer, previousLogAvailability, summarizePodOverview } from '../lib/resources/podDiagnostics';
import type { RawResource } from '../lib/api/types';

export function diagnosticPod(): RawResource {
	return { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'test', namespace: 'apps', uid: 'pod-uid' }, spec: { containers: [{ name: 'api' }], initContainers: [{ name: 'setup' }] }, status: { phase: 'Running', containerStatuses: [{ name: 'api', ready: true, state: { running: {} } }], initContainerStatuses: [{ name: 'setup', state: { terminated: { exitCode: 0, reason: 'Completed' } } }] } };
}
const rendered = (pod: RawResource) => JSON.stringify(diagnosePod(pod));
describe('factual Pod observations', () => {
	it('does not report a healthy running or completed Pod as an error', () => {
		const p = diagnosticPod();
		expect(diagnosePod(p).every(o => o.severity === 'info')).toBe(true);
		p.status = { phase: 'Succeeded', conditions: [{ type: 'Ready', status: 'False' }, { type: 'DisruptionTarget', status: 'False' }], containerStatuses: [{ name: 'api', state: { terminated: { exitCode: 0, reason: 'Completed' } } }], initContainerStatuses: [{ name: 'setup', state: { terminated: { exitCode: 0 } } }] };
		expect(diagnosePod(p).every(o => o.severity === 'info')).toBe(true);
	});
	it('keeps Pending and explicit Unschedulable evidence separate', () => {
		const p = diagnosticPod(); p.status = { phase: 'Pending', conditions: [{ type: 'PodScheduled', status: 'False', reason: 'Unschedulable', message: 'No eligible nodes' }] };
		expect(rendered(p)).toContain('Unschedulable'); expect(rendered(p)).toContain('No eligible nodes');
		expect(rendered(p)).toContain('status.conditions[type=PodScheduled]');
	});
	it('preserves Unknown and missing reasons without diagnosing a custom False condition', () => {
		const p = diagnosticPod(); p.status = { phase: 'Running', conditions: [{ type: 'Ready', status: 'Unknown' }, { type: 'Custom', status: 'False' }, { type: 'DisruptionTarget', status: 'False' }] };
		expect(rendered(p)).toContain('Ready: Unknown'); expect(rendered(p)).toContain('Причина не указана');
		expect(rendered(p)).not.toContain('Custom'); expect(rendered(p)).not.toContain('DisruptionTarget');
	});
	it.each(['CrashLoopBackOff', 'ImagePullBackOff', 'ErrImagePull'])('keeps the exact waiting reason %s and message', reason => {
		const p = diagnosticPod(); p.status = { phase: 'Running', containerStatuses: [{ name: 'api', state: { waiting: { reason, message: 'literal upstream evidence' } } }] };
		expect(rendered(p)).toContain(reason); expect(rendered(p)).toContain('literal upstream evidence');
		expect(currentLogAvailability(p, 'api').available).toBe(false);
	});
	it('does not infer OOMKilled from exit137 and labels lastState separately', () => {
		const p = diagnosticPod(); p.status = { phase: 'Running', containerStatuses: [{ name: 'api', state: { running: {} }, lastState: { terminated: { exitCode: 137, reason: 'Error' } } }] };
		expect(rendered(p)).toContain('последнее завершение'); expect(rendered(p)).not.toContain('OOMKilled');
		p.status = { containerStatuses: [{ name: 'api', state: { terminated: { exitCode: 137, reason: 'OOMKilled' } } }] };
		expect(rendered(p)).toContain('OOMKilled');
	});
	it('does not substitute missing exit code or status with success', () => {
		const p = diagnosticPod(); p.status = { containerStatuses: [{ name: 'api', state: { terminated: { reason: 'Error' } } }] };
		expect(rendered(p)).toContain('exit не указан');
		p.status = undefined; expect(rendered(p)).toContain('состояние не сообщено');
		expect(currentLogAvailability(p, 'api').available).toBe(false);
	});
	it('does not infer probe failure from a configured probe', () => {
		const p = diagnosticPod(); p.spec = { containers: [{ name: 'api', readinessProbe: { httpGet: { path: '/ready', port: 80 } } }] };
		expect(rendered(p)).not.toContain('probe');
	});
	it('allows current logs of running/terminated init in a Pending Pod, not a waiting regular container', () => {
		const p = diagnosticPod(); p.status = { phase: 'Pending', containerStatuses: [{ name: 'api', state: { waiting: { reason: 'PodInitializing' } } }], initContainerStatuses: [{ name: 'setup', state: { running: {} } }] };
		expect(currentLogAvailability(p, 'setup').available).toBe(true);
		expect(currentLogAvailability(p, 'api').available).toBe(false);
		expect(currentLogAvailability(p, 'missing').available).toBe(false);
	});
	it('uses only exact fieldPath and Pod identity for event container links', () => {
		const p = diagnosticPod();
		const e: RawResource = { apiVersion: 'v1', kind: 'Event', metadata: { name: 'e' }, involvedObject: { kind: 'Pod', name: 'test', namespace: 'apps', uid: 'pod-uid', fieldPath: 'spec.initContainers{setup}' } };
		expect(eventContainer(p, e)).toBe('setup');
		(e.involvedObject as any).uid = 'old'; expect(eventContainer(p, e)).toBeUndefined();
		(e.involvedObject as any).uid = 'pod-uid';
		for (const path of ['spec.containers{setup}', 'api', 'spec.containers{unknown}', 'spec.containers{api}suffix', '']) {
			(e.involvedObject as any).fieldPath = path; expect(eventContainer(p, e)).toBeUndefined();
		}
	});
	it('distinguishes healthy, completed, missing data, and previous log evidence', () => {
		const healthy = diagnosticPod();
		expect(summarizePodOverview(healthy).healthKind).toBe('healthy');
		expect(summarizePodOverview(healthy).hasRestarts).toBe(false);
		expect(previousLogAvailability(healthy, 'api').available).toBe(false);

		const completed = diagnosticPod();
		completed.status = { phase: 'Succeeded', conditions: [{ type: 'Ready', status: 'False' }], containerStatuses: [{ name: 'api', state: { terminated: { exitCode: 0, reason: 'Completed' } } }], initContainerStatuses: [{ name: 'setup', state: { terminated: { exitCode: 0 } } }] };
		expect(summarizePodOverview(completed).healthKind).toBe('completed');

		const missing = diagnosticPod();
		missing.status = undefined;
		const missingSummary = summarizePodOverview(missing);
		expect(missingSummary.healthKind).toBe('unknown');
		expect(missingSummary.phaseText).toBe('Не сообщено');
		expect(missingSummary.readyText).toBe('Не сообщено');

		const crashing = diagnosticPod();
		crashing.status = {
			phase: 'Running',
			conditions: [{ type: 'Ready', status: 'False' }],
			containerStatuses: [{
				name: 'api',
				ready: false,
				restartCount: 3,
				state: { waiting: { reason: 'CrashLoopBackOff', message: 'back-off 1m' } },
				lastState: { terminated: { exitCode: 1, reason: 'Error' } }
			}]
		};
		const crashSummary = summarizePodOverview(crashing);
		expect(crashSummary.healthKind).toBe('problem');
		expect(crashSummary.phaseText).toBe('Running');
		expect(crashSummary.readyText).toContain('0/1');
		expect(crashSummary.hasRestarts).toBe(true);
		expect(crashSummary.observations[0].title).toContain('CrashLoopBackOff');
		expect(previousLogAvailability(crashing, 'api')).toMatchObject({ available: true, reason: 'Error', exitCode: 1 });
	});
});
