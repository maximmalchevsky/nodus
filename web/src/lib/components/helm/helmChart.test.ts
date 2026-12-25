import { describe, expect, it } from 'vitest';
import {
	HELM_MAX_CHART_BYTES,
	HELM_MAX_VALUES_BYTES,
	encodeBytesToBase64,
	formatByteSize,
	isSupportedChartFileName,
	isValidHelmNamespace,
	isValidHelmReleaseName,
	readChartFile,
	utf8ByteLength,
	validateValuesYaml
} from './helmChart';

describe('helmChart helpers', () => {
	it('validates Helm namespace and release name rules', () => {
		expect(isValidHelmNamespace('default')).toBe(true);
		expect(isValidHelmNamespace('team-a-1')).toBe(true);
		expect(isValidHelmNamespace('')).toBe(false);
		expect(isValidHelmNamespace('UPPER')).toBe(false);
		expect(isValidHelmNamespace('a.b')).toBe(false);
		expect(isValidHelmNamespace('-bad')).toBe(false);
		expect(isValidHelmNamespace('a'.repeat(64))).toBe(false);

		expect(isValidHelmReleaseName('my-app')).toBe(true);
		expect(isValidHelmReleaseName('my.app-1')).toBe(true);
		expect(isValidHelmReleaseName('a'.repeat(53))).toBe(true);
		expect(isValidHelmReleaseName('a'.repeat(54))).toBe(false);
		expect(isValidHelmReleaseName('')).toBe(false);
		expect(isValidHelmReleaseName('MyApp')).toBe(false);
		expect(isValidHelmReleaseName('bad_name')).toBe(false);
	});

	it('accepts only .tgz and .tar.gz filenames', () => {
		expect(isSupportedChartFileName('app-1.0.0.tgz')).toBe(true);
		expect(isSupportedChartFileName('APP.TGZ')).toBe(true);
		expect(isSupportedChartFileName('app-1.0.0.tar.gz')).toBe(true);
		expect(isSupportedChartFileName('values.yaml')).toBe(false);
		expect(isSupportedChartFileName('chart.zip')).toBe(false);
		expect(isSupportedChartFileName('')).toBe(false);
	});

	it('validates UTF-8 values size including multi-byte characters', () => {
		const asciiLimit = 'a'.repeat(HELM_MAX_VALUES_BYTES);
		expect(validateValuesYaml(asciiLimit)).toEqual({ ok: true, byteLength: HELM_MAX_VALUES_BYTES });
		expect(validateValuesYaml(asciiLimit + 'x')).toEqual({
			ok: false,
			code: 'too-large',
			byteLength: HELM_MAX_VALUES_BYTES + 1
		});

		// Cyrillic characters are 2 bytes each in UTF-8.
		const cyrillic = 'ж'.repeat(HELM_MAX_VALUES_BYTES / 2);
		expect(utf8ByteLength(cyrillic)).toBe(HELM_MAX_VALUES_BYTES);
		expect(validateValuesYaml(cyrillic).ok).toBe(true);
		expect(validateValuesYaml(cyrillic + 'я')).toEqual({
			ok: false,
			code: 'too-large',
			byteLength: HELM_MAX_VALUES_BYTES + 2
		});
	});

	it('encodes binary payloads larger than one chunk to base64 safely', () => {
		const bytes = new Uint8Array(70_000);
		for (let i = 0; i < bytes.length; i++) {
			bytes[i] = i % 256;
		}
		const encoded = encodeBytesToBase64(bytes);
		const decoded = atob(encoded);
		expect(decoded.length).toBe(bytes.length);
		expect(decoded.charCodeAt(0)).toBe(0);
		expect(decoded.charCodeAt(40_000)).toBe(40_000 % 256);
		expect(decoded.charCodeAt(69_999)).toBe(69_999 % 256);
	});

	it('reads valid chart files and rejects invalid, empty, and oversized files', async () => {
		const validFile = new File([new Uint8Array([0x1f, 0x8b, 0x08, 0x00])], 'sample-1.0.0.tgz', {
			type: 'application/gzip'
		});
		const validRes = await readChartFile(validFile);
		expect(validRes).toEqual({
			ok: true,
			fileName: 'sample-1.0.0.tgz',
			sizeBytes: 4,
			chartBase64: btoa(String.fromCharCode(0x1f, 0x8b, 0x08, 0x00))
		});

		const tarGzRes = await readChartFile(new File([new Uint8Array([1, 2, 3])], 'sample.tar.gz'));
		expect(tarGzRes.ok).toBe(true);

		expect(await readChartFile(new File(['abc'], 'notes.txt'))).toEqual({
			ok: false,
			code: 'invalid-type'
		});
		expect(await readChartFile(new File([], 'empty.tgz'))).toEqual({
			ok: false,
			code: 'empty'
		});
		expect(
			await readChartFile(new File([new Uint8Array(HELM_MAX_CHART_BYTES + 1)], 'huge.tgz'))
		).toEqual({
			ok: false,
			code: 'too-large'
		});
	});

	it('formats byte sizes in EN and RU', () => {
		expect(formatByteSize(512, 'en')).toBe('512 B');
		expect(formatByteSize(512, 'ru')).toBe('512 Б');
		expect(formatByteSize(2048, 'en')).toBe('2.0 KiB');
		expect(formatByteSize(64 * 1024, 'ru')).toBe('64 КиБ');
		expect(formatByteSize(1024 * 1024, 'en')).toBe('1.00 MiB');
	});
});
