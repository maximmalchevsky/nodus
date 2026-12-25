<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { ExternalLink, GitCompareArrows, RefreshCw } from '@lucide/svelte';
	import { getFleetDeployment, type FleetDeployment, type FleetSnapshot, type FleetSource } from '$lib/api/fleet';
	import type { ClusterSummary } from '$lib/api/types';
	import { localeStore, tr } from '$lib/i18n';
	import {
		clusterOptionLabel,
		deploymentHref,
		diffFleetFields,
		extractInventorySuggestions,
		fleetDeploymentErrorMessage,
		isAbortError,
		isSameFleetTarget,
		isValidFleetDeploymentName,
		isValidFleetNamespace,
		type FleetDiffResult,
		type FleetFieldStatus
	} from '$lib/resources/fleetDiff';

	interface Props {
		clusters: ClusterSummary[];
		inventories: Record<string, FleetSnapshot>;
	}

	interface TargetSnapshot {
		clusterId: string;
		clusterLabel: string;
		namespace: string;
		name: string;
	}

	type SideError =
		| { kind: 'api'; err: unknown }
		| { kind: 'mismatch' }
		| { kind: 'invalid_payload' };

	interface ComparisonState {
		leftTarget: TargetSnapshot;
		rightTarget: TargetSnapshot;
		leftResult: FleetDeployment | null;
		rightResult: FleetDeployment | null;
		leftError: SideError | null;
		rightError: SideError | null;
		diff: FleetDiffResult | null;
	}

	interface ValidationErrors {
		cluster?: boolean;
		namespace?: boolean;
		name?: boolean;
	}

	let { clusters = [], inventories = {} }: Props = $props();
	let loc = $derived($localeStore);
	const uid = $props.id();

	let leftClusterId = $state('');
	let leftNamespace = $state('');
	let leftName = $state('');
	let rightClusterId = $state('');
	let rightNamespace = $state('');
	let rightName = $state('');

	let leftValidation = $state<ValidationErrors>({});
	let rightValidation = $state<ValidationErrors>({});
	let sameTargetError = $state(false);
	let comparing = $state(false);
	let showUnchanged = $state(false);
	let staleNotice = $state(false);
	let comparison = $state<ComparisonState | null>(null);

	let abortController: AbortController | null = null;
	let compareGen = 0;

	let leftSuggestions = $derived(extractInventorySuggestions(inventories[leftClusterId], leftNamespace));
	let rightSuggestions = $derived(extractInventorySuggestions(inventories[rightClusterId], rightNamespace));

	let visibleRows = $derived.by(() => {
		const diff = comparison?.diff;
		if (!diff) return [];
		return showUnchanged ? diff.rows : diff.rows.filter((row) => row.status !== 'unchanged');
	});

	function invalidateComparison(markStale = true) {
		compareGen++;
		if (abortController) {
			abortController.abort();
			abortController = null;
		}
		comparing = false;
		if (comparison !== null) {
			comparison = null;
			if (markStale) staleNotice = true;
		}
	}

	$effect(() => {
		const ids = new Set(clusters.map((c) => c.id));
		const lId = leftClusterId;
		const rId = rightClusterId;
		untrack(() => {
			let removed = false;
			if (lId && !ids.has(lId)) {
				leftClusterId = '';
				removed = true;
			}
			if (rId && !ids.has(rId)) {
				rightClusterId = '';
				removed = true;
			}
			if (removed) {
				sameTargetError = false;
				invalidateComparison(true);
			}
		});
	});

	onDestroy(() => {
		compareGen++;
		if (abortController) {
			abortController.abort();
			abortController = null;
		}
	});

	function updateSide(side: 'left' | 'right', field: 'clusterId' | 'namespace' | 'name', value: string) {
		if (side === 'left') {
			if (field === 'clusterId') leftClusterId = value;
			else if (field === 'namespace') leftNamespace = value;
			else leftName = value;
			leftValidation = {};
		} else {
			if (field === 'clusterId') rightClusterId = value;
			else if (field === 'namespace') rightNamespace = value;
			else rightName = value;
			rightValidation = {};
		}
		sameTargetError = false;
		invalidateComparison(true);
	}

	function inventoryHint(clusterId: string, status: FleetSource | 'missing'): string | null {
		if (!clusterId) return null;
		switch (status) {
			case 'ok':
				return null;
			case 'missing':
				return tr(
					loc,
					'Список объектов ещё не загружен или недоступен. Можно ввести namespace и Deployment вручную.',
					'Inventory is loading or unavailable. You can still enter namespace and Deployment manually.'
				);
			case 'forbidden':
				return tr(
					loc,
					'Нет прав на список Deployments (403). Можно выполнить прямой запрос вручную.',
					'Deployments list is forbidden (403). Direct lookup by manual input is still available.'
				);
			case 'limit':
				return tr(
					loc,
					'Список Deployments превысил лимит. Можно ввести имя вручную.',
					'Deployments list exceeded limit. Manual input is still available.'
				);
			case 'unavailable':
				return tr(
					loc,
					'Список Deployments недоступен. Можно ввести имя вручную.',
					'Deployments list is unavailable. Manual input is still available.'
				);
		}
	}

	function sideErrorText(err: SideError | null): string {
		if (!err) return '';
		if (err.kind === 'mismatch') {
			return tr(
				loc,
				'Ответ сервера не соответствует выбранному Deployment.',
				'Server response did not match the requested Deployment.'
			);
		}
		if (err.kind === 'invalid_payload') {
			return tr(
				loc,
				'Получен некорректный формат полей Deployment.',
				'Received an invalid Deployment fields payload.'
			);
		}
		return fleetDeploymentErrorMessage(err.err, loc);
	}

	function isValidProjection(val: FleetDeployment | null | undefined): val is FleetDeployment {
		if (!val || typeof val !== 'object') return false;
		if (typeof val.namespace !== 'string' || typeof val.name !== 'string') return false;
		if (!val.fields || typeof val.fields !== 'object' || Array.isArray(val.fields)) return false;
		for (const v of Object.values(val.fields)) {
			if (typeof v !== 'string') return false;
		}
		return true;
	}

	function validateSide(clusterId: string, namespace: string, name: string): ValidationErrors {
		const errs: ValidationErrors = {};
		if (!clusterId || !clusters.some((c) => c.id === clusterId)) errs.cluster = true;
		if (!isValidFleetNamespace(namespace)) errs.namespace = true;
		if (!isValidFleetDeploymentName(name)) errs.name = true;
		return errs;
	}

	async function handleCompare(event: SubmitEvent) {
		event.preventDefault();

		const lNs = leftNamespace.trim();
		const lName = leftName.trim();
		const rNs = rightNamespace.trim();
		const rName = rightName.trim();

		const lErr = validateSide(leftClusterId, lNs, lName);
		const rErr = validateSide(rightClusterId, rNs, rName);
		leftValidation = lErr;
		rightValidation = rErr;
		sameTargetError = false;

		if (Object.keys(lErr).length > 0 || Object.keys(rErr).length > 0) {
			invalidateComparison(false);
			return;
		}

		if (isSameFleetTarget(leftClusterId, lNs, lName, rightClusterId, rNs, rName)) {
			sameTargetError = true;
			invalidateComparison(false);
			return;
		}

		const leftCluster = clusters.find((c) => c.id === leftClusterId)!;
		const rightCluster = clusters.find((c) => c.id === rightClusterId)!;

		const leftTarget: TargetSnapshot = {
			clusterId: leftCluster.id,
			clusterLabel: clusterOptionLabel(leftCluster, clusters),
			namespace: lNs,
			name: lName
		};
		const rightTarget: TargetSnapshot = {
			clusterId: rightCluster.id,
			clusterLabel: clusterOptionLabel(rightCluster, clusters),
			namespace: rNs,
			name: rName
		};

		if (abortController) {
			abortController.abort();
		}
		const controller = new AbortController();
		abortController = controller;
		const gen = ++compareGen;

		comparing = true;
		staleNotice = false;
		comparison = {
			leftTarget,
			rightTarget,
			leftResult: null,
			rightResult: null,
			leftError: null,
			rightError: null,
			diff: null
		};

		const [leftOutcome, rightOutcome] = await Promise.allSettled([
			getFleetDeployment(leftTarget.clusterId, leftTarget.namespace, leftTarget.name, controller.signal),
			getFleetDeployment(rightTarget.clusterId, rightTarget.namespace, rightTarget.name, controller.signal)
		]);

		if (gen !== compareGen || controller.signal.aborted) {
			return;
		}
		abortController = null;

		let leftResult: FleetDeployment | null = null;
		let leftError: SideError | null = null;
		if (leftOutcome.status === 'fulfilled') {
			if (!isValidProjection(leftOutcome.value)) {
				leftError = { kind: 'invalid_payload' };
			} else if (
				leftOutcome.value.namespace !== leftTarget.namespace ||
				leftOutcome.value.name !== leftTarget.name
			) {
				leftError = { kind: 'mismatch' };
			} else {
				leftResult = leftOutcome.value;
			}
		} else if (!isAbortError(leftOutcome.reason)) {
			leftError = { kind: 'api', err: leftOutcome.reason };
		}

		let rightResult: FleetDeployment | null = null;
		let rightError: SideError | null = null;
		if (rightOutcome.status === 'fulfilled') {
			if (!isValidProjection(rightOutcome.value)) {
				rightError = { kind: 'invalid_payload' };
			} else if (
				rightOutcome.value.namespace !== rightTarget.namespace ||
				rightOutcome.value.name !== rightTarget.name
			) {
				rightError = { kind: 'mismatch' };
			} else {
				rightResult = rightOutcome.value;
			}
		} else if (!isAbortError(rightOutcome.reason)) {
			rightError = { kind: 'api', err: rightOutcome.reason };
		}

		const diff = leftResult && rightResult ? diffFleetFields(leftResult.fields, rightResult.fields) : null;

		comparison = {
			leftTarget,
			rightTarget,
			leftResult,
			rightResult,
			leftError,
			rightError,
			diff
		};
		comparing = false;
	}

	function statusLabel(status: FleetFieldStatus): string {
		switch (status) {
			case 'added':
				return tr(loc, 'Добавлено', 'Added');
			case 'removed':
				return tr(loc, 'Удалено', 'Removed');
			case 'changed':
				return tr(loc, 'Изменено', 'Changed');
			case 'unchanged':
				return tr(loc, 'Без изменений', 'Unchanged');
		}
	}

	function statusSymbol(status: FleetFieldStatus): string {
		switch (status) {
			case 'added':
				return '+';
			case 'removed':
				return '−';
			case 'changed':
				return '~';
			case 'unchanged':
				return '=';
		}
	}
