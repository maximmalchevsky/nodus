<script lang="ts">
	import { page } from '$app/state';
	import PolicyTraceView from '$lib/components/policy-trace/PolicyTraceView.svelte';

	const REQUIRED_KEYS = ['fromNamespace', 'fromPod', 'toNamespace', 'toPod', 'port'] as const;

	let clusterId = $derived(page.params.id || '');
	let hasDuplicateParams = $derived(
		REQUIRED_KEYS.some((key) => page.url.searchParams.getAll(key).length > 1)
	);
	let fromNamespace = $derived(page.url.searchParams.get('fromNamespace')?.trim() || '');
	let fromPod = $derived(page.url.searchParams.get('fromPod')?.trim() || '');
	let toNamespace = $derived(page.url.searchParams.get('toNamespace')?.trim() || '');
	let toPod = $derived(page.url.searchParams.get('toPod')?.trim() || '');
	let port = $derived(page.url.searchParams.get('port')?.trim() || '');
</script>

{#key clusterId}
	<PolicyTraceView {clusterId} {fromNamespace} {fromPod} {toNamespace} {toPod} {port} {hasDuplicateParams} />
{/key}
