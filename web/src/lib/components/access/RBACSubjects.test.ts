import { afterEach, describe, expect, it } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { fromStore, writable } from 'svelte/store';
import { localeStore } from '../../i18n';
import RBACSubjects from './RBACSubjects.svelte';
import type { BuilderSubject } from './rbacBuilder';

let target: HTMLDivElement;
let app: ReturnType<typeof mount>;

afterEach(async () => {
	await unmount(app);
	target.remove();
	localeStore.set('en');
});

function render(subjects: BuilderSubject[], ns = 'apps') {
	target = document.createElement('div');
	document.body.append(target);
	const items = fromStore(writable(subjects));
	const namespace = fromStore(writable(ns));
	app = mount(RBACSubjects, {
		target,
		props: {
			get subjects() { return items.current; },
			set subjects(value: BuilderSubject[]) { items.current = value; },
			get namespace() { return namespace.current; },
			nsSuggestions: ['apps', 'ops']
		}
	});
	flushSync();

	function change(selector: string, value: string) {
		const field = target.querySelector<HTMLInputElement | HTMLSelectElement>(selector)!;
		field.value = value;
		field.dispatchEvent(new Event(field instanceof HTMLInputElement ? 'input' : 'change', { bubbles: true }));
		flushSync();
	}

	async function click(selector: string) {
		target.querySelector<HTMLButtonElement>(selector)!.click();
		await tick();
	}

	return { items, namespace, change, click };
}

describe('RBAC subjects', () => {
	it('defaults a ServiceAccount once and preserves its explicit namespace across scope and type changes', () => {
		const original: BuilderSubject = { kind: 'User', name: 'deployer', namespace: '' };
		const { items, namespace, change } = render([original]);
		expect(target.querySelector('input[list]')).toBeNull();
		change('select', 'ServiceAccount');
		const field = target.querySelector<HTMLInputElement>('input[list]')!;
		expect(field.value).toBe('apps');
		expect(field.getAttribute('list')).toBe(target.querySelector('datalist')!.id);
		expect(Array.from(target.querySelectorAll('datalist option'), opt => opt.getAttribute('value'))).toEqual(['apps', 'ops']);
		change('input[list]', 'ops');
		namespace.current = 'backend';
		flushSync();
		expect(field.value).toBe('ops');
		change('select', 'Group');
		expect(target.querySelector('input[list]')).toBeNull();
		change('select', 'ServiceAccount');
		expect(items.current).toEqual([{ kind: 'ServiceAccount', name: 'deployer', namespace: 'ops', followBindingNamespace: false }]);
		expect(original).toEqual({ kind: 'User', name: 'deployer', namespace: '' });
	});

	it('leaves namespace empty when switching with no default, even if a namespace becomes available later', () => {
		const { namespace, change, items } = render([{ kind: 'Group', name: 'readers', namespace: '' }], '');
		change('select', 'ServiceAccount');
		namespace.current = 'apps';
		flushSync();
		expect(items.current[0].namespace).toBe('');
		expect(target.querySelector<HTMLInputElement>('input[list]')!.value).toBe('');
	});

	it('edits independent exact identities and moves keyboard focus after add and remove', async () => {
		localeStore.set('en');
		const { items, click, change } = render([]);
		await click('header button');
		expect(document.activeElement).toBe(target.querySelector('select'));
		change('input', 'Alice+ops@example.org');
		await click('header button');
		expect(document.activeElement).toBe(target.querySelectorAll('select')[1]);
		change('.subject-row:last-child select', 'Group');
		change('.subject-row:last-child input', 'ACME\\Platform Team');
		expect(items.current).toEqual([
			{ kind: 'User', name: 'Alice+ops@example.org', namespace: '' },
			{ kind: 'Group', name: 'ACME\\Platform Team', namespace: '' }
		]);
		await click('button[aria-label="Remove subject 1"]');
		expect(document.activeElement).toBe(target.querySelector('select'));
		expect(items.current[0].name).toBe('ACME\\Platform Team');
		expect(target.querySelector('input')!.value).toBe('ACME\\Platform Team');
		localeStore.set('ru');
		flushSync();
		expect(target.querySelector('h3')!.textContent).toContain('Кому выдать права');
		await click('button[aria-label="Удалить субъекта 1"]');
		expect(items.current).toEqual([]);
		expect(document.activeElement).toBe(target.querySelector('header button'));
	});
});
