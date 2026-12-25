export type YamlTokenKind =
	| 'plain'
	| 'comment'
	| 'key'
	| 'string'
	| 'number'
	| 'boolean'
	| 'null'
	| 'punctuation'
	| 'directive';

export interface YamlToken {
	kind: YamlTokenKind;
	text: string;
}

export interface YamlMatchRange {
	start: number;
	end: number;
}

export type YamlDisplayPiece =
	| { matchIndex: null; kind: YamlTokenKind; text: string }
	| { matchIndex: number; tokens: YamlToken[] };

export type YamlDiffLineType = 'context' | 'added' | 'removed';

export interface YamlDiffLine {
	type: YamlDiffLineType;
	text: string;
	leftLine: number | null;
	rightLine: number | null;
}

export interface YamlDiffHunk {
	leftStart: number;
	leftCount: number;
	rightStart: number;
	rightCount: number;
	lines: YamlDiffLine[];
}

export interface YamlDiffOptions {
	contextLines?: number;
	maxChars?: number;
	maxLines?: number;
	maxEditDistance?: number;
	maxTraceCells?: number;
}

export type YamlDiffResult =
	| {
			status: 'equal';
			hunks: [];
			addedCount: 0;
			removedCount: 0;
			contextCount: 0;
			leftLineCount: number;
			rightLineCount: number;
	  }
	| {
			status: 'changed';
			hunks: YamlDiffHunk[];
			addedCount: number;
			removedCount: number;
			contextCount: number;
			leftLineCount: number;
			rightLineCount: number;
	  }
	| {
			status: 'too-large';
			reason: 'char-limit' | 'line-limit' | 'edit-limit';
			limit: number;
			actual: number;
			leftLineCount: number | null;
			rightLineCount: number | null;
			hunks: [];
			addedCount: 0;
			removedCount: 0;
			contextCount: 0;
	  };

export const DEFAULT_MAX_HIGHLIGHT_CHARS = 256 * 1024;
export const DEFAULT_MAX_DIFF_CHARS = 512 * 1024;
export const DEFAULT_MAX_DIFF_LINES = 4000;
export const DEFAULT_MAX_EDIT_DISTANCE = 1000;
export const DEFAULT_MAX_TRACE_CELLS = 1_500_000;
export const DEFAULT_DIFF_CONTEXT_LINES = 3;

const BLOCK_SCALAR_RE = /^([|>])(?:([+-])([1-9])?|([1-9])([+-])?)?(?=$|[ \t])/;
const DOC_MARKER_RE = /^(?:---|\.\.\.)(?=$|[ \t])/;
const NUMBER_DECIMAL_RE = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/;
const NUMBER_HEX_RE = /^0x[0-9a-fA-F]+$/;
const NUMBER_OCT_RE = /^0o[0-7]+$/;
const NUMBER_INF_RE = /^[+-]?\.(?:inf|Inf|INF)$/;
const NUMBER_NAN_RE = /^\.(?:nan|NaN|NAN)$/;

function appendToken(out: YamlToken[], kind: YamlTokenKind, text: string): void {
	if (!text) return;
	const prev = out[out.length - 1];
	if (prev && prev.kind === kind) {
		prev.text += text;
	} else {
		out.push({ kind, text });
	}
}

function isHorizWs(ch: string): boolean {
	return ch === ' ' || ch === '\t';
}

function isFlowDelim(ch: string): boolean {
	return ch === '{' || ch === '}' || ch === '[' || ch === ']' || ch === ',';
}

function countLeadingSpaces(line: string): number {
	let i = 0;
	while (i < line.length && line.charCodeAt(i) === 32) {
		i++;
	}
	return i;
}

function isBlankLine(line: string): boolean {
	for (let i = 0; i < line.length; i++) {
		const ch = line.charCodeAt(i);
		if (ch !== 32 && ch !== 9) return false;
	}
	return true;
}

