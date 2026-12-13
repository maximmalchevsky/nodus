import { get } from 'svelte/store';
import { BoundedLogBuffer, logLRUCache, type LogEntry } from '../api/logBuffer';
import { getSharedWebSocket } from '../api/websocket';
import { localeStore, tr } from '../i18n';
import {
	SERVER_MAX_WS_SUBSCRIPTIONS,
	type ActiveLogSourceState,
	type DeploymentLogCandidate
} from '../resources/deploymentLogs';

export interface PodLogTarget {
	clusterId: string;
	namespace: string;
	name: string;
	uid: string;
	container: string;
	ready: boolean;
}

export interface PodLogSnapshotState {
	entries: LogEntry[];
	totalCount: number;
	streamFinished: boolean;
	subscriptionError: string | null;
	rawError: unknown;
	cacheNotice: string | null;
	cleared: boolean;
	subId: string | null;
	restoredMeta?: {
		isPaused: boolean;
		filterQuery: string;
		showTimestamps: boolean;
	};
}

export type PodLogRawEvent =
	| { type: 'subscribed' }
	| { type: 'lines'; lines: string[] }
	| { type: 'gap'; droppedLines: number; reason: string }
	| { type: 'end'; reason?: string }
	| { type: 'error'; error: unknown };

export interface PodLogAcquireOptions {
	tailLines?: number;
	onRawEvent?: (event: PodLogRawEvent) => void;
}

export interface PodLogStreamHandle {
	key: string;
	subId: () => string | null;
	getSnapshot: () => PodLogSnapshotState;
	clear: (meta: { isPaused: boolean; filterQuery: string; showTimestamps: boolean }) => void;
	saveMeta: (meta: { isPaused: boolean; filterQuery: string; showTimestamps: boolean }) => void;
	release: (options?: { skipCache?: boolean }) => void;
}

interface ActivePodStream {
	key: string;
	clusterId: string;
	namespace: string;
	name: string;
	uid: string;
	container: string;
	buffer: BoundedLogBuffer;
	subId: string | null;
	streamFinished: boolean;
	subscriptionError: string | null;
	rawError: unknown;
	cacheNotice: string | null;
	cleared: boolean;
	meta: {
		isPaused: boolean;
		filterQuery: string;
		showTimestamps: boolean;
	};
	listeners: Map<(state: PodLogSnapshotState) => void, ((event: PodLogRawEvent) => void) | undefined>;
}

export interface PersistedDeploymentLogSession {
	clusterId: string;
	deploymentUid: string;
	entries: LogEntry[];
	isPaused: boolean;
	pausedSnapshot: LogEntry[] | null;
	filterQuery: string;
	showTimestamps: boolean;
	isWrap: boolean;
	nextColorCursor: number;
	sources: ActiveLogSourceState[];
	candidates: DeploymentLogCandidate[];
}

const activeStreams = new Map<string, ActivePodStream>();
const persistedDeploymentSessions = new Map<string, PersistedDeploymentLogSession>();

export function podLogStreamKey(target: Pick<PodLogTarget, 'clusterId' | 'namespace' | 'name' | 'uid' | 'container'>): string {
	return `${target.clusterId}:${target.namespace}:${target.name}:${target.uid}:${target.container}`;
}

function buildSnapshot(entry: ActivePodStream, restoredMeta?: ActivePodStream['meta']): PodLogSnapshotState {
	return {
		entries: entry.buffer.snapshot(),
		totalCount: entry.buffer.totalCount,
		streamFinished: entry.streamFinished,
		subscriptionError: entry.subscriptionError,
		rawError: entry.rawError,
		cacheNotice: entry.cacheNotice,
		cleared: entry.cleared,
		subId: entry.subId,
		restoredMeta
	};
}

function notifyListeners(entry: ActivePodStream) {
	const snap = buildSnapshot(entry);
	for (const listener of entry.listeners.keys()) {
		listener(snap);
	}
}

function emitRawEvent(entry: ActivePodStream, event: PodLogRawEvent) {
	for (const rawCb of entry.listeners.values()) {
		rawCb?.(event);
	}
}

