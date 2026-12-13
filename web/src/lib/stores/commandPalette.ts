import { writable } from 'svelte/store';

export interface CommandPaletteState {
	open: boolean;
	initialQuery: string;
}

export const commandPaletteStore = writable<CommandPaletteState>({
	open: false,
	initialQuery: ''
});

export function openCommandPalette(initialQuery = ''): void {
	commandPaletteStore.set({ open: true, initialQuery });
}

export function closeCommandPalette(): void {
	commandPaletteStore.set({ open: false, initialQuery: '' });
}

export function toggleCommandPalette(): void {
	commandPaletteStore.update((prev) =>
		prev.open ? { open: false, initialQuery: '' } : { open: true, initialQuery: '' }
	);
}
