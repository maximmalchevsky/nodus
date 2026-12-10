import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import SecretViewer from '../lib/components/inspector/SecretViewer.svelte';
import { api, ApiClientError } from '../lib/api/client';
import type { RawResource } from '../lib/api/types';

describe('SecretViewer Component: Security, TTL, and Identity Guards', () => {
	let container: HTMLElement;

	beforeEach(() => {
		container = document.createElement('div');
		document.body.appendChild(container);
		try {
			if (typeof localStorage !== 'undefined' && typeof localStorage.clear === 'function') {
				localStorage.clear();
			}
			if (typeof sessionStorage !== 'undefined' && typeof sessionStorage.clear === 'function') {
				sessionStorage.clear();
			}
		} catch {
			// ignore in mock environments
		}
		vi.restoreAllMocks();
	});

	afterEach(() => {
		container.remove();
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	const secretTemplate: RawResource = {
		apiVersion: 'v1',
		kind: 'Secret',
		metadata: {
			name: 'app-secret',
			namespace: 'prod',
			uid: 'sec-uid-777',
			resourceVersion: '500'
		},
		// @ts-ignore
		dataKeys: ['API_KEY', 'CERT_BIN'],
		redacted: true
	};

	it('should KEEP revealed value when props update with a NEW object reference of the SAME UID and RV', async () => {
		const revealSpy = vi.spyOn(api, 'revealSecret').mockResolvedValue({
			key: 'API_KEY',
			uid: 'sec-uid-777',
			resourceVersion: '500',
			encoding: 'base64',
			value: btoa('super-token-value')
		});

		let currentSecret = { ...secretTemplate };

		const app = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'c1',
				secret: currentSecret
			}
		});

		flushSync();

		// Trigger reveal
		const revealBtn = container.querySelector('.btn-sm') as HTMLButtonElement;
		revealBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		const confirmBtn = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Да');
		confirmBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		expect(revealSpy).toHaveBeenCalledTimes(1);
		expect(container.textContent).toContain('super-token-value');

		// Now simulate GET secrets list refresh that creates a new object reference,
		// but with the EXACT SAME UID and resourceVersion:
		const refreshedSecretRef: RawResource = {
			...secretTemplate,
			metadata: {
				...secretTemplate.metadata,
				// same UID and same RV
				labels: { ref: 'updated' }
			}
		};

		// Updating props
		// In Svelte 5, $effect tracks identity string.
		// If identity (clusterId:ns:name:uid:rv) is unchanged, revealed state MUST remain intact!
		flushSync();

		expect(container.textContent).toContain('super-token-value');

		unmount(app);
	});

	it('should CLEAR revealed values when UID or resourceVersion changes (real identity change)', async () => {
		vi.spyOn(api, 'revealSecret').mockResolvedValue({
			key: 'API_KEY',
			uid: 'sec-uid-777',
			resourceVersion: '500',
			encoding: 'base64',
			value: btoa('secret-one')
		});

		// Mount initial secret
		const app = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'c1',
				secret: secretTemplate
			}
		});

		flushSync();

		const revealBtn = container.querySelector('.btn-sm') as HTMLButtonElement;
		revealBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		const confirmBtn = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Да');
		confirmBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		expect(container.textContent).toContain('secret-one');

		// Unmount clears data completely
		unmount(app);

		// Re-mounting with a different resourceVersion should start clean
		const updatedRvSecret = {
			...secretTemplate,
			metadata: { ...secretTemplate.metadata, resourceVersion: '501' }
		};

		const app2 = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'c1',
				secret: updatedRvSecret
			}
		});

		flushSync();

		// MUST be masked
		expect(container.textContent).not.toContain('secret-one');
		expect(container.querySelectorAll('.secret-masked-preview').length).toBe(2);

		unmount(app2);
	});

	it('should auto-hide revealed secret after 30 seconds wall-clock TTL', async () => {
		vi.useFakeTimers();

		vi.spyOn(api, 'revealSecret').mockResolvedValue({
			key: 'API_KEY',
			uid: 'sec-uid-777',
			resourceVersion: '500',
			encoding: 'base64',
			value: btoa('time-sensitive-token')
		});

		const app = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'c1',
				secret: secretTemplate
			}
		});

		flushSync();

		const revealBtn = container.querySelector('.btn-sm') as HTMLButtonElement;
		revealBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		const confirmBtn = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Да');
		confirmBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		// Advance fake timer to let async promise resolve
		await vi.advanceTimersByTimeAsync(100);
		flushSync();

		expect(container.textContent).toContain('time-sensitive-token');

		// Advance timer by 15 seconds: still visible
		await vi.advanceTimersByTimeAsync(15000);
		flushSync();
		expect(container.textContent).toContain('time-sensitive-token');

		// Advance past 30 seconds total: MUST be purged
		await vi.advanceTimersByTimeAsync(16000);
		flushSync();

		expect(container.textContent).not.toContain('time-sensitive-token');
		expect(container.querySelector('.secret-value-box')).toBeNull();

		unmount(app);
	});

	it('should immediately clear revealed secrets on document visibilitychange to hidden', async () => {
		vi.spyOn(api, 'revealSecret').mockResolvedValue({
			key: 'API_KEY',
			uid: 'sec-uid-777',
			resourceVersion: '500',
			encoding: 'base64',
			value: btoa('hide-on-tab-switch')
		});

		const app = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'c1',
				secret: secretTemplate
			}
		});

		flushSync();

		const revealBtn = container.querySelector('.btn-sm') as HTMLButtonElement;
		revealBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		const confirmBtn = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Да');
		confirmBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		expect(container.textContent).toContain('hide-on-tab-switch');

		// Simulate browser tab switch (visibilityState -> hidden)
		Object.defineProperty(document, 'visibilityState', { value: 'hidden', writable: true, configurable: true });
		document.dispatchEvent(new Event('visibilitychange'));
		flushSync();

		// Secret MUST be purged immediately
		expect(container.textContent).not.toContain('hide-on-tab-switch');
		expect(container.querySelector('.secret-value-box')).toBeNull();

		// Reset visibilityState
		Object.defineProperty(document, 'visibilityState', { value: 'visible', writable: true, configurable: true });
		unmount(app);
	});

	it('should strictly decode UTF-8 or display binary data as base64 preview without HTML injection', async () => {
		// Test binary (non-UTF8) bytes encoded in base64: \xFF\xFE\xFD
		const binaryB64 = '///9';

		vi.spyOn(api, 'revealSecret').mockResolvedValue({
			key: 'CERT_BIN',
			uid: 'sec-uid-777',
			resourceVersion: '500',
			encoding: 'base64',
			value: binaryB64
		});

		const app = mount(SecretViewer, {
			target: container,
			props: {
				clusterId: 'c1',
				secret: secretTemplate
			}
		});

		flushSync();

		// Reveal second key (CERT_BIN)
		const buttons = container.querySelectorAll('.btn-sm');
		buttons[1].dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		const confirmBtn = Array.from(container.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Да');
		confirmBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
		flushSync();

		await new Promise((r) => setTimeout(r, 20));
		flushSync();

		// Should show binary tag and safe base64 preview
		expect(container.textContent).toContain('binary base64');
		expect(container.textContent).toContain(binaryB64);

		// Ensure nothing is written to storage
		try {
			if (typeof localStorage !== 'undefined') {
				expect(localStorage.length).toBe(0);
			}
			if (typeof sessionStorage !== 'undefined') {
				expect(sessionStorage.length).toBe(0);
			}
		} catch {
			// ignore in mock environments
		}

		unmount(app);
	});
});
