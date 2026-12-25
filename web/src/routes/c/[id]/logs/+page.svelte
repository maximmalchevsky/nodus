<script lang="ts">
	import { page } from '$app/state';
	import { isValidContainerName, isValidNamespace, isValidPodName } from '$lib/api/loki';
	import LokiLogSearch from '$lib/components/logs/LokiLogSearch.svelte';

	let clusterId = $derived(page.params.id || '');
	let rawNs = $derived(page.url.searchParams.get('ns')?.trim() || '');
	let initialNamespace = $derived(isValidNamespace(rawNs) ? rawNs : '');
	let rawPod = $derived(page.url.searchParams.get('pod')?.trim() || '');
	let initialPod = $derived(initialNamespace && isValidPodName(rawPod) ? rawPod : '');
	let rawContainer = $derived(page.url.searchParams.get('container')?.trim() || '');
	let initialContainer = $derived(initialNamespace && isValidContainerName(rawContainer) ? rawContainer : '');
</script>

{#key clusterId}
	<LokiLogSearch {clusterId} {initialNamespace} {initialPod} {initialContainer} />
{/key}
