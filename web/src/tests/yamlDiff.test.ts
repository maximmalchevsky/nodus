import { describe, expect, it } from 'vitest';
import {
	computeYamlDiff,
	mergeTokensWithMatches,
	splitYamlLines,
	tokenizeYaml,
	type YamlDiffLine,
	type YamlDisplayPiece
} from '../lib/resources/yamlDiff';

function reconstructFromFullContext(left: string, right: string): {
	rebuiltLeft: string[];
	rebuiltRight: string[];
	addedCount: number;
	removedCount: number;
	contextCount: number;
} {
	const res = computeYamlDiff(left, right, { contextLines: 1000 });
	if (res.status === 'equal') {
		const lines = splitYamlLines(left);
		return {
			rebuiltLeft: lines,
			rebuiltRight: lines,
			addedCount: 0,
			removedCount: 0,
			contextCount: 0
		};
	}
	if (res.status !== 'changed') {
		throw new Error(`Expected changed diff, got ${res.status}`);
	}
	const rebuiltLeft: string[] = [];
	const rebuiltRight: string[] = [];
	let expectedLeft = 1;
	let expectedRight = 1;
	let added = 0;
	let removed = 0;
	let context = 0;

	for (const hunk of res.hunks) {
		for (const line of hunk.lines as YamlDiffLine[]) {
			if (line.type === 'context') {
				expect(line.leftLine).toBe(expectedLeft++);
				expect(line.rightLine).toBe(expectedRight++);
				rebuiltLeft.push(line.text);
				rebuiltRight.push(line.text);
				context++;
			} else if (line.type === 'removed') {
				expect(line.leftLine).toBe(expectedLeft++);
				expect(line.rightLine).toBeNull();
				rebuiltLeft.push(line.text);
				removed++;
			} else {
				expect(line.leftLine).toBeNull();
				expect(line.rightLine).toBe(expectedRight++);
				rebuiltRight.push(line.text);
				added++;
			}
		}
	}

	expect(res.addedCount).toBe(added);
	expect(res.removedCount).toBe(removed);
	expect(res.contextCount).toBe(context);

	return {
		rebuiltLeft,
		rebuiltRight,
		addedCount: added,
		removedCount: removed,
		contextCount: context
	};
}

function lcsLength(a: string[], b: string[]): number {
	const dp = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0));
	for (let i = 1; i <= a.length; i++) {
		for (let j = 1; j <= b.length; j++) {
			dp[i][j] =
				a[i - 1] === b[j - 1] ? dp[i - 1][j - 1] + 1 : Math.max(dp[i - 1][j], dp[i][j - 1]);
		}
	}
	return dp[a.length][b.length];
}

function flattenDisplayPieces(pieces: YamlDisplayPiece[]): string {
	return pieces
		.map((p) => (p.matchIndex === null ? p.text : p.tokens.map((t) => t.text).join('')))
		.join('');
}

describe('splitYamlLines', () => {
	it('handles empty, LF, CRLF, CR, and trailing newlines', () => {
		expect(splitYamlLines('')).toEqual([]);
		expect(splitYamlLines('a')).toEqual(['a']);
		expect(splitYamlLines('a\n')).toEqual(['a']);
		expect(splitYamlLines('a\r\n')).toEqual(['a']);
		expect(splitYamlLines('a\r\nb\nc\rd\n')).toEqual(['a', 'b', 'c', 'd']);
		expect(splitYamlLines('a\n\n')).toEqual(['a', '']);
		expect(splitYamlLines('\n')).toEqual(['']);
		expect(splitYamlLines('\na')).toEqual(['', 'a']);
	});
});

