<script lang="ts">
	import { page } from '$app/state';
	import AccessView from '$lib/components/access/AccessView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '');
	let pod = $derived(page.url.searchParams.get('pod')?.trim() || '');
</script>

{#key clusterId}
	<AccessView {clusterId} {namespace} {pod} />
{/key}
