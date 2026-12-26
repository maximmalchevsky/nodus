import Foundation
import Testing
@testable import Nodus

@Test func bridgeRequestAndResponseSupportNamespacesAction() throws {
    let request = Request(action: .namespaces, kubeconfig: Data("cfg".utf8), context: "demo")
    let encoded = try JSONEncoder().encode(request)
    let object = try #require(JSONSerialization.jsonObject(with: encoded) as? [String: Any])
    #expect(object["action"] as? String == "namespaces")
    #expect(object["context"] as? String == "demo")

    let decoded = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"namespaces":["default","apps"],"truncated":true}"#.utf8)
    )
    #expect(decoded.namespaces == ["default", "apps"])
    #expect(decoded.truncated == true)
    #expect(decoded.error == nil)
}

@Test func transientClassificationMatchesExpectedErrors() {
    let transient: [BridgeError] = [.network, .noRoute, .dns, .refused, .timeout, .unreachable]
    let permanent: [BridgeError] = [
        .invalidConfig, .unsupported, .forbidden, .unauthorized, .changed, .notFound,
        .tlsExpired, .tlsHostname, .tlsUntrusted, .tlsFailure,
        .invalidRequest, .tooLarge, .previousLogsMissing, .helper, .file
    ]
    for error in transient {
        #expect(error.isTransientNetwork, "Expected \(error.rawValue) to be transient")
    }
    for error in permanent {
        #expect(!error.isTransientNetwork, "Expected \(error.rawValue) to be permanent")
    }
}

@Test @MainActor
func transientInitialConnectErrorRetriesThenSucceedsWithoutManualRefresh() async throws {
    let pod = makePod(uid: "p1", name: "api-0", namespace: "apps")
    let tracker = RequestTracker()
    let delays = DelayRecorder()

    let session = Session(
        send: { request in
            let index = await tracker.record(request)
            if request.action == .namespaces {
                return Response(namespaces: ["apps"], truncated: false)
            }
            switch index {
            case 1: throw BridgeError.network
            case 2: throw BridgeError.timeout
            default: return Response(pods: [pod], truncated: false)
            }
        },
        retryDelays: [.milliseconds(10), .milliseconds(20)],
        sleep: { delay in
            await delays.record(delay)
        }
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")

    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.error == nil)
    #expect(session.pods == [pod])
    #expect(session.updatedAt != nil)
    #expect(session.namespaces == ["apps"])
    #expect(await tracker.count(for: .pods) == 3)
    #expect(await tracker.count(for: .namespaces) == 1)
    #expect(await delays.values() == [.milliseconds(10), .milliseconds(20)])
}

@Test @MainActor
func transientRetriesAreBounded() async throws {
    let tracker = RequestTracker()
    let delays = DelayRecorder()

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            if request.action == .namespaces {
                return Response(namespaces: [], truncated: false)
            }
            throw BridgeError.refused
        },
        retryDelays: [.milliseconds(5), .milliseconds(15)],
        sleep: { delay in
            await delays.record(delay)
        }
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")

    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.error == .refused)
    #expect(session.pods.isEmpty)
    #expect(session.updatedAt == nil)
    #expect(await tracker.count(for: .pods) == 3)
    #expect(await delays.values() == [.milliseconds(5), .milliseconds(15)])
}

@Test @MainActor
func permanentErrorsNeverRetry() async throws {
    let permanent: [BridgeError] = [
        .unauthorized, .forbidden, .invalidConfig, .unsupported,
        .tlsExpired, .tlsHostname, .tlsUntrusted, .tlsFailure,
        .notFound, .changed, .invalidRequest, .tooLarge, .previousLogsMissing, .helper, .file
    ]
    let file = try makeConnection(contexts: ["ctx-a"])

    for expected in permanent {
        let tracker = RequestTracker()
        let delays = DelayRecorder()
        let session = Session(
            send: { request in
                _ = await tracker.record(request)
                if request.action == .namespaces {
                    return Response(namespaces: [], truncated: false)
                }
                throw expected
            },
            retryDelays: [.milliseconds(10), .milliseconds(20)],
            sleep: { delay in
                await delays.record(delay)
            }
        )

        session.connect(file, to: "ctx-a", namespace: "")
        try await waitUntil { !session.loading && !session.namespacesLoading }
        #expect(session.error == expected)
        #expect(session.pods.isEmpty)
        #expect(session.updatedAt == nil)
        #expect(await tracker.count(for: .pods) == 1, "Permanent error \(expected.rawValue) must not retry")
        #expect(await delays.values().isEmpty)
        session.disconnect()
    }
}

@Test @MainActor
func emptyPodSuccessNeverRetries() async throws {
    let tracker = RequestTracker()
    let delays = DelayRecorder()

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            if request.action == .namespaces {
                return Response(namespaces: [], truncated: false)
            }
            return Response(pods: [], truncated: false)
        },
        retryDelays: [.milliseconds(10), .milliseconds(20)],
        sleep: { delay in
            await delays.record(delay)
        }
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")

    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.error == nil)
    #expect(session.pods.isEmpty)
    #expect(session.updatedAt != nil)
    #expect(await tracker.count(for: .pods) == 1)
    #expect(await delays.values().isEmpty)
}

@Test @MainActor
func explicitRefreshCancelsInFlightRetryAndDoesNotRetry() async throws {
    let tracker = RequestTracker()
    let sleepGate = AsyncGate()
    let sleepCancelled = Flag()

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            if request.action == .namespaces {
                return Response(namespaces: [], truncated: false)
            }
            throw BridgeError.network
        },
        retryDelays: [.seconds(10)],
        maxRetryElapsed: .seconds(30),
        sleep: { _ in
            do {
                try await sleepGate.wait()
            } catch {
                await sleepCancelled.set()
                throw error
            }
        }
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { await sleepGate.isWaiting() }

    session.refresh()
    try await waitUntil { await sleepCancelled.get() && !session.loading && !session.namespacesLoading }

    #expect(await sleepCancelled.get())
    #expect(session.error == .network)
    #expect(await tracker.count(for: .pods) == 2)
}

@Test @MainActor
func disconnectCancelsInFlightPodRetryAndNamespaceDiscovery() async throws {
    let tracker = RequestTracker()
    let sleepGate = AsyncGate()
    let sleepCancelled = Flag()
    let nsGate = AsyncGate()

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            if request.action == .namespaces {
                try? await nsGate.wait()
                return Response(namespaces: ["leaked"], truncated: false)
            }
            throw BridgeError.network
        },
        retryDelays: [.seconds(10)],
        maxRetryElapsed: .seconds(30),
        sleep: { _ in
            do {
                try await sleepGate.wait()
            } catch {
                await sleepCancelled.set()
                throw error
            }
        }
    )

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil {
        let sleeping = await sleepGate.isWaiting()
        let discovering = await nsGate.isWaiting()
        return sleeping && discovering
    }

    session.disconnect()
    try await waitUntil { await sleepCancelled.get() }
    await nsGate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))

    #expect(session.context == nil)
    #expect(session.connection == nil)
    #expect(session.loading == false)
    #expect(session.namespacesLoading == false)
    #expect(session.namespacesLimited == false)
    #expect(session.namespaces.isEmpty)
    #expect(session.pods.isEmpty)
    #expect(session.error == nil)
    #expect(await tracker.count(for: .pods) == 1)
}

@Test @MainActor
func namespaceSwitchCancelsPendingInitialRetry() async throws {
    let tracker = RequestTracker()
    let sleepGate = AsyncGate()
    let sleepCancelled = Flag()
    let appsPod = makePod(uid: "apps-1", name: "web", namespace: "apps")

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            if request.action == .namespaces {
                return Response(namespaces: ["apps", "default"], truncated: false)
            }
            if request.namespace == "apps" {
                return Response(pods: [appsPod], truncated: false)
            }
            throw BridgeError.dns
        },
        retryDelays: [.seconds(10)],
        maxRetryElapsed: .seconds(30),
        sleep: { _ in
            do {
                try await sleepGate.wait()
            } catch {
                await sleepCancelled.set()
                throw error
            }
        }
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { await sleepGate.isWaiting() }

    session.selectNamespace("apps")
    try await waitUntil { await sleepCancelled.get() && !session.loading && !session.namespacesLoading }

    #expect(await sleepCancelled.get())
    #expect(session.namespace == "apps")
    #expect(session.pods == [appsPod])
    #expect(session.error == nil)
    #expect(session.namespaces == ["apps", "default"])
    #expect(await tracker.count(for: .pods) == 2)
    #expect(await tracker.count(for: .namespaces) == 1)
}

