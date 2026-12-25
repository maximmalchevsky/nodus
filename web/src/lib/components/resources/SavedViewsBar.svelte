<script lang="ts">
	import { Bookmark, Check, Copy, Trash2 } from '@lucide/svelte';
	import type { ResourceKind } from '../../api/types';
	import type { ResourceTableView } from './ResourceTable.svelte';
	import {
		buildSavedViewHref,
		deleteResourceView,
		savedViewsStore,
		saveResourceView,
		type SavedResourceView
	} from '../../stores/savedViews';
	import { localeStore, tr } from '../../i18n';

	interface Props {
		clusterId: string;
		resource: ResourceKind;
		namespace: string;
		captureCurrentView: () => ResourceTableView | undefined;
		onApplyView: (view: SavedResourceView) => void;
	}

	let { clusterId, resource, namespace, captureCurrentView, onApplyView }: Props = $props();
	let loc = $derived($localeStore);

	let savingOpen = $state(false);
	let newName = $state('');
	let feedback = $state<{ tone: 'ok' | 'err'; text: string } | null>(null);

	let matchingViews = $derived(
		$savedViewsStore.filter((v) => v.clusterId === clusterId && v.resource === resource)
	);

	function submitSave(event: SubmitEvent) {
		event.preventDefault();
		const trimmed = newName.trim();
		if (!trimmed) return;
		const current = captureCurrentView();
		const saved = saveResourceView({
			name: trimmed,
			clusterId,
			resource,
			namespace: namespace || '*',
			searchQuery: current?.searchQuery || '',
			sortColumn: current?.sortColumn || '',
			sortDirection: current?.sortDirection === 'desc' ? 'desc' : 'asc',
			statusFilter: current?.statusFilter || ''
		});
		if (saved) {
			newName = '';
			savingOpen = false;
			feedback = { tone: 'ok', text: tr(loc, 'Вид сохранён', 'View saved') };
		} else {
			feedback = { tone: 'err', text: tr(loc, 'Не удалось сохранить вид', 'Could not save view') };
		}
	}

	async function shareView(view: SavedResourceView) {
		const path = buildSavedViewHref(view);
		const url = typeof window !== 'undefined' ? `${window.location.origin}${path}` : path;
		const clipboard = typeof navigator !== 'undefined' ? navigator.clipboard : undefined;
		if (!clipboard || typeof clipboard.writeText !== 'function') {
			feedback = { tone: 'err', text: tr(loc, 'Буфер обмена недоступен', 'Clipboard unavailable') };
			return;
		}
		try {
			await clipboard.writeText(url);
			feedback = { tone: 'ok', text: tr(loc, 'Ссылка скопирована', 'Share URL copied') };
		} catch {
			feedback = { tone: 'err', text: tr(loc, 'Не удалось скопировать ссылку', 'Failed to copy URL') };
		}
	}
</script>

<div class="sv-bar" role="region" aria-label={tr(loc, 'Сохранённые виды', 'Saved views')}>
	<button
		type="button"
		class="sv-toggle"
		aria-expanded={savingOpen}
		onclick={() => {
			savingOpen = !savingOpen;
			feedback = null;
		}}
	>
		<Bookmark size={12} aria-hidden="true" />
		<span>{tr(loc, 'Сохранить вид', 'Save view')}</span>
	</button>

	{#each matchingViews as view (view.id)}
		<span class="sv-chip">
			<button
				type="button"
				class="sv-apply"
				title={`${view.namespace}${view.searchQuery ? ` · "${view.searchQuery}"` : ''}${view.sortColumn ? ` · ${view.sortColumn} ${view.sortDirection}` : ''}`}
				onclick={() => onApplyView(view)}
			>
				{view.name}
			</button>
			<button
				type="button"
				class="sv-icon-btn"
				aria-label={tr(loc, `Скопировать ссылку на ${view.name}`, `Copy link for ${view.name}`)}
				onclick={() => void shareView(view)}
			>
				<Copy size={11} aria-hidden="true" />
			</button>
			<button
				type="button"
				class="sv-icon-btn"
				aria-label={tr(loc, `Удалить вид ${view.name}`, `Delete view ${view.name}`)}
				onclick={() => {
					if (!deleteResourceView(view.id)) {
						feedback = { tone: 'err', text: tr(loc, 'Не удалось удалить вид', 'Could not delete view') };
					}
				}}
			>
				<Trash2 size={11} aria-hidden="true" />
			</button>
		</span>
	{/each}

	{#if savingOpen}
		<form class="sv-form" onsubmit={submitSave}>
			<input
				type="text"
				class="sv-input"
				bind:value={newName}
				maxlength="64"
				placeholder={tr(loc, 'Название вида…', 'View name…')}
				aria-label={tr(loc, 'Название сохранённого вида', 'Saved view name')}
			/>
			<button type="submit" class="sv-save-btn" disabled={!newName.trim()}>
				<Check size={12} aria-hidden="true" />
				<span>{tr(loc, 'Сохранить', 'Save')}</span>
			</button>
		</form>
	{/if}

	{#if feedback}
		<span class={feedback.tone === 'ok' ? 'sv-msg-ok' : 'sv-msg-err'} role="status">{feedback.text}</span>
	{/if}
</div>

<style>
	.sv-bar {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
		padding: 4px 12px;
		border-bottom: 1px solid var(--border-subtle);
		font-size: 11.5px;
	}
	.sv-toggle, .sv-save-btn {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		height: 22px;
		padding: 0 7px;
		background: transparent;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		color: var(--text-muted);
		font-size: 11.5px;
		cursor: pointer;
	}
	.sv-toggle:hover, .sv-save-btn:hover { background: var(--bg-hover); color: var(--text-bright); }
	.sv-chip {
		display: inline-flex;
		align-items: center;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		overflow: hidden;
	}
	.sv-apply {
		height: 22px;
		padding: 0 6px;
		background: transparent;
		border: 0;
		color: var(--text);
		font-size: 11.5px;
		cursor: pointer;
	}
	.sv-apply:hover { background: var(--bg-hover); color: var(--text-bright); }
	.sv-icon-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 20px;
		height: 22px;
		background: transparent;
		border: 0;
		border-left: 1px solid var(--border-subtle);
		color: var(--text-dim);
		cursor: pointer;
	}
	.sv-icon-btn:hover { background: var(--bg-hover); color: var(--text-bright); }
	.sv-form { display: inline-flex; align-items: center; gap: 4px; }
	.sv-input {
		height: 22px;
		padding: 0 6px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		color: var(--text-bright);
		font-size: 11.5px;
		width: 140px;
	}
	.sv-msg-ok { color: var(--status-running); }
	.sv-msg-err { color: var(--status-error); }
</style>
