import {
	Server,
	Folder,
	Bell,
	Box,
	Layers,
	Copy,
	Database,
	Cpu,
	FileText,
	Clock,
	Network,
	Globe,
	Shield,
	FileCode,
	Lock,
	HardDrive,
	Disc,
	BookOpen,
	Activity,
	GitBranch
} from '@lucide/svelte';
import type { ResourceKind } from '../api/types';

export const RESOURCE_ICON_MAP: Record<ResourceKind, any> = {
	nodes: Server,
	namespaces: Folder,
	events: Bell,
	pods: Box,
	deployments: Layers,
	replicasets: Copy,
	statefulsets: Database,
	daemonsets: Cpu,
	jobs: FileText,
	cronjobs: Clock,
	services: Network,
	ingresses: Globe,
	networkpolicies: Shield,
	configmaps: FileCode,
	secrets: Lock,
	persistentvolumeclaims: HardDrive,
	persistentvolumes: Disc
};

export function iconForNav(iconKey?: string, resourceKind?: ResourceKind): any {
	if (resourceKind && RESOURCE_ICON_MAP[resourceKind]) {
		return RESOURCE_ICON_MAP[resourceKind];
	}
	switch (iconKey) {
		case 'overview':
			return Activity;
		case 'topology':
			return GitBranch;
		case 'api':
			return BookOpen;
		case 'certificates':
			return Lock;
		case 'port-forward':
			return Network;
		default:
			if (iconKey && (iconKey as ResourceKind) in RESOURCE_ICON_MAP) {
				return RESOURCE_ICON_MAP[iconKey as ResourceKind];
			}
			return FileCode;
	}
}
