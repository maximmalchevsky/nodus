import { describe, it, expect, beforeEach } from 'vitest';
import {
	BoundedLogBuffer,
	logLRUCache,
	getUtf8Bytes,
	truncateLineUtf8,
	MAX_LINE_BYTES
} from '../lib/api/logBuffer';

describe('BoundedLogBuffer & UTF-8 / Unicode', () => {
	let buffer: BoundedLogBuffer;

	beforeEach(() => {
		buffer = new BoundedLogBuffer();
	});

	it('should calculate UTF-8 bytes correctly for Cyrillic and emojis', () => {
		// ASCII: 1 byte per char
		expect(getUtf8Bytes('abc')).toBe(3);
		// Cyrillic: 2 bytes per char
		expect(getUtf8Bytes('Привет')).toBe(12);
		// Emojis: 4 bytes per code point
		expect(getUtf8Bytes('🚀')).toBe(4);
	});

	it('should truncate lines exceeding 64 KiB without breaking UTF-8 code points', () => {
		// Repeat 4-byte emoji to exceed 64 KiB
		const emojiString = '🚀'.repeat(20000); // 80,000 bytes
		const truncated = truncateLineUtf8(emojiString);

		expect(getUtf8Bytes(truncated)).toBeLessThanOrEqual(MAX_LINE_BYTES);
		expect(truncated).toContain('[line truncated >64KiB]');
		// Verify valid UTF-8 string that doesn't end with broken surrogate code points
		expect(() => new TextEncoder().encode(truncated)).not.toThrow();
	});

	it('should add lines and parse RFC3339 timestamps', () => {
		buffer.addLines([
			'2026-11-12T12:00:00.000000000Z Starting server on port 8080',
			'Plain log message without timestamp'
		]);

		const visible = buffer.getVisibleEntries();
		expect(visible).toHaveLength(2);
		expect(visible[0].timestamp).toBe('2026-11-12T12:00:00.000000000Z');
		expect(visible[0].text).toBe('Starting server on port 8080');
		expect(visible[1].timestamp).toBeUndefined();
		expect(visible[1].text).toBe('Plain log message without timestamp');
	});

	it('should strictly bound buffer to max 2000 lines and mark evicted lines', () => {
		const lines = Array.from({ length: 2500 }, (_, i) => `line ${i + 1}`);
		buffer.addLines(lines);

		expect(buffer.totalCount).toBeLessThanOrEqual(2001); // 2000 lines + eviction notice
		const visible = buffer.getVisibleEntries();
		// First entry should be eviction notice
		expect(visible[0].isGap).toBe(true);
		expect(visible[0].gapReason).toBe('buffer-eviction');
		expect(visible[0].droppedLines).toBe(500);
		expect(visible[0].text).toContain('Вытеснено 500 старых строк');
	});

	it('should recalculate nextId on restore so subsequent addLines does not produce duplicate IDs', () => {
		const restoredEntries = [
			{ id: 10, raw: 'log 10', text: 'log 10' },
			{ id: 25, raw: 'log 25', text: 'log 25' }
		];

		const freshBuffer = new BoundedLogBuffer();
		freshBuffer.restore(restoredEntries);

		expect(freshBuffer.currentNextId).toBe(26);

		freshBuffer.addLines(['new line']);
		const visible = freshBuffer.getVisibleEntries();
		expect(visible).toHaveLength(3);
		expect(visible[2].id).toBe(26); // strictly greater than 25, no duplicate!
		expect(visible[2].text).toBe('new line');
	});

	it('should freeze visible output on pause and resume without losing data', () => {
		buffer.addLines(['line 1', 'line 2']);
		expect(buffer.getVisibleEntries()).toHaveLength(2);

		buffer.pause();
		expect(buffer.isPaused).toBe(true);

		buffer.addLines(['line 3', 'line 4']);
		expect(buffer.getVisibleEntries()).toHaveLength(2);

		buffer.resume();
		expect(buffer.isPaused).toBe(false);
		expect(buffer.getVisibleEntries()).toHaveLength(4);
	});

	it('should filter lines by search query without mutating buffer', () => {
		buffer.addLines([
			'ERROR: connection refused',
			'INFO: request handled 200 OK',
			'ERROR: out of memory'
		]);

		buffer.filterQuery = 'error';
		const filtered = buffer.getVisibleEntries();
		expect(filtered).toHaveLength(2);
		expect(filtered[0].text).toContain('connection refused');
		expect(filtered[1].text).toContain('out of memory');

		buffer.filterQuery = '';
		expect(buffer.getVisibleEntries()).toHaveLength(3);
	});

	it('should record explicit gap entries', () => {
		buffer.addLines(['line 1']);
		buffer.addGap(15, 'overflow');

		const visible = buffer.getVisibleEntries();
		expect(visible).toHaveLength(2);
		expect(visible[1].isGap).toBe(true);
		expect(visible[1].droppedLines).toBe(15);
		expect(visible[1].text).toContain('Пропущено 15 строк');
	});

	it('should clear buffer completely', () => {
		buffer.addLines(['line 1', 'line 2']);
		buffer.clear();
		expect(buffer.totalCount).toBe(0);
		expect(buffer.totalBytes).toBe(0);
		expect(buffer.getVisibleEntries()).toHaveLength(0);
	});
});

describe('LogLRUCache & UID Isolation', () => {
	it('should isolate cache entries by pod UID even if name and namespace match', () => {
		const oldEntries = [{ id: 1, raw: 'old pod log', text: 'old pod log' }];
		logLRUCache.set('c1', 'default', 'api-pod', 'uid-1111', 'app', oldEntries);

		// Recreated pod with new UID
		const cachedForNewUid = logLRUCache.get('c1', 'default', 'api-pod', 'uid-2222', 'app');
		expect(cachedForNewUid).toBeNull();

		// Old UID still accesses its own cache
		const cachedForOldUid = logLRUCache.get('c1', 'default', 'api-pod', 'uid-1111', 'app');
		expect(cachedForOldUid?.entries).toHaveLength(1);
		expect(cachedForOldUid?.entries[0].text).toBe('old pod log');
	});

	it('should record cleared empty marker and preserve UI state', () => {
		logLRUCache.markCleared('c1', 'default', 'my-pod', 'uid-3333', 'worker', {
			isPaused: true,
			filterQuery: 'warn',
			showTimestamps: false
		});

		const cached = logLRUCache.get('c1', 'default', 'my-pod', 'uid-3333', 'worker');
		expect(cached).not.toBeNull();
		expect(cached?.cleared).toBe(true);
		expect(cached?.entries).toHaveLength(0);
		expect(cached?.isPaused).toBe(true);
		expect(cached?.filterQuery).toBe('warn');
		expect(cached?.showTimestamps).toBe(false);
	});
});
