import { describe, it, expect } from 'vitest';
import {
	ALL_RESOURCE_KINDS,
	RESOURCE_GROUPS,
	getSchema,
	isValidResourceKind,
	calculatePodReady,
	calculatePodRestarts,
	calculatePodStatus,
	formatAge
} from '../lib/resources/schemaRegistry';
import type { RawResource, ResourceKind } from '../lib/api/types';

describe('Resource Schemas & 17 Kinds Registry', () => {
	it('should contain exactly 17 canonical resource kinds', () => {
		expect(ALL_RESOURCE_KINDS.length).toBe(17);

		const expectedKinds: ResourceKind[] = [
			'nodes',
			'namespaces',
			'persistentvolumes',
			'pods',
			'events',
			'services',
			'configmaps',
			'secrets',
			'persistentvolumeclaims',
			'deployments',
			'replicasets',
			'statefulsets',
			'daemonsets',
			'jobs',
			'cronjobs',
			'ingresses',
			'networkpolicies'
		];

		for (const k of expectedKinds) {
			expect(ALL_RESOURCE_KINDS).toContain(k);
			expect(isValidResourceKind(k)).toBe(true);
		}

		expect(isValidResourceKind('unknown')).toBe(false);
		expect(isValidResourceKind('pvcs')).toBe(false);
	});

	it('should correctly configure Cluster vs Namespaced scopes', () => {
		const clusterScoped: ResourceKind[] = ['nodes', 'namespaces', 'persistentvolumes'];
		for (const k of clusterScoped) {
			const s = getSchema(k);
			expect(s.scope).toBe('Cluster');
		}

		const namespacedKinds = ALL_RESOURCE_KINDS.filter((k) => !clusterScoped.includes(k));
		expect(namespacedKinds.length).toBe(14);
		for (const k of namespacedKinds) {
			const s = getSchema(k);
			expect(s.scope).toBe('Namespaced');
		}
	});

	it('should organise 17 resources into 5 sidebar navigation groups without duplicates', () => {
		expect(RESOURCE_GROUPS.length).toBe(5);

		const groupKinds = RESOURCE_GROUPS.flatMap((g) => g.kinds);
		expect(groupKinds.length).toBe(17);

		const uniqueSet = new Set(groupKinds);
		expect(uniqueSet.size).toBe(17);
	});

	it('should calculate Pod ready count and restarts strictly from containerStatuses', () => {
		const samplePod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'app-pod', namespace: 'default' },
			spec: {
				containers: [{ name: 'c1' }, { name: 'c2' }]
			},
			status: {
				phase: 'Running',
				containerStatuses: [
					{ name: 'c1', ready: true, restartCount: 0 },
					{ name: 'c2', ready: false, restartCount: 4 }
				]
			}
		};

		expect(calculatePodReady(samplePod)).toBe('1/2');
		// Must show 4
		expect(calculatePodRestarts(samplePod)).toBe(4);
	});

	it('should preserve 0 as 0 and not hide or falsify counters', () => {
		// Pod with 0 restarts
		const podZeroRestarts: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'zero-restarts' },
			spec: { containers: [{ name: 'c' }] },
			status: {
				phase: 'Running',
				containerStatuses: [{ name: 'c', ready: true, restartCount: 0 }]
			}
		};
		expect(calculatePodRestarts(podZeroRestarts)).toBe(0);

		// ConfigMap with 0 data keys
		const cmEmpty: RawResource = {
			apiVersion: 'v1',
			kind: 'ConfigMap',
			metadata: { name: 'empty-cm' },
			// @ts-ignore
			data: {}
		};
		const cmSchema = getSchema('configmaps');
		const dataCol = cmSchema.columns.find((c) => c.id === 'data');
		expect(dataCol?.accessor(cmEmpty)).toBe(0);

		// Secret with 0 data keys
		const secretEmpty: RawResource = {
			apiVersion: 'v1',
			kind: 'Secret',
			metadata: { name: 'empty-secret' },
			// @ts-ignore
			dataKeys: [],
			redacted: true
		};
		const secretSchema = getSchema('secrets');
		const secretDataCol = secretSchema.columns.find((c) => c.id === 'data');
		expect(secretDataCol?.accessor(secretEmpty)).toBe(0);
	});

	it('should detect container error reasons like CrashLoopBackOff from status', () => {
		const crashingPod: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'crash-pod' },
			status: {
				phase: 'Running',
				containerStatuses: [
					{
						name: 'c1',
						ready: false,
						state: {
							waiting: {
								reason: 'CrashLoopBackOff',
								message: 'Back-off 5m0s restarting failed container'
							}
						}
					}
				]
			}
		};

		const statusInfo = calculatePodStatus(crashingPod);
		expect(statusInfo.status).toBe('CrashLoopBackOff');
		expect(statusInfo.statusClass).toBe('status-error');
	});

	it('should derive last restart and reason from containerStatuses or return —', () => {
		// Pod with no restarts
		const podNoRestart: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'no-restarts' },
			spec: { containers: [{ name: 'c1' }] },
			status: {
				phase: 'Running',
				containerStatuses: [{ name: 'c1', ready: true, restartCount: 0 }]
			}
		};
		const podSchema = getSchema('pods');
		const lastRestartCol = podSchema.columns.find((c) => c.id === 'lastRestart');
		const reasonCol = podSchema.columns.find((c) => c.id === 'reason');

		expect(lastRestartCol).toBeDefined();
		expect(reasonCol).toBeDefined();

		expect(lastRestartCol?.accessor(podNoRestart)).toBe('—');
		expect(reasonCol?.accessor(podNoRestart)).toBe('—');

		// Pod with previous termination and waiting crashloop
		const tenMinAgo = new Date(Date.now() - 10 * 60 * 1000).toISOString();
		const podCrashed: RawResource = {
			apiVersion: 'v1',
			kind: 'Pod',
			metadata: { name: 'crashed-pod' },
			spec: { containers: [{ name: 'api' }, { name: 'db' }] },
			status: {
				phase: 'Running',
				containerStatuses: [
					{
						name: 'api',
						ready: false,
						restartCount: 3,
						lastState: {
							terminated: { finishedAt: tenMinAgo, reason: 'OOMKilled', exitCode: 137 }
						},
						state: {
							waiting: { reason: 'CrashLoopBackOff', message: 'restarting' }
						}
					},
					{
						name: 'db',
						ready: true,
						restartCount: 0
					}
				]
			}
		};

		expect(lastRestartCol?.accessor(podCrashed)).toBe('10m');
		expect(reasonCol?.accessor(podCrashed)).toBe('CrashLoopBackOff');

		// Check pod summary calculation with restarts and errors
		const summary = podSchema.getSummary([podNoRestart, podCrashed]);
		expect(summary.text).toContain('1 running');
		expect(summary.text).toContain('3 restarts');
		expect(summary.attention).toBe('1 with errors');
	});

	it('should format age human-readably from timestamp', () => {
		expect(formatAge(undefined)).toBe('—');
		expect(formatAge('invalid-date')).toBe('—');

		const fiveMinAgo = new Date(Date.now() - 5 * 60 * 1000).toISOString();
		expect(formatAge(fiveMinAgo)).toBe('5m');

		const twoHoursAgo = new Date(Date.now() - 2 * 3600 * 1000).toISOString();
		expect(formatAge(twoHoursAgo)).toBe('2h');

		const threeDaysAgo = new Date(Date.now() - 3 * 86400 * 1000).toISOString();
		expect(formatAge(threeDaysAgo)).toBe('3d');
	});

	it('right-aligns Ready and related count columns and structures summary exceptions without duplicating total count', () => {
		expect(getSchema('pods').columns.find((c) => c.id === 'ready')?.align).toBe('right');
		expect(getSchema('deployments').columns.find((c) => c.id === 'ready')?.align).toBe('right');
		expect(getSchema('statefulsets').columns.find((c) => c.id === 'ready')?.align).toBe('right');
		expect(getSchema('jobs').columns.find((c) => c.id === 'completions')?.align).toBe('right');
		expect(getSchema('jobs').columns.find((c) => c.id === 'duration')?.align).toBe('right');
		expect(getSchema('cronjobs').columns.find((c) => c.id === 'lastSchedule')?.align).toBe('right');

		const depSummary = getSchema('deployments').getSummary([
			{ apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: 'a' }, spec: { replicas: 2 }, status: { readyReplicas: 0 } },
			{ apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: 'b' }, spec: { replicas: 1 }, status: { readyReplicas: 1 } }
		]);
		expect(depSummary).toEqual({ text: '1 ready', attention: '1 not ready', attentionTone: 'warn' });

		const nodeSummary = getSchema('nodes').getSummary([
			{ apiVersion: 'v1', kind: 'Node', metadata: { name: 'n1' }, status: { conditions: [{ type: 'Ready', status: 'True' }] } },
			{ apiVersion: 'v1', kind: 'Node', metadata: { name: 'n2' }, status: { conditions: [{ type: 'Ready', status: 'False' }] } }
		]);
		expect(nodeSummary).toEqual({ text: '1 ready', attention: '1 not ready' });

		expect(getSchema('services').getSummary([{ apiVersion: 'v1', kind: 'Service', metadata: { name: 'svc' } }])).toEqual({ text: '' });

		const eventSummary = getSchema('events').getSummary([
			{ apiVersion: 'v1', kind: 'Event', metadata: { name: 'e1' }, type: 'Normal' } as any,
			{ apiVersion: 'v1', kind: 'Event', metadata: { name: 'e2' }, type: 'Warning' } as any,
			{ apiVersion: 'v1', kind: 'Event', metadata: { name: 'e3' }, type: 'Custom' } as any,
			{ apiVersion: 'v1', kind: 'Event', metadata: { name: 'e4' } } as any
		]);
		expect(eventSummary).toEqual({ text: '1 normal', attention: '1 warnings', attentionTone: 'warn' });
	});
});
