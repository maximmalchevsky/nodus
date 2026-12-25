import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { localeStore } from '../../i18n';
import RBACBuilder from './RBACBuilder.svelte';

let app: ReturnType<typeof mount>;
const target = document.createElement('div');
function render() {
	localeStore.set('en');
	document.body.append(target);
	app = mount(RBACBuilder, { target, props: { namespace: 'apps' } });
	flushSync();
}
afterEach(async () => {
	await unmount(app);
	target.remove();
	vi.restoreAllMocks();
	localeStore.set('ru');
});

function button(selector: string) {
	return target.querySelector<HTMLButtonElement>(selector)!;
}
function click(selector: string) {
	button(selector).click();
	flushSync();
}
function edit(selector: string, value: string) {
	const input = target.querySelector<HTMLInputElement | HTMLSelectElement>(selector)!;
	input.value = value;
	input.dispatchEvent(new Event(input.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }));
	flushSync();
}

const copy = '[data-testid=copy-yaml]';
const download = '[data-testid=download-yaml]';
const preview = () => target.querySelector('pre code')?.textContent;

describe('RBAC manifest builder', () => {
	it('follows a renamed binding namespace until the ServiceAccount namespace is edited', () => {
		render();
		edit('[name=roleName]', 'pod-reader');
		click('[data-preset=logs]');
		edit('.subject-row select', 'ServiceAccount');
		edit('.subject-row input', 'reporter');
		edit('[name=namespace]', 'staging');
		expect(target.querySelector<HTMLInputElement>('.subject-ns input')!.value).toBe('staging');
		expect(preview()?.match(/namespace: "staging"/g)).toHaveLength(3);
		// Once edited, even a matching value is an intentional choice.
		edit('.subject-ns input', 'ops');
		edit('[name=namespace]', 'ops');
		edit('[name=namespace]', 'apps');
		expect(preview()).toContain('namespace: "ops"');
		expect(target.querySelector('.warning')?.textContent).toContain('ops/reporter');
		edit('.subject-ns input', '');
		edit('[name=namespace]', 'qa');
		expect(preview()).toBeUndefined();
		expect(button(download).disabled).toBe(true);
	});

	it('disables export for an empty name restriction and exports exact names once entered', () => {
		render();
		edit('[name=roleName]', 'pod-reader');
		click('[data-mode=role]');
		click('[data-preset=logs]');
		click('[data-resource="pods/log"] [name=restrictNames]');
		expect(button(copy).disabled).toBe(true);
		expect(preview()).toBeUndefined();
		edit('[name=resourceNames]', 'api, worker');
		expect(preview()).toContain('resourceNames: ["api","worker"]');
		expect(button(download).disabled).toBe(false);
	});

	it('exports exactly the preview, with no cluster API request, and invalidates it on edits', async () => {
		const fetch = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('unexpected network'));
		const write = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue(undefined);
		const create = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mock');
		const save = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
		render();
		expect(button(copy).disabled).toBe(true);
		edit('[name=roleName]', 'pod-reader');
		click('[data-preset=logs]');
		edit('.subject-row input', 'Alice@example.com');
		const yaml = preview();
		expect(yaml?.split('\n---\n')).toHaveLength(2);
		expect(yaml).toContain('resources: ["pods/log"]');
		expect(yaml).toContain('name: "Alice@example.com"');
		click(copy);
		expect(write).toHaveBeenCalledWith(yaml);
		await vi.waitFor(() => expect(button(copy).textContent).toContain('Copied'));
		click(download);
		expect(save).toHaveBeenCalledOnce();
		expect(await (create.mock.calls[0][0] as Blob).text()).toBe(yaml);
		edit('[name=roleName]', '');
		expect(preview()).toBeUndefined();
		expect(button(download).disabled).toBe(true);
		expect(button(copy).textContent).not.toContain('Copied');
		expect(fetch).not.toHaveBeenCalled();
	});

	it('keeps cluster scope explicit and preserves an independent service account namespace', () => {
		render();
		edit('[name=roleName]', 'metrics-reader');
		click('[data-mode=role]');
		edit('[name=scope]', 'reusable');
		click('[data-preset=apps]');
		expect(preview()).toContain('kind: ClusterRole\n');
		expect(preview()).not.toContain('namespace:');
		click('[data-mode=binding]');
		edit('.subject-row select', 'ServiceAccount');
		edit('.subject-row input', 'reporter');
		edit('.subject-ns input', 'ops');
		expect(preview()).toContain('kind: RoleBinding\n');
		expect(preview()).toContain('namespace: "apps"');
		expect(preview()).toContain('namespace: "ops"');
		expect(preview()).not.toContain('rules:');
		edit('[name=scope]', 'cluster');
		expect(preview()).toContain('kind: ClusterRoleBinding\n');
		expect(preview()).not.toContain('namespace: "apps"');
		expect(preview()).toContain('namespace: "ops"');
		expect(target.querySelector('.warning')?.textContent).toContain('cluster-wide');
		click('[data-mode=both]');
		expect(preview()).toContain('rules:');
		expect(preview()).toContain('kind: ClusterRoleBinding\n');
	});
});