function openPodWsSubscription(entry: ActivePodStream, target: PodLogTarget, tailLines: number) {
	if (!target.ready || !target.name || !target.container || entry.subId || entry.streamFinished) {
		return;
	}
	const ws = getSharedWebSocket();
	if (typeof ws.getActiveSubscriptionCount === 'function' && ws.getActiveSubscriptionCount() >= SERVER_MAX_WS_SUBSCRIPTIONS) {
		const limitErr = { code: 'LIMIT_EXCEEDED', message: 'WebSocket subscription limit reached' };
		entry.subscriptionError = tr(
			get(localeStore),
			`Достигнут лимит подписок WebSocket (${SERVER_MAX_WS_SUBSCRIPTIONS} на сессию). Отключите один из источников.`,
			`WebSocket subscription limit reached (${SERVER_MAX_WS_SUBSCRIPTIONS} per session). Disconnect one of the sources.`
		);
		entry.rawError = limitErr;
		notifyListeners(entry);
		emitRawEvent(entry, { type: 'error', error: limitErr });
		return;
	}

	const key = entry.key;
	let currentSubId = '';
	const isCurrent = () => activeStreams.get(key) === entry && entry.subId === currentSubId;

	currentSubId = ws.subscribeLogs({
		clusterId: target.clusterId,
		namespace: target.namespace,
		name: target.name,
		uid: target.uid,
		container: target.container,
		follow: true,
		tailLines,
		timestamps: true,
		onSubscribed: () => {
			if (!isCurrent()) return;
			notifyListeners(entry);
			emitRawEvent(entry, { type: 'subscribed' });
		},
		onLines: (payload) => {
			if (!isCurrent()) return;
			entry.subscriptionError = null;
			entry.rawError = null;
			entry.buffer.addLines(payload.lines);
			notifyListeners(entry);
			emitRawEvent(entry, { type: 'lines', lines: payload.lines });
		},
		onGap: (payload) => {
			if (!isCurrent()) return;
			entry.buffer.addGap(payload.droppedLines, payload.reason);
			notifyListeners(entry);
			emitRawEvent(entry, { type: 'gap', droppedLines: payload.droppedLines, reason: payload.reason });
		},
		onEnd: (payload) => {
			if (!isCurrent()) return;
			const finishedId = entry.subId;
			entry.streamFinished = true;
			entry.subId = null;
			if (finishedId) {
				ws.unsubscribe(finishedId);
			}
			notifyListeners(entry);
			emitRawEvent(entry, { type: 'end', reason: payload?.reason });
		},
		onError: (err: any) => {
			if (!isCurrent()) return;
			entry.subscriptionError = err?.message || tr(get(localeStore), 'Ошибка потока логов', 'Log stream error');
			entry.rawError = err;
			notifyListeners(entry);
			emitRawEvent(entry, { type: 'error', error: err });
		}
	});
	entry.subId = currentSubId;
}

function persistAndTeardown(entry: ActivePodStream, skipCache = false) {
	if (entry.subId) {
		getSharedWebSocket().unsubscribe(entry.subId);
		entry.subId = null;
	}
	if (!skipCache) {
		logLRUCache.set(
			entry.clusterId,
			entry.namespace,
			entry.name,
			entry.uid,
			entry.container,
			entry.buffer.snapshot(),
			entry.cleared,
			{ ...entry.meta }
		);
	}
	activeStreams.delete(entry.key);
}

/**
 * Acquires a shared, ref-counted Pod live log stream so Inspector LogsTab,
 * DeploymentLogsTab, and BottomPanel share one WebSocket subscription without duplication.
 */
