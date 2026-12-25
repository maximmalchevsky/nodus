import type { BuilderRule } from './rbacBuilder';

export const RULE_VERBS = ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] as const;

// Scope belongs to a group/resource pair. A CRD named "nodes" may be namespaced.
export const RULE_CATALOG = [
	{
		apiGroup: '',
		resources: [
			'pods', 'pods/log', 'pods/exec', 'pods/attach', 'pods/portforward', 'pods/eviction',
			'services', 'endpoints', 'events', 'configmaps', 'secrets', 'serviceaccounts',
			'persistentvolumeclaims', 'resourcequotas', 'limitranges', 'replicationcontrollers'
		],
		cluster: ['nodes', 'namespaces', 'persistentvolumes', 'componentstatuses']
	},
	{
		apiGroup: 'apps',
		resources: [
			'deployments', 'deployments/scale', 'replicasets', 'replicasets/scale',
			'statefulsets', 'statefulsets/scale', 'daemonsets', 'controllerrevisions'
		]
	},
	{ apiGroup: 'batch', resources: ['jobs', 'cronjobs'] },
	{ apiGroup: 'autoscaling', resources: ['horizontalpodautoscalers'] },
	{ apiGroup: 'policy', resources: ['poddisruptionbudgets'] },
	{ apiGroup: 'discovery.k8s.io', resources: ['endpointslices'] },
	{
		apiGroup: 'networking.k8s.io',
		resources: ['ingresses', 'networkpolicies'],
		cluster: ['ingressclasses', 'ipaddresses', 'servicecidrs']
	},
	{
		apiGroup: 'rbac.authorization.k8s.io',
		resources: ['roles', 'rolebindings'],
		cluster: ['clusterroles', 'clusterrolebindings']
	},
	{
		apiGroup: 'storage.k8s.io',
		resources: ['csistoragecapacities'],
		cluster: ['storageclasses', 'csidrivers', 'csinodes', 'volumeattachments', 'volumeattributesclasses']
	},
	{ apiGroup: 'apiextensions.k8s.io', resources: [], cluster: ['customresourcedefinitions'] },
	{ apiGroup: 'scheduling.k8s.io', resources: [], cluster: ['priorityclasses'] },
	{ apiGroup: 'node.k8s.io', resources: [], cluster: ['runtimeclasses'] },
	{ apiGroup: 'apiregistration.k8s.io', resources: [], cluster: ['apiservices'] },
	{
		apiGroup: 'admissionregistration.k8s.io',
		resources: [],
		cluster: ['validatingwebhookconfigurations', 'mutatingwebhookconfigurations', 'validatingadmissionpolicies', 'validatingadmissionpolicybindings']
	},
	{ apiGroup: 'certificates.k8s.io', resources: [], cluster: ['certificatesigningrequests'] },
	{ apiGroup: 'metrics.k8s.io', resources: ['pods'], cluster: ['nodes'] }
];

export function isClusterResource(apiGroup: string, resource: string): boolean {
	const catalog = RULE_CATALOG.find((group) => group.apiGroup === apiGroup);
	return catalog?.cluster?.includes(resource.split('/')[0]) ?? false;
}

export function ruleVerbs(apiGroup: string, resource: string): readonly string[] {
	if (apiGroup === '') {
		switch (resource) {
			case 'pods/log': return ['get'];
			case 'pods/exec':
			case 'pods/attach':
			case 'pods/portforward': return ['get', 'create'];
			case 'pods/eviction':
			case 'pods/binding':
			case 'serviceaccounts/token': return ['create'];
			case 'componentstatuses': return ['get', 'list'];
		}
	}
	if (apiGroup === 'metrics.k8s.io') return ['get', 'list'];
	if (resource.endsWith('/scale') || resource.endsWith('/status')) return ['get', 'update', 'patch'];
	return RULE_VERBS;
}

export const RULE_PRESETS: Record<'logs' | 'apps' | 'scale', BuilderRule[]> = {
	logs: [
		{ apiGroup: '', resource: 'pods', verbs: ['get', 'list'], resourceNames: [] },
		{ apiGroup: '', resource: 'pods/log', verbs: ['get'], resourceNames: [] }
	],
	apps: ['deployments', 'replicasets', 'statefulsets', 'daemonsets'].map((resource) => ({
		apiGroup: 'apps', resource, verbs: ['get', 'list', 'watch'], resourceNames: []
	})),
	scale: [
		{ apiGroup: 'apps', resource: 'deployments/scale', verbs: ['get', 'update'], resourceNames: [] }
	]
};
