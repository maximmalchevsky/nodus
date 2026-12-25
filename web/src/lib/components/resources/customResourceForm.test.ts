import { describe, expect, it } from 'vitest';
import {
	buildCreateDraftYaml,
	buildCreateManifest,
	extractSpecForm,
	parseSimpleFieldValue
} from './customResourceForm';

const widgetDescriptor = {
	group: 'example.io',
	version: 'v1',
	resource: 'widgets',
	kind: 'Widget',
	namespaced: true
};

const clusterDescriptor = {
	group: 'example.io',
	version: 'v1alpha1',
	resource: 'clusterpolicies',
	kind: 'ClusterPolicy',
	namespaced: false
};

describe('extractSpecForm', () => {
	it('extracts required and optional simple fields from matching openAPIV3Schema version', () => {
		const model = extractSpecForm(
			{
				versions: [
					{
						name: 'v1beta1',
						served: true,
						storage: false,
						schema: { openAPIV3Schema: { type: 'object', properties: { spec: { properties: { old: { type: 'string' } } } } } }
					},
					{
						name: 'v1',
						served: true,
						storage: true,
						schema: {
							openAPIV3Schema: {
								type: 'object',
								properties: {
									spec: {
										type: 'object',
										required: ['mode', 'replicas', 'nested'],
										properties: {
											mode: { type: 'string', enum: ['fast', 'safe'], default: 'safe', description: 'Run mode' },
											replicas: { type: 'integer', default: 2 },
											ratio: { type: 'number' },
											enabled: { type: 'boolean', default: true },
											label: { type: 'string' },
											nested: { type: 'object' },
											tags: { type: 'array' }
										}
									}
								}
							}
						}
					}
				]
			},
			'v1'
		);

		expect(model.hasSchema).toBe(true);
		expect(model.fields.map((f) => [f.key, f.kind, f.required])).toEqual([
			['mode', 'enum', true],
			['replicas', 'integer', true],
			['enabled', 'boolean', false],
			['label', 'string', false],
			['ratio', 'number', false]
		]);
		expect(model.defaults).toEqual({
			mode: '1',
			replicas: '2',
			enabled: 'true',
			label: '',
			ratio: ''
		});
		expect(model.complexRequired).toEqual(['nested']);
		expect(model.omittedOptionalCount).toBe(1);
	});

	it('returns empty model when descriptor version schema is missing and ignores unsafe keys', () => {
		expect(extractSpecForm({ versions: [{ name: 'v2', served: true, storage: true }] }, 'v1').hasSchema).toBe(false);
		const model = extractSpecForm(
			{
				versions: [
					{
						name: 'v1',
						served: true,
						storage: true,
						schema: {
							type: 'object',
							properties: {
								spec: {
									required: ['__proto__', 'name'],
									properties: JSON.parse('{"__proto__":{"type":"string"},"constructor":{"type":"string"},"name":{"type":"string"}}')
								}
							}
						}
					}
				]
			},
			'v1'
		);
		expect(model.fields.map((f) => f.key)).toEqual(['name']);
		expect(model.complexRequired).toEqual([]);
	});

	it('supports typed primitive enum values without string coercion', () => {
		const model = extractSpecForm(
			{
				versions: [
					{
						name: 'v1',
						served: true,
						storage: true,
						schema: {
							properties: {
								spec: {
									required: ['tier'],
									properties: {
										tier: { enum: [1, '1', true], default: 1 }
									}
								}
							}
						}
					}
				]
			},
			'v1'
		);
		expect(model.defaults.tier).toBe('0');
		expect(parseSimpleFieldValue(model.fields[0], '0', 'en')).toEqual({ ok: true, present: true, value: 1 });
		expect(parseSimpleFieldValue(model.fields[0], '1', 'en')).toEqual({ ok: true, present: true, value: '1' });
		expect(parseSimpleFieldValue(model.fields[0], '2', 'en')).toEqual({ ok: true, present: true, value: true });
	});
});

