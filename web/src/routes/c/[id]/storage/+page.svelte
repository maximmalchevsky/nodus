<script lang="ts">
	import { page } from '$app/state';
	import StorageView from '$lib/components/storage/StorageView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '*');
	let claim = $derived(page.url.searchParams.get('claim')?.trim() || '');
</script>

{#key clusterId}
	<StorageView {clusterId} {namespace} {claim} />
{/key}
