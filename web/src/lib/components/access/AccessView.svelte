<script lang="ts">
	import { onDestroy, tick, untrack } from 'svelte';
	import { get } from 'svelte/store';
	import { goto } from '$app/navigation';
	import { AlertTriangle, RefreshCw, Search, Shield } from '@lucide/svelte';
	import { api, ApiClientError } from '$lib/api/client';
	import {
		accessErrorMessage,
		getAccess,
		isValidAccessNamespace,
		type AccessSnapshot
	} from '$lib/api/access';
	import {
		bindingsForPod,
		buildPolicyMap,
		degradedSources,
		filterAccessPods,
		formatApiGroups,
		formatGrantField,
		hasDegradedRbac,
		policyCoverageState,
		sourceNameLabel,
		sourceStatusLabel
	} from '$lib/resources/accessModel';
	import {
		activeClusterId,
		activeResourceCount,
		availableNamespacesStore,
		isCurrentResourceClusterScoped,
		namespacesForbiddenStore
	} from '$lib/stores/clusters';
	import { localeStore, tr, type AppLocale } from '$lib/i18n';
	import RBACExplorer from './RBACExplorer.svelte';
	import type { RBACSubjectKind } from './rbacExplorer';

	interface Props {
		clusterId: string;
		namespace: string;
		pod?: string;
	}

	let { clusterId, namespace, pod: initialPod = '' }: Props = $props();
	let loc = $derived($localeStore);

	let hasConcreteNs = $derived(isValidAccessNamespace(namespace));
	let scopeKey = $derived(JSON.stringify([clusterId, namespace.trim()]));
	let snapshot = $state<AccessSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? accessErrorMessage(rawError, loc) : '');

	let podQuery = $state('');
	let selectedPodName = $state('');
	let missingExplicitPod = $state('');
	let tab = $state<'policies' | 'rbac'>('policies');
	let viewMode = $state<'pods' | 'explorer'>('pods');
	let explorerPrefill = $state<{
		namespace?: string;
		kind?: RBACSubjectKind;
		name?: string;
		subjectNamespace?: string;
		autoRun?: boolean;
	} | null>(null);
	let manualNs = $state('');
	let manualNsError = $state('');

	let policiesTabEl = $state<HTMLButtonElement | undefined>(undefined);
	let rbacTabEl = $state<HTMLButtonElement | undefined>(undefined);

	let accessController: AbortController | null = null;
	let accessGen = 0;
	let nsController: AbortController | null = null;
	let nsGen = 0;
	let loadedNsClusterId = '';
	let loadedScopeKey = '';
	let lastRequestedPod = '';
	let lastSeenPropPod = '';

	let nsSuggestions = $derived($availableNamespacesStore);
	let visiblePods = $derived(snapshot ? filterAccessPods(snapshot.pods, podQuery) : []);
	let selectedPod = $derived.by(() => {
		if (!snapshot || visiblePods.length === 0 || !selectedPodName) return null;
		return visiblePods.find((p) => p.name === selectedPodName) ?? null;
	});
	let selectedPodFilteredOut = $derived(
		Boolean(
			snapshot &&
				selectedPodName &&
				!missingExplicitPod &&
				visiblePods.length > 0 &&
				!visiblePods.some((p) => p.name === selectedPodName)
		)
	);
	let policyLookup = $derived(snapshot ? buildPolicyMap(snapshot.policies) : new Map());
	let podBindings = $derived(
		snapshot && selectedPod ? bindingsForPod(snapshot.bindings, selectedPod) : []
	);
	let badSources = $derived(snapshot ? degradedSources(snapshot.sources) : []);
	let rbacDegraded = $derived(snapshot ? hasDegradedRbac(snapshot.sources) : false);

	function abortAccess() {
		accessGen++;
		accessController?.abort();
		accessController = null;
		loading = false;
	}

	async function loadNamespaces(cId: string) {
		const gen = ++nsGen;
		nsController?.abort();
		const ac = new AbortController();
		nsController = ac;
		try {
			const res = await api.getAllResources(cId, 'namespaces', '_cluster', ac.signal);
			if (gen !== nsGen || ac.signal.aborted) return;
			const names = Array.from(
				new Set(res.items.map((item) => item.metadata?.name?.trim() || '').filter(Boolean))
			).sort((a, b) => a.localeCompare(b));
			availableNamespacesStore.set(names);
			namespacesForbiddenStore.set(false);
		} catch (err: unknown) {
			if (gen !== nsGen || ac.signal.aborted) return;
			if (err instanceof Error && err.name === 'AbortError') return;
			availableNamespacesStore.set([]);
			if (err instanceof ApiClientError && err.status === 403) {
				namespacesForbiddenStore.set(true);
			} else {
				namespacesForbiddenStore.set(false);
			}
		} finally {
			if (nsController === ac) nsController = null;
		}
	}

	function applyPodSelection(next: AccessSnapshot, explicitPod: string) {
		if (explicitPod) {
			if (next.pods.some((p) => p.name === explicitPod)) {
				selectedPodName = explicitPod;
				missingExplicitPod = '';
			} else {
				selectedPodName = '';
				missingExplicitPod = explicitPod;
			}
			return;
		}
		missingExplicitPod = '';
		if (!selectedPodName || !next.pods.some((p) => p.name === selectedPodName)) {
			selectedPodName = next.pods[0]?.name ?? '';
		}
	}

	async function loadAccess(cId: string, ns: string, clearExisting: boolean) {
		if (!cId || !isValidAccessNamespace(ns)) return;
		abortAccess();
		if (clearExisting) {
			snapshot = null;
			selectedPodName = '';
			missingExplicitPod = '';
		}
		rawError = null;
		const myGen = accessGen;
		const ac = new AbortController();
		accessController = ac;
		loading = true;
		try {
			const next = await getAccess(cId, ns, ac.signal);
			if (ac.signal.aborted || myGen !== accessGen) return;
			snapshot = next;
			const targetExplicit = clearExisting
				? initialPod.trim()
				: lastRequestedPod || selectedPodName;
			applyPodSelection(next, targetExplicit);
		} catch (e) {
			if (ac.signal.aborted || myGen !== accessGen) return;
			rawError = e;
			const isAuthError =
				e instanceof ApiClientError &&
				(e.status === 401 || e.status === 403 || e.code === 'UNAUTHORIZED' || e.code === 'FORBIDDEN');
			if (clearExisting || isAuthError) {
				snapshot = null;
				selectedPodName = '';
				missingExplicitPod = '';
			}
		} finally {
			if (accessController === ac && myGen === accessGen) {
				accessController = null;
				loading = false;
			}
		}
	}

	function selectPod(podName: string) {
		selectedPodName = podName;
		missingExplicitPod = '';
		lastRequestedPod = podName;
		const ns = namespace.trim();
		if (clusterId && isValidAccessNamespace(ns)) {
			const params = new URLSearchParams({ ns, pod: podName });
			void goto(`/c/${encodeURIComponent(clusterId)}/access?${params}`, {
				replace: true,
				reset: false
			});
		}
	}

	async function openNamespace(ns: string) {
		const trimmed = ns.trim();
		if (!isValidAccessNamespace(trimmed)) {
			manualNsError = tr(
				loc,
				'Введите корректное имя namespace (DNS-1123, без *).',
				'Enter a valid namespace name (DNS-1123, no *).'
			);
			return;
		}
		manualNsError = '';
		await goto(`/c/${encodeURIComponent(clusterId)}/access?ns=${encodeURIComponent(trimmed)}`);
	}

	function openInRBACExplorer(ns: string, saName: string) {
		explorerPrefill = {
			namespace: ns,
			kind: 'ServiceAccount',
			name: saName,
			subjectNamespace: ns,
			autoRun: true
		};
		viewMode = 'explorer';
	}

	async function onTabKeyDown(event: KeyboardEvent) {
		let next: 'policies' | 'rbac' | null = null;
		if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
			next = tab === 'policies' ? 'rbac' : 'policies';
		} else if (event.key === 'Home') {
			next = 'policies';
		} else if (event.key === 'End') {
			next = 'rbac';
		}
		if (!next) return;
		event.preventDefault();
		tab = next;
		await tick();
		(next === 'policies' ? policiesTabEl : rbacTabEl)?.focus();
	}

	function formatAsOf(ms: number, locale: AppLocale): string {
		const d = new Date(ms);
		return Number.isNaN(d.getTime())
			? '—'
			: d.toLocaleTimeString(locale === 'en' ? 'en-US' : 'ru-RU');
	}

	$effect(() => {
		const cId = clusterId;
		if (!cId) {
			nsGen++;
			nsController?.abort();
			nsController = null;
			loadedNsClusterId = '';
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
			activeResourceCount.set(null);
			return;
		}
		if (get(activeClusterId) !== cId) {
			availableNamespacesStore.set([]);
			namespacesForbiddenStore.set(false);
			loadedNsClusterId = '';
		}
		activeClusterId.set(cId);
		isCurrentResourceClusterScoped.set(false);
		activeResourceCount.set(null);
		if (loadedNsClusterId !== cId) {
			loadedNsClusterId = cId;
			untrack(() => void loadNamespaces(cId));
		}
		return () => {
			nsGen++;
			nsController?.abort();
			nsController = null;
		};
	});

	$effect(() => {
		const key = scopeKey;
		if (key === loadedScopeKey) return;
		loadedScopeKey = key;
		const cId = untrack(() => clusterId);
		const ns = untrack(() => namespace.trim());
		podQuery = '';
		manualNsError = '';
		missingExplicitPod = '';
		const startPod = untrack(() => initialPod.trim());
		lastRequestedPod = startPod;
		lastSeenPropPod = startPod;
		if (!cId || !isValidAccessNamespace(ns)) {
			abortAccess();
			snapshot = null;
			rawError = null;
			selectedPodName = '';
			return;
		}
		untrack(() => void loadAccess(cId, ns, true));
		return () => {
			abortAccess();
		};
	});

	$effect(() => {
		const requested = initialPod.trim();
		if (requested === lastSeenPropPod) return;
		lastSeenPropPod = requested;
		lastRequestedPod = requested;
		const currentSnapshot = untrack(() => snapshot);
		if (currentSnapshot) {
			applyPodSelection(currentSnapshot, requested);
		}
	});

	onDestroy(() => {
		abortAccess();
		nsGen++;
		nsController?.abort();
		nsController = null;
	});
