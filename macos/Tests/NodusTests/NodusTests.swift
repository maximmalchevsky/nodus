import AppKit
import SwiftUI
import Testing
@testable import Nodus

@Test @MainActor
func sortingTracksPodIdentityAcrossRefreshes() {
    func pod(_ uid: String, _ name: String) -> Pod {
        Pod(uid: uid, name: name, namespace: "apps", node: "", ip: "",
            status: "Running", ready: 1, total: 1, restarts: 0, createdAt: 0, containers: ["app"])
    }
    let rows = [pod("1", "api"), pod("2", "web")]
    let parent = PodTable(pods: rows, selection: .constant("1"), showInspector: {})
    let coordinator = parent.makeCoordinator()
    let table = NSTableView()
    table.dataSource = coordinator
    table.delegate = coordinator
    coordinator.applyPods(rows, preferredSelection: "1", in: table)
    table.sortDescriptors = [NSSortDescriptor(key: "name", ascending: false)]
    #expect(table.selectedRow == 1)
    #expect(coordinator.selectedUID(in: table) == "1")
    coordinator.applyPods([pod("3", "api")], preferredSelection: "1", in: table)
    #expect(table.selectedRow == -1)
}

@Test func searchCombinesTermsAcrossPodFields() {
    let pod = Pod(uid: "u", name: "API-01", namespace: "apps", node: "node-1", ip: "10.0.0.1",
                  status: "Running", ready: 1, total: 1, restarts: 0, createdAt: 0, containers: ["proxy"])
    #expect(pod.matches("apps api proxy 10.0"))
    #expect(!pod.matches("api database"))
}

@Test func secureContextSelection() throws {
    let denied = KubeContext(name: "z", server: "https://local", supported: true, insecureTLS: true)
    let other = KubeContext(name: "b", server: "http://local", supported: true, insecureTLS: false)
    let valid = KubeContext(name: "a", server: "https://demo", supported: true, insecureTLS: false)
    let response = Response(contexts: [denied, other, valid], currentContext: "z")
    let file = try Connection(config: Data(), response: response)
    #expect(file.current == "a")
    #expect(!denied.usable && !other.usable)
}

@Test func readsOnlyRegularBoundedFiles() throws {
    let folder = FileManager.default.temporaryDirectory
    let url = folder.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: url) }
    try Data(repeating: 0, count: 2 * 1024 * 1024 + 1).write(to: url)
    #expect(throws: BridgeError.invalidConfig) { try Bridge.readConfig(url) }
    #expect(throws: BridgeError.file) { try Bridge.readConfig(folder) }
}

@Test(.enabled(if: ProcessInfo.processInfo.environment["NODUS_TEST_HELPER"] != nil))
func rejectsMalformedConfigInBundledHelper() async throws {
    let path = try #require(ProcessInfo.processInfo.environment["NODUS_TEST_HELPER"])
    let bridge = Bridge(executable: URL(fileURLWithPath: path))
    await #expect(throws: BridgeError.invalidConfig) {
        try await bridge.send(Request(action: .contexts, kubeconfig: Data("not a config".utf8)))
    }
}

