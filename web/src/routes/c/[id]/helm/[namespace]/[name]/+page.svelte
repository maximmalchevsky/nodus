<script lang="ts">
	import { page } from '$app/state';
	import HelmDetail from '$lib/components/helm/HelmDetail.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.params.namespace || '');
	let name = $derived(page.params.name || '');
	let listNamespace = $derived(page.url.searchParams.get('ns'));
</script>

{#key JSON.stringify([clusterId, namespace, name])}
	<HelmDetail {clusterId} {namespace} {name} {listNamespace} />
{/key}
