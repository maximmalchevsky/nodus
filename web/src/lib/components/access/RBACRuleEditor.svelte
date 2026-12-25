<script lang="ts">
	import { tick } from 'svelte';
	import { Plus, X } from '@lucide/svelte';
	import { localeStore, tr } from '../../i18n';
	import { validAPIGroup, validResource, type BuilderDraft, type BuilderRule } from './rbacBuilder';
	import { RULE_CATALOG, RULE_PRESETS, RULE_VERBS, isClusterResource, ruleVerbs } from './rbacRuleCatalog';

	interface Props {
		rules: BuilderRule[];
		scope: BuilderDraft['scope'];
	}

	let { rules = $bindable(), scope }: Props = $props();
	const id = $props.id();
	let loc = $derived($localeStore);
	let selected = $state('core:pods');
	let customGroup = $state('');
	let customResource = $state('');
	let presetSkipped = $state(false);
	let matrix = $state<HTMLTableElement>();
	let chooser: HTMLSelectElement;
	let rawNames: (string | undefined)[] = [];
	const presets = Object.keys(RULE_PRESETS) as (keyof typeof RULE_PRESETS)[];
	let labels = $derived({
		logs: tr(loc, 'Pod и логи', 'Pods and logs'),
		apps: tr(loc, 'Просмотр приложений', 'View workloads'),
		scale: tr(loc, 'Масштабирование', 'Scale deployments')
	});

	let custom = $derived(selected === 'custom');
	let group = $derived(custom ? customGroup.trim() : selected.split(':')[0]);
	let apiGroup = $derived(group === 'core' ? '' : group);
	let resource = $derived(custom ? customResource.trim() : selected.split(':')[1]);
	let blocked = $derived(scope !== 'cluster' && isClusterResource(apiGroup, resource));
	let invalid = $derived(!validAPIGroup(apiGroup) || !validResource(resource));

	$effect(() => {
		if (!custom && blocked) selected = 'core:pods';
	});

	function parseNames(value: string) {
		return value.split(',').map((name) => name.trim());
	}

	function sameNames(a: string[], b: string[]) {
		return a.length === b.length && a.every((name, i) => name === b[i]);
	}

	function nameValue(index: number, rule: BuilderRule) {
		const raw = rawNames[index];
		if (raw !== undefined && sameNames(parseNames(raw), rule.resourceNames)) return raw;
		return rule.resourceNames.join(',');
	}

	function update(index: number, patch: Partial<BuilderRule>) {
		presetSkipped = false;
		rules = rules.map((rule, i) => i === index ? { ...rule, ...patch } : rule);
	}

	function preset(key: keyof typeof RULE_PRESETS) {
		// Never merge a grant into a rule the user has narrowed by verb or object name.
		const additions = RULE_PRESETS[key].filter((item) =>
			!rules.some((r) => r.apiGroup === item.apiGroup && r.resource === item.resource)
		);
		presetSkipped = additions.length < RULE_PRESETS[key].length;
		if (additions.length) {
			rawNames.length = rules.length;
			rules = [...rules, ...additions];
		}
	}

	async function add() {
		if (blocked || invalid) return;
		presetSkipped = false;
		rawNames.length = rules.length;
		rules = [...rules, { apiGroup, resource, verbs: [], resourceNames: [] }];
		await tick();
		matrix?.tBodies[rules.length - 1]?.querySelector<HTMLInputElement>('input')?.focus();
	}

	async function remove(index: number) {
		presetSkipped = false;
		rawNames.splice(index, 1);
		rules = rules.filter((_, i) => i !== index);
		await tick();
		const next = matrix?.tBodies[Math.min(index, rules.length - 1)];
		(next?.querySelector<HTMLButtonElement>('button') ?? chooser).focus();
	}

	function toggleVerb(index: number, verb: string, checked: boolean) {
		const verbs = rules[index].verbs;
		update(index, { verbs: RULE_VERBS.filter((v) => v === verb ? checked : verbs.includes(v)) });
	}

	async function toggleNames(index: number, checked: boolean) {
		// [''] keeps export blocked until an exact name is entered or the restriction is removed.
		rawNames[index] = undefined;
		update(index, { resourceNames: checked ? [''] : [] });
		await tick();
		if (checked) matrix?.tBodies[index]?.querySelector<HTMLInputElement>('[name=resourceNames]')?.focus();
	}
