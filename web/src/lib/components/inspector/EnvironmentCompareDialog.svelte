<script lang="ts">
	import { AlertTriangle, CheckCircle2, RefreshCw, X } from '@lucide/svelte';
	import {
		DEFAULT_MAX_RENDERED_COMPARE_LINES,
		type EnvironmentConfigDiff
	} from '../../resources/environmentCompare';
	import type { YamlDiffHunk, YamlDiffLine } from '../../resources/yamlDiff';
	import { localeStore, tr } from '../../i18n';

	interface Props {
		open: boolean;
		kindLabel: string;
		resourceName: string;
		leftLabel: string;
		rightLabel: string;
		loading: boolean;
		errors: string[];
		result: EnvironmentConfigDiff | null;
		onRetry: () => void;
		onClose: () => void;
	}

	let {
		open,
		kindLabel,
		resourceName,
		leftLabel,
		rightLabel,
		loading,
		errors,
		result,
		onRetry,
		onClose
	}: Props = $props();

	let loc = $derived($localeStore);
	const titleId = $props.id();

	interface DisplayedHunk {
		header: string;
		lines: YamlDiffLine[];
	}

	let displayedDiff = $derived.by<{
		hunks: DisplayedHunk[];
		truncated: boolean;
		totalLines: number;
	}>(() => {
		if (!result || result.diff.status !== 'changed') {
			return { hunks: [], truncated: false, totalLines: 0 };
		}
		const hunks: DisplayedHunk[] = [];
		let rendered = 0;
		let totalLines = 0;
		for (const hunk of result.diff.hunks as YamlDiffHunk[]) {
			totalLines += hunk.lines.length;
			if (rendered >= DEFAULT_MAX_RENDERED_COMPARE_LINES) continue;
			const remaining = DEFAULT_MAX_RENDERED_COMPARE_LINES - rendered;
			const lines = hunk.lines.length > remaining ? hunk.lines.slice(0, remaining) : hunk.lines;
			hunks.push({
				header: `@@ -${hunk.leftStart},${hunk.leftCount} +${hunk.rightStart},${hunk.rightCount} @@`,
				lines
			});
			rendered += lines.length;
		}
		return { hunks, truncated: totalLines > DEFAULT_MAX_RENDERED_COMPARE_LINES, totalLines };
	});

	let limitMessage = $derived.by(() => {
		if (!result || result.diff.status !== 'too-large') return '';
		const d = result.diff;
		if (d.reason === 'char-limit') {
			return tr(
				loc,
				`Сравнение остановлено: размер объекта (${d.actual} симв.) превышает лимит ${d.limit}.`,
				`Comparison stopped: normalized object size (${d.actual} chars) exceeds limit of ${d.limit}.`
			);
		}
		if (d.reason === 'line-limit') {
			return tr(
				loc,
				`Сравнение остановлено: число строк (${d.actual}+) превышает лимит ${d.limit}.`,
				`Comparison stopped: line count (${d.actual}+) exceeds limit of ${d.limit}.`
			);
		}
		return tr(
			loc,
			`Сравнение остановлено: объём изменений превышает лимит (${d.limit}).`,
			`Comparison stopped: diff complexity exceeds limit (${d.limit}).`
		);
	});

	function handleWindowKeydown(e: KeyboardEvent) {
		if (!open || e.key !== 'Escape') return;
		e.preventDefault();
		e.stopPropagation();
		onClose();
	}
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if open}
	<div
		class="modal-backdrop env-compare-backdrop"
		role="presentation"
		onclick={(e) => {
			if (e.target === e.currentTarget) onClose();
		}}
	>
		<div
			class="modal-dialog env-compare-dialog"
			role="dialog"
			aria-modal="true"
			aria-labelledby={`${titleId}-title`}
			data-testid="env-compare-dialog"
		>
			<div class="modal-header env-compare-header">
				<div class="env-compare-title-wrap">
					<h2 id={`${titleId}-title`} class="modal-title">
						{tr(loc, 'Сравнение окружений', 'Environment comparison')} · {kindLabel}/{resourceName}
					</h2>
					<span class="env-compare-readonly">
						{tr(loc, 'Только чтение', 'Read-only')}
					</span>
				</div>
				<div class="env-compare-header-actions">
					<button
						type="button"
						class="hdr-btn hdr-btn-quiet"
						disabled={loading}
						onclick={onRetry}
						title={tr(loc, 'Повторить загрузку с обеих сторон', 'Re-fetch both sides')}
					>
						<RefreshCw size={12} class={loading ? 'spinning' : ''} aria-hidden="true" />
						<span>{tr(loc, 'Обновить', 'Refresh')}</span>
					</button>
					<button
						type="button"
						class="modal-close env-compare-close"
						aria-label={tr(loc, 'Закрыть', 'Close')}
						onclick={onClose}
					>
						<X size={15} aria-hidden="true" />
					</button>
				</div>
			</div>

			<div class="modal-body env-compare-body">
				<div class="env-compare-pair">
					<span class="env-compare-side env-compare-side-left">
						<span class="env-compare-mark" aria-hidden="true">−</span>
						<code>{leftLabel}</code>
					</span>
					<span class="env-compare-arrow" aria-hidden="true">→</span>
					<span class="env-compare-side env-compare-side-right">
						<span class="env-compare-mark" aria-hidden="true">+</span>
						<code>{rightLabel}</code>
					</span>
				</div>

				<div class="env-compare-ignored">
					<span>{tr(loc, 'Исключены runtime-поля:', 'Ignored runtime fields:')}</span>
					<code>status, uid, resourceVersion, managedFields, namespace, timestamps, generation, ownerReferences[].uid, last-applied-configuration, deployment.kubernetes.io/revision</code>
				</div>

				{#if loading}
					<div class="env-compare-state" role="status">
						{tr(loc, 'Выполняется live GET с обоих окружений…', 'Fetching live resources from both environments…')}
					</div>
				{:else if errors.length > 0}
					<div class="alert alert-danger env-compare-alert" role="alert">
						<AlertTriangle size={15} style="flex-shrink: 0; margin-top: 1px;" aria-hidden="true" />
						<div class="env-compare-error-list">
							{#each errors as errMsg}
								<div>{errMsg}</div>
							{/each}
						</div>
					</div>
				{:else if result?.diff.status === 'equal'}
					<div class="env-compare-equal" role="status" data-testid="env-compare-equal">
						<CheckCircle2 size={16} aria-hidden="true" />
						<span>
							{tr(
								loc,
								'Различий в конфигурации не обнаружено (после исключения runtime-полей).',
								'No structural configuration differences found (after ignoring runtime fields).'
							)}
						</span>
					</div>
				{:else if result?.diff.status === 'too-large'}
					<div class="alert alert-warning env-compare-alert" role="alert" data-testid="env-compare-too-large">
						<AlertTriangle size={15} style="flex-shrink: 0;" aria-hidden="true" />
						<span>{limitMessage}</span>
					</div>
				{:else if result?.diff.status === 'changed'}
					<div class="env-compare-stats">
						<span class="env-compare-stat env-compare-stat-add">+{result.diff.addedCount}</span>
						<span class="env-compare-stat env-compare-stat-rem">−{result.diff.removedCount}</span>
						{#if displayedDiff.truncated}
							<span class="env-compare-truncated">
								{tr(
									loc,
									`Показаны первые ${DEFAULT_MAX_RENDERED_COMPARE_LINES} из ${displayedDiff.totalLines} строк diff.`,
									`Showing first ${DEFAULT_MAX_RENDERED_COMPARE_LINES} of ${displayedDiff.totalLines} diff lines.`
								)}
							</span>
						{/if}
					</div>
					<div class="env-compare-diff" role="region" aria-label={tr(loc, 'Структурный diff конфигурации', 'Structural configuration diff')}>
						{#each displayedDiff.hunks as hunk}
							<div class="env-diff-hunk-header">{hunk.header}</div>
							{#each hunk.lines as line}
								<div
									class="env-diff-line"
									class:env-diff-added={line.type === 'added'}
									class:env-diff-removed={line.type === 'removed'}
								>
									<span class="env-diff-ln tabular-num">{line.leftLine ?? ''}</span>
									<span class="env-diff-ln tabular-num">{line.rightLine ?? ''}</span>
									<span class="env-diff-sigil" aria-hidden="true">
										{line.type === 'added' ? '+' : line.type === 'removed' ? '−' : ' '}
									</span>
									<span class="env-diff-text">{line.text}</span>
								</div>
							{/each}
						{/each}
					</div>
				{/if}
			</div>
		</div>
	</div>
{/if}

<style>
	.env-compare-backdrop {
		z-index: 1200;
	}

	.env-compare-dialog {
		width: min(920px, 94vw);
		max-height: 86vh;
	}

	.env-compare-header {
		gap: 10px;
	}

	.env-compare-title-wrap {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}

	.env-compare-title-wrap h2 {
		margin: 0;
		font-size: 13.5px;
		overflow-wrap: anywhere;
	}

	.env-compare-readonly {
		font-size: 11px;
		font-weight: 500;
		padding: 1px 6px;
		border-radius: var(--radius-xs);
		background: var(--badge-info-bg);
		color: var(--accent);
	}

	.env-compare-header-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.env-compare-close {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 28px;
		height: 28px;
	}

	.env-compare-body {
		display: flex;
		flex-direction: column;
		gap: 10px;
		min-height: 0;
		overflow: auto;
		padding: 12px 16px 16px;
	}

	.env-compare-pair {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 8px;
		font-size: 12px;
	}

	.env-compare-side {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.env-compare-side code {
		font-family: var(--font-mono);
		color: var(--text-bright);
	}

	.env-compare-side-left .env-compare-mark {
		color: var(--status-error);
		font-weight: 700;
	}

	.env-compare-side-right .env-compare-mark {
		color: var(--status-running);
		font-weight: 700;
	}

	.env-compare-arrow {
		color: var(--text-dim);
	}

	.env-compare-ignored {
		font-size: 11px;
		color: var(--text-dim);
		display: flex;
		flex-wrap: wrap;
		gap: 4px 6px;
		overflow-wrap: anywhere;
	}

	.env-compare-ignored code {
		font-family: var(--font-mono);
		color: var(--text-muted);
	}

	.env-compare-state {
		padding: 28px 0;
		text-align: center;
		color: var(--text-muted);
		font-size: 12.5px;
	}

	.env-compare-alert {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		margin: 0;
		font-size: 12px;
	}

	.env-compare-error-list {
		display: flex;
		flex-direction: column;
		gap: 4px;
		overflow-wrap: anywhere;
	}

	.env-compare-equal {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 14px 12px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--badge-success-bg);
		color: var(--status-running);
		font-size: 12.5px;
		font-weight: 500;
	}

	.env-compare-stats {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px;
		font-size: 11.5px;
	}

	.env-compare-stat {
		font-family: var(--font-mono);
		font-weight: 600;
	}

	.env-compare-stat-add { color: var(--status-running); }
	.env-compare-stat-rem { color: var(--status-error); }

	.env-compare-truncated {
		color: var(--status-warn);
	}

	.env-compare-diff {
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		overflow: auto;
		max-height: 55vh;
		font-family: var(--font-mono);
		font-size: 11.5px;
		line-height: 1.45;
	}

	.env-diff-hunk-header {
		padding: 3px 10px;
		background: var(--bg-subtle);
		color: var(--text-dim);
		border-top: 1px solid var(--border-subtle);
		border-bottom: 1px solid var(--border-subtle);
		font-size: 11px;
	}

	.env-diff-hunk-header:first-child {
		border-top: 0;
	}

	.env-diff-line {
		display: grid;
		grid-template-columns: 38px 38px 16px minmax(0, 1fr);
		gap: 4px;
		padding: 0 8px;
		white-space: pre;
		color: var(--text);
	}

	.env-diff-added {
		background: var(--badge-success-bg);
		color: var(--text-bright);
	}

	.env-diff-removed {
		background: var(--badge-danger-bg);
		color: var(--text-bright);
	}

	.env-diff-added .env-diff-sigil { color: var(--status-running); font-weight: 700; }
	.env-diff-removed .env-diff-sigil { color: var(--status-error); font-weight: 700; }

	.env-diff-ln {
		color: var(--text-dim);
		text-align: right;
		user-select: none;
		padding-right: 4px;
	}

	.env-diff-sigil {
		text-align: center;
		user-select: none;
	}

	.env-diff-text {
		min-width: 0;
	}
</style>
