<script lang="ts">
	import { page } from '$app/state';
	import HpaView from '$lib/components/hpa/HpaView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '');
</script>

{#key clusterId}
	<HpaView {clusterId} {namespace} />
{/key}