@Test(.enabled(if: ProcessInfo.processInfo.environment["NODUS_TEST_FIXTURE"] != nil))
@MainActor
func readsPodsAndLogsThroughBundledHelper() async throws {
    let env = ProcessInfo.processInfo.environment
    let helper = try #require(env["NODUS_TEST_HELPER"])
    let fixture = try #require(env["NODUS_TEST_FIXTURE"])
    let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: false)
    defer { try? FileManager.default.removeItem(at: folder) }
    let server = Process()
    server.executableURL = URL(fileURLWithPath: fixture)
    server.arguments = ["--listen=127.0.0.1:0", "--out-dir", folder.path, "--diagnostic-scenarios", "--telemetry-scenarios"]
    server.standardOutput = FileHandle.nullDevice
    server.standardError = FileHandle.nullDevice
    try server.run()
    defer {
        if server.isRunning { server.terminate() }
        server.waitUntilExit()
    }

    let file = folder.appendingPathComponent("fixture-kubeconfig.yaml")
    let bridge = Bridge(executable: URL(fileURLWithPath: helper))
    let session = Session(bridge: bridge)
    defer { session.disconnect() }
    try await waitFor { FileManager.default.fileExists(atPath: file.path) }
    session.inspect(file)
    try await waitFor { !session.importing }
    #expect(session.importError == nil)
    let connection = try #require(session.pending)
    #expect(connection.current == "nodus-fixture")
    #expect(session.context == nil && session.pods.isEmpty)
    session.connect(connection, to: connection.current, namespace: "apps")
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.pods.allSatisfy { $0.namespace == "apps" })
    let pod = try #require(session.pods.first { $0.name == "web-frontend-7f98d" })
    let container = try #require(pod.containers.first)
    session.selection = pod.uid
    let podRef = try #require(session.selectedReference)
    #expect(podRef == ResourceReference(resource: "pods", name: pod.name, namespace: pod.namespace, uid: pod.uid))
    let podYAML = try await session.resourceYAML(for: podRef)
    #expect(podYAML.yaml?.contains("web-frontend-7f98d") == true)
    #expect(podYAML.redacted == false)
    let podEvents = try await session.resourceEvents(for: podRef)
    #expect(podEvents.events?.contains(where: { $0.name == "web-frontend-started" }) == true)
    let stalePodRef = ResourceReference(resource: "pods", name: pod.name, namespace: pod.namespace, uid: "old-uid")
    await #expect(throws: BridgeError.changed) { try await session.resourceYAML(for: stalePodRef) }
    await #expect(throws: BridgeError.changed) { try await session.resourceEvents(for: stalePodRef) }
    let result = try await session.logs(for: pod, container: container)
    #expect(result.logs?.isEmpty == false)
    let prevResult = try await session.logs(for: pod, container: container, previous: true)
    #expect(prevResult.logs?.contains("synthetic previous shutdown") == true)
    let stale = Request(action: .logs, kubeconfig: connection.config, context: connection.current,
                        namespace: pod.namespace, name: pod.name, uid: "old-uid", container: container)
    await #expect(throws: BridgeError.changed) { try await bridge.send(stale) }
    let crashLoop = try #require(session.pods.first { $0.name == "diag-crashloop" })
    session.selection = crashLoop.uid
    let crashDiag = try await session.podDiagnostics(for: crashLoop)
    let apiDiag = try #require(crashDiag.containers.first { $0.name == "api" && !$0.isInit })
    #expect(apiDiag.state == "Waiting" && apiDiag.reason == "CrashLoopBackOff")
    #expect(apiDiag.ready == false && apiDiag.restarts == 3)
    #expect(apiDiag.lastReason == "Error" && apiDiag.lastExitCode == 1 && apiDiag.lastFinishedAt != nil)
    let crashPrev = try await session.logs(for: crashLoop, container: "api", previous: true)
    #expect(crashPrev.logs?.contains("synthetic api stopped with exit code 1") == true)
    let oomPod = try #require(session.pods.first { $0.name == "diag-oomkilled" })
    session.selection = oomPod.uid
    let oomDiag = try await session.podDiagnostics(for: oomPod)
    let oomContainer = try #require(oomDiag.containers.first { $0.name == "api" && !$0.isInit })
    #expect(oomContainer.state == "Terminated" && oomContainer.reason == "OOMKilled" && oomContainer.exitCode == 137)
    await #expect(throws: BridgeError.previousLogsMissing) {
        try await session.logs(for: oomPod, container: "api", previous: true)
    }
    let failed = try #require(session.pods.first { $0.name == "diag-init-failed" })
    #expect(failed.containers.contains("setup"))
    session.selection = failed.uid
    let failedDiag = try await session.podDiagnostics(for: failed)
    let setupDiag = try #require(failedDiag.containers.first { $0.name == "setup" && $0.isInit })
    #expect(setupDiag.state == "Terminated" && setupDiag.reason == "Error" && setupDiag.exitCode == 2)
    let initLogs = try await session.logs(for: failed, container: "setup")
    #expect(initLogs.logs?.isEmpty == false)
    session.selectResource(.nodes)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.resource == .nodes)
    #expect(session.namespace == "apps")
    #expect(session.nodes.count >= 2)
    #expect(session.nodes.allSatisfy { !$0.uid.isEmpty && !$0.name.isEmpty && !$0.status.isEmpty })
    let nodeUIDs = Set(session.nodes.map(\.uid))
    #expect(nodeUIDs.count == session.nodes.count)
    let firstNode = session.nodes[0]
    let secondNode = session.nodes[1]
    session.selection = firstNode.uid
    #expect(session.selectedNode?.uid == firstNode.uid)
    session.selection = secondNode.uid
    #expect(session.selectedNode?.uid == secondNode.uid)
    session.selection = nil
    session.selectResource(.deployments)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.resource == .deployments)
    #expect(session.namespace == "apps")
    #expect(!session.deployments.isEmpty)
    #expect(session.deployments.allSatisfy {
        $0.namespace == "apps" && !$0.uid.isEmpty && !$0.name.isEmpty && !$0.status.isEmpty
    })
    session.selectResource(.services)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.resource == .services)
    #expect(session.namespace == "apps")
    #expect(!session.services.isEmpty)
    #expect(session.services.allSatisfy { $0.namespace == "apps" && !$0.uid.isEmpty && !$0.name.isEmpty })
    let service = try #require(session.services.first { $0.name == "web-service" })
    session.search = "web-service"
    #expect(session.filteredServices.contains(service))
    session.selection = service.uid
    #expect(session.selectedService == service)
    session.search = "no-such-service"
    #expect(session.selectedService == nil)

    session.selectResource(.ingresses)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.resource == .ingresses)
    #expect(session.namespace == "apps")
    #expect(session.search.isEmpty)
    #expect(!session.ingresses.isEmpty)
    #expect(session.ingresses.allSatisfy { $0.namespace == "apps" && !$0.uid.isEmpty && !$0.name.isEmpty })
    let ingress = try #require(session.ingresses.first { $0.name == "web-ingress" })
    session.search = "example.local"
    #expect(session.filteredIngresses.contains(ingress))
    session.selection = ingress.uid
    #expect(session.selectedIngress == ingress)
    session.search = "no-such-ingress"
    #expect(session.selectedIngress == nil)

    session.selectResource(.events)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.resource == .events)
    #expect(session.namespace == "apps")
    #expect(session.search.isEmpty)
    #expect(!session.events.isEmpty)
    #expect(session.events.allSatisfy { $0.namespace == "apps" && !$0.uid.isEmpty && !$0.name.isEmpty })
    let event = try #require(session.events.first { $0.name == "web-frontend-started" })
    session.search = "Started"
    #expect(session.filteredEvents.contains(event))
    session.selection = event.uid
    #expect(session.selectedEvent == event)
    session.search = "no-such-event"
    #expect(session.selectedEvent == nil)

    // Catalog resources: cluster-scoped UID fallback and metadata-only redaction.
    session.selectResource(.namespaceList)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.resource == .namespaceList)
    #expect(session.namespace == "apps")
    let defaultNS = try #require(session.items.first { $0.name == "default" })
    #expect(defaultNS.uid.isEmpty && defaultNS.namespace.isEmpty && defaultNS.id == "/default")
    session.selection = defaultNS.id
    #expect(session.selectedItem == defaultNS)
    let nsRef = try #require(session.selectedReference)
    #expect(nsRef == ResourceReference(resource: "namespaces", name: "default", namespace: "", uid: ""))
    await #expect(throws: BridgeError.changed) { try await session.resourceYAML(for: nsRef) }
    await #expect(throws: BridgeError.changed) { try await session.resourceEvents(for: nsRef) }

    session.selectResource(.persistentVolumes)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.resource == .persistentVolumes)
    let pv = try #require(session.items.first { $0.name == "pv-data-01" })
    #expect(pv.uid.isEmpty && pv.namespace.isEmpty && pv.id == "/pv-data-01")
    session.selection = pv.id
    #expect(session.selectedItem == pv)

    // Namespaced catalog resources in "apps".
    let appsExpectations: [(ResourceKind, String)] = [
        (.replicaSets, "web-frontend-7f98d"),
        (.statefulSets, "db-cluster"),
        (.jobs, "db-migrate"),
        (.cronJobs, "backup-nightly"),
        (.networkPolicies, "default-deny-ingress"),
        (.configMaps, "app-config"),
        (.secrets, "app-secrets"),
        (.persistentVolumeClaims, "data-pvc")
    ]
    for (kind, expectedName) in appsExpectations {
        session.selectResource(kind)
        try await waitFor { !session.loading }
        #expect(session.error == nil, "Failed loading \(kind.rawValue)")
        #expect(session.resource == kind)
        #expect(session.namespace == "apps")
        #expect(session.items.allSatisfy { $0.namespace == "apps" && !$0.name.isEmpty })
        let match = try #require(session.items.first { $0.name == expectedName })
        session.selection = match.id
        #expect(session.selectedItem == match)
        if kind == .secrets {
            let keys = match.lists["dataKeys"] ?? []
            #expect(keys.contains("api-key"))
            #expect(keys.contains("binary.dat"))
            let canaries = [
                "canary-plaintext-secret-token",
                "canary-db-password-string-data",
                "canary-last-applied-annotation-value",
                "canary-annotation-leak"
            ]
            let allText = ([match.uid, match.name, match.namespace]
                + Array(match.fields.values)
                + match.lists.values.flatMap { $0 }).joined(separator: "\n")
            for canary in canaries {
                #expect(!allText.contains(canary), "Secret canary leaked: \(canary)")
            }
            let secretRef = try #require(session.selectedReference)
            #expect(secretRef == ResourceReference(resource: "secrets", name: "app-secrets", namespace: "apps", uid: match.uid))
            let secretYAML = try await session.resourceYAML(for: secretRef)
            #expect(secretYAML.redacted == true)
            let yamlText = try #require(secretYAML.yaml)
            #expect(yamlText.contains("app-secrets"))
            for canary in canaries {
                #expect(!yamlText.contains(canary), "Secret YAML canary leaked: \(canary)")
            }
        }
        if kind == .configMaps {
            #expect((match.lists["dataKeys"] ?? []).contains("config.json"))
        }
        if kind == .networkPolicies {
            #expect((match.lists["policyTypes"] ?? []).contains("Ingress"))
        }
    }

    // DaemonSet lives in kube-system in the default fixture.
    session.selectResource(.daemonSets)
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    #expect(session.items.isEmpty)
    session.selectNamespace("")
    try await waitFor { !session.loading }
    #expect(session.error == nil)
    let ds = try #require(session.items.first { $0.name == "node-exporter" })
    #expect(ds.namespace == "kube-system")
    #expect((ds.lists["images"] ?? []).contains("prom/node-exporter:v1.7.0"))
    session.search = "node-exporter"
    session.selection = ds.id
    #expect(session.selectedItem == ds)
    session.search = "no-such-daemonset"
    #expect(session.selectedItem == nil)

    session.refresh()
    session.disconnect()
    #expect(session.connection == nil && session.selected == nil && session.pods.isEmpty)
    #expect(session.resource == .pods && session.nodes.isEmpty && session.deployments.isEmpty)
    #expect(session.services.isEmpty && session.ingresses.isEmpty && session.events.isEmpty && session.items.isEmpty)
    #expect(session.selectedNode == nil && session.selectedDeployment == nil)
    #expect(session.selectedService == nil && session.selectedIngress == nil && session.selectedEvent == nil)
    #expect(session.selectedItem == nil)
}

