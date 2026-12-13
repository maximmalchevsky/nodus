<script lang="ts">
	import type { Snippet } from 'svelte';
	import { page } from '$app/state';
	import type { ResourceKind } from '$lib/api/types';
	import { isValidResourceKind } from '$lib/resources/schemaRegistry';
	import { localeStore, tr } from '$lib/i18n';
	import ResourceWorkbench from '$lib/components/resources/ResourceWorkbench.svelte';
	import ErrorState from '$lib/components/common/ErrorState.svelte';

	let { children }: { children: Snippet } = $props();
	let loc = $derived($localeStore);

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
			title={tr(loc, 'Неизвестный тип ресурса', 'Unknown resource type')}
			message={tr(
				loc,
				`Тип ресурса "${resourceParam}" не поддерживается в каталоге Nodus.`,
				`Resource type "${resourceParam}" is not supported in the Nodus catalog.`
			)}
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

{@render children()}