@Test @MainActor
func contextSwitchPreventsStaleNamespaceAndPodLeakage() async throws {
    let ctxAPodsGate = AsyncGate()
    let ctxANsGate = AsyncGate()
    let podA = makePod(uid: "a-1", name: "pod-a", namespace: "ns-a")
    let podB = makePod(uid: "b-1", name: "pod-b", namespace: "ns-b")

    let session = Session(
        send: { request in
            if request.context == "ctx-a" {
                if request.action == .namespaces {
                    try? await ctxANsGate.wait()
                    return Response(namespaces: ["ns-a"], truncated: true)
                }
                try? await ctxAPodsGate.wait()
                return Response(pods: [podA], truncated: false)
            }
            if request.action == .namespaces {
                return Response(namespaces: ["ns-b"], truncated: false)
            }
            return Response(pods: [podB], truncated: false)
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a", "ctx-b"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil {
        let podsWaiting = await ctxAPodsGate.isWaiting()
        let nsWaiting = await ctxANsGate.isWaiting()
        return podsWaiting && nsWaiting
    }

    session.connect(file, to: "ctx-b", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }

    await ctxAPodsGate.resumeAll()
    await ctxANsGate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))

    #expect(session.context?.name == "ctx-b")
    #expect(session.pods == [podB])
    #expect(session.namespaces == ["ns-b"])
    #expect(session.namespacesLimited == false)
}

@Test @MainActor
func namespaceDiscoverySupportsNormalizedLimitedEmptyAndNonMutatingLookup() async throws {
    let appsPod = makePod(uid: "1", name: "api", namespace: "apps")
    let file = try makeConnection(contexts: ["ctx-limited", "ctx-empty", "ctx-fail"])
    let tracker = RequestTracker()

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            switch (request.context, request.action) {
            case ("ctx-limited", .namespaces):
                return Response(namespaces: ["zeta", " apps ", "", "apps", "beta"], truncated: true)
            case ("ctx-limited", .pods):
                return Response(pods: [appsPod], truncated: false)
            case ("ctx-empty", .namespaces):
                return Response(namespaces: [], truncated: false)
            case ("ctx-empty", .pods):
                return Response(pods: [appsPod], truncated: false)
            case ("ctx-fail", .namespaces):
                throw BridgeError.forbidden
            default:
                return Response(pods: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    session.connect(file, to: "ctx-limited", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.namespaces == ["apps", "beta", "zeta"])
    #expect(session.namespacesLimited == true)

    // Direct lookup is non-mutating and does not leak into the active session.
    let emptyLookup = await session.discoverNamespaces(file, to: "ctx-empty")
    #expect(emptyLookup == NamespaceListing(names: [], limited: false))
    let failedLookup = await session.discoverNamespaces(file, to: "ctx-fail")
    #expect(failedLookup == NamespaceListing(names: [], limited: true))
    let missingCountBefore = await tracker.count(for: .namespaces)
    let missingLookup = await session.discoverNamespaces(file, to: "nonexistent")
    #expect(missingLookup == NamespaceListing(names: [], limited: true))
    #expect(await tracker.count(for: .namespaces) == missingCountBefore)
    #expect(session.namespaces == ["apps", "beta", "zeta"])
    #expect(session.namespacesLimited == true)

    // Connecting to a cluster with an authoritative empty namespace list keeps it empty.
    session.connect(file, to: "ctx-empty", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.namespaces.isEmpty)
    #expect(session.namespacesLimited == false)
    #expect(session.error == nil)
}

@Test @MainActor
func namespaceDiscoveryFallsBackToPodNamespacesWhenDenied() async throws {
    let pods = [
        makePod(uid: "1", name: "a", namespace: "payments"),
        makePod(uid: "2", name: "b", namespace: "apps"),
        makePod(uid: "3", name: "c", namespace: "apps")
    ]
    let file = try makeConnection(contexts: ["ctx-a"])

    // Case A: namespaces fails before pods finishes.
    let podGateA = AsyncGate()
    let sessionA = Session(
        send: { request in
            if request.action == .namespaces { throw BridgeError.forbidden }
            try await podGateA.wait()
            return Response(pods: pods, truncated: false)
        },
        retryDelays: []
    )
    defer { sessionA.disconnect() }

    sessionA.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { !sessionA.namespacesLoading }
    #expect(sessionA.namespacesLimited == true)
    await podGateA.resumeAll()
    try await waitUntil { !sessionA.loading }
    #expect(sessionA.error == nil)
    #expect(sessionA.namespaces == ["apps", "payments"])
    #expect(sessionA.namespacesLimited == true)

    // Case B: pods finishes before namespaces fails.
    let nsGateB = AsyncGate()
    let sessionB = Session(
        send: { request in
            if request.action == .namespaces {
                try await nsGateB.wait()
                throw BridgeError.forbidden
            }
            return Response(pods: pods, truncated: false)
        },
        retryDelays: []
    )
    defer { sessionB.disconnect() }

    sessionB.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { !sessionB.loading }
    #expect(sessionB.namespacesLoading == true)
    #expect(sessionB.namespaces == ["apps", "payments"])
    await nsGateB.resumeAll()
    try await waitUntil { !sessionB.namespacesLoading }
    #expect(sessionB.error == nil)
    #expect(sessionB.namespacesLimited == true)
    #expect(sessionB.namespaces == ["apps", "payments"])
}

@Test @MainActor
func transientRetriesStopWhenElapsedBudgetIsExceeded() async throws {
    let tracker = RequestTracker()
    let delays = DelayRecorder()
    let clock = FakeClock()

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            if request.action == .namespaces {
                return Response(namespaces: [], truncated: false)
            }
            clock.advance(by: .seconds(20))
            throw BridgeError.timeout
        },
        retryDelays: [.milliseconds(250), .milliseconds(500)],
        sleep: { delay in
            await delays.record(delay)
        },
        now: { clock.current() }
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")

    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.error == .timeout)
    #expect(await tracker.count(for: .pods) == 1)
    #expect(await delays.values().isEmpty)
}

