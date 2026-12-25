import { writable, type Readable } from 'svelte/store';
import { ApiClientError } from '../../api/client';
import {
	HEALTH_SOURCE_KEYS,
	healthErrorMessage,
	type HealthIssue,
	type HealthResource,
	type HealthRestart,
	type HealthSeverity,
	type HealthSnapshot,
	type HealthSource
} from '../../api/clusterHealth';
import type { AppLocale } from '../../i18n';
import { tr } from '../../i18n';

export type {
	HealthIssue,
	HealthResource,
	HealthRestart,
	HealthSeverity,
	HealthSnapshot,
	HealthSource
};
export { HEALTH_SOURCE_KEYS };

export type NotificationKind = 'issue' | 'deployment' | 'restart' | 'recovery';
export type NotificationSeverity = 'critical' | 'warning' | 'info';
export type NotificationErrorCode =
	| 'forbidden'
	| 'unauthorized'
	| 'not_found'
	| 'limit'
	| 'invalid'
	| 'unavailable';

export interface HealthNotification {
	id: string;
	kind: NotificationKind;
	resource: HealthResource;
	namespace: string;
	name: string;
	reason: string;
	severity: NotificationSeverity;
	read: boolean;
	timestamp: number;
	href: string;
	previousCount?: number;
	count?: number;
}

export interface PartialSourceInfo {
	resource: HealthResource;
	status: Exclude<HealthSource, 'ok'>;
}

export interface NotificationCenterViewState {
	clusterId: string;
	enabled: boolean;
	checking: boolean;
	pausedByVisibility: boolean;
	hasBaseline: boolean;
	items: HealthNotification[];
	unreadCount: number;
	lastCheckAt: number | null;
	lastAsOf: number;
	lastSources: Record<HealthResource, HealthSource> | null;
	partialSources: PartialSourceInfo[];
	lastErrorCode: NotificationErrorCode | null;
}

export const HEALTH_POLL_INTERVAL_MS = 60_000;
export const MAX_NOTIFICATION_ITEMS = 50;

const ENABLED_STORAGE_KEY = 'nodus.notifications.enabled.v1';
const MAX_PERSISTED_CLUSTERS = 50;
const MAX_TRACKED_CLUSTERS = 16;
const MAX_ID_LEN = 128;
const MAX_LABEL_LEN = 253;
const MAX_REASON_LEN = 80;

const VALID_SOURCE_STATUSES = new Set<HealthSource>(['ok', 'forbidden', 'unavailable', 'limit']);
const VALID_RESOURCES = new Set<HealthResource>(HEALTH_SOURCE_KEYS);

interface TrackedIssue {
	resource: HealthResource;
	namespace: string;
	name: string;
	uid: string;
	reason: string;
	severity: HealthSeverity;
}

interface ValidatedRestart {
	uid: string;
	namespace: string;
	name: string;
	count: number;
}

interface ClusterMemoryState {
	baselinedSources: Set<HealthResource>;
	activeIssues: Map<string, TrackedIssue>;
	restartsByUid: Map<string, number>;
	items: HealthNotification[];
	lastCheckAt: number | null;
	lastAsOf: number;
	lastSources: Record<HealthResource, HealthSource> | null;
	lastErrorCode: NotificationErrorCode | null;
	seq: number;
}

const clusterStates = new Map<string, ClusterMemoryState>();

function sanitizeToken(raw: unknown, maxLen: number): string {
	if (typeof raw !== 'string') return '';
	return raw.replace(/[\u0000-\u001f\u007f-\u009f]/g, '').trim().slice(0, maxLen);
}

function isSafePathSegment(value: string): boolean {
	return (
		value.length > 0 &&
		value.length <= MAX_LABEL_LEN &&
		value !== '.' &&
		value !== '..' &&
		!value.includes('/') &&
		!value.includes('\\') &&
		!/[\u0000-\u001f\u007f]/.test(value)
	);
}

