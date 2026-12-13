import { get } from 'svelte/store';
import { localeStore, tr, type AppLocale } from '../i18n';

export interface LogEntrySource {
	key: string;
	podName: string;
	podUid: string;
	container: string;
}

export interface LogEntry {
	id: number;
	raw: string;
	timestamp?: string;
	text: string;
	source?: LogEntrySource;
	isGap?: boolean;
	gapReason?: string;
	droppedLines?: number;
}

export function matchesLogFilter(entry: LogEntry, query: string): boolean {
	const trimmed = query.trim();
	if (!trimmed) return true;
	const q = trimmed.toLowerCase();
	if (entry.raw.toLowerCase().includes(q)) return true;
	if (entry.source) {
		return (
			entry.source.podName.toLowerCase().includes(q) ||
			entry.source.container.toLowerCase().includes(q)
		);
	}
	return false;
}

export const MAX_LINES = 2000;
export const MAX_BYTES = 2 * 1024 * 1024; // 2 MiB
export const MAX_LINE_BYTES = 64 * 1024; // 64 KiB

const textEncoder = new TextEncoder();

export function getUtf8Bytes(str: string): number {
	return textEncoder.encode(str).length;
}

const TRUNCATE_MARKER = ' [line truncated >64KiB]';
const MARKER_BYTES = getUtf8Bytes(TRUNCATE_MARKER);
const MAX_CONTENT_BYTES = MAX_LINE_BYTES - MARKER_BYTES;

export function truncateLineUtf8(str: string): string {
	if (getUtf8Bytes(str) <= MAX_LINE_BYTES) {
		return str;
	}

	let currentBytes = 0;
	let truncated = '';

	for (const char of str) {
		const charBytes = getUtf8Bytes(char);
		if (currentBytes + charBytes > MAX_CONTENT_BYTES) {
			break;
		}
		truncated += char;
		currentBytes += charBytes;
	}

	return truncated + TRUNCATE_MARKER;
}

export class BoundedLogBuffer {
	private entries: LogEntry[] = [];
	private nextId = 1;
	private currentBytes = 0;
	public isPaused = false;
	private pausedSnapshot: LogEntry[] | null = null;
	public showTimestamps = true;
	public filterQuery = '';
	public totalEvictedCount = 0;

	public addLines(rawLines: string[], source?: LogEntrySource): void {
		for (const line of rawLines) {
			const processed = truncateLineUtf8(line);

			let ts: string | undefined = undefined;
			let text = processed;

			// Kubernetes timestamp format RFC3339: 2026-11-12T12:00:00.000000000Z message
			const spaceIdx = processed.indexOf(' ');
			if (spaceIdx > 19 && (processed[10] === 'T' || processed[10] === 't')) {
				const possibleTs = processed.slice(0, spaceIdx);
				if (!isNaN(Date.parse(possibleTs))) {
					ts = possibleTs;
					text = processed.slice(spaceIdx + 1);
				}
			}

			const entry: LogEntry = {
				id: this.nextId++,
				raw: processed,
				timestamp: ts,
				text,
				...(source ? { source } : {})
			};

			this.pushEntry(entry);
		}
	}

	public addGap(droppedLines: number, reason: string, source?: LogEntrySource, loc: AppLocale = get(localeStore)): void {
		const prefix = source ? `[${source.podName}/${source.container}] ` : '';
		const gapEntry: LogEntry = {
			id: this.nextId++,
			raw: `[gap: ${prefix}dropped ${droppedLines} lines: ${reason}]`,
			text: tr(
				loc,
				`--- ${prefix}Пропущено ${droppedLines} строк (причина: ${reason}) ---`,
				`--- ${prefix}Skipped ${droppedLines} lines (reason: ${reason}) ---`
			),
			...(source ? { source } : {}),
			isGap: true,
			gapReason: reason,
			droppedLines
		};
		this.pushEntry(gapEntry);
	}

	public addNotice(text: string, source?: LogEntrySource, gapReason = 'reconnect-gap'): void {
		const prefix = source ? `[${source.podName}/${source.container}] ` : '';
		const noticeEntry: LogEntry = {
			id: this.nextId++,
			raw: `[notice: ${prefix}${gapReason}]`,
			text: `--- ${prefix}${text} ---`,
			...(source ? { source } : {}),
			isGap: true,
			gapReason,
			droppedLines: 0
		};
		this.pushEntry(noticeEntry);
	}

	private pushEntry(entry: LogEntry): void {
		const entryBytes = getUtf8Bytes(entry.raw);
		this.entries.push(entry);
		this.currentBytes += entryBytes;

		let evictedInStep = 0;
		while (
			this.entries.length > MAX_LINES ||
			(this.currentBytes > MAX_BYTES && this.entries.length > 1)
		) {
			const shifted = this.entries.shift();
			if (shifted) {
				this.currentBytes -= getUtf8Bytes(shifted.raw);
				if (!shifted.isGap) {
					evictedInStep += 1;
				}
			}
		}

		if (evictedInStep > 0) {
			this.totalEvictedCount += evictedInStep;
			this.updateEvictionNotice();
		}
	}

