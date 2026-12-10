<script lang="ts">
	import { untrack, type Component } from 'svelte';

	let { component: View, initial }: { component: Component<any>; initial: Record<string, any> } = $props();
	let current = $state({ ...untrack(() => initial) });

	export function update(next: Record<string, any>) {
		current = { ...current, ...next };
	}
</script>

<View {...current} />
