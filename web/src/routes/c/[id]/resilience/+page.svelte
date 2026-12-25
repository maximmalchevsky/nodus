<script lang="ts">
	import { page } from '$app/state';
	import ResilienceView from '$lib/components/resilience/ResilienceView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '');
</script>

{#key clusterId}
	<ResilienceView {clusterId} {namespace} />
{/key}