@Test @MainActor
func explicitNamespaceDiscoveryCanRetryAfterFailure() async throws {
    let tracker = RequestTracker()
    let file = try makeConnection(contexts: ["ctx-a"])
    let session = Session(
        send: { request in
            let attempt = await tracker.record(request)
            if attempt == 1 {
                throw BridgeError.network
            }
            return Response(namespaces: ["default", "apps"], truncated: false)
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let first = await session.discoverNamespaces(file, to: "ctx-a")
    #expect(first == NamespaceListing(names: [], limited: true))

    let second = await session.discoverNamespaces(file, to: "ctx-a")
    #expect(second == NamespaceListing(names: ["apps", "default"], limited: false))
    #expect(await tracker.count(for: .namespaces) == 2)
}

@Test @MainActor
func manualNamespaceEntryRemainsAvailableAfterDiscovery() async throws {
    let file = try makeConnection(contexts: ["ctx-a"])
    let session = Session(
        send: { request in
            if request.action == .namespaces {
                return Response(namespaces: ["default", "kube-system"], truncated: false)
            }
            return Response(pods: [], truncated: false)
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.namespaces == ["default", "kube-system"])

    session.selectNamespace("custom-ns")
    try await waitUntil { !session.loading }
    #expect(session.namespace == "custom-ns")
    #expect(session.namespaces == ["custom-ns", "default", "kube-system"])
}

@Test func resourceRequestsAndModelsMatchContract() throws {
    let nodesReq = Request(action: .nodes, kubeconfig: Data("cfg".utf8), context: "demo", namespace: nil)
    let nodesObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(nodesReq)) as? [String: Any])
    #expect(nodesObj["action"] as? String == "nodes")
    #expect(nodesObj["namespace"] == nil)

    let depsReq = Request(action: .deployments, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let depsObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(depsReq)) as? [String: Any])
    #expect(depsObj["action"] as? String == "deployments")
    #expect(depsObj["namespace"] as? String == "apps")

    let nodesResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"nodes":[{"uid":"n1","name":"worker-1","status":"Ready","internalIP":"10.0.0.2","kubeletVersion":"v1.31.0","osImage":"Ubuntu 24.04","architecture":"amd64","cpu":"4","memory":"16Gi","roles":["worker"],"unschedulable":false,"createdAt":1700000000}],"truncated":true}"#.utf8)
    )
    let node = try #require(nodesResp.nodes?.first)
    #expect(node.id == "n1")
    #expect(node.status == "Ready")
    #expect(node.roles == ["worker"])
    #expect(node.matches("worker-1 amd64 ready"))
    #expect(!node.matches("control-plane"))
    #expect(nodesResp.truncated == true)

    let depsResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"deployments":[{"uid":"d1","name":"api","namespace":"apps","status":"Available","images":["ghcr.io/example/api:1"],"desired":3,"ready":3,"updated":3,"available":3,"paused":false,"createdAt":1700000001}],"truncated":false}"#.utf8)
    )
    let dep = try #require(depsResp.deployments?.first)
    #expect(dep.id == "d1")
    #expect(dep.namespace == "apps")
    #expect(dep.status == "Available")
    #expect(dep.images == ["ghcr.io/example/api:1"])
    #expect(dep.matches("api apps available"))
    #expect(!dep.matches("degraded"))
    #expect(depsResp.truncated == false)

    let svcReq = Request(action: .services, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let svcObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(svcReq)) as? [String: Any])
    #expect(svcObj["action"] as? String == "services")
    #expect(svcObj["namespace"] as? String == "apps")

    let ingReq = Request(action: .ingresses, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let ingObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(ingReq)) as? [String: Any])
    #expect(ingObj["action"] as? String == "ingresses")
    #expect(ingObj["namespace"] as? String == "apps")

    let evReq = Request(action: .events, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let evObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(evReq)) as? [String: Any])
    #expect(evObj["action"] as? String == "events")
    #expect(evObj["namespace"] as? String == "apps")

    let svcResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"services":[{"uid":"s1","name":"web-svc","namespace":"apps","type":"ClusterIP","clusterIP":"10.96.0.10","externalName":"","externalIPs":["203.0.113.5"],"ports":["80/TCP"],"selector":["app=web"],"createdAt":1700000002}],"truncated":true}"#.utf8)
    )
    let svc = try #require(svcResp.services?.first)
    #expect(svc.id == "s1")
    #expect(svc.type == "ClusterIP")
    #expect(svc.clusterIP == "10.96.0.10")
    #expect(svc.externalIPs == ["203.0.113.5"])
    #expect(svc.ports == ["80/TCP"])
    #expect(svc.selector == ["app=web"])
    #expect(svc.matches("web-svc clusterip 80/tcp app=web 203.0.113.5"))
    #expect(!svc.matches("nodeport"))
    #expect(svcResp.truncated == true)

    let ingResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"ingresses":[{"uid":"i1","name":"web-ing","namespace":"apps","ingressClass":"nginx","hosts":["app.example.local"],"addresses":["198.51.100.4"],"routes":["app.example.local/ -> web-svc:80"],"tlsHosts":["app.example.local"],"createdAt":1700000003}],"truncated":false}"#.utf8)
    )
    let ing = try #require(ingResp.ingresses?.first)
    #expect(ing.id == "i1")
    #expect(ing.ingressClass == "nginx")
    #expect(ing.hosts == ["app.example.local"])
    #expect(ing.addresses == ["198.51.100.4"])
    #expect(ing.routes == ["app.example.local/ -> web-svc:80"])
    #expect(ing.tlsHosts == ["app.example.local"])
    #expect(ing.matches("nginx app.example.local web-svc:80 198.51.100.4"))
    #expect(!ing.matches("traefik"))
    #expect(ingResp.truncated == false)

    let evResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"events":[{"uid":"e1","name":"web-started","namespace":"apps","type":"Normal","reason":"Started","object":"Pod/web-0","message":"Started container web","source":"kubelet","count":2,"lastSeen":1700000010,"firstSeen":1700000004,"createdAt":1700000004}],"truncated":false}"#.utf8)
    )
    let ev = try #require(evResp.events?.first)
    #expect(ev.id == "e1")
    #expect(ev.type == "Normal")
    #expect(ev.reason == "Started")
    #expect(ev.object == "Pod/web-0")
    #expect(ev.source == "kubelet")
    #expect(ev.count == 2)
    #expect(ev.lastSeen == 1700000010)
    #expect(ev.firstSeen == 1700000004)
    #expect(ev.matches("normal started pod/web-0 kubelet container"))
    #expect(!ev.matches("backoff"))
    #expect(evResp.truncated == false)

    #expect(ResourceKind.allCases == [
        .pods, .nodes, .deployments, .services, .ingresses, .events,
        .namespaceList, .replicaSets, .statefulSets, .daemonSets, .jobs, .cronJobs,
        .networkPolicies, .configMaps, .secrets, .persistentVolumeClaims, .persistentVolumes,
        .helm, .gitOps, .health, .incidents, .certificates, .discovery, .topology
    ])
}

@Test func catalogItemContractUIDFallbackAndSearch() throws {
    let encodedReq = try JSONEncoder().encode(
        Request(action: .namespaceList, kubeconfig: Data("cfg".utf8), context: "demo", namespace: nil)
    )
    let reqObj = try #require(JSONSerialization.jsonObject(with: encodedReq) as? [String: Any])
    #expect(reqObj["action"] as? String == "namespaceList")
    #expect(reqObj["namespace"] == nil)

    let resp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"items":[{"uid":"","name":"default","namespace":"","createdAt":1700000000,"fields":{"status":"Active"},"lists":{}},{"uid":"sec-1","name":"app-secrets","namespace":"apps","createdAt":1700000001,"fields":{"type":"Opaque","dataCount":"2","immutable":"false"},"lists":{"dataKeys":["api-key","db-pass"]}}],"truncated":true}"#.utf8)
    )
    let items = try #require(resp.items)
    #expect(resp.truncated == true)
    #expect(items[0].id == "/default")
    #expect(items[0].matches("default active"))
    #expect(!items[0].matches("terminating"))
    #expect(items[1].id == "sec-1")
    #expect(items[1].matches("opaque api-key apps"))
    #expect(!items[1].matches("secret-value"))
}

@Test @MainActor
func catalogResourceSwitchingScopingCancellationAndFallback() async throws {
    let staleGate = AsyncGate()
    let log = RequestLog()
    let nsItem = CatalogItem(uid: "", name: "default", namespace: "", createdAt: 0, fields: ["status": "Active"], lists: [:])
    let pvItem = CatalogItem(uid: "", name: "pv-data-01", namespace: "", createdAt: 0, fields: ["status": "Bound"], lists: [:])
    let rsItem = CatalogItem(uid: "rs-1", name: "web-rs", namespace: "apps", createdAt: 0, fields: ["desired": "2", "current": "2", "ready": "2"], lists: ["images": ["web:1"]])
    let cmItem = CatalogItem(uid: "cm-1", name: "cfg", namespace: "configs", createdAt: 0, fields: ["dataCount": "1", "immutable": "false"], lists: ["dataKeys": ["config.json"]])
    let secItem = CatalogItem(uid: "sec-1", name: "app-secrets", namespace: "secrets-ns", createdAt: 0, fields: ["type": "Opaque", "dataCount": "1", "immutable": "false"], lists: ["dataKeys": ["api-key"]])

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                throw BridgeError.forbidden
            case .pods:
                return Response(pods: [], truncated: false)
            case .namespaceList:
                return Response(items: [nsItem], truncated: false)
            case .persistentVolumes:
                return Response(items: [pvItem], truncated: false)
            case .replicaSets:
                try? await staleGate.wait()
                return Response(items: [rsItem], truncated: false)
            case .configMaps:
                return Response(items: [cmItem], truncated: true)
            case .secrets:
                return Response(items: [secItem], truncated: false)
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.namespacesLimited == true)

    // Cluster-scoped namespaceList omits namespace and ignores selectNamespace changes.
    session.selectResource(.namespaceList)
    try await waitUntil { !session.loading }
    let nsReq = try #require(await log.last(for: .namespaceList))
    #expect(nsReq.namespace == nil)
    #expect(session.selectedItem == nil)
    session.selection = "/default"
    #expect(session.selectedItem == nsItem)
    session.selectNamespace("configs")
    #expect(session.namespace == "configs")
    #expect(await log.count(for: .namespaceList) == 1)

    // Cluster-scoped persistentVolumes omits namespace and uses UID fallback ID.
    session.selectResource(.persistentVolumes)
    try await waitUntil { !session.loading }
    let pvReq = try #require(await log.last(for: .persistentVolumes))
    #expect(pvReq.namespace == nil)
    session.selection = "/pv-data-01"
    #expect(session.selectedItem == pvItem)

    // Switch off slow replicaSets to configMaps; discard stale replicaSets result.
    session.selectResource(.replicaSets)
    try await waitUntil { await staleGate.isWaiting() }
    session.selectResource(.configMaps)
    try await waitUntil { !session.loading }
    await staleGate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))

    let cmReq = try #require(await log.last(for: .configMaps))
    #expect(cmReq.namespace == "configs")
    #expect(session.resource == .configMaps)
    #expect(session.items == [cmItem])
    #expect(session.truncated == true)
    #expect(session.namespaces.contains("configs"))
    session.selection = "cm-1"
    #expect(session.selectedItem == cmItem)
    session.search = "missing"
    #expect(session.filteredItems.isEmpty)
    #expect(session.selectedItem == nil)

    // All-namespaces request omits namespace and contributes derived namespaces on fallback.
    session.selectNamespace("")
    session.selectResource(.secrets)
    try await waitUntil { !session.loading }
    let secReq = try #require(await log.last(for: .secrets))
    #expect(secReq.namespace == nil)
    #expect(session.search.isEmpty)
    #expect(session.items == [secItem])
    #expect(session.namespaces.contains("secrets-ns"))
    #expect(session.namespacesLimited == true)

    // Distinct discovery action .namespaces was called once on connect, never for .namespaceList.
    #expect(await log.count(for: .namespaces) == 1)

    session.disconnect()
    #expect(session.resource == .pods && session.items.isEmpty && session.selectedItem == nil)
}

