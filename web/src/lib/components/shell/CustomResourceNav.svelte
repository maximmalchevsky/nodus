<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { page } from '$app/state';
	import { BookOpen, ChevronDown, FileCode, RefreshCw, Star } from '@lucide/svelte';
	import { catalogPath, genericPath, getAllGeneric, getDiscovery, targetKey } from '../../api/discovery';
	import { clusterNavStore, toggleFavoriteItem } from '../../stores/navigation';
	import { localeStore, tr } from '../../i18n';
	import { CRD_TARGET, buildCustomResourceHref, definitionsMatchFilter, filterCustomResourceGroups, isApiPathActive, isForbiddenError, matchCustomResourceGroups, type CustomResourceGroup, type CustomResourceLoadStatus } from './customResourceNav';

	interface Props { clusterId: string; filter: string; currentNs?: string | null; hasStandardMatches?: boolean; onCloseMobile?: () => void; onMatchChange?: (active: boolean) => void; }
	let { clusterId, filter, currentNs = null, hasStandardMatches = false, onCloseMobile, onMatchChange }: Props = $props();
	let loc = $derived($localeStore);
	let pathname = $derived(page.url.pathname);
	let sectionOpen = $state(untrack(() => isApiPathActive(pathname, genericPath(clusterId, CRD_TARGET))));
	function activeResource(d: CustomResourceGroup['items'][number]['resource']) {
		return isApiPathActive(pathname, genericPath(clusterId, { ...d, version: page.params.version || d.version }));
	}
	let openGroups = $state<Record<string, boolean>>({});
	let status = $state<CustomResourceLoadStatus>('idle');
	let loading = $state(false);
	let partial = $state(false);
	let errorScope = $state<'disc' | 'crd' | ''>('');
	let errorDetail = $state('');
	let groups = $state<CustomResourceGroup[]>([]);
	let trackedClusterId = '', loadedForCluster = '', generation = 0, lastNotified = false;
	let controller: AbortController | undefined;

	let definitionsHref = $derived(genericPath(clusterId, CRD_TARGET));
	let apiCatalogHref = $derived(catalogPath(clusterId));
	let defMatches = $derived(definitionsMatchFilter(filter));
	let visibleGroups = $derived(filterCustomResourceGroups(groups, filter));
	let totalCount = $derived(groups.reduce((sum, g) => sum + g.items.length, 0));
	let showBody = $derived(sectionOpen || Boolean(filter));
	let showFallback = $derived(status === 'forbidden' || status === 'error' || (partial && (sectionOpen || !hasStandardMatches)));
	let showSection = $derived(!filter || defMatches || visibleGroups.length > 0 || loading || (showFallback && !hasStandardMatches));
	let filterActive = $derived(Boolean(filter) && showSection);
	let favoriteIds = $derived(new Set(($clusterNavStore[clusterId]?.favorites ?? []).map((item) => item.id)));
	let noticeText = $derived(
		status === 'forbidden'
			? errorScope === 'disc' ? tr(loc, 'Нет прав (403) на discovery API.', 'Forbidden (403) for API discovery.') : tr(loc, 'Нет прав (403) на список CRD.', 'Forbidden (403) to list CRDs.')
			: errorDetail || tr(loc, 'Не удалось загрузить CRD.', 'Failed to load CRDs.')
	);

	function resetState() {
		generation++; controller?.abort(); controller = undefined;
		loadedForCluster = ''; status = 'idle'; loading = false; partial = false;
		errorScope = ''; errorDetail = ''; groups = []; openGroups = {};
	}

	async function load(id: string, refresh: boolean) {
		if (!id) return;
		const g = ++generation;
		controller?.abort(); controller = new AbortController();
		const signal = controller.signal;
		loadedForCluster = id; loading = true; errorScope = ''; errorDetail = '';
		if (status === 'idle') status = 'loading';
		const [discRes, crdRes] = await Promise.allSettled([getDiscovery(id, signal, refresh), getAllGeneric(id, CRD_TARGET, '_cluster', signal)]);
		if (g !== generation || signal.aborted) return;
		loading = false;
		if (discRes.status === 'rejected' || crdRes.status === 'rejected') {
			const failed = discRes.status === 'rejected' ? discRes.reason : crdRes.status === 'rejected' ? crdRes.reason : null;
			groups = []; partial = discRes.status === 'fulfilled' && Boolean(discRes.value.partial);
			errorScope = discRes.status === 'rejected' ? 'disc' : 'crd';
			status = isForbiddenError(failed) ? 'forbidden' : 'error';
			errorDetail = failed?.message || '';
			return;
		}
		const matched = matchCustomResourceGroups(discRes.value, crdRes.value.rows);
		groups = matched.groups; partial = matched.partial; status = 'ready';
	}

	const toggleFav = (id: string, label: string, href: string, iconKey: string, sublabel?: string) => {
		if (clusterId) toggleFavoriteItem(clusterId, { id, kind: 'utility', label, sublabel, iconKey, href });
	};

	$effect(() => {
		const id = clusterId;
		const needLoad = Boolean(id && (sectionOpen || filter));
		untrack(() => {
			if (id !== trackedClusterId) { trackedClusterId = id; resetState(); }
			if (needLoad && loadedForCluster !== id && !loading) void load(id, false);
		});
	});
	$effect(() => {
		const active = filterActive;
		if (active !== lastNotified) { lastNotified = active; onMatchChange?.(active); }
	});
	onDestroy(() => { generation++; controller?.abort(); if (lastNotified) onMatchChange?.(false); });