@Test(.enabled(if: ProcessInfo.processInfo.environment["NODUS_TEST_FIXTURE"] != nil))
@MainActor
func readsHelmAndGitOpsThroughBundledHelper() async throws {
    try await withFixtureSession(["--helm-scenarios", "--gitops-scenarios"]) { session in
        // Helm list and history scoped to "apps".
        session.selectResource(.helm)
        try await waitFor { !session.loading }
        #expect(session.error == nil)
        #expect(session.resource == .helm)
        #expect(session.namespace == "apps")
        let gateway = try #require(session.helm.first { $0.name == "gateway" && $0.namespace == "apps" })
        #expect(gateway.revision == 4 && gateway.chart == "edge-proxy" && gateway.status == "deployed")
        session.selection = gateway.uid
        #expect(session.selectedHelm == gateway)
        #expect(session.selectedReference == nil)
        let history = try await session.helmHistory(for: gateway)
        #expect(history.count == 4)
        #expect(history.first?.uid == gateway.uid)
        #expect(history.map(\.revision) == [4, 3, 2, 1])

        // All-namespaces Helm includes kube-system metrics.
        session.selectNamespace("")
        try await waitFor { !session.loading }
        #expect(session.error == nil)
        #expect(session.helm.contains { $0.name == "metrics" && $0.namespace == "kube-system" })

        // GitOps across Argo CD and Flux.
        session.selectResource(.gitOps)
        try await waitFor { !session.loading }
        #expect(session.error == nil)
        #expect(session.resource == .gitOps)
        let result = try #require(session.gitOps)
        #expect(!result.installed.isEmpty)
        #expect(result.items.contains { $0.name == "payments-api" && $0.provider == "Argo CD" })
        session.gitOpsProvider = "Argo CD"
        #expect(!session.filteredGitOps.isEmpty)
        #expect(session.filteredGitOps.allSatisfy { $0.provider == "Argo CD" })
        let argoApp = try #require(session.filteredGitOps.first { $0.name == "payments-api" })
        session.selection = argoApp.uid
        #expect(session.selectedGitOps == argoApp)
        #expect(session.selectedReference == nil)
        session.gitOpsProvider = "Flux"
        #expect(session.selectedGitOps == nil)

        session.disconnect()
        #expect(session.resource == .pods && session.helm.isEmpty && session.helmSkipped == 0)
        #expect(session.gitOps == nil && session.gitOpsProvider.isEmpty)
        #expect(session.selectedHelm == nil && session.selectedGitOps == nil)
    }
}