function splitRawLines(text: string): { content: string; eol: string }[] {
	const lines: { content: string; eol: string }[] = [];
	let start = 0;
	const len = text.length;
	for (let i = 0; i < len; i++) {
		const ch = text.charCodeAt(i);
		if (ch === 10) {
			lines.push({ content: text.slice(start, i), eol: '\n' });
			start = i + 1;
		} else if (ch === 13) {
			if (i + 1 < len && text.charCodeAt(i + 1) === 10) {
				lines.push({ content: text.slice(start, i), eol: '\r\n' });
				i++;
			} else {
				lines.push({ content: text.slice(start, i), eol: '\r' });
			}
			start = i + 1;
		}
	}
	if (start < len) {
		lines.push({ content: text.slice(start), eol: '' });
	}
	return lines;
}

function scanQuotedString(content: string, start: number): number {
	const quote = content[start];
	const len = content.length;
	let i = start + 1;
	if (quote === '"') {
		while (i < len) {
			const ch = content[i];
			if (ch === '\\') {
				i += 2;
				continue;
			}
			if (ch === '"') {
				return i + 1;
			}
			i++;
		}
		return len;
	}
	while (i < len) {
		const ch = content[i];
		if (ch === "'") {
			if (i + 1 < len && content[i + 1] === "'") {
				i += 2;
				continue;
			}
			return i + 1;
		}
		i++;
	}
	return len;
}

function findQuotedKeyColon(
	content: string,
	start: number,
	allowFlowTerminator = false
): { quoteEnd: number; colonIdx: number } | null {
	const len = content.length;
	const quote = content[start];
	if (quote !== '"' && quote !== "'") return null;
	const quoteEnd = scanQuotedString(content, start);
	if (quoteEnd === start + 1 || quoteEnd > len || content[quoteEnd - 1] !== quote) {
		return null;
	}
	let j = quoteEnd;
	while (j < len && isHorizWs(content[j])) j++;
	if (j >= len || content[j] !== ':') return null;
	const next = j + 1 < len ? content[j + 1] : '';
	if (next === '' || isHorizWs(next) || (allowFlowTerminator && isFlowDelim(next))) {
		return { quoteEnd, colonIdx: j };
	}
	return null;
}

function findUnquotedKeyColon(content: string, start: number): number {
	const len = content.length;
	if (start >= len) return -1;
	const first = content[start];
	if (
		first === '#' ||
		first === '{' ||
		first === '[' ||
		first === '}' ||
		first === ']' ||
		first === ',' ||
		first === '&' ||
		first === '*' ||
		first === '!' ||
		first === '|' ||
		first === '>' ||
		first === '?' ||
		first === ':' ||
		first === '"' ||
		first === "'"
	) {
		return -1;
	}
	for (let i = start; i < len; i++) {
		const ch = content[i];
		if (isHorizWs(ch) && i + 1 < len && content[i + 1] === '#') {
			return -1;
		}
		if (ch === ':') {
			if (i + 1 === len || isHorizWs(content[i + 1])) {
				return i;
			}
		}
	}
	return -1;
}

function classifyScalar(rawTrimmed: string): YamlTokenKind {
	if (rawTrimmed === 'null' || rawTrimmed === '~' || rawTrimmed === 'Null' || rawTrimmed === 'NULL') {
		return 'null';
	}
	if (
		rawTrimmed === 'true' ||
		rawTrimmed === 'false' ||
		rawTrimmed === 'True' ||
		rawTrimmed === 'False' ||
		rawTrimmed === 'TRUE' ||
		rawTrimmed === 'FALSE'
	) {
		return 'boolean';
	}
	if (
		NUMBER_DECIMAL_RE.test(rawTrimmed) ||
		NUMBER_HEX_RE.test(rawTrimmed) ||
		NUMBER_OCT_RE.test(rawTrimmed) ||
		NUMBER_INF_RE.test(rawTrimmed) ||
		NUMBER_NAN_RE.test(rawTrimmed)
	) {
		return 'number';
	}
	return 'plain';
}