describe('buildCreateManifest and buildCreateDraftYaml', () => {
	const simpleDef = {
		versions: [
			{
				name: 'v1',
				served: true,
				storage: true,
				schema: {
					openAPIV3Schema: {
						properties: {
							spec: {
								required: ['host', 'port', 'active', 'tier'],
								properties: {
									host: { type: 'string' },
									port: { type: 'integer' },
									weight: { type: 'number' },
									active: { type: 'boolean' },
									tier: { type: 'string', enum: ['gold', 'silver'] }
								}
							}
						}
					}
				}
			}
		]
	};

	it('builds a valid YAML-compatible JSON manifest for namespaced resources', () => {
		const model = extractSpecForm(simpleDef, 'v1');
		const built = buildCreateManifest(
			widgetDescriptor,
			'  demo  ',
			'  prod  ',
			model,
			{ host: 'app.local', port: '8080', weight: '0.5', active: 'false', tier: '0' },
			'en'
		);
		expect(built.ok).toBe(true);
		if (!built.ok) return;
		expect(built.name).toBe('demo');
		expect(built.namespace).toBe('prod');
		expect(JSON.parse(built.yaml)).toEqual({
			apiVersion: 'example.io/v1',
			kind: 'Widget',
			metadata: { name: 'demo', namespace: 'prod' },
			spec: { host: 'app.local', port: 8080, weight: 0.5, active: false, tier: 'gold' }
		});
	});

	it('uses _cluster intent namespace and omits metadata.namespace for cluster-scoped resources', () => {
		const model = extractSpecForm({ versions: [{ name: 'v1alpha1', served: true, storage: true }] }, 'v1alpha1');
		const built = buildCreateManifest(clusterDescriptor, 'global-rule', 'ignored', model, {}, 'en');
		expect(built.ok).toBe(true);
		if (!built.ok) return;
		expect(built.namespace).toBe('_cluster');
		expect(JSON.parse(built.yaml)).toEqual({
			apiVersion: 'example.io/v1alpha1',
			kind: 'ClusterPolicy',
			metadata: { name: 'global-rule' }
		});
	});

	it('rejects invalid name, namespace, required simple fields, and integer floats', () => {
		const model = extractSpecForm(simpleDef, 'v1');
		const base = { host: 'a', port: '80', weight: '', active: 'true', tier: '0' };
		expect(buildCreateManifest(widgetDescriptor, ' ', 'prod', model, base, 'en').ok).toBe(false);
		expect(buildCreateManifest(widgetDescriptor, 'demo', '*', model, base, 'en').ok).toBe(false);
		expect(buildCreateManifest(widgetDescriptor, 'demo', '_cluster', model, base, 'en').ok).toBe(false);
		expect(buildCreateManifest(widgetDescriptor, 'demo', 'prod', model, { ...base, host: '' }, 'en').ok).toBe(false);
		expect(buildCreateManifest(widgetDescriptor, 'demo', 'prod', model, { ...base, port: '80.5' }, 'en').ok).toBe(false);
		expect(buildCreateManifest(widgetDescriptor, 'demo', 'prod', model, { ...base, weight: 'NaN' }, 'en').ok).toBe(false);
		expect(buildCreateManifest(widgetDescriptor, 'demo', 'prod', model, { ...base, active: '' }, 'en').ok).toBe(false);
		expect(buildCreateManifest(widgetDescriptor, 'demo', 'prod', model, { ...base, tier: '9' }, 'en').ok).toBe(false);
	});

	it('blocks strict form preview when required complex fields exist while still producing draft YAML', () => {
		const model = extractSpecForm(
			{
				versions: [
					{
						name: 'v1',
						served: true,
						storage: true,
						schema: {
							properties: {
								spec: {
									required: ['host', 'template'],
									properties: {
										host: { type: 'string' },
										template: { type: 'object' }
									}
								}
							}
						}
					}
				]
			},
			'v1'
		);
		expect(buildCreateManifest(widgetDescriptor, 'demo', 'prod', model, { host: 'a' }, 'en').ok).toBe(false);
		const draft = JSON.parse(buildCreateDraftYaml(widgetDescriptor, 'demo', 'prod', model, { host: 'a' }, 'en'));
		expect(draft).toEqual({
			apiVersion: 'example.io/v1',
			kind: 'Widget',
			metadata: { name: 'demo', namespace: 'prod' },
			spec: { host: 'a' }
		});
	});
});
