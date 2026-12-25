import { HELM_MAX_CHART_BYTES, HELM_MAX_VALUES_BYTES } from '../../api/helm';
import type { AppLocale } from '../../i18n';

export { HELM_MAX_CHART_BYTES, HELM_MAX_VALUES_BYTES };

const DNS_1123_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const DNS_1123_SUBDOMAIN_RE =
	/^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;
const CHART_EXT_RE = /\.(?:tgz|tar\.gz)$/i;
const BASE64_CHUNK_BYTES = 0x8000;
const utf8Encoder = new TextEncoder();

export type ChartReadErrorCode = 'invalid-type' | 'empty' | 'too-large' | 'read-error';

export type ChartReadResult =
	| { ok: true; fileName: string; sizeBytes: number; chartBase64: string }
	| { ok: false; code: ChartReadErrorCode };

export function isValidHelmNamespace(namespace: string): boolean {
	return namespace.length > 0 && namespace.length <= 63 && DNS_1123_LABEL_RE.test(namespace);
}

export function isValidHelmReleaseName(name: string): boolean {
	return name.length > 0 && name.length <= 53 && DNS_1123_SUBDOMAIN_RE.test(name);
}

export function isSupportedChartFileName(fileName: string): boolean {
	const trimmed = fileName.trim();
	return trimmed.length > 0 && CHART_EXT_RE.test(trimmed);
}

export function utf8ByteLength(text: string): number {
	return utf8Encoder.encode(text).byteLength;
}

export function validateValuesYaml(
	valuesYaml: string
): { ok: true; byteLength: number } | { ok: false; code: 'too-large'; byteLength: number } {
	const byteLength = utf8ByteLength(valuesYaml);
	if (byteLength > HELM_MAX_VALUES_BYTES) {
		return { ok: false, code: 'too-large', byteLength };
	}
	return { ok: true, byteLength };
}

export function encodeBytesToBase64(bytes: Uint8Array): string {
	let binary = '';
	for (let offset = 0; offset < bytes.byteLength; offset += BASE64_CHUNK_BYTES) {
		const chunk = bytes.subarray(offset, offset + BASE64_CHUNK_BYTES);
		binary += String.fromCharCode(...chunk);
	}
	return btoa(binary);
}

export async function readChartFile(file: File): Promise<ChartReadResult> {
	if (!isSupportedChartFileName(file.name)) {
		return { ok: false, code: 'invalid-type' };
	}
	if (file.size === 0) {
		return { ok: false, code: 'empty' };
	}
	if (file.size > HELM_MAX_CHART_BYTES) {
		return { ok: false, code: 'too-large' };
	}
	try {
		const buffer = await file.arrayBuffer();
		const bytes = new Uint8Array(buffer);
		if (bytes.byteLength === 0) {
			return { ok: false, code: 'empty' };
		}
		if (bytes.byteLength > HELM_MAX_CHART_BYTES) {
			return { ok: false, code: 'too-large' };
		}
		return {
			ok: true,
			fileName: file.name,
			sizeBytes: bytes.byteLength,
			chartBase64: encodeBytesToBase64(bytes)
		};
	} catch {
		return { ok: false, code: 'read-error' };
	}
}

export function formatByteSize(bytes: number, loc: AppLocale): string {
	const safe = Math.max(0, Math.floor(bytes));
	if (safe < 1024) {
		return loc === 'en' ? `${safe} B` : `${safe} Б`;
	}
	if (safe < 1024 * 1024) {
		const kib = (safe / 1024).toFixed(safe >= 10 * 1024 ? 0 : 1);
		return loc === 'en' ? `${kib} KiB` : `${kib} КиБ`;
	}
	const mib = (safe / (1024 * 1024)).toFixed(2);
	return loc === 'en' ? `${mib} MiB` : `${mib} МиБ`;
}