function tokenizeValue(
	content: string,
	start: number,
	push: (kind: YamlTokenKind, text: string) => void
): void {
	const len = content.length;
	const flowStack: ('map' | 'seq')[] = [];
	let i = start;

	while (i < len) {
		const wsStart = i;
		while (i < len && isHorizWs(content[i])) i++;
		if (i > wsStart) {
			push('plain', content.slice(wsStart, i));
		}
		if (i >= len) break;

		const ch = content[i];
		const prevIsBoundary =
			i === start ||
			isHorizWs(content[i - 1]) ||
			(flowStack.length > 0 && (content[i - 1] === '{' || content[i - 1] === '[' || content[i - 1] === ','));

		if (ch === '#' && (i === start || isHorizWs(content[i - 1]))) {
			push('comment', content.slice(i));
			break;
		}

		if (ch === '"' || ch === "'") {
			if (flowStack[flowStack.length - 1] === 'map') {
				const qKey = findQuotedKeyColon(content, i, true);
				if (qKey) {
					push('key', content.slice(i, qKey.quoteEnd));
					if (qKey.colonIdx > qKey.quoteEnd) {
						push('plain', content.slice(qKey.quoteEnd, qKey.colonIdx));
					}
					push('punctuation', ':');
					i = qKey.colonIdx + 1;
					continue;
				}
			}
			const qEnd = scanQuotedString(content, i);
			push('string', content.slice(i, qEnd));
			i = qEnd;
			continue;
		}

		if (ch === '{') {
			push('punctuation', '{');
			flowStack.push('map');
			i++;
			continue;
		}
		if (ch === '[') {
			push('punctuation', '[');
			flowStack.push('seq');
			i++;
			continue;
		}
		if (flowStack.length > 0 && ch === '}') {
			push('punctuation', '}');
			if (flowStack[flowStack.length - 1] === 'map') flowStack.pop();
			i++;
			continue;
		}
		if (flowStack.length > 0 && ch === ']') {
			push('punctuation', ']');
			if (flowStack[flowStack.length - 1] === 'seq') flowStack.pop();
			i++;
			continue;
		}
		if (flowStack.length > 0 && ch === ',') {
			push('punctuation', ',');
			i++;
			continue;
		}
		if (flowStack.length > 0 && ch === ':') {
			const next = i + 1 < len ? content[i + 1] : '';
			if (next === '' || isHorizWs(next) || isFlowDelim(next)) {
				push('punctuation', ':');
				i++;
				continue;
			}
		}

		if (
			prevIsBoundary &&
			(ch === '&' || ch === '*') &&
			i + 1 < len &&
			/[A-Za-z0-9_]/.test(content[i + 1])
		) {
			let j = i + 1;
			while (j < len && !isHorizWs(content[j]) && !isFlowDelim(content[j])) j++;
			push('directive', content.slice(i, j));
			i = j;
			continue;
		}

		if (prevIsBoundary && ch === '!' && i + 1 < len && !isHorizWs(content[i + 1])) {
			let j = i + 1;
			while (j < len && !isHorizWs(content[j]) && !isFlowDelim(content[j])) j++;
			push('directive', content.slice(i, j));
			i = j;
			continue;
		}

		// Plain scalar chunk
		const scalarStart = i;
		let hitFlowMapColon = false;
		const inFlow = flowStack.length > 0;
		const inFlowMap = flowStack[flowStack.length - 1] === 'map';

		while (i < len) {
			const cur = content[i];
			if (cur === '#' && i > scalarStart && isHorizWs(content[i - 1])) {
				break;
			}
			if (inFlow && isFlowDelim(cur)) {
				break;
			}
			if (inFlow && cur === ':') {
				const next = i + 1 < len ? content[i + 1] : '';
				if (next === '' || isHorizWs(next) || isFlowDelim(next)) {
					if (inFlowMap) {
						hitFlowMapColon = true;
					}
					break;
				}
			}
			i++;
		}

		if (i === scalarStart) {
			push('plain', content[i]);
			i++;
			continue;
		}

		const chunk = content.slice(scalarStart, i);
		let trimEnd = chunk.length;
		while (trimEnd > 0 && isHorizWs(chunk[trimEnd - 1])) trimEnd--;
		const body = chunk.slice(0, trimEnd);
		const trail = chunk.slice(trimEnd);

		if (hitFlowMapColon) {
			push('key', body);
			if (trail) push('plain', trail);
			push('punctuation', ':');
			i++;
		} else {
			push(classifyScalar(body), body);
			if (trail) push('plain', trail);
		}
	}
}