function canUseStorage(): boolean {
	return (
		typeof localStorage !== 'undefined' &&
		typeof localStorage.getItem === 'function' &&
		typeof localStorage.setItem === 'function'
	);
}

export function readEnabledClusters(): Set<string> {
	const result = new Set<string>();
	if (!canUseStorage()) return result;
	try {
		const raw = localStorage.getItem(ENABLED_STORAGE_KEY);
		if (!raw) return result;
		const parsed = JSON.parse(raw);
		if (!Array.isArray(parsed)) return result;
		for (const entry of parsed) {
			const id = sanitizeToken(entry, MAX_ID_LEN);
			if (!id) continue;
			result.add(id);
			if (result.size >= MAX_PERSISTED_CLUSTERS) break;
		}
	} catch {
		return new Set();
	}
	return result;
}

function writeEnabledClusters(ids: Set<string>): boolean {
	if (!canUseStorage()) return false;
	try {
		const bounded = Array.from(ids).slice(0, MAX_PERSISTED_CLUSTERS);
		// Store ONLY enabled cluster IDs. Never store issue data, UIDs, names, or errors.
		localStorage.setItem(ENABLED_STORAGE_KEY, JSON.stringify(bounded));
		return true;
	} catch {
		return false;
	}
}

export function isClusterNotificationsEnabled(clusterId: string): boolean {
	const cleanId = sanitizeToken(clusterId, MAX_ID_LEN);
	if (!cleanId) return false;
	return readEnabledClusters().has(cleanId);
}

export function setClusterNotificationsEnabled(clusterId: string, enabled: boolean): boolean {
	const cleanId = sanitizeToken(clusterId, MAX_ID_LEN);
	if (!cleanId) return false;
	const ids = readEnabledClusters();
	if (enabled) {
		ids.add(cleanId);
	} else {
		ids.delete(cleanId);
	}
	return writeEnabledClusters(ids);
}

function createEmptyMemoryState(): ClusterMemoryState {
	return {
		baselinedSources: new Set(),
		activeIssues: new Map(),
		restartsByUid: new Map(),
		items: [],
		lastCheckAt: null,
		lastAsOf: 0,
		lastSources: null,
		lastErrorCode: null,
		seq: 0
	};
}

function getOrCreateMemoryState(clusterId: string): ClusterMemoryState {
	const existing = clusterStates.get(clusterId);
	if (existing) {
		clusterStates.delete(clusterId);
		clusterStates.set(clusterId, existing);
		return existing;
	}
	const created = createEmptyMemoryState();
	clusterStates.set(clusterId, created);
	if (clusterStates.size > MAX_TRACKED_CLUSTERS) {
		const oldestKey = clusterStates.keys().next().value;
		if (oldestKey !== undefined) {
			clusterStates.delete(oldestKey);
		}
	}
	return created;
}

