<script lang="ts">
	import { page } from '$app/state';
	import type { ResourceKind } from '$lib/api/types';
	import { isValidResourceKind } from '$lib/resources/schemaRegistry';
	import ResourceWorkbench from '$lib/components/resources/ResourceWorkbench.svelte';
	import ErrorState from '$lib/components/common/ErrorState.svelte';

	let clusterId = $derived(page.params.id || '');
	let resourceParam = $derived(page.params.resource || '');
	let namespaceParam = $derived(page.params.namespace);
	let nameParam = $derived(page.params.name);

	let validResource = $derived.by<ResourceKind | null>(() => {
		if (isValidResourceKind(resourceParam)) {
			return resourceParam;
		}
		return null;
	});
</script>

{#if !validResource || !clusterId}
	<div class="clusters-scroll">
		<ErrorState
			type="notfound"
			title="Неизвестный тип ресурса"
			message={`Тип ресурса "${resourceParam}" не поддерживается в каталоге Nodus.`}
		/>
	</div>
{:else}
	<ResourceWorkbench
		{clusterId}
		resource={validResource}
		selectedItemNamespace={namespaceParam}
		selectedItemName={nameParam}
	/>
{/if}
