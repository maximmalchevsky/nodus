import { writable } from 'svelte/store';

export const activeClusterId = writable<string | null>(null);