@Test(.enabled(if: ProcessInfo.processInfo.environment["NODUS_TEST_FIXTURE"] != nil))
@MainActor
func readsMonitoringThroughBundledHelper() async throws {
    try await withFixtureSession(["--telemetry-scenarios", "--incident-scenarios", "--certificate-scenarios"]) { session in
        session.selection = try #require(session.pods.first { $0.name == "web-frontend-7f98d" }).uid
        let pod = try #require(session.selectedReference)
        let sample = try await session.metrics(for: pod)
        #expect(sample.usage.cpu?.value == 0.125)
        #expect(sample.usage.memory?.value == 64)
        #expect(sample.containers?.first?.name == "frontend")

        session.selectResource(.nodes)
        try await waitFor { !session.loading }
        session.selection = try #require(session.nodes.first { $0.name == "node-worker-1" }).uid
        let node = try #require(session.selectedReference)
        let usage = try await session.metrics(for: node)
        #expect(usage.usage.cpu?.value == 0.75)
        #expect(usage.usage.memory?.value == 256)

        session.selectResource(.health)
        try await waitFor { !session.loading }
        #expect(session.health?.sources["pods"] == "ok")
        #expect(session.health?.issues.isEmpty == false)
        session.selectResource(.incidents)
        try await waitFor { !session.loading }
        let groups = try #require(session.incidents?.groups)
        #expect(groups.contains { $0.ownerName == "diag-shop" && $0.members.count >= 2 })

        session.selectResource(.certificates)
        try await waitFor { !session.loading }
        let certs = try #require(session.certificates?.certificates)
        let web = try #require(certs.first { $0.name == "web-cert" })
        #expect(web.ingresses.contains("web-ingress"))
        #expect(computeCertificateStatus(web).tone == .expiringSoon)
        let expired = try #require(certs.first { $0.name == "expired-cert" })
        #expect(computeCertificateStatus(expired).tone == .expired)
        session.selectNamespace("kube-system")
        try await waitFor { !session.loading }
        #expect(session.error == .notFound)
        #expect(session.certificates == nil)
    }
}

