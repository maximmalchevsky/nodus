<script lang="ts">
 import { page } from '$app/state';
 import APICatalog from '$lib/components/resources/APICatalog.svelte';
</script>
<APICatalog clusterId={page.params.id||''}/>
