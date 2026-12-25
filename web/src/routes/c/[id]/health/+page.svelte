<script lang="ts">
	import { tick } from 'svelte';
	import { snapshot } from '$app/navigation';
	import { page } from '$app/state';
	import HealthView from '$lib/components/health/HealthView.svelte';
	import { recallHealthFilters, rememberHealthFilters } from '$lib/components/health/healthNavigation';

	let clusterId = $derived(page.params.id || '');
	let view = $state<ReturnType<typeof HealthView>>();

	snapshot<string | null>({
		id: 'cluster-health-filters',
		capture: () => view ? rememberHealthFilters(clusterId, view.captureFilters()) : null,
		restore(token) {
			const target = view;
			const filters = recallHealthFilters(clusterId, token);
			if (!target || !filters) return;
			// Let the keyed view finish its initial cluster reset before restoring.
			void tick().then(() => {
				if (target === view) target.restoreFilters(filters);
			});
		}
	});
</script>

{#key clusterId}
	<HealthView {clusterId} bind:this={view} />
{/key}
