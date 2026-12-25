<script lang="ts">
	import { page } from '$app/state';
	import BudgetView from '$lib/components/budget/BudgetView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '');
</script>

{#key clusterId}
	<BudgetView {clusterId} {namespace} />
{/key}
