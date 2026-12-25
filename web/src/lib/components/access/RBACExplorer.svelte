<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { AlertTriangle, RefreshCw, Search, ShieldAlert } from '@lucide/svelte';
	import { isValidAccessNamespace } from '$lib/api/access';
	import { localeStore, tr, type AppLocale } from '$lib/i18n';
	import {
		filterRBACBindings,
		getRBACExplorer,
		rbacDisclaimerText,
		rbacExplorerErrorMessage,
		rbacFormatApiGroups,
		rbacFormatRuleValues,
		rbacMatchReasonLabel,
		rbacResolutionLabel,
		rbacSourceLabel,
		rbacSourceStatusText,
		validateRBACExplorerParams,
		type RBACExplorerSnapshot,
		type RBACExplorerSources,
		type RBACSubjectKind
	} from './rbacExplorer';

	interface Props {
		clusterId: string;
		defaultNamespace?: string;
		nsSuggestions?: string[];
		prefill?: {
			namespace?: string;
			kind?: RBACSubjectKind;
			name?: string;
			subjectNamespace?: string;
			autoRun?: boolean;
		} | null;
	}

	let { clusterId, defaultNamespace = '', nsSuggestions = [], prefill = null }: Props = $props();
	let loc = $derived($localeStore);

	let targetNs = $state('');
	let subjectKind = $state<RBACSubjectKind>('ServiceAccount');
	let subjectName = $state('');
	let subjectNs = $state('');
	let formError = $state('');

	let snapshot = $state<RBACExplorerSnapshot | null>(null);
	let loading = $state(false);
	let rawError = $state<unknown>(null);
	let errorMessage = $derived(rawError ? rbacExplorerErrorMessage(rawError, loc) : '');

	let filterQuery = $state('');
	let scopeFilter = $state<'all' | 'namespace' | 'cluster'>('all');
	let wildcardsOnly = $state(false);
	let subresourcesOnly = $state(false);
	let unresolvedOnly = $state(false);

	let controller: AbortController | null = null;
	let reqGen = 0;
	let lastPrefillRef: Props['prefill'] = null;
	let initializedCluster = '';

	const sourceKeys: Array<keyof RBACExplorerSources> = [
		'roleBindings',
		'clusterRoleBindings',
		'roles',
		'clusterRoles'
	];

	let visibleBindings = $derived(
		snapshot
			? filterRBACBindings(snapshot.bindings, {
					query: filterQuery,
					scope: scopeFilter,
					wildcardsOnly,
					subresourcesOnly,
					unresolvedOnly
				})
			: []
	);

	let hasUncertainty = $derived(
		Boolean(
			snapshot &&
				(snapshot.truncated ||
					snapshot.skippedRoleRefs > 0 ||
					sourceKeys.some(
						(k) =>
							snapshot!.sources[k] === 'forbidden' ||
							snapshot!.sources[k] === 'unavailable' ||
							snapshot!.sources[k] === 'limit'
					) ||
					snapshot.bindings.some((b) => !b.resolved))
		)
	);

	function abortFetch() {
		reqGen++;
		controller?.abort();
		controller = null;
		loading = false;
	}

	async function runQuery() {
		abortFetch();
		snapshot = null;
		rawError = null;
		formError = '';
		const params = {
			namespace: targetNs.trim(),
			kind: subjectKind,
			name: subjectName,
			subjectNamespace: subjectKind === 'ServiceAccount' ? subjectNs.trim() : undefined
		};
		const validationMsg = validateRBACExplorerParams(params, loc);
		if (validationMsg) {
			formError = validationMsg;
			return;
		}
		if (!clusterId) return;
		const myGen = reqGen;
		const ac = new AbortController();
		controller = ac;
		loading = true;
		try {
			const next = await getRBACExplorer(clusterId, params, ac.signal);
			if (ac.signal.aborted || myGen !== reqGen) return;
			snapshot = next;
		} catch (e) {
			if (ac.signal.aborted || myGen !== reqGen) return;
			rawError = e;
		} finally {
			if (controller === ac && myGen === reqGen) {
				controller = null;
				loading = false;
			}
		}
	}

	function formatAsOf(ms: number, locale: AppLocale): string {
		const d = new Date(ms);
		return Number.isNaN(d.getTime())
			? '—'
			: d.toLocaleTimeString(locale === 'en' ? 'en-US' : 'ru-RU');
	}

	function resetFilters() {
		filterQuery = '';
		scopeFilter = 'all';
		wildcardsOnly = false;
		subresourcesOnly = false;
		unresolvedOnly = false;
	}

	$effect(() => {
		const cId = clusterId;
		if (cId !== initializedCluster) {
			initializedCluster = cId;
			abortFetch();
			snapshot = null;
			rawError = null;
			formError = '';
			const defNs = untrack(() => defaultNamespace.trim());
			if (isValidAccessNamespace(defNs)) {
				targetNs = defNs;
			}
		}
	});

	$effect(() => {
		const ns = defaultNamespace.trim();
		if (isValidAccessNamespace(ns) && !untrack(() => targetNs.trim())) {
			targetNs = ns;
		}
	});

	$effect(() => {
		const p = prefill;
		if (!p || p === lastPrefillRef) return;
		lastPrefillRef = p;
		if (p.namespace !== undefined) targetNs = p.namespace;
		if (p.kind !== undefined) subjectKind = p.kind;
		if (p.name !== undefined) subjectName = p.name;
		if (p.subjectNamespace !== undefined) subjectNs = p.subjectNamespace;
		if (p.autoRun) {
			untrack(() => void runQuery());
		}
	});

	onDestroy(() => {
		abortFetch();
	});
