export type NextRunEstimate =
	| { kind: 'ok'; at: number; timeZone: string; assumedUtc: boolean }
	| { kind: 'suspended' }
	| { kind: 'unsupported'; reason: 'syntax' | 'invalid-timezone' | 'no-match' };

interface ParsedCron {
	minutes: Set<number>;
	hours: Set<number>;
	dom: Set<number>;
	months: Set<number>;
	dow: Set<number>;
	domWild: boolean;
	dowWild: boolean;
}

const MACROS: Record<string, string> = Object.assign(Object.create(null), {
	'@hourly': '0 * * * *',
	'@daily': '0 0 * * *',
	'@midnight': '0 0 * * *',
	'@weekly': '0 0 * * 0',
	'@monthly': '0 0 1 * *',
	'@yearly': '0 0 1 1 *',
	'@annually': '0 0 1 1 *'
});

const MONTH_NAMES: Record<string, number> = Object.assign(Object.create(null), {
	jan: 1, feb: 2, mar: 3, apr: 4, may: 5, jun: 6,
	jul: 7, aug: 8, sep: 9, oct: 10, nov: 11, dec: 12
});

const DOW_NAMES: Record<string, number> = Object.assign(Object.create(null), {
	sun: 0, mon: 1, tue: 2, wed: 3, thu: 4, fri: 5, sat: 6
});

const WEEKDAY_INDEX: Record<string, number> = Object.assign(Object.create(null), {
	Sun: 0, Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6
});

function hasOwn(obj: Record<string, unknown>, key: string): boolean {
	return Object.prototype.hasOwnProperty.call(obj, key);
}

function parseAtom(
	raw: string,
	min: number,
	max: number,
	names?: Record<string, number>,
	wrap7 = false
): number | null {
	const lowered = raw.toLowerCase();
	let value: number;
	if (names && hasOwn(names, lowered)) {
		value = names[lowered];
	} else if (/^\d+$/.test(lowered)) {
		value = Number(lowered);
	} else {
		return null;
	}
	if (wrap7 && value === 7) return 0;
	if (!Number.isInteger(value) || value < min || value > max) return null;
	return value;
}

function parseField(
	raw: string,
	min: number,
	max: number,
	names?: Record<string, number>,
	wrap7 = false,
	allowQuestion = false
): { values: Set<number>; wildcard: boolean } | null {
	const trimmed = raw.trim();
	if (!trimmed) return null;
	if (allowQuestion && trimmed === '?') {
		const values = new Set<number>();
		for (let v = min; v <= max; v += 1) {
			values.add(wrap7 && v === 7 ? 0 : v);
		}
		return { values, wildcard: true };
	}
	const wildcard = trimmed === '*';
	const values = new Set<number>();

	const parts = trimmed.split(',');
	for (const part of parts) {
		if (!part) return null;
		const slashParts = part.split('/');
		if (slashParts.length > 2) return null;
		const base = slashParts[0];
		const stepStr = slashParts[1];
		let step = 1;
		if (stepStr !== undefined) {
			if (!/^\d+$/.test(stepStr)) return null;
			step = Number(stepStr);
			if (!Number.isInteger(step) || step < 1 || step > max - min + 1) return null;
		}

		let start: number;
		let end: number;
		if (base === '*') {
			start = min;
			end = max;
		} else if (base.includes('-')) {
			const rangeParts = base.split('-');
			if (rangeParts.length !== 2) return null;
			const a = parseAtom(rangeParts[0], min, max, names, false);
			const b = parseAtom(rangeParts[1], min, max, names, false);
			if (a === null || b === null || a > b) return null;
			start = a;
			end = b;
		} else {
			const single = parseAtom(base, min, max, names, wrap7);
			if (single === null) return null;
			if (stepStr !== undefined) {
				start = single;
				end = max;
			} else {
				values.add(single);
				continue;
			}
		}

		for (let v = start; v <= end; v += step) {
			values.add(wrap7 && v === 7 ? 0 : v);
		}
	}

	if (values.size === 0) return null;
	return { values, wildcard };
}

function parseCronExpression(raw: string): ParsedCron | null {
	const trimmed = raw.trim();
	if (!trimmed) return null;
	const lower = trimmed.toLowerCase();
	const expanded = hasOwn(MACROS, lower) ? MACROS[lower] : trimmed;
	if (expanded.startsWith('@')) return null;

	const fields = expanded.split(/\s+/);
	if (fields.length !== 5) return null;

	const minF = parseField(fields[0], 0, 59);
	const hourF = parseField(fields[1], 0, 23);
	const domF = parseField(fields[2], 1, 31, undefined, false, true);
	const monF = parseField(fields[3], 1, 12, MONTH_NAMES);
	const dowF = parseField(fields[4], 0, 7, DOW_NAMES, true, true);

	if (!minF || !hourF || !domF || !monF || !dowF) return null;
	return {
		minutes: minF.values,
		hours: hourF.values,
		dom: domF.values,
		months: monF.values,
		dow: dowF.values,
		domWild: domF.wildcard,
		dowWild: dowF.wildcard
	};
}

function isValidTimeZone(tz: string): boolean {
	try {
		new Intl.DateTimeFormat('en-US', { timeZone: tz });
		return true;
	} catch {
		return false;
	}
}

interface LocalParts {
	year: number;
	month: number;
	day: number;
	hour: number;
	minute: number;
	dow: number;
}

