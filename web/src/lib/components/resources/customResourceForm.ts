import type { DiscoveredResource } from '../../api/types';
import { tr, type AppLocale } from '../../i18n';

export type SpecFieldKind = 'string' | 'number' | 'integer' | 'boolean' | 'enum';
export type EnumPrimitive = string | number | boolean;

export interface SpecSchemaVersion {
	name: string;
	served: boolean;
	storage: boolean;
	schema?: Record<string, unknown>;
}

export interface SpecField {
	key: string;
	kind: SpecFieldKind;
	required: boolean;
	description?: string;
	enumValues?: EnumPrimitive[];
	defaultValue: string;
}

export interface SpecFormModel {
	fields: SpecField[];
	defaults: Record<string, string>;
	complexRequired: string[];
	hasSchema: boolean;
	omittedOptionalCount: number;
}

const UNSAFE_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

function isRecord(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isEnumPrimitive(value: unknown): value is EnumPrimitive {
	return (
		typeof value === 'string' ||
		typeof value === 'boolean' ||
		(typeof value === 'number' && Number.isFinite(value))
	);
}

function getSpecSchema(
	definition: { versions: SpecSchemaVersion[] },
	versionName: string
): Record<string, unknown> | null {
	const raw = definition.versions.find((v) => v.name === versionName)?.schema;
	if (!isRecord(raw)) return null;
	const root = isRecord(raw.openAPIV3Schema) ? raw.openAPIV3Schema : raw;
	const props = isRecord(root.properties) ? root.properties : null;
	return props && isRecord(props.spec) ? props.spec : null;
}

function toSimpleField(key: string, prop: Record<string, unknown>, required: boolean): SpecField | null {
	const description = typeof prop.description === 'string' ? prop.description.trim() : undefined;
	if (Array.isArray(prop.enum) && prop.enum.length > 0 && prop.enum.every(isEnumPrimitive)) {
		const enumValues = [...prop.enum];
		const defIdx = enumValues.findIndex((v) => Object.is(v, prop.default));
		return {
			key,
			kind: 'enum',
			required,
			description,
			enumValues,
			defaultValue: defIdx >= 0 ? String(defIdx) : ''
		};
	}

	const type = prop.type;
	if (type === 'string') {
		return {
			key,
			kind: 'string',
			required,
			description,
			defaultValue: typeof prop.default === 'string' ? prop.default : ''
		};
	}
	if (type === 'integer' || type === 'number') {
		return {
			key,
			kind: type,
			required,
			description,
			defaultValue:
				typeof prop.default === 'number' && Number.isFinite(prop.default)
					? String(prop.default)
					: ''
		};
	}
	if (type === 'boolean') {
		return {
			key,
			kind: 'boolean',
			required,
			description,
			defaultValue: typeof prop.default === 'boolean' ? String(prop.default) : ''
		};
	}
	return null;
}

/**
 * Extracts simple top-level `spec` fields from the matching CRD OpenAPI v3 schema version.
 */
export function extractSpecForm(
	definition: { versions: SpecSchemaVersion[] },
	versionName: string
): SpecFormModel {
	const specSchema = getSpecSchema(definition, versionName);
	if (!specSchema) {
		return { fields: [], defaults: {}, complexRequired: [], hasSchema: false, omittedOptionalCount: 0 };
	}
	const requiredSet = new Set(
		Array.isArray(specSchema.required)
			? specSchema.required.filter((k): k is string => typeof k === 'string' && !UNSAFE_KEYS.has(k))
			: []
	);
	const props = isRecord(specSchema.properties) ? specSchema.properties : {};
	const fields: SpecField[] = [];
	const complexRequired: string[] = [];
	let omittedOptionalCount = 0;

	for (const [key, rawProp] of Object.entries(props)) {
		if (UNSAFE_KEYS.has(key)) continue;
		const required = requiredSet.has(key);
		const field = isRecord(rawProp) ? toSimpleField(key, rawProp, required) : null;
		if (field) {
			fields.push(field);
		} else if (required) {
			complexRequired.push(key);
		} else {
			omittedOptionalCount++;
		}
	}

	for (const key of requiredSet) {
		if (!Object.prototype.hasOwnProperty.call(props, key) && !complexRequired.includes(key)) {
			complexRequired.push(key);
		}
	}

	fields.sort((a, b) => Number(b.required) - Number(a.required) || a.key.localeCompare(b.key));
	complexRequired.sort((a, b) => a.localeCompare(b));
	const defaults = Object.fromEntries(fields.map((f) => [f.key, f.defaultValue]));
	return { fields, defaults, complexRequired, hasSchema: true, omittedOptionalCount };
}

export function apiVersionOf(descriptor: Pick<DiscoveredResource, 'group' | 'version'>): string {
	return descriptor.group ? `${descriptor.group}/${descriptor.version}` : descriptor.version;
}

export function parseSimpleFieldValue(
	field: SpecField,
	raw: string,
	loc: AppLocale
): { ok: true; present: boolean; value?: EnumPrimitive } | { ok: false; error: string } {
	if (field.kind === 'string') {
		if (raw === '') {
			return field.required
				? { ok: false, error: tr(loc, `Заполните обязательное поле spec.${field.key}.`, `Required field spec.${field.key} is empty.`) }
				: { ok: true, present: false };
		}
		return { ok: true, present: true, value: raw };
	}

	const trimmed = raw.trim();
	if (trimmed === '') {
		return field.required
			? { ok: false, error: tr(loc, `Заполните обязательное поле spec.${field.key}.`, `Required field spec.${field.key} is empty.`) }
			: { ok: true, present: false };
	}

	if (field.kind === 'boolean') {
		if (trimmed === 'true') return { ok: true, present: true, value: true };
		if (trimmed === 'false') return { ok: true, present: true, value: false };
		return { ok: false, error: tr(loc, `Некорректное булево значение для spec.${field.key}.`, `Invalid boolean value for spec.${field.key}.`) };
	}

	if (field.kind === 'enum') {
		const idx = Number(trimmed);
		const values = field.enumValues ?? [];
		if (!Number.isInteger(idx) || idx < 0 || idx >= values.length) {
			return { ok: false, error: tr(loc, `Выберите допустимое значение для spec.${field.key}.`, `Select a valid value for spec.${field.key}.`) };
		}
		return { ok: true, present: true, value: values[idx] };
	}

	const num = Number(trimmed);
	if (!Number.isFinite(num) || (field.kind === 'integer' && !Number.isSafeInteger(num))) {
		return {
			ok: false,
			error:
				field.kind === 'integer'
					? tr(loc, `spec.${field.key} должно быть целым числом.`, `spec.${field.key} must be an integer.`)
					: tr(loc, `spec.${field.key} должно быть конечным числом.`, `spec.${field.key} must be a finite number.`)
		};
	}
	return { ok: true, present: true, value: num };
}

function buildManifestObject(
	descriptor: Pick<DiscoveredResource, 'group' | 'version' | 'kind' | 'namespaced'>,
	name: string,
	namespace: string,
	spec: Record<string, unknown>,
	includeEmptySpec: boolean
): Record<string, unknown> {
	const metadata: Record<string, string> = { name };
	if (descriptor.namespaced && namespace && namespace !== '_cluster' && namespace !== '*') {
		metadata.namespace = namespace;
	}
	const manifest: Record<string, unknown> = {
		apiVersion: apiVersionOf(descriptor),
		kind: descriptor.kind,
		metadata
	};
	if (includeEmptySpec || Object.keys(spec).length > 0) {
		manifest.spec = spec;
	}
	return manifest;
}

/**
 * Generates a YAML-compatible JSON draft without blocking on incomplete required fields.
 */
export function buildCreateDraftYaml(
	descriptor: Pick<DiscoveredResource, 'group' | 'version' | 'kind' | 'namespaced'>,
	name: string,
	namespace: string,
	model: SpecFormModel,
	values: Record<string, string>,
	loc: AppLocale
): string {
	const spec: Record<string, unknown> = {};
	for (const field of model.fields) {
		const parsed = parseSimpleFieldValue(field, values[field.key] ?? '', loc);
		if (parsed.ok && parsed.present) {
			spec[field.key] = parsed.value;
		}
	}
	const cleanNs = descriptor.namespaced ? namespace.trim() : '';
	return `${JSON.stringify(
		buildManifestObject(descriptor, name.trim(), cleanNs, spec, model.hasSchema),
		null,
		2
	)}\n`;
}

/**
 * Strictly validates create form inputs and emits a YAML-compatible JSON manifest.
 */
export function buildCreateManifest(
	descriptor: Pick<DiscoveredResource, 'group' | 'version' | 'kind' | 'namespaced'>,
	name: string,
	namespace: string,
	model: SpecFormModel,
	values: Record<string, string>,
	loc: AppLocale
): { ok: true; yaml: string; name: string; namespace: string } | { ok: false; error: string } {
	const cleanName = name.trim();
	if (!cleanName) {
		return { ok: false, error: tr(loc, 'Укажите имя ресурса.', 'Enter a resource name.') };
	}
	const cleanNs = descriptor.namespaced ? namespace.trim() : '_cluster';
	if (descriptor.namespaced && (!cleanNs || cleanNs === '*' || cleanNs === '_cluster')) {
		return { ok: false, error: tr(loc, 'Укажите конкретный namespace.', 'Enter a specific namespace.') };
	}
	if (model.complexRequired.length > 0) {
		const list = model.complexRequired.join(', ');
		return {
			ok: false,
			error: tr(
				loc,
				`Обязательные сложные поля (${list}) необходимо заполнить в режиме YAML.`,
				`Required complex fields (${list}) must be filled in YAML mode.`
			)
		};
	}

	const spec: Record<string, unknown> = {};
	for (const field of model.fields) {
		const parsed = parseSimpleFieldValue(field, values[field.key] ?? '', loc);
		if (!parsed.ok) return parsed;
		if (parsed.present) spec[field.key] = parsed.value;
	}

	return {
		ok: true,
		name: cleanName,
		namespace: cleanNs,
		yaml: `${JSON.stringify(
			buildManifestObject(descriptor, cleanName, cleanNs, spec, model.hasSchema),
			null,
			2
		)}\n`
	};
}

export function formatActionError(err: unknown, fallback: string): string {
	if (err instanceof Error && err.message) {
		const code = 'code' in err && typeof err.code === 'string' && err.code ? err.code : '';
		return code && !err.message.includes(code) ? `${code}: ${err.message}` : err.message;
	}
	return fallback;
}