</script>

{#if showSection}
	<div class="nav-group cr-section" class:collapsed={!showBody}>
		<div class="nav-group-header-row cr-header-row">
			<button type="button" class="nav-group-header cr-header-btn" aria-expanded={showBody} aria-controls="cr-nav-body" onclick={() => (sectionOpen = !sectionOpen)}>
				<ChevronDown size={13} class="nav-group-arrow" aria-hidden="true" />
				<span class="nav-group-title">{tr(loc, 'Ресурсы CRD', 'Custom Resources')}</span>
			</button>
			{#if showBody}
				<div class="cr-header-meta">
					{#if status === 'ready' && totalCount > 0}<span class="nav-group-count" aria-hidden="true">{totalCount}</span>{/if}
					<button type="button" class="cr-refresh-btn" disabled={loading} aria-label={tr(loc, 'Обновить пользовательские ресурсы', 'Refresh custom resources')} title={tr(loc, 'Обновить пользовательские ресурсы', 'Refresh custom resources')} onclick={() => void load(clusterId, true)}>
						<RefreshCw size={12} class={loading ? 'spinning' : ''} aria-hidden="true" />
					</button>
				</div>
			{/if}
		</div>
		<div class="nav-group-items" id="cr-nav-body">
			{#if !filter || defMatches}
				{@const defActive = isApiPathActive(pathname, definitionsHref)}
				{@const defFav = favoriteIds.has('utility:crd-definitions')}
				{@const defLabel = tr(loc, 'Определения (CRD)', 'Definitions (CRD)')}
				<div class="nav-row">
					<a href={definitionsHref} class="nav-btn cr-btn" class:active={defActive} aria-current={defActive ? 'page' : undefined} title={defLabel} onclick={onCloseMobile}>
						<span class="nav-item-left"><BookOpen size={15} class="nav-icon" aria-hidden="true" /><span class="nav-label">{defLabel}</span></span>
					</a>
					<button type="button" class="nav-fav-btn cr-fav-btn" class:active={defFav} aria-label={defFav ? tr(loc, 'Убрать из избранного', 'Remove from favorites') : tr(loc, 'В избранное', 'Add to favorites')} onclick={() => toggleFav('utility:crd-definitions', defLabel, definitionsHref, 'api')}><Star size={12} fill={defFav ? 'currentColor' : 'none'} aria-hidden="true" /></button>
				</div>
			{/if}
			{#if loading && groups.length === 0}
				<p class="cr-status" role="status">{tr(loc, 'Загрузка CRD…', 'Loading CRDs…')}</p>
			{:else if (status === 'forbidden' || status === 'error') && (sectionOpen || !hasStandardMatches)}
				<p class="cr-status" role="status">{noticeText} <a class="cr-fallback-link" href={apiCatalogHref} onclick={onCloseMobile}>{tr(loc, 'Каталог API', 'API Catalog')}</a></p>
			{:else if status === 'ready' && partial && (sectionOpen || !hasStandardMatches)}
				<p class="cr-status" role="status">{tr(loc, 'Часть API недоступна.', 'Partial discovery.')} <a class="cr-fallback-link" href={apiCatalogHref} onclick={onCloseMobile}>{tr(loc, 'Каталог API', 'API Catalog')}</a></p>
			{:else if status === 'ready' && !partial && groups.length === 0 && sectionOpen && !filter}
				<p class="cr-status" role="status">{tr(loc, 'CRD не найдены', 'No custom resources installed')}</p>
			{/if}
			{#each visibleGroups as group (group.group)}
				{@const groupHasActive = group.items.some(({ resource: d }) => activeResource(d))}
				{@const isGroupOpen = Boolean(filter) || (openGroups[group.group] ?? groupHasActive)}
				<div class="nav-group cr-subgroup" class:collapsed={!isGroupOpen}>
					<button type="button" class="nav-group-header cr-subgroup-btn" class:has-active={groupHasActive && !isGroupOpen} aria-expanded={isGroupOpen} onclick={() => (openGroups[group.group] = !isGroupOpen)}>
						<span class="cr-subgroup-left"><ChevronDown size={12} class="nav-group-arrow" aria-hidden="true" /><span class="nav-group-title cr-group-name" title={group.group}>{group.group}</span></span>
						<span class="nav-group-count" aria-hidden="true">{group.items.length}</span>
					</button>
					<div class="nav-group-items cr-group-items">
						{#each group.items as item (targetKey(item.resource))}
							{@const d = item.resource}
							{@const baseHref = genericPath(clusterId, d)}
							{@const isActive = activeResource(d)}
							{@const favId = `crd:${d.group}/${d.version}/${d.resource}`}
							{@const isFav = favoriteIds.has(favId)}
							<div class="nav-row">
								<a href={buildCustomResourceHref(clusterId, d, currentNs)} class="nav-btn cr-btn cr-item-btn" class:active={isActive} aria-current={isActive ? 'page' : undefined} title={`${d.kind} (${d.group}/${d.version})`} onclick={onCloseMobile}>
									<span class="nav-item-left"><FileCode size={14} class="nav-icon" aria-hidden="true" /><span class="nav-item-text"><span class="nav-label">{d.kind}</span>{#if item.showVersion}<span class="nav-sublabel">{d.version}</span>{/if}</span></span>
								</a>
								<button type="button" class="nav-fav-btn cr-fav-btn" class:active={isFav} aria-label={isFav ? tr(loc, `Убрать ${d.kind} из избранного`, `Remove ${d.kind} from favorites`) : tr(loc, `Добавить ${d.kind} в избранное`, `Add ${d.kind} to favorites`)} onclick={() => toggleFav(favId, d.kind, baseHref, 'crd', item.showVersion ? `${d.group}/${d.version}` : d.group)}><Star size={12} fill={isFav ? 'currentColor' : 'none'} aria-hidden="true" /></button>
							</div>
						{/each}
					</div>
				</div>
			{/each}
		</div>
	</div>
{/if}

<style>
	.cr-section { padding: 4px 0 6px; margin-bottom: 2px; border-bottom: 1px solid var(--border-subtle); }
	.cr-header-row { gap: 4px; padding-right: 4px; }
	.cr-header-btn { justify-content: flex-start; gap: 6px; padding: 4px 6px 3px 8px; font-size: 11.5px; font-weight: 600; letter-spacing: 0.01em; line-height: 1.25; color: var(--text-muted); border-radius: var(--radius-sm); flex: 1; min-width: 0; }
	.cr-header-meta { display: inline-flex; align-items: center; gap: 2px; flex-shrink: 0; }
	.cr-refresh-btn { width: 22px; height: 22px; display: inline-flex; align-items: center; justify-content: center; border-radius: var(--radius-xs); color: var(--text-dim); cursor: pointer; flex-shrink: 0; }
	.cr-refresh-btn:hover:not(:disabled) { background: var(--bg-hover); color: var(--text-bright); }
	.cr-refresh-btn:disabled { opacity: 0.6; cursor: default; }
	.cr-refresh-btn:focus-visible, .cr-fav-btn:focus-visible { outline: 2px solid var(--focus-color); outline-offset: -2px; }
	.cr-btn { height: 30px; padding: 0 28px 0 8px; border-radius: var(--radius-sm); font-size: 12.5px; line-height: 1.3; }
	.cr-btn.active { background: var(--badge-info-bg); color: var(--text-bright); font-weight: 500; }
	.cr-btn.active::before { content: ''; position: absolute; left: 0; top: 5px; bottom: 5px; width: 2px; border-radius: 1px; background: var(--accent); }
	.cr-fav-btn { position: absolute; right: 4px; top: 50%; transform: translateY(-50%); width: 22px; height: 22px; border-radius: var(--radius-xs); }
	.cr-subgroup { padding-top: 2px; }
	.cr-subgroup-btn { padding: 4px 6px 4px 12px; gap: 6px; font-size: 11.5px; font-weight: 500; color: var(--text-muted); border-radius: var(--radius-sm); }
	.cr-subgroup-btn.has-active { color: var(--text-bright); }
	.cr-subgroup-left { display: inline-flex; align-items: center; gap: 5px; min-width: 0; flex: 1; }
	.cr-group-name { font-family: var(--font-mono); font-size: 11px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
	.cr-group-items { margin-left: 17px; padding-left: 4px; border-left: 1px solid var(--border-subtle); }
	.cr-item-btn { height: 28px; font-size: 12px; padding-left: 6px; }
	.cr-status { margin: 2px 8px 4px 12px; font-size: 11.5px; line-height: 1.35; color: var(--text-dim); overflow-wrap: anywhere; }
	.cr-fallback-link { color: var(--link); text-decoration: none; }
	.cr-fallback-link:hover { text-decoration: underline; }
	.nav-group-count { font-family: var(--font-mono); font-size: 11px; line-height: 1; font-variant-numeric: tabular-nums; color: var(--text-dim); padding: 0 3px; flex-shrink: 0; }
	@media (max-width: 768px) {
		.cr-btn, .cr-item-btn { height: 38px; min-height: 40px; padding-right: 34px; font-size: 13.5px; }
		.cr-header-btn, .cr-subgroup-btn { min-height: 36px; }
		.cr-fav-btn, .cr-refresh-btn { width: 28px; height: 28px; min-height: 28px; }
	}
</style>
