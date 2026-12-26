import Foundation
import Testing
@testable import Nodus

@Test func discoveryModelsDecodeWireJSONAndRequestsMatchContract() throws {
    let encoder = JSONEncoder()
    let decoder = JSONDecoder()

    // 1. Discovery catalog request: context + kubeconfig ONLY.
    let discoveryReq = Request(action: .discovery, kubeconfig: Data("cfg".utf8), context: "demo")
    let discoveryObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(discoveryReq)) as? [String: Any])
    #expect(discoveryObj["action"] as? String == "discovery")
    #expect(discoveryObj["context"] as? String == "demo")
    #expect(discoveryObj["kubeconfig"] != nil)
    #expect(discoveryObj["resource"] == nil)
    #expect(discoveryObj["namespace"] == nil)
    #expect(discoveryObj["name"] == nil)
    #expect(discoveryObj["uid"] == nil)
    #expect(discoveryObj["container"] == nil)

    let discoveryJSON = #"""
    {
      "discovery": {
        "resources": [
          {
            "group": "",
            "version": "v1",
            "resource": "pods",
            "kind": "Pod",
            "namespaced": true,
            "verbs": ["get", "list", "watch"],
            "canonicalResource": "pods",
            "browsable": false
          },
          {
            "group": "example.test",
            "version": "v1",
            "resource": "widgets",
            "kind": "Widget",
            "namespaced": true,
            "verbs": ["get", "list", "watch"],
            "browsable": true
          }
        ],
        "fetchedAt": "2026-12-26T10:00:00.123456789Z",
        "partial": true,
        "failures": [
          {
            "group": "broken.test",
            "version": "v1",
            "code": "UNREACHABLE",
            "message": "API group could not be discovered"
          }
        ]
      }
    }
    """#
    let discovery = try #require(decoder.decode(Response.self, from: Data(discoveryJSON.utf8)).discovery)
    #expect(discovery.fetchedAt == "2026-12-26T10:00:00.123456789Z")
    #expect(discovery.partial == true)
    #expect(discovery.failures == [
        DiscoveryFailure(group: "broken.test", version: "v1", code: "UNREACHABLE", message: "API group could not be discovered")
    ])
    #expect(discovery.resources.count == 2)
    #expect(discovery.resources[0].id == "/v1/pods")
    #expect(discovery.resources[0].canonicalResource == "pods")
    #expect(discovery.resources[0].browsable == false)
    #expect(discovery.resources[0].matches("/v1/pods pod list"))
    #expect(discovery.resources[1].id == "example.test/v1/widgets")
    #expect(discovery.resources[1].canonicalResource == nil)
    #expect(discovery.resources[1].browsable == true)
    #expect(discovery.resources[1].matches("example.test widget watch"))
    #expect(!discovery.resources[1].matches("configmap"))
    #expect(Set(discovery.resources).count == 2)

    // 2. Custom resources request & response.
    let crAllReq = Request(action: .customResources, kubeconfig: Data("cfg".utf8), context: "demo", resource: "example.test/v1/widgets")
    let crAllObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(crAllReq)) as? [String: Any])
    #expect(crAllObj["action"] as? String == "customResources")
    #expect(crAllObj["resource"] as? String == "example.test/v1/widgets")
    #expect(crAllObj["namespace"] == nil)
    #expect(crAllObj["name"] == nil && crAllObj["uid"] == nil && crAllObj["container"] == nil)

    let crNSReq = Request(action: .customResources, kubeconfig: Data("cfg".utf8), context: "demo", resource: "example.test/v1/widgets", namespace: "apps")
    let crNSObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(crNSReq)) as? [String: Any])
    #expect(crNSObj["namespace"] as? String == "apps")

    let crJSON = #"""
    {
      "customResources": {
        "target": { "group": "example.test", "version": "v1", "resource": "widgets" },
        "kind": "Widget",
        "namespaced": true,
        "items": [
          { "uid": "w-1", "name": "demo-widget", "namespace": "apps", "createdAt": 1700000000 },
          { "uid": "w-2", "name": "no-ts", "namespace": "apps", "createdAt": 0 }
        ],
        "truncated": true
      }
    }
    """#
    let cr = try #require(decoder.decode(Response.self, from: Data(crJSON.utf8)).customResources)
    #expect(cr.target == DiscoveryTarget(group: "example.test", version: "v1", resource: "widgets"))
    #expect(cr.kind == "Widget" && cr.namespaced && cr.truncated)
    #expect(cr.items.count == 2)
    #expect(cr.items[0].id == "w-1" && cr.items[0].createdAt == 1700000000)
    #expect(cr.items[1].id == "w-2" && cr.items[1].createdAt == 0)

    // 3. Custom schema request & response.
    let schemaReq = Request(action: .customSchema, kubeconfig: Data("cfg".utf8), context: "demo", resource: "example.test/v1/widgets")
    let schemaObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(schemaReq)) as? [String: Any])
    #expect(schemaObj["action"] as? String == "customSchema")
    #expect(schemaObj["resource"] as? String == "example.test/v1/widgets")
    #expect(schemaObj["namespace"] == nil && schemaObj["name"] == nil && schemaObj["uid"] == nil && schemaObj["container"] == nil)

    let schemaJSON = #"""
    {
      "customSchema": {
        "target": { "group": "example.test", "version": "v1", "resource": "widgets" },
        "kind": "Widget",
        "namespaced": true,
        "versions": [
          { "name": "v1", "served": true, "storage": true },
          { "name": "v1beta1", "served": true, "storage": false }
        ],
        "fields": [
          { "path": "spec.replicas", "type": "integer", "required": true },
          { "path": "spec.private", "type": "string", "required": false }
        ],
        "truncated": false
      }
    }
    """#
    let schema = try #require(decoder.decode(Response.self, from: Data(schemaJSON.utf8)).customSchema)
    #expect(schema.target == DiscoveryTarget(group: "example.test", version: "v1", resource: "widgets"))
    #expect(schema.kind == "Widget" && schema.namespaced && !schema.truncated)
    #expect(schema.versions == [
        SchemaVersion(name: "v1", served: true, storage: true),
        SchemaVersion(name: "v1beta1", served: true, storage: false)
    ])
    #expect(schema.fields == [
        SchemaField(path: "spec.replicas", type: "integer", required: true),
        SchemaField(path: "spec.private", type: "string", required: false)
    ])
}

@Test @MainActor
func discoveryScopeSearchSelectionBrowsableAndStaleGuards() async throws {
    let podsCore = DiscoveredResource(
        group: "", version: "v1", resource: "pods", kind: "Pod",
        namespaced: true, verbs: ["get", "list"], canonicalResource: "pods", browsable: false
    )
    let widgets = DiscoveredResource(
        group: "example.test", version: "v1", resource: "widgets", kind: "Widget",
        namespaced: true, verbs: ["get", "list", "watch"], canonicalResource: nil, browsable: true
    )
    let gadgets = DiscoveredResource(
        group: "example.test", version: "v1", resource: "gadgets", kind: "Gadget",
        namespaced: false, verbs: ["get", "list"], canonicalResource: nil, browsable: true
    )
    let catalog = DiscoveryResult(
        resources: [podsCore, widgets, gadgets],
        fetchedAt: "2026-12-26T10:00:00Z",
        partial: false,
        failures: []
    )
    let widgetList = CustomResourcesResult(
        target: DiscoveryTarget(group: "example.test", version: "v1", resource: "widgets"),
        kind: "Widget",
        namespaced: true,
        items: [CustomResourceItem(uid: "w-1", name: "demo-widget", namespace: "apps", createdAt: 100)],
        truncated: false
    )
    let gadgetList = CustomResourcesResult(
        target: DiscoveryTarget(group: "example.test", version: "v1", resource: "gadgets"),
        kind: "Gadget",
        namespaced: false,
        items: [CustomResourceItem(uid: "g-1", name: "demo-gadget", namespace: "", createdAt: 101)],
        truncated: false
    )
    let widgetSchema = CustomSchema(
        target: DiscoveryTarget(group: "example.test", version: "v1", resource: "widgets"),
        kind: "Widget",
        namespaced: true,
        versions: [SchemaVersion(name: "v1", served: true, storage: true)],
        fields: [SchemaField(path: "spec.replicas", type: "integer", required: true)],
        truncated: false
    )

    let gate = DiscoveryAsyncGate()
    let shouldWait = DiscoveryFlag()
    let returnWrongTarget = DiscoveryFlag()
    let returnWrongNS = DiscoveryFlag()
    let log = DiscoveryRequestLog()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps", "other"], truncated: false)
            case .pods:
                return Response(pods: [], truncated: false)
            case .discovery:
                return Response(discovery: catalog)
            case .customResources:
                if await shouldWait.get() {
                    try await gate.wait()
                }
                if await returnWrongTarget.get() {
                    return Response(customResources: gadgetList)
                }
                if await returnWrongNS.get() {
                    return Response(customResources: CustomResourcesResult(
                        target: widgetList.target,
                        kind: "Widget",
                        namespaced: true,
                        items: [CustomResourceItem(uid: "w-leak", name: "other-widget", namespace: "other", createdAt: 100)],
                        truncated: false
                    ))
                }
                if request.resource == gadgets.id {
                    return Response(customResources: gadgetList)
                }
                return Response(customResources: widgetList)
            case .customSchema:
                if await shouldWait.get() {
                    try await gate.wait()
                }
                if await returnWrongTarget.get() {
                    return Response(customSchema: CustomSchema(
                        target: gadgetList.target,
                        kind: "Gadget",
                        namespaced: false,
                        versions: [],
                        fields: [],
                        truncated: false
                    ))
                }
                return Response(customSchema: widgetSchema)
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeDiscoveryConnection()
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitDiscovery { !session.loading && !session.namespacesLoading }

    // Discovery is cluster-scoped and sends context + kubeconfig only.
    session.selectResource(.discovery)
    try await waitDiscovery { !session.loading }
    let discReq = try #require(await log.last(for: .discovery))
    #expect(discReq.namespace == nil && discReq.resource == nil && discReq.name == nil && discReq.uid == nil)
    #expect(session.discovery == catalog)
    #expect(session.selectedReference == nil)

    // Changing global session namespace does not clear or re-fetch cluster-wide catalog.
    let discCountBefore = await log.count(for: .discovery)
    session.selectNamespace("other")
    #expect(session.namespace == "other")
    #expect(session.discovery == catalog)
    #expect(await log.count(for: .discovery) == discCountBefore)

    // Selection and search by id (including leading slash on core group).
    session.selection = podsCore.id
    #expect(session.selectedDiscovery == podsCore)
    #expect(session.selectedDiscovery?.id == "/v1/pods")
    // Non-browsable resource and generic YAML/Events are rejected without hitting transport.
    await #expect(throws: BridgeError.changed) { try await session.customResources(for: podsCore, namespace: "") }
    await #expect(throws: BridgeError.changed) { try await session.customSchema(for: podsCore) }
    let forbiddenRef = ResourceReference(resource: "discovery", name: "pods", namespace: "", uid: "p1")
    await #expect(throws: BridgeError.changed) { try await session.resourceYAML(for: forbiddenRef) }
    await #expect(throws: BridgeError.changed) { try await session.resourceEvents(for: forbiddenRef) }
    #expect(await log.count(for: .customResources) == 0)
    #expect(await log.count(for: .customSchema) == 0)

    // Search hides selected item and blocks detail calls.
    session.selection = widgets.id
    #expect(session.selectedDiscovery == widgets)
    session.search = "gadget"
    #expect(session.selectedDiscovery == nil)
    await #expect(throws: BridgeError.changed) { try await session.customResources(for: widgets, namespace: "apps") }
    await #expect(throws: BridgeError.changed) { try await session.customSchema(for: widgets) }
    session.search = ""

    // Namespaced customResources sends namespace; empty string omits it for all namespaces.
    let scoped = try await session.customResources(for: widgets, namespace: "apps")
    #expect(scoped == widgetList)
    let scopedReq = try #require(await log.last(for: .customResources))
    #expect(scopedReq.resource == "example.test/v1/widgets" && scopedReq.namespace == "apps")

    _ = try await session.customResources(for: widgets, namespace: "")
    let allReq = try #require(await log.last(for: .customResources))
    #expect(allReq.resource == "example.test/v1/widgets" && allReq.namespace == nil)

    // Cluster-scoped customResources always omits namespace on wire.
    session.selection = gadgets.id
    let clusterResult = try await session.customResources(for: gadgets, namespace: "apps")
    #expect(clusterResult == gadgetList)
    let clusterReq = try #require(await log.last(for: .customResources))
    #expect(clusterReq.resource == "example.test/v1/gadgets" && clusterReq.namespace == nil)

    // Schema is fetched on demand with no namespace.
    session.selection = widgets.id
    let schema = try await session.customSchema(for: widgets)
    #expect(schema == widgetSchema)
    let schemaReq = try #require(await log.last(for: .customSchema))
    #expect(schemaReq.resource == "example.test/v1/widgets" && schemaReq.namespace == nil)

    // Target mismatch and cross-namespace responses are rejected with .helper.
    await returnWrongTarget.set(true)
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: widgets, namespace: "apps") }
    await #expect(throws: BridgeError.helper) { try await session.customSchema(for: widgets) }
    await returnWrongTarget.set(false)
    await returnWrongNS.set(true)
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: widgets, namespace: "apps") }
    await returnWrongNS.set(false)

    // Stale in-flight responses after refresh or selection change throw BridgeError.changed.
    await shouldWait.set(true)
    let staleCR = Task { try await session.customResources(for: widgets, namespace: "apps") }
    let staleSchema = Task { try await session.customSchema(for: widgets) }
    try await waitDiscovery { await gate.waiterCount() == 2 }
    session.refresh()
    try await waitDiscovery { !session.loading }
    await gate.resumeAll()
    await #expect(throws: BridgeError.changed) { try await staleCR.value }
    await #expect(throws: BridgeError.changed) { try await staleSchema.value }

    // Disconnect clears discovery state.
    session.disconnect()
    #expect(session.discovery == nil && session.selectedDiscovery == nil)
}

@Test @MainActor
func customResourcesAndSchemaValidateIdentityNamespaceUIDsAndServedVersion() async throws {
    let widgets = DiscoveredResource(
        group: "example.test", version: "v1", resource: "widgets", kind: "Widget",
        namespaced: true, verbs: ["get", "list"], canonicalResource: nil, browsable: true
    )
    let gadgets = DiscoveredResource(
        group: "example.test", version: "v1", resource: "gadgets", kind: "Gadget",
        namespaced: false, verbs: ["get", "list"], canonicalResource: nil, browsable: true
    )
    let catalog = DiscoveryResult(
        resources: [widgets, gadgets],
        fetchedAt: "2026-12-26T10:00:00Z",
        partial: false,
        failures: []
    )
    let nextResponse = DiscoveryResponseBox()
    let gate = DiscoveryAsyncGate()
    let shouldWait = DiscoveryFlag()

    let session = Session(
        send: { request in
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps"], truncated: false)
            case .pods:
                return Response(pods: [], truncated: false)
            case .discovery:
                return Response(discovery: catalog)
            case .customResources, .customSchema:
                if await shouldWait.get() {
                    try await gate.wait()
                }
                return await nextResponse.get()
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeDiscoveryConnection()
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitDiscovery { !session.loading && !session.namespacesLoading }
    session.selectResource(.discovery)
    try await waitDiscovery { !session.loading }

    // 1. Namespaced customResources integrity checks.
    session.selection = widgets.id

    // CRD recreated with different kind.
    await nextResponse.set(Response(customResources: CustomResourcesResult(
        target: widgets.target, kind: "OtherWidget", namespaced: true, items: [], truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: widgets, namespace: "apps") }

    // CRD recreated with different scope (namespaced mismatch).
    await nextResponse.set(Response(customResources: CustomResourcesResult(
        target: widgets.target, kind: "Widget", namespaced: false, items: [], truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: widgets, namespace: "") }

    // Namespaced resource in all-namespace scope with empty item namespace.
    await nextResponse.set(Response(customResources: CustomResourcesResult(
        target: widgets.target, kind: "Widget", namespaced: true,
        items: [CustomResourceItem(uid: "w-1", name: "bad-ns", namespace: "", createdAt: 0)],
        truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: widgets, namespace: "") }

    // Empty UID.
    await nextResponse.set(Response(customResources: CustomResourcesResult(
        target: widgets.target, kind: "Widget", namespaced: true,
        items: [CustomResourceItem(uid: "", name: "no-uid", namespace: "apps", createdAt: 0)],
        truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: widgets, namespace: "apps") }

    // Duplicate UID.
    await nextResponse.set(Response(customResources: CustomResourcesResult(
        target: widgets.target, kind: "Widget", namespaced: true,
        items: [
            CustomResourceItem(uid: "dup-1", name: "one", namespace: "apps", createdAt: 0),
            CustomResourceItem(uid: "dup-1", name: "two", namespace: "apps", createdAt: 0)
        ],
        truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: widgets, namespace: "apps") }

    // 2. Cluster-scoped customResources must not return namespaced items or mismatched scope.
    session.selection = gadgets.id

    await nextResponse.set(Response(customResources: CustomResourcesResult(
        target: gadgets.target, kind: "Gadget", namespaced: true, items: [], truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: gadgets, namespace: "") }

    await nextResponse.set(Response(customResources: CustomResourcesResult(
        target: gadgets.target, kind: "Gadget", namespaced: false,
        items: [CustomResourceItem(uid: "g-1", name: "bad-ns", namespace: "apps", createdAt: 0)],
        truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customResources(for: gadgets, namespace: "") }

    // 3. customSchema CRD recreation and served version checks.
    session.selection = widgets.id

    // Mismatched kind.
    await nextResponse.set(Response(customSchema: CustomSchema(
        target: widgets.target, kind: "OtherWidget", namespaced: true,
        versions: [SchemaVersion(name: "v1", served: true, storage: true)],
        fields: [], truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customSchema(for: widgets) }

    // Mismatched namespaced.
    await nextResponse.set(Response(customSchema: CustomSchema(
        target: widgets.target, kind: "Widget", namespaced: false,
        versions: [SchemaVersion(name: "v1", served: true, storage: true)],
        fields: [], truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customSchema(for: widgets) }

    // Requested version absent from versions list.
    await nextResponse.set(Response(customSchema: CustomSchema(
        target: widgets.target, kind: "Widget", namespaced: true,
        versions: [SchemaVersion(name: "v1beta1", served: true, storage: true)],
        fields: [], truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customSchema(for: widgets) }

    // Requested version present but unserved.
    await nextResponse.set(Response(customSchema: CustomSchema(
        target: widgets.target, kind: "Widget", namespaced: true,
        versions: [SchemaVersion(name: "v1", served: false, storage: true)],
        fields: [], truncated: false
    )))
    await #expect(throws: BridgeError.helper) { try await session.customSchema(for: widgets) }

    // Requested version served (even when not storage version) succeeds.
    let servedSchema = CustomSchema(
        target: widgets.target, kind: "Widget", namespaced: true,
        versions: [
            SchemaVersion(name: "v1", served: true, storage: false),
            SchemaVersion(name: "v2", served: true, storage: true)
        ],
        fields: [SchemaField(path: "spec.replicas", type: "integer", required: true)],
        truncated: false
    )
    await nextResponse.set(Response(customSchema: servedSchema))
    #expect(try await session.customSchema(for: widgets) == servedSchema)

    // 4. Changing selection while detail calls are in flight rejects stale responses.
    await shouldWait.set(true)
    let staleCR = Task { try await session.customResources(for: widgets, namespace: "apps") }
    let staleSchema = Task { try await session.customSchema(for: widgets) }
    try await waitDiscovery { await gate.waiterCount() == 2 }
    session.selection = gadgets.id
    await gate.resumeAll()
    await #expect(throws: BridgeError.changed) { try await staleCR.value }
    await #expect(throws: BridgeError.changed) { try await staleSchema.value }
}

private actor DiscoveryResponseBox {
    private var response = Response()

    func set(_ next: Response) { response = next }
    func get() -> Response { response }
}

@Test(.enabled(if: ProcessInfo.processInfo.environment["NODUS_TEST_FIXTURE"] != nil))
@MainActor
func readsDiscoveryCustomResourcesAndSchemaThroughBundledHelper() async throws {
    try await withFixtureSession(["--discovery-scenarios"]) { session in
        session.selectResource(.discovery)
        try await waitDiscovery { !session.loading }
        #expect(session.error == nil)
        #expect(session.resource == .discovery)
        #expect(session.namespace == "apps")
        #expect(session.selectedReference == nil)

        let catalog = try #require(session.discovery)
        #expect(catalog.partial == true)
        #expect(catalog.failures.contains { $0.group == "broken.test" })
        #expect(catalog.resources.contains { $0.group == "" && $0.version == "v1" && $0.resource == "pods" && $0.id == "/v1/pods" && !$0.browsable })

        let widgets = try #require(catalog.resources.first { $0.id == "example.test/v1/widgets" })
        #expect(widgets.browsable && widgets.namespaced && widgets.kind == "Widget")
        session.selection = widgets.id
        #expect(session.selectedDiscovery == widgets)

        // Paginated list in "apps": 501 items (demo-widget + widget-000...widget-499).
        let widgetPage = try await session.customResources(for: widgets, namespace: "apps")
        #expect(widgetPage.target == DiscoveryTarget(group: "example.test", version: "v1", resource: "widgets"))
        #expect(widgetPage.kind == "Widget" && widgetPage.namespaced && !widgetPage.truncated)
        #expect(widgetPage.items.count == 501)
        #expect(widgetPage.items.allSatisfy { $0.namespace == "apps" && !$0.uid.isEmpty })
        #expect(widgetPage.items.contains { $0.name == "demo-widget" })
        #expect(widgetPage.items.contains { $0.name == "widget-499" })

        // Schema for requested version v1.
        let schema = try await session.customSchema(for: widgets)
        #expect(schema.target == DiscoveryTarget(group: "example.test", version: "v1", resource: "widgets"))
        #expect(schema.kind == "Widget" && schema.namespaced && !schema.truncated)
        #expect(schema.versions.contains { $0.name == "v1" && $0.served && $0.storage })
        #expect(schema.versions.contains { $0.name == "v1beta1" && $0.served && !$0.storage })
        #expect(schema.fields.contains { $0.path == "spec.replicas" && $0.type == "integer" && $0.required })
        #expect(schema.fields.contains { $0.path == "spec.private" && $0.type == "string" && !$0.required })

        // Cluster-scoped custom resource omits namespace and returns cluster objects.
        let gadgets = try #require(catalog.resources.first { $0.id == "example.test/v1/gadgets" })
        #expect(gadgets.browsable && !gadgets.namespaced)
        session.selection = gadgets.id
        let gadgetPage = try await session.customResources(for: gadgets, namespace: "")
        #expect(gadgetPage.items.contains { $0.name == "demo-gadget" && $0.namespace.isEmpty })

        // Changing session namespace leaves cluster-wide catalog intact.
        session.selectNamespace("kube-system")
        #expect(session.namespace == "kube-system")
        #expect(session.discovery == catalog)

        // Forbidden resource returns BridgeError.forbidden.
        let locked = try #require(catalog.resources.first { $0.id == "blocked.test/v1/locked" })
        #expect(locked.browsable)
        session.selection = locked.id
        await #expect(throws: BridgeError.forbidden) {
            try await session.customResources(for: locked, namespace: "apps")
        }

        session.disconnect()
        #expect(session.discovery == nil && session.selectedDiscovery == nil)
    }
}

private func makeDiscoveryConnection() throws -> Connection {
    let ctx = KubeContext(name: "ctx-a", server: "https://ctx-a.example.invalid", supported: true, insecureTLS: false)
    return try Connection(
        config: Data("kubeconfig".utf8),
        response: Response(contexts: [ctx], currentContext: "ctx-a")
    )
}

@MainActor
private func waitDiscovery(_ condition: () async -> Bool) async throws {
    let deadline = ContinuousClock.now.advanced(by: .seconds(10))
    while !(await condition()) {
        guard ContinuousClock.now < deadline else { throw BridgeError.timeout }
        try await Task.sleep(for: .milliseconds(10))
    }
}

private actor DiscoveryRequestLog {
    private var requests: [Request] = []

    func append(_ request: Request) { requests.append(request) }
    func count(for action: Request.Action) -> Int { requests.filter { $0.action == action }.count }
    func last(for action: Request.Action) -> Request? { requests.last { $0.action == action } }
}

private actor DiscoveryFlag {
    private var value = false

    func set(_ next: Bool) { value = next }
    func get() -> Bool { value }
}

private final class DiscoveryAsyncGate: @unchecked Sendable {
    private let lock = NSLock()
    private var waiters: [UUID: CheckedContinuation<Void, any Error>] = [:]
    private var released = false

    func waiterCount() async -> Int {
        lock.withLock { waiters.count }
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
