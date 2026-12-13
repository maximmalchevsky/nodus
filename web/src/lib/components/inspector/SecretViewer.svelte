<script lang="ts">
	import { onDestroy } from 'svelte';
	import { api, ApiClientError } from '../../api/client';
	import type { RawResource } from '../../api/types';
	import { localeStore, tr } from '../../i18n';
	import { Lock, Eye, EyeOff, AlertTriangle, Clock } from '@lucide/svelte';

	interface Props {
		clusterId: string;
		secret: RawResource;
		onRefreshNeeded?: () => void;
	}

	let { clusterId, secret, onRefreshNeeded }: Props = $props();
	let loc = $derived($localeStore);

	// Local-only in-memory component state. NEVER stored in stores, localStorage, or cache.
	let revealedValues = $state<Record<string, { value: string; isBinary: boolean; expiresAt: number; timeLeft: number }>>({});
	let revealingKey = $state<string | null>(null);
	let confirmKey = $state<string | null>(null);
	let errorState = $state<{ type: 'conflict' | 'reveal'; message?: string } | null>(null);
	let errorMessage = $derived(
		errorState
			? errorState.type === 'conflict'
				? tr(loc, 'Секрет был изменён в кластере (409 Conflict). Обновите ресурс.', 'Secret was modified in the cluster (409 Conflict). Refresh the resource.')
				: errorState.message || tr(loc, 'Не удалось раскрыть значение ключа', 'Failed to reveal secret key')
			: null
	);

	let abortController: AbortController | null = null;
	let currentGeneration = 0;
	let tickInterval: ReturnType<typeof setInterval> | null = null;

	let dataKeys = $derived.by<string[]>(() => {
		const raw = (secret as any).dataKeys;
		if (Array.isArray(raw)) {
			return [...raw].sort();
		}
		const data = (secret as any).data;
		if (data && typeof data === 'object') {
			return Object.keys(data).sort();
		}
		return [];
	});

	function clearRevealedData() {
		currentGeneration++;
		if (abortController) {
			abortController.abort();
			abortController = null;
		}
		revealedValues = {};
		revealingKey = null;
		confirmKey = null;
		errorState = null;
	}

	function checkExpiry() {
		const now = Date.now();
		let hasActive = false;
		const nextState: typeof revealedValues = {};

		for (const [k, v] of Object.entries(revealedValues)) {
			const remainingMs = v.expiresAt - now;
			const remainingSec = Math.max(0, Math.ceil(remainingMs / 1000));
			if (remainingSec > 0) {
				nextState[k] = { ...v, timeLeft: remainingSec };
				hasActive = true;
			}
		}

		revealedValues = nextState;
		if (!hasActive && tickInterval) {
			clearInterval(tickInterval);
			tickInterval = null;
		}
	}

	function startCountdown() {
		checkExpiry();
		if (tickInterval) return;
		tickInterval = setInterval(() => {
			checkExpiry();
		}, 1000);
	}

	function handleVisibilityChange() {
		if (typeof document === 'undefined') return;
		if (document.visibilityState === 'hidden') {
			// Clear on visibility hidden to prevent background timer throttling
			clearRevealedData();
		} else if (document.visibilityState === 'visible') {
			checkExpiry();
		}
	}

	function decodeBase64Utf8(b64: string): { text: string; isBinary: boolean } {
		try {
			const binStr = atob(b64);
			const bytes = new Uint8Array(binStr.length);
			for (let i = 0; i < binStr.length; i++) {
				bytes[i] = binStr.charCodeAt(i);
			}
			const decoder = new TextDecoder('utf-8', { fatal: true });
			return { text: decoder.decode(bytes), isBinary: false };
		} catch {
			return { text: b64, isBinary: true };
		}
	}

	async function executeReveal(key: string) {
		const gen = ++currentGeneration;
		confirmKey = null;
		revealingKey = key;
		errorState = null;

		if (abortController) {
			abortController.abort();
		}
		abortController = new AbortController();

		const ns = secret.metadata.namespace || 'default';
		const name = secret.metadata.name;
		const uid = secret.metadata.uid || '';
		const rv = secret.metadata.resourceVersion || '';

		try {
			const res = await api.revealSecret(
				clusterId,
				ns,
				name,
				{
					key,
					uid,
					resourceVersion: rv,
					confirm: true
				},
				abortController.signal
			);

			if (gen !== currentGeneration) return;

			const decoded = decodeBase64Utf8(res.value);
			const expiresAt = Date.now() + 30000;
			revealedValues = {
				...revealedValues,
				[key]: {
					value: decoded.text,
					isBinary: decoded.isBinary,
					expiresAt,
					timeLeft: 30
				}
			};

			startCountdown();
		} catch (err: any) {
			if (gen !== currentGeneration) return;
			if (err?.name === 'AbortError') return;

			if (err instanceof ApiClientError && (err.status === 409 || err.code === 'RESOURCE_CHANGED')) {
				clearRevealedData();
				errorState = { type: 'conflict' };
				onRefreshNeeded?.();
			} else {
				errorState = { type: 'reveal', message: err?.message };
			}
		} finally {
			if (gen === currentGeneration) {
				revealingKey = null;
			}
		}
	}

	function hideKey(key: string) {
		const next = { ...revealedValues };
		delete next[key];
		revealedValues = next;
	}

	let lastSecretIdentity = '';

	// Purge only on REAL identity changes (UID, RV, namespace, clusterId)
	$effect(() => {
		const currentIdentity = `${clusterId}:${secret.metadata?.namespace || 'default'}:${secret.metadata?.name || ''}:${secret.metadata?.uid || ''}:${secret.metadata?.resourceVersion || ''}`;

		if (currentIdentity !== lastSecretIdentity) {
			lastSecretIdentity = currentIdentity;
			clearRevealedData();
		}
	});

	$effect(() => {
		if (typeof document !== 'undefined') {
			document.addEventListener('visibilitychange', handleVisibilityChange);
			return () => {
				document.removeEventListener('visibilitychange', handleVisibilityChange);
			};
		}
	});

	onDestroy(() => {
		clearRevealedData();
		if (typeof document !== 'undefined') {
			document.removeEventListener('visibilitychange', handleVisibilityChange);
		}
		if (tickInterval) {
			clearInterval(tickInterval);
			tickInterval = null;
		}
	});
