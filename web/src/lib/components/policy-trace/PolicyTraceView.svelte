<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { AlertTriangle, ArrowRight, RefreshCw } from '@lucide/svelte';
	import { ApiClientError } from '$lib/api/client';
	import {
		getPolicyTrace,
		isValidTracePodName,
		isValidTracePort,
		POLICY_TRACE_SOURCE_KEYS,
		type PolicyTraceDirection,
		type PolicyTraceSnapshot,
		type PolicyTraceStatus
	} from '$lib/api/policyTrace';
	import {
		isValidReliabilityNamespace,
		reliabilityErrorMessage,
		type ReliabilitySource
	} from '$lib/api/resilience';
	import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '$lib/stores/clusters';
	import { localeStore, t, tr } from '$lib/i18n';

	interface Props {
		clusterId: string;
		fromNamespace: string;
		fromPod: string;
		toNamespace: string;
		toPod: string;
		port: string;
		hasDuplicateParams?: boolean;
	}

	let {
		clusterId,
		fromNamespace,
		fromPod,
		toNamespace,
		toPod,
		port,
		hasDuplicateParams = false
	}: Props = $props();
	let loc = $derived($localeStore);

	let parsedPort = $derived(isValidTracePort(port));
	let validQuery = $derived(
		!hasDuplicateParams &&
			isValidReliabilityNamespace(fromNamespace) &&
			isValidReliabilityNamespace(toNamespace) &&
			isValidTracePodName(fromPod) &&
			isValidTracePodName(toPod) &&
			parsedPort !== null
	);
	let scopeKey = $derived(
		JSON.stringify([
			clusterId,
			fromNamespace.trim(),
			fromPod.trim(),
			toNamespace.trim(),
			toPod.trim(),
			parsedPort,
			hasDuplicateParams
		])
	);

	let draftFromNs = $state('');
	let draftFromPod = $state('');
	let draftToNs = $state('');
	let draftToPod = $state('');
	let draftPort = $state('443');
	let formError = $state('');

	let snapshot = $state<PolicyTraceSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(
		rawError ? reliabilityErrorMessage(rawError, { ru: 'разбор NetworkPolicy', en: 'policy trace' }, loc) : ''
	);

	let reqController: AbortController | null = null;
	let reqGen = 0;
	let loadedScopeKey = '';
	let unmounted = false;

	let degraded = $derived.by(() => {
		if (!snapshot) return [];
		return POLICY_TRACE_SOURCE_KEYS.filter((k) => snapshot!.sources[k] !== 'ok').map((k) => ({
			key: k,
			status: snapshot!.sources[k]
		}));
	});

	function sourceStatusLabel(status: ReliabilitySource): string {
		if (status === 'forbidden') return tr(loc, 'нет прав', 'forbidden');
		if (status === 'unavailable') return tr(loc, 'недоступно', 'unavailable');
		if (status === 'limit') return tr(loc, 'лимит', 'limit');
		return 'ok';
	}

	function dirStatusLabel(status: PolicyTraceStatus): string {
		switch (status) {
			case 'unisolated':
				return tr(loc, 'Не изолирован (нет выбирающих политик)', 'Unisolated (no selecting policies)');
			case 'matched':
				return tr(loc, 'Есть подходящие правила', 'Matched rules found');
			case 'no-match':
				return tr(loc, 'Нет подходящих правил', 'No matching rules');
			case 'unknown':
				return tr(loc, 'Неизвестно (неполные данные / ipBlock / hostNetwork)', 'Unknown (partial data / ipBlock / hostNetwork)');
		}
	}

	function dirStatusTone(status: PolicyTraceStatus): string {
		if (status === 'matched' || status === 'unisolated') return 'running';
		if (status === 'no-match') return 'error';
		return 'warn';
	}

	function formatTime(ms: number): string {
		if (!Number.isFinite(ms) || ms <= 0) return '—';
		try {
			return new Date(ms).toLocaleTimeString(loc === 'en' ? 'en-US' : 'ru-RU', {
				hour: '2-digit',
				minute: '2-digit',
				second: '2-digit',
				hour12: false
			});
		} catch {
			return '—';
		}
	}

	function abortFetch() {
		reqGen += 1;
		reqController?.abort();
		reqController = null;
		loading = false;
	}

	async function fetchTrace(expectedScope: string) {
		if (!validQuery || parsedPort === null) return;
		abortFetch();
		const gen = ++reqGen;
		const ac = new AbortController();
		reqController = ac;
		loading = true;
		rawError = null;
		try {
			const data = await getPolicyTrace(
				clusterId,
				{
					fromNamespace: fromNamespace.trim(),
					fromPod: fromPod.trim(),
					toNamespace: toNamespace.trim(),
					toPod: toPod.trim(),
					port: parsedPort
				},
				ac.signal
			);
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			snapshot = data;
		} catch (err) {
			if (unmounted || gen !== reqGen || ac.signal.aborted || expectedScope !== scopeKey) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			rawError = err;
			if (err instanceof ApiClientError && (err.status === 401 || err.status === 403)) {
				snapshot = null;
			}
		} finally {
			if (reqController === ac) {
				reqController = null;
				loading = false;
			}
		}
	}

	function submitTrace(event: SubmitEvent) {
		event.preventDefault();
		const p = isValidTracePort(draftPort);
		if (
			!isValidReliabilityNamespace(draftFromNs) ||
			!isValidReliabilityNamespace(draftToNs) ||
			!isValidTracePodName(draftFromPod) ||
			!isValidTracePodName(draftToPod) ||
			p === null
		) {
			formError = tr(
				loc,
				'Укажите корректные namespace (DNS-1123), имена Pod и TCP-порт (1–65535).',
				'Enter valid DNS-1123 namespaces, Pod names, and a TCP port (1–65535).'
			);
			return;
		}
		formError = '';
		const params = new URLSearchParams({
			fromNamespace: draftFromNs.trim(),
			fromPod: draftFromPod.trim(),
			toNamespace: draftToNs.trim(),
			toPod: draftToPod.trim(),
			port: String(p)
		});
		void goto(`/c/${encodeURIComponent(clusterId)}/policy-trace?${params.toString()}`, {
			replace: false,
			reset: false
		});
	}

	function refresh() {
		if (!clusterId || !validQuery || loading) return;
		void fetchTrace(scopeKey);
	}

	$effect(() => {
		const currentScope = scopeKey;
		const cId = clusterId;
		const valid = validQuery;

		activeClusterId.set(cId || null);
		isCurrentResourceClusterScoped.set(true);
		activeResourceCount.set(null);

		if (currentScope === loadedScopeKey) return;
		loadedScopeKey = currentScope;

		draftFromNs = untrack(() => fromNamespace.trim());
		draftFromPod = untrack(() => fromPod.trim());
		draftToNs = untrack(() => toNamespace.trim());
		draftToPod = untrack(() => toPod.trim());
		draftPort = untrack(() => port.trim() || '443');

		abortFetch();
		snapshot = null;
		rawError = null;
		formError = '';
		if (!cId || !valid) return;
		void fetchTrace(currentScope);
	});

	onDestroy(() => {
		unmounted = true;
		abortFetch();
	});