@Test func resourceYAMLAndEventsContractMatchesWireSpec() throws {
    let yamlReq = Request(
        action: .resourceYAML,
        kubeconfig: Data("cfg".utf8),
        context: "demo",
        resource: "persistentvolumeclaims",
        namespace: "apps",
        name: "data-pvc",
        uid: "pvc-1"
    )
    let yamlObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(yamlReq)) as? [String: Any])
    #expect(yamlObj["action"] as? String == "resourceYAML")
    #expect(yamlObj["resource"] as? String == "persistentvolumeclaims")
    #expect(yamlObj["namespace"] as? String == "apps")
    #expect(yamlObj["name"] as? String == "data-pvc")
    #expect(yamlObj["uid"] as? String == "pvc-1")

    let clusterEventsReq = Request(
        action: .resourceEvents,
        kubeconfig: Data("cfg".utf8),
        context: "demo",
        resource: "namespaces",
        namespace: nil,
        name: "apps",
        uid: "ns-1"
    )
    let evObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(clusterEventsReq)) as? [String: Any])
    #expect(evObj["action"] as? String == "resourceEvents")
    #expect(evObj["resource"] as? String == "namespaces")
    #expect(evObj["namespace"] == nil)

    let yamlResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"yaml":"kind: Secret\nmetadata:\n  name: app-secrets\n","redacted":true}"#.utf8)
    )
    #expect(yamlResp.yaml?.contains("app-secrets") == true)
    #expect(yamlResp.redacted == true)

    let tooLargeResp = try JSONDecoder().decode(Response.self, from: Data(#"{"error":"tooLarge"}"#.utf8))
    #expect(tooLargeResp.error == BridgeError.tooLarge.rawValue)
    #expect(!BridgeError.tooLarge.isTransientNetwork)
}

@Test @MainActor
func lazyResourceYAMLAndEventsValidateReferenceScopeAndStaleness() async throws {
    let pod = makePod(uid: "pod-1", name: "api-0", namespace: "apps")
    let missingUIDNS = CatalogItem(uid: "", name: "default", namespace: "", createdAt: 0, fields: ["status": "Active"], lists: [:])
    let secret = CatalogItem(uid: "sec-1", name: "app-secrets", namespace: "apps", createdAt: 0, fields: ["type": "Opaque"], lists: ["dataKeys": ["api-key"]])
    let relatedEvent = makeEvent(uid: "ev-1", name: "api-started", namespace: "apps")
    let detailGate = AsyncGate()
    let log = RequestLog()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps"], truncated: false)
            case .pods:
                return Response(pods: [pod], truncated: false)
            case .namespaceList:
                return Response(items: [missingUIDNS], truncated: false)
            case .secrets:
                return Response(items: [secret], truncated: false)
            case .resourceYAML:
                if request.resource == "secrets" {
                    return Response(yaml: "kind: Secret\n", redacted: true)
                }
                try? await detailGate.wait()
                return Response(yaml: "kind: Pod\n", redacted: false)
            case .resourceEvents:
                return Response(events: [relatedEvent], truncated: false)
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitUntil { !session.loading && !session.namespacesLoading }

    // Selecting does not issue YAML or Events requests until explicitly asked.
    session.selection = pod.uid
    #expect(await log.count(for: .resourceYAML) == 0)
    #expect(await log.count(for: .resourceEvents) == 0)
    let podRef = try #require(session.selectedReference)
    #expect(podRef == ResourceReference(resource: "pods", name: "api-0", namespace: "apps", uid: "pod-1"))

    // Filtered-out selection hides selectedReference and rejects reads.
    session.search = "nomatch"
    #expect(session.selectedReference == nil)
    await #expect(throws: BridgeError.changed) { try await session.resourceYAML(for: podRef) }
    session.search = ""

    // Explicit related events succeeds lazily.
    let evResp = try await session.resourceEvents(for: podRef)
    #expect(evResp.events == [relatedEvent])
    let evReq = try #require(await log.last(for: .resourceEvents))
    #expect(evReq.resource == "pods" && evReq.uid == "pod-1" && evReq.namespace == "apps")

    // Changing selection while resourceYAML is in flight rejects the stale response.
    let pendingYAML = Task { try await session.resourceYAML(for: podRef) }
    try await waitUntil { await detailGate.isWaiting() }
    session.selection = nil
    await detailGate.resumeAll()
    await #expect(throws: BridgeError.changed) { try await pendingYAML.value }

    // Sanitized secret YAML succeeds with redacted=true.
    session.selectResource(.secrets)
    try await waitUntil { !session.loading }
    session.selection = secret.id
    let secretRef = try #require(session.selectedReference)
    #expect(secretRef.resource == "secrets" && secretRef.uid == "sec-1")
    let secretYAML = try await session.resourceYAML(for: secretRef)
    #expect(secretYAML.redacted == true)

    // Missing UID keeps selectedReference with empty uid (no fallback) and rejects both reads without transport calls.
    session.selectResource(.namespaceList)
    try await waitUntil { !session.loading }
    session.selection = "/default"
    let nsRef = try #require(session.selectedReference)
    #expect(nsRef == ResourceReference(resource: "namespaces", name: "default", namespace: "", uid: ""))
    let yamlBefore = await log.count(for: .resourceYAML)
    let evBefore = await log.count(for: .resourceEvents)
    await #expect(throws: BridgeError.changed) { try await session.resourceYAML(for: nsRef) }
    await #expect(throws: BridgeError.changed) { try await session.resourceEvents(for: nsRef) }
    #expect(await log.count(for: .resourceYAML) == yamlBefore)
    #expect(await log.count(for: .resourceEvents) == evBefore)
}

@Test func podDiagnosticsAndPreviousLogsMatchWireContract() throws {
    let diagReq = Request(
        action: .podDiagnostics,
        kubeconfig: Data("cfg".utf8),
        context: "demo",
        resource: "pods",
        namespace: "apps",
        name: "api-0",
        uid: "p-1"
    )
    let diagObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(diagReq)) as? [String: Any])
    #expect(diagObj["action"] as? String == "podDiagnostics")
    #expect(diagObj["resource"] as? String == "pods")
    #expect(diagObj["container"] == nil)

    let prevReq = Request(
        action: .previousLogs,
        kubeconfig: Data("cfg".utf8),
        context: "demo",
        namespace: "apps",
        name: "api-0",
        uid: "p-1",
        container: "api"
    )
    let prevObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(prevReq)) as? [String: Any])
    #expect(prevObj["action"] as? String == "previousLogs")
    #expect(prevObj["resource"] == nil)
    #expect(prevObj["container"] as? String == "api")

    let diagResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"diagnostics":{"reason":"CrashLoopBackOff","containers":[{"name":"api","isInit":false,"ready":false,"restarts":3,"state":"Waiting","reason":"CrashLoopBackOff","lastReason":"Error","lastExitCode":1,"lastFinishedAt":1700000010}],"conditions":[{"type":"Ready","status":"False","reason":"ContainersNotReady"}]}}"#.utf8)
    )
    let diag = try #require(diagResp.diagnostics)
    #expect(diag.reason == "CrashLoopBackOff")
    #expect(diag.containers.count == 1)
    #expect(diag.containers[0].exitCode == nil)
    #expect(diag.containers[0].lastReason == "Error")
    #expect(diag.containers[0].lastExitCode == 1)
    #expect(diag.containers[0].lastFinishedAt == 1700000010)
    #expect(diag.conditions == [PodConditionDiagnostic(type: "Ready", status: "False", reason: "ContainersNotReady")])

    let missingResp = try JSONDecoder().decode(Response.self, from: Data(#"{"error":"previousLogsMissing"}"#.utf8))
    #expect(missingResp.error == BridgeError.previousLogsMissing.rawValue)
    #expect(!BridgeError.previousLogsMissing.isTransientNetwork)
}

@Test @MainActor
func podDiagnosticsAndLogsValidateIdentityStalenessAndCancellation() async throws {
    let pod = makePod(uid: "p-1", name: "api-0", namespace: "apps")
    let gate = AsyncGate()
    let log = RequestLog()
    let diagPayload = PodDiagnostics(
        reason: "OOMKilled",
        containers: [
            PodContainerDiagnostic(
                name: "app",
                isInit: false,
                ready: false,
                restarts: 1,
                state: "Terminated",
                reason: "OOMKilled",
                exitCode: 137,
                lastReason: "",
                lastExitCode: nil,
                lastFinishedAt: nil
            )
        ],
        conditions: [PodConditionDiagnostic(type: "Ready", status: "False", reason: "")]
    )

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps"], truncated: false)
            case .pods:
                return Response(pods: [pod], truncated: false)
            case .podDiagnostics:
                try await gate.wait()
                return Response(diagnostics: diagPayload)
            case .logs:
                try await gate.wait()
                return Response(logs: "current line\n", truncated: false)
            case .previousLogs:
                throw BridgeError.previousLogsMissing
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    session.selection = pod.uid

    // Pre-await validation rejects mismatched name, namespace, uid, and container without calling transport.
    let wrongName = makePod(uid: "p-1", name: "other", namespace: "apps")
    let wrongNS = makePod(uid: "p-1", name: "api-0", namespace: "default")
    let wrongUID = makePod(uid: "p-2", name: "api-0", namespace: "apps")
    await #expect(throws: BridgeError.changed) { try await session.podDiagnostics(for: wrongName) }
    await #expect(throws: BridgeError.changed) { try await session.podDiagnostics(for: wrongNS) }
    await #expect(throws: BridgeError.changed) { try await session.podDiagnostics(for: wrongUID) }
    await #expect(throws: BridgeError.changed) { try await session.logs(for: pod, container: "missing", previous: true) }
    await #expect(throws: BridgeError.changed) { try await session.logs(for: wrongName, container: "app", previous: false) }
    #expect(await log.count(for: .podDiagnostics) == 0)
    #expect(await log.count(for: .logs) == 0)
    #expect(await log.count(for: .previousLogs) == 0)

    // previousLogsMissing propagates cleanly.
    await #expect(throws: BridgeError.previousLogsMissing) {
        try await session.logs(for: pod, container: "app", previous: true)
    }
    let prevReq = try #require(await log.last(for: .previousLogs))
    #expect(prevReq.resource == nil && prevReq.container == "app")

    // Stale podDiagnostics response after selection change throws .changed.
    let staleDiagTask = Task { try await session.podDiagnostics(for: pod) }
    try await waitUntil { await gate.isWaiting() }
    let diagReq = try #require(await log.last(for: .podDiagnostics))
    #expect(diagReq.resource == "pods" && diagReq.container == nil)
    session.selection = nil
    await gate.resumeAll()
    await #expect(throws: BridgeError.changed) { try await staleDiagTask.value }

    // Cancellation propagates for both podDiagnostics and logs.
    session.selection = pod.uid
    let cancelGate = AsyncGate()
    let cancelSession = Session(
        send: { request in
            switch request.action {
            case .namespaces: return Response(namespaces: ["apps"], truncated: false)
            case .pods: return Response(pods: [pod], truncated: false)
            case .podDiagnostics, .logs, .previousLogs:
                try await cancelGate.wait()
                return Response(diagnostics: diagPayload, logs: "late")
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { cancelSession.disconnect() }
    cancelSession.connect(file, to: "ctx-a", namespace: "apps")
    try await waitUntil { !cancelSession.loading && !cancelSession.namespacesLoading }
    cancelSession.selection = pod.uid

    let cancelledDiag = Task { try await cancelSession.podDiagnostics(for: pod) }
    try await waitUntil { await cancelGate.isWaiting() }
    cancelledDiag.cancel()
    await #expect(throws: CancellationError.self) { try await cancelledDiag.value }

    let cancelledLog = Task { try await cancelSession.logs(for: pod, container: "app", previous: true) }
    try await waitUntil { await cancelGate.isWaiting() }
    cancelledLog.cancel()
    await #expect(throws: CancellationError.self) { try await cancelledLog.value }
}

@Test func helmAndGitOpsMatchWireContract() throws {
    let helmReq = Request(action: .helm, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let helmObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(helmReq)) as? [String: Any])
    #expect(helmObj["action"] as? String == "helm")
    #expect(helmObj["namespace"] as? String == "apps")
    #expect(helmObj["resource"] == nil && helmObj["name"] == nil && helmObj["uid"] == nil && helmObj["container"] == nil)

    let allHelmReq = Request(action: .helm, kubeconfig: Data("cfg".utf8), context: "demo", namespace: nil)
    let allHelmObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(allHelmReq)) as? [String: Any])
    #expect(allHelmObj["namespace"] == nil)

    let historyReq = Request(
        action: .helmHistory,
        kubeconfig: Data("cfg".utf8),
        context: "demo",
        namespace: "apps",
        name: "gateway",
        uid: "helm-uid-4"
    )
    let historyObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(historyReq)) as? [String: Any])
    #expect(historyObj["action"] as? String == "helmHistory")
    #expect(historyObj["namespace"] as? String == "apps")
    #expect(historyObj["name"] as? String == "gateway")
    #expect(historyObj["uid"] as? String == "helm-uid-4")
    #expect(historyObj["resource"] == nil && historyObj["container"] == nil)

    let helmResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"helm":[{"uid":"h1","namespace":"apps","name":"gateway","revision":4,"resourceVersion":"10","chart":"edge-proxy","chartVersion":"1.4.0","appVersion":"2.4.1","updated":"2026-12-25T10:00:00Z","status":"deployed"}],"skipped":2}"#.utf8)
    )
    let rel = try #require(helmResp.helm?.first)
    #expect(rel.id == "h1" && rel.revision == 4 && helmResp.skipped == 2)
    #expect(rel.matches("gateway edge-proxy deployed apps"))
    #expect(!rel.matches("failed"))

    let gitOpsReq = Request(action: .gitOps, kubeconfig: Data("cfg".utf8), context: "demo", namespace: nil)
    let gitOpsObj = try #require(JSONSerialization.jsonObject(with: JSONEncoder().encode(gitOpsReq)) as? [String: Any])
    #expect(gitOpsObj["action"] as? String == "gitOps")
    #expect(gitOpsObj["namespace"] == nil)
    #expect(gitOpsObj["resource"] == nil && gitOpsObj["name"] == nil && gitOpsObj["uid"] == nil)

    let gitOpsResp = try JSONDecoder().decode(
        Response.self,
        from: Data(#"{"gitOps":{"items":[{"uid":"g1","resourceVersion":"5","kind":"Application","provider":"Argo CD","namespace":"apps","name":"payments-api","sync":"Synced","health":"Healthy","ready":"","revision":"abc123","source":"github.com/example/platform","path":"apps/payments-api","destination":"kubernetes.default.svc/apps","project":"default","updated":"2026-12-25T10:00:00Z","suspended":false,"stale":false,"conditions":[{"type":"ComparisonError","status":"False","reason":"OK","updated":"2026-12-25T10:00:00Z"}],"actions":[]}],"installed":["Application"],"issues":[{"kind":"HelmRelease","code":"FORBIDDEN"}]}}"#.utf8)
    )
    let result = try #require(gitOpsResp.gitOps)
    #expect(result.installed == ["Application"])
    #expect(result.issues == [GitOpsIssue(kind: "HelmRelease", code: "FORBIDDEN")])
    let item = try #require(result.items.first)
    #expect(item.id == "g1" && item.provider == "Argo CD")
    #expect(item.matches("payments-api argo synced healthy"))
    #expect(!item.matches("degraded"))
}

