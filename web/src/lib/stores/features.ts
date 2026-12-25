import { writable } from 'svelte/store';

// The server advertises optional features once per page load.
export const execEnabled = writable(false);
export const prometheusEnabled = writable(false);
export const lokiEnabled = writable(false);
export const capabilitiesLoaded = writable(false);
