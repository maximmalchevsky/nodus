<script lang="ts">
	import { page } from '$app/state';
	import SchedulesView from '$lib/components/schedules/SchedulesView.svelte';

	let clusterId = $derived(page.params.id || '');
	let namespace = $derived(page.url.searchParams.get('ns')?.trim() || '');
</script>

{#key clusterId}
	<SchedulesView {clusterId} {namespace} />
{/key}
