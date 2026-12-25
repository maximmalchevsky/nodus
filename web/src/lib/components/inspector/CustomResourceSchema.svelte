<script lang="ts">
	import type { CustomDefinition } from '../../api/customResources';
	import { genericPath } from '../../api/discovery';
	import { localeStore, tr } from '../../i18n';

	type Obj = Record<string, unknown>;
	interface SchemaRow { path: string; name: string; depth: number; type: string; required: boolean; description: string; hasChildren: boolean; truncated: boolean }
	interface ChildSpec { props: Obj; req: Set<string>; arr: string }

	const MAX_DEPTH = 6;
	const MAX_NODES = 400;

	let { clusterId, definition }: { clusterId: string; definition: CustomDefinition } = $props();
	let loc = $derived($localeStore);
	let selectedVersion = $state('');
	let expanded = $state<Record<string, boolean>>({});
	let preferredVersion = $derived(definition.versions.find((v) => v.storage) ?? definition.versions.find((v) => v.served) ?? definition.versions[0] ?? null);
	let activeVersion = $derived(definition.versions.find((v) => v.name === selectedVersion) ?? preferredVersion);

	function asObj(value: unknown): Obj | null {
		return value && typeof value === 'object' && !Array.isArray(value) ? (value as Obj) : null;
	}
	function unwrapSchema(raw: unknown): Obj | null {
		const obj = asObj(raw);
		return obj ? ((!asObj(obj.properties) ? asObj(obj.openAPIV3Schema) : null) ?? obj) : null;
	}
	function schemaType(node: Obj, depth = 0): string {
		if (depth > 4) return '…';
		if (node['x-kubernetes-int-or-string'] === true) return 'int-or-string';
		const items = asObj(node.items);
		const add = asObj(node.additionalProperties);
		if (Array.isArray(node.type)) return node.type.filter((t): t is string => typeof t === 'string').join(' | ') || 'any';
		if (node.type === 'array' && items) return `array<${schemaType(items, depth + 1)}>`;
		if (node.type === 'object' && add) return `map<${schemaType(add, depth + 1)}>`;
		if (typeof node.type === 'string') return typeof node.format === 'string' && node.format ? `${node.type} (${node.format})` : node.type;
		if (asObj(node.properties)) return 'object';
		if (items) return `array<${schemaType(items, depth + 1)}>`;
		if (add) return `map<${schemaType(add, depth + 1)}>`;
		for (const comb of ['oneOf', 'anyOf', 'allOf'] as const) {
			const list = node[comb];
			if (Array.isArray(list) && list.length) {
				const parts = list.slice(0, 4).map((e) => { const o = asObj(e); return o ? schemaType(o, depth + 1) : 'any'; });
				return `${comb}(${parts.join(' | ')}${list.length > 4 ? ' | …' : ''})`;
			}
		}
		return node['x-kubernetes-preserve-unknown-fields'] === true ? 'any (preserve)' : 'any';
	}
	function childContainer(node: Obj, seen = new Set<Obj>()): ChildSpec | null {
		if (seen.has(node)) return null;
		seen.add(node);
		const props = asObj(node.properties);
		if (props && Object.keys(props).length > 0) {
			const req = new Set(Array.isArray(node.required) ? node.required.filter((r): r is string => typeof r === 'string') : []);
			return { props, req, arr: '' };
		}
		const items = asObj(node.items);
		if (items) { const nested = childContainer(items, seen); return nested ? { ...nested, arr: `[]${nested.arr}` } : null; }
		const add = asObj(node.additionalProperties);
		return add && childContainer(add, seen) ? { props: { '[*]': add }, req: new Set(), arr: '' } : null;
	}
	function defaultExpanded(root: Obj | null): Record<string, boolean> {
		const out: Record<string, boolean> = {};
		const top = root ? childContainer(root) : null;
		if (!top) return out;
		for (const [key, val] of Object.entries(top.props)) {
			const obj = asObj(val);
			if (obj && childContainer(obj)) out[`${top.arr}${key === '[*]' ? '[*]' : key}`] = true;
		}
		return out;
	}
	function flattenSchema(root: Obj | null): { rows: SchemaRow[]; truncatedCount: boolean } {
		const rows: SchemaRow[] = [];
		let truncatedCount = false;
		const ancestors = new Set<Obj>();
		function walk(container: ChildSpec, parentPath: string, depth: number) {
			for (const key of Object.keys(container.props).sort((a, b) => a.localeCompare(b))) {
				if (rows.length >= MAX_NODES) { truncatedCount = true; return; }
				const node = asObj(container.props[key]);
				if (!node) continue;
				const path = key === '[*]' ? `${parentPath}${container.arr}[*]` : parentPath ? `${parentPath}${container.arr}.${key}` : `${container.arr}${key}`;
				const next = !ancestors.has(node) ? childContainer(node) : null;
				const truncated = Boolean(next) && depth >= MAX_DEPTH;
				const hasChildren = Boolean(next) && !truncated;
				rows.push({
					path, name: key, depth, type: schemaType(node), required: container.req.has(key),
					description: typeof node.description === 'string' ? node.description : '', hasChildren, truncated
				});
				if (hasChildren && next && expanded[path]) {
					ancestors.add(node);
					walk(next, path, depth + 1);
					ancestors.delete(node);
				}
			}
		}
		const top = root ? childContainer(root) : null;
		if (root && top) { ancestors.add(root); walk(top, '', 0); }
		return { rows, truncatedCount };
	}

	let activeSchema = $derived(unwrapSchema(activeVersion?.schema));
	let schemaDescription = $derived(typeof activeSchema?.description === 'string' ? activeSchema.description : '');
	let schemaTree = $derived(flattenSchema(activeSchema));
	let prevDefKey = '';
	let prevSchemaKey = '';
	$effect(() => {
		const defKey = `${definition.group}/${definition.resource}:${definition.versions.map((v) => v.name).join(',')}`;
		if (defKey !== prevDefKey) { prevDefKey = defKey; selectedVersion = preferredVersion?.name ?? ''; }
	});
	$effect(() => {
		const schemaKey = `${definition.group}/${definition.resource}:${activeVersion?.name ?? ''}`;
		if (schemaKey !== prevSchemaKey) { prevSchemaKey = schemaKey; expanded = defaultExpanded(activeSchema); }
	});
	const instancesHref = (version: string) => genericPath(clusterId, { group: definition.group, version, resource: definition.resource });
	const toggle = (path: string) => { expanded = { ...expanded, [path]: !expanded[path] }; };
