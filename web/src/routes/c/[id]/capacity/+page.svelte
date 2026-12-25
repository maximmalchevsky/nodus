<script lang="ts">
	import { page } from '$app/state';
	import CapacityView from '$lib/components/capacity/CapacityView.svelte';

	let clusterId = $derived(page.params.id || '');
</script>

{#key clusterId}
	<CapacityView {clusterId} />
{/key}