function parseBlockScalarHeader(
	content: string,
	start: number,
	parentIndent: number
): { indicatorLen: number; minIndent: number | null } | null {
	const match = BLOCK_SCALAR_RE.exec(content.slice(start));
	if (!match) return null;
	const digitStr = match[3] || match[4] || '';
	const explicitIndent = digitStr ? Number(digitStr) : null;
	return {
		indicatorLen: match[0].length,
		minIndent: explicitIndent !== null ? parentIndent + explicitIndent : null
	};
}

/**
 * Lightweight, allocation-conscious YAML syntax tokenizer.
 * Guarantees exact preservation of raw input text and performs no HTML generation.
 */
export function tokenizeYaml(text: string, maxChars = DEFAULT_MAX_HIGHLIGHT_CHARS): YamlToken[] {
	if (!text) return [];
	const limit = Math.max(0, Math.floor(maxChars));
	if (text.length > limit) {
		return [{ kind: 'plain', text }];
	}

	const tokens: YamlToken[] = [];
	const push = (kind: YamlTokenKind, slice: string) => appendToken(tokens, kind, slice);
	const rawLines = splitRawLines(text);
	let blockScalar: { parentIndent: number; minIndent: number | null } | null = null;

	for (const { content, eol } of rawLines) {
		if (blockScalar !== null) {
			if (isBlankLine(content)) {
				push('string', content);
				push('plain', eol);
				continue;
			}
			const lineIndent = countLeadingSpaces(content);
			if (blockScalar.minIndent !== null) {
				if (lineIndent >= blockScalar.minIndent) {
					push('string', content);
					push('plain', eol);
					continue;
				}
				blockScalar = null;
			} else if (lineIndent > blockScalar.parentIndent) {
				blockScalar.minIndent = lineIndent;
				push('string', content);
				push('plain', eol);
				continue;
			} else {
				blockScalar = null;
			}
		}

		const len = content.length;
		let pos = 0;
		while (pos < len && isHorizWs(content[pos])) pos++;
		if (pos > 0) {
			push('plain', content.slice(0, pos));
		}
		if (pos >= len) {
			push('plain', eol);
			continue;
		}

		if (content[pos] === '#') {
			push('comment', content.slice(pos));
			push('plain', eol);
			continue;
		}

		if (pos === 0 && content[0] === '%') {
			push('directive', content);
			push('plain', eol);
			continue;
		}

		if (pos === 0 && DOC_MARKER_RE.test(content)) {
			push('directive', content.slice(0, 3));
			tokenizeValue(content, 3, push);
			push('plain', eol);
			continue;
		}

		let effectiveIndent = pos;
		let lastDashIndent = -1;
		while (
			pos < len &&
			content[pos] === '-' &&
			(pos + 1 === len || isHorizWs(content[pos + 1]))
		) {
			lastDashIndent = pos;
			push('punctuation', '-');
			pos++;
			const wsStart = pos;
			while (pos < len && isHorizWs(content[pos])) pos++;
			if (pos > wsStart) {
				push('plain', content.slice(wsStart, pos));
			}
			effectiveIndent = pos;
		}

		if (pos >= len) {
			push('plain', eol);
			continue;
		}

		if (content[pos] === '#') {
			push('comment', content.slice(pos));
			push('plain', eol);
			continue;
		}

		// Mapping key check (quoted or unquoted)
		let colonIdx = -1;
		const qKey = findQuotedKeyColon(content, pos, false);
		if (qKey) {
			push('key', content.slice(pos, qKey.quoteEnd));
			if (qKey.colonIdx > qKey.quoteEnd) {
				push('plain', content.slice(qKey.quoteEnd, qKey.colonIdx));
			}
			push('punctuation', ':');
			colonIdx = qKey.colonIdx;
		} else {
			const uColon = findUnquotedKeyColon(content, pos);
			if (uColon !== -1) {
				let keyEnd = uColon;
				while (keyEnd > pos && isHorizWs(content[keyEnd - 1])) keyEnd--;
				push('key', content.slice(pos, keyEnd));
				if (uColon > keyEnd) {
					push('plain', content.slice(keyEnd, uColon));
				}
				push('punctuation', ':');
				colonIdx = uColon;
			}
		}

		if (colonIdx !== -1) {
			let valPos = colonIdx + 1;
			const wsStart = valPos;
			while (valPos < len && isHorizWs(content[valPos])) valPos++;
			if (valPos > wsStart) {
				push('plain', content.slice(wsStart, valPos));
			}
			if (valPos < len) {
				const header = parseBlockScalarHeader(content, valPos, effectiveIndent);
				if (header) {
					push('punctuation', content.slice(valPos, valPos + header.indicatorLen));
					tokenizeValue(content, valPos + header.indicatorLen, push);
					blockScalar = {
						parentIndent: effectiveIndent,
						minIndent: header.minIndent
					};
				} else {
					tokenizeValue(content, valPos, push);
				}
			}
			push('plain', eol);
			continue;
		}

		const blockParent = lastDashIndent !== -1 ? lastDashIndent : pos;
		const header = parseBlockScalarHeader(content, pos, blockParent);
		if (header) {
			push('punctuation', content.slice(pos, pos + header.indicatorLen));
			tokenizeValue(content, pos + header.indicatorLen, push);
			blockScalar = {
				parentIndent: blockParent,
				minIndent: header.minIndent
			};
		} else {
			tokenizeValue(content, pos, push);
		}
		push('plain', eol);
	}

	return tokens;
}

