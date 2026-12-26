import Foundation
import Testing
@testable import Nodus

@Test func topologyModelsDecodeWireJSONAndRequestMatchesContract() throws {
    let encoder = JSONEncoder()
    let decoder = JSONDecoder()

    let req = Request(action: .topology, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let reqObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(req)) as? [String: Any])
    #expect(reqObj["action"] as? String == "topology")
    #expect(reqObj["context"] as? String == "demo")
    #expect(reqObj["kubeconfig"] != nil)
    #expect(reqObj["namespace"] as? String == "apps")
    #expect(reqObj["resource"] == nil)
    #expect(reqObj["name"] == nil)
    #expect(reqObj["uid"] == nil)
    #expect(reqObj["container"] == nil)

    let json = #"""
    {
      "topology": {
        "namespace": "apps",
        "sources": {
          "ingresses": "ok",
          "services": "ok",
          "endpointslices": "forbidden",
          "deployments": "ok",
          "replicasets": "ok",
          "pods": "unavailable"
        },
        "nodes": [
          { "uid": "ing-1", "name": "web-ingress", "resource": "ingresses" },
          { "uid": "svc-1", "name": "web-service", "resource": "services" }
        ],
        "edges": [
          { "from": "ing-1", "to": "svc-1", "relation": "backend", "readiness": "" }
        ],
        "truncated": true
      }
    }
    """#
    let graph = try #require(decoder.decode(Response.self, from: Data(json.utf8)).topology)
    #expect(graph.namespace == "apps")
    #expect(graph.sources["endpointslices"] == "forbidden")
    #expect(graph.sources["pods"] == "unavailable")
    #expect(graph.truncated == true)
    #expect(graph.nodes.count == 2)
    #expect(graph.nodes[0].id == "ing-1")
    #expect(graph.nodes[0].matches("web-ingress ingresses"))
    #expect(!graph.nodes[0].matches("services"))
    #expect(graph.edges == [TopologyEdge(from: "ing-1", to: "svc-1", relation: "backend", readiness: "")])
    #expect(Set(graph.nodes).count == 2)
    #expect(Set(graph.edges).count == 1)
}

@Test @MainActor
func topologyScopeValidationPartialSearchNeighborSelectionAndStaleGuards() async throws {
    let ing = TopologyNode(uid: "ing-1", name: "web-ingress", resource: "ingresses")
    let svc = TopologyNode(uid: "svc-1", name: "web-service", resource: "services")
    let validGraph = TopologyGraph(
        namespace: "apps",
        sources: [
            "ingresses": "ok", "services": "ok", "endpointslices": "ok",
            "deployments": "ok", "replicasets": "ok", "pods": "ok"
        ],
        nodes: [ing, svc],
        edges: [TopologyEdge(from: "ing-1", to: "svc-1", relation: "backend", readiness: "")],
        truncated: false
    )
    let partialEmptyGraph = TopologyGraph(
        namespace: "partial",
        sources: [
            "ingresses": "forbidden", "services": "unavailable", "endpointslices": "limit",
            "deployments": "ok", "replicasets": "ok", "pods": "ok"
        ],
        nodes: [],
        edges: [],
        truncated: true
    )

    let responseBox = TopologyResponseBox()
    let gate = TopologyAsyncGate()
    let log = TopologyRequestLog()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps", "partial", "slow"], truncated: false)
            case .pods:
                return Response(pods: [], truncated: false)
            case .topology:
                if request.namespace == "slow" {
                    try? await gate.wait()
                    return Response(topology: TopologyGraph(
                        namespace: "slow", sources: ["pods": "ok"], nodes: [], edges: [], truncated: false
                    ))
                }
                if request.namespace == "partial" {
                    return Response(topology: partialEmptyGraph)
                }
                return await responseBox.get() ?? Response(topology: validGraph)
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeTopologyConnection()

    // Starting on topology with empty namespace sends no request.
    session.connect(file, to: "ctx-a", namespace: "", startingAt: .topology)
    try await waitTopology { !session.namespacesLoading }
    #expect(session.resource == .topology)
    #expect(!session.loading)
    #expect(session.error == nil)
    #expect(session.topology == nil)
    #expect(await log.count(for: .topology) == 0)

    // Whitespace-only namespace also sends no request.
    session.selectNamespace("   ")
    #expect(!session.loading && session.error == nil && session.topology == nil)
    #expect(await log.count(for: .topology) == 0)

    // Valid namespace loads topology, blocks generic YAML/Events, and supports neighbor selection outside search.
    session.selectNamespace("apps")
    try await waitTopology { !session.loading }
    let req = try #require(await log.last(for: .topology))
    #expect(req.namespace == "apps" && req.resource == nil && req.name == nil && req.uid == nil)
    #expect(session.topology == validGraph)
    #expect(session.selectedReference == nil)
    let forbiddenRef = ResourceReference(resource: "topology", name: "web-ingress", namespace: "apps", uid: "ing-1")
    await #expect(throws: BridgeError.changed) { try await session.resourceYAML(for: forbiddenRef) }
    await #expect(throws: BridgeError.changed) { try await session.resourceEvents(for: forbiddenRef) }

    session.search = "web-service"
    #expect(session.filteredTopologyNodes == [svc])
    // Selecting a neighbor outside the active search query still resolves against the whole graph.
    session.selection = ing.uid
    #expect(session.selectedTopologyNode == ing)
    session.search = ""
    #expect(session.filteredTopologyNodes == [ing, svc])

    // Partial empty result with truncation is accepted cleanly.
    session.selectNamespace("partial")
    try await waitTopology { !session.loading }
    #expect(session.error == nil)
    #expect(session.topology == partialEmptyGraph)
    #expect(session.truncated == true)

    // Response integrity guards: wrong namespace, empty UID, duplicate UID, dangling edges.
    session.selectNamespace("apps")
    try await waitTopology { !session.loading }
    let invalidGraphs = [
        TopologyGraph(namespace: "other", sources: [:], nodes: [], edges: [], truncated: false),
        TopologyGraph(namespace: "apps", sources: [:], nodes: [TopologyNode(uid: "", name: "bad", resource: "pods")], edges: [], truncated: false),
        TopologyGraph(namespace: "apps", sources: [:], nodes: [ing, ing], edges: [], truncated: false),
        TopologyGraph(namespace: "apps", sources: [:], nodes: [ing], edges: [TopologyEdge(from: "ing-1", to: "missing", relation: "backend", readiness: "")], truncated: false)
    ]
    for bad in invalidGraphs {
        await responseBox.set(Response(topology: bad))
        session.refresh()
        try await waitTopology { !session.loading }
        #expect(session.error == .helper)
        #expect(session.topology == nil)
    }
    await responseBox.set(nil)

    // Stale in-flight response after switching back to empty namespace is discarded.
    session.selectNamespace("slow")
    try await waitTopology { await gate.isWaiting() }
    session.selectNamespace("")
    #expect(!session.loading && session.error == nil && session.topology == nil)
    let countAfterEmpty = await log.count(for: .topology)
    await gate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))
    #expect(session.topology == nil)
    #expect(await log.count(for: .topology) == countAfterEmpty)

    // Switching resources and disconnecting clear topology state.
    session.selectNamespace("apps")
    try await waitTopology { !session.loading }
    #expect(session.topology == validGraph)
    session.selection = ing.uid
    session.selectResource(.pods)
    try await waitTopology { !session.loading }
    #expect(session.topology == nil && session.selectedTopologyNode == nil)
    session.disconnect()
    #expect(session.topology == nil && session.selectedTopologyNode == nil)
}

@Test(.enabled(if: ProcessInfo.processInfo.environment["NODUS_TEST_FIXTURE"] != nil))
@MainActor
func readsTopologyThroughBundledHelper() async throws {
    try await withFixtureSession([]) { session in
        session.selectResource(.topology)
        try await waitTopology { !session.loading }
        #expect(session.error == nil)
        #expect(session.resource == .topology)
        #expect(session.namespace == "apps")
        #expect(session.selectedReference == nil)

        let graph = try #require(session.topology)
        #expect(graph.namespace == "apps")
        #expect(graph.sources["ingresses"] == "ok")
        #expect(graph.sources["services"] == "ok")
        #expect(graph.sources["deployments"] == "ok")
        #expect(graph.sources["replicasets"] == "ok")
        #expect(graph.sources["pods"] == "ok")
        #expect(graph.sources["endpointslices"] != nil)

        #expect(graph.nodes.contains(TopologyNode(uid: "ing-uid-01", name: "web-ingress", resource: "ingresses")))
        #expect(graph.nodes.contains(TopologyNode(uid: "svc-uid-01", name: "web-service", resource: "services")))
        #expect(graph.nodes.contains(TopologyNode(uid: "deploy-uid-01", name: "web-frontend", resource: "deployments")))
        #expect(graph.nodes.contains(TopologyNode(uid: "rs-uid-01", name: "web-frontend-7f98d", resource: "replicasets")))
        #expect(graph.nodes.contains { $0.name == "web-frontend-7f98d" && $0.resource == "pods" })

        let nodeIDs = Set(graph.nodes.map(\.uid))
        #expect(nodeIDs.count == graph.nodes.count)
        #expect(graph.edges.allSatisfy { nodeIDs.contains($0.from) && nodeIDs.contains($0.to) })
        #expect(graph.edges.contains(TopologyEdge(from: "ing-uid-01", to: "svc-uid-01", relation: "backend", readiness: "")))

        // Neighbor lookup works even when search filters to another node.
        session.search = "web-service"
        #expect(session.filteredTopologyNodes.contains { $0.uid == "svc-uid-01" })
        session.selection = "ing-uid-01"
        #expect(session.selectedTopologyNode?.uid == "ing-uid-01")
        session.search = ""

        // Clearing namespace suppresses further requests and resets state.
        session.selectNamespace("")
        #expect(!session.loading && session.error == nil && session.topology == nil)
    }
}

private func makeTopologyConnection() throws -> Connection {
    let ctx = KubeContext(name: "ctx-a", server: "https://ctx-a.example.invalid", supported: true, insecureTLS: false)
    return try Connection(
        config: Data("kubeconfig".utf8),
        response: Response(contexts: [ctx], currentContext: "ctx-a")
    )
}

@MainActor
private func waitTopology(_ condition: () async -> Bool) async throws {
    let deadline = ContinuousClock.now.advanced(by: .seconds(10))
    while !(await condition()) {
        guard ContinuousClock.now < deadline else { throw BridgeError.timeout }
        try await Task.sleep(for: .milliseconds(10))
    }
}

private actor TopologyRequestLog {
    private var requests: [Request] = []

    func append(_ request: Request) { requests.append(request) }
    func count(for action: Request.Action) -> Int { requests.filter { $0.action == action }.count }
    func last(for action: Request.Action) -> Request? { requests.last { $0.action == action } }
}

private actor TopologyResponseBox {
    private var response: Response?

    func set(_ next: Response?) { response = next }
    func get() -> Response? { response }
}

private final class TopologyAsyncGate: @unchecked Sendable {
    private let lock = NSLock()
    private var waiters: [UUID: CheckedContinuation<Void, any Error>] = [:]
    private var released = false

    func isWaiting() async -> Bool {
        lock.withLock { !waiters.isEmpty }
    }

    func wait() async throws {
        let id = UUID()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, any Error>) in
                let action: Int = lock.withLock {
                    if Task.isCancelled { return -1 }
                    if released { return 1 }
                    waiters[id] = continuation
                    return 0
                }
                if action == -1 {
                    continuation.resume(throwing: CancellationError())
                } else if action == 1 {
                    continuation.resume()
                }
            }
        } onCancel: {
            let continuation = lock.withLock { waiters.removeValue(forKey: id) }
            continuation?.resume(throwing: CancellationError())
        }
    }

    func resumeAll() async {
        let pending = lock.withLock {
            released = true
            let values = Array(waiters.values)
            waiters.removeAll()
            return values
        }
        for continuation in pending {
            continuation.resume()
        }
    }
}
