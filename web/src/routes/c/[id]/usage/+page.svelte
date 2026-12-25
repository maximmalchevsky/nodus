<script lang="ts">
	import { page } from '$app/state';
	import UsageView from '$lib/components/usage/UsageView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '');
	let kind = $derived(page.url.searchParams.get('kind')?.trim() || '');
	let name = $derived(page.url.searchParams.get('name')?.trim() || '');
</script>

{#key clusterId}
	<UsageView {clusterId} {namespace} {kind} {name} />
{/key}