/**
 * Merges syntax tokens with sorted, non-overlapping search match ranges while preserving
 * exact raw text and grouping each match into a single display piece.
 */
export function mergeTokensWithMatches(
	tokens: readonly YamlToken[],
	matches: readonly YamlMatchRange[],
	windowStart = 0,
	windowEnd = matches.length
): YamlDisplayPiece[] {
	const out: YamlDisplayPiece[] = [];
	const pushPlain = (kind: YamlTokenKind, text: string) => {
		if (!text) return;
		const prev = out[out.length - 1];
		if (prev && prev.matchIndex === null && prev.kind === kind) {
			prev.text += text;
		} else {
			out.push({ matchIndex: null, kind, text });
		}
	};

	const safeStart = Math.max(0, Math.min(matches.length, windowStart));
	const safeEnd = Math.max(safeStart, Math.min(matches.length, windowEnd));

	let tokIdx = 0;
	let posInTok = 0;
	let globalPos = 0;

	const consumeUntil = (targetEnd: number, onChunk: (kind: YamlTokenKind, text: string) => void) => {
		while (tokIdx < tokens.length && globalPos < targetEnd) {
			const tok = tokens[tokIdx];
			const remaining = tok.text.length - posInTok;
			if (remaining <= 0) {
				tokIdx++;
				posInTok = 0;
				continue;
			}
			const take = Math.min(remaining, targetEnd - globalPos);
			onChunk(tok.kind, tok.text.slice(posInTok, posInTok + take));
			posInTok += take;
			globalPos += take;
			if (posInTok >= tok.text.length) {
				tokIdx++;
				posInTok = 0;
			}
		}
	};

	for (let i = safeStart; i < safeEnd; i++) {
		const m = matches[i];
		if (m.end <= m.start || m.end <= globalPos) continue;
		const mStart = Math.max(m.start, globalPos);
		if (mStart > globalPos) {
			consumeUntil(mStart, pushPlain);
		}
		const matchTokens: YamlToken[] = [];
		consumeUntil(m.end, (kind, text) => appendToken(matchTokens, kind, text));
		if (matchTokens.length > 0) {
			out.push({ matchIndex: i, tokens: matchTokens });
		}
	}

	consumeUntil(Number.POSITIVE_INFINITY, pushPlain);
	return out;
}

function splitLinesBounded(
	text: string,
	maxLines: number
): { lines: string[]; exceeded: boolean; count: number } {
	if (!text) return { lines: [], exceeded: false, count: 0 };
	const lines: string[] = [];
	let start = 0;
	const len = text.length;
	for (let i = 0; i < len; i++) {
		const ch = text.charCodeAt(i);
		if (ch === 10 || ch === 13) {
			lines.push(text.slice(start, i));
			if (ch === 13 && i + 1 < len && text.charCodeAt(i + 1) === 10) {
				i++;
			}
			start = i + 1;
			if (lines.length > maxLines) {
				return { lines: [], exceeded: true, count: lines.length };
			}
		}
	}
	if (start < len) {
		lines.push(text.slice(start));
		if (lines.length > maxLines) {
			return { lines: [], exceeded: true, count: lines.length };
		}
	}
	return { lines, exceeded: false, count: lines.length };
}

