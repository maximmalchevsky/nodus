import {
	STORAGE_SOURCE_KEYS,
	type StorageBinding,
	type StorageClaim,
	type StorageConsumer,
	type StorageEvidence,
	type StorageSource,
	type StorageSources
} from '../api/storage';
import { tr, type AppLocale } from '../i18n';

export type StorageQuickFilter = 'all' | 'attention' | 'verified' | 'waiting' | 'unknown';
export type StorageTone = 'running' | 'warn' | 'error' | 'muted';

const MOUNT_WARNING_RE = /^(FailedMount|FailedAttachVolume)$/;

export function storageClaimKey(claim: StorageClaim): string {
	return `${claim.namespace}\0${claim.name}`;
}

export function hasProvisioningFailure(claim: StorageClaim): boolean {
	return claim.phase !== 'Bound' && claim.events.some((ev) => ev.reason === 'ProvisioningFailed');
}

export function isClaimAttention(claim: StorageClaim): boolean {
	return (
		claim.phase === 'Lost' ||
		claim.binding === 'mismatch' ||
		claim.binding === 'missing' ||
		hasProvisioningFailure(claim)
	);
}

export function isNormalWffc(claim: StorageClaim): boolean {
	return claim.phase === 'Pending' && claim.waitingForConsumer && !hasProvisioningFailure(claim);
}

export function podMountWarnings(consumer: StorageConsumer): StorageEvidence[] {
	return consumer.events.filter((ev) => MOUNT_WARNING_RE.test(ev.reason));
}

export function hasAnyPodMountWarning(claim: StorageClaim): boolean {
	return claim.consumers.some((c) => podMountWarnings(c).length > 0);
}

export function claimSortRank(claim: StorageClaim): number {
	if (claim.phase === 'Lost' || claim.binding === 'mismatch' || claim.binding === 'missing') return 0;
	if (hasProvisioningFailure(claim)) return 1;
	if (claim.binding === 'unverified' || claim.binding === 'unknown') return 2;
	if (claim.phase === 'Pending') return 3;
	return 4;
}

export function filterStorageClaims(
	claims: readonly StorageClaim[],
	query: string,
	filter: StorageQuickFilter
): StorageClaim[] {
	const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
	const out = claims.filter((claim) => {
		if (filter === 'attention' && !isClaimAttention(claim)) return false;
		if (filter === 'verified' && claim.binding !== 'verified') return false;
		if (filter === 'waiting' && !isNormalWffc(claim)) return false;
		if (filter === 'unknown' && claim.binding !== 'unknown' && claim.binding !== 'unverified') {
			return false;
		}
		if (tokens.length === 0) return true;
		const parts: string[] = [
			claim.namespace,
			claim.name,
			claim.phase,
			claim.binding,
			claim.storageClassName,
			claim.storageClass?.provisioner || '',
			claim.volumeName
		];
		for (const c of claim.consumers) {
			parts.push(c.name, c.nodeName, c.phase);
			for (const ev of c.events) parts.push(ev.reason);
		}
		for (const ev of claim.events) parts.push(ev.reason);
		if (claim.volume) {
			for (const ev of claim.volume.events) parts.push(ev.reason);
		}
		const haystack = parts.filter(Boolean).join(' ').toLowerCase();
		return tokens.every((tok) => haystack.includes(tok));
	});

	return out.sort((a, b) => {
		const rank = claimSortRank(a) - claimSortRank(b);
		if (rank !== 0) return rank;
		const ns = a.namespace.localeCompare(b.namespace);
		if (ns !== 0) return ns;
		return a.name.localeCompare(b.name);
	});
}

export function degradedStorageSources(
	sources: StorageSources
): Array<{ key: keyof StorageSources; status: StorageSource }> {
	const out: Array<{ key: keyof StorageSources; status: StorageSource }> = [];
	for (const key of STORAGE_SOURCE_KEYS) {
		if (sources[key] !== 'ok') {
			out.push({ key, status: sources[key] });
		}
	}
	return out;
}

export function bindingLabel(binding: StorageBinding, loc: AppLocale): string {
	switch (binding) {
		case 'verified':
			return tr(loc, 'Подтверждена', 'Verified');
		case 'unverified':
			return tr(loc, 'Не подтверждена', 'Unverified');
		case 'mismatch':
			return tr(loc, 'Несовпадение', 'Mismatch');
		case 'missing':
			return tr(loc, 'PV не найден', 'PV missing');
		case 'unbound':
			return tr(loc, 'Не привязан', 'Unbound');
		case 'unknown':
			return tr(loc, 'Неизвестно', 'Unknown');
	}
}

export function bindingTone(binding: StorageBinding): StorageTone {
	switch (binding) {
		case 'verified':
			return 'running';
		case 'mismatch':
		case 'missing':
			return 'error';
		case 'unverified':
		case 'unknown':
			return 'warn';
		case 'unbound':
			return 'muted';
	}
}

export function storageSourceKeyLabel(key: keyof StorageSources, loc: AppLocale): string {
	switch (key) {
		case 'pvcs':
			return 'PVCs';
		case 'pvs':
			return 'PVs';
		case 'storageClasses':
			return 'StorageClasses';
		case 'pods':
			return 'Pods';
		case 'events':
			return tr(loc, 'События', 'Events');
	}
}

export function storageSourceStatusLabel(status: StorageSource, loc: AppLocale): string {
	switch (status) {
		case 'forbidden':
			return tr(loc, 'нет прав', 'forbidden');
		case 'unavailable':
			return tr(loc, 'недоступно', 'unavailable');
		case 'limit':
			return tr(loc, 'лимит', 'limit');
		case 'ok':
			return 'ok';
	}
}

export function formatStorageTimestamp(ms: number, loc: AppLocale): string {
	if (!Number.isFinite(ms) || ms <= 0) {
		return tr(loc, 'время неизвестно', 'time unknown');
	}
	try {
		return new Date(ms).toLocaleString(loc === 'en' ? 'en-US' : 'ru-RU', {
			month: '2-digit',
			day: '2-digit',
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit',
			hour12: false
		});
	} catch {
		return tr(loc, 'время неизвестно', 'time unknown');
	}
}

export function pvcHref(clusterId: string, claim: StorageClaim): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/persistentvolumeclaims/${encodeURIComponent(claim.namespace)}/${encodeURIComponent(claim.name)}`;
}

export function pvHref(clusterId: string, volumeName: string): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/persistentvolumes/_cluster/${encodeURIComponent(volumeName)}`;
}

export function podHref(clusterId: string, namespace: string, podName: string): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(namespace)}/${encodeURIComponent(podName)}`;
}

export function nodeHref(clusterId: string, nodeName: string): string {
	return `/c/${encodeURIComponent(clusterId)}/resources/nodes/_cluster/${encodeURIComponent(nodeName)}`;
}
