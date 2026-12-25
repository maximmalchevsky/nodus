<script lang="ts">
	import { onDestroy } from 'svelte';
	import {
		checkManifestYaml,
		MAX_YAML_CHECK_BYTES,
		yamlCheckErrorMessage,
		type YamlCheckResult
	} from '$lib/api/yamlCheck';
	import { activeCluster, activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '$lib/stores/clusters';
	import { localeStore, tr } from '$lib/i18n';

	let { clusterId }: { clusterId: string } = $props();
	let loc = $derived($localeStore);

	let manifestText = $state('');
	let checking = $state(false);
	let result = $state<YamlCheckResult | null>(null);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? yamlCheckErrorMessage(rawError, loc) : '');

	let lastClusterId = '';
	let reqController: AbortController | null = null;
	let reqGen = 0;
	let unmounted = false;

	let byteSize = $derived(new TextEncoder().encode(manifestText).length);
	let overLimit = $derived(byteSize > MAX_YAML_CHECK_BYTES);
	let targetLabel = $derived(
		$activeCluster?.displayName || $activeCluster?.context || clusterId
	);

	function abortCheck() {
		reqGen += 1;
		reqController?.abort();
		reqController = null;
		checking = false;
	}

	async function runCheck(event: SubmitEvent) {
		event.preventDefault();
		if (!clusterId || checking || !manifestText.trim() || overLimit) return;
		abortCheck();
		const gen = ++reqGen;
		const ac = new AbortController();
		const submittedText = manifestText;
		reqController = ac;
		checking = true;
		rawError = null;
		result = null;
		try {
			const res = await checkManifestYaml(clusterId, submittedText, ac.signal);
			if (unmounted || gen !== reqGen || ac.signal.aborted || manifestText !== submittedText) return;
			result = res;
		} catch (err: unknown) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || manifestText !== submittedText) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
		} finally {
			if (reqController === ac) {
				reqController = null;
				checking = false;
			}
		}
	}

	function handleInput() {
		abortCheck();
		result = null;
		rawError = null;
	}

	function clearAll() {
		abortCheck();
		manifestText = '';
		result = null;
		rawError = null;
	}

	// Discard local manifest, result, and error immediately on cluster switch (never persist).
	$effect(() => {
		const cId = clusterId;
		activeClusterId.set(cId || null);
		isCurrentResourceClusterScoped.set(true);
		activeResourceCount.set(null);
		if (cId !== lastClusterId) {
			lastClusterId = cId;
			abortCheck();
			manifestText = '';
			result = null;
			rawError = null;
		}
	});

	onDestroy(() => {
		unmounted = true;
		abortCheck();
		manifestText = '';
	});
</script>

<div class="clusters-scroll yc-page">
	<header class="page-header-row yc-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Проверка YAML API', 'YAML API check')}</h1>
			<span class="muted mono">{targetLabel}</span>
		</div>
	</header>

	<p class="yc-scope-note muted">
		{tr(
			loc,
			'Nodus сверяет apiVersion и kind с API выбранного кластера. Проверка охватывает один документ до 256 КиБ. Манифест остаётся в локальном приложении. Схема и совместимость полей не проверяются.',
			'Nodus checks apiVersion and kind against the selected cluster API. Covers one document up to 256 KiB. The manifest stays in the local app. Schema and field compatibility are not checked.'
		)}
	</p>

	<form class="yc-form" onsubmit={runCheck}>
		<label class="yc-label" for="yaml-check-input">
			<span>{tr(loc, 'Манифест YAML (один документ)', 'YAML manifest (single document)')}</span>
			<span class="mono muted tabular-num" class:tone-error={overLimit}>
				{Math.ceil(byteSize / 1024)} / 256 KiB
			</span>
		</label>
		<textarea
			id="yaml-check-input"
			class="yc-textarea mono"
			rows="12"
			bind:value={manifestText}
			oninput={handleInput}
			spellcheck="false"
			placeholder="apiVersion: apps/v1&#10;kind: Deployment&#10;metadata:&#10;  name: example"
		></textarea>
		<div class="yc-actions">
			<button
				type="submit"
				class="btn btn-primary"
				disabled={checking || !manifestText.trim() || overLimit}
			>
				{checking ? tr(loc, 'Проверка…', 'Checking…') : tr(loc, 'Проверить apiVersion и kind', 'Check apiVersion & kind')}
			</button>
			<button type="button" class="btn btn-ghost" onclick={clearAll}>
				{tr(loc, 'Очистить', 'Clear')}
			</button>
		</div>
	</form>

	{#if errorMessage}
		<p class="yc-notice yc-notice-error" role="alert">{errorMessage}</p>
	{/if}

	{#if result}
		<section class="yc-result" aria-label={tr(loc, 'Результат проверки', 'Check result')} role="status">
			<div class="yc-result-head">
				<span class="mono yc-target">{result.apiVersion} / {result.kind}</span>
				<span class={result.status === 'available' ? 'tone-running' : result.status === 'missing' ? 'tone-error' : 'tone-warn'}>
					{#if result.status === 'available'}
						{tr(loc, 'Доступен в discovery', 'Available in discovery')}
					{:else if result.status === 'missing'}
						{tr(loc, 'Не найден в discovery', 'Missing in discovery')}
					{:else}
						{tr(loc, 'Статус неизвестен (неполный discovery)', 'Unknown (partial discovery)')}
					{/if}
				</span>
			</div>
			{#if result.alternatives.length > 0}
				<p class="yc-alts muted">
					{tr(loc, 'Другие версии той же группы/kind:', 'Other apiVersions for same group/kind:')}
					<span class="mono">{result.alternatives.join(', ')}</span>
				</p>
			{/if}
		</section>
	{/if}
</div>

<style>
	.yc-page { padding: 14px 16px 28px; gap: 12px; max-width: 820px; }
	.yc-header { padding-bottom: 10px; border-bottom: 1px solid var(--border); }
	.yc-scope-note { margin: 0; font-size: 12px; line-height: 1.45; }
	.yc-form { display: flex; flex-direction: column; gap: 8px; }
	.yc-label { display: flex; justify-content: space-between; gap: 8px; font-size: 12px; font-weight: 500; color: var(--text); }
	.yc-textarea {
		width: 100%;
		padding: 10px;
		background: var(--bg-card);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		color: var(--text-bright);
		font-size: 12px;
		line-height: 1.45;
		resize: vertical;
	}
	.yc-textarea:focus-visible { outline: 2px solid var(--focus-color); outline-offset: 1px; }
	.yc-actions { display: flex; gap: 8px; flex-wrap: wrap; }
	.yc-notice { margin: 0; padding: 6px 0 6px 10px; border-left: 2px solid var(--status-error); color: var(--status-error); font-size: 12px; }
	.yc-result { border-top: 1px solid var(--border); padding-top: 10px; display: flex; flex-direction: column; gap: 6px; }
	.yc-result-head { display: flex; align-items: baseline; gap: 12px; flex-wrap: wrap; }
	.yc-target { font-weight: 600; color: var(--text-bright); }
	.yc-alts { margin: 0; font-size: 12px; }
	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.tone-running { color: var(--status-running); font-weight: 500; }
	.tone-warn { color: var(--status-warn); font-weight: 500; }
	.tone-error { color: var(--status-error); font-weight: 500; }
</style>