function resetBaselineState(state: ClusterMemoryState): void {
	state.baselinedSources = new Set();
	state.activeIssues = new Map();
	state.restartsByUid = new Map();
	state.lastCheckAt = null;
	state.lastAsOf = 0;
	state.lastSources = null;
	state.lastErrorCode = null;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isValidHealthResource(value: unknown): value is HealthResource {
	return typeof value === 'string' && VALID_RESOURCES.has(value as HealthResource);
}

function isPendingPvcIssue(issue: Pick<TrackedIssue, 'resource' | 'reason'>): boolean {
	return (
		issue.resource === 'persistentvolumeclaims' &&
		(issue.reason === 'PendingStuck' || issue.reason === 'Pending')
	);
}

// Strict boundary guard before diffing: reject the entire snapshot if any item is malformed
// rather than skipping entries and risking false baseline clears or disappearance alerts.
function parseSnapshotStrict(raw: unknown): {
	asOf: number;
	sources: Record<HealthResource, HealthSource>;
	issues: TrackedIssue[];
	restarts: ValidatedRestart[];
} | null {
	if (!isPlainObject(raw)) return null;
	if (typeof raw.asOf !== 'number' || !Number.isFinite(raw.asOf) || raw.asOf < 0) return null;
	if (!isPlainObject(raw.sources)) return null;

	const sources = {} as Record<HealthResource, HealthSource>;
	for (const resource of HEALTH_SOURCE_KEYS) {
		const st = raw.sources[resource];
		if (typeof st !== 'string' || !VALID_SOURCE_STATUSES.has(st as HealthSource)) {
			return null;
		}
		sources[resource] = st as HealthSource;
	}

	if (!Array.isArray(raw.issues) || !Array.isArray(raw.restarts)) return null;

	const issues: TrackedIssue[] = [];
	for (const entry of raw.issues) {
		if (!isPlainObject(entry)) return null;
		if (!isValidHealthResource(entry.resource)) return null;
		const resource = entry.resource;
		if (typeof entry.namespace !== 'string') return null;
		const namespace = resource === 'nodes' ? entry.namespace : sanitizeToken(entry.namespace, MAX_LABEL_LEN);
		if (resource === 'nodes' && namespace !== '') return null;
		if (resource !== 'nodes' && !namespace) return null;
		const name = sanitizeToken(entry.name, MAX_LABEL_LEN);
		if (!name) return null;
		if (typeof entry.uid !== 'string') return null;
		const uid = sanitizeToken(entry.uid, MAX_ID_LEN);
		const reason = sanitizeToken(entry.reason, MAX_REASON_LEN);
		if (!reason) return null;
		if (entry.severity !== 'critical' && entry.severity !== 'warning') return null;
		issues.push({
			resource,
			namespace,
			name,
			uid,
			reason,
			severity: entry.severity
		});
	}

	const restarts: ValidatedRestart[] = [];
	for (const entry of raw.restarts) {
		if (!isPlainObject(entry)) return null;
		const namespace = sanitizeToken(entry.namespace, MAX_LABEL_LEN);
		const name = sanitizeToken(entry.name, MAX_LABEL_LEN);
		const uid = sanitizeToken(entry.uid, MAX_ID_LEN);
		if (!namespace || !name || !uid) return null;
		if (typeof entry.count !== 'number' || !Number.isSafeInteger(entry.count) || entry.count <= 0) {
			return null;
		}
		restarts.push({ namespace, name, uid, count: entry.count });
	}

	return {
		asOf: raw.asOf,
		sources,
		issues,
		restarts
	};
}

export function buildNotificationHref(
	clusterId: string,
	resource: HealthResource,
	namespace: string,
	name: string,
	tab?: string
): string {
	const cleanCluster = sanitizeToken(clusterId, MAX_ID_LEN);
	if (!isSafePathSegment(cleanCluster)) return '/clusters';
	const base = `/c/${encodeURIComponent(cleanCluster)}`;
	if (!isValidHealthResource(resource)) return base;
	const cleanName = sanitizeToken(name, MAX_LABEL_LEN);
	if (!isSafePathSegment(cleanName)) return base;
	const nsSegment = resource === 'nodes' ? '_cluster' : sanitizeToken(namespace, MAX_LABEL_LEN);
	if (!isSafePathSegment(nsSegment)) return base;
	let href = `${base}/resources/${encodeURIComponent(resource)}/${encodeURIComponent(nsSegment)}/${encodeURIComponent(cleanName)}`;
	if (tab === 'rollout' && resource === 'deployments') {
		href += '?tab=rollout';
	}
	return href;
}

function issueKey(issue: TrackedIssue): string {
	return `${issue.resource}\0${issue.namespace}\0${issue.name}\0${issue.uid}\0${issue.reason}`;
}

export function getPartialSources(
	sources: Record<HealthResource, HealthSource> | null
): PartialSourceInfo[] {
	if (!sources) return [];
	const out: PartialSourceInfo[] = [];
	for (const resource of HEALTH_SOURCE_KEYS) {
		const status = sources[resource];
		if (status !== 'ok') {
			out.push({ resource, status });
		}
	}
	return out;
}

export function applyHealthSnapshot(
	state: ClusterMemoryState,
	snapshot: HealthSnapshot,
	clusterId: string,
	nowMs: number
): { applied: boolean; stale: boolean; invalid: boolean; added: HealthNotification[] } {
	const parsed = parseSnapshotStrict(snapshot);
	if (!parsed) {
		return { applied: false, stale: false, invalid: true, added: [] };
	}

	const asOf = parsed.asOf > 0 ? parsed.asOf : 0;
	if (asOf > 0 && state.lastAsOf > 0 && asOf < state.lastAsOf) {
		return { applied: false, stale: true, invalid: false, added: [] };
	}

	const eventTime = asOf > 0 ? asOf : nowMs;
	const added: HealthNotification[] = [];
	const podsOk = parsed.sources.pods === 'ok';
	const podsWasBaselined = state.baselinedSources.has('pods');

	const incomingByResource = new Map<HealthResource, Map<string, TrackedIssue>>();
	for (const resource of HEALTH_SOURCE_KEYS) {
		if (parsed.sources[resource] === 'ok') {
			incomingByResource.set(resource, new Map());
		}
	}

	for (const issue of parsed.issues) {
		const bucket = incomingByResource.get(issue.resource);
		if (!bucket) continue;
		const key = issueKey(issue);
		const prev = bucket.get(key);
		if (!prev || (prev.severity === 'warning' && issue.severity === 'critical')) {
			bucket.set(key, issue);
		}
	}

	for (const resource of HEALTH_SOURCE_KEYS) {
		if (parsed.sources[resource] !== 'ok') {
			// Partial/unavailable/forbidden/limit source: keep active issues intact.
			continue;
		}
		const incoming = incomingByResource.get(resource)!;
		const alreadyBaselined = state.baselinedSources.has(resource);

		if (!alreadyBaselined) {
			for (const [key, issue] of incoming) {
				state.activeIssues.set(key, issue);
			}
			state.baselinedSources.add(resource);
			continue;
		}

		// New issues (and reoccurring issues after no longer being observed)
		for (const [key, issue] of incoming) {
			const existing = state.activeIssues.get(key);
			if (!existing) {
				state.activeIssues.set(key, issue);
				const kind: NotificationKind = issue.resource === 'deployments' ? 'deployment' : 'issue';
				added.push({
					id: `n-${++state.seq}`,
					kind,
					resource: issue.resource,
					namespace: issue.namespace,
					name: issue.name,
					reason: issue.reason,
					severity: issue.severity,
					read: false,
					timestamp: eventTime,
					href: buildNotificationHref(
						clusterId,
						issue.resource,
						issue.namespace,
						issue.name,
						issue.resource === 'deployments' ? 'rollout' : undefined
					)
				});
			} else if (existing.severity !== issue.severity) {
				state.activeIssues.set(key, issue);
			}
		}

		// No-longer-observed entries: only when this source is ok AND dependent sources are ok.
		for (const [key, existing] of Array.from(state.activeIssues.entries())) {
			if (existing.resource !== resource) continue;
			if (!incoming.has(key)) {
				// Suppress pending PVC disappearance when pods source is not ok (detection depends on Pod references).
				if (isPendingPvcIssue(existing) && !podsOk) {
					continue;
				}
				state.activeIssues.delete(key);
				added.push({
					id: `n-${++state.seq}`,
					kind: 'recovery',
					resource: existing.resource,
					namespace: existing.namespace,
					name: existing.name,
					reason: existing.reason,
					severity: 'info',
					read: false,
					timestamp: eventTime,
					href: buildNotificationHref(
						clusterId,
						existing.resource,
						existing.namespace,
						existing.name,
						existing.resource === 'deployments' ? 'rollout' : undefined
					)
				});
			}
		}
	}

	// Pod restarts: missing means zero ONLY when sources.pods === 'ok'.
	if (podsOk) {
		const nextRestarts = new Map<string, ValidatedRestart>();
		for (const entry of parsed.restarts) {
			const prev = nextRestarts.get(entry.uid);
			if (!prev || entry.count > prev.count) {
				nextRestarts.set(entry.uid, entry);
			}
		}

		if (podsWasBaselined) {
			for (const [uid, entry] of nextRestarts) {
				const prevCount = state.restartsByUid.get(uid) ?? 0;
				if (entry.count > prevCount) {
					added.push({
						id: `n-${++state.seq}`,
						kind: 'restart',
						resource: 'pods',
						namespace: entry.namespace,
						name: entry.name,
						reason: 'ContainerRestart',
						severity: 'warning',
						read: false,
						timestamp: eventTime,
						href: buildNotificationHref(clusterId, 'pods', entry.namespace, entry.name),
						previousCount: prevCount,
						count: entry.count
					});
				}
			}
		}

		const nextCounts = new Map<string, number>();
		for (const [uid, entry] of nextRestarts) {
			nextCounts.set(uid, entry.count);
		}
		state.restartsByUid = nextCounts;
	}

	if (added.length > 0) {
		state.items = [...added.slice().reverse(), ...state.items].slice(0, MAX_NOTIFICATION_ITEMS);
	}

	state.lastCheckAt = nowMs;
	state.lastAsOf = Math.max(state.lastAsOf, asOf);
	state.lastSources = { ...parsed.sources };
	state.lastErrorCode = null;

	return { applied: true, stale: false, invalid: false, added };
}

export function mapHealthErrorCode(err: unknown): NotificationErrorCode {
	if (err instanceof ApiClientError) {
		if (err.status === 403 || err.code === 'FORBIDDEN') return 'forbidden';
		if (err.status === 401 || err.code === 'UNAUTHORIZED') return 'unauthorized';
		if (err.status === 404 || err.code === 'NOT_FOUND') return 'not_found';
		if (err.status === 429 || err.code === 'LIMIT_EXCEEDED') return 'limit';
		if (err.code === 'INVALID_HEALTH_SUMMARY') return 'invalid';
	}
	return 'unavailable';
}

export function formatHealthError(code: NotificationErrorCode, loc: AppLocale): string {
	switch (code) {
		case 'forbidden':
			return healthErrorMessage(new ApiClientError(403, 'FORBIDDEN', ''), loc);
		case 'unauthorized':
			return healthErrorMessage(new ApiClientError(401, 'UNAUTHORIZED', ''), loc);
		case 'not_found':
			return healthErrorMessage(new ApiClientError(404, 'NOT_FOUND', ''), loc);
		case 'limit':
			return healthErrorMessage(new ApiClientError(429, 'LIMIT_EXCEEDED', ''), loc);
		case 'invalid':
			return healthErrorMessage(new ApiClientError(502, 'INVALID_HEALTH_SUMMARY', ''), loc);
		default:
			return healthErrorMessage(new ApiClientError(503, 'UNAVAILABLE', ''), loc);
	}
}

export function formatSourceStatusLabel(status: HealthSource, loc: AppLocale): string {
	switch (status) {
		case 'ok':
			return tr(loc, 'OK', 'OK');
		case 'forbidden':
			return tr(loc, 'нет прав', 'forbidden');
		case 'limit':
			return tr(loc, 'лимит', 'limit');
		case 'unavailable':
			return tr(loc, 'недоступно', 'unavailable');
	}
}

export function formatResourceLabel(resource: HealthResource, loc: AppLocale): string {
	switch (resource) {
		case 'nodes':
			return tr(loc, 'Nodes', 'Nodes');
		case 'pods':
			return tr(loc, 'Pods', 'Pods');
		case 'deployments':
			return tr(loc, 'Deployments', 'Deployments');
		case 'statefulsets':
			return tr(loc, 'StatefulSets', 'StatefulSets');
		case 'jobs':
			return tr(loc, 'Jobs', 'Jobs');
		case 'persistentvolumeclaims':
			return tr(loc, 'PVCs', 'PVCs');
	}
}

export function formatNotificationKindLabel(kind: NotificationKind, loc: AppLocale): string {
	switch (kind) {
		case 'deployment':
			return tr(loc, 'Сбой развёртывания', 'Deployment issue');
		case 'restart':
			return tr(loc, 'Рост рестартов', 'Restart increase');
		case 'recovery':
			return tr(loc, 'Не наблюдается', 'No longer observed');
		case 'issue':
			return tr(loc, 'Новая проблема', 'New issue');
	}
}

export function formatNotificationTarget(item: Pick<HealthNotification, 'namespace' | 'name'>): string {
	return item.namespace ? `${item.namespace}/${item.name}` : item.name;
}

function isDocumentHidden(): boolean {
	if (typeof document === 'undefined') return false;
	return document.hidden || document.visibilityState === 'hidden';
}

export interface NotificationControllerOptions {
	fetcher: (clusterId: string, signal: AbortSignal) => Promise<HealthSnapshot>;
	pollIntervalMs?: number;
	now?: () => number;
}

export interface NotificationCenterController {
	state: Readable<NotificationCenterViewState>;
	start: () => void;
	destroy: () => void;
	setEnabled: (enabled: boolean) => void;
	checkNow: () => Promise<void>;
	markRead: (id: string) => void;
	markAllRead: () => void;
	clearItems: () => void;
}

export function createNotificationController(
	clusterId: string,
	options: NotificationControllerOptions
): NotificationCenterController {
	const pollIntervalMs =
		typeof options.pollIntervalMs === 'number' && options.pollIntervalMs > 0
			? options.pollIntervalMs
			: HEALTH_POLL_INTERVAL_MS;
	const now = options.now ?? (() => Date.now());
	const mem = getOrCreateMemoryState(clusterId);

	let enabled = isClusterNotificationsEnabled(clusterId);
	let checking = false;
	let disposed = false;
	let pausedByVisibility = isDocumentHidden();
	let pollTimer: ReturnType<typeof setTimeout> | null = null;
	let activeAbort: AbortController | null = null;
	let requestSeq = 0;

	function buildView(): NotificationCenterViewState {
		let unreadCount = 0;
		for (const item of mem.items) {
			if (!item.read) unreadCount++;
		}
		return {
			clusterId,
			enabled,
			checking,
			pausedByVisibility,
			hasBaseline: mem.baselinedSources.size > 0,
			items: mem.items,
			unreadCount,
			lastCheckAt: mem.lastCheckAt,
			lastAsOf: mem.lastAsOf,
			lastSources: mem.lastSources ? { ...mem.lastSources } : null,
			partialSources: getPartialSources(mem.lastSources),
			lastErrorCode: mem.lastErrorCode
		};
	}

	const store = writable<NotificationCenterViewState>(buildView());

	function emit() {
		store.set(buildView());
	}

	function clearTimer() {
		if (pollTimer !== null) {
			clearTimeout(pollTimer);
			pollTimer = null;
		}
	}

	function abortActive() {
		requestSeq++;
		if (activeAbort) {
			activeAbort.abort();
			activeAbort = null;
		}
		checking = false;
	}

	function scheduleNext(delayMs = pollIntervalMs) {
		clearTimer();
		if (disposed || !enabled || pausedByVisibility) return;
		pollTimer = setTimeout(() => {
			pollTimer = null;
			void runCheck();
		}, delayMs);
	}

	async function runCheck(): Promise<void> {
		if (disposed || !enabled || checking || pausedByVisibility) return;
		clearTimer();

		const controller = new AbortController();
		const seq = ++requestSeq;
		activeAbort = controller;
		checking = true;
		emit();

		try {
			const snapshot = await options.fetcher(clusterId, controller.signal);
			if (disposed || !enabled || pausedByVisibility || controller.signal.aborted || seq !== requestSeq) {
				return;
			}
			const result = applyHealthSnapshot(mem, snapshot, clusterId, now());
			if (result.invalid) {
				mem.lastErrorCode = 'invalid';
			}
		} catch (err) {
			if (disposed || !enabled || pausedByVisibility || controller.signal.aborted || seq !== requestSeq) {
				return;
			}
			mem.lastErrorCode = mapHealthErrorCode(err);
		} finally {
			if (seq === requestSeq) {
				activeAbort = null;
				checking = false;
				if (!disposed) {
					emit();
					if (enabled && !pausedByVisibility) {
						scheduleNext(pollIntervalMs);
					}
				}
			}
		}
	}

	function handleVisibilityChange() {
		if (disposed) return;
		const hidden = isDocumentHidden();
		if (hidden === pausedByVisibility) return;
		pausedByVisibility = hidden;
		if (hidden) {
			clearTimer();
			abortActive();
			emit();
			return;
		}
		emit();
		if (enabled) {
			const elapsed = mem.lastCheckAt === null ? pollIntervalMs : now() - mem.lastCheckAt;
			if (elapsed >= pollIntervalMs) {
				void runCheck();
			} else {
				scheduleNext(Math.max(1000, pollIntervalMs - elapsed));
			}
		}
	}

	let started = false;

	function start() {
		if (started || disposed) return;
		started = true;
		pausedByVisibility = isDocumentHidden();
		if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') {
			document.addEventListener('visibilitychange', handleVisibilityChange);
		}
		emit();
		if (enabled && !pausedByVisibility) {
			const elapsed = mem.lastCheckAt === null ? pollIntervalMs : now() - mem.lastCheckAt;
			if (elapsed >= pollIntervalMs) {
				void runCheck();
			} else {
				scheduleNext(Math.max(1000, pollIntervalMs - elapsed));
			}
		}
	}

	function destroy() {
		if (disposed) return;
		disposed = true;
		clearTimer();
		abortActive();
		if (started && typeof document !== 'undefined' && typeof document.removeEventListener === 'function') {
			document.removeEventListener('visibilitychange', handleVisibilityChange);
		}
	}

	function setEnabled(next: boolean) {
		if (disposed) return;
		const clean = Boolean(next);
		if (clean === enabled) return;
		enabled = clean;
		setClusterNotificationsEnabled(clusterId, clean);
		clearTimer();
		abortActive();
		// Always start with a fresh baseline when re-enabled; keep recent items readable until cleared.
		resetBaselineState(mem);
		emit();
		if (enabled && !pausedByVisibility) {
			void runCheck();
		}
	}

	async function checkNow(): Promise<void> {
		if (disposed || !enabled || checking || pausedByVisibility) return;
		await runCheck();
	}

	function markRead(id: string) {
		let changed = false;
		const next = mem.items.map((item) => {
			if (item.id === id && !item.read) {
				changed = true;
				return { ...item, read: true };
			}
			return item;
		});
		if (changed) {
			mem.items = next;
			emit();
		}
	}

	function markAllRead() {
		let changed = false;
		const next = mem.items.map((item) => {
			if (!item.read) {
				changed = true;
				return { ...item, read: true };
			}
			return item;
		});
		if (changed) {
			mem.items = next;
			emit();
		}
	}

	function clearItems() {
		if (mem.items.length === 0) return;
		mem.items = [];
		emit();
	}

	return {
		state: { subscribe: store.subscribe },
		start,
		destroy,
		setEnabled,
		checkNow,
		markRead,
		markAllRead,
		clearItems
	};
}

export function resetNotificationCenterForTests(clearStorage = true): void {
	clusterStates.clear();
	if (clearStorage && canUseStorage()) {
		try {
			localStorage.removeItem(ENABLED_STORAGE_KEY);
		} catch {
			// Ignore
		}
	}
}
