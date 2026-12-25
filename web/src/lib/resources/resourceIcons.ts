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
	Package,
	GitPullRequest,
	HardDrive,
	Disc,
	BookOpen,
	Activity,
	AlertTriangle,
	Bookmark,
	CalendarClock,
	Gauge,
	GitBranch,
	HeartPulse,
	LayoutGrid,
	Link2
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
		case 'fleet':
			return LayoutGrid;
		case 'capacity':
			return Cpu;
		case 'budget':
			return Gauge;
		case 'usage':
			return Link2;
		case 'schedules':
			return CalendarClock;
		case 'hpa':
			return Activity;
		case 'yaml-check':
			return FileCode;
		case 'resilience':
			return Shield;
		case 'maintenance':
			return Server;
		case 'policy-trace':
			return Network;
		case 'saved-view':
			return Bookmark;
		case 'health':
			return HeartPulse;
		case 'incidents':
			return AlertTriangle;
		case 'storage':
			return HardDrive;
		case 'access':
			return Shield;
		case 'api':
			return BookOpen;
		case 'gitops': return GitPullRequest;
		case 'helm': return Package;
		case 'certificates':
			return Lock;
		case 'audit':
			return Clock;
		case 'port-forward':
			return Network;
		default:
			if (iconKey && (iconKey as ResourceKind) in RESOURCE_ICON_MAP) {
				return RESOURCE_ICON_MAP[iconKey as ResourceKind];
			}
			return FileCode;
	}
}
