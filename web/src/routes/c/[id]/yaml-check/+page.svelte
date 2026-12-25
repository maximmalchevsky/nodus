<script lang="ts">
	import { page } from '$app/state';
	import YamlCheckView from '$lib/components/yaml-check/YamlCheckView.svelte';

	let clusterId = $derived(page.params.id || '');
</script>

{#key clusterId}
	<YamlCheckView {clusterId} />
{/key}
