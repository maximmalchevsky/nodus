<script lang="ts">
 import { page } from '$app/state';
 import GenericResourceWorkbench from '$lib/components/resources/GenericResourceWorkbench.svelte';
 let target=$derived({group:page.params.group==='_core'?'':page.params.group||'',version:page.params.version||'',resource:page.params.resource||''});
</script>
<GenericResourceWorkbench clusterId={page.params.id||''} {target} selectedNamespace={page.params.namespace} selectedName={page.params.name}/>
