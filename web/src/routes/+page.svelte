<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';

	onMount(() => {
		goto('/clusters', { replace: true, reset: false });
	});
</script>

<div class="empty-state">
	<div class="loading-spinner"></div>
	<p class="empty-state-desc" style="margin-top: 12px;">Загрузка Nodus...</p>
</div>