export function acquirePodLogStream(
	target: PodLogTarget,
	onUpdate: (state: PodLogSnapshotState) => void,
	options?: PodLogAcquireOptions
): PodLogStreamHandle {
	const key = podLogStreamKey(target);
	let entry = activeStreams.get(key);
	let restoredMeta: ActivePodStream['meta'] | undefined;

	if (!entry) {
		const buffer = new BoundedLogBuffer();
		const cached = logLRUCache.get(
			target.clusterId,
			target.namespace,
			target.name,
			target.uid,
			target.container
		);

		let tailLines = options?.tailLines ?? 200;
		let cacheNotice: string | null = null;
		let cleared = false;
		const meta = {
			isPaused: false,
			filterQuery: '',
			showTimestamps: true
		};

		if (cached && options?.tailLines === undefined) {
			meta.isPaused = cached.isPaused;
			meta.filterQuery = cached.filterQuery;
			meta.showTimestamps = cached.showTimestamps;
			cleared = cached.cleared;
			restoredMeta = { ...meta };
			buffer.restore(cached.entries, { ...meta });
			tailLines = 0;
			if (cached.cleared) {
				cacheNotice = tr(
					get(localeStore),
					'Буфер был очищен пользователем. Чтение возобновлено с новых строк.',
					'Buffer was cleared by user. Streaming resumed from new lines.'
				);
			} else if (cached.entries.length > 0) {
				cacheNotice = tr(
					get(localeStore),
					'Отображаются кэшированные строки. Во время отсутствия чтение логов было приостановлено.',
					'Showing cached lines. Log streaming was paused while inactive.'
				);
			}
		}

		entry = {
			key,
			clusterId: target.clusterId,
			namespace: target.namespace,
			name: target.name,
			uid: target.uid,
			container: target.container,
			buffer,
			subId: null,
			streamFinished: false,
			subscriptionError: null,
			rawError: null,
			cacheNotice,
			cleared,
			meta,
			listeners: new Map()
		};
		activeStreams.set(key, entry);
		openPodWsSubscription(entry, target, tailLines);
	} else {
		restoredMeta = { ...entry.meta };
		if (!entry.subId && !entry.streamFinished) {
			const tailLines = options?.tailLines ?? (entry.buffer.totalCount > 0 || entry.cleared ? 0 : 200);
			openPodWsSubscription(entry, target, tailLines);
		}
	}

	const currentEntry = entry;
	currentEntry.listeners.set(onUpdate, options?.onRawEvent);
	onUpdate(buildSnapshot(currentEntry, restoredMeta));

	let released = false;
	return {
		key,
		subId: () => currentEntry.subId,
		getSnapshot: () => buildSnapshot(currentEntry),
		clear: (meta) => {
			currentEntry.buffer.clear();
			currentEntry.cleared = true;
			currentEntry.meta = { ...meta };
			logLRUCache.markCleared(
				currentEntry.clusterId,
				currentEntry.namespace,
				currentEntry.name,
				currentEntry.uid,
				currentEntry.container,
				{ ...meta }
			);
			notifyListeners(currentEntry);
		},
		saveMeta: (meta) => {
			currentEntry.meta = { ...meta };
		},
		release: (releaseOpts) => {
			if (released) return;
			released = true;
			currentEntry.listeners.delete(onUpdate);
			if (currentEntry.listeners.size === 0 && activeStreams.get(key) === currentEntry) {
				persistAndTeardown(currentEntry, Boolean(releaseOpts?.skipCache));
			}
		}
	};
}

export function savePersistedDeploymentSession(key: string, session: PersistedDeploymentLogSession): void {
	if (!key) return;
	persistedDeploymentSessions.set(key, session);
}

export function getPersistedDeploymentSession(key: string): PersistedDeploymentLogSession | null {
	if (!key) return null;
	return persistedDeploymentSessions.get(key) || null;
}

export function deletePersistedDeploymentSession(key: string): void {
	persistedDeploymentSessions.delete(key);
}

export function clearClusterLogStreams(clusterId: string): void {
	for (const entry of Array.from(activeStreams.values())) {
		if (entry.clusterId === clusterId) {
			persistAndTeardown(entry);
		}
	}
	for (const [k, s] of persistedDeploymentSessions.entries()) {
		if (s.clusterId === clusterId) {
			persistedDeploymentSessions.delete(k);
		}
	}
	logLRUCache.clearCluster(clusterId);
}

export function clearOtherClusterLogStreams(activeClusterId: string): void {
	for (const entry of Array.from(activeStreams.values())) {
		if (entry.clusterId !== activeClusterId) {
			persistAndTeardown(entry);
		}
	}
	for (const [k, s] of persistedDeploymentSessions.entries()) {
		if (s.clusterId !== activeClusterId) {
			persistedDeploymentSessions.delete(k);
		}
	}
	logLRUCache.clearExceptCluster(activeClusterId);
}

export function getActiveLogStreamCount(): number {
	return activeStreams.size;
}
