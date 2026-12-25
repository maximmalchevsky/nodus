<script lang="ts">
	import { page } from '$app/state';
	import AuditView from '$lib/components/audit/AuditView.svelte';
</script>

{#key page.params.id}
	<AuditView clusterId={page.params.id || ''} />
{/key}
