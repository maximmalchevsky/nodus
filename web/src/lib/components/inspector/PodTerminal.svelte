<script lang="ts">
	import { onDestroy, tick } from 'svelte';
	import { SquareTerminal, X } from '@lucide/svelte';
	import { ensureSession } from '../../api/client';
	import type { RawResource } from '../../api/types';
	import { execEnabled } from '../../stores/features';
	import { activeCluster } from '../../stores/clusters';
	import { activeClusterProtection } from '../../stores/protection';
	import { localeStore, tr } from '../../i18n';

	let { clusterId, resource }: { clusterId: string; resource: RawResource } = $props();
	const loc = $derived($localeStore);
	const isProtected = $derived($activeClusterProtection?.protected === true);
	const containers = $derived.by(() => {
		const statuses = resource.status?.containerStatuses;
		if (resource.metadata.deletionTimestamp || resource.status?.phase !== 'Running' || !Array.isArray(statuses)) return [];
		return statuses.filter(s => s?.state?.running && typeof s.name === 'string').map(s => String(s.name));
	});
	let container = $state('');
	let shell = $state('/bin/sh');
	let active = $state(false);
	let reason = $state('');
	let dialog = $state<HTMLDialogElement>()!;
	let host = $state<HTMLDivElement>()!;
	let generation = 0;
	let dispose: (() => void) | undefined;

	onDestroy(() => stop());

	function stop(message = '') {
		generation++;
		dispose?.();
		dispose = undefined;
		active = false;
		reason = message;
	}

	function explain(code: string) {
		switch (code) {
			case 'ended': return tr(loc, 'Сеанс завершён', 'Session ended');
			case 'expired': return tr(loc, 'Время сеанса истекло или подключение изменилось', 'Session expired or connection changed');
			case 'forbidden': return tr(loc, 'Нет доступа к Pod или pods/exec', 'Access denied to Pod or pods/exec');
			case 'target': return tr(loc, 'Pod изменился или контейнер остановлен', 'Pod changed or container stopped');
			case 'busy': return tr(loc, 'Все четыре сеанса заняты', 'All four sessions are in use');
			case 'session': return tr(loc, 'Обновите страницу для нового сеанса', 'Refresh the page for a new session');
			case 'overflow': return tr(loc, 'Поток остановлен из-за большого объёма данных', 'Stream stopped due to excessive data volume');
			default: return tr(loc, 'Не удалось продолжить сеанс. Проверьте доступ к pods/exec и наличие оболочки.', 'Session failed. Check pods/exec permissions and shell availability.');
		}
	}

	async function connect() {
		if (active || isProtected || !containers.length || !containers.includes(container)) return;
		const id = ++generation;
		active = true;
		reason = '';
		try {
			const [{ Terminal }, { FitAddon }, csrf] = await Promise.all([
				import('@xterm/xterm'), import('@xterm/addon-fit'), ensureSession(),
				import('@xterm/xterm/css/xterm.css'), tick()
			]);
			if (generation !== id) return;
			const terminal = new Terminal({
				allowProposedApi: false, scrollback: 1500, fontSize: 13, cursorBlink: true,
				theme: { background: '#161719', foreground: '#e5e7eb' }
			});
			dispose = () => terminal.dispose();
			const fit = new FitAddon();
			terminal.loadAddon(fit);
			terminal.open(host);
			fit.fit();
			const url = new URL('/api/v1/ws/terminal', location.href);
			url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
			const socket = new WebSocket(url);
			socket.binaryType = 'arraybuffer';
			const observer = new ResizeObserver(() => { if (id === generation) fit.fit(); });
			dispose = () => {
				observer.disconnect();
				socket.close();
				terminal.dispose();
			};
			const resize = () => {
				if (socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ width: terminal.cols, height: terminal.rows }));
			};
			observer.observe(host);
			terminal.onResize(resize);
			const encoder = new TextEncoder();
			terminal.onData(data => {
				if (socket.readyState !== WebSocket.OPEN) return;
				const bytes = encoder.encode(data);
				if (bytes.length + socket.bufferedAmount > 256 * 1024) return stop('overflow');
				for (let i = 0; i < bytes.length; i += 16384) socket.send(bytes.subarray(i, i + 16384));
			});
			socket.onopen = () => {
				if (id !== generation) return;
				const { namespace, name, uid } = resource.metadata;
				socket.send(JSON.stringify({ clusterId, namespace, pod: name, uid, container, shell, csrf }));
				resize();
				terminal.focus();
			};
			let pending = 0;
			socket.onmessage = event => {
				if (id !== generation || !(event.data instanceof ArrayBuffer)) return;
				const bytes = new Uint8Array(event.data);
				pending += bytes.length;
				if (pending > 2 * 1024 * 1024) return stop('overflow');
				terminal.write(bytes, () => { pending -= bytes.length; });
			};
			socket.onclose = event => { if (id === generation) stop(event.reason || 'exec'); };
		} catch {
			if (id === generation) stop('exec');
		}
	}