/**
 * Splits YAML text into normalized lines (handling LF, CRLF, CR and dropping one trailing terminator).
 */
export function splitYamlLines(text: string): string[] {
	return splitLinesBounded(text, Number.POSITIVE_INFINITY).lines;
}

type MyersOp =
	| { type: 'context'; aIdx: number; bIdx: number }
	| { type: 'removed'; aIdx: number }
	| { type: 'added'; bIdx: number };

function runBoundedMyers(
	aIds: Int32Array,
	bIds: Int32Array,
	maxEditDistance: number,
	maxTraceCells: number
):
	| { ok: true; ops: MyersOp[] }
	| { ok: false; limit: number; actual: number } {
	const n = aIds.length;
	const m = bIds.length;
	const maxPossibleD = n + m;
	const limitD = Math.min(maxPossibleD, maxEditDistance);
	const v = new Int32Array(2 * limitD + 3);
	const offset = limitD + 1;
	const trace: Int32Array[] = [];
	let traceCells = 0;
	let foundD = -1;

	for (let d = 0; d <= limitD; d++) {
		for (let k = -d; k <= d; k += 2) {
			let x: number;
			if (k === -d || (k !== d && v[offset + k - 1] < v[offset + k + 1])) {
				x = v[offset + k + 1];
			} else {
				x = v[offset + k - 1] + 1;
			}
			let y = x - k;
			while (x < n && y < m && aIds[x] === bIds[y]) {
				x++;
				y++;
			}
			v[offset + k] = x;
			if (x === n && y === m) {
				foundD = d;
				break;
			}
		}
		if (foundD !== -1) break;
		if (d === limitD) {
			return { ok: false, limit: maxEditDistance, actual: maxEditDistance + 1 };
		}
		const snapLen = 2 * d + 1;
		if (traceCells + snapLen > maxTraceCells) {
			return { ok: false, limit: maxTraceCells, actual: traceCells + snapLen };
		}
		const snap = new Int32Array(snapLen);
		snap.set(v.subarray(offset - d, offset + d + 1));
		trace.push(snap);
		traceCells += snapLen;
	}

	const ops: MyersOp[] = [];
	let x = n;
	let y = m;

	for (let curD = foundD; curD > 0; curD--) {
		const prev = trace[curD - 1];
		const prevOffset = curD - 1;
		const k = x - y;
		const prevK =
			k === -curD || (k !== curD && prev[prevOffset + k - 1] < prev[prevOffset + k + 1])
				? k + 1
				: k - 1;
		const prevX = prev[prevOffset + prevK];
		const prevY = prevX - prevK;

		while (x > prevX && y > prevY) {
			ops.push({ type: 'context', aIdx: x - 1, bIdx: y - 1 });
			x--;
			y--;
		}
		if (x === prevX) {
			ops.push({ type: 'added', bIdx: y - 1 });
			y--;
		} else {
			ops.push({ type: 'removed', aIdx: x - 1 });
			x--;
		}
	}

	while (x > 0 && y > 0) {
		ops.push({ type: 'context', aIdx: x - 1, bIdx: y - 1 });
		x--;
		y--;
	}

	ops.reverse();
	return { ok: true, ops };
}

