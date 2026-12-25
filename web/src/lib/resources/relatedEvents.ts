import type { RawResource } from '../api/types';

type EventResource = RawResource & {
	type?: string;
	reason?: string;
	message?: string;
	source?: { component?: string; host?: string };
	reportingComponent?: string;
	reportingInstance?: string;
	involvedObject?: { kind?: string; namespace?: string; name?: string; apiVersion?: string; fieldPath?: string; uid?: string };
	lastTimestamp?: string;
	eventTime?: string;
	count?: number;
	series?: { count?: number; lastObservedTime?: string };
};

function presentEvent(event: EventResource) {
	const timestamp = [event.series?.lastObservedTime, event.lastTimestamp, event.eventTime, event.metadata.creationTimestamp]
		.find((value) => value && Number.isFinite(Date.parse(value)));
	const count = [event.series?.count, event.count].find((n) => n && n > 0 && Number.isSafeInteger(n)) ?? 1;
	const source = event.source?.component || event.reportingComponent || '—';
	const instance = event.source?.host || event.reportingInstance;
	const type = event.type || 'Normal';
	const reason = event.reason || '—';
	const message = event.message || '—';
	const search = [type, reason, message, source, instance, event.involvedObject?.fieldPath, event.involvedObject?.kind, event.involvedObject?.name].join(' ').toLowerCase();
	return { event, type, reason, message, timestamp, count, source, instance, search };
}

export type RelatedEvent = ReturnType<typeof presentEvent>;

export function prepareRelatedEvents(events: RawResource[]) {
	// Newest event remains the navigation target for each group.
	const rows = events.map(presentEvent).sort((a, b) =>
		(b.timestamp ? Date.parse(b.timestamp) : 0) - (a.timestamp ? Date.parse(a.timestamp) : 0)
	);
	const groups = new Map<string, RelatedEvent>();
	for (const row of rows) {
		const { event } = row;
		// Avoid combining different container actions, reporters, or UID-less fallback records with verified ones.
		const key = JSON.stringify([
			event.metadata.namespace, event.involvedObject?.namespace, event.involvedObject?.apiVersion,
			event.involvedObject?.kind, event.involvedObject?.name, event.involvedObject?.uid, event.involvedObject?.fieldPath,
			event.involvedObject?.uid || event.involvedObject?.name ? null : event.metadata.name,
			event.source?.component, event.source?.host, event.reportingComponent, event.reportingInstance,
			event.action, row.type, event.reason, event.message
		]);
		const prior = groups.get(key);
		if (prior) prior.count += row.count;
		else groups.set(key, { ...row });
	}
	return { rows, groups: [...groups.values()] };
}

export function matchesEvent(event: RawResource, filter: string) {
	return presentEvent(event).search.includes(filter);
}

export function groupEventRows(events: RawResource[]): RawResource[] {
	return prepareRelatedEvents(events).groups.map(({ event, count, timestamp }) => ({
		...event,
		count,
		lastTimestamp: timestamp,
		series: event.series ? { ...event.series, count } : undefined
	}));
}