</script>

<section class="acc-page" aria-label={tr(loc, 'Доступ и сетевые политики', 'Network & RBAC access')}>
	<header class="acc-head">
		<div class="acc-head-info">
			<Shield size={15} class="acc-head-icon" aria-hidden="true" />
			<h1 class="acc-title">{tr(loc, 'Доступ и политики', 'Access & policies')}</h1>
			{#if hasConcreteNs}
				<span class="acc-sep" aria-hidden="true">·</span>
				<span class="acc-ns mono">{namespace.trim()}</span>
			{/if}
			{#if snapshot}
				<span class="acc-sep" aria-hidden="true">·</span>
				<span class="acc-time tabular-num">{formatAsOf(snapshot.asOf, loc)}</span>
			{/if}
		</div>
		<div class="acc-head-actions">
			<div class="acc-mode-switch" role="group" aria-label={tr(loc, 'Режим раздела доступа', 'Access view mode')}>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					class:acc-mode-active={viewMode === 'pods'}
					aria-pressed={viewMode === 'pods'}
					onclick={() => (viewMode = 'pods')}
				>
					{tr(loc, 'Pod и политики', 'Pods & policies')}
				</button>
				<button
					type="button"
					class="hdr-btn hdr-btn-quiet"
					class:acc-mode-active={viewMode === 'explorer'}
					aria-pressed={viewMode === 'explorer'}
					onclick={() => (viewMode = 'explorer')}
				>
					{tr(loc, 'Правила RBAC', 'RBAC explorer')}
				</button>
				<a class="hdr-btn" href={hasConcreteNs ? `/rbac?ns=${encodeURIComponent(namespace.trim())}` : '/rbac'}>
					{tr(loc, 'Конструктор RBAC', 'RBAC builder')}
				</a>
			</div>
			{#if hasConcreteNs}
				<a
					class="hdr-btn hdr-btn-quiet"
					href={`/c/${encodeURIComponent(clusterId)}/topology?ns=${encodeURIComponent(namespace.trim())}`}
				>
					{tr(loc, 'Топология', 'Topology')}
				</a>
				{#if viewMode === 'pods'}
					<button
						type="button"
						class="hdr-btn hdr-btn-quiet"
						disabled={loading}
						onclick={() => void loadAccess(clusterId, namespace.trim(), false)}
					>
						<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
						<span>{tr(loc, 'Обновить', 'Refresh')}</span>
					</button>
				{/if}
			{/if}
		</div>
	</header>

	{#if viewMode === 'explorer'}
		<RBACExplorer
			{clusterId}
			defaultNamespace={hasConcreteNs ? namespace.trim() : ''}
			{nsSuggestions}
			prefill={explorerPrefill}
		/>
	{:else if !hasConcreteNs}
		<div class="acc-ns-prompt">
			<p class="acc-prompt-text">
				{tr(
					loc,
					'Выберите один namespace в верхней панели или ниже — просмотр политик и RBAC выполняется строго в пределах одного namespace.',
					'Select a single namespace in the header or below — NetworkPolicy and RBAC visibility is scoped to one namespace.'
				)}
			</p>
			<form
				class="acc-ns-form"
				onsubmit={(e) => {
					e.preventDefault();
					void openNamespace(manualNs);
				}}
			>
				<label class="acc-ns-label" for="acc-ns-input">Namespace</label>
				<input
					id="acc-ns-input"
					name="namespace"
					type="text"
					class="input mono acc-ns-input"
					list="acc-ns-suggestions"
					autocomplete="off"
					spellcheck="false"
					placeholder="apps"
					bind:value={manualNs}
					oninput={() => (manualNsError = '')}
				/>
				<datalist id="acc-ns-suggestions">
					{#each nsSuggestions as ns (ns)}
						<option value={ns}></option>
					{/each}
				</datalist>
				<button type="submit" class="btn btn-primary">{tr(loc, 'Открыть', 'Open')}</button>
			</form>
			{#if manualNsError}
				<p class="acc-err-text" role="alert">{manualNsError}</p>
			{/if}
			{#if nsSuggestions.length > 0}
				<div class="acc-ns-chips" role="list" aria-label={tr(loc, 'Доступные namespace', 'Available namespaces')}>
					{#each nsSuggestions.slice(0, 12) as ns (ns)}
						<button type="button" class="acc-chip mono" onclick={() => void openNamespace(ns)}>
							{ns}
						</button>
					{/each}
				</div>
			{/if}
		</div>
	{:else}
		{#if errorMessage}
			<div class="alert alert-danger acc-alert" role="alert">
				<AlertTriangle size={14} aria-hidden="true" />
				<span>{errorMessage}</span>
			</div>
		{/if}

		{#if loading && !snapshot}
			<div class="acc-state" role="status">
				{tr(loc, 'Загрузка Pod, политик и RBAC…', 'Loading Pods, policies, and RBAC…')}
			</div>
		{:else if snapshot}
			{#if badSources.length > 0}
				<div class="alert alert-warning acc-alert" role="status">
					<AlertTriangle size={14} aria-hidden="true" />
					<span>
						{tr(
							loc,
							'Неполные данные (пропуски не означают отсутствие политик или прав): ',
							'Partial data (missing items do not mean no policies or access): '
						)}
						{badSources
							.map((s) => `${sourceNameLabel(s.key, loc)}: ${sourceStatusLabel(s.status, loc)}`)
							.join(', ')}.
					</span>
				</div>
			{/if}

			<div class="acc-layout">
				<section class="acc-pods-col" aria-label={tr(loc, 'Активные Pod в namespace', 'Active Pods in namespace')}>
					<div class="acc-pods-head">
						<span class="acc-subhead">
							{tr(loc, 'Все активные Pod', 'Active Pods')} ({snapshot.pods.length})
						</span>
						<label class="acc-search">
							<Search size={13} aria-hidden="true" />
							<input
								type="search"
								name="search"
								class="input acc-search-input"
								placeholder={tr(loc, 'Pod, SA или политика…', 'Pod, SA, or policy…')}
								bind:value={podQuery}
							/>
						</label>
					</div>

					<div class="acc-table-wrap">
						<table class="res-table acc-table tabular-num">
							<thead>
								<tr>
									<th>Pod</th>
									<th>ServiceAccount</th>
									<th>Ingress</th>
									<th>Egress</th>
								</tr>
							</thead>
							<tbody>
								{#if visiblePods.length === 0}
									<tr>
										<td colspan="4" class="acc-empty">
											{snapshot.pods.length === 0
												? tr(loc, 'Активных Pod нет.', 'No active Pods.')
												: tr(loc, 'Нет совпадений.', 'No matching Pods.')}
										</td>
									</tr>
								{:else}
									{#each visiblePods as pod (pod.name)}
										{@const active = selectedPod?.name === pod.name}
										{@const ingState = policyCoverageState(pod, 'ingress', snapshot.sources.policies)}
										{@const egState = policyCoverageState(pod, 'egress', snapshot.sources.policies)}
										<tr class:acc-row-active={active}>
											<td>
												<button
													type="button"
													class="acc-pod-select mono"
													aria-pressed={active}
													onclick={() => selectPod(pod.name)}
												>
													{pod.name}
												</button>
												{#if pod.hostNetwork}
													<span class="acc-tag acc-tag-warn">hostNetwork</span>
												{/if}
											</td>
											<td class="mono acc-muted">{pod.serviceAccount || '—'}</td>
											<td class:acc-unknown={ingState === 'unknown'}>
												{ingState === 'unknown' ? tr(loc, 'неизв.', 'unknown') : pod.ingress.length}
											</td>
											<td class:acc-unknown={egState === 'unknown'}>
												{egState === 'unknown' ? tr(loc, 'неизв.', 'unknown') : pod.egress.length}
											</td>
										</tr>
									{/each}
								{/if}
							</tbody>
						</table>
					</div>
				</section>

				<section class="acc-detail-col" aria-label={tr(loc, 'Подробности выбранного Pod', 'Selected Pod details')}>
					{#if missingExplicitPod}
						<div class="acc-state" role="status">
							{tr(
								loc,
								`Pod «${missingExplicitPod}» не найден среди активных Pod в namespace ${namespace.trim()}. Выберите другой Pod в списке.`,
								`Pod "${missingExplicitPod}" was not found among active Pods in namespace ${namespace.trim()}. Select another Pod from the list.`
							)}
						</div>
					{:else if visiblePods.length === 0 && snapshot.pods.length > 0}
						<div class="acc-state" role="status">
							{tr(
								loc,
								'Нет совпадений по фильтру — подробности скрыты.',
								'No Pods match the filter — details hidden.'
							)}
						</div>
					{:else if selectedPodFilteredOut}
						<div class="acc-state" role="status">
							{tr(
								loc,
								'Выбранный Pod скрыт фильтром. Выберите Pod из результатов или очистите поиск.',
								'Selected Pod is filtered out. Pick a Pod from the results or clear the filter.'
							)}
						</div>
					{:else if !selectedPod}
						<div class="acc-state">
							{tr(loc, 'Выберите Pod для просмотра политик и RBAC.', 'Select a Pod to inspect policies and RBAC.')}
						</div>
					{:else}
						<div class="acc-tabs" role="tablist" aria-label={tr(loc, 'Раздел', 'Section')}>
							<button
								bind:this={policiesTabEl}
								id="acc-tab-policies"
								type="button"
								role="tab"
								class="acc-tab"
								class:active={tab === 'policies'}
								aria-selected={tab === 'policies'}
								aria-controls="acc-panel"
								tabindex={tab === 'policies' ? 0 : -1}
								onclick={() => (tab = 'policies')}
								onkeydown={onTabKeyDown}
							>
								{tr(loc, 'Сетевые политики', 'NetworkPolicy')}
							</button>
							<button
								bind:this={rbacTabEl}
								id="acc-tab-rbac"
								type="button"
								role="tab"
								class="acc-tab"
								class:active={tab === 'rbac'}
								aria-selected={tab === 'rbac'}
								aria-controls="acc-panel"
								tabindex={tab === 'rbac' ? 0 : -1}
								onclick={() => (tab = 'rbac')}
								onkeydown={onTabKeyDown}
							>
								RBAC ({podBindings.length})
							</button>
						</div>

						<div
							id="acc-panel"
							role="tabpanel"
							aria-labelledby={tab === 'policies' ? 'acc-tab-policies' : 'acc-tab-rbac'}
							class="acc-panel-body"
						>
							{#if tab === 'policies'}
								{@const ingState = policyCoverageState(selectedPod, 'ingress', snapshot.sources.policies)}
								{@const egState = policyCoverageState(selectedPod, 'egress', snapshot.sources.policies)}

								{#if selectedPod.hostNetwork}
									<div class="acc-caveat-warn" role="status">
										<AlertTriangle size={13} aria-hidden="true" />
										<span>
											{tr(
												loc,
												'Pod использует hostNetwork: сетевые политики могут не применяться к трафику на уровне узла.',
												'Pod uses hostNetwork: NetworkPolicies may not apply to node-level host traffic.'
											)}
										</span>
									</div>
								{/if}

								<div class="acc-flow" aria-label={tr(loc, 'Схема политик Pod', 'Pod policy diagram')}>
									<div class="acc-flow-col">
										<div class="acc-flow-label">Ingress</div>
										{#if ingState === 'unknown'}
											<div class="acc-flow-unknown">
												{tr(loc, 'Неизвестно', 'Unknown')} ({sourceStatusLabel(snapshot.sources.policies, loc)})
											</div>
										{:else if selectedPod.ingress.length === 0}
											<div class="acc-flow-none">{tr(loc, 'Нет политик для Pod', 'No policies for Pod')}</div>
										{:else}
											{#each selectedPod.ingress as polName (polName)}
												<a
													class="acc-flow-node mono"
													href={`/c/${encodeURIComponent(clusterId)}/resources/networkpolicies/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(polName)}`}
												>
													{polName}
												</a>
											{/each}
										{/if}
									</div>

									<span class="acc-arrow" aria-hidden="true">→</span>

									<div class="acc-flow-col acc-flow-center">
										<div class="acc-flow-label">Pod</div>
										<a
											class="acc-flow-node acc-flow-pod mono"
											href={`/c/${encodeURIComponent(clusterId)}/resources/pods/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(selectedPod.name)}`}
										>
											{selectedPod.name}
										</a>
										<a
											class="acc-mini-link"
											href={`/c/${encodeURIComponent(clusterId)}/topology?ns=${encodeURIComponent(snapshot.namespace)}`}
										>
											{tr(loc, 'Открыть в топологии', 'Open in topology')}
										</a>
										<a
											class="acc-mini-link"
											href={`/c/${encodeURIComponent(clusterId)}/policy-trace?fromNamespace=${encodeURIComponent(snapshot.namespace)}&fromPod=${encodeURIComponent(selectedPod.name)}`}
										>
											{tr(loc, 'Разбор NetworkPolicy', 'Policy trace')}
										</a>
									</div>

									<span class="acc-arrow" aria-hidden="true">→</span>

									<div class="acc-flow-col">
										<div class="acc-flow-label">Egress</div>
										{#if egState === 'unknown'}
											<div class="acc-flow-unknown">
												{tr(loc, 'Неизвестно', 'Unknown')} ({sourceStatusLabel(snapshot.sources.policies, loc)})
											</div>
										{:else if selectedPod.egress.length === 0}
											<div class="acc-flow-none">{tr(loc, 'Нет политик для Pod', 'No policies for Pod')}</div>
										{:else}
											{#each selectedPod.egress as polName (polName)}
												<a
													class="acc-flow-node mono"
													href={`/c/${encodeURIComponent(clusterId)}/resources/networkpolicies/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(polName)}`}
												>
													{polName}
												</a>
											{/each}
										{/if}
									</div>
								</div>

								<p class="acc-note">
									{tr(
										loc,
										'Объединение выбранных политик: пустые peers/ports = любые, пустые правила = нет разрешений от этой политики. Не гарантия трафика.',
										'Union of selected policies: empty peers/ports = any, empty rules = no grants from that policy. Not a traffic guarantee.'
									)}
								</p>

								{#if snapshot.sources.policies === 'ok'}
									{#each [{ dir: 'Ingress', names: selectedPod.ingress, key: 'ingress' as const }, { dir: 'Egress', names: selectedPod.egress, key: 'egress' as const }] as section (section.dir)}
										{#if section.names.length > 0}
											<div class="acc-pol-group">
												<h3 class="acc-subhead">{section.dir}</h3>
												{#each section.names as polName (polName)}
													{@const pol = policyLookup.get(polName)}
													<div class="acc-pol-item">
														<div class="acc-pol-head">
															<a
																class="acc-link mono"
																href={`/c/${encodeURIComponent(clusterId)}/resources/networkpolicies/${encodeURIComponent(snapshot.namespace)}/${encodeURIComponent(polName)}`}
															>
																{polName}
															</a>
															{#if pol}
																<span class="acc-muted mono">selector: {pol.selector || '—'}</span>
															{/if}
														</div>
														{#if pol}
															{@const rules = section.key === 'ingress' ? pol.ingress : pol.egress}
															{#if rules.length === 0}
																<div class="acc-muted acc-rule-line">
																	{tr(
																		loc,
																		'Нет правил: политика не добавляет разрешений (не абсолютный запрет).',
																		'No rules: adds no grants (not an absolute deny).'
																	)}
																</div>
															{:else}
																<table class="res-table acc-subtable">
																	<thead>
																		<tr>
																			<th>Peers</th>
																			<th>Ports</th>
																		</tr>
																	</thead>
																	<tbody>
																		{#each rules as rule, rIdx (rIdx)}
																			<tr>
																				<td class="mono acc-wrap">
																					{rule.peers.length === 0 ? tr(loc, 'любые', 'any') : rule.peers.join(', ')}
																				</td>
																				<td class="mono acc-wrap">
																					{rule.ports.length === 0 ? tr(loc, 'любые', 'any') : rule.ports.join(', ')}
																				</td>
																			</tr>
																		{/each}
																	</tbody>
																</table>
															{/if}
														{/if}
													</div>
												{/each}
											</div>
										{/if}
									{/each}
								{/if}
							{:else}
								<p class="acc-note">
									{tr(
										loc,
										'Объявленные правила ролей, не фактические права. RoleBinding действует только в этом namespace (даже для ClusterRole).',
										'Declared role rules, not effective permissions. RoleBinding applies only in this namespace (even for a ClusterRole).'
									)}
								</p>

								<div class="acc-sa-line">
									<span class="acc-muted">ServiceAccount:</span>
									<strong class="mono">{selectedPod.serviceAccount || '—'}</strong>
									{#if selectedPod.serviceAccount}
										<button
											type="button"
											class="acc-mini-btn"
											onclick={() => openInRBACExplorer(snapshot!.namespace, selectedPod!.serviceAccount)}
										>
											{tr(loc, 'Показать правила RBAC', 'Open in RBAC explorer')}
										</button>
									{/if}
								</div>

								{#if rbacDegraded}
									<div class="acc-caveat-warn" role="status">
										<AlertTriangle size={13} aria-hidden="true" />
										<span>
											{tr(
												loc,
												'Не все источники RBAC прочитаны — список привязок или правил может быть неполным.',
												'Not all RBAC sources were read — bindings or role rules may be incomplete.'
											)}
										</span>
									</div>
								{/if}

								{#if podBindings.length === 0}
									<div class="acc-state">
										{rbacDegraded
											? tr(loc, 'Привязки не найдены среди доступных источников (данные неполны).', 'No bindings found in readable sources (data incomplete).')
											: tr(loc, 'Нет привязок RBAC для этого ServiceAccount.', 'No RBAC bindings match this ServiceAccount.')}
									</div>
								{:else}
									{#each podBindings as binding (`${binding.kind}:${binding.name}`)}
										<div class="acc-binding">
											<div class="acc-binding-chain mono">
												<span>{selectedPod.serviceAccount}</span>
												<span class="acc-muted">→</span>
												<span>{binding.kind}/{binding.name}</span>
												<span class="acc-tag">
													{binding.kind === 'RoleBinding'
														? tr(loc, `ns: ${snapshot.namespace}`, `ns: ${snapshot.namespace}`)
														: tr(loc, 'кластер', 'cluster-wide')}
												</span>
												<span class="acc-muted">→</span>
												<span>{binding.roleKind}/{binding.roleName}</span>
											</div>

											{#if !binding.resolved}
												<div class="acc-unknown acc-rule-line">
													{tr(
														loc,
														'Роль не загружена — объявленные правила неизвестны.',
														'Role could not be loaded — declared rules unknown.'
													)}
												</div>
											{:else if binding.rules.length === 0}
												<div class="acc-muted acc-rule-line">
													{tr(loc, 'В роли нет объявленных правил.', 'No declared rules in role.')}
												</div>
											{:else}
												<div class="acc-table-wrap">
													<table class="res-table acc-subtable">
														<thead>
															<tr>
																<th>Verbs</th>
																<th>API groups</th>
																<th>Resources</th>
																<th>Resource names</th>
																<th>Non-resource URLs</th>
															</tr>
														</thead>
														<tbody>
															{#each binding.rules as grant, gIdx (gIdx)}
																<tr>
																	<td class="mono acc-wrap">{formatGrantField(grant.verbs)}</td>
																	<td class="mono acc-wrap">{formatApiGroups(grant.apiGroups)}</td>
																	<td class="mono acc-wrap">{formatGrantField(grant.resources)}</td>
																	<td class="mono acc-wrap">{formatGrantField(grant.resourceNames)}</td>
																	<td class="mono acc-wrap">{formatGrantField(grant.nonResourceURLs)}</td>
																</tr>
															{/each}
														</tbody>
													</table>
												</div>
											{/if}
										</div>
									{/each}
								{/if}
							{/if}
						</div>
					{/if}
				</section>
			</div>
		{/if}
	{/if}
</section>

<style>
	.acc-page {
		container-type: inline-size;
		container-name: access-page;
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 12px 16px;
		min-height: 0;
		flex: 1;
		overflow-y: auto;
		overflow-x: hidden;
		background: var(--bg-main);
		color: var(--text);
	}

	.acc-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 8px;
		flex-shrink: 0;
	}

	.acc-head-info,
	.acc-head-actions,
	.acc-mode-switch {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 6px;
		min-width: 0;
	}

	.acc-mode-active {
		background: var(--bg-selected);
		border-color: var(--accent);
		color: var(--text-bright);
	}

	.acc-mini-btn {
		border: 0;
		padding: 0;
		background: transparent;
		color: var(--link);
		font-size: 11px;
		cursor: pointer;
	}

	.acc-mini-btn:hover {
		text-decoration: underline;
	}

	.acc-mini-btn:focus-visible,
	.acc-mode-switch button:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.acc-head :global(.acc-head-icon) {
		color: var(--text-muted);
	}

	.acc-title {
		margin: 0;
		font-size: 16px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.acc-ns,
	.acc-time,
	.acc-muted {
		font-size: 12px;
		color: var(--text-muted);
	}

	.acc-sep {
		color: var(--text-dim);
		font-size: 12px;
	}

	.acc-alert {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		margin: 0;
		font-size: 12px;
		flex-shrink: 0;
	}

	.acc-ns-prompt {
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 12px 0;
		border-top: 1px solid var(--border-subtle);
	}

	.acc-prompt-text,
	.acc-note {
		margin: 0;
		font-size: 12px;
		color: var(--text-muted);
		line-height: 1.4;
	}

	.acc-ns-form {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 8px;
	}

	.acc-ns-label {
		font-size: 12px;
		color: var(--text-muted);
	}

	.acc-ns-input {
		width: 220px;
		height: 30px;
	}

	.acc-err-text {
		margin: 0;
		font-size: 12px;
		color: var(--status-error);
	}

	.acc-ns-chips {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
	}

	.acc-chip {
		height: 24px;
		padding: 0 8px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		background: transparent;
		color: var(--text);
		font-size: 11.5px;
		cursor: pointer;
	}

	.acc-chip:hover {
		background: var(--bg-hover);
		border-color: var(--border-hover);
	}

	.acc-state {
		padding: 14px 0;
		border-top: 1px solid var(--border-subtle);
		color: var(--text-muted);
		font-size: 12.5px;
	}

	.acc-layout {
		display: grid;
		grid-template-columns: minmax(280px, 0.95fr) minmax(0, 1.35fr);
		gap: 16px;
		min-height: 0;
		flex: 1 0 auto;
		border-top: 1px solid var(--border-subtle);
		padding-top: 10px;
	}

	.acc-pods-col,
	.acc-detail-col {
		display: flex;
		flex-direction: column;
		gap: 8px;
		min-width: 0;
	}

	.acc-pods-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: 6px;
	}

	.acc-subhead {
		margin: 0;
		font-size: 12px;
		font-weight: 600;
		color: var(--text-bright);
	}

	.acc-search {
		position: relative;
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
	}

	.acc-search :global(svg) {
		position: absolute;
		left: 7px;
		pointer-events: none;
	}

	.acc-search-input {
		height: 26px;
		padding-left: 24px;
		width: 170px;
		font-size: 12px;
	}

	.acc-table-wrap {
		overflow-x: auto;
	}

	.acc-table th,
	.acc-table td {
		padding: 5px 8px 5px 4px;
		font-size: 12px;
		white-space: nowrap;
	}

	.acc-table th {
		position: static;
		background: transparent;
		border-bottom: 1px solid var(--border);
	}

	.acc-row-active {
		background: var(--bg-selected);
	}

	.acc-pod-select {
		border: 0;
		padding: 0;
		background: transparent;
		color: var(--link);
		font-size: 12px;
		cursor: pointer;
		text-align: left;
	}

	.acc-pod-select:hover {
		text-decoration: underline;
	}

	.acc-pod-select:focus-visible,
	.acc-tab:focus-visible,
	.acc-flow-node:focus-visible,
	.acc-chip:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.acc-tag {
		display: inline-flex;
		align-items: center;
		margin-left: 5px;
		padding: 0 5px;
		border-radius: var(--radius-xs);
		font-size: 10.5px;
		border: 1px solid var(--border);
		color: var(--text-muted);
	}

	.acc-tag-warn {
		border-color: var(--status-warn);
		color: var(--status-warn);
	}

	.acc-unknown {
		color: var(--status-warn);
	}

	.acc-tabs {
		display: inline-flex;
		border-bottom: 1px solid var(--border);
		gap: 2px;
	}

	.acc-tab {
		height: 28px;
		padding: 0 10px;
		border: 0;
		border-bottom: 2px solid transparent;
		background: transparent;
		color: var(--text-muted);
		font-size: 12.5px;
		cursor: pointer;
		white-space: nowrap;
	}

	.acc-tab.active {
		border-bottom-color: var(--accent);
		color: var(--text-bright);
		font-weight: 500;
	}

	.acc-panel-body {
		display: flex;
		flex-direction: column;
		gap: 10px;
		min-width: 0;
	}

	.acc-caveat-warn {
		display: flex;
		align-items: center;
		gap: 6px;
		padding: 5px 0;
		border-bottom: 1px solid var(--border-subtle);
		color: var(--status-warn);
		font-size: 12px;
	}

	.acc-flow {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr) auto minmax(0, 1fr);
		gap: 8px;
		align-items: center;
		padding: 8px 0;
		border-bottom: 1px solid var(--border-subtle);
	}

	.acc-flow-col {
		display: flex;
		flex-direction: column;
		gap: 4px;
		min-width: 0;
	}

	.acc-flow-center {
		align-items: center;
		text-align: center;
	}

	.acc-flow-label {
		font-size: 10.5px;
		text-transform: uppercase;
		letter-spacing: 0.03em;
		color: var(--text-dim);
	}

	.acc-flow-node {
		display: block;
		padding: 4px 7px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		color: var(--link);
		text-decoration: none;
		font-size: 11.5px;
		overflow-wrap: anywhere;
	}

	.acc-flow-node:hover {
		background: var(--bg-hover);
		border-color: var(--border-hover);
	}

	.acc-flow-pod {
		color: var(--text-bright);
		border-color: var(--accent);
	}

	.acc-flow-none,
	.acc-flow-unknown {
		font-size: 11.5px;
		color: var(--text-dim);
	}

	.acc-flow-unknown {
		color: var(--status-warn);
	}

	.acc-arrow {
		color: var(--text-dim);
		font-size: 14px;
	}

	.acc-mini-link {
		font-size: 11px;
		color: var(--link);
		text-decoration: none;
	}

	.acc-mini-link:hover,
	.acc-link:hover {
		text-decoration: underline;
	}

	.acc-link {
		color: var(--link);
		text-decoration: none;
		font-size: 12px;
	}

	.acc-pol-group {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.acc-pol-item,
	.acc-binding {
		display: flex;
		flex-direction: column;
		gap: 4px;
		padding-bottom: 8px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.acc-pol-head,
	.acc-binding-chain,
	.acc-sa-line {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: 4px 8px;
		font-size: 12px;
	}

	.acc-rule-line {
		font-size: 12px;
	}

	.acc-subtable th,
	.acc-subtable td {
		padding: 4px 8px 4px 0;
		font-size: 11.5px;
		vertical-align: top;
	}

	.acc-subtable th {
		position: static;
		background: transparent;
		border-bottom: 1px solid var(--border);
	}

	.acc-wrap {
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.acc-empty {
		text-align: center;
		color: var(--text-muted);
		padding: 12px;
	}

	@container access-page (max-width: 780px) {
		.acc-layout {
			grid-template-columns: 1fr;
		}
	}

	@container access-page (max-width: 520px) {
		.acc-page {
			padding: 10px 12px;
		}
		.acc-flow {
			grid-template-columns: 1fr;
		}
		.acc-arrow {
			transform: rotate(90deg);
			justify-self: center;
		}
	}
</style>
