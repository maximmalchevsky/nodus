<script lang="ts">
	interface Props {
		status: string;
		kind?: 'pod' | 'node' | 'cluster' | 'general';
	}

	let { status, kind = 'general' }: Props = $props();

	let badgeClass = $derived.by(() => {
		const s = (status || '').toLowerCase();

		if (kind === 'cluster') {
			if (s === 'connected') return 'badge-success';
			if (s === 'unreachable' || s === 'tls-error') return 'badge-danger';
			if (s === 'unauthorized') return 'badge-warning';
			return 'badge-neutral';
		}

		if (kind === 'node') {
			if (s === 'ready') return 'badge-success';
			if (s === 'notready') return 'badge-danger';
			return 'badge-neutral';
		}

		// Pod / general statuses
		if (s === 'running' || s === 'active' || s === 'ready') {
			return 'badge-success';
		}
		if (s === 'succeeded' || s === 'completed') {
			return 'badge-neutral';
		}
		if (
			s === 'pending' ||
			s === 'containercreating' ||
			s === 'podinitializing' ||
			s === 'terminating'
		) {
			return 'badge-warning';
		}
		if (
			s === 'failed' ||
			s === 'error' ||
			s === 'crashloopbackoff' ||
			s === 'imagepullbackoff' ||
			s === 'errimagepull' ||
			s === 'createcontainerconfigerror' ||
			s === 'createcontainererror' ||
			s === 'outofmemory' ||
			s === 'oomkilled'
		) {
			return 'badge-danger';
		}

		return 'badge-neutral';
	});
</script>

<span class="badge {badgeClass}" title={status}>
	{status || 'Unknown'}
</span>
