import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import Sidebar from '../lib/components/shell/Sidebar.svelte';

vi.mock('../lib/api/portForward', () => ({ portForwardEnabled: async () => false, forwardPage: () => '/unused' }));

vi.mock('$app/state', () => ({ page: { params: { resource: 'pods' }, url: new URL('http://localhost/c/test/resources/pods') } }));
let app: Record<string, any> | undefined;
let target: HTMLDivElement;
afterEach(async () => { if (app) await unmount(app); app = undefined; target?.remove(); vi.unstubAllGlobals(); vi.restoreAllMocks(); });
async function start(platform: string, onOpenMobile = vi.fn()) {
	vi.stubGlobal('navigator', { platform, userAgentData: { platform } });
	target = document.createElement('div'); document.body.append(target);
	app = mount(Sidebar, { target, props: { onOpenMobile } });
	flushSync(); await tick(); flushSync();
	return target.querySelector('input') as HTMLInputElement;
}
function key(options: KeyboardEventInit = {}) {
	const event = new KeyboardEvent('keydown', { key: 'k', code: 'KeyK', metaKey: true, bubbles: true, cancelable: true, ...options });
	window.dispatchEvent(event);
	return event;
}

describe('Sidebar platform-specific resource search', () => {
	it('focuses and selects the query on macOS Command+K, including a Russian keyboard', async () => {
		const input = await start('MacIntel');
		expect(target.querySelector('.kbd')?.textContent).toBe('⌘K');
		input.value = 'pods'; input.dispatchEvent(new Event('input', { bubbles: true })); flushSync();
		const event = key({ key: 'л' });
		await vi.waitFor(() => expect(document.activeElement === input).toBe(true));
		expect(event.defaultPrevented).toBe(true);
		expect(input.selectionStart).toBe(0);
		expect(input.selectionEnd).toBe(4);
	});
	it('has no Mac hint or shortcut on Windows while normal filtering works', async () => {
		const input = await start('Win32');
		expect(target.querySelector('.kbd')).toBeNull();
		input.value = 'deploy'; input.dispatchEvent(new Event('input', { bubbles: true })); flushSync();
		expect(target.querySelector('#nav-deployments')).not.toBeNull();
		expect(target.querySelector('#nav-pods')).toBeNull();
		expect(key().defaultPrevented).toBe(false);
	});
	it('opens the hidden mobile drawer before focusing on macOS', async () => {
		const open = vi.fn();
		vi.spyOn(window, 'matchMedia').mockReturnValue({ matches: true } as MediaQueryList);
		const input = await start('MacIntel', open);
		key();
		await vi.waitFor(() => expect(document.activeElement === input).toBe(true));
		expect(open).toHaveBeenCalledTimes(1);
	});
	it('does not hijack modified shortcuts and removes its window listener on unmount', async () => {
		await start('MacIntel');
		for (const options of [{ ctrlKey: true }, { altKey: true }, { shiftKey: true }, { isComposing: true }]) {
			expect(key(options).defaultPrevented).toBe(false);
		}
		await unmount(app!); app = undefined;
		expect(key().defaultPrevented).toBe(false);
	});
});
