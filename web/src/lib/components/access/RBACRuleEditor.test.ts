import { afterEach, describe, expect, it } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { fromStore, writable } from 'svelte/store';
import { localeStore } from '../../i18n';
import RBACRuleEditor from './RBACRuleEditor.svelte';
import { buildRBAC, newRBACDraft, type BuilderDraft, type BuilderRule } from './rbacBuilder';
import { isClusterResource, ruleVerbs } from './rbacRuleCatalog';

let target: HTMLDivElement;
let app: ReturnType<typeof mount>;

afterEach(async () => {
	await unmount(app);
	target.remove();
	localeStore.set('en');
});

function render(initial: BuilderRule[] = []) {
	target = document.createElement('div');
	document.body.append(target);
	const rules = fromStore(writable(initial));
	const scope = fromStore(writable<BuilderDraft['scope']>('namespace'));
	app = mount(RBACRuleEditor, {
		target,
		props: {
			get rules() { return rules.current; },
			set rules(value: BuilderRule[]) { rules.current = value; },
			get scope() { return scope.current; }
		}
	});
	flushSync();
	return { rules, scope };
}

function enter(name: string, value: string) {
	const el = target.querySelector<HTMLInputElement | HTMLSelectElement>(`[name=${name}]`)!;
	el.value = value;
	el.dispatchEvent(new Event(el instanceof HTMLInputElement ? 'input' : 'change', { bubbles: true }));
	flushSync();
}

async function click(selector: string) {
	target.querySelector<HTMLElement>(selector)!.click();
	await tick();
}

const add = '[data-testid=rule-add]';