</script>

{#snippet directionCard(title: string, ns: string, dir: PolicyTraceDirection)}
	<section class="pt-card" aria-label={title}>
		<div class="pt-card-head">
			<h2 class="pt-section-title">{title}</h2>
			<span class="tone-{dirStatusTone(dir.status)} pt-status-label">
				{dirStatusLabel(dir.status)}
			</span>
		</div>
		{#if dir.policies.length === 0}
			<p class="muted pt-note">
				{dir.status === 'unisolated'
					? tr(loc, 'Нет NetworkPolicy, выбирающих этот Pod в данном направлении.', 'No NetworkPolicies select this Pod in this direction.')
					: tr(loc, 'Нет перечисленных политик.', 'No policies listed.')}
			</p>
		{:else}
			<ul class="pt-pol-list">
				{#each dir.policies as pol (pol.name)}
					<li class="pt-pol-item mono">
						<a
							href={`/c/${encodeURIComponent(clusterId)}/resources/networkpolicies/${encodeURIComponent(ns)}/${encodeURIComponent(pol.name)}`}
							class="pt-link"
						>
							{pol.name}
						</a>
						<div class="pt-pol-rules">
							{#if pol.matchedRules.length > 0}
								<span class="tone-running">
									{tr(loc, 'Совпали правила:', 'Matched rules:')} #{pol.matchedRules.join(', #')}
								</span>
							{/if}
							{#if pol.unknownRules.length > 0}
								<span class="tone-warn">
									{tr(loc, 'Неопределённые правила:', 'Unknown rules:')} #{pol.unknownRules.join(', #')}
								</span>
							{/if}
							{#if pol.matchedRules.length === 0 && pol.unknownRules.length === 0}
								<span class="muted">{tr(loc, 'Нет подходящих правил в политике', 'No matching rules in policy')}</span>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/snippet}

<div class="clusters-scroll pt-page">
	<header class="page-header-row pt-header">
		<div class="page-title-wrap">
			<h1 class="page-title">{tr(loc, 'Разбор NetworkPolicy', 'Policy trace')}</h1>
			{#if snapshot}<span class="muted tabular-num">{formatTime(snapshot.asOf)}</span>{/if}
		</div>
		<button type="button" class="hdr-btn hdr-btn-quiet" disabled={loading || !validQuery} aria-label={tr(loc, 'Обновить разбор', 'Refresh policy trace')} onclick={refresh}>
			<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
			<span>{t(loc, 'refresh')}</span>
		</button>
	</header>

	<p class="muted pt-note">
		{tr(
			loc,
			'Статическая проверка объявленных TCP NetworkPolicy. Сетевые пробы не выполняются; реальная доступность, DNS, CNI и маршрутизация не проверяются.',
			'Static interpretation of declared TCP NetworkPolicies only. No network probes are run; live reachability, DNS, CNI, and routing are not verified.'
		)}
	</p>

	<form class="pt-form" onsubmit={submitTrace}>
		<input type="text" class="pt-input mono" bind:value={draftFromNs} placeholder="fromNamespace" aria-label={tr(loc, 'Namespace источника', 'Source namespace')} />
		<input type="text" class="pt-input mono" bind:value={draftFromPod} placeholder="fromPod" aria-label={tr(loc, 'Pod источника', 'Source Pod')} />
		<span class="muted pt-arrow" aria-hidden="true"><ArrowRight size={14} /></span>
		<input type="text" class="pt-input mono" bind:value={draftToNs} placeholder="toNamespace" aria-label={tr(loc, 'Namespace назначения', 'Target namespace')} />
		<input type="text" class="pt-input mono" bind:value={draftToPod} placeholder="toPod" aria-label={tr(loc, 'Pod назначения', 'Target Pod')} />
		<input type="text" class="pt-input pt-port mono tabular-num" bind:value={draftPort} placeholder="443" aria-label={tr(loc, 'TCP порт', 'TCP port')} />
		<button type="submit" class="btn btn-sm">{tr(loc, 'Проверить', 'Trace')}</button>
	</form>

	{#if hasDuplicateParams}
		<p class="pt-notice pt-notice-error" role="alert">
			{tr(loc, 'Обнаружены дублирующиеся параметры URL. Укажите каждое поле один раз.', 'Duplicate URL query parameters detected. Specify each parameter once.')}
		</p>
	{:else if formError}
		<p class="pt-notice pt-notice-error" role="alert">{formError}</p>
	{/if}

	{#if loading && !snapshot}
		<div class="empty-state" role="status"><div class="loading-spinner"></div><p class="empty-state-desc">{tr(loc, 'Загрузка…', 'Loading…')}</p></div>
	{:else if errorMessage && !snapshot}
		<div class="pt-notice pt-notice-error" role="alert"><p>{errorMessage}</p><button type="button" class="btn btn-sm" onclick={refresh}>{t(loc, 'retryShort')}</button></div>
	{:else if snapshot}
		{#if errorMessage}<div class="pt-notice pt-notice-error" role="alert">{errorMessage}</div>{/if}
		{#if degraded.length > 0}
			<div class="pt-notice pt-notice-warn" role="status">
				<AlertTriangle size={13} aria-hidden="true" />
				<span>{tr(loc, 'Неполные источники:', 'Incomplete sources:')} {degraded.map((d) => `${d.key} (${sourceStatusLabel(d.status)})`).join(', ')}.</span>
			</div>
		{/if}

		<div class="pt-endpoints mono">
			<a href={`/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(snapshot.fromNamespace)}/${encodeURIComponent(snapshot.fromPod)}`} class="pt-link">
				{snapshot.fromNamespace}/{snapshot.fromPod}
			</a>
			<span class="muted">→ TCP/{snapshot.port} →</span>
			<a href={`/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(snapshot.toNamespace)}/${encodeURIComponent(snapshot.toPod)}`} class="pt-link">
				{snapshot.toNamespace}/{snapshot.toPod}
			</a>
		</div>

		<div class="pt-grid">
			{@render directionCard(tr(loc, 'Egress (источник)', 'Egress (source)'), snapshot.fromNamespace, snapshot.egress)}
			{@render directionCard(tr(loc, 'Ingress (назначение)', 'Ingress (destination)'), snapshot.toNamespace, snapshot.ingress)}
		</div>
	{/if}
</div>

<style>
	.pt-page { container-type: inline-size; container-name: policytrace; padding: 14px 16px 28px; gap: 12px; }
	.pt-header { padding-bottom: 10px; border-bottom: 1px solid var(--border); }
	.pt-note { margin: 0; font-size: 12px; line-height: 1.4; }
	.pt-notice { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; padding: 5px 0 5px 10px; font-size: 12px; border-left: 2px solid var(--border); margin: 0; }
	.pt-notice p { margin: 0; }
	.pt-notice-warn { border-left-color: var(--status-warn); color: var(--status-warn); }
	.pt-notice-error { border-left-color: var(--status-error); color: var(--status-error); }
	.pt-form { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
	.pt-input { height: 30px; padding: 0 8px; background: var(--bg-card); border: 1px solid var(--border); border-radius: var(--radius-sm); color: var(--text-bright); width: 138px; }
	.pt-port { width: 72px; }
	.pt-arrow { display: inline-flex; align-items: center; }
	.pt-endpoints { display: flex; align-items: baseline; gap: 8px; flex-wrap: wrap; font-weight: 500; padding-top: 4px; }
	.pt-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: 14px; }
	.pt-card { border-top: 1px solid var(--border); padding-top: 10px; display: flex; flex-direction: column; gap: 8px; }
	.pt-card-head { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
	.pt-section-title { margin: 0; font-size: 13px; font-weight: 600; color: var(--text-bright); }
	.pt-status-label { font-size: 12px; font-weight: 500; }
	.pt-pol-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; }
	.pt-pol-item { border-top: 1px solid var(--border-subtle); padding-top: 6px; display: flex; flex-direction: column; gap: 3px; }
	.pt-pol-item:first-child { border-top: 0; padding-top: 0; }
	.pt-pol-rules { display: flex; gap: 10px; flex-wrap: wrap; font-size: 11.5px; }
	.pt-link { color: var(--text-bright); text-decoration: none; overflow-wrap: anywhere; }
	.pt-link:hover { text-decoration: underline; }
	.mono { font-family: var(--font-mono); font-size: 12px; }
	.muted { color: var(--text-muted); font-size: 12px; }
	.tone-running { color: var(--status-running); }
	.tone-warn { color: var(--status-warn); }
	.tone-error { color: var(--status-error); }
	@container policytrace (min-width: 780px) {
		.pt-grid { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); }
	}
</style>
