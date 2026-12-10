package fixture

// SetAPIDefinitionsForbidden changes only a synthetic fixture scenario, not Kubernetes.
// Discovery and custom-resource reads must remain usable without CRD object permission.
func (f *FakeK8sServer) SetAPIDefinitionsForbidden(denied bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.apiDiscovery == nil {
		return
	}
	if item := f.apiDiscovery.resources[fixtureAPIKey("apiextensions.k8s.io", "v1", "customresourcedefinitions")]; item != nil {
		item.forbidden = denied
	}
}