@MainActor
func withFixtureSession(_ scenarios: [String], check: @MainActor (Session) async throws -> Void) async throws {
    let env = ProcessInfo.processInfo.environment
    let helper = try #require(env["NODUS_TEST_HELPER"])
    let fixture = try #require(env["NODUS_TEST_FIXTURE"])
    let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: false)
    defer { try? FileManager.default.removeItem(at: folder) }
    let server = Process()
    server.executableURL = URL(fileURLWithPath: fixture)
    server.arguments = ["--listen=127.0.0.1:0", "--out-dir", folder.path] + scenarios
    server.standardOutput = FileHandle.nullDevice
    server.standardError = FileHandle.nullDevice
    try server.run()
    defer {
        if server.isRunning { server.terminate() }
        server.waitUntilExit()
    }

    let file = folder.appendingPathComponent("fixture-kubeconfig.yaml")
    let bridge = Bridge(executable: URL(fileURLWithPath: helper))
    let session = Session(bridge: bridge)
    defer { session.disconnect() }
    try await waitFor { FileManager.default.fileExists(atPath: file.path) }
    session.inspect(file)
    try await waitFor { !session.importing }
    #expect(session.importError == nil)
    let connection = try #require(session.pending)
    session.connect(connection, to: connection.current, namespace: "apps")
    try await waitFor { !session.loading }
    #expect(session.error == nil)

    try await check(session)
}

@MainActor
private func waitFor(_ condition: () -> Bool) async throws {
    let deadline = ContinuousClock.now.advanced(by: .seconds(10))
    while !condition() {
        guard ContinuousClock.now < deadline else { throw BridgeError.timeout }
        try await Task.sleep(for: .milliseconds(25))
    }
}
