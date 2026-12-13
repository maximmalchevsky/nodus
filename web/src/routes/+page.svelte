<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { localeStore, tr } from '$lib/i18n';

	let loc = $derived($localeStore);

	onMount(() => {
		goto('/clusters', { replace: true, reset: false });
	});
</script>

<div class="empty-state">
	<div class="loading-spinner"></div>
	<p class="empty-state-desc" style="margin-top: 12px;">{tr(loc, 'Загрузка Nodus...', 'Loading Nodus...')}</p>
</div>
