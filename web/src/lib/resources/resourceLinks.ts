import { ALL_RESOURCE_KINDS, getSchema } from './schemaRegistry';

interface ObjectReference {
	apiVersion?: string;
	kind?: string;
	name?: string;
}

export function resourceReferencePath(clusterId: string, ref: ObjectReference, namespace?: string): string | null {
	if (!clusterId || !ref.name || !ref.kind || !ref.apiVersion) return null;
	const schema = ALL_RESOURCE_KINDS.map(getSchema).find(
		entry => entry.kind === ref.kind && entry.apiVersion === ref.apiVersion
	);
	if (!schema) return null;
	const scope = schema.scope === 'Cluster' ? '_cluster' : namespace;
	if (!scope || (schema.scope === 'Namespaced' && (scope === '*' || scope === '_cluster'))) return null;
	return `/c/${encodeURIComponent(clusterId)}/resources/${schema.key}/${encodeURIComponent(scope)}/${encodeURIComponent(ref.name)}`;
}
