<script lang="ts">
	import { page } from '$app/state';
	import HelmList from '$lib/components/helm/HelmList.svelte';
	import { normalizeNamespaceParam } from '$lib/components/helm/helmListModel';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(normalizeNamespaceParam(page.url.searchParams.get('ns')));
</script>

{#key clusterId}
	<HelmList {clusterId} {namespace} />
{/key}