describe('computeYamlDiff', () => {
	it('reports equal for identical content and line-ending normalization', () => {
		expect(computeYamlDiff('', '')).toEqual({
			status: 'equal',
			hunks: [],
			addedCount: 0,
			removedCount: 0,
			contextCount: 0,
			leftLineCount: 0,
			rightLineCount: 0
		});

		const left = 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n';
		const right = 'apiVersion: v1\r\nkind: ConfigMap\r\nmetadata:\r\n  name: a';
		const res = computeYamlDiff(left, right);
		expect(res.status).toBe('equal');
		expect(res.addedCount).toBe(0);
		expect(res.removedCount).toBe(0);
		expect(res.hunks).toEqual([]);
		expect(res.leftLineCount).toBe(4);
		expect(res.rightLineCount).toBe(4);
	});

	it('handles pure additions and pure deletions with standard unified hunk headers', () => {
		const ins = computeYamlDiff('', 'a\nb\n');
		expect(ins.status).toBe('changed');
		expect(ins.addedCount).toBe(2);
		expect(ins.removedCount).toBe(0);
		expect(ins.contextCount).toBe(0);
		expect(ins.hunks).toEqual([
			{
				leftStart: 0,
				leftCount: 0,
				rightStart: 1,
				rightCount: 2,
				lines: [
					{ type: 'added', text: 'a', leftLine: null, rightLine: 1 },
					{ type: 'added', text: 'b', leftLine: null, rightLine: 2 }
				]
			}
		]);

		const del = computeYamlDiff('a\nb\n', '');
		expect(del.status).toBe('changed');
		expect(del.addedCount).toBe(0);
		expect(del.removedCount).toBe(2);
		expect(del.contextCount).toBe(0);
		expect(del.hunks).toEqual([
			{
				leftStart: 1,
				leftCount: 2,
				rightStart: 0,
				rightCount: 0,
				lines: [
					{ type: 'removed', text: 'a', leftLine: 1, rightLine: null },
					{ type: 'removed', text: 'b', leftLine: 2, rightLine: null }
				]
			}
		]);
	});

	it('computes minimal hunks with context splitting and merging', () => {
		const left = Array.from({ length: 20 }, (_, i) => `line-${i + 1}`).join('\n');
		const rightLines = Array.from({ length: 20 }, (_, i) => `line-${i + 1}`);
		rightLines[2] = 'line-3-updated';
		rightLines[17] = 'line-18-updated';
		const right = rightLines.join('\n');

		const splitRes = computeYamlDiff(left, right, { contextLines: 2 });
		if (splitRes.status !== 'changed') throw new Error(`Expected changed, got ${splitRes.status}`);
		expect(splitRes.addedCount).toBe(2);
		expect(splitRes.removedCount).toBe(2);
		expect(splitRes.hunks).toHaveLength(2);
		expect(splitRes.hunks[0].leftStart).toBe(1);
		expect(splitRes.hunks[0].leftCount).toBe(5);
		expect(splitRes.hunks[0].rightStart).toBe(1);
		expect(splitRes.hunks[0].rightCount).toBe(5);
		expect(splitRes.hunks[1].leftStart).toBe(16);
		expect(splitRes.hunks[1].leftCount).toBe(5);

		// Nearby edits merge into one hunk
		const mergedLines = Array.from({ length: 12 }, (_, i) => `k${i + 1}: v`);
		mergedLines[2] = 'k3: changed';
		mergedLines[5] = 'k6: changed';
		const mergedRes = computeYamlDiff(
			Array.from({ length: 12 }, (_, i) => `k${i + 1}: v`).join('\n'),
			mergedLines.join('\n'),
			{ contextLines: 2 }
		);
		if (mergedRes.status !== 'changed') throw new Error(`Expected changed, got ${mergedRes.status}`);
		expect(mergedRes.hunks).toHaveLength(1);
		expect(mergedRes.addedCount).toBe(2);
		expect(mergedRes.removedCount).toBe(2);

		// Zero context lines keeps exact hunk starts without padding
		const zeroCtx = computeYamlDiff('a\nb\nc\nd\n', 'a\nb\nX\nc\nd\n', { contextLines: 0 });
		if (zeroCtx.status !== 'changed') throw new Error(`Expected changed, got ${zeroCtx.status}`);
		expect(zeroCtx.hunks).toHaveLength(1);
		expect(zeroCtx.hunks[0]).toMatchObject({
			leftStart: 2,
			leftCount: 0,
			rightStart: 3,
			rightCount: 1
		});
		expect(zeroCtx.contextCount).toBe(0);
	});

	it('reconstructs both sides exactly and matches optimal LCS edit distance on tricky cases', () => {
		const pairs: [string, string][] = [
			[
				'apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api-a\nspec:\n  replicas: 2\n  template:\n    spec:\n      containers:\n      - name: app\n        image: app:1.0\n',
				'apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api-b\nspec:\n  replicas: 3\n  template:\n    spec:\n      containers:\n      - name: app\n        image: app:1.1\n      - name: sidecar\n        image: proxy:2.0\n'
			],
			['a\nb\na\nb\na\n', 'b\na\nb\nc\na\n'],
			['x\ny\nz\n', 'z\ny\nx\n'],
			['dup\ndup\nmid\ndup\ndup\n', 'dup\nnew\ndup\nmid\ndup\n'],
			['', 'only-one'],
			['only-one', ''],
			['a\n\nb\n\nc', 'a\nb\n\nd\nc']
		];

		for (const [left, right] of pairs) {
			const leftLines = splitYamlLines(left);
			const rightLines = splitYamlLines(right);
			const rebuilt = reconstructFromFullContext(left, right);
			expect(rebuilt.rebuiltLeft).toEqual(leftLines);
			expect(rebuilt.rebuiltRight).toEqual(rightLines);
			const optimalEdits = leftLines.length + rightLines.length - 2 * lcsLength(leftLines, rightLines);
			expect(rebuilt.addedCount + rebuilt.removedCount).toBe(optimalEdits);
		}
	});

	it('bounds diff work and memory on char, line, edit-distance, and trace-cell limits', () => {
		const big = 'x'.repeat(64);
		const charLimited = computeYamlDiff(big, big, { maxChars: 32 });
		expect(charLimited).toMatchObject({
			status: 'too-large',
			reason: 'char-limit',
			limit: 32,
			actual: 64
		});

		const manyLines = Array.from({ length: 10 }, (_, i) => `l${i}`).join('\n');
		const lineLimitedLeft = computeYamlDiff(manyLines, 'l0', { maxLines: 5 });
		expect(lineLimitedLeft).toMatchObject({
			status: 'too-large',
			reason: 'line-limit',
			limit: 5
		});
		const lineLimitedRight = computeYamlDiff('l0', manyLines, { maxLines: 5 });
		expect(lineLimitedRight).toMatchObject({
			status: 'too-large',
			reason: 'line-limit',
			limit: 5
		});

		const leftDiff = 'a\nb\nc\nd\ne\n';
		const rightDiff = '1\n2\n3\n4\n5\n';
		const editZero = computeYamlDiff('a', 'b', { maxEditDistance: 0 });
		expect(editZero).toMatchObject({
			status: 'too-large',
			reason: 'edit-limit',
			limit: 0
		});
		const editLimited = computeYamlDiff(leftDiff, rightDiff, { maxEditDistance: 4 });
		expect(editLimited).toMatchObject({
			status: 'too-large',
			reason: 'edit-limit',
			limit: 4
		});

		const traceLimited = computeYamlDiff(leftDiff, rightDiff, {
			maxEditDistance: 100,
			maxTraceCells: 5
		});
		expect(traceLimited).toMatchObject({
			status: 'too-large',
			reason: 'edit-limit',
			limit: 5
		});

		// Large manifests with a single small edit remain fast and succeed
		const base = Array.from({ length: 2000 }, (_, i) => `item-${i}: value-${i}`);
		const edited = [...base];
		edited[1000] = 'item-1000: value-updated';
		const res = computeYamlDiff(base.join('\n'), edited.join('\n'));
		if (res.status !== 'changed') {
			throw new Error(`Expected changed diff, got ${res.status}`);
		}
		expect(res.addedCount).toBe(1);
		expect(res.removedCount).toBe(1);
		expect(res.hunks).toHaveLength(1);
	});
});