</script>

<section class="detail-section" aria-labelledby="crd-versions-heading">
	<h2 id="crd-versions-heading" class="section-title">
		<span>{tr(loc, 'Версии и объекты', 'Versions & instances')} ({definition.versions.length})</span>
		<span class="crd-meta-scope">{definition.namespaced ? 'Namespaced' : 'Cluster'}</span>
	</h2>
	{#if definition.versions.length === 0}
		<p class="crd-empty">{tr(loc, 'Версии не указаны.', 'No versions defined.')}</p>
	{:else}
		<div class="table-wrap">
			<table class="crd-table" aria-label={tr(loc, 'Версии CRD', 'CRD versions')}>
				<thead><tr><th scope="col">{tr(loc, 'Версия', 'Version')}</th><th scope="col">Served</th><th scope="col">Storage</th><th scope="col">{tr(loc, 'Объекты', 'Instances')}</th><th scope="col">{tr(loc, 'Схема', 'Schema')}</th></tr></thead>
				<tbody>
					{#each definition.versions as v, i (`${v.name}-${i}`)}
						<tr>
							<td class="mono">{v.name}</td>
							<td class:crd-muted={!v.served}>{v.served ? tr(loc, 'Да', 'Yes') : tr(loc, 'Нет', 'No')}</td>
							<td class:crd-muted={!v.storage}>{v.storage ? tr(loc, 'Да', 'Yes') : tr(loc, 'Нет', 'No')}</td>
							<td>{#if v.served && definition.resource && v.name}<a class="detail-sub-link" href={instancesHref(v.name)}>{tr(loc, 'Открыть объекты', 'View instances')}</a>{:else}<span class="crd-muted">{tr(loc, 'не обслуживается', 'not served')}</span>{/if}</td>
							<td><button type="button" class="schema-select-btn" class:active={activeVersion?.name === v.name} aria-pressed={activeVersion?.name === v.name} onclick={() => (selectedVersion = v.name)}>{activeVersion?.name === v.name ? tr(loc, 'Выбрана', 'Selected') : tr(loc, 'Показать', 'View')}</button></td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</section>

<section class="detail-section" aria-labelledby="crd-schema-heading">
	<div class="section-title crd-schema-header">
		<h2 id="crd-schema-heading">{tr(loc, 'Схема OpenAPI', 'OpenAPI schema')}</h2>
		{#if definition.versions.length > 0}
			<label class="crd-version-label" for="crd-schema-version">
				<span>{tr(loc, 'Версия', 'Version')}</span>
				<select id="crd-schema-version" class="crd-version-select" value={activeVersion?.name ?? ''} onchange={(e) => (selectedVersion = e.currentTarget.value)}>
					{#each definition.versions as v, i (`opt-${v.name}-${i}`)}
						<option value={v.name}>{v.name}{v.storage ? ' (storage)' : ''}{!v.served ? tr(loc, ' (не обсл.)', ' (not served)') : ''}</option>
					{/each}
				</select>
			</label>
		{/if}
	</div>
	{#if !activeSchema}
		<p class="crd-empty">{tr(loc, 'Схема OpenAPI не указана для этой версии.', 'No OpenAPI schema provided for this version.')}</p>
	{:else}
		{#if schemaDescription}<p class="crd-desc">{schemaDescription}</p>{/if}
		{#if schemaTree.rows.length === 0}
			<p class="crd-empty">{tr(loc, 'Свойства не объявлены.', 'No properties defined.')}</p>
		{:else}
			<div class="table-wrap">
				<table class="crd-table" aria-label={tr(loc, `Поля схемы ${activeVersion?.name ?? ''}`.trim(), `Schema fields ${activeVersion?.name ?? ''}`.trim())}>
					<thead><tr><th scope="col">{tr(loc, 'Поле', 'Field')}</th><th scope="col">{tr(loc, 'Тип', 'Type')}</th><th scope="col">{tr(loc, 'Обязат.', 'Required')}</th><th scope="col">{tr(loc, 'Описание', 'Description')}</th></tr></thead>
					<tbody>
						{#each schemaTree.rows as row (row.path)}
							{@const isOpen = Boolean(expanded[row.path])}
							<tr>
								<td class="mono field-cell" style={`padding-left: ${12 + row.depth * 16}px`}>
									{#if row.hasChildren}<button type="button" class="schema-toggle" aria-expanded={isOpen} aria-label={tr(loc, `${isOpen ? 'Свернуть' : 'Развернуть'} ${row.path}`, `${isOpen ? 'Collapse' : 'Expand'} ${row.path}`)} onclick={() => toggle(row.path)}>{isOpen ? '▾' : '▸'}</button>{:else}<span class="schema-spacer" aria-hidden="true"></span>{/if}
									<span>{row.name}</span>
									{#if row.truncated}<span class="depth-note">{tr(loc, `макс. глубина (${MAX_DEPTH})`, `max depth (${MAX_DEPTH})`)}</span>{/if}
								</td>
								<td class="mono type-cell">{row.type}</td>
								<td class={row.required ? 'req-yes' : 'crd-muted'}>{row.required ? tr(loc, 'Да', 'Yes') : '—'}</td>
								<td class="desc-cell">{row.description || '—'}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
			{#if schemaTree.truncatedCount}<p class="crd-empty">{tr(loc, `Показаны первые ${MAX_NODES} полей. Полная схема доступна во вкладке YAML.`, `Showing first ${MAX_NODES} fields. Full schema is available in the YAML tab.`)}</p>{/if}
		{/if}
	{/if}
</section>

<style>
	.detail-section h2 { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.crd-meta-scope { font-size: 11.5px; font-weight: 400; color: var(--text-muted); }
	.crd-schema-header { flex-wrap: wrap; gap: 8px; }
	.crd-version-label { display: inline-flex; align-items: center; gap: 6px; font-size: 12px; font-weight: 400; color: var(--text-muted); }
	.crd-version-select { height: 26px; padding: 0 8px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--bg-card); color: var(--text-bright); font-family: var(--font-mono); font-size: 12px; }
	.crd-version-select:focus-visible, .schema-toggle:focus-visible, .schema-select-btn:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 1px; }
	.table-wrap { overflow-x: auto; }
	.crd-table { width: 100%; border-collapse: collapse; font-size: 12px; text-align: left; }
	.crd-table th, .crd-table td { padding: 6px 12px; border-bottom: 1px solid var(--border-subtle); vertical-align: top; }
	.crd-table tbody tr:last-child td { border-bottom: 0; }
	.crd-table th { font-size: 11.5px; font-weight: 500; color: var(--text-muted); background: var(--bg-subtle); white-space: nowrap; }
	.mono { font-family: var(--font-mono); color: var(--text-bright); }
	.field-cell { white-space: nowrap; }
	.type-cell { color: var(--text-muted); overflow-wrap: anywhere; }
	.desc-cell { color: var(--text); overflow-wrap: anywhere; min-width: 180px; line-height: 1.4; }
	.req-yes { color: var(--text-bright); font-weight: 500; white-space: nowrap; }
	.crd-muted, .depth-note { color: var(--text-muted); }
	.depth-note { margin-left: 6px; font-family: var(--font-sans); font-size: 11px; }
	.schema-toggle, .schema-spacer { display: inline-flex; width: 16px; height: 16px; align-items: center; justify-content: center; margin-right: 4px; vertical-align: middle; }
	.schema-toggle { color: var(--text-muted); cursor: pointer; border-radius: var(--radius-sm); }
	.schema-toggle:hover { color: var(--text-bright); background: var(--bg-hover); }
	.schema-select-btn { padding: 2px 8px; border: 1px solid var(--border); border-radius: var(--radius-sm); background: var(--bg-card); color: var(--text); font-size: 11.5px; cursor: pointer; }
	.schema-select-btn:hover { background: var(--bg-hover); color: var(--text-bright); }
	.schema-select-btn.active { border-color: var(--accent); background: var(--bg-selected); color: var(--text-bright); font-weight: 500; }
	.crd-empty { margin: 0; padding: 10px 12px; font-size: 12px; color: var(--text-muted); }
	.crd-desc { margin: 0; padding: 8px 12px; font-size: 12px; color: var(--text-muted); border-bottom: 1px solid var(--border-subtle); overflow-wrap: anywhere; }
	@media (max-width: 560px) { .schema-select-btn, .crd-version-select { min-height: 36px; } }
</style>
