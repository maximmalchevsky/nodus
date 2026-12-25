<script lang="ts">
	import { tick } from 'svelte';
	import { Plus, X } from '@lucide/svelte';
	import { localeStore, tr } from '../../i18n';
	import type { BuilderSubject } from './rbacBuilder';

	interface Props {
		subjects: BuilderSubject[];
		namespace: string;
		nsSuggestions: string[];
	}

	let { subjects = $bindable(), namespace, nsSuggestions }: Props = $props();
	let loc = $derived($localeStore);
	const uid = $props.id();
	const listId = `rbac-subject-namespaces-${uid}`;
	let rows: HTMLDivElement;
	let addButton: HTMLButtonElement;

	function update(index: number, patch: Partial<BuilderSubject>) {
		subjects = subjects.map((item, i) => i === index ? { ...item, ...patch } : item);
	}

	function changeKind(index: number, kind: BuilderSubject['kind']) {
		const item = subjects[index];
		if (item.kind === kind) return;
		if (kind === 'ServiceAccount' && !item.namespace && namespace && item.followBindingNamespace === undefined) {
			update(index, { kind, namespace, followBindingNamespace: true });
		} else {
			update(index, { kind });
		}
	}

	async function add() {
		subjects = [...subjects, { kind: 'User', name: '', namespace: '' }];
		await tick();
		rows.lastElementChild?.querySelector('select')?.focus();
	}

	async function remove(index: number) {
		subjects = subjects.filter((_, i) => i !== index);
		await tick();
		const adjacent = rows.children[index] ?? rows.lastElementChild;
		(adjacent?.querySelector('select') ?? addButton).focus();
	}
</script>

<section class="subject-editor" aria-labelledby={uid}>
	<header>
		<h3 id={uid}>{tr(loc, 'Кому выдать права', 'Grant access to')}</h3>
		<button class="btn btn-sm" type="button" bind:this={addButton} onclick={add}>
			<Plus size={13} aria-hidden="true" />
			{tr(loc, 'Добавить', 'Add subject')}
		</button>
	</header>
	<datalist id={listId}>
		{#each nsSuggestions as ns}
			<option value={ns}></option>
		{/each}
	</datalist>
	<div bind:this={rows}>
		{#each subjects as item, i}
			<div class="subject-row" class:service={item.kind === 'ServiceAccount'}>
				<label>
					<span>{tr(loc, 'Тип', 'Kind')}</span>
					<select
						class="input"
						value={item.kind}
						onchange={(e) => changeKind(i, e.currentTarget.value as BuilderSubject['kind'])}
					>
						<option value="User">User</option>
						<option value="Group">Group</option>
						<option value="ServiceAccount">ServiceAccount</option>
					</select>
				</label>
				<label>
					<span>{tr(loc, 'Имя', 'Name')}</span>
					<input
						class="input mono"
						type="text"
						autocomplete="off"
						autocapitalize="off"
						spellcheck="false"
						placeholder={item.kind === 'User' ? 'alice@example.com' : item.kind === 'Group' ? 'platform-team' : 'deployer'}
						value={item.name}
						oninput={(e) => update(i, { name: e.currentTarget.value })}
					/>
				</label>
				{#if item.kind === 'ServiceAccount'}
					<label class="subject-ns">
						<span>Namespace{item.followBindingNamespace && namespace ? tr(loc, ' (авто)', ' (auto)') : ''}</span>
						<input
							class="input mono"
							type="text"
							list={listId}
							autocomplete="off"
							autocapitalize="off"
							spellcheck="false"
							placeholder="apps"
							value={item.namespace}
							oninput={(e) => update(i, { namespace: e.currentTarget.value, followBindingNamespace: false })}
						/>
					</label>
				{/if}
				<button
					type="button"
					class="btn btn-ghost subject-remove"
					aria-label={tr(loc, `Удалить субъекта ${i + 1}`, `Remove subject ${i + 1}`)}
					onclick={() => remove(i)}
				>
					<X size={14} aria-hidden="true" />
				</button>
			</div>
		{/each}
	</div>
</section>

<style>
	.subject-editor {
		container-type: inline-size;
		min-width: 0;
	}

	header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	h3 {
		margin: 0;
		color: var(--text-bright);
		font-size: 13px;
		font-weight: 600;
	}

	.subject-row {
		display: grid;
		grid-template-columns: 134px minmax(0, 1fr) 28px;
		gap: 8px;
		align-items: end;
		margin-top: 8px;
	}

	.subject-row.service {
		grid-template-columns: 134px minmax(0, 1fr) 28% 28px;
	}

	label {
		display: grid;
		min-width: 0;
		gap: 4px;
		color: var(--text-muted);
		font-size: 11px;
	}

	.input {
		height: 28px;
		min-width: 0;
		width: 100%;
		padding: 0 7px;
		font-size: 12px;
	}

	.subject-remove {
		padding: 0;
		color: var(--text-muted);
	}

	@container (max-width: 430px) {
		.subject-row.service {
			grid-template-columns: 134px minmax(0, 1fr) 28px;
		}

		.subject-ns {
			grid-row: 2;
			grid-column: 1 / 3;
		}
	}

	@container (max-width: 310px) {
		.subject-row, .subject-row.service {
			grid-template-columns: minmax(0, 1fr) 28px;
		}

		label, .subject-ns {
			grid-column: 1;
			grid-row: auto;
		}

		.subject-remove {
			grid-area: 1 / 2;
		}
	}
</style>