describe('tokenizeYaml', () => {
	it('returns empty array for empty input and falls back to plain over maxChars', () => {
		expect(tokenizeYaml('')).toEqual([]);
		const longYaml = 'key: value\n'.repeat(10);
		expect(tokenizeYaml(longYaml, 16)).toEqual([{ kind: 'plain', text: longYaml }]);
	});

	it('preserves exact raw text across complex Kubernetes YAML constructs', () => {
		const sample = [
			'%YAML 1.2',
			'--- # document start',
			'apiVersion: apps/v1',
			'kind: ConfigMap',
			'metadata:',
			'  name: demo # inline comment',
			'  labels:',
			'    app.kubernetes.io/name: "web-app"',
			'    "quoted: key": \'it\'\'s ok\'',
			'    tag: !!str 0123',
			'    anchor: &base true',
			'    alias: *base',
			'    zero: 0',
			'    neg: -42.5e-2',
			'    hex: 0x1f',
			'    oct: 0o755',
			'    inf: .inf',
			'    nan: .nan',
			'    empty: null',
			'    tilde: ~',
			'    html: "<script>alert(1)</script> & raw"',
			'    url: http://localhost:8080/healthz',
			'    image: registry.example.com:5000/app:1.2.3',
			'    cron: */5 * * * *',
			'    qty: 512Mi',
			'    ts: 2026-12-19T12:00:00Z',
			'    flow: {a: 1, "b: c": true, d: [foo, 2, null]}',
			'data:',
			'  script.sh: |-',
			'    #!/bin/sh',
			'    echo "hello: world"',
			'',
			'    fakeKey: 123',
			'  indented: |2',
			'    keep: as-string',
			'  after: false',
			'list:',
			'  - |',
			'    # literal line',
			'  - unclosed: "dangling\\',
			'...',
			''
		].join('\r\n');

		const tokens = tokenizeYaml(sample);
		expect(tokens.map((t) => t.text).join('')).toBe(sample);
	});

	it('classifies YAML tokens accurately including block scalars and comments', () => {
		const yaml = [
			'---',
			'# header',
			'replicas: 3',
			'enabled: true',
			'nothing: null',
			'name: "svc"',
			'script: |-',
			'  # inside block',
			'  port: 8080',
			'next: ok'
		].join('\n');

		const tokens = tokenizeYaml(yaml);
		expect(tokens.map((t) => t.text).join('')).toBe(yaml);
		expect(tokens).toContainEqual({ kind: 'directive', text: '---' });
		expect(tokens).toContainEqual({ kind: 'comment', text: '# header' });
		expect(tokens).toContainEqual({ kind: 'key', text: 'replicas' });
		expect(tokens).toContainEqual({ kind: 'number', text: '3' });
		expect(tokens).toContainEqual({ kind: 'boolean', text: 'true' });
		expect(tokens).toContainEqual({ kind: 'null', text: 'null' });
		expect(tokens).toContainEqual({ kind: 'string', text: '"svc"' });
		// Inside block scalar, lines must remain strings (not comment/key/number)
		expect(tokens.some((t) => t.kind === 'comment' && t.text.includes('inside block'))).toBe(false);
		expect(tokens.some((t) => t.kind === 'key' && t.text === 'port')).toBe(false);
		expect(tokens.some((t) => t.kind === 'string' && t.text.includes('port: 8080'))).toBe(true);
		// Block scalar exits properly
		expect(tokens).toContainEqual({ kind: 'key', text: 'next' });
	});

	it('keeps HTML-like text unescaped without injection', () => {
		const raw = 'msg: "<img src=x onerror=alert(1)>"\n';
		const tokens = tokenizeYaml(raw);
		expect(tokens.map((t) => t.text).join('')).toBe(raw);
		expect(tokens).toContainEqual({ kind: 'string', text: '"<img src=x onerror=alert(1)>"' });
	});
});

