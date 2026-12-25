<script lang="ts">
	import type { HealthSnapshot } from '../../api/clusterHealth';
	import { localeStore, tr } from '../../i18n';
	import { compareHealth } from './healthChanges';
	import {
		formatHealthTimestamp,
		healthResourceLabel,
		healthSeverityLabel,
		issueHref,
		restartHref,
		sanitizeDisplayReason
	} from './healthModel';

	interface Props {
		previous: HealthSnapshot;
		current: HealthSnapshot;
		namespace: string;
		clusterId: string;
	}

	let { previous, current, namespace, clusterId }: Props = $props();
	const pageSize = 25;
	let loc = $derived($localeStore);
	let result = $derived(compareHealth(previous, current, namespace));
	let labels = $derived({
		new: tr(loc, 'Новая проблема', 'New issue'),
		gone: tr(loc, 'Не наблюдается', 'No longer observed'),
		severity: tr(loc, 'Уровень', 'Severity'),
		restart: tr(loc, 'Перезапуски', 'Restarts')
	});
	let open = $state(false);
	let offset = $state(0);
	let visible = $derived(result.rows.slice(offset, offset + pageSize));

	$effect(() => {
		// A new snapshot or namespace starts a different comparison.
		result;
		offset = 0;
	});
</script>

<details class="health-changes" bind:open>
	<summary>
		{tr(loc, 'Изменения с прошлой проверки', 'Changes since last check')}
		{#if result.status === 'stale'}
			<span class="warn">{tr(loc, 'Проверьте время снимков', 'Check snapshot times')}</span>
		{:else if result.status === 'unavailable'}
			<span class="warn">{tr(loc, 'Нет общих источников', 'No comparable sources')}</span>
		{:else}
			<span class="tabular-num">{result.rows.length}</span>
			{#if result.skipped.length}
				<span class="warn">{tr(loc, 'Неполные данные', 'Partial data')}</span>
			{/if}
		{/if}
	</summary>
	{#if open}
		<p class="mono muted">
			{formatHealthTimestamp(previous.asOf, loc)} → {formatHealthTimestamp(current.asOf, loc)}
		</p>
		{#if result.status === 'stale'}
			<p>{tr(loc, 'Для сравнения нужен более свежий снимок с известным временем.', 'Comparison requires a newer snapshot with a valid timestamp.')}</p>
		{:else if result.skipped.length}
			<p class="warn">
				{tr(loc, 'Нет полных данных за обе проверки для', 'Missing complete data across both checks for')}
				{result.skipped.map((key) => healthResourceLabel(key, loc)).join(', ')}.
			</p>
		{/if}
		{#if result.status === 'compared'}
			{#if !visible.length}
				<p>{tr(loc, 'В сопоставимых данных изменений нет.', 'No changes in comparable data.')}</p>
			{:else}
				<ul>
					{#each visible as row}
						{@const item = row.item}
						{@const target = item.namespace ? item.namespace + '/' + item.name : item.name}
						<li>
							<span>{labels[row.kind]}</span>
							<span class="muted">{healthResourceLabel(row.kind === 'restart' ? 'pods' : row.item.resource, loc)}</span>
							{#if row.kind === 'gone'}
								<span class="mono" title={item.uid}>{target}</span>
							{:else}
								<a
									class="mono"
									title={item.uid}
									href={row.kind === 'restart' ? restartHref(clusterId, row.item) : issueHref(clusterId, row.item)}
								>{target}</a>
							{/if}
							{#if row.kind === 'restart'}
								<span class="tabular-num">{row.before} → {row.item.count}</span>
							{:else}
								<span>
									<span class="mono">{sanitizeDisplayReason(row.item.reason)}</span>
									{#if row.kind === 'severity'}
										{healthSeverityLabel(row.before, loc)} →
									{/if}
									<span class:critical={row.kind !== 'gone' && row.item.severity === 'critical'}>
										{healthSeverityLabel(row.item.severity, loc)}
									</span>
								</span>
							{/if}
						</li>
					{/each}
				</ul>
				{#if visible.some((row) => row.kind === 'gone')}
					<p class="muted">
						{tr(loc, 'Проблема могла исчезнуть из сводки из-за удаления объекта или смены причины.', 'An issue may disappear if the object was deleted or the reason changed.')}
					</p>
				{/if}
			{/if}
			{#if result.rows.length > pageSize}
				<div class="pages">
					<button type="button" class="btn btn-sm" disabled={!offset} onclick={() => offset -= pageSize}>
						{tr(loc, 'Назад', 'Previous')}
					</button>
					<span class="tabular-num" aria-live="polite">
						{offset + 1}–{offset + visible.length} / {result.rows.length}
					</span>
					<button type="button" class="btn btn-sm" disabled={offset + pageSize >= result.rows.length} onclick={() => offset += pageSize}>
						{tr(loc, 'Далее', 'Next')}
					</button>
				</div>
			{/if}
		{/if}
	{/if}
</details>

<style>
	.health-changes {
		font-size: 12px;
		color: var(--text);
		overflow-wrap: anywhere;
	}
	summary {
		padding: 4px 0;
		cursor: pointer;
		font-weight: 500;
	}
	summary span { margin-left: 8px; }
	.warn { color: var(--status-warn); }
	.critical { color: var(--status-error); }
	p { margin: 4px 0; }
	ul {
		list-style: none;
		margin: 6px 0;
		padding: 0;
	}
	li {
		display: grid;
		grid-template-columns: 134px 98px minmax(0, 1fr) minmax(0, 1.4fr);
		gap: 4px 12px;
		align-items: baseline;
		border-top: 1px solid var(--border-subtle);
		padding: 6px 0;
	}
	a { color: var(--accent); }
	.pages {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: 8px;
	}
	@media (max-width: 720px) {
		li { grid-template-columns: 1fr 1fr; }
	}
</style>