</script>

<div class="secret-viewer-card">
	<div class="section-title">
		<span style="display:inline-flex; align-items:center; gap:6px;">
			<Lock size={13} />
			{tr(loc, 'Ключи секрета', 'Secret keys')} ({dataKeys.length})
		</span>
		<span class="footer-notice" style="padding:0;">
			{tr(loc, 'Значения маскированы · Раскрытие на 30 сек', 'Values masked · Reveal for 30s')}
		</span>
	</div>

	{#if errorMessage}
		<div class="alert alert-danger" style="margin: 12px 14px 0;">
			<div style="display:flex; align-items:center; gap:6px;">
				<AlertTriangle size={14} />
				<span>{errorMessage}</span>
			</div>
		</div>
	{/if}

	{#if dataKeys.length === 0}
		<div style="padding: 24px; text-align: center; color: var(--text-dim); font-size: 12px;">
			{tr(loc, 'Секрет не содержит ключей данных.', 'Secret has no data keys.')}
		</div>
	{:else}
		<div style="display: flex; flex-direction: column;">
			{#each dataKeys as key (key)}
				{@const isRevealed = Boolean(revealedValues[key])}
				{@const item = revealedValues[key]}
				<div class="secret-key-row">
					<div style="flex: 1; min-width: 0;">
						<div style="display: flex; align-items: center; gap: 8px;">
							<span class="secret-key-name">{key}</span>
							{#if isRevealed}
								<span class="secret-timer-badge">
									<Clock size={11} style="display:inline; vertical-align:middle; margin-right:2px;" />
									{tr(loc, `скроется через ${item.timeLeft}с`, `hiding in ${item.timeLeft}s`)}
								</span>
								{#if item.isBinary}
									<span class="k8s-tag" style="color: var(--status-warn);">binary base64</span>
								{/if}
							{:else}
								<span class="secret-masked-preview">••••••••••••</span>
							{/if}
						</div>

						{#if isRevealed}
							<pre class="secret-value-box">{item.value}</pre>
						{/if}
					</div>

					<div style="flex-shrink: 0;">
						{#if isRevealed}
							<button
								class="btn btn-sm btn-ghost"
								onclick={() => hideKey(key)}
								title={tr(loc, 'Скрыть значение', 'Hide value')}
							>
								<EyeOff size={13} />
								<span>{tr(loc, 'Скрыть', 'Hide')}</span>
							</button>
						{:else if confirmKey === key}
							<div class="secret-reveal-confirm">
								<span style="color: var(--status-warn); font-size: 11px;">{tr(loc, 'Раскрыть?', 'Reveal?')}</span>
								<button
									class="btn btn-sm btn-primary"
									disabled={revealingKey === key}
									onclick={() => executeReveal(key)}
								>
									{revealingKey === key ? tr(loc, 'Загрузка...', 'Loading...') : tr(loc, 'Да', 'Yes')}
								</button>
								<button
									class="btn btn-sm btn-ghost"
									onclick={() => (confirmKey = null)}
								>
									{tr(loc, 'Отмена', 'Cancel')}
								</button>
							</div>
						{:else}
							<button
								class="btn btn-sm btn-ghost"
								disabled={revealingKey === key}
								onclick={() => (confirmKey = key)}
								title={tr(loc, 'Раскрыть значение ключа', 'Reveal key value')}
							>
								<Eye size={13} />
								<span>{tr(loc, 'Раскрыть', 'Reveal')}</span>
							</button>
						{/if}
					</div>
				</div>
			{/each}
		</div>
	{/if}
</div>