</script>

{#if $execEnabled}
	<button class="hdr-btn hdr-btn-quiet" type="button" disabled={isProtected || !containers.length}
		title={isProtected
			? tr(loc, 'Кластер защищён: терминал заблокирован', 'Cluster protected: terminal disabled')
			: containers.length ? tr(loc, 'Терминал', 'Terminal') : tr(loc, 'Нет запущенных контейнеров', 'No running containers')}
		aria-label={tr(loc, 'Терминал', 'Terminal')}
		onclick={() => { if (!isProtected) { container = containers[0]; dialog.showModal(); } }}>
		<SquareTerminal size={14} /><span>{tr(loc, 'Терминал', 'Terminal')}</span>
	</button>
	<dialog bind:this={dialog} aria-label={tr(loc, 'Терминал Pod', 'Pod terminal')}
		oncancel={e => { if (active) e.preventDefault(); }} onclose={() => stop()}>
		<div class="terminal-heading">
			<strong>{$activeCluster?.displayName || clusterId}</strong>
			<code>{resource.metadata.namespace}/{resource.metadata.name}</code>
			<button class="hdr-btn hdr-btn-quiet" type="button" aria-label={tr(loc, 'Закрыть', 'Close')}
				onclick={() => dialog.close()}><X size={15}/></button>
		</div>
		<div class="terminal-options">
			<label>{tr(loc, 'Контейнер', 'Container')}
				<select bind:value={container} disabled={active}>{#each containers as name}<option value={name}>{name}</option>{/each}</select>
			</label>
			<label>{tr(loc, 'Оболочка', 'Shell')}
				<select bind:value={shell} disabled={active}><option>/bin/sh</option><option>/bin/bash</option></select>
			</label>
			{#if active}
				<button type="button" class="btn" onclick={() => stop('ended')}>{tr(loc, 'Отключиться', 'Disconnect')}</button>
			{:else}
				<button type="button" class="btn btn-primary" onclick={connect} disabled={!containers.includes(container)}>
					{tr(loc, 'Подключиться', 'Connect')}
				</button>
			{/if}
		</div>
		{#if active}
			<div class="terminal-host" bind:this={host}></div>
		{:else}
			<p>{tr(loc, 'Команды могут изменить данные в контейнере. Сеанс длится до 15 минут.', 'Commands can change container data. Sessions last up to 15 minutes.')}</p>
			{#if reason}<p role="status">{explain(reason)}</p>{/if}
		{/if}
	</dialog>
{/if}

<style>
	dialog { margin: auto; width: min(940px, 94vw); max-height: 92dvh; border: 1px solid var(--border); border-radius: 6px; background: var(--bg-main); color: var(--text); font-size: 13px; padding: 0; }
	dialog::backdrop { background: rgb(0 0 0 / 42%); }
	.terminal-heading, .terminal-options, label { display: flex; align-items: center; gap: 10px; }
	.terminal-heading, .terminal-options { padding: 10px 14px; border-bottom: 1px solid var(--border); flex-wrap: wrap; }
	.terminal-heading button { margin-left: auto; }
	code, select { font: 12px var(--font-mono); }
	code, strong { overflow-wrap: anywhere; }
	select { background: var(--bg-main); color: inherit; border: 1px solid var(--border); height: 30px; border-radius: 4px; max-width: 46vw; }
	p { margin: 12px 14px; }
	.terminal-host { background: #161719; padding: 10px; height: min(60dvh, 550px); }
</style>
