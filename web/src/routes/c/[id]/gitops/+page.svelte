<script lang="ts">
	import { page } from '$app/state';
	import GitOpsList from '$lib/components/gitops/GitOpsList.svelte';
	import { normalizeNamespaceParam } from '$lib/components/gitops/gitOpsList';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(normalizeNamespaceParam(page.url.searchParams.get('ns')));
</script>

{#key clusterId}
	<GitOpsList {clusterId} {namespace} />
{/key}
