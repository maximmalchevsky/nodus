<script lang="ts">
	import { localeStore, tr } from '../../i18n';

	interface Props {
		namespaces: string[];
		selectedNamespace: string;
		isForbidden?: boolean;
		onSelect: (ns: string) => void;
	}

	let {
		namespaces = [],
		selectedNamespace = '*',
		isForbidden = false,
		onSelect
	}: Props = $props();

	let loc = $derived($localeStore);
	let manualMode = $state(false);
	let manualInput = $state('');

	function handleDropdownChange(e: Event) {
		const target = e.target as HTMLSelectElement;
		const val = target.value;
		if (val === '__manual__') {
			manualMode = true;
			manualInput = selectedNamespace === '*' ? '' : selectedNamespace;
		} else {
			manualMode = false;
			onSelect(val);
		}
	}

	function handleManualSubmit(e: SubmitEvent) {
		e.preventDefault();
		const trimmed = manualInput.trim();
		if (trimmed) {
			onSelect(trimmed);
		} else {
			onSelect('*');
		}
	}
</script>

<div class="namespace-filter">
	{#if isForbidden || manualMode}
		<form class="manual-ns-form" onsubmit={handleManualSubmit}>
			<label class="field-label" for="manual-ns-input">
				{tr(loc, 'Пространство имён', 'Namespace')} {isForbidden ? tr(loc, '(список недоступен: 403)', '(list unavailable: 403)') : ''}:
			</label>
			<div class="inline-actions">
				<input
					id="manual-ns-input"
					class="input input-sm"
					type="text"
					placeholder={tr(loc, 'default, kube-system или *', 'default, kube-system or *')}
					bind:value={manualInput}
				/>
				<button type="submit" class="btn btn-sm btn-primary">{tr(loc, 'Применить', 'Apply')}</button>
				{#if !isForbidden && namespaces.length > 0}
					<button
						type="button"
						class="btn btn-sm btn-ghost"
						onclick={() => (manualMode = false)}
					>
						{tr(loc, 'К списку', 'Back to list')}
					</button>
				{/if}
			</div>
		</form>
	{:else}
		<label class="field-label" for="ns-select">Namespace:</label>
		<select
			id="ns-select"
			class="select select-compact"
			value={selectedNamespace}
			onchange={handleDropdownChange}
		>
			<option value="*">{tr(loc, 'Все namespaces (*)', 'All namespaces (*)')}</option>
			{#each namespaces as ns (ns)}
				<option value={ns}>{ns}</option>
			{/each}
			<option value="__manual__">{tr(loc, 'Ввести вручную...', 'Enter manually...')}</option>
		</select>
	{/if}
</div>

<style>
	.namespace-filter {
		display: inline-flex;
		align-items: center;
		gap: 8px;
	}
	.manual-ns-form {
		display: inline-flex;
		align-items: center;
		gap: 8px;
	}
	.input-sm {
		padding: 3px 8px;
		font-size: 12px;
		width: 160px;
	}
</style>
