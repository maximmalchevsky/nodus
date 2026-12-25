<script lang="ts">
	import { onMount } from 'svelte';
	import { X } from '@lucide/svelte';
	import type { RawResource } from '../../api/types';
	import { localeStore, tr } from '../../i18n';
	import DeploymentLogsTab from '../inspector/DeploymentLogsTab.svelte';

	let { clusterId, pods, onClose }: {
		clusterId: string;
		pods: RawResource[];
		onClose: () => void;
	} = $props();
	let dialog: HTMLDialogElement;
	let loc = $derived($localeStore);

	onMount(() => {
		dialog.showModal();
		return () => dialog.close();
	});
</script>

<dialog bind:this={dialog} onclose={onClose} aria-modal="true" aria-labelledby="pod-logs-title">
	<div class="log-dialog-body">
		<header>
			<h2 id="pod-logs-title">{tr(loc, 'Общие логи Pods', 'Combined Pod logs')}</h2>
			<button class="hdr-btn hdr-btn-quiet" type="button" aria-label={tr(loc, 'Закрыть', 'Close')}
				onclick={() => dialog.close()}>
				<X size={15} aria-hidden="true" />
			</button>
		</header>
		<DeploymentLogsTab {clusterId} {pods} onNavigate={() => dialog.close()} />
	</div>
</dialog>

<style>
	dialog {
		width: min(1120px, 96vw);
		height: min(800px, 90dvh);
		padding: 0;
		margin: auto;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		color: var(--text-bright);
	}
	dialog::backdrop { background: rgb(0 0 0 / 40%); }
	.log-dialog-body { display: flex; flex-direction: column; height: 100%; }
	header {
		display: flex;
		justify-content: space-between;
		align-items: center;
		padding: 6px 12px 6px 16px;
		border-bottom: 1px solid var(--border);
	}
	h2 { font-size: 13px; font-weight: 600; }
</style>