function buildHunks(allLines: YamlDiffLine[], contextLines: number): {
	hunks: YamlDiffHunk[];
	addedCount: number;
	removedCount: number;
	contextCount: number;
} {
	const changedIndices: number[] = [];
	let addedCount = 0;
	let removedCount = 0;
	for (let i = 0; i < allLines.length; i++) {
		const type = allLines[i].type;
		if (type === 'added') {
			addedCount++;
			changedIndices.push(i);
		} else if (type === 'removed') {
			removedCount++;
			changedIndices.push(i);
		}
	}

	if (changedIndices.length === 0) {
		return { hunks: [], addedCount: 0, removedCount: 0, contextCount: 0 };
	}

	const ranges: [number, number][] = [];
	for (const idx of changedIndices) {
		const start = Math.max(0, idx - contextLines);
		const end = Math.min(allLines.length - 1, idx + contextLines);
		const last = ranges[ranges.length - 1];
		if (last && start <= last[1] + 1) {
			last[1] = Math.max(last[1], end);
		} else {
			ranges.push([start, end]);
		}
	}

	const hunks: YamlDiffHunk[] = [];
	let contextCount = 0;

	for (const [start, end] of ranges) {
		const lines = allLines.slice(start, end + 1);
		let leftCount = 0;
		let rightCount = 0;
		let leftStart: number | null = null;
		let rightStart: number | null = null;

		for (const line of lines) {
			if (line.leftLine !== null) {
				if (leftStart === null) leftStart = line.leftLine;
				leftCount++;
			}
			if (line.rightLine !== null) {
				if (rightStart === null) rightStart = line.rightLine;
				rightCount++;
			}
			if (line.type === 'context') {
				contextCount++;
			}
		}

		if (leftStart === null) {
			let prevLeft = 0;
			for (let j = start - 1; j >= 0; j--) {
				if (allLines[j].leftLine !== null) {
					prevLeft = allLines[j].leftLine!;
					break;
				}
			}
			leftStart = prevLeft;
		}
		if (rightStart === null) {
			let prevRight = 0;
			for (let j = start - 1; j >= 0; j--) {
				if (allLines[j].rightLine !== null) {
					prevRight = allLines[j].rightLine!;
					break;
				}
			}
			rightStart = prevRight;
		}

		hunks.push({
			leftStart,
			leftCount,
			rightStart,
			rightCount,
			lines
		});
	}

	return { hunks, addedCount, removedCount, contextCount };
}

/**
 * Computes a bounded unified-style line diff between two YAML strings.
 * Uses prefix/suffix trimming, integer line interning, and Myers O((N+M)D) bounded by
 * char, line, edit-distance, and trace-cell limits.
 */
