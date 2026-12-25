<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { isValidAccessNamespace } from '$lib/api/access';
	import RBACBuilder from '$lib/components/access/RBACBuilder.svelte';
	import { activeClusterId, availableNamespacesStore } from '$lib/stores/clusters';

	let ns = $derived(page.url.searchParams.get('ns')?.trim() ?? '');
	// Only reuse suggestions already loaded by the originating Access view.
	const suggestions = $activeClusterId ? [...$availableNamespacesStore] : [];
	onMount(() => activeClusterId.set(null));
</script>

{#key ns}
	<RBACBuilder namespace={isValidAccessNamespace(ns) ? ns : ''} nsSuggestions={suggestions} />
{/key}