@Test @MainActor
func helmAndGitOpsSwitchingFilteringHistoryAndCancellation() async throws {
    let gw4 = makeHelmRelease(uid: "gw-4", namespace: "apps", name: "gateway", revision: 4, status: "deployed")
    let gw3 = makeHelmRelease(uid: "gw-3", namespace: "apps", name: "gateway", revision: 3, status: "superseded")
    let argo = makeGitOpsItem(uid: "go-argo", namespace: "apps", name: "payments-api", provider: "Argo CD", kind: "Application")
    let flux = makeGitOpsItem(uid: "go-flux", namespace: "gitops", name: "web-sync", provider: "Flux", kind: "Kustomization")
    let staleHistoryGate = AsyncGate()
    let log = RequestLog()
    let returnMismatchedFirst = Flag()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                throw BridgeError.forbidden
            case .pods:
                return Response(pods: [], truncated: false)
            case .helm:
                return Response(helm: [gw4], skipped: 1)
            case .helmHistory:
                if await returnMismatchedFirst.get() {
                    return Response(helm: [gw3], skipped: 0)
                }
                return Response(helm: [gw4, gw3], skipped: 1)
            case .gitOps:
                return Response(gitOps: GitOpsResult(items: [argo, flux], installed: ["Application", "Kustomization"], issues: []))
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.namespacesLimited == true)

    // Helm list omits namespace when empty, derives namespaces, hides filtered selection, and has nil selectedReference.
    session.selectResource(.helm)
    try await waitUntil { !session.loading }
    let helmReq = try #require(await log.last(for: .helm))
    #expect(helmReq.namespace == nil)
    #expect(session.helm == [gw4] && session.helmSkipped == 1)
    #expect(session.namespaces.contains("apps"))
    session.selection = gw4.uid
    #expect(session.selectedHelm == gw4)
    #expect(session.selectedReference == nil)
    session.search = "missing"
    #expect(session.filteredHelm.isEmpty && session.selectedHelm == nil)
    await #expect(throws: BridgeError.changed) { try await session.helmHistory(for: gw4) }
    session.search = ""

    // Mismatched name/namespace/uid fails before hitting transport.
    let beforeHistory = await log.count(for: .helmHistory)
    await #expect(throws: BridgeError.changed) {
        try await session.helmHistory(for: makeHelmRelease(uid: "other", namespace: "apps", name: "gateway", revision: 4, status: "deployed"))
    }
    #expect(await log.count(for: .helmHistory) == beforeHistory)

    // First row UID mismatch throws .changed.
    await returnMismatchedFirst.set()
    await #expect(throws: BridgeError.changed) { try await session.helmHistory(for: gw4) }
    let histReq = try #require(await log.last(for: .helmHistory))
    #expect(histReq.namespace == "apps" && histReq.name == "gateway" && histReq.uid == "gw-4")
    #expect(histReq.resource == nil && histReq.container == nil)

    // Stale history response after selection change throws .changed.
    let resetMismatched = Session(
        send: { request in
            switch request.action {
            case .namespaces: return Response(namespaces: ["apps"], truncated: false)
            case .pods: return Response(pods: [], truncated: false)
            case .helm: return Response(helm: [gw4], skipped: 0)
            case .helmHistory:
                try await staleHistoryGate.wait()
                return Response(helm: [gw4, gw3], skipped: 0)
            default: return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { resetMismatched.disconnect() }
    resetMismatched.connect(file, to: "ctx-a", namespace: "apps")
    try await waitUntil { !resetMismatched.loading && !resetMismatched.namespacesLoading }
    resetMismatched.selectResource(.helm)
    try await waitUntil { !resetMismatched.loading }
    resetMismatched.selection = gw4.uid

    let staleTask = Task { try await resetMismatched.helmHistory(for: gw4) }
    try await waitUntil { await staleHistoryGate.isWaiting() }
    resetMismatched.selection = nil
    await staleHistoryGate.resumeAll()
    await #expect(throws: BridgeError.changed) { try await staleTask.value }

    // GitOps: provider filtering, search, nil selectedReference, derived namespace fallback, reset on leaving.
    session.selectResource(.gitOps)
    try await waitUntil { !session.loading }
    #expect(session.helm.isEmpty && session.helmSkipped == 0)
    #expect(session.filteredGitOps == [argo, flux])
    #expect(session.namespaces.contains("gitops"))
    session.gitOpsProvider = "Argo CD"
    #expect(session.filteredGitOps == [argo])
    session.selection = argo.uid
    #expect(session.selectedGitOps == argo)
    #expect(session.selectedReference == nil)
    session.gitOpsProvider = "Flux"
    #expect(session.filteredGitOps == [flux])
    #expect(session.selectedGitOps == nil)

    session.selectResource(.pods)
    try await waitUntil { !session.loading }
    #expect(session.gitOps == nil && session.gitOpsProvider.isEmpty)
}

private func makeHelmRelease(
    uid: String,
    namespace: String,
    name: String,
    revision: Int,
    status: String
) -> HelmRelease {
    HelmRelease(
        uid: uid,
        namespace: namespace,
        name: name,
        resourceVersion: "1",
        chart: "edge-proxy",
        chartVersion: "1.\(revision).0",
        appVersion: "2.\(revision).1",
        updated: "2026-12-25T10:00:00Z",
        status: status,
        revision: revision
    )
}

private func makeGitOpsItem(
    uid: String,
    namespace: String,
    name: String,
    provider: String,
    kind: String
) -> GitOpsItem {
    GitOpsItem(
        uid: uid,
        resourceVersion: "1",
        kind: kind,
        provider: provider,
        namespace: namespace,
        name: name,
        sync: "Synced",
        health: "Healthy",
        ready: "",
        revision: "abc123",
        source: "github.com/example/repo",
        path: "apps/\(name)",
        destination: "kubernetes.default.svc/\(namespace)",
        project: "default",
        updated: "2026-12-25T10:00:00Z",
        suspended: false,
        stale: false,
        conditions: []
    )
}

@Test @MainActor
func resourceSwitchClearsStatePersistsNamespaceAndNodesIgnoreNamespace() async throws {
    let pod = makePod(uid: "p1", name: "api-0", namespace: "apps")
    let node = makeNode(uid: "n1", name: "node-1", status: "Ready")
    let dep = makeDeployment(uid: "d1", name: "api", namespace: "apps", status: "Available")
    let log = RequestLog()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps", "default"], truncated: false)
            case .pods:
                return Response(pods: [pod], truncated: true)
            case .nodes:
                return Response(nodes: [node], truncated: false)
            case .deployments:
                return Response(deployments: [dep], truncated: false)
            default:
                throw BridgeError.invalidRequest
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitUntil { !session.loading && !session.namespacesLoading }

    #expect(session.resource == .pods)
    #expect(session.pods == [pod])
    #expect(session.truncated == true)
    session.selection = "p1"
    session.search = "api"
    #expect(session.selected == pod)

    // No-op when re-selecting the active resource.
    session.selectResource(.pods)
    #expect(await log.count(for: .pods) == 1)

    // Switch to nodes: clears stale state, persists namespace, omits namespace on wire.
    session.selectResource(.nodes)
    try await waitUntil { !session.loading }
    #expect(session.resource == .nodes)
    #expect(session.namespace == "apps")
    #expect(session.pods.isEmpty)
    #expect(session.deployments.isEmpty)
    #expect(session.nodes == [node])
    #expect(session.selection == nil)
    #expect(session.search.isEmpty)
    #expect(session.truncated == false)
    #expect(session.error == nil)
    #expect(await log.count(for: .namespaces) == 1)
    let nodeReq = try #require(await log.last(for: .nodes))
    #expect(nodeReq.namespace == nil)

    // Changing namespace while on nodes persists it without re-querying nodes.
    session.selectNamespace("prod")
    #expect(session.namespace == "prod")
    #expect(session.nodes == [node])
    #expect(await log.count(for: .nodes) == 1)

    // Switch to deployments: uses the persisted namespace.
    session.selectResource(.deployments)
    try await waitUntil { !session.loading }
    #expect(session.resource == .deployments)
    #expect(session.nodes.isEmpty)
    #expect(session.deployments == [dep])
    let depReq = try #require(await log.last(for: .deployments))
    #expect(depReq.namespace == "prod")

    // Changing to all namespaces omits namespace for deployments.
    session.selectNamespace("")
    try await waitUntil { !session.loading }
    let allDepsReq = try #require(await log.last(for: .deployments))
    #expect(allDepsReq.namespace == nil)
}

@Test @MainActor
func serviceIngressEventSwitchesClearStateScopeNamespaceAndHideFilteredSelection() async throws {
    let svc = makeService(uid: "s1", name: "web-service", namespace: "apps")
    let ing = makeIngress(uid: "i1", name: "web-ingress", namespace: "apps")
    let ev = makeEvent(uid: "e1", name: "web-started", namespace: "apps")
    let staleSvcGate = AsyncGate()
    let log = RequestLog()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps", "billing"], truncated: false)
            case .pods:
                return Response(pods: [], truncated: false)
            case .services:
                if request.namespace == "billing" {
                    try? await staleSvcGate.wait()
                    return Response(services: [makeService(uid: "s-stale", name: "stale", namespace: "billing")], truncated: false)
                }
                return Response(services: [svc], truncated: true)
            case .ingresses:
                return Response(ingresses: [ing], truncated: false)
            case .events:
                return Response(events: [ev], truncated: false)
            default:
                throw BridgeError.invalidRequest
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitUntil { !session.loading && !session.namespacesLoading }

    // Services: loads with persisted namespace, filters selection, clears stale state.
    session.selectResource(.services)
    try await waitUntil { !session.loading }
    #expect(session.resource == .services)
    #expect(session.services == [svc])
    #expect(session.truncated == true)
    let svcReq = try #require(await log.last(for: .services))
    #expect(svcReq.namespace == "apps")
    session.selection = "s1"
    #expect(session.selectedService == svc)
    #expect(session.selectedIngress == nil)
    #expect(session.selectedEvent == nil)
    session.search = "nodeport"
    #expect(session.filteredServices.isEmpty)
    #expect(session.selectedService == nil)

    // Cancel stale service request on switch to ingresses; discard late service payload.
    session.selectNamespace("billing")
    try await waitUntil { await staleSvcGate.isWaiting() }
    session.selectResource(.ingresses)
    try await waitUntil { !session.loading }
    await staleSvcGate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))

    #expect(session.resource == .ingresses)
    #expect(session.namespace == "billing")
    #expect(session.search.isEmpty)
    #expect(session.truncated == false)
    #expect(session.services.isEmpty)
    #expect(session.ingresses == [ing])
    let ingReq = try #require(await log.last(for: .ingresses))
    #expect(ingReq.namespace == "billing")
    session.selection = "i1"
    #expect(session.selectedIngress == ing)
    #expect(session.selectedService == nil)
    session.search = "traefik"
    #expect(session.selectedIngress == nil)

    // Switch to events and verify all-namespaces omits namespace on wire.
    session.selectResource(.events)
    try await waitUntil { !session.loading }
    #expect(session.resource == .events)
    #expect(session.ingresses.isEmpty)
    #expect(session.events == [ev])
    #expect(session.search.isEmpty)
    session.selection = "e1"
    #expect(session.selectedEvent == ev)
    session.search = "oomkilled"
    #expect(session.selectedEvent == nil)
    session.selectNamespace("")
    try await waitUntil { !session.loading }
    let evReq = try #require(await log.last(for: .events))
    #expect(evReq.namespace == nil)
    #expect(await log.count(for: .namespaces) == 1)

    session.disconnect()
    #expect(session.resource == .pods)
    #expect(session.services.isEmpty && session.ingresses.isEmpty && session.events.isEmpty)
    #expect(session.selectedService == nil && session.selectedIngress == nil && session.selectedEvent == nil)
}