export function computeYamlDiff(
	leftText: string,
	rightText: string,
	options: YamlDiffOptions = {}
): YamlDiffResult {
	const contextLines = Math.max(0, Math.floor(options.contextLines ?? DEFAULT_DIFF_CONTEXT_LINES));
	const maxChars = Math.max(0, Math.floor(options.maxChars ?? DEFAULT_MAX_DIFF_CHARS));
	const maxLines = Math.max(0, Math.floor(options.maxLines ?? DEFAULT_MAX_DIFF_LINES));
	const maxEditDistance = Math.max(
		0,
		Math.floor(options.maxEditDistance ?? DEFAULT_MAX_EDIT_DISTANCE)
	);
	const maxTraceCells = Math.max(0, Math.floor(options.maxTraceCells ?? DEFAULT_MAX_TRACE_CELLS));

	const maxActualChars = Math.max(leftText.length, rightText.length);
	if (maxActualChars > maxChars) {
		return {
			status: 'too-large',
			reason: 'char-limit',
			limit: maxChars,
			actual: maxActualChars,
			leftLineCount: null,
			rightLineCount: null,
			hunks: [],
			addedCount: 0,
			removedCount: 0,
			contextCount: 0
		};
	}

	const leftSplit = splitLinesBounded(leftText, maxLines);
	if (leftSplit.exceeded) {
		return {
			status: 'too-large',
			reason: 'line-limit',
			limit: maxLines,
			actual: leftSplit.count,
			leftLineCount: leftSplit.count,
			rightLineCount: null,
			hunks: [],
			addedCount: 0,
			removedCount: 0,
			contextCount: 0
		};
	}

	const rightSplit = splitLinesBounded(rightText, maxLines);
	if (rightSplit.exceeded) {
		return {
			status: 'too-large',
			reason: 'line-limit',
			limit: maxLines,
			actual: rightSplit.count,
			leftLineCount: leftSplit.count,
			rightLineCount: rightSplit.count,
			hunks: [],
			addedCount: 0,
			removedCount: 0,
			contextCount: 0
		};
	}

	const leftLines = leftSplit.lines;
	const rightLines = rightSplit.lines;
	const leftLen = leftLines.length;
	const rightLen = rightLines.length;

	let prefix = 0;
	const minLen = Math.min(leftLen, rightLen);
	while (prefix < minLen && leftLines[prefix] === rightLines[prefix]) {
		prefix++;
	}

	if (prefix === leftLen && prefix === rightLen) {
		return {
			status: 'equal',
			hunks: [],
			addedCount: 0,
			removedCount: 0,
			contextCount: 0,
			leftLineCount: leftLen,
			rightLineCount: rightLen
		};
	}

	let suffix = 0;
	const maxSuffix = Math.min(leftLen - prefix, rightLen - prefix);
	while (
		suffix < maxSuffix &&
		leftLines[leftLen - 1 - suffix] === rightLines[rightLen - 1 - suffix]
	) {
		suffix++;
	}

	const midLeftLen = leftLen - prefix - suffix;
	const midRightLen = rightLen - prefix - suffix;

	const allLines: YamlDiffLine[] = [];
	for (let i = 0; i < prefix; i++) {
		allLines.push({
			type: 'context',
			text: leftLines[i],
			leftLine: i + 1,
			rightLine: i + 1
		});
	}

	if (midLeftLen === 0) {
		for (let i = 0; i < midRightLen; i++) {
			allLines.push({
				type: 'added',
				text: rightLines[prefix + i],
				leftLine: null,
				rightLine: prefix + i + 1
			});
		}
	} else if (midRightLen === 0) {
		for (let i = 0; i < midLeftLen; i++) {
			allLines.push({
				type: 'removed',
				text: leftLines[prefix + i],
				leftLine: prefix + i + 1,
				rightLine: null
			});
		}
	} else {
		const idMap = new Map<string, number>();
		let nextId = 1;
		const intern = (line: string): number => {
			let id = idMap.get(line);
			if (id === undefined) {
				id = nextId++;
				idMap.set(line, id);
			}
			return id;
		};

		const aIds = new Int32Array(midLeftLen);
		for (let i = 0; i < midLeftLen; i++) {
			aIds[i] = intern(leftLines[prefix + i]);
		}
		const bIds = new Int32Array(midRightLen);
		for (let i = 0; i < midRightLen; i++) {
			bIds[i] = intern(rightLines[prefix + i]);
		}

		const myers = runBoundedMyers(aIds, bIds, maxEditDistance, maxTraceCells);
		if (!myers.ok) {
			return {
				status: 'too-large',
				reason: 'edit-limit',
				limit: myers.limit,
				actual: myers.actual,
				leftLineCount: leftLen,
				rightLineCount: rightLen,
				hunks: [],
				addedCount: 0,
				removedCount: 0,
				contextCount: 0
			};
		}

		for (const op of myers.ops) {
			if (op.type === 'context') {
				allLines.push({
					type: 'context',
					text: leftLines[prefix + op.aIdx],
					leftLine: prefix + op.aIdx + 1,
					rightLine: prefix + op.bIdx + 1
				});
			} else if (op.type === 'removed') {
				allLines.push({
					type: 'removed',
					text: leftLines[prefix + op.aIdx],
					leftLine: prefix + op.aIdx + 1,
					rightLine: null
				});
			} else {
				allLines.push({
					type: 'added',
					text: rightLines[prefix + op.bIdx],
					leftLine: null,
					rightLine: prefix + op.bIdx + 1
				});
			}
		}
	}

	const leftSuffixStart = leftLen - suffix;
	const rightSuffixStart = rightLen - suffix;
	for (let i = 0; i < suffix; i++) {
		allLines.push({
			type: 'context',
			text: leftLines[leftSuffixStart + i],
			leftLine: leftSuffixStart + i + 1,
			rightLine: rightSuffixStart + i + 1
		});
	}

	const { hunks, addedCount, removedCount, contextCount } = buildHunks(allLines, contextLines);
	if (hunks.length === 0) {
		return {
			status: 'equal',
			hunks: [],
			addedCount: 0,
			removedCount: 0,
			contextCount: 0,
			leftLineCount: leftLen,
			rightLineCount: rightLen
		};
	}

	return {
		status: 'changed',
		hunks,
		addedCount,
		removedCount,
		contextCount,
		leftLineCount: leftLen,
		rightLineCount: rightLen
	};
}
