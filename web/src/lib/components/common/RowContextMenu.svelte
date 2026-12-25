<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import type { RawResource, ResourceKind } from '../../api/types';
	import { getActionLabel, type ActionKind } from '../../api/resourceActions';
	import { localeStore, t, tr } from '../../i18n';
	import {
		Activity,
		ArrowRightLeft,
		Copy,
		ExternalLink,
		FileCode2,
		GitBranch,
		PanelBottomOpen,
		Pin,
		Play,
		Star,
		Terminal
	} from '@lucide/svelte';

	interface Anchor {
		x: number;
		y: number;
		triggerEl?: HTMLElement;
	}

	interface Props {
		item: RawResource;
		kind: ResourceKind;
		anchor: Anchor;
		isFavorite?: boolean;
		canPortForward?: boolean;
		writeActions?: Exclude<ActionKind, 'create'>[];
		onRunJob?: () => void;
		onOpenTab: (
			tab: 'overview' | 'events' | 'yaml' | 'rollout' | 'logs',
			opts?: { inBottomDock?: boolean; newTab?: boolean }
		) => void;
		onToggleFavorite?: () => void;
		onPortForward?: () => void;
		onWriteAction?: (action: Exclude<ActionKind, 'create'>) => void;
		onClose: (restoreFocus?: boolean) => void;
	}

	let {
		item,
		kind,
		anchor,
		isFavorite = false,
		canPortForward = false,
		writeActions = [],
		onRunJob,
		onOpenTab,
		onToggleFavorite,
		onPortForward,
		onWriteAction,
		onClose
	}: Props = $props();

	let menuElem = $state<HTMLDivElement | null>(null);
	let left = $state(0);
	let loc = $derived($localeStore);
	let top = $state(0);

	$effect(() => {
		left = anchor.x;
		top = anchor.y;
		void tick().then(() => {
			if (!menuElem || typeof window === 'undefined') return;
			const rect = menuElem.getBoundingClientRect();
			const pad = 8;
			const clampedX = Math.max(pad, Math.min(anchor.x, window.innerWidth - rect.width - pad));
			const clampedY = Math.max(pad, Math.min(anchor.y, window.innerHeight - rect.height - pad));
			left = clampedX;
			top = clampedY;
		});
	});

	function getMenuItems(): HTMLButtonElement[] {
		if (!menuElem) return [];
		return Array.from(menuElem.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'));
	}

	function handleMenuKeydown(e: KeyboardEvent) {
		const buttons = getMenuItems();
		if (e.key === 'Escape') {
			e.preventDefault();
			e.stopPropagation();
			onClose(true);
			return;
		}
		if (!buttons.length) return;
		const idx = buttons.indexOf(document.activeElement as HTMLButtonElement);
		if (e.key === 'ArrowDown') {
			e.preventDefault();
			buttons[(idx + 1) % buttons.length]?.focus();
		} else if (e.key === 'ArrowUp') {
			e.preventDefault();
			buttons[(idx - 1 + buttons.length) % buttons.length]?.focus();
		} else if (e.key === 'Home') {
			e.preventDefault();
			buttons[0]?.focus();
		} else if (e.key === 'End') {
			e.preventDefault();
			buttons[buttons.length - 1]?.focus();
		}
	}

	async function copyText(text: string) {
		try {
			await navigator.clipboard?.writeText(text);
		} catch {
			// Ignore unavailable clipboard
		}
		onClose(true);
	}

	function choose(fn: () => void, restoreFocus = false) {
		fn();
		onClose(restoreFocus);
	}

	onMount(() => {
		void tick().then(() => {
			getMenuItems()[0]?.focus();
		});

		function onPointerDown(e: PointerEvent) {
			const target = e.target as Node | null;
			if (menuElem && target && !menuElem.contains(target)) {
				onClose(false);
			}
		}
		function onWindowBlur() {
			onClose(false);
		}
		window.addEventListener('pointerdown', onPointerDown, true);
		window.addEventListener('blur', onWindowBlur);
		return () => {
			window.removeEventListener('pointerdown', onPointerDown, true);
			window.removeEventListener('blur', onWindowBlur);
		};
	});

	onDestroy(() => {
		// Cleanup handled via mount effect teardown
	});
</script>

<div
	class="row-context-menu"
	role="menu"
	aria-label={tr(loc, `Действия для ${item.metadata.name}`, `Actions for ${item.metadata.name}`)}
	style={`left:${left}px; top:${top}px;`}
	tabindex="-1"
	bind:this={menuElem}
	onkeydown={handleMenuKeydown}
>
	<div class="row-context-header" title={item.metadata.name}>{item.metadata.name}</div>

	<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(() => onOpenTab('overview'))}>
		<span class="row-context-item-left"><ExternalLink size={13} aria-hidden="true" /><span>{t(loc, 'open')}</span></span>
	</button>

	<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(() => onOpenTab('overview', { newTab: true }))}>
		<span class="row-context-item-left"><Pin size={13} aria-hidden="true" /><span>{t(loc, 'openNewTab')}</span></span>
	</button>

	<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(() => onOpenTab('events'))}>
		<span class="row-context-item-left"><Activity size={13} aria-hidden="true" /><span>Events</span></span>
	</button>

	<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(() => onOpenTab('yaml'))}>
		<span class="row-context-item-left"><FileCode2 size={13} aria-hidden="true" /><span>YAML</span></span>
	</button>

	{#if kind === 'deployments'}
		<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(() => onOpenTab('rollout'))}>
			<span class="row-context-item-left"><GitBranch size={13} aria-hidden="true" /><span>Rollout</span></span>
		</button>
	{/if}

	{#if kind === 'pods' || kind === 'deployments'}
		<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(() => onOpenTab('logs'))}>
			<span class="row-context-item-left"><Terminal size={13} aria-hidden="true" /><span>{t(loc, 'logs')}</span></span>
		</button>
		<button
			type="button"
			class="row-context-item"
			role="menuitem"
			onclick={() => choose(() => onOpenTab('logs', { inBottomDock: true }))}
		>
			<span class="row-context-item-left"><PanelBottomOpen size={13} aria-hidden="true" /><span>{t(loc, 'logsBottomPanel')}</span></span>
		</button>
	{/if}

	{#if canPortForward && (kind === 'pods' || kind === 'services') && !item.metadata.deletionTimestamp && onPortForward}
		<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(onPortForward)}>
			<span class="row-context-item-left"><ArrowRightLeft size={13} aria-hidden="true" /><span>Port-forward</span></span>
		</button>
	{/if}

	<div class="row-context-sep" role="separator"></div>

	{#if onToggleFavorite}
		<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(onToggleFavorite, true)}>
			<span class="row-context-item-left">
				<Star size={13} fill={isFavorite ? 'currentColor' : 'none'} aria-hidden="true" />
				<span>{isFavorite ? t(loc, 'removeFromFavorites') : t(loc, 'addToFavorites')}</span>
			</span>
		</button>
	{/if}

	<button type="button" class="row-context-item" role="menuitem" onclick={() => void copyText(item.metadata.name)}>
		<span class="row-context-item-left"><Copy size={13} aria-hidden="true" /><span>{t(loc, 'copyName')}</span></span>
	</button>

	{#if item.metadata.namespace}
		<button
			type="button"
			class="row-context-item"
			role="menuitem"
			onclick={() => void copyText(`${item.metadata.namespace}/${item.metadata.name}`)}
		>
			<span class="row-context-item-left"><Copy size={13} aria-hidden="true" /><span>{t(loc, 'copyNsName')}</span></span>
		</button>
	{/if}

	{#if kind === 'cronjobs' && onRunJob}
		<div class="row-context-sep" role="separator"></div>
		<button type="button" class="row-context-item" role="menuitem" onclick={() => choose(onRunJob)}>
			<span class="row-context-item-left"><Play size={13} aria-hidden="true" /><span>{tr(loc, 'Запустить Job сейчас', 'Run Job now')}</span></span>
		</button>
	{/if}

	{#if writeActions.length > 0 && onWriteAction}
		<div class="row-context-sep" role="separator"></div>
		{#each writeActions as act}
			<button
				type="button"
				class="row-context-item"
				class:danger={act === 'delete'}
				role="menuitem"
				onclick={() => choose(() => onWriteAction(act))}
			>
				<span>{getActionLabel(act, loc)}</span>
			</button>
		{/each}
	{/if}
</div>
