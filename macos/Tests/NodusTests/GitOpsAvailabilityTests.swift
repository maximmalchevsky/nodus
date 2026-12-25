import Testing
@testable import Nodus

private func makeGitOpsItem(
    uid: String,
    kind: String,
    provider: String,
    name: String = "app"
) -> GitOpsItem {
    GitOpsItem(
        uid: uid,
        resourceVersion: "1",
        kind: kind,
        provider: provider,
        namespace: "default",
        name: name,
        sync: "Synced",
        health: "Healthy",
        ready: "True",
        revision: "abc12345",
        source: "https://example.com/repo.git",
        path: ".",
        destination: "in-cluster",
        project: "default",
        updated: "2026-12-25T10:00:00Z",
        suspended: false,
        stale: false,
        conditions: []
    )
}

@Test func allInstalledKindsInIssuesReportReadFailedEvenWithSearch() {
    let result = GitOpsResult(
        items: [],
        installed: ["Application"],
        issues: [GitOpsIssue(kind: "Application", code: "FORBIDDEN")]
    )
    let state = GitOpsAvailability.evaluate(result: result, provider: "", visibleCount: 0)
    #expect(state.isTotalReadFailure)
    #expect(state.emptyKind == .readFailed)
    #expect(state.installed == ["Application"])
    #expect(state.issues == [GitOpsIssue(kind: "Application", code: "FORBIDDEN")])
}

@Test func providerFiltersInstalledAndIssuesAndReportsProviderReadFailure() {
    let fluxItem = makeGitOpsItem(uid: "f1", kind: "Kustomization", provider: "Flux", name: "infra")
    let result = GitOpsResult(
        items: [fluxItem],
        installed: ["Application", "Kustomization"],
        issues: [GitOpsIssue(kind: "Application", code: "FORBIDDEN")]
    )

    let allState = GitOpsAvailability.evaluate(result: result, provider: "", visibleCount: 1)
    #expect(!allState.isTotalReadFailure)
    #expect(allState.hasVisibleItems)
    #expect(allState.installed == ["Application", "Kustomization"])
    #expect(allState.issues.count == 1)

    let argoState = GitOpsAvailability.evaluate(result: result, provider: "Argo CD", visibleCount: 0)
    #expect(argoState.isTotalReadFailure)
    #expect(argoState.emptyKind == .readFailed)
    #expect(argoState.installed == ["Application"])
    #expect(argoState.issues == [GitOpsIssue(kind: "Application", code: "FORBIDDEN")])

    let fluxState = GitOpsAvailability.evaluate(result: result, provider: "Flux", visibleCount: 1)
    #expect(!fluxState.isTotalReadFailure)
    #expect(fluxState.installed == ["Kustomization"])
    #expect(fluxState.issues.isEmpty)
}

@Test func distinguishesNotInstalledAndProviderWithoutMatchingInstalledKinds() {
    let noneInstalled = GitOpsResult(items: [], installed: [], issues: [])
    #expect(GitOpsAvailability.evaluate(result: noneInstalled, provider: "", visibleCount: 0).emptyKind == .notInstalled)
    #expect(GitOpsAvailability.evaluate(result: noneInstalled, provider: "Flux", visibleCount: 0).emptyKind == .providerNotInstalled)

    let argoOnly = GitOpsResult(items: [], installed: ["Application"], issues: [])
    #expect(GitOpsAvailability.evaluate(result: argoOnly, provider: "", visibleCount: 0).emptyKind == .empty)
    #expect(GitOpsAvailability.evaluate(result: argoOnly, provider: "Argo CD", visibleCount: 0).emptyKind == .empty)
    #expect(GitOpsAvailability.evaluate(result: argoOnly, provider: "Flux", visibleCount: 0).emptyKind == .providerNotInstalled)
}

@Test func partialFailureWithZeroItemsReportsEmptyNotTotalFailure() {
    let result = GitOpsResult(
        items: [],
        installed: ["Kustomization", "HelmRelease"],
        issues: [GitOpsIssue(kind: "HelmRelease", code: "UNAVAILABLE")]
    )
    let state = GitOpsAvailability.evaluate(result: result, provider: "Flux", visibleCount: 0)
    #expect(!state.isTotalReadFailure)
    #expect(state.emptyKind == .empty)
    #expect(state.issues == [GitOpsIssue(kind: "HelmRelease", code: "UNAVAILABLE")])
}

@Test func searchHidingSuccessfulPartialRowsDoesNotBecomeTotalFailure() {
    let fluxItem = makeGitOpsItem(uid: "f1", kind: "Kustomization", provider: "Flux", name: "infra")
    let result = GitOpsResult(
        items: [fluxItem],
        installed: ["Application", "Kustomization"],
        issues: [GitOpsIssue(kind: "Application", code: "FORBIDDEN")]
    )
    let state = GitOpsAvailability.evaluate(result: result, provider: "", visibleCount: 0)
    #expect(!state.isTotalReadFailure)
    #expect(state.hasTotalItemsForProvider)
    #expect(state.issues == [GitOpsIssue(kind: "Application", code: "FORBIDDEN")])
}

@Test func discoveryFailureWithoutInstalledKindsReportsReadFailed() {
    let result = GitOpsResult(
        items: [],
        installed: [],
        issues: [GitOpsIssue(kind: "Application", code: "DISCOVERY_FAILED")]
    )
    #expect(GitOpsAvailability.evaluate(result: result, provider: "", visibleCount: 0).emptyKind == .readFailed)
    #expect(GitOpsAvailability.evaluate(result: result, provider: "Argo CD", visibleCount: 0).emptyKind == .readFailed)
    #expect(GitOpsAvailability.evaluate(result: result, provider: "Flux", visibleCount: 0).emptyKind == .providerNotInstalled)
}

@Test func deduplicatesInstalledKindsPreservingOrder() {
    let result = GitOpsResult(
        items: [],
        installed: ["Application", "application", "Kustomization"],
        issues: [GitOpsIssue(kind: "application", code: "FORBIDDEN")]
    )
    let argoState = GitOpsAvailability.evaluate(result: result, provider: "Argo CD", visibleCount: 0)
    #expect(argoState.installed == ["Application"])
    #expect(argoState.isTotalReadFailure)
    #expect(argoState.emptyKind == .readFailed)
}
