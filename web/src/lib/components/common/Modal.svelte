<script lang="ts">
	import type { Snippet } from 'svelte';
	import { localeStore, tr } from '../../i18n';

	interface Props {
		open: boolean;
		title: string;
		children?: Snippet;
		footer?: Snippet;
		onClose: () => void;
	}

	let { open, title, children, footer, onClose }: Props = $props();
	let loc = $derived($localeStore);

	function handleKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape' && open) {
			onClose();
		}
	}
</script>

<svelte:window onkeydown={handleKeydown} />

{#if open}
	<div
		class="modal-backdrop"
		role="presentation"
		onclick={(e) => {
			if (e.target === e.currentTarget) onClose();
		}}
	>
		<div
			class="modal-dialog"
			role="dialog"
			aria-modal="true"
			aria-labelledby="modal-title"
		>
			<div class="modal-header">
				<h2 id="modal-title" class="modal-title">{title}</h2>
				<button
					class="modal-close"
					onclick={onClose}
					aria-label={tr(loc, 'Закрыть', 'Close')}
				>
					&times;
				</button>
			</div>
			<div class="modal-body">
				{#if children}
					{@render children()}
				{/if}
			</div>
			{#if footer}
				<div class="modal-footer">
					{@render footer()}
				</div>
			{/if}
		</div>
	</div>
{/if}