</script>

<section class="rule-editor" aria-labelledby={id}>
	<header>
		<h3 id={id}>{tr(loc, 'Разрешения', 'Permissions')}</h3>
		<div class="presets">
			{#each presets as key}
				<button
					type="button"
					class="btn btn-sm"
					data-preset={key}
					title={RULE_PRESETS[key].map((r) => r.resource + ' · ' + r.verbs.join(', ')).join('\n')}
					onclick={() => preset(key)}
				>{labels[key]}</button>
			{/each}
		</div>
	</header>
	{#if presetSkipped}
		<p role="status">{tr(loc, 'Ресурсы, для которых уже есть правила, пропущены.', 'Resources with existing rules were skipped.')}</p>
	{/if}

	<div class="add-row">
		<select
			name="ruleResource"
			class="input"
			bind:this={chooser}
			value={selected}
			onchange={(e) => selected = e.currentTarget.value}
			aria-label={tr(loc, 'Ресурс для нового правила', 'Resource for new rule')}
		>
			<option value="custom">{tr(loc, 'Другой ресурс / CRD', 'Other resource / CRD')}</option>
			{#each RULE_CATALOG as entry}
				{@const key = entry.apiGroup || 'core'}
				{@const options = scope === 'cluster' ? [...entry.resources, ...(entry.cluster ?? [])] : entry.resources}
				{#if options.length}
					<optgroup label={key}>
						{#each options as option}
							<option value={key + ':' + option}>{option} · {key}</option>
						{/each}
					</optgroup>
				{/if}
			{/each}
		</select>
		<button
			type="button"
			class="btn"
			data-testid="rule-add"
			disabled={blocked || invalid}
			onclick={add}
		>
			<Plus size={13} aria-hidden="true" />
			{tr(loc, 'Добавить правило', 'Add rule')}
		</button>
	</div>
	{#if custom}
		<div class="custom">
			<label>
				{tr(loc, 'Группа API без версии', 'API group without version')}
				<input class="input mono" name="ruleApiGroup" placeholder="example.com" autocomplete="off" spellcheck="false" bind:value={customGroup} />
			</label>
			<label>
				{tr(loc, 'Ресурс / подресурс', 'Resource / subresource')}
				<input class="input mono" name="ruleCustomResource" placeholder="widgets/status" autocomplete="off" spellcheck="false" bind:value={customResource} />
			</label>
		</div>
		<p>
			{tr(loc, 'Для core оставьте группу пустой. Укажите ресурс во множественном числе.', 'Leave the group empty for core. Use the plural resource name.')}
		</p>
	{/if}
	{#if blocked}
		<p class="error" role="alert">{tr(loc, 'Ресурс доступен только на уровне кластера.', 'This resource requires cluster scope.')}</p>
	{:else if custom && customResource && invalid}
		<p class="error" role="alert">{tr(loc, 'Проверьте группу и ресурс. Маски * не поддерживаются.', 'Check the group and resource. Wildcards are unsupported.')}</p>
	{/if}

	{#if rules.length}
		<div class="matrix">
			<table bind:this={matrix} aria-labelledby={id}>
				<thead>
					<tr>
						<th scope="col">{tr(loc, 'Ресурс', 'Resource')}</th>
						{#each RULE_VERBS as verb}
							<th scope="col" class="mono">{verb}</th>
						{/each}
						<th scope="col">{tr(loc, 'По имени', 'By name')}</th>
						<th scope="col" aria-label={tr(loc, 'Удалить', 'Remove')}></th>
					</tr>
				</thead>
				{#each rules as rule, i}
					{@const named = rule.resourceNames.length > 0}
					{@const subresource = rule.resource.includes('/')}
					{@const verbs = ruleVerbs(rule.apiGroup, rule.resource)}
					{@const label = (i + 1) + '. ' + rule.resource + ' · ' + (rule.apiGroup || 'core')}
					<tbody data-resource={rule.resource} data-api-group={rule.apiGroup}>
						<tr>
							<th scope="row" class="mono">
								{rule.resource}
								<small>{rule.apiGroup || 'core'}</small>
							</th>
							{#each RULE_VERBS as verb}
								<td>
									{#if verbs.includes(verb)}
										<label class="check">
											<input
												type="checkbox"
												value={verb}
												aria-label={label + ' ' + verb}
												checked={rule.verbs.includes(verb)}
												disabled={named && !subresource && verb === 'create' && !rule.verbs.includes(verb)}
												onchange={(e) => toggleVerb(i, verb, e.currentTarget.checked)}
											/>
										</label>
									{:else}
										<span aria-hidden="true">—</span>
									{/if}
								</td>
							{/each}
							<td>
								<label class="check">
									<input
										type="checkbox"
										name="restrictNames"
										aria-label={tr(loc, 'Ограничить по имени', 'Restrict by name') + ' ' + label}
										checked={named}
										disabled={!subresource && rule.verbs.includes('create') && !named}
										onchange={(e) => toggleNames(i, e.currentTarget.checked)}
									/>
								</label>
							</td>
							<td>
								<button
									class="btn btn-ghost"
									type="button"
									data-testid="rule-remove"
									aria-label={tr(loc, 'Удалить правило', 'Remove rule') + ' ' + label}
									onclick={() => remove(i)}
								><X size={14} aria-hidden="true" /></button>
							</td>
						</tr>
						{#if named}
							<tr>
								<td colspan={RULE_VERBS.length + 3}>
									<label class="names">
										{tr(loc, 'Имена через запятую', 'Comma-separated names')}
										<input
											class="input mono"
											type="text"
											name="resourceNames"
											placeholder="api,worker"
											autocomplete="off"
											spellcheck="false"
											value={nameValue(i, rule)}
											oninput={(e) => {
												const raw = e.currentTarget.value;
												rawNames[i] = raw;
												update(i, { resourceNames: parseNames(raw) });
											}}
										/>
									</label>
								</td>
							</tr>
						{/if}
					</tbody>
				{/each}
			</table>
		</div>
		<p>{tr(loc, '«По имени» ограничивает правило конкретными объектами. Для create основного ресурса ограничение недоступно.', 'By name limits a rule to specific objects. It is unavailable for top-level create.')}</p>
	{/if}
</section>

<style>
	.rule-editor { min-width: 0; }
	header, .add-row, .custom, .presets, .names {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 8px;
	}
	header { justify-content: space-between; }
	h3 {
		font-size: 13px;
		font-weight: 600;
		color: var(--text-bright);
	}
	.presets { gap: 5px; }
	.add-row, .custom, .matrix { margin-top: 8px; }
	.add-row .btn { height: 28px; font-size: 12px; }
	.input {
		min-width: 0;
		width: 100%;
		height: 28px;
		font-size: 12px;
		padding: 0 7px;
	}
	select, .custom label, .names input { flex: 1 1 165px; min-width: 0; }
	.custom label { display: grid; gap: 4px; }
	p, .custom label, .names {
		color: var(--text-muted);
		font-size: 11px;
	}
	p { margin: 6px 0 0; }
	p.error { color: var(--status-error); }
	.matrix { overflow-x: auto; }
	table {
		border-collapse: collapse;
		width: 100%;
		font-size: 11px;
	}
	tbody { border-top: 1px solid var(--border-subtle); }
	th, td {
		padding: 4px 3px;
		text-align: center;
		color: var(--text-muted);
		white-space: nowrap;
		font-weight: 500;
	}
	th:first-child {
		text-align: left;
		padding-left: 0;
		min-width: 100px;
		width: 100%;
		max-width: 140px;
		white-space: normal;
		overflow-wrap: anywhere;
	}
	tbody th { color: var(--text-bright); font-size: 12px; }
	small { display: block; color: var(--text-muted); font-size: 11px; }
	td .btn { padding: 0; width: 24px; height: 24px; }
	.check {
		display: grid;
		place-items: center;
		min-width: 24px;
		min-height: 28px;
		cursor: pointer;
	}
	.check input { accent-color: var(--accent-bg); cursor: pointer; }
	.check input:disabled { cursor: not-allowed; }
	.names { margin-bottom: 4px; }
</style>