@Test @MainActor
func namespaceFallbackPreservesDerivedNamesAcrossAllNamespacedResources() async throws {
    let pod = makePod(uid: "p1", name: "api-0", namespace: "apps")
    let dep = makeDeployment(uid: "d1", name: "worker", namespace: "jobs", status: "Available")
    let svc = makeService(uid: "s1", name: "billing-svc", namespace: "billing")
    let ing = makeIngress(uid: "i1", name: "edge-ing", namespace: "edge")
    let ev = makeEvent(uid: "e1", name: "sys-ev", namespace: "kube-system")

    let session = Session(
        send: { request in
            switch request.action {
            case .namespaces: throw BridgeError.forbidden
            case .pods: return Response(pods: [pod], truncated: false)
            case .deployments: return Response(deployments: [dep], truncated: false)
            case .services: return Response(services: [svc], truncated: false)
            case .ingresses: return Response(ingresses: [ing], truncated: false)
            case .events: return Response(events: [ev], truncated: false)
            case .nodes: return Response(nodes: [makeNode(uid: "n1", name: "n1", status: "Ready")], truncated: false)
            default: throw BridgeError.invalidRequest
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.namespacesLimited == true)
    #expect(session.namespaces == ["apps"])

    session.selectResource(.deployments)
    try await waitUntil { !session.loading }
    #expect(session.namespaces == ["apps", "jobs"])

    session.selectResource(.services)
    try await waitUntil { !session.loading }
    #expect(session.namespaces == ["apps", "billing", "jobs"])

    session.selectResource(.ingresses)
    try await waitUntil { !session.loading }
    #expect(session.namespaces == ["apps", "billing", "edge", "jobs"])

    session.selectResource(.events)
    try await waitUntil { !session.loading }
    #expect(session.namespaces == ["apps", "billing", "edge", "jobs", "kube-system"])
    #expect(session.namespacesLimited == true)
}

@Test @MainActor
func resourceSwitchCancelsInFlightRetryAndDiscardsStaleResults() async throws {
    let sleepGate = AsyncGate()
    let sleepCancelled = Flag()
    let nodeGate = AsyncGate()
    let dep = makeDeployment(uid: "d1", name: "web", namespace: "apps", status: "Progressing")
    let staleNode = makeNode(uid: "n-stale", name: "stale-node", status: "NotReady")
    let tracker = RequestTracker()

    let session = Session(
        send: { request in
            _ = await tracker.record(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps"], truncated: false)
            case .pods:
                throw BridgeError.network
            case .nodes:
                try? await nodeGate.wait()
                return Response(nodes: [staleNode], truncated: false)
            case .deployments:
                return Response(deployments: [dep], truncated: false)
            default:
                throw BridgeError.invalidRequest
            }
        },
        retryDelays: [.seconds(10)],
        maxRetryElapsed: .seconds(30),
        sleep: { _ in
            do {
                try await sleepGate.wait()
            } catch {
                await sleepCancelled.set()
                throw error
            }
        }
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { await sleepGate.isWaiting() }

    // Switch off pods during retry backoff: cancels sleep and queries nodes only.
    session.selectResource(.nodes)
    try await waitUntil {
        let cancelled = await sleepCancelled.get()
        let waiting = await nodeGate.isWaiting()
        return cancelled && waiting
    }
    #expect(await tracker.count(for: .pods) == 1)

    // Switch to deployments before nodes completes; late node payload must be discarded.
    session.selectResource(.deployments)
    try await waitUntil { !session.loading && !session.namespacesLoading }
    await nodeGate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))

    #expect(session.resource == .deployments)
    #expect(session.deployments == [dep])
    #expect(session.nodes.isEmpty)
    #expect(session.pods.isEmpty)
    #expect(session.error == nil)
}

@Test @MainActor
func selectionIsHiddenWhenFilteredOutOrOnDifferentResource() async throws {
    let pod = makePod(uid: "p1", name: "api-0", namespace: "apps")
    let node = makeNode(uid: "n1", name: "worker-1", status: "Ready")
    let dep = makeDeployment(uid: "d1", name: "payments", namespace: "billing", status: "Degraded")

    let session = Session(
        send: { request in
            switch request.action {
            case .namespaces: return Response(namespaces: ["apps", "billing"], truncated: false)
            case .pods: return Response(pods: [pod], truncated: false)
            case .nodes: return Response(nodes: [node], truncated: false)
            case .deployments: return Response(deployments: [dep], truncated: false)
            default: throw BridgeError.invalidRequest
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }

    session.selection = "p1"
    #expect(session.selected == pod)
    #expect(session.selectedNode == nil)
    #expect(session.selectedDeployment == nil)
    session.search = "nomatch"
    #expect(session.filtered.isEmpty)
    #expect(session.selected == nil)

    session.selectResource(.nodes)
    try await waitUntil { !session.loading }
    session.selection = "n1"
    #expect(session.selectedNode == node)
    #expect(session.selected == nil)
    session.search = "control-plane"
    #expect(session.filteredNodes.isEmpty)
    #expect(session.selectedNode == nil)

    session.selectResource(.deployments)
    try await waitUntil { !session.loading }
    session.selection = "d1"
    #expect(session.selectedDeployment == dep)
    #expect(session.selectedNode == nil)
    session.search = "available"
    #expect(session.filteredDeployments.isEmpty)
    #expect(session.selectedDeployment == nil)
}

@Test @MainActor
func namespaceFallbackPreservesDerivedNamesAcrossPodsAndDeployments() async throws {
    let pod = makePod(uid: "p1", name: "api-0", namespace: "apps")
    let dep = makeDeployment(uid: "d1", name: "worker", namespace: "jobs", status: "Available")

    let session = Session(
        send: { request in
            switch request.action {
            case .namespaces: throw BridgeError.forbidden
            case .pods: return Response(pods: [pod], truncated: false)
            case .deployments: return Response(deployments: [dep], truncated: false)
            case .nodes: return Response(nodes: [makeNode(uid: "n1", name: "n1", status: "Ready")], truncated: false)
            default: throw BridgeError.invalidRequest
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "")
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.namespacesLimited == true)
    #expect(session.namespaces == ["apps"])

    session.selectResource(.deployments)
    try await waitUntil { !session.loading }
    #expect(session.namespacesLimited == true)
    #expect(session.namespaces == ["apps", "jobs"])

    session.selectResource(.nodes)
    try await waitUntil { !session.loading }
    #expect(session.namespacesLimited == true)
    #expect(session.namespaces == ["apps", "jobs"])
}

private func makeConnection(contexts names: [String]) throws -> Connection {
    let items = names.map {
        KubeContext(name: $0, server: "https://\($0).example.invalid", supported: true, insecureTLS: false)
    }
    return try Connection(
        config: Data("kubeconfig".utf8),
        response: Response(contexts: items, currentContext: names.first)
    )
}

private func makePod(uid: String, name: String, namespace: String) -> Pod {
    Pod(
        uid: uid,
        name: name,
        namespace: namespace,
        node: "node-1",
        ip: "10.0.0.1",
        status: "Running",
        ready: 1,
        total: 1,
        restarts: 0,
        createdAt: 0,
        containers: ["app"]
    )
}

private func makeNode(uid: String, name: String, status: String) -> NodeInfo {
    NodeInfo(
        uid: uid,
        name: name,
        status: status,
        internalIP: "10.0.0.2",
        kubeletVersion: "v1.31.0",
        osImage: "Ubuntu 24.04",
        architecture: "amd64",
        cpu: "4",
        memory: "16Gi",
        roles: ["worker"],
        unschedulable: false,
        createdAt: 0
    )
}

private func makeDeployment(uid: String, name: String, namespace: String, status: String) -> DeploymentInfo {
    DeploymentInfo(
        uid: uid,
        name: name,
        namespace: namespace,
        status: status,
        images: ["ghcr.io/example/\(name):1"],
        desired: 2,
        ready: 2,
        updated: 2,
        available: 2,
        paused: false,
        createdAt: 0
    )
}

private func makeService(uid: String, name: String, namespace: String) -> ServiceInfo {
    ServiceInfo(
        uid: uid,
        name: name,
        namespace: namespace,
        type: "ClusterIP",
        clusterIP: "10.96.0.10",
        externalName: "",
        externalIPs: [],
        ports: ["80/TCP"],
        selector: ["app=frontend"],
        createdAt: 0
    )
}

private func makeIngress(uid: String, name: String, namespace: String) -> IngressInfo {
    IngressInfo(
        uid: uid,
        name: name,
        namespace: namespace,
        ingressClass: "nginx",
        hosts: ["example.local"],
        addresses: ["198.51.100.4"],
        routes: ["example.local/ -> web-service:80"],
        tlsHosts: ["example.local"],
        createdAt: 0
    )
}

private func makeEvent(uid: String, name: String, namespace: String) -> EventInfo {
    EventInfo(
        uid: uid,
        name: name,
        namespace: namespace,
        type: "Normal",
        reason: "Started",
        object: "Pod/web-frontend-7f98d",
        message: "Started container frontend",
        source: "kubelet",
        count: 1,
        lastSeen: 100,
        firstSeen: 100,
        createdAt: 100
    )
}

@MainActor
private func waitUntil(_ condition: () async -> Bool) async throws {
    let deadline = ContinuousClock.now.advanced(by: .seconds(5))
    while !(await condition()) {
        guard ContinuousClock.now < deadline else { throw BridgeError.timeout }
        try await Task.sleep(for: .milliseconds(5))
    }
}

private actor RequestTracker {
    private var counts: [Request.Action: Int] = [:]

    func record(_ request: Request) -> Int {
        let next = (counts[request.action] ?? 0) + 1
        counts[request.action] = next
        return next
    }

    func count(for action: Request.Action) -> Int {
        counts[action] ?? 0
    }
}

@Test func invalidSettingsFallBackToPods() {
    #expect(Preferences.resource(for: "unknown") == .pods)
    #expect(Preferences.Appearance.system.name == nil)
    for kind in ResourceKind.allCases {
        #expect(Preferences.resource(for: kind.rawValue) == kind)
    }
}

@Test @MainActor
func connectionOpensPreferredResourceWithoutFetchingPods() async throws {
    let log = RequestLog()
    let session = Session(send: { request in
        await log.append(request)
        switch request.action {
        case .namespaces: return Response(namespaces: ["apps"], truncated: false)
        case .nodes: return Response(nodes: [], truncated: false)
        case .deployments: return Response(deployments: [], truncated: false)
        default: throw BridgeError.invalidRequest
        }
    })
    defer { session.disconnect() }
    let file = try makeConnection(contexts: ["ctx-a"])
    session.connect(file, to: "ctx-a", namespace: "apps", startingAt: .nodes)
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.resource == .nodes)
    #expect(session.error == nil)
    #expect(await log.count(for: .nodes) == 1)
    #expect(await log.last(for: .nodes)?.namespace == nil)
    session.connect(file, to: "ctx-a", namespace: "apps", startingAt: .deployments)
    try await waitUntil { !session.loading && !session.namespacesLoading }
    #expect(session.resource == .deployments)
    #expect(session.error == nil)
    #expect(await log.last(for: .deployments)?.namespace == "apps")
    #expect(await log.count(for: .pods) == 0)
}

private actor RequestLog {
    private var requests: [Request] = []

    func append(_ request: Request) {
        requests.append(request)
    }

    func count(for action: Request.Action) -> Int {
        requests.filter { $0.action == action }.count
    }

    func last(for action: Request.Action) -> Request? {
        requests.last { $0.action == action }
    }
}

private actor DelayRecorder {
    private var recorded: [Duration] = []

    func record(_ delay: Duration) {
        recorded.append(delay)
    }

    func values() -> [Duration] {
        recorded
    }
}

private final class FakeClock: @unchecked Sendable {
    private let lock = NSLock()
    private var instant = ContinuousClock.now

    func current() -> ContinuousClock.Instant {
        lock.withLock { instant }
    }

    func advance(by duration: Duration) {
        lock.withLock { instant = instant.advanced(by: duration) }
    }
}

private actor Flag {
    private var value = false

    func set() { value = true }
    func get() -> Bool { value }
}

private final class AsyncGate: @unchecked Sendable {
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