function getLocalParts(ms: number, formatter: Intl.DateTimeFormat): LocalParts {
	const parts = formatter.formatToParts(new Date(ms));
	let year = 0;
	let month = 0;
	let day = 0;
	let hour = 0;
	let minute = 0;
	let dow = 0;
	for (const part of parts) {
		if (part.type === 'year') year = Number(part.value);
		else if (part.type === 'month') month = Number(part.value);
		else if (part.type === 'day') day = Number(part.value);
		else if (part.type === 'hour') hour = Number(part.value) % 24;
		else if (part.type === 'minute') minute = Number(part.value);
		else if (part.type === 'weekday') dow = WEEKDAY_INDEX[part.value] ?? 0;
	}
	return { year, month, day, hour, minute, dow };
}

function matchesDay(parsed: ParsedCron, dom: number, dow: number): boolean {
	const domMatch = parsed.dom.has(dom);
	const dowMatch = parsed.dow.has(dow);
	if (parsed.domWild && parsed.dowWild) return true;
	if (parsed.domWild) return dowMatch;
	if (parsed.dowWild) return domMatch;
	return domMatch || dowMatch;
}

export function estimateNextRun(
	schedule: string,
	timeZone: string,
	suspended: boolean,
	nowMs: number
): NextRunEstimate {
	if (suspended) return { kind: 'suspended' };

	const parsed = parseCronExpression(schedule);
	if (!parsed) return { kind: 'unsupported', reason: 'syntax' };

	const tzTrimmed = timeZone.trim();
	const assumedUtc = tzTrimmed === '';
	const effectiveTz = assumedUtc ? 'UTC' : tzTrimmed;
	if (!assumedUtc && !isValidTimeZone(effectiveTz)) {
		return { kind: 'unsupported', reason: 'invalid-timezone' };
	}

	const formatter = new Intl.DateTimeFormat('en-US', {
		timeZone: effectiveTz,
		year: 'numeric',
		month: '2-digit',
		day: '2-digit',
		hour: '2-digit',
		minute: '2-digit',
		weekday: 'short',
		hour12: false
	});

function advanceToNextDayStart(cursor: number, p: LocalParts, formatter: Intl.DateTimeFormat): number {
	const sameDay = (q: LocalParts) => q.year === p.year && q.month === p.month && q.day === p.day;
	// Jump roughly to local midnight of the next calendar day.
	let next = cursor + Math.max(1, (24 - p.hour) * 60 - p.minute) * 60_000;
	let q = getLocalParts(next, formatter);
	// If DST fall-back kept us on the same calendar day, step forward in 15-minute increments.
	let guard = 0;
	while (sameDay(q) && guard < 16) {
		guard += 1;
		next += 15 * 60_000;
		q = getLocalParts(next, formatter);
	}
	// If DST shifted forward or backward past the earliest valid minute of the new day, rewind safely.
	const targetY = q.year;
	const targetM = q.month;
	const targetD = q.day;
	const isTargetDay = (x: LocalParts) => x.year === targetY && x.month === targetM && x.day === targetD;
	guard = 0;
	while (guard < 16 && next - 60 * 60_000 > cursor) {
		const prev = getLocalParts(next - 60 * 60_000, formatter);
		if (isTargetDay(prev)) {
			next -= 60 * 60_000;
			q = prev;
			guard += 1;
		} else {
			break;
		}
	}
	guard = 0;
	while (guard < 60 && next - 60_000 > cursor) {
		const prev = getLocalParts(next - 60_000, formatter);
		if (isTargetDay(prev)) {
			next -= 60_000;
			guard += 1;
		} else {
			break;
		}
	}
	return next;
}

	// Start strictly at the next whole minute after nowMs.
	let cursor = (Math.floor(nowMs / 60_000) + 1) * 60_000;
	const maxMs = cursor + 4 * 366 * 24 * 60 * 60_000;
	let steps = 0;
	const maxSteps = 20_000;

	while (cursor <= maxMs && steps < maxSteps) {
		steps += 1;
		const p = getLocalParts(cursor, formatter);
		if (!parsed.months.has(p.month)) {
			if (p.day < 28) {
				cursor += (28 - p.day) * 24 * 60 * 60_000;
			} else {
				cursor = advanceToNextDayStart(cursor, p, formatter);
			}
			continue;
		}
		if (!matchesDay(parsed, p.day, p.dow)) {
			cursor = advanceToNextDayStart(cursor, p, formatter);
			continue;
		}
		if (!parsed.hours.has(p.hour)) {
			const toNextHourMin = Math.max(1, 60 - p.minute);
			cursor += toNextHourMin * 60_000;
			continue;
		}
		if (!parsed.minutes.has(p.minute)) {
			cursor += 60_000;
			continue;
		}
		return { kind: 'ok', at: cursor, timeZone: effectiveTz, assumedUtc };
	}

	return { kind: 'unsupported', reason: 'no-match' };
}

export function formatScheduleTime(ms: number, timeZone: string, loc: 'ru' | 'en'): string {
	if (!Number.isFinite(ms) || ms <= 0) return '—';
	const opts: Intl.DateTimeFormatOptions = {
		month: '2-digit',
		day: '2-digit',
		hour: '2-digit',
		minute: '2-digit',
		second: '2-digit',
		hour12: false
	};
	try {
		if (timeZone && isValidTimeZone(timeZone)) {
			opts.timeZone = timeZone;
		}
		return new Date(ms).toLocaleString(loc === 'en' ? 'en-US' : 'ru-RU', opts);
	} catch {
		return '—';
	}
}