	private updateEvictionNotice(): void {
		if (this.totalEvictedCount === 0) return;

		const evictionText = tr(
			get(localeStore),
			`--- Вытеснено ${this.totalEvictedCount} старых строк (достигнут лимит буфера 2000 строк / 2 МиБ) ---`,
			`--- Evicted ${this.totalEvictedCount} older lines (buffer limit 2000 lines / 2 MiB reached) ---`
		);
		// Check if first entry is an eviction gap
		if (this.entries.length > 0 && this.entries[0].gapReason === 'buffer-eviction') {
			this.currentBytes -= getUtf8Bytes(this.entries[0].raw);
			this.entries[0].droppedLines = this.totalEvictedCount;
			this.entries[0].text = evictionText;
			this.entries[0].raw = `[buffer-eviction: ${this.totalEvictedCount} lines]`;
			this.currentBytes += getUtf8Bytes(this.entries[0].raw);
		} else {
			const noticeEntry: LogEntry = {
				id: this.nextId++,
				raw: `[buffer-eviction: ${this.totalEvictedCount} lines]`,
				text: evictionText,
				isGap: true,
				gapReason: 'buffer-eviction',
				droppedLines: this.totalEvictedCount
			};
			this.entries.unshift(noticeEntry);
			this.currentBytes += getUtf8Bytes(noticeEntry.raw);
		}
	}

	public pause(): void {
		if (!this.isPaused) {
			this.isPaused = true;
			this.pausedSnapshot = [...this.entries];
		}
	}

	public resume(): void {
		if (this.isPaused) {
			this.isPaused = false;
			this.pausedSnapshot = null;
		}
	}

	public clear(): void {
		this.entries = [];
		this.pausedSnapshot = null;
		this.currentBytes = 0;
		this.totalEvictedCount = 0;
	}

	public getVisibleEntries(): LogEntry[] {
		const source = this.isPaused && this.pausedSnapshot ? this.pausedSnapshot : this.entries;
		if (!this.filterQuery || this.filterQuery.trim() === '') {
			return source;
		}
		return source.filter((e) => matchesLogFilter(e, this.filterQuery));
	}

	public get totalCount(): number {
		return this.entries.length;
	}

	public get totalBytes(): number {
		return this.currentBytes;
	}

	public get currentNextId(): number {
		return this.nextId;
	}

	public snapshot(): LogEntry[] {
		return [...this.entries];
	}

	public restore(
		entries: LogEntry[],
		options?: {
			isPaused?: boolean;
			filterQuery?: string;
			showTimestamps?: boolean;
		}
	): void {
		this.entries = [...entries];

		// Enforce bounds upon restore
		this.currentBytes = this.entries.reduce((acc, e) => acc + getUtf8Bytes(e.raw), 0);
		while (
			this.entries.length > MAX_LINES ||
			(this.currentBytes > MAX_BYTES && this.entries.length > 1)
		) {
			const shifted = this.entries.shift();
			if (shifted) {
				this.currentBytes -= getUtf8Bytes(shifted.raw);
			}
		}

		// Recalculate nextId to be strictly greater than any restored entry.id
		let maxId = 0;
		for (const e of this.entries) {
			if (e.id > maxId) {
				maxId = e.id;
			}
		}
		this.nextId = maxId + 1;

		if (options) {
			if (options.isPaused !== undefined) this.isPaused = options.isPaused;
			if (options.filterQuery !== undefined) this.filterQuery = options.filterQuery;
			if (options.showTimestamps !== undefined) this.showTimestamps = options.showTimestamps;
		}

		if (this.isPaused) {
			this.pausedSnapshot = [...this.entries];
		} else {
			this.pausedSnapshot = null;
		}
	}
}

export interface CachedPodLogs {
	entries: LogEntry[];
	cleared: boolean;
	isPaused: boolean;
	filterQuery: string;
	showTimestamps: boolean;
	timestamp: number;
}

class LogLRUCache {
	private maxPods = 10;
	private cache = new Map<string, CachedPodLogs>();

	private makeKey(
		clusterId: string,
		namespace: string,
		name: string,
		uid: string,
		container: string
	): string {
		return `${clusterId}/${namespace}/${name}/${uid}/${container}`;
	}

	public get(
		clusterId: string,
		namespace: string,
		name: string,
		uid: string,
		container: string
	): CachedPodLogs | null {
		const key = this.makeKey(clusterId, namespace, name, uid, container);
		const found = this.cache.get(key);
		if (!found) return null;
		// Refresh in LRU
		this.cache.delete(key);
		this.cache.set(key, found);
		return found;
	}

	public set(
		clusterId: string,
		namespace: string,
		name: string,
		uid: string,
		container: string,
		entries: LogEntry[],
		cleared = false,
		meta?: {
			isPaused?: boolean;
			filterQuery?: string;
			showTimestamps?: boolean;
		}
	): void {
		const key = this.makeKey(clusterId, namespace, name, uid, container);
		if (this.cache.has(key)) {
			this.cache.delete(key);
		} else if (this.cache.size >= this.maxPods) {
			const oldest = this.cache.keys().next().value;
			if (oldest) {
				this.cache.delete(oldest);
			}
		}

		this.cache.set(key, {
			entries,
			cleared,
			isPaused: meta?.isPaused ?? false,
			filterQuery: meta?.filterQuery ?? '',
			showTimestamps: meta?.showTimestamps ?? true,
			timestamp: Date.now()
		});
	}

	public markCleared(
		clusterId: string,
		namespace: string,
		name: string,
		uid: string,
		container: string,
		meta?: {
			isPaused?: boolean;
			filterQuery?: string;
			showTimestamps?: boolean;
		}
	): void {
		this.set(clusterId, namespace, name, uid, container, [], true, meta);
	}

	public clearCluster(clusterId: string): void {
		const prefix = `${clusterId}/`;
		for (const key of this.cache.keys()) {
			if (key.startsWith(prefix)) {
				this.cache.delete(key);
			}
		}
	}

	public clearExceptCluster(clusterId: string): void {
		const prefix = `${clusterId}/`;
		for (const key of this.cache.keys()) {
			if (!key.startsWith(prefix)) {
				this.cache.delete(key);
			}
		}
	}
}

export const logLRUCache = new LogLRUCache();
