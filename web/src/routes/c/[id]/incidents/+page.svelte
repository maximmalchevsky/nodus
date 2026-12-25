<script lang="ts">
	import { page } from '$app/state';
	import IncidentsView from '$lib/components/incidents/IncidentsView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '*');
</script>

{#key clusterId}
	<IncidentsView {clusterId} {namespace} />
{/key}