describe('RBAC permission matrix', () => {
	it('starts empty and offers valid verbs only for common subresources', async () => {
		const { rules } = render();
		expect(rules.current).toEqual([]);
		enter('ruleResource', 'core:pods/log');
		expect(target.querySelector('select')?.value).toBe('core:pods/log');
		expect(target.querySelector<HTMLButtonElement>(add)?.disabled).toBe(false);
		await click(add);
		expect(rules.current).toEqual([{ apiGroup: '', resource: 'pods/log', verbs: [], resourceNames: [] }]);
		expect(document.activeElement).toBe(target.querySelector('input[value=get]'));
		expect(target.querySelector('input[value=create]')).toBeNull();
		await click('input[value=get]');
		expect(rules.current[0].verbs).toEqual(['get']);
		expect(ruleVerbs('', 'pods/exec')).toEqual(['get', 'create']);
		expect(ruleVerbs('apps', 'deployments/scale')).toEqual(['get', 'update', 'patch']);
		await click('[data-testid=rule-remove]');
		expect(rules.current).toEqual([]);
		expect(document.activeElement).toBe(target.querySelector('select'));
	});

	it('never merges preset privileges into edited rules or duplicates presets', async () => {
		const existing = { apiGroup: 'apps', resource: 'deployments', verbs: ['get'], resourceNames: ['api'] };
		const { rules } = render([existing]);
		for (const preset of ['logs', 'scale', 'apps', 'logs', 'apps']) {
			await click(`[data-preset=${preset}]`);
		}
		expect(rules.current[0]).toEqual(existing);
		expect(rules.current).toHaveLength(7);
		expect(rules.current.find((rule) => rule.resource === 'pods/log')?.verbs).toEqual(['get']);
		expect(rules.current.find((rule) => rule.resource === 'deployments/scale')?.verbs).toEqual(['get', 'update']);
		expect(JSON.stringify(rules.current)).not.toMatch(/\*|delete|secrets/);
		localeStore.set('ru');
		flushSync();
		expect(target.querySelector('h3')?.textContent).toBe('Разрешения');
	});

	it('requires valid names while restricted and never silently falls back to all names', async () => {
		const { rules } = render();
		await click(add);
		await click('[value=get]');
		await click('[name=restrictNames]');
		const yaml = () => buildRBAC({
			...newRBACDraft('apps'), roleName: 'reader', mode: 'role', rules: rules.current
		}, 'en').yaml;
		expect(yaml()).toBe('');
		expect(target.querySelector<HTMLInputElement>('[value=create]')?.disabled).toBe(true);
		enter('resourceNames', 'api, worker');
		expect(rules.current[0].resourceNames).toEqual(['api', 'worker']);
		expect(yaml()).toContain('resourceNames');
		enter('resourceNames', '');
		expect(yaml()).toBe('');
		await click('[name=restrictNames]');
		expect(rules.current[0].resourceNames).toEqual([]);
		await click('[value=create]');
		expect(target.querySelector<HTMLInputElement>('[name=restrictNames]')?.disabled).toBe(true);
	});

	it('rejects invalid custom grants, handles scope by API group and preserves rules across scope changes', async () => {
		const { rules, scope } = render();
		expect(target.querySelector('option[value="core:nodes"]')).toBeNull();
		enter('ruleResource', 'custom');
		const disabled = () => target.querySelector<HTMLButtonElement>(add)!.disabled;
		for (const resource of ['*', 'pods/*', 'widgets/status/extra', 'nodes']) {
			enter('ruleCustomResource', resource);
			expect(disabled()).toBe(true);
		}
		enter('ruleApiGroup', 'v1');
		expect(disabled()).toBe(true);
		enter('ruleApiGroup', 'example.com');
		expect(disabled()).toBe(false);
		await click(add);
		await click('input[value=patch]');
		expect(rules.current[0]).toEqual({ apiGroup: 'example.com', resource: 'nodes', verbs: ['patch'], resourceNames: [] });
		await click('[name=restrictNames]');
		enter('resourceNames', 'blue,green');
		const output = buildRBAC({
			...newRBACDraft('apps'), roleName: 'custom-role', mode: 'role', rules: rules.current
		}, 'en');
		expect(output.errors).toEqual([]);
		expect(output.yaml).toContain('apiGroups: ["example.com"]');
		expect(output.yaml).toContain('resourceNames: ["blue","green"]');
		scope.current = 'cluster';
		flushSync();
		enter('ruleResource', 'core:nodes');
		await click(add);
		scope.current = 'reusable';
		flushSync();
		expect(target.querySelector('option[value="core:nodes"]')).toBeNull();
		expect(rules.current[1].resource).toBe('nodes');
		expect(isClusterResource('', 'nodes/status')).toBe(true);
		expect(isClusterResource('rbac.authorization.k8s.io', 'clusterroles')).toBe(true);
	});

	it('preserves raw resourceNames text, whitespace and caret while typing and keeps blank entries fail closed', async () => {
		const { rules } = render([
			{ apiGroup: '', resource: 'configmaps', verbs: ['get'], resourceNames: [] }
		]);
		await click(add);
		await click('tbody:nth-of-type(2) [value=get]');
		await click('tbody:nth-of-type(2) [name=restrictNames]');
		const yaml = () => buildRBAC({
			...newRBACDraft('apps'), roleName: 'reader', mode: 'role', rules: [rules.current[rules.current.length - 1]]
		}, 'en').yaml;
		const input = () => target.querySelector<HTMLInputElement>('input[name=resourceNames]')!;
		const type = (value: string, caret: number) => {
			const el = input();
			el.focus();
			el.value = value;
			el.setSelectionRange(caret, caret);
			el.dispatchEvent(new Event('input', { bubbles: true }));
			flushSync();
		};
		expect(rules.current[1].resourceNames).toEqual(['']);
		expect(yaml()).toBe('');
		type('   ', 3);
		expect(input().value).toBe('   ');
		expect(input().selectionStart).toBe(3);
		expect(rules.current[1].resourceNames).toEqual(['']);
		expect(yaml()).toBe('');
		type('api, ', 5);
		expect(input().value).toBe('api, ');
		expect(input().selectionStart).toBe(5);
		expect(rules.current[1].resourceNames).toEqual(['api', '']);
		expect(yaml()).toBe('');
		type('api, w', 6);
		expect(input().value).toBe('api, w');
		expect(input().selectionStart).toBe(6);
		expect(rules.current[1].resourceNames).toEqual(['api', 'w']);
		type('api, worker', 11);
		expect(input().value).toBe('api, worker');
		expect(rules.current[1].resourceNames).toEqual(['api', 'worker']);
		type('ap1, worker', 3);
		expect(input().value).toBe('ap1, worker');
		expect(input().selectionStart).toBe(3);
		expect(rules.current[1].resourceNames).toEqual(['ap1', 'worker']);
		await click('tbody:nth-of-type(2) [value=list]');
		expect(input().value).toBe('ap1, worker');
		await click('tbody:nth-of-type(1) [data-testid=rule-remove]');
		expect(input().value).toBe('ap1, worker');
		expect(rules.current[0].resourceNames).toEqual(['ap1', 'worker']);
		await click('[name=restrictNames]');
		expect(rules.current[0].resourceNames).toEqual([]);
		await click('[name=restrictNames]');
		expect(input().value).toBe('');
		expect(rules.current[0].resourceNames).toEqual(['']);
		expect(yaml()).toBe('');
	});

	it('allows resolving a pre-existing conflict between top-level create and resourceNames', async () => {
		const { rules } = render([
			{ apiGroup: '', resource: 'pods', verbs: ['get', 'create'], resourceNames: ['api'] },
			{ apiGroup: '', resource: 'configmaps', verbs: ['get', 'create'], resourceNames: ['cfg'] }
		]);
		const row = (n: number) => target.querySelectorAll('tbody')[n];
		const createBox = (n: number) => row(n).querySelector<HTMLInputElement>('input[value=create]')!;
		const namesBox = (n: number) => row(n).querySelector<HTMLInputElement>('input[name=restrictNames]')!;
		expect(createBox(0).checked).toBe(true);
		expect(createBox(0).disabled).toBe(false);
		expect(namesBox(0).checked).toBe(true);
		expect(namesBox(0).disabled).toBe(false);
		createBox(0).click();
		await tick();
		expect(rules.current[0]).toEqual({ apiGroup: '', resource: 'pods', verbs: ['get'], resourceNames: ['api'] });
		expect(createBox(0).disabled).toBe(true);
		expect(namesBox(0).disabled).toBe(false);
		namesBox(1).click();
		await tick();
		expect(rules.current[1]).toEqual({ apiGroup: '', resource: 'configmaps', verbs: ['get', 'create'], resourceNames: [] });
		expect(namesBox(1).disabled).toBe(true);
		expect(createBox(1).disabled).toBe(false);
		const output = buildRBAC({
			...newRBACDraft('apps'), roleName: 'fixed', mode: 'role', rules: rules.current
		}, 'en');
		expect(output.errors).toEqual([]);
	});

	it('treats literal core as the empty API group in the custom rule editor', async () => {
		const { rules } = render();
		enter('ruleResource', 'custom');
		enter('ruleApiGroup', ' core ');
		enter('ruleCustomResource', 'nodes');
		expect(target.querySelector<HTMLButtonElement>(add)?.disabled).toBe(true);
		expect(target.querySelector('p.error')?.textContent).toContain('cluster scope');
		enter('ruleCustomResource', 'pods');
		expect(target.querySelector<HTMLButtonElement>(add)?.disabled).toBe(false);
		await click(add);
		expect(rules.current[0]).toEqual({ apiGroup: '', resource: 'pods', verbs: [], resourceNames: [] });
	});
});
