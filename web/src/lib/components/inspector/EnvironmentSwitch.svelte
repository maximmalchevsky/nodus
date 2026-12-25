<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { ArrowUpRight, GitCompare, SlidersHorizontal, X } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import type { ClusterSummary, ResourceKind } from '$lib/api/types';
	import { localeStore, tr } from '$lib/i18n';
	import {
		computeEnvironmentConfigDiff,
		formatCompareSideError,
		isAbortError,
		isEnvCompareSupported,
		verifyExactResourceIdentity,
		type EnvironmentConfigDiff
	} from '$lib/resources/environmentCompare';
	import { getSchema } from '$lib/resources/schemaRegistry';
	import { clustersStore } from '$lib/stores/clusters';
	import {
		clearEnvironmentMapping,
		environmentMappingsStore,
		getEnvironmentMapping,
		isValidEnvNamespace,
		setEnvironmentMapping
	} from '$lib/stores/environmentMapping';
	import EnvironmentCompareDialog from './EnvironmentCompareDialog.svelte';

	interface Props {
		clusterId: string;
		kind: ResourceKind;
		namespace: string;
		name: string;
	}

	let { clusterId, kind, namespace, name }: Props = $props();
	let loc = $derived($localeStore);
	const uid = $props.id();

	let schema = $derived(getSchema(kind));
	let eligible = $derived(
		kind !== 'secrets' &&
			schema.scope === 'Namespaced' &&
			clusterId.trim().length > 0 &&
			name.trim().length > 0 &&
			isValidEnvNamespace(namespace)
	);
	let compareSupported = $derived(eligible && isEnvCompareSupported(kind));

	let clusters = $derived($clustersStore);
	let savedMapping = $derived(
		eligible ? getEnvironmentMapping(clusterId, namespace, $environmentMappingsStore) : null
	);
	let sourceCluster = $derived(clusters.find((c) => c.id === clusterId) ?? null);
	let targetCluster = $derived(
		savedMapping ? clusters.find((c) => c.id === savedMapping.targetClusterId) ?? null : null
	);

	let open = $state(false);
	let draftTargetClusterId = $state('');
	let draftTargetNamespace = $state('');
	let formError = $state<string | null>(null);
	let lookupError = $state<string | null>(null);
	let checking = $state(false);

	interface CompareSnapshot {
		sourceClusterId: string;
		sourceNamespace: string;
		targetClusterId: string;
		targetNamespace: string;
		kind: ResourceKind;
		kindLabel: string;
		name: string;
		leftLabel: string;
		rightLabel: string;
	}

	let compareOpen = $state(false);
	let compareLoading = $state(false);
	let compareErrors = $state<string[]>([]);
	let compareResult = $state<EnvironmentConfigDiff | null>(null);
	let compareSnapshot = $state<CompareSnapshot | null>(null);

	let triggerEl: HTMLButtonElement | null = $state(null);
	let compareTriggerEl: HTMLButtonElement | null = $state(null);
	let panelEl: HTMLDivElement | null = $state(null);
	let abortController: AbortController | null = null;
	let requestGen = 0;
	let compareAbortController: AbortController | null = null;
	let compareGen = 0;
	let lastIdentity = '';

	function clusterLabel(cluster: ClusterSummary): string {
		const base = cluster.displayName || cluster.context || cluster.id;
		const same = clusters.filter((c) => (c.displayName || c.context || c.id) === base);
		if (same.length <= 1) return base;
		const ctx = cluster.context || cluster.id;
		const sameCtx = same.filter((c) => (c.context || c.id) === ctx);
		return sameCtx.length > 1 && ctx !== cluster.id ? `${base} (${ctx} · ${cluster.id})` : `${base} (${ctx})`;
	}

	function cancelCheck() {
		requestGen++;
		if (abortController) {
			abortController.abort();
			abortController = null;
		}
		checking = false;
	}

	function cancelCompare() {
		compareGen++;
		if (compareAbortController) {
			compareAbortController.abort();
			compareAbortController = null;
		}
		compareLoading = false;
	}

	function closeCompare(restoreFocus = true) {
		cancelCompare();
		compareOpen = false;
		compareErrors = [];
		compareResult = null;
		compareSnapshot = null;
		if (restoreFocus) {
			void tick().then(() => compareTriggerEl?.focus({ preventScroll: true }));
		}
	}

	$effect(() => {
		const identity = `${clusterId}:${kind}:${namespace}:${name}`;
		if (identity !== lastIdentity) {
			lastIdentity = identity;
			untrack(() => {
				cancelCheck();
				cancelCompare();
				compareOpen = false;
				compareErrors = [];
				compareResult = null;
				compareSnapshot = null;
				lookupError = null;
				formError = null;
				open = false;
			});
		}
	});

	$effect(() => {
		const mapping = savedMapping;
		const hasTarget = targetCluster !== null;
		untrack(() => {
			if (!compareOpen || !compareSnapshot) return;
			const mappingMatches =
				mapping !== null &&
				mapping.targetClusterId === compareSnapshot.targetClusterId &&
				mapping.targetNamespace === compareSnapshot.targetNamespace;
			if (!mappingMatches) {
				cancelCompare();
				compareResult = null;
				compareErrors = [
					tr(
						loc,
						'Сопоставление окружений изменилось. Повторите сравнение.',
						'Environment mapping changed. Run compare again.'
					)
				];
				return;
			}
			if (compareLoading && !hasTarget) {
				cancelCompare();
				compareResult = null;
				compareErrors = [
					tr(
						loc,
						'Целевое подключение больше не доступно в списке активных.',
						'Target connection is no longer in the active list.'
					)
				];
			}
		});
	});

	onDestroy(() => {
		cancelCheck();
		cancelCompare();
	});

	function togglePanel() {
		if (open) {
			open = false;
			formError = null;
			return;
		}
		draftTargetClusterId = savedMapping?.targetClusterId ?? '';
		draftTargetNamespace = savedMapping?.targetNamespace ?? namespace.trim();
		formError = null;
		lookupError = null;
		open = true;
	}

	function closePanel(restoreFocus = false) {
		open = false;
		formError = null;
		if (restoreFocus) {
			void tick().then(() => triggerEl?.focus({ preventScroll: true }));
		}
	}

	function handleWindowKeydown(e: KeyboardEvent) {
		if (!open || e.key !== 'Escape') return;
		const active = document.activeElement;
		if (active === triggerEl || (panelEl && active && panelEl.contains(active))) {
			e.preventDefault();
			e.stopPropagation();
			closePanel(true);
		}
	}

	function handleSave(e: SubmitEvent) {
		e.preventDefault();
		formError = null;
		lookupError = null;
		cancelCheck();

		const targetId = draftTargetClusterId.trim();
		const targetNs = draftTargetNamespace.trim();
		if (!targetId || !clusters.some((c) => c.id === targetId)) {
			formError = tr(loc, 'Выберите доступное целевое подключение.', 'Select an available target connection.');
			return;
		}
		if (!isValidEnvNamespace(targetNs)) {
			formError = tr(loc, 'Укажите корректный namespace (DNS-1123).', 'Enter a valid DNS-1123 namespace.');
			return;
		}
		const res = setEnvironmentMapping({
			sourceClusterId: clusterId,
			sourceNamespace: namespace,
			targetClusterId: targetId,
			targetNamespace: targetNs
		});
		if (!res.ok) {
			formError =
				res.reason === 'storage'
					? tr(
							loc,
							'Не удалось сохранить сопоставление в браузере (хранилище недоступно или заполнено). Прежнее значение сохранено.',
							'Failed to save mapping in browser storage (unavailable or full). Previous mapping kept.'
						)
					: res.reason === 'same_target'
						? tr(
								loc,
								'Выберите другое подключение или другой namespace.',
								'Choose a different connection or namespace.'
							)
						: tr(loc, 'Некорректное сопоставление окружений.', 'Invalid environment mapping.');
		}
	}

	function handleClear() {
		cancelCheck();
		cancelCompare();
		formError = null;
		lookupError = null;
		const res = clearEnvironmentMapping(clusterId, namespace);
		if (!res.ok) {
			formError = tr(
				loc,
				'Не удалось удалить сопоставление из браузера (хранилище недоступно). Прежнее значение сохранено.',
				'Failed to clear mapping from browser storage (unavailable). Previous mapping kept.'
			);
			return;
		}
		draftTargetClusterId = '';
		draftTargetNamespace = namespace.trim();
	}

	async function handleCompare() {
		if (!savedMapping || !eligible) return;
		if (!compareSupported) return;

		lookupError = null;
		formError = null;

		const mapped = savedMapping;
		const sourceNs = namespace.trim();
		const targetNs = mapped.targetNamespace;
		const expectedName = name.trim();
		const expectedKind = schema.kind;
		const srcClusterId = clusterId.trim();
		const tgtClusterId = mapped.targetClusterId;
		const srcKind = kind;

		const srcLabel = `${sourceCluster ? clusterLabel(sourceCluster) : srcClusterId}/${sourceNs}`;
		const tgtClusterObj = clusters.find((c) => c.id === tgtClusterId) ?? null;
		const tgtLabel = `${tgtClusterObj ? clusterLabel(tgtClusterObj) : tgtClusterId}/${targetNs}`;

		const snapshot: CompareSnapshot = {
			sourceClusterId: srcClusterId,
			sourceNamespace: sourceNs,
			targetClusterId: tgtClusterId,
			targetNamespace: targetNs,
			kind: srcKind,
			kindLabel: expectedKind,
			name: expectedName,
			leftLabel: srcLabel,
			rightLabel: tgtLabel
		};

		compareSnapshot = snapshot;
		compareOpen = true;
		compareResult = null;
		compareErrors = [];

		if (!tgtClusterObj) {
			compareLoading = false;
			compareErrors = [
				tr(
					loc,
					'Целевое подключение не найдено в списке активных.',
					'Target connection is no longer in the active list.'
				)
			];
			return;
		}

		cancelCompare();
		const controller = new AbortController();
		compareAbortController = controller;
		const gen = ++compareGen;
		compareLoading = true;

		const leftSideName = tr(loc, `Текущее (${srcLabel})`, `Current (${srcLabel})`);
		const rightSideName = tr(loc, `Целевое (${tgtLabel})`, `Target (${tgtLabel})`);

		try {
			const [leftSettled, rightSettled] = await Promise.allSettled([
				api.getResource(srcClusterId, srcKind, sourceNs, expectedName, controller.signal),
				api.getResource(tgtClusterId, srcKind, targetNs, expectedName, controller.signal)
			]);

			if (gen !== compareGen || controller.signal.aborted) return;

			if (
				clusterId.trim() !== srcClusterId ||
				kind !== srcKind ||
				namespace.trim() !== sourceNs ||
				name.trim() !== expectedName
			) {
				compareResult = null;
				compareErrors = [
					tr(
						loc,
						'Выбранный ресурс изменился во время сравнения. Повторите запрос.',
						'Selected resource changed during comparison. Try again.'
					)
				];
				return;
			}

			const currentMapping = getEnvironmentMapping(srcClusterId, sourceNs);
			if (
				!currentMapping ||
				currentMapping.targetClusterId !== tgtClusterId ||
				currentMapping.targetNamespace !== targetNs
			) {
				compareResult = null;
				compareErrors = [
					tr(
						loc,
						'Сопоставление изменилось во время сравнения. Повторите запрос.',
						'Environment mapping changed during comparison. Try again.'
					)
				];
				return;
			}

			if (!clusters.some((c) => c.id === tgtClusterId)) {
				compareResult = null;
				compareErrors = [
					tr(
						loc,
						'Целевое подключение больше не найдено в списке активных.',
						'Target connection is no longer in the active list.'
					)
				];
				return;
			}

			const errs: string[] = [];
			let leftResource = null;
			let rightResource = null;

			if (leftSettled.status === 'fulfilled') {
				const check = verifyExactResourceIdentity(
					leftSettled.value,
					expectedKind,
					sourceNs,
					expectedName
				);
				if (check.ok) {
					leftResource = check.resource;
				} else if (check.reason === 'secret') {
					errs.push(
						tr(
							loc,
							`${leftSideName}: сравнение Secret запрещено.`,
							`${leftSideName}: Secret comparison is disabled.`
						)
					);
				} else {
					errs.push(
						tr(
							loc,
							`${leftSideName}: ответ не совпадает с точным объектом (kind, namespace или name).`,
							`${leftSideName}: response did not match exact identity (kind, namespace, or name).`
						)
					);
				}
			} else if (!isAbortError(leftSettled.reason)) {
				errs.push(
					formatCompareSideError(
						leftSettled.reason,
						leftSideName,
						expectedKind,
						sourceNs,
						expectedName,
						loc
					)
				);
			}

			if (rightSettled.status === 'fulfilled') {
				const check = verifyExactResourceIdentity(
					rightSettled.value,
					expectedKind,
					targetNs,
					expectedName
				);
				if (check.ok) {
					rightResource = check.resource;
				} else if (check.reason === 'secret') {
					errs.push(
						tr(
							loc,
							`${rightSideName}: сравнение Secret запрещено.`,
							`${rightSideName}: Secret comparison is disabled.`
						)
					);
				} else {
					errs.push(
						tr(
							loc,
							`${rightSideName}: ответ не совпадает с точным объектом (kind, namespace или name).`,
							`${rightSideName}: response did not match exact identity (kind, namespace, or name).`
						)
					);
				}
			} else if (!isAbortError(rightSettled.reason)) {
				errs.push(
					formatCompareSideError(
						rightSettled.reason,
						rightSideName,
						expectedKind,
						targetNs,
						expectedName,
						loc
					)
				);
			}

			if (errs.length > 0 || !leftResource || !rightResource) {
				compareResult = null;
				compareErrors =
					errs.length > 0
						? errs
						: [tr(loc, 'Не удалось выполнить сравнение.', 'Failed to complete comparison.')];
				return;
			}

			compareResult = computeEnvironmentConfigDiff(leftResource, rightResource);
		} finally {
			if (gen === compareGen) {
				compareAbortController = null;
				compareLoading = false;
			}
		}
	}

	async function handleOpenTarget() {
		if (!savedMapping || !eligible) return;
		lookupError = null;
		formError = null;

		const mapped = savedMapping;
		const exists = clusters.some((c) => c.id === mapped.targetClusterId);
		if (!exists) {
			lookupError = tr(
				loc,
				'Целевое подключение не найдено в списке активных.',
				'Target connection is no longer in the active list.'
			);
			return;
		}

		cancelCheck();
		const controller = new AbortController();
		abortController = controller;
		const gen = ++requestGen;
		const expectedKind = schema.kind;
		const expectedName = name.trim();
		const expectedNs = mapped.targetNamespace;
		checking = true;

		try {
			const item = await api.getResource(
				mapped.targetClusterId,
				kind,
				expectedNs,
				expectedName,
				controller.signal
			);
			if (gen !== requestGen || controller.signal.aborted) return;

			const currentMapping = getEnvironmentMapping(clusterId, namespace);
			if (
				!currentMapping ||
				currentMapping.targetClusterId !== mapped.targetClusterId ||
				currentMapping.targetNamespace !== mapped.targetNamespace
			) {
				lookupError = tr(
					loc,
					'Сопоставление изменилось во время проверки. Повторите переход.',
					'Environment mapping changed during verification. Try again.'
				);
				return;
			}

			const gotName = item?.metadata?.name ?? '';
			const gotNs = item?.metadata?.namespace ?? '';
			const gotKind = item?.kind ?? '';
			if (gotName !== expectedName || gotNs !== expectedNs || gotKind !== expectedKind) {
				lookupError = tr(
					loc,
					'Ответ не совпадает с точным целевым объектом (имя, namespace или kind).',
					'Response did not match exact target identity (name, namespace, or kind).'
				);
				return;
			}

			open = false;
			await goto(
				`/c/${encodeURIComponent(mapped.targetClusterId)}/resources/${encodeURIComponent(kind)}/${encodeURIComponent(expectedNs)}/${encodeURIComponent(expectedName)}`
			);
		} catch (err) {
			if (gen !== requestGen || controller.signal.aborted) return;
			if (err instanceof ApiClientError) {
				if (err.status === 404) {
					lookupError = tr(
						loc,
						`Объект ${expectedKind} ${expectedNs}/${expectedName} не найден (404).`,
						`${expectedKind} ${expectedNs}/${expectedName} was not found (404).`
					);
				} else if (err.status === 403) {
					lookupError = tr(
						loc,
						`Нет прав на чтение ${expectedKind} ${expectedNs}/${expectedName} (403).`,
						`Forbidden to read ${expectedKind} ${expectedNs}/${expectedName} (403).`
					);
				} else {
					lookupError = tr(
						loc,
						`Не удалось проверить целевой объект (${err.status}).`,
						`Failed to verify target object (${err.status}).`
					);
				}
			} else {
				lookupError = tr(
					loc,
					'Не удалось проверить целевой объект.',
					'Failed to verify target object.'
				);
			}
		} finally {
			if (gen === requestGen) {
				abortController = null;
				checking = false;
			}
		}
	}
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if eligible}
	<div class="env-switch">
		<div class="env-switch-bar">
			{#if savedMapping}
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet env-open-btn"
					disabled={checking}
					onclick={handleOpenTarget}
					title={tr(
						loc,
						`Открыть ${schema.kind} ${name} в ${targetCluster ? clusterLabel(targetCluster) : savedMapping.targetClusterId}/${savedMapping.targetNamespace}`,
						`Open ${schema.kind} ${name} in ${targetCluster ? clusterLabel(targetCluster) : savedMapping.targetClusterId}/${savedMapping.targetNamespace}`
					)}
				>
					<ArrowUpRight size={12} aria-hidden="true" />
					<span class="mono">{targetCluster ? clusterLabel(targetCluster) : savedMapping.targetClusterId}/{savedMapping.targetNamespace}</span>
				</button>
				<button
					type="button"
					bind:this={compareTriggerEl}
					class="hdr-btn hdr-btn-quiet env-compare-btn"
					disabled={!compareSupported || compareLoading}
					aria-label={compareSupported
						? tr(loc, 'Сравнить конфигурацию с целевым окружением', 'Compare configuration with target environment')
						: tr(loc, `Сравнение недоступно для ${schema.kind}`, `Comparison is disabled for ${schema.kind}`)}
					title={compareSupported
						? tr(loc, 'Сравнить конфигурацию (только чтение)', 'Compare configuration (read-only)')
						: tr(loc, `Сравнение недоступно для типа ${schema.kind}`, `Comparison is not supported for ${schema.kind}`)}
					onclick={handleCompare}
				>
					<GitCompare size={12} aria-hidden="true" />
					<span>{tr(loc, 'Сравнить', 'Compare')}</span>
				</button>
			{/if}

			<button
				type="button"
				bind:this={triggerEl}
				class="hdr-btn hdr-btn-quiet env-config-btn"
				aria-expanded={open}
				aria-controls={`${uid}-panel`}
				aria-label={savedMapping
					? tr(loc, 'Настроить окружение', 'Configure environment mapping')
					: tr(loc, 'Другое окружение', 'Another environment')}
				onclick={togglePanel}
			>
				<SlidersHorizontal size={12} aria-hidden="true" />
				{#if !savedMapping}
					<span>{tr(loc, 'Окружение', 'Environment')}</span>
				{/if}
			</button>
		</div>

		{#if lookupError && !open}
			<div class="env-error" role="alert">{lookupError}</div>
		{/if}

		{#if open}
			<div bind:this={panelEl} id={`${uid}-panel`} class="env-panel" role="region" tabindex="-1" aria-label={tr(loc, 'Сопоставление окружений', 'Environment mapping')}>
				<div class="env-panel-head">
					<span>{tr(loc, 'Переход в другое окружение', 'Cross-environment target')}</span>
					<button
						type="button"
						class="tool-icon-btn"
						aria-label={tr(loc, 'Закрыть', 'Close')}
						onclick={() => closePanel(true)}
					>
						<X size={13} aria-hidden="true" />
					</button>
				</div>

				<form class="env-form" novalidate onsubmit={handleSave}>
					<div class="env-field">
						<label for={`${uid}-cluster`}>{tr(loc, 'Целевое подключение', 'Target connection')}</label>
						<select
							id={`${uid}-cluster`}
							value={draftTargetClusterId}
							onchange={(e) => {
								draftTargetClusterId = (e.currentTarget as HTMLSelectElement).value;
								formError = null;
							}}
						>
							<option value="">{tr(loc, 'Выберите подключение', 'Select connection')}</option>
							{#each clusters as c (c.id)}
								<option value={c.id}>{clusterLabel(c)}</option>
							{/each}
						</select>
					</div>

					<div class="env-field">
						<label for={`${uid}-ns`}>{tr(loc, 'Целевой namespace', 'Target namespace')}</label>
						<input
							id={`${uid}-ns`}
							type="text"
							autocomplete="off"
							spellcheck="false"
							placeholder="apps"
							value={draftTargetNamespace}
							oninput={(e) => {
								draftTargetNamespace = (e.currentTarget as HTMLInputElement).value;
								formError = null;
							}}
						/>
					</div>

					{#if formError}
						<div class="env-error" role="alert">{formError}</div>
					{/if}
					{#if lookupError}
						<div class="env-error" role="alert">{lookupError}</div>
					{/if}

					<div class="env-actions">
						<button type="submit" class="btn env-save-btn">
							{tr(loc, 'Сохранить', 'Save')}
						</button>
						{#if savedMapping}
							<button type="button" class="hdr-btn hdr-btn-quiet" disabled={checking} onclick={handleOpenTarget}>
								<ArrowUpRight size={12} aria-hidden="true" />
								<span>{checking ? tr(loc, 'Проверка…', 'Checking…') : tr(loc, 'Открыть', 'Open')}</span>
							</button>
							<button
								type="button"
								class="hdr-btn hdr-btn-quiet"
								disabled={!compareSupported || compareLoading}
								title={compareSupported
									? tr(loc, 'Сравнить конфигурацию (только чтение)', 'Compare configuration (read-only)')
									: tr(loc, `Сравнение недоступно для типа ${schema.kind}`, `Comparison is not supported for ${schema.kind}`)}
								onclick={handleCompare}
							>
								<GitCompare size={12} aria-hidden="true" />
								<span>{tr(loc, 'Сравнить', 'Compare')}</span>
							</button>
							<button type="button" class="hdr-btn hdr-btn-quiet" onclick={handleClear}>
								{tr(loc, 'Сбросить', 'Clear')}
							</button>
						{/if}
					</div>
				</form>
			</div>
		{/if}
	</div>

	<EnvironmentCompareDialog
		open={compareOpen}
		kindLabel={compareSnapshot?.kindLabel ?? schema.kind}
		resourceName={compareSnapshot?.name ?? name}
		leftLabel={compareSnapshot?.leftLabel ?? `${clusterId}/${namespace}`}
		rightLabel={compareSnapshot?.rightLabel ?? ''}
		loading={compareLoading}
		errors={compareErrors}
		result={compareResult}
		onRetry={handleCompare}
		onClose={() => closeCompare(true)}
	/>
{/if}

<style>
	.env-switch {
		position: relative;
		display: inline-flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 4px;
		max-width: 100%;
	}

	.env-switch-bar {
		display: inline-flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 2px;
	}

	.env-open-btn,
	.env-compare-btn,
	.env-config-btn {
		height: 24px;
		padding: 0 6px;
		font-size: 11.5px;
		max-width: 100%;
	}

	.env-open-btn .mono {
		font-family: var(--font-mono);
		overflow: hidden;
		text-overflow: ellipsis;
		max-width: 220px;
	}

	.env-panel {
		width: min(320px, 100%);
		padding: 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-card);
		display: flex;
		flex-direction: column;
		gap: 8px;
		font-size: 12px;
	}

	.env-panel-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.env-form {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.env-field {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.env-field label {
		font-size: 11.5px;
		color: var(--text-muted);
	}

	.env-field select,
	.env-field input {
		width: 100%;
		height: 28px;
		padding: 0 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-main);
		color: var(--text);
		font-size: 12px;
		box-sizing: border-box;
	}

	.env-field input {
		font-family: var(--font-mono);
	}

	.env-field select:focus-visible,
	.env-field input:focus-visible,
	.env-open-btn:focus-visible,
	.env-compare-btn:focus-visible,
	.env-config-btn:focus-visible,
	.env-save-btn:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.env-actions {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 6px;
	}

	.env-save-btn {
		height: 26px;
		padding: 0 10px;
		background: var(--accent-bg);
		border-color: var(--accent-bg);
		color: var(--accent-fg);
		font-size: 12px;
	}

	.env-error {
		font-size: 11.5px;
		color: var(--status-error);
		overflow-wrap: anywhere;
	}
</style>
