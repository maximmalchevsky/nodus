import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Sidebar from '../lib/components/shell/Sidebar.svelte';
import CommandPalette from '../lib/components/shell/CommandPalette.svelte';
import { closeCommandPalette } from '../lib/stores/commandPalette';
import { activeClusterId } from '../lib/stores/clusters';

vi.mock(import('../lib/api/portForward'), async (original) => ({
	...(await original()),
	portForwardEnabled: async () => false,
	forwardPage: () => '/unused'
}));

vi.mock('$app/state', () => ({
	page: {
		params: { id: 'test', resource: 'pods' },
		url: new URL('http://localhost/c/test/resources/pods')
	}
}));

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

let apps: Record<string, any>[] = [];
let target: HTMLDivElement;

afterEach(async () => {
	closeCommandPalette();
	for (const instance of apps.splice(0)) {
		await unmount(instance);
	}
	target?.remove();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

async function start(platform: string, onOpenMobile = vi.fn()) {
	vi.stubGlobal('navigator', { platform, userAgentData: { platform } });
	activeClusterId.set(null);
	target = document.createElement('div');
	document.body.append(target);
	apps.push(mount(Sidebar, { target, props: { onOpenMobile } }));
	apps.push(mount(CommandPalette, { target }));
	flushSync();
	await tick();
	flushSync();
	return target.querySelector('input') as HTMLInputElement;
}

function key(options: KeyboardEventInit = {}) {
	const event = new KeyboardEvent('keydown', {
		key: 'k',
		code: 'KeyK',
		metaKey: true,
		bubbles: true,
		cancelable: true,
		...options
	});
	window.dispatchEvent(event);
	return event;
}

describe('Sidebar section filter and global Command Palette shortcut', () => {
	it('opens global Command Palette on macOS Command+K (including Russian keyboard) and shows Cmd+K button in Sidebar', async () => {
		const input = await start('MacIntel');
		expect(target.querySelector('.kbd')?.textContent?.trim()).toBe('⌘K');

		const event = key({ key: 'л' });
		flushSync();
		await tick();
		expect(event.defaultPrevented).toBe(true);
		const paletteInput = target.querySelector<HTMLInputElement>('.cmd-palette-input');
		expect(paletteInput).not.toBeNull();
		expect(document.activeElement).toBe(paletteInput);

		// Escape restores focus cleanly to sidebar input
		input.focus();
		key();
		flushSync();
		await tick();
		expect(target.querySelector('.cmd-palette-dialog')).toBeNull();
	});

	it('filters sidebar resources normally while Windows/Linux uses Ctrl+K and skips Meta+K', async () => {
		const input = await start('Win32');
		expect(target.querySelector('.kbd')?.textContent?.trim()).toBe('Ctrl+K');

		input.value = 'deploy';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		expect(target.querySelector('#nav-deployments')).not.toBeNull();
		expect(target.querySelector('#nav-pods')).toBeNull();

		// Meta+K is ignored on Windows; Ctrl+K opens Command Palette
		expect(key().defaultPrevented).toBe(false);
		expect(key({ metaKey: false, ctrlKey: true }).defaultPrevented).toBe(true);
		flushSync();
		await tick();
		expect(target.querySelector('.cmd-palette-dialog')).not.toBeNull();
	});

	it('does not hijack normal typing or modified shortcuts and removes listener on unmount', async () => {
		const input = await start('MacIntel');
		input.focus();

		// Plain 'k' typing must never trigger Command Palette
		const plain = key({ metaKey: false, ctrlKey: false });
		expect(plain.defaultPrevented).toBe(false);
		expect(target.querySelector('.cmd-palette-dialog')).toBeNull();

		for (const options of [{ ctrlKey: true }, { altKey: true }, { shiftKey: true }, { isComposing: true }]) {
			expect(key(options).defaultPrevented).toBe(false);
		}

		for (const instance of apps.splice(0)) {
			await unmount(instance);
		}
		expect(key().defaultPrevented).toBe(false);
	});
});
