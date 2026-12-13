import { get } from 'svelte/store';
import type { RawResource, ResourceKind } from '../api/types';
import {
	formatCpu,
	formatMemory,
	formatPercent,
	metricsTargetKey,
	type ResourceMetricsItem
} from '../api/telemetry';
import { localeStore, tr, type AppLocale } from '../i18n';

export function parseK8sCpuCores(raw: unknown): number | null {
	if (typeof raw === 'number' && Number.isFinite(raw) && raw > 0) return raw;
	if (typeof raw !== 'string') return null;
	const s = raw.trim();
	if (!s) return null;
	if (s.endsWith('m')) {
		const n = Number(s.slice(0, -1));
		return Number.isFinite(n) && n > 0 ? n / 1000 : null;
	}
	if (s.endsWith('n')) {
		const n = Number(s.slice(0, -1));
		return Number.isFinite(n) && n > 0 ? n / 1_000_000_000 : null;
	}
	if (s.endsWith('u')) {
		const n = Number(s.slice(0, -1));
		return Number.isFinite(n) && n > 0 ? n / 1_000_000 : null;
	}
	const n = Number(s);
	return Number.isFinite(n) && n > 0 ? n : null;
}

const BIN_UNITS: Record<string, number> = {
	Ki: 1 / 1024,
	Mi: 1,
	Gi: 1024,
	Ti: 1024 * 1024,
	Pi: 1024 * 1024 * 1024
};

const DEC_UNITS: Record<string, number> = {
	k: 1000 / (1024 * 1024),
	M: (1000 * 1000) / (1024 * 1024),
	G: (1000 * 1000 * 1000) / (1024 * 1024),
	T: (1000 * 1000 * 1000 * 1000) / (1024 * 1024)
};

export function parseK8sMemoryMiB(raw: unknown): number | null {
	if (typeof raw === 'number' && Number.isFinite(raw) && raw > 0) return raw / (1024 * 1024);
	if (typeof raw !== 'string') return null;
	const s = raw.trim();
	if (!s) return null;
	const match = s.match(/^([0-9]+(?:\.[0-9]+)?)(Ki|Mi|Gi|Ti|Pi|k|M|G|T)?$/);
	if (!match) return null;
	const num = Number(match[1]);
	if (!Number.isFinite(num) || num <= 0) return null;
	const unit = match[2];
	if (!unit) return num / (1024 * 1024);
	if (BIN_UNITS[unit] !== undefined) return num * BIN_UNITS[unit];
	if (DEC_UNITS[unit] !== undefined) return num * DEC_UNITS[unit];
	return null;
}

/**
 * Mirrors internal/kube/resource_metrics.go identity guard:
 * rejects stale metrics cached before object recreation (UID mismatch or sample timestamp < creationTimestamp).
 */
export function isMetricsSampleValidForResource(
	item: RawResource,
	sample: ResourceMetricsItem
): boolean {
	if (!item?.metadata?.name || sample.name !== item.metadata.name) {
		return false;
	}
	if (sample.namespace !== undefined && (item.metadata.namespace || undefined) !== (sample.namespace || undefined)) {
		return false;
	}
	if (sample.uid && item.metadata.uid && sample.uid !== item.metadata.uid) {
		return false;
	}
	if (item.metadata.creationTimestamp) {
		const createdMs = Date.parse(item.metadata.creationTimestamp);
		const sampleMs = Date.parse(sample.timestamp);
		if (Number.isFinite(createdMs) && (!Number.isFinite(sampleMs) || sampleMs < createdMs)) {
			return false;
		}
	}
	return true;
}

export function hasMissingRegularContainerMetrics(
	pod: RawResource,
	sample: ResourceMetricsItem
): boolean {
	if (pod.kind !== 'Pod') return false;
	const containers = (pod.spec as Record<string, any> | undefined)?.containers;
	if (!Array.isArray(containers) || containers.length === 0) return false;
	if (!Array.isArray(sample.measuredContainers)) {
		return Boolean(sample.partial && !sample.usage.cpu && !sample.usage.memory);
	}
	const measured = new Set(sample.measuredContainers);
	return containers.some(
		(c: any) => typeof c?.name === 'string' && c.name.length > 0 && !measured.has(c.name)
	);
}

export function formatTableMetricCell(
	kind: ResourceKind,
	item: RawResource,
	metricsMap: Map<string, ResourceMetricsItem> | undefined,
	metric: 'cpu' | 'memory',
	loc: AppLocale = get(localeStore)
): { text: string; sortValue: number } {
	if (!metricsMap) return { text: '—', sortValue: -1 };
	const key = metricsTargetKey(kind === 'pods' ? item.metadata.namespace : undefined, item.metadata.name);
	const sample = metricsMap.get(key);
	if (!sample || !isMetricsSampleValidForResource(item, sample)) {
		return { text: '—', sortValue: -1 };
	}
	const incomplete = tr(loc, '— (неполн.)', '— (incomplete)');
	const missingRegular = kind === 'pods' && hasMissingRegularContainerMetrics(item, sample);
	if (missingRegular) {
		return { text: incomplete, sortValue: -1 };
	}
	const valueObj = metric === 'cpu' ? sample.usage.cpu : sample.usage.memory;
	if (!valueObj) {
		return { text: sample.partial ? incomplete : '—', sortValue: -1 };
	}

	const formatted = metric === 'cpu' ? formatCpu(valueObj) : formatMemory(valueObj);
	if (kind === 'nodes') {
		const alloc = (item.status as Record<string, any> | undefined)?.allocatable;
		const cap = metric === 'cpu' ? parseK8sCpuCores(alloc?.cpu) : parseK8sMemoryMiB(alloc?.memory);
		if (cap && cap > 0) {
			const pct = (valueObj.value / cap) * 100;
			if (Number.isFinite(pct)) {
				return {
					text: `${formatted} (${formatPercent(pct)})`,
					sortValue: valueObj.value
				};
			}
		}
	}
	return { text: formatted, sortValue: valueObj.value };
}
