<script lang="ts">
	import { page } from '$app/state';
	import MaintenanceView from '$lib/components/maintenance/MaintenanceView.svelte';

	let clusterId = $derived(page.params.id || '');
	let node = $derived(page.url.searchParams.get('node')?.trim() || '');
</script>

{#key clusterId}
	<MaintenanceView {clusterId} {node} />
{/key}