</script>

<section
	class="rbx-root"
	aria-label={tr(loc, 'Правила RBAC для субъекта', 'RBAC subject explorer')}
>
	<div class="rbx-disclaimer-box" role="note">
		<ShieldAlert size={14} class="rbx-disclaimer-icon" aria-hidden="true" />
		<span>
			{tr(
				loc,
				'Здесь показаны правила из привязок RBAC. Фактический доступ может отличаться. Членство во внешних группах не проверяется.',
				'These rules come from RBAC bindings. Actual access may differ. External group membership is not checked.'
			)}
		</span>
	</div>

	<form
		class="rbx-form"
		onsubmit={(e) => {
			e.preventDefault();
			void runQuery();
		}}
	>
		<label class="rbx-field">
			<span class="rbx-label">{tr(loc, 'Целевой namespace', 'Target namespace')}</span>
			<input
				type="text"
				name="rbacNamespace"
				class="input mono rbx-input-sm"
				list="rbx-ns-suggestions"
				autocomplete="off"
				spellcheck="false"
				placeholder="apps"
				bind:value={targetNs}
				oninput={() => (formError = '')}
			/>
		</label>

		<datalist id="rbx-ns-suggestions">
			{#each nsSuggestions as ns (ns)}
				<option value={ns}></option>
			{/each}
		</datalist>

		<label class="rbx-field">
			<span class="rbx-label">{tr(loc, 'Тип субъекта', 'Subject kind')}</span>
			<select
				name="rbacKind"
				class="input rbx-select"
				bind:value={subjectKind}
				onchange={() => {
					formError = '';
					if (subjectKind !== 'ServiceAccount') subjectNs = '';
				}}
			>
				<option value="ServiceAccount">ServiceAccount</option>
				<option value="User">User</option>
				<option value="Group">Group</option>
			</select>
		</label>

		<label class="rbx-field rbx-field-grow">
			<span class="rbx-label">{tr(loc, 'Точное имя субъекта', 'Exact subject name')}</span>
			<input
				type="text"
				name="rbacName"
				class="input mono rbx-input-wide"
				autocomplete="off"
				spellcheck="false"
				placeholder={subjectKind === 'ServiceAccount'
					? 'deployer-sa'
					: subjectKind === 'User'
						? 'alice@example.com'
						: 'platform-team'}
				bind:value={subjectName}
				oninput={() => (formError = '')}
			/>
		</label>

		{#if subjectKind === 'ServiceAccount'}
			<label class="rbx-field">
				<span class="rbx-label">
					{tr(loc, 'Namespace SA', 'SA namespace')}
				</span>
				<input
					type="text"
					name="rbacSubjectNamespace"
					class="input mono rbx-input-sm"
					list="rbx-ns-suggestions"
					autocomplete="off"
					spellcheck="false"
					placeholder={targetNs.trim() || 'ops'}
					bind:value={subjectNs}
					oninput={() => (formError = '')}
				/>
			</label>
		{/if}

		<div class="rbx-submit-wrap">
			<button type="submit" class="btn btn-primary rbx-submit" disabled={loading}>
				<RefreshCw size={13} class={loading ? 'spinning' : ''} aria-hidden="true" />
				<span>{tr(loc, 'Найти правила', 'Find rules')}</span>
			</button>
		</div>
	</form>

	{#if formError}
		<p class="rbx-error-text" role="alert">{formError}</p>
	{/if}

	{#if errorMessage}
		<div class="alert alert-danger rbx-alert" role="alert">
			<AlertTriangle size={14} aria-hidden="true" />
			<span>{errorMessage}</span>
		</div>
	{/if}

	{#if loading && !snapshot}
		<div class="rbx-state" role="status">
			{tr(loc, 'Поиск правил RBAC…', 'Finding RBAC rules…')}
		</div>
	{:else if snapshot}
		<div class="rbx-summary">
			<div class="rbx-subject-line">
				<span class="rbx-muted">{tr(loc, 'Субъект:', 'Subject:')}</span>
				<strong class="mono">
					{snapshot.subject.kind}/{snapshot.subject.namespace
						? `${snapshot.subject.namespace}/`
						: ''}{snapshot.subject.name}
				</strong>
				<span class="rbx-sep" aria-hidden="true">·</span>
				<span class="rbx-muted">
					{tr(loc, 'Цель:', 'Target:')} <span class="mono">{snapshot.namespace}</span>
				</span>
				<span class="rbx-sep" aria-hidden="true">·</span>
				<span class="rbx-muted tabular-num">{formatAsOf(snapshot.asOf, loc)}</span>
				{#if snapshot.hasWildcard}
					<span class="rbx-badge rbx-badge-warn">
						{tr(loc, 'есть wildcard (*)', 'has wildcard (*)')}
					</span>
				{/if}
				{#if snapshot.truncated}
					<span class="rbx-badge rbx-badge-warn">
						{tr(loc, 'усечено', 'truncated')}
					</span>
				{/if}
			</div>

			{#if snapshot.subject.alias}
				<div class="rbx-meta-line">
					<span class="rbx-muted">{tr(loc, 'Алиас SA:', 'SA alias:')}</span>
					<span class="mono">
						{snapshot.subject.alias.kind}/{snapshot.subject.alias.namespace}/{snapshot.subject.alias
							.name}
					</span>
				</div>
			{/if}

			{#if snapshot.subject.builtinGroups.length > 0}
				<div class="rbx-meta-line">
					<span class="rbx-muted">
						{tr(loc, 'Встроенные группы SA:', 'Built-in SA groups:')}
					</span>
					<span class="mono rbx-wrap">{snapshot.subject.builtinGroups.join(', ')}</span>
				</div>
			{/if}

			<div class="rbx-sources" role="list" aria-label={tr(loc, 'Источники RBAC', 'RBAC sources')}>
				{#each sourceKeys as key (key)}
					{@const st = snapshot.sources[key]}
					<span
						role="listitem"
						class="rbx-source-pill"
						class:rbx-source-warn={st === 'forbidden' || st === 'unavailable' || st === 'limit'}
						class:rbx-source-skip={st === 'skipped'}
					>
						{rbacSourceLabel(key)}: {rbacSourceStatusText(st, loc)}
					</span>
				{/each}
			</div>
		</div>

		{#if hasUncertainty}
			<div class="alert alert-warning rbx-alert" role="status">
				<AlertTriangle size={14} aria-hidden="true" />
				<div class="rbx-warn-list">
					{#each snapshot.disclaimers.filter((d) => d === 'partial-sources' || d === 'truncated' || d === 'missing-role' || d === 'skipped-role-refs' || d === 'cross-namespace-subject' || d === 'user-sa-alias') as code (code)}
						<div>{rbacDisclaimerText(code, loc)}</div>
					{/each}
				</div>
			</div>
		{/if}

		<div class="rbx-filters">
			<label class="rbx-search">
				<Search size={13} aria-hidden="true" />
				<input
					type="search"
					name="rbacFilter"
					class="input rbx-search-input"
					placeholder={tr(
						loc,
						'Фильтр: binding, role, verb, resource, URL…',
						'Filter: binding, role, verb, resource, URL…'
					)}
					bind:value={filterQuery}
				/>
			</label>

			<label class="rbx-inline-label">
				<span>{tr(loc, 'Область', 'Scope')}</span>
				<select name="rbacScopeFilter" class="input rbx-select-sm" bind:value={scopeFilter}>
					<option value="all">{tr(loc, 'Все', 'All')}</option>
					<option value="namespace">namespace</option>
					<option value="cluster">cluster</option>
				</select>
			</label>

			<label class="rbx-check">
				<input type="checkbox" bind:checked={wildcardsOnly} />
				<span>{tr(loc, 'Wildcard', 'Wildcard')}</span>
			</label>
			<label class="rbx-check">
				<input type="checkbox" bind:checked={subresourcesOnly} />
				<span>{tr(loc, 'Subresources', 'Subresources')}</span>
			</label>
			<label class="rbx-check">
				<input type="checkbox" bind:checked={unresolvedOnly} />
				<span>{tr(loc, 'Неразрешённые', 'Unresolved')}</span>
			</label>

			<span class="rbx-count tabular-num">
				{visibleBindings.length} / {snapshot.bindings.length}
			</span>
		</div>

		{#if visibleBindings.length === 0}
			<div class="rbx-state" role="status">
				{#if snapshot.bindings.length === 0}
					{hasUncertainty
						? tr(
								loc,
								'В доступных источниках привязки не найдены (данные неполны — это не означает отсутствие прав).',
								'No bindings found in readable sources (data is incomplete — this does not mean access is denied).'
							)
						: tr(
								loc,
								'Совпадающих привязок RBAC для этого точного субъекта в выбранном namespace и кластере не найдено (с учётом встроенных групп SA).',
								'No matching RBAC bindings found for this exact subject in the selected namespace and cluster (including built-in SA groups).'
							)}
				{:else}
					<span>{tr(loc, 'Нет совпадений по фильтру.', 'No bindings match the current filter.')}</span>
					<button type="button" class="rbx-link-btn" onclick={resetFilters}>
						{tr(loc, 'Сбросить фильтр', 'Reset filter')}
					</button>
				{/if}
			</div>
		{:else}
			<div class="rbx-bindings">
				{#each visibleBindings as b (`${b.kind}:${b.name}`)}
					<article class="rbx-binding">
						<header class="rbx-binding-head">
							<span class="mono rbx-binding-name">{b.kind}/{b.name}</span>
							<span class="rbx-badge" class:rbx-badge-cluster={b.scope === 'cluster'}>
								{b.scope === 'cluster'
									? tr(loc, 'cluster-wide', 'cluster-wide')
									: `ns: ${b.namespace || snapshot.namespace}`}
							</span>
							<span class="rbx-muted" aria-hidden="true">→</span>
							<span class="mono rbx-role-ref">{b.roleKind}/{b.roleName}</span>
							{#if b.hasWildcard}
								<span class="rbx-badge rbx-badge-warn">wildcard *</span>
							{/if}
							{#if !b.resolved}
								<span class="rbx-badge rbx-badge-warn">
									{rbacResolutionLabel(b.resolutionStatus, loc)}
								</span>
							{/if}
						</header>

						<div class="rbx-matched-row">
							<span class="rbx-muted">{tr(loc, 'Совпадение:', 'Matched via:')}</span>
							{#each b.matchedVia as m (`${m.reason}:${m.kind}:${m.namespace || ''}:${m.name}`)}
								<span class="rbx-match-chip mono">
									{rbacMatchReasonLabel(m.reason, loc)}: {m.kind}/{m.namespace
										? `${m.namespace}/`
										: ''}{m.name}
								</span>
							{/each}
						</div>

						{#if b.ignoredNonResourceRules && b.ignoredNonResourceRules > 0}
							<div class="rbx-note-warn">
								{tr(
									loc,
									`RoleBinding не распространяется на nonResourceURLs (пропущено правил: ${b.ignoredNonResourceRules}).`,
									`RoleBinding does not grant nonResourceURLs (${b.ignoredNonResourceRules} rule(s) ignored).`
								)}
							</div>
						{/if}

						{#if !b.resolved}
							<div class="rbx-note-warn">
								{tr(
									loc,
									`Объявленные правила неизвестны: ${rbacResolutionLabel(b.resolutionStatus, loc)}.`,
									`Declared rules unknown: ${rbacResolutionLabel(b.resolutionStatus, loc)}.`
								)}
							</div>
						{:else if b.rules.length === 0}
							<div class="rbx-muted rbx-note-sm">
								{tr(loc, 'В роли нет объявленных правил.', 'No declared rules in this role.')}
							</div>
						{:else}
							<div class="rbx-table-wrap">
								<table class="res-table rbx-table">
									<thead>
										<tr>
											<th>Verbs</th>
											<th>API groups</th>
											<th>Resources / Subresources</th>
											<th>Resource names</th>
											<th>Non-resource URLs</th>
										</tr>
									</thead>
									<tbody>
										{#each b.rules as r, rIdx (rIdx)}
											<tr class:rbx-rule-wildcard={r.hasWildcard}>
												<td class="mono rbx-wrap">
													{rbacFormatRuleValues(r.verbs)}
													{#if r.hasWildcard}
														<span class="rbx-inline-star" title={tr(loc, 'Содержит wildcard', 'Contains wildcard')}>
															*
														</span>
													{/if}
												</td>
												<td class="mono rbx-wrap">{rbacFormatApiGroups(r.apiGroups)}</td>
												<td class="mono rbx-wrap">
													{rbacFormatRuleValues(r.resources)}
													{#if r.subresources.length > 0}
														<div class="rbx-subres">
															{tr(loc, 'subresources:', 'subresources:')} {r.subresources.join(', ')}
														</div>
													{/if}
												</td>
												<td class="mono rbx-wrap">{rbacFormatRuleValues(r.resourceNames)}</td>
												<td class="mono rbx-wrap">{rbacFormatRuleValues(r.nonResourceURLs)}</td>
											</tr>
										{/each}
									</tbody>
								</table>
							</div>
						{/if}
					</article>
				{/each}
			</div>
		{/if}

		<footer class="rbx-disclaimers">
			{#each snapshot.disclaimers.filter((d) => d === 'local-projection' || d === 'no-access-review' || d === 'no-impersonation' || d === 'no-arbitrary-groups' || d === 'api-server-aggregation') as code (code)}
				<div>{rbacDisclaimerText(code, loc)}</div>
			{/each}
		</footer>
	{:else}
		<div class="rbx-state">
			{tr(
				loc,
				'Выберите тип субъекта, укажите точное имя и целевой namespace. Для ServiceAccount из другого namespace укажите его отдельно.',
				'Choose a subject type and enter its exact name and target namespace. For a ServiceAccount in another namespace, enter its namespace separately.'
			)}
		</div>
	{/if}
</section>

<style>
	.rbx-root {
		display: flex;
		flex-direction: column;
		gap: 10px;
		min-width: 0;
		color: var(--text);
	}

	.rbx-disclaimer-box {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		padding: 7px 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius-xs);
		background: var(--bg-panel);
		color: var(--text-muted);
		font-size: 12px;
		line-height: 1.4;
	}

	.rbx-disclaimer-box :global(.rbx-disclaimer-icon) {
		color: var(--status-warn);
		flex-shrink: 0;
		margin-top: 2px;
	}

	.rbx-form {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		gap: 8px;
	}

	.rbx-field {
		display: flex;
		flex-direction: column;
		gap: 3px;
		min-width: 0;
	}

	.rbx-field-grow {
		flex: 1 1 220px;
	}

	.rbx-label {
		font-size: 11px;
		color: var(--text-muted);
	}

	.rbx-input-sm {
		width: 148px;
		height: 28px;
		font-size: 12px;
	}

	.rbx-input-wide {
		width: 100%;
		min-width: 180px;
		height: 28px;
		font-size: 12px;
	}

	.rbx-select {
		height: 28px;
		font-size: 12px;
		min-width: 132px;
	}

	.rbx-select-sm {
		height: 26px;
		font-size: 12px;
	}

	.rbx-submit-wrap {
		display: flex;
		align-items: flex-end;
	}

	.rbx-submit {
		height: 28px;
		display: inline-flex;
		align-items: center;
		gap: 5px;
		font-size: 12px;
		padding: 0 10px;
	}

	.rbx-error-text {
		margin: 0;
		font-size: 12px;
		color: var(--status-error);
	}

	.rbx-alert {
		display: flex;
		align-items: flex-start;
		gap: 8px;
		margin: 0;
		font-size: 12px;
	}

	.rbx-warn-list {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}

	.rbx-state {
		padding: 12px 0;
		border-top: 1px solid var(--border-subtle);
		color: var(--text-muted);
		font-size: 12px;
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 8px;
	}

	.rbx-summary {
		display: flex;
		flex-direction: column;
		gap: 5px;
		padding-top: 8px;
		border-top: 1px solid var(--border-subtle);
		font-size: 12px;
	}

	.rbx-subject-line,
	.rbx-meta-line,
	.rbx-sources,
	.rbx-filters,
	.rbx-binding-head,
	.rbx-matched-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
	}

	.rbx-muted {
		color: var(--text-muted);
		font-size: 11.5px;
	}

	.rbx-sep {
		color: var(--text-dim);
	}

	.rbx-source-pill,
	.rbx-badge,
	.rbx-match-chip {
		display: inline-flex;
		align-items: center;
		padding: 1px 6px;
		border-radius: var(--radius-xs);
		border: 1px solid var(--border);
		font-size: 11px;
		color: var(--text-muted);
	}

	.rbx-source-warn,
	.rbx-badge-warn {
		border-color: var(--status-warn);
		color: var(--status-warn);
	}

	.rbx-source-skip {
		color: var(--text-dim);
	}

	.rbx-badge-cluster {
		border-color: var(--accent);
		color: var(--text-bright);
	}

	.rbx-search {
		position: relative;
		display: inline-flex;
		align-items: center;
		color: var(--text-dim);
		flex: 1 1 200px;
		max-width: 320px;
	}

	.rbx-search :global(svg) {
		position: absolute;
		left: 7px;
		pointer-events: none;
	}

	.rbx-search-input {
		height: 26px;
		padding-left: 24px;
		width: 100%;
		font-size: 12px;
	}

	.rbx-inline-label,
	.rbx-check {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		font-size: 12px;
		color: var(--text-muted);
	}

	.rbx-count {
		margin-left: auto;
		font-size: 11.5px;
		color: var(--text-dim);
	}

	.rbx-link-btn {
		border: 0;
		padding: 0;
		background: transparent;
		color: var(--link);
		font-size: 12px;
		cursor: pointer;
	}

	.rbx-link-btn:hover {
		text-decoration: underline;
	}

	.rbx-link-btn:focus-visible,
	.rbx-submit:focus-visible,
	.rbx-check input:focus-visible,
	.rbx-select:focus-visible,
	.rbx-select-sm:focus-visible {
		outline: 2px solid var(--focus-color);
		outline-offset: 1px;
	}

	.rbx-bindings {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.rbx-binding {
		display: flex;
		flex-direction: column;
		gap: 5px;
		padding-bottom: 10px;
		border-bottom: 1px solid var(--border-subtle);
	}

	.rbx-binding-name,
	.rbx-role-ref {
		font-size: 12px;
		color: var(--text-bright);
		overflow-wrap: anywhere;
	}

	.rbx-note-warn {
		font-size: 11.5px;
		color: var(--status-warn);
	}

	.rbx-note-sm {
		font-size: 11.5px;
	}

	.rbx-table-wrap {
		overflow-x: auto;
	}

	.rbx-table th,
	.rbx-table td {
		padding: 4px 8px 4px 0;
		font-size: 11.5px;
		vertical-align: top;
	}

	.rbx-table th {
		position: static;
		background: transparent;
		border-bottom: 1px solid var(--border);
	}

	.rbx-rule-wildcard td:first-child {
		color: var(--status-warn);
	}

	.rbx-inline-star {
		margin-left: 4px;
		color: var(--status-warn);
		font-weight: 700;
	}

	.rbx-subres {
		margin-top: 2px;
		font-size: 10.5px;
		color: var(--text-dim);
	}

	.rbx-wrap {
		overflow-wrap: anywhere;
		white-space: normal;
	}

	.rbx-disclaimers {
		display: flex;
		flex-direction: column;
		gap: 2px;
		padding-top: 4px;
		font-size: 11px;
		color: var(--text-dim);
		line-height: 1.4;
	}
</style>
