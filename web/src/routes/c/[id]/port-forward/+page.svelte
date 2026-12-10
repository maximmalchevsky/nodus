<script lang="ts">
 import { page } from '$app/state';
 import PortForwardSessions from '$lib/components/resources/PortForwardSessions.svelte';
</script>

{#key page.params.id}
 <PortForwardSessions clusterId={page.params.id || ''} />
{/key}