describe('mergeTokensWithMatches', () => {
	it('preserves exact raw text and wraps cross-token matches in a single mark piece', () => {
		const raw = 'apiVersion: v1\nkind: Pod\nmetadata:\n  name: web-pod\n';
		const tokens = tokenizeYaml(raw);
		const needle = 'kind: Pod';
		const start = raw.indexOf(needle);
		const matches = [{ start, end: start + needle.length }];

		const pieces = mergeTokensWithMatches(tokens, matches);
		expect(flattenDisplayPieces(pieces)).toBe(raw);

		const matchPieces = pieces.filter(
			(p): p is Extract<YamlDisplayPiece, { matchIndex: number }> => p.matchIndex !== null
		);
		expect(matchPieces).toHaveLength(1);
		expect(matchPieces[0]).toEqual({
			matchIndex: 0,
			tokens: [
				{ kind: 'key', text: 'kind' },
				{ kind: 'punctuation', text: ':' },
				{ kind: 'plain', text: ' Pod' }
			]
		});
	});

	it('respects windowStart/windowEnd while preserving original matchIndex and raw text', () => {
		const raw = 'a: foo\nb: foo\nc: foo\nd: foo\n';
		const tokens = tokenizeYaml(raw);
		const matches: { start: number; end: number }[] = [];
		let pos = 0;
		while (true) {
			const idx = raw.indexOf('foo', pos);
			if (idx === -1) break;
			matches.push({ start: idx, end: idx + 3 });
			pos = idx + 3;
		}

		const pieces = mergeTokensWithMatches(tokens, matches, 1, 3);
		expect(flattenDisplayPieces(pieces)).toBe(raw);
		const marks = pieces.filter(
			(p): p is Extract<YamlDisplayPiece, { matchIndex: number }> => p.matchIndex !== null
		);
		expect(marks.map((m) => m.matchIndex)).toEqual([1, 2]);
	});
});