</script>

<section class="fleet-compare" aria-label={tr(loc, 'Сравнение Deployment', 'Compare Deployments')}>
	<div class="fleet-compare-head">
		<div>
			<h2 class="fleet-compare-title">
				<GitCompareArrows size={15} aria-hidden="true" />
				<span>{tr(loc, 'Сравнение Deployment', 'Compare Deployments')}</span>
			</h2>
			<p class="fleet-compare-subtitle">
				{tr(
					loc,
					'Сравниваются replicas, стратегия rollout, контейнеры и выбранные параметры проб.',
					'Compares replicas, rollout strategy, containers, and selected probe settings.'
				)}
			</p>
		</div>
	</div>

	<form class="fleet-form" novalidate onsubmit={handleCompare}>
		<div class="fleet-sides-grid">
			<!-- Side A -->
			<fieldset class="fleet-side-card" data-side="left">
				<legend class="fleet-side-legend">{tr(loc, 'Сторона A (база)', 'Side A (baseline)')}</legend>
				<div class="fleet-field">
					<label for={`${uid}-left-cluster`}>{tr(loc, 'Подключение', 'Connection')}</label>
					<select
						id={`${uid}-left-cluster`}
						value={leftClusterId}
						aria-invalid={leftValidation.cluster ? 'true' : undefined}
						onchange={(e) => updateSide('left', 'clusterId', (e.currentTarget as HTMLSelectElement).value)}
					>
						<option value="">{tr(loc, 'Выберите подключение', 'Select connection')}</option>
						{#each clusters as cluster (cluster.id)}
							<option value={cluster.id}>{clusterOptionLabel(cluster, clusters)}</option>
						{/each}
					</select>
					{#if leftValidation.cluster}
						<div class="fleet-field-err">{tr(loc, 'Выберите подключение.', 'Select a connection.')}</div>
					{/if}
				</div>

				<div class="fleet-field-row">
					<div class="fleet-field">
						<label for={`${uid}-left-ns`}>Namespace</label>
						<input
							id={`${uid}-left-ns`}
							type="text"
							autocomplete="off"
							spellcheck="false"
							list={`${uid}-left-ns-list`}
							placeholder="apps"
							value={leftNamespace}
							aria-invalid={leftValidation.namespace ? 'true' : undefined}
							oninput={(e) => updateSide('left', 'namespace', (e.currentTarget as HTMLInputElement).value)}
						/>
						<datalist id={`${uid}-left-ns-list`}>
							{#each leftSuggestions.namespaces as ns (ns)}
								<option value={ns}></option>
							{/each}
						</datalist>
						{#if leftValidation.namespace}
							<div class="fleet-field-err">{tr(loc, 'Нужен корректный namespace (DNS-1123).', 'Enter a valid DNS-1123 namespace.')}</div>
						{/if}
					</div>

					<div class="fleet-field">
						<label for={`${uid}-left-name`}>Deployment</label>
						<input
							id={`${uid}-left-name`}
							type="text"
							autocomplete="off"
							spellcheck="false"
							list={`${uid}-left-dep-list`}
							placeholder="web-frontend"
							value={leftName}
							aria-invalid={leftValidation.name ? 'true' : undefined}
							oninput={(e) => updateSide('left', 'name', (e.currentTarget as HTMLInputElement).value)}
						/>
						<datalist id={`${uid}-left-dep-list`}>
							{#each leftSuggestions.deployments as dep (dep)}
								<option value={dep}></option>
							{/each}
						</datalist>
						{#if leftValidation.name}
							<div class="fleet-field-err">{tr(loc, 'Нужно корректное имя Deployment.', 'Enter a valid Deployment name.')}</div>
						{/if}
					</div>
				</div>

				{#if inventoryHint(leftClusterId, leftSuggestions.status)}
					<div class="fleet-hint">{inventoryHint(leftClusterId, leftSuggestions.status)}</div>
				{/if}
			</fieldset>

			<!-- Side B -->
			<fieldset class="fleet-side-card" data-side="right">
				<legend class="fleet-side-legend">{tr(loc, 'Сторона B (цель)', 'Side B (target)')}</legend>
				<div class="fleet-field">
					<label for={`${uid}-right-cluster`}>{tr(loc, 'Подключение', 'Connection')}</label>
					<select
						id={`${uid}-right-cluster`}
						value={rightClusterId}
						aria-invalid={rightValidation.cluster ? 'true' : undefined}
						onchange={(e) => updateSide('right', 'clusterId', (e.currentTarget as HTMLSelectElement).value)}
					>
						<option value="">{tr(loc, 'Выберите подключение', 'Select connection')}</option>
						{#each clusters as cluster (cluster.id)}
							<option value={cluster.id}>{clusterOptionLabel(cluster, clusters)}</option>
						{/each}
					</select>
					{#if rightValidation.cluster}
						<div class="fleet-field-err">{tr(loc, 'Выберите подключение.', 'Select a connection.')}</div>
					{/if}
				</div>

				<div class="fleet-field-row">
					<div class="fleet-field">
						<label for={`${uid}-right-ns`}>Namespace</label>
						<input
							id={`${uid}-right-ns`}
							type="text"
							autocomplete="off"
							spellcheck="false"
							list={`${uid}-right-ns-list`}
							placeholder="apps"
							value={rightNamespace}
							aria-invalid={rightValidation.namespace ? 'true' : undefined}
							oninput={(e) => updateSide('right', 'namespace', (e.currentTarget as HTMLInputElement).value)}
						/>
						<datalist id={`${uid}-right-ns-list`}>
							{#each rightSuggestions.namespaces as ns (ns)}
								<option value={ns}></option>
							{/each}
						</datalist>
						{#if rightValidation.namespace}
							<div class="fleet-field-err">{tr(loc, 'Нужен корректный namespace (DNS-1123).', 'Enter a valid DNS-1123 namespace.')}</div>
						{/if}
					</div>

					<div class="fleet-field">
						<label for={`${uid}-right-name`}>Deployment</label>
						<input
							id={`${uid}-right-name`}
							type="text"
							autocomplete="off"
							spellcheck="false"
							list={`${uid}-right-dep-list`}
							placeholder="web-frontend"
							value={rightName}
							aria-invalid={rightValidation.name ? 'true' : undefined}
							oninput={(e) => updateSide('right', 'name', (e.currentTarget as HTMLInputElement).value)}
						/>
						<datalist id={`${uid}-right-dep-list`}>
							{#each rightSuggestions.deployments as dep (dep)}
								<option value={dep}></option>
							{/each}
						</datalist>
						{#if rightValidation.name}
							<div class="fleet-field-err">{tr(loc, 'Нужно корректное имя Deployment.', 'Enter a valid Deployment name.')}</div>
						{/if}
					</div>
				</div>

				{#if inventoryHint(rightClusterId, rightSuggestions.status)}
					<div class="fleet-hint">{inventoryHint(rightClusterId, rightSuggestions.status)}</div>
				{/if}
			</fieldset>
		</div>

		<div class="fleet-actions-row">
			<button type="submit" class="btn fleet-compare-btn" disabled={comparing || clusters.length === 0}>
				{#if comparing}
					<RefreshCw size={13} class="spinning" aria-hidden="true" />
					<span>{tr(loc, 'Загрузка…', 'Comparing…')}</span>
				{:else}
					<GitCompareArrows size={13} aria-hidden="true" />
					<span>{tr(loc, 'Сравнить', 'Compare')}</span>
				{/if}
			</button>

			{#if sameTargetError}
				<span class="fleet-field-err" role="alert">
					{tr(
						loc,
						'Выберите разные объекты для сравнения (другое подключение, namespace или Deployment).',
						'Select two different targets to compare (different connection, namespace, or Deployment).'
					)}
				</span>
			{:else if staleNotice && !comparison && !comparing}
				<span class="fleet-stale-note" role="status">
					{tr(
						loc,
						'Параметры изменены — нажмите «Сравнить», чтобы обновить результат.',
						'Selection changed — click Compare to refresh results.'
					)}
				</span>
			{/if}
		</div>
	</form>

	{#if comparison && !comparing}
		{@const leftHref = deploymentHref(
			comparison.leftTarget.clusterId,
			comparison.leftTarget.namespace,
			comparison.leftTarget.name
		)}
		{@const rightHref = deploymentHref(
			comparison.rightTarget.clusterId,
			comparison.rightTarget.namespace,
			comparison.rightTarget.name
		)}

		<div class="fleet-targets-bar">
			<div class="fleet-target-summary" data-result-side="left">
				<div class="fleet-target-meta">
					<span class="fleet-side-tag">A</span>
					<span class="fleet-target-cluster">{comparison.leftTarget.clusterLabel}</span>
					<a class="fleet-target-link mono" href={leftHref}>
						<span>{comparison.leftTarget.namespace}/{comparison.leftTarget.name}</span>
						<ExternalLink size={11} aria-hidden="true" />
					</a>
				</div>
				{#if comparison.leftError}
					<div class="fleet-side-error" role="alert">{sideErrorText(comparison.leftError)}</div>
				{:else if comparison.leftResult}
					<div class="fleet-side-ok">
						{tr(
							loc,
							`Загружено полей: ${Object.keys(comparison.leftResult.fields).length}`,
							`Loaded fields: ${Object.keys(comparison.leftResult.fields).length}`
						)}
					</div>
				{/if}
			</div>

			<div class="fleet-target-summary" data-result-side="right">
				<div class="fleet-target-meta">
					<span class="fleet-side-tag">B</span>
					<span class="fleet-target-cluster">{comparison.rightTarget.clusterLabel}</span>
					<a class="fleet-target-link mono" href={rightHref}>
						<span>{comparison.rightTarget.namespace}/{comparison.rightTarget.name}</span>
						<ExternalLink size={11} aria-hidden="true" />
					</a>
				</div>
				{#if comparison.rightError}
					<div class="fleet-side-error" role="alert">{sideErrorText(comparison.rightError)}</div>
				{:else if comparison.rightResult}
					<div class="fleet-side-ok">
						{tr(
							loc,
							`Загружено полей: ${Object.keys(comparison.rightResult.fields).length}`,
							`Loaded fields: ${Object.keys(comparison.rightResult.fields).length}`
						)}
					</div>
				{/if}
			</div>
		</div>

		{#if comparison.diff}
			<div class="fleet-diff-toolbar">
				<div class="fleet-diff-counts" role="status">
					<span class="fleet-count fleet-count-added">+ {comparison.diff.added} {tr(loc, 'добавлено', 'added')}</span>
					<span class="fleet-count fleet-count-removed">− {comparison.diff.removed} {tr(loc, 'удалено', 'removed')}</span>
					<span class="fleet-count fleet-count-changed">~ {comparison.diff.changed} {tr(loc, 'изменено', 'changed')}</span>
					<span class="fleet-count fleet-count-unchanged">= {comparison.diff.unchanged} {tr(loc, 'без изменений', 'unchanged')}</span>
				</div>

				<button
					type="button"
					class="hdr-btn hdr-btn-quiet fleet-unchanged-toggle"
					aria-pressed={showUnchanged}
					onclick={() => (showUnchanged = !showUnchanged)}
				>
					{showUnchanged
						? tr(loc, 'Скрыть без изменений', 'Hide unchanged')
						: tr(loc, 'Показать без изменений', 'Show unchanged')}
				</button>
			</div>

			{#if comparison.diff.total === 0}
				<div class="fleet-empty-state" role="status">
					{tr(
						loc,
						'Оба Deployment не содержат сопоставимых полей.',
						'Both Deployments returned no comparable fields.'
					)}
				</div>
			{:else if comparison.diff.identical && !showUnchanged}
				<div class="fleet-empty-state fleet-identical-state" role="status">
					{tr(
						loc,
						`Различий в выбранных полях нет (${comparison.diff.total}).`,
						`No differences in the selected fields (${comparison.diff.total}).`
					)}
				</div>
			{:else}
				<div class="fleet-table-wrap">
					<table class="fleet-diff-table">
						<thead>
							<tr>
								<th scope="col" class="col-status">{tr(loc, 'Статус', 'Status')}</th>
								<th scope="col" class="col-path">{tr(loc, 'Поле', 'Field')}</th>
								<th scope="col" class="col-val">
									A · {comparison.leftTarget.clusterLabel} ({comparison.leftTarget.namespace}/{comparison.leftTarget.name})
								</th>
								<th scope="col" class="col-val">
									B · {comparison.rightTarget.clusterLabel} ({comparison.rightTarget.namespace}/{comparison.rightTarget.name})
								</th>
							</tr>
						</thead>
						<tbody>
							{#each visibleRows as row (row.path)}
								{@const pathParts = row.path.split('.')}
								<tr>
									<td class="col-status">
										<span class={`fleet-status fleet-status-${row.status}`}>
											<span class="fleet-status-sym" aria-hidden="true">{statusSymbol(row.status)}</span>
											<span>{statusLabel(row.status)}</span>
										</span>
									</td>
									<td class="col-path mono">{#each pathParts as part, idx (idx)}{part}{#if idx < pathParts.length - 1}.<wbr />{/if}{/each}</td>
									<td class="col-val mono">
										{#if row.leftValue === undefined}
											<span class="fleet-absent" title={tr(loc, 'Отсутствует', 'Absent')}>—</span>
											<span class="sr-only">{tr(loc, 'отсутствует', 'absent')}</span>
										{:else if row.leftValue === ''}
											<span class="fleet-empty-val">""</span>
										{:else}
											{row.leftValue}
										{/if}
									</td>
									<td class="col-val mono">
										{#if row.rightValue === undefined}
											<span class="fleet-absent" title={tr(loc, 'Отсутствует', 'Absent')}>—</span>
											<span class="sr-only">{tr(loc, 'отсутствует', 'absent')}</span>
										{:else if row.rightValue === ''}
											<span class="fleet-empty-val">""</span>
										{:else}
											{row.rightValue}
										{/if}
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else if comparison.leftError || comparison.rightError}
			<div class="fleet-empty-state" role="status">
				{tr(
					loc,
					'Сравнение невозможно, пока не загрузятся обе стороны.',
					'Diff is unavailable until both sides load successfully.'
				)}
			</div>
		{/if}
	{/if}
</section>

<style>
	.fleet-compare {
		display: flex;
		flex-direction: column;
		gap: 12px;
		container-type: inline-size;
	}

	.fleet-compare-head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 12px;
	}

	.fleet-compare-title {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		margin: 0;
		font-size: 14px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.fleet-compare-subtitle {
		margin: 4px 0 0;
		font-size: 12px;
		color: var(--text-muted);
		line-height: 1.45;
	}

	.fleet-form {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.fleet-sides-grid {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 10px;
	}

	.fleet-side-card {
		margin: 0;
		padding: 10px 12px 12px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-card);
		display: flex;
		flex-direction: column;
		gap: 8px;
		min-width: 0;
	}

	.fleet-side-legend {
		padding: 0 4px;
		font-size: 11.5px;
		font-weight: 600;
		color: var(--text-muted);
	}

	.fleet-field-row {
		display: grid;
		grid-template-columns: minmax(0, 0.85fr) minmax(0, 1.15fr);
		gap: 8px;
	}

	.fleet-field {
		display: flex;
		flex-direction: column;
		gap: 4px;
		min-width: 0;
	}

	.fleet-field label {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.fleet-field select,
	.fleet-field input {
		width: 100%;
		min-width: 0;
		height: 30px;
		padding: 0 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		color: var(--text);
		font-size: 12px;
		box-sizing: border-box;
	}

	.fleet-field input {
		font-family: var(--font-mono);
	}

	.fleet-field select:focus-visible,
	.fleet-field input:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
		border-color: var(--accent);
	}

	.fleet-field [aria-invalid='true'] {
		border-color: var(--status-error);
	}

	.fleet-field-err {
		font-size: 11.5px;
		color: var(--status-error);
	}

	.fleet-hint {
		font-size: 11.5px;
		color: var(--text-muted);
		line-height: 1.4;
	}

	.fleet-actions-row {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 10px;
	}

	.fleet-compare-btn {
		background: var(--accent-bg);
		border-color: var(--accent-bg);
		color: var(--accent-fg);
		font-weight: 500;
	}

	.fleet-compare-btn:hover:not(:disabled) {
		background: var(--accent-bg);
		filter: brightness(1.08);
		color: var(--accent-fg);
	}

	.fleet-stale-note {
		font-size: 12px;
		color: var(--text-muted);
	}

	.fleet-targets-bar {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 8px 16px;
		padding: 6px 0 8px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.fleet-target-summary {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}

	.fleet-target-meta {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 2px 6px;
		font-size: 12px;
		min-width: 0;
	}

	.fleet-side-tag {
		font-family: var(--font-mono);
		font-size: 11px;
		font-weight: 600;
		color: var(--text-muted);
		flex-shrink: 0;
	}

	.fleet-target-cluster {
		font-weight: 500;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.fleet-target-link {
		display: inline-flex;
		align-items: center;
		gap: 3px;
		color: var(--link);
		text-decoration: none;
		overflow-wrap: anywhere;
	}

	.fleet-target-link:hover {
		text-decoration: underline;
	}

	.fleet-target-link:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 2px;
		border-radius: 2px;
		text-decoration: underline;
	}

	.fleet-side-ok {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.fleet-side-error {
		font-size: 12px;
		color: var(--status-error);
		overflow-wrap: anywhere;
	}

	.fleet-diff-toolbar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 8px;
	}

	.fleet-diff-counts {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 6px 12px;
		font-size: 12px;
		font-variant-numeric: tabular-nums;
	}

	.fleet-count-added {
		color: var(--status-running);
	}

	.fleet-count-removed {
		color: var(--status-error);
	}

	.fleet-count-changed {
		color: var(--status-warn);
	}

	.fleet-count-unchanged {
		color: var(--text-muted);
	}

	.fleet-empty-state {
		padding: 14px 12px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 12px;
	}

	.fleet-identical-state {
		color: var(--text);
	}

	.fleet-table-wrap {
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		overflow-x: auto;
		background: var(--bg-card);
	}

	.fleet-diff-table {
		width: 100%;
		border-collapse: collapse;
		font-size: 12px;
		min-width: 600px;
	}

	.fleet-diff-table th,
	.fleet-diff-table td {
		padding: 7px 10px;
		border-bottom: 1px solid var(--border-subtle);
		text-align: left;
		vertical-align: top;
	}

	.fleet-diff-table th {
		background: var(--bg-subtle);
		color: var(--text-muted);
		font-size: 11.5px;
		font-weight: 600;
		overflow-wrap: break-word;
	}

	.fleet-diff-table tbody tr:last-child td {
		border-bottom: 0;
	}

	.fleet-diff-table tbody tr:hover {
		background: var(--bg-hover);
	}

	.col-status {
		width: 118px;
		white-space: nowrap;
	}

	.col-path {
		width: 34%;
		min-width: 170px;
		overflow-wrap: break-word;
		color: var(--text-bright);
	}

	.col-val {
		overflow-wrap: anywhere;
		color: var(--text);
	}

	.mono {
		font-family: var(--font-mono);
	}

	.fleet-status {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		font-size: 11.5px;
		font-weight: 500;
	}

	.fleet-status-sym {
		font-family: var(--font-mono);
		font-weight: 700;
		width: 10px;
		text-align: center;
	}

	.fleet-status-added {
		color: var(--status-running);
	}

	.fleet-status-removed {
		color: var(--status-error);
	}

	.fleet-status-changed {
		color: var(--status-warn);
	}

	.fleet-status-unchanged {
		color: var(--text-muted);
	}

	.fleet-absent,
	.fleet-empty-val {
		color: var(--text-dim);
	}

	.sr-only {
		position: absolute;
		width: 1px;
		height: 1px;
		padding: 0;
		margin: -1px;
		overflow: hidden;
		clip: rect(0, 0, 0, 0);
		white-space: nowrap;
		border: 0;
	}

	@container (max-width: 720px) {
		.fleet-sides-grid,
		.fleet-targets-bar,
		.fleet-field-row {
			grid-template-columns: minmax(0, 1fr);
		}
	}
</style>
