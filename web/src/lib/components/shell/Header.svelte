<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		clustersStore,
		activeClusterId,
		activeCluster,
		availableNamespacesStore,
		namespacesForbiddenStore,
		isCurrentResourceClusterScoped
	} from '../../stores/clusters';

	interface Props {
		sidebarMobileOpen?: boolean;
		onToggleSidebarMobile?: () => void;
	}

	let { sidebarMobileOpen = false, onToggleSidebarMobile }: Props = $props();

	let manualNsInput = $state(false);
	let manualNsValue = $state('');

	let currentNamespace = $derived(page.url.searchParams.get('ns') || '*');

	function handleClusterSelect(e: Event) {
		const target = e.target as HTMLSelectElement;
		const val = target.value;
		if (val === '__all__') {
			goto('/clusters');
		} else if (val) {
			goto(`/c/${encodeURIComponent(val)}/resources/pods`);
		}
	}

	function handleNamespaceChange(newNs: string) {
		const url = new URL(page.url.href);
		if (newNs === '*') {
			url.searchParams.delete('ns');
		} else {
			url.searchParams.set('ns', newNs);
		}
		goto(url.pathname + url.search, { replace: true, reset: false });
	}

	function handleNsSelect(e: Event) {
		const target = e.target as HTMLSelectElement;
		const val = target.value;
		if (val === '__manual__') {
			manualNsInput = true;
			manualNsValue = currentNamespace !== '*' ? currentNamespace : '';
			return;
		}
		handleNamespaceChange(val);
	}

	function submitManualNs() {
		const trimmed = manualNsValue.trim();
		manualNsInput = false;
		if (trimmed) {
			handleNamespaceChange(trimmed);
		}
	}

	let clusterStatusClass = $derived.by(() => {
		const status = $activeCluster?.status;
		if (status === 'connected') return 'running';
		if (status === 'unreachable' || status === 'tls-error') return 'error';
		if (status === 'unauthorized') return 'warn';
		return 'unknown';
	});

	let contextLabel = $derived.by(() => {
		if (!$activeCluster) return '';
		const parts: string[] = [];
		if ($activeCluster.context) parts.push($activeCluster.context);
		else if ($activeCluster.displayName) parts.push($activeCluster.displayName);
		if ($activeCluster.server) {
			try {
				const u = new URL($activeCluster.server);
				parts.push(u.host);
			} catch {
				parts.push($activeCluster.server);
			}
		}
		return parts.join(' · ') || $activeCluster.id;
	});
</script>

<header class="workspace-top-bar" aria-label="Верхняя панель кластера">
	<div class="ws-left">
		<button
			type="button"
			class="mobile-burger-btn"
			id="mobile-burger-btn"
			aria-controls="sidebar"
			aria-expanded={sidebarMobileOpen}
			aria-label="Открыть навигацию"
			title="Открыть навигацию"
			onclick={onToggleSidebarMobile}
		>
			<svg style="width:16px;height:16px;" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
				<line x1="3" y1="12" x2="21" y2="12"></line>
				<line x1="3" y1="6" x2="21" y2="6"></line>
				<line x1="3" y1="18" x2="21" y2="18"></line>
			</svg>
		</button>

		<select
			class="cluster-select"
			id="cluster-select"
			aria-label="Выбор кластера"
			value={$activeClusterId || '__all__'}
			onchange={handleClusterSelect}
		>
			<option value="__all__">Все подключения</option>
			{#each $clustersStore as cluster (cluster.id)}
				<option value={cluster.id}>
					{cluster.displayName || cluster.context || cluster.id}
				</option>
			{/each}
		</select>

		{#if $activeClusterId && !$isCurrentResourceClusterScoped}
			{#if manualNsInput}
				<div class="ws-manual-ns">
					<input
						type="text"
						class="input ws-manual-ns-input"
						aria-label="Ввести namespace вручную"
						placeholder="namespace"
						bind:value={manualNsValue}
						onkeydown={(e) => {
							if (e.key === 'Enter') submitManualNs();
							if (e.key === 'Escape') manualNsInput = false;
						}}
					/>
					<button type="button" class="btn btn-sm btn-primary" onclick={submitManualNs}>OK</button>
					<button type="button" class="btn btn-sm btn-ghost" aria-label="Отменить ввод namespace" onclick={() => (manualNsInput = false)}>✕</button>
				</div>
			{:else}
				<select
					class="ns-select"
					id="global-ns-select"
					aria-label="Выбор namespace"
					value={currentNamespace}
					onchange={handleNsSelect}
				>
					<option value="*">All namespaces</option>
					{#if $availableNamespacesStore.length > 0}
						{#each $availableNamespacesStore as ns}
							<option value={ns}>{ns}</option>
						{/each}
					{:else if currentNamespace !== '*'}
						<option value={currentNamespace}>{currentNamespace}</option>
					{/if}
					<option value="__manual__">
						{$namespacesForbiddenStore ? 'Ввести namespace (403)...' : 'Ввести вручную...'}
					</option>
				</select>
			{/if}
		{/if}

		{#if $activeCluster}
			<div class="context-tag" id="context-tag" title={contextLabel}>
				<span class="context-dot {clusterStatusClass}" aria-hidden="true"></span>
				<span id="context-name-label" class="context-name-label">{contextLabel}</span>
			</div>
		{/if}
	</div>

	<div class="ws-right"></div>
</header>
