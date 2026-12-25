import { describe, expect, it } from 'vitest';
import { ApiClientError } from '../../api/client';
import type { DiscoveredResource, DiscoveryResponse, GenericRow } from '../../api/types';
import { CRD_TARGET, buildCustomResourceHref, definitionsMatchFilter, filterCustomResourceGroups, isApiPathActive, isForbiddenError, matchCustomResourceGroups } from './customResourceNav';

const res = (o: Partial<DiscoveredResource> & Pick<DiscoveredResource, 'group' | 'version' | 'resource' | 'kind'>): DiscoveredResource => ({ namespaced: true, verbs: ['get', 'list'], ...o });
const row = (name: string): GenericRow => ({ metadata: { name }, cells: [] });
const disc = (resources: DiscoveredResource[], partial = false): DiscoveryResponse => ({ resources, fetchedAt: '2026-12-19T00:00:00Z', partial, failures: partial ? [{ group: 'missing.io', version: 'v1', code: 'FORBIDDEN', message: 'denied' }] : [] });

describe('customResourceNav', () => {
	it('matches only installed CRDs by resource.group and skips canonical, core, subresources, and other APIs', () => {
		const result = matchCustomResourceGroups(
			disc([
				res({ group: '', version: 'v1', resource: 'pods', kind: 'Pod', canonicalResource: 'pods' }),
				res({ group: 'apps', version: 'v1', resource: 'deployments', kind: 'Deployment', canonicalResource: 'deployments' }),
				res({ group: 'metrics.k8s.io', version: 'v1beta1', resource: 'pods', kind: 'PodMetrics' }),
				res({ group: 'apiextensions.k8s.io', version: 'v1', resource: 'customresourcedefinitions', kind: 'CustomResourceDefinition', namespaced: false }),
				res({ group: 'cert-manager.io', version: 'v1', resource: 'certificates/status', kind: 'Certificate' }),
				res({ group: 'cert-manager.io', version: 'v1', resource: 'issuers', kind: 'Issuer' }),
				res({ group: 'cert-manager.io', version: 'v1', resource: 'certificates', kind: 'Certificate' }),
				res({ group: 'cert-manager.io', version: 'v1alpha2', resource: 'certificates', kind: 'Certificate' }),
				res({ group: 'argoproj.io', version: 'v1alpha1', resource: 'applications', kind: 'Application' }),
				res({ group: 'argoproj.io', version: 'v1alpha1', resource: 'applications', kind: 'Application' })
			], true),
			[row('certificates.cert-manager.io'), row('issuers.cert-manager.io'), row('applications.argoproj.io'), row('pods.metrics.k8s.io.other')]
		);
		expect(result.partial).toBe(true);
		expect(result.groups.map((g) => g.group)).toEqual(['argoproj.io', 'cert-manager.io']);
		expect(result.groups[0].items.map((i) => [i.resource.kind, i.showVersion])).toEqual([['Application', false]]);
		expect(result.groups[1].items.map((i) => [i.resource.kind, i.resource.version, i.showVersion])).toEqual([['Certificate', 'v1', true], ['Certificate', 'v1alpha2', true], ['Issuer', 'v1', false]]);
	});

	it('filters groups, Definitions terms, namespace hrefs, active paths, and 403 detection', () => {
		const { groups } = matchCustomResourceGroups(
			disc([res({ group: 'cert-manager.io', version: 'v1', resource: 'certificates', kind: 'Certificate' }), res({ group: 'argoproj.io', version: 'v1alpha1', resource: 'applications', kind: 'Application' })]),
			[row('certificates.cert-manager.io'), row('applications.argoproj.io')]
		);
		expect(filterCustomResourceGroups(groups, 'CERT').map((g) => g.group)).toEqual(['cert-manager.io']);
		expect(filterCustomResourceGroups(groups, 'v1alpha1').map((g) => g.group)).toEqual(['argoproj.io']);
		expect(filterCustomResourceGroups(groups, 'missing')).toEqual([]);
		expect(definitionsMatchFilter('определ')).toBe(true);
		expect(definitionsMatchFilter('CRD')).toBe(true);
		expect(definitionsMatchFilter('pods')).toBe(false);
		expect(buildCustomResourceHref('c/1', res({ group: 'cert-manager.io', version: 'v1', resource: 'certificates', kind: 'Certificate' }), 'team a')).toBe('/c/c%2F1/api/cert-manager.io/v1/certificates?ns=team%20a');
		expect(buildCustomResourceHref('c1', res({ ...CRD_TARGET, kind: 'CustomResourceDefinition', namespaced: false }), 'prod')).toBe('/c/c1/api/apiextensions.k8s.io/v1/customresourcedefinitions');
		expect(buildCustomResourceHref('c1', res({ group: 'cert-manager.io', version: 'v1', resource: 'certificates', kind: 'Certificate' }), '*')).toBe('/c/c1/api/cert-manager.io/v1/certificates');
		expect(isApiPathActive('/c/c1/api/cert-manager.io/v1/certificates/prod/edge', '/c/c1/api/cert-manager.io/v1/certificates')).toBe(true);
		expect(isApiPathActive('/c/c1/api/cert-manager.io/v1/certificates-extra', '/c/c1/api/cert-manager.io/v1/certificates')).toBe(false);
		expect(isForbiddenError(new ApiClientError(403, 'FORBIDDEN', 'no'))).toBe(true);
		expect(isForbiddenError({ status: 403 })).toBe(true);
		expect(isForbiddenError({ code: 'FORBIDDEN' })).toBe(true);
		expect(isForbiddenError(new ApiClientError(404, 'NOT_FOUND', 'no'))).toBe(false);
	});
});
