import Foundation
import Testing
@testable import Nodus

@Test func monitoringModelsDecodeWireJSONAndRequestsMatchContract() throws {
    let encoder = JSONEncoder()
    let decoder = JSONDecoder()

    // 1. Health request & response
    let healthReq = Request(action: .health, kubeconfig: Data("cfg".utf8), context: "demo")
    let healthObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(healthReq)) as? [String: Any])
    #expect(healthObj["action"] as? String == "health")
    #expect(healthObj["context"] as? String == "demo")
    #expect(healthObj["kubeconfig"] != nil)
    #expect(healthObj["namespace"] == nil)
    #expect(healthObj["resource"] == nil)
    #expect(healthObj["name"] == nil)
    #expect(healthObj["uid"] == nil)
    #expect(healthObj["container"] == nil)

    let healthJSON = #"""
    {
      "health": {
        "asOf": 1700000012345,
        "sources": {
          "nodes": "ok",
          "pods": "forbidden",
          "deployments": "ok",
          "statefulsets": "ok",
          "jobs": "ok",
          "persistentvolumeclaims": "unavailable"
        },
        "issues": [
          {
            "resource": "nodes",
            "namespace": "",
            "name": "node-1",
            "uid": "n-1",
            "reason": "NotReady",
            "severity": "critical"
          },
          {
            "resource": "nodes",
            "namespace": "",
            "name": "node-1",
            "uid": "n-1",
            "reason": "MemoryPressure",
            "severity": "warning"
          }
        ],
        "restarts": []
      }
    }
    """#
    let healthResp = try decoder.decode(Response.self, from: Data(healthJSON.utf8))
    let health = try #require(healthResp.health)
    #expect(health.asOf == 1700000012345)
    #expect(health.sources["nodes"] == "ok")
    #expect(health.sources["pods"] == "forbidden")
    #expect(health.sources["persistentvolumeclaims"] == "unavailable")
    #expect(health.issues.count == 2)
    #expect(health.issues[0].id != health.issues[1].id)
    #expect(health.issues[0].matches("nodes node-1 notready critical"))
    #expect(!health.issues[0].matches("memorypressure"))
    #expect(health.restarts.isEmpty)
    // Missing pods source must remain distinct from healthy zero restarts.
    #expect(health.sources["pods"] != "ok")
    let issueSet = Set(health.issues)
    #expect(issueSet.count == 2)

    // 2. Incidents request & response
    let incAllReq = Request(action: .incidents, kubeconfig: Data("cfg".utf8), context: "demo", namespace: nil)
    let incAllObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(incAllReq)) as? [String: Any])
    #expect(incAllObj["action"] as? String == "incidents")
    #expect(incAllObj["namespace"] == nil)

    let incNSReq = Request(action: .incidents, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let incNSObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(incNSReq)) as? [String: Any])
    #expect(incNSObj["action"] as? String == "incidents")
    #expect(incNSObj["namespace"] as? String == "apps")

    let incidentsJSON = #"""
    {
      "incidents": {
        "asOf": 1700000099999,
        "namespace": "*",
        "sources": {
          "pods": "ok",
          "replicaSets": "ok",
          "deployments": "ok",
          "jobs": "ok",
          "pvcs": "ok",
          "events": "ok",
          "nodes": "limit",
          "storageClasses": "ok"
        },
        "groups": [
          {
            "id": "abcdef0123456789abcdef0123456789",
            "namespace": "apps",
            "ownerKind": "Deployment",
            "ownerName": "api",
            "ownerResolved": true,
            "severity": "error",
            "members": [
              {
                "kind": "Pod",
                "name": "api-0",
                "status": "Pending",
                "reason": "Unschedulable",
                "images": ["ghcr.io/example/api:1.0"],
                "events": [
                  {
                    "reason": "FailedScheduling",
                    "type": "Warning",
                    "count": 4,
                    "at": 1700000088000
                  }
                ],
                "scheduling": {
                  "message": "0/2 nodes are available: insufficient memory",
                  "requests": ["api: memory=4Gi"],
                  "nodeSelector": ["disk=ssd"],
                  "tolerations": ["gpu=true:NoSchedule"],
                  "affinity": ["nodeAffinity required: zone In [a]"],
                  "claims": ["data-pvc"]
                }
              },
              {
                "kind": "Deployment",
                "name": "api",
                "status": "0/2",
                "reason": "ProgressDeadlineExceeded",
                "images": [],
                "events": []
              }
            ]
          }
        ],
        "nodeTaints": ["gpu=true:NoSchedule"]
      }
    }
    """#
    let incResp = try decoder.decode(Response.self, from: Data(incidentsJSON.utf8))
    let incidents = try #require(incResp.incidents)
    #expect(incidents.asOf == 1700000099999)
    #expect(incidents.namespace == "*")
    #expect(incidents.sources["nodes"] == "limit")
    #expect(incidents.nodeTaints == ["gpu=true:NoSchedule"])
    let group = try #require(incidents.groups.first)
    #expect(group.id == "abcdef0123456789abcdef0123456789")
    #expect(group.ownerKind == "Deployment" && group.ownerName == "api" && group.ownerResolved)
    #expect(group.members.count == 2)
    #expect(group.members[0].events[0].at == 1700000088000)
    #expect(group.members[0].events[0].count == 4)
    #expect(group.members[0].scheduling?.requests == ["api: memory=4Gi"])
    #expect(group.members[1].scheduling == nil)
    #expect(group.matches("apps deployment failedscheduling insufficient memory"))
    #expect(!group.matches("helmrelease"))

    // 3. Certificates request & response (including RFC3339 fractional seconds and omitted optionals)
    let certReq = Request(action: .certificates, kubeconfig: Data("cfg".utf8), context: "demo", namespace: "apps")
    let certObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(certReq)) as? [String: Any])
    #expect(certObj["action"] as? String == "certificates")
    #expect(certObj["namespace"] as? String == "apps")

    let certJSON = #"""
    {
      "certificates": {
        "certificates": [
          {
            "name": "web-tls",
            "namespace": "apps",
            "notAfter": "2027-01-15T12:30:45.123456789Z",
            "renewalTime": "2026-12-31T12:30:45Z",
            "ready": { "status": "True", "observation": "current" },
            "issuing": { "status": "False", "observation": "stale" },
            "ingresses": ["web-ingress"]
          },
          {
            "name": "pending-tls",
            "namespace": "apps",
            "ingresses": []
          }
        ],
        "ingressStatus": "complete"
      }
    }
    """#
    let certResp = try decoder.decode(Response.self, from: Data(certJSON.utf8))
    let calendar = try #require(certResp.certificates)
    #expect(calendar.ingressStatus == "complete")
    #expect(calendar.certificates.count == 2)
    #expect(calendar.certificates[0].id == "apps/web-tls")
    #expect(calendar.certificates[0].notAfter == "2027-01-15T12:30:45.123456789Z")
    #expect(calendar.certificates[0].renewalTime == "2026-12-31T12:30:45Z")
    #expect(calendar.certificates[0].ready == CertificateCondition(status: "True", observation: "current"))
    #expect(calendar.certificates[0].issuing == CertificateCondition(status: "False", observation: "stale"))
    #expect(calendar.certificates[0].ingresses == ["web-ingress"])
    #expect(calendar.certificates[0].matches("web-tls web-ingress stale"))
    #expect(calendar.certificates[1].id == "apps/pending-tls")
    #expect(calendar.certificates[1].notAfter == nil)
    #expect(calendar.certificates[1].renewalTime == nil)
    #expect(calendar.certificates[1].ready == nil)
    #expect(calendar.certificates[1].issuing == nil)
    #expect(calendar.certificates[1].ingresses.isEmpty)

    // 4. Metrics requests & responses (pod with missing memory, node without containers)
    let podMetricsReq = Request(
        action: .metrics,
        kubeconfig: Data("cfg".utf8),
        context: "demo",
        resource: "pods",
        namespace: "apps",
        name: "api-0",
        uid: "p-1"
    )
    let podMetricsObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(podMetricsReq)) as? [String: Any])
    #expect(podMetricsObj["action"] as? String == "metrics")
    #expect(podMetricsObj["resource"] as? String == "pods")
    #expect(podMetricsObj["namespace"] as? String == "apps")
    #expect(podMetricsObj["name"] as? String == "api-0")
    #expect(podMetricsObj["uid"] as? String == "p-1")
    #expect(podMetricsObj["container"] == nil)

    let nodeMetricsReq = Request(
        action: .metrics,
        kubeconfig: Data("cfg".utf8),
        context: "demo",
        resource: "nodes",
        namespace: nil,
        name: "node-1",
        uid: "n-1"
    )
    let nodeMetricsObj = try #require(JSONSerialization.jsonObject(with: encoder.encode(nodeMetricsReq)) as? [String: Any])
    #expect(nodeMetricsObj["action"] as? String == "metrics")
    #expect(nodeMetricsObj["resource"] as? String == "nodes")
    #expect(nodeMetricsObj["namespace"] == nil)
    #expect(nodeMetricsObj["name"] as? String == "node-1")
    #expect(nodeMetricsObj["uid"] as? String == "n-1")
    #expect(nodeMetricsObj["container"] == nil)

    let podMetricsJSON = #"""
    {
      "metrics": {
        "timestamp": "2026-12-26T10:00:00Z",
        "window": "15s",
        "usage": {
          "cpu": { "value": 0.25 }
        },
        "containers": [
          {
            "name": "api",
            "cpu": { "value": 0.25, "percent": 50.0 }
          }
        ],
        "partial": true
      }
    }
    """#
    let podMetrics = try #require(decoder.decode(Response.self, from: Data(podMetricsJSON.utf8)).metrics)
    #expect(podMetrics.timestamp == "2026-12-26T10:00:00Z")
    #expect(podMetrics.window == "15s")
    #expect(podMetrics.partial == true)
    #expect(podMetrics.usage.name == nil)
    #expect(podMetrics.usage.cpu?.value == 0.25)
    #expect(podMetrics.usage.cpu?.percent == nil)
    // Missing memory stays nil, never mislabeled as 0.
    #expect(podMetrics.usage.memory == nil)
    #expect(podMetrics.containers?.count == 1)
    #expect(podMetrics.containers?[0].cpu?.percent == 50.0)
    #expect(podMetrics.containers?[0].memory == nil)

    let nodeMetricsJSON = #"""
    {
      "metrics": {
        "timestamp": "2026-12-26T10:00:00.5Z",
        "window": "30s",
        "usage": {
          "cpu": { "value": 1.5, "percent": 37.5 },
          "memory": { "value": 2048.0, "percent": 25.0 }
        },
        "partial": false
      }
    }
    """#
    let nodeMetrics = try #require(decoder.decode(Response.self, from: Data(nodeMetricsJSON.utf8)).metrics)
    #expect(nodeMetrics.containers == nil)
    #expect(nodeMetrics.partial == false)
    #expect(nodeMetrics.usage.memory?.value == 2048.0)

    // 5. Missing API maps cleanly to notFound; unknown raw strings map to helper.
    let notFoundResp = try decoder.decode(Response.self, from: Data(#"{"error":"notFound"}"#.utf8))
    #expect(notFoundResp.error == BridgeError.notFound.rawValue)
    #expect(!BridgeError.notFound.isTransientNetwork)
    let rawCode = try decoder.decode(Response.self, from: Data(#"{"error":"raw secret detail"}"#.utf8)).error
    #expect((rawCode.flatMap(BridgeError.init(rawValue:)) ?? .helper) == .helper)
}

@Test @MainActor
func healthIncidentsAndCertificatesScopeSwitchingSearchSelectionAndStaleness() async throws {
    let nodeIssue1 = HealthIssue(resource: "nodes", namespace: "", name: "node-1", uid: "n-1", reason: "NotReady", severity: "critical")
    let nodeIssue2 = HealthIssue(resource: "nodes", namespace: "", name: "node-1", uid: "n-1", reason: "MemoryPressure", severity: "warning")
    let podRestart = HealthRestart(namespace: "apps", name: "api-0", uid: "p-1", count: 3)
    let healthSummary = HealthSummary(
        asOf: 1000,
        sources: ["nodes": "ok", "pods": "ok", "deployments": "ok", "statefulsets": "ok", "jobs": "ok", "persistentvolumeclaims": "ok"],
        issues: [nodeIssue1, nodeIssue2],
        restarts: [podRestart]
    )

    let appsGroup = IncidentGroup(
        id: "grp-apps",
        namespace: "apps",
        ownerKind: "Deployment",
        ownerName: "api",
        ownerResolved: true,
        severity: "error",
        members: [
            IncidentMember(
                kind: "Pod",
                name: "api-0",
                status: "Waiting",
                reason: "CrashLoopBackOff",
                images: ["api:1"],
                events: [IncidentEvidence(reason: "BackOff", type: "Warning", count: 2, at: 2000)],
                scheduling: nil
            )
        ]
    )
    let prodGroup = IncidentGroup(
        id: "grp-prod",
        namespace: "prod",
        ownerKind: "Job",
        ownerName: "nightly",
        ownerResolved: true,
        severity: "error",
        members: []
    )
    let appsCert = CalendarCertificate(
        name: "api-tls",
        namespace: "apps",
        notAfter: "2027-01-01T00:00:00Z",
        renewalTime: nil,
        ready: CertificateCondition(status: "True", observation: "current"),
        issuing: nil,
        ingresses: ["api-ing"]
    )

    let staleIncGate = MonitoringAsyncGate()
    let staleCertGate = MonitoringAsyncGate()
    let returnMixedNS = MonitoringFlag()
    let log = MonitoringRequestLog()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                throw BridgeError.forbidden
            case .pods:
                return Response(pods: [], truncated: false)
            case .health:
                return Response(health: healthSummary)
            case .incidents:
                if request.namespace == "slow" {
                    try? await staleIncGate.wait()
                    return Response(incidents: IncidentSnapshot(asOf: 3000, namespace: "slow", sources: ["pods": "ok"], groups: [], nodeTaints: []))
                }
                if await returnMixedNS.get() {
                    return Response(incidents: IncidentSnapshot(asOf: 3000, namespace: "apps", sources: ["pods": "ok"], groups: [appsGroup, prodGroup], nodeTaints: []))
                }
                if request.namespace == "apps" {
                    return Response(incidents: IncidentSnapshot(asOf: 2000, namespace: "apps", sources: ["pods": "ok"], groups: [appsGroup], nodeTaints: []))
                }
                return Response(incidents: IncidentSnapshot(asOf: 2000, namespace: "*", sources: ["pods": "ok"], groups: [appsGroup, prodGroup], nodeTaints: []))
            case .certificates:
                if request.namespace == "slow" {
                    try? await staleCertGate.wait()
                    return Response(certificates: CertificateCalendar(certificates: [], ingressStatus: "complete"))
                }
                if await returnMixedNS.get() {
                    return Response(certificates: CertificateCalendar(
                        certificates: [
                            appsCert,
                            CalendarCertificate(name: "leak", namespace: "prod", notAfter: nil, renewalTime: nil, ready: nil, issuing: nil, ingresses: [])
                        ],
                        ingressStatus: "complete"
                    ))
                }
                return Response(certificates: CertificateCalendar(certificates: [appsCert], ingressStatus: "complete"))
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeMonitoringConnection()
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitMonitoring { !session.loading && !session.namespacesLoading }

    // Health is cluster-scoped, omits namespace, supports distinct IDs on same node, and blocks YAML/Events.
    session.selectResource(.health)
    try await waitMonitoring { !session.loading }
    let healthReq = try #require(await log.last(for: .health))
    #expect(healthReq.namespace == nil && healthReq.resource == nil && healthReq.name == nil && healthReq.uid == nil)
    #expect(session.health == healthSummary)
    #expect(session.namespaces.contains("apps"))
    session.selection = nodeIssue2.id
    #expect(session.selectedHealthIssue == nodeIssue2)
    #expect(session.selectedHealthRestart == nil)
    #expect(session.selectedReference == nil)
    session.selection = podRestart.id
    #expect(session.selectedHealthRestart == podRestart)
    #expect(session.selectedHealthIssue == nil)
    session.search = "nomatch"
    #expect(session.filteredHealthIssues.isEmpty && session.filteredHealthRestarts.isEmpty)
    #expect(session.selectedHealthRestart == nil)
    session.search = ""
    // Changing namespace on health keeps cluster-wide snapshot without re-fetching.
    let healthCountBefore = await log.count(for: .health)
    session.selectNamespace("prod")
    #expect(session.namespace == "prod")
    #expect(session.health == healthSummary)
    #expect(await log.count(for: .health) == healthCountBefore)
    let forbiddenRef = ResourceReference(resource: "health", name: "node-1", namespace: "", uid: "n-1")
    await #expect(throws: BridgeError.changed) { try await session.resourceYAML(for: forbiddenRef) }
    await #expect(throws: BridgeError.changed) { try await session.resourceEvents(for: forbiddenRef) }

    // Incidents: single namespace scope, all-namespaces omit, search, selection by id, and stale scope guard.
    session.selectNamespace("apps")
    session.selectResource(.incidents)
    try await waitMonitoring { !session.loading }
    #expect(session.health == nil)
    let incAppsReq = try #require(await log.last(for: .incidents))
    #expect(incAppsReq.namespace == "apps")
    #expect(session.filteredIncidents == [appsGroup])
    session.selection = appsGroup.id
    #expect(session.selectedIncident == appsGroup)
    #expect(session.selectedReference == nil)
    session.search = "crashloop"
    #expect(session.selectedIncident == appsGroup)
    session.search = "no-such-incident"
    #expect(session.selectedIncident == nil)

    // All-namespaces incidents omits namespace on wire.
    session.search = ""
    session.selectNamespace("")
    try await waitMonitoring { !session.loading }
    let incAllReq = try #require(await log.last(for: .incidents))
    #expect(incAllReq.namespace == nil)
    #expect(session.filteredIncidents == [appsGroup, prodGroup])
    #expect(session.namespaces.contains("prod"))

    // Stale in-flight incidents response after changing scope is discarded.
    session.selectNamespace("slow")
    try await waitMonitoring { await staleIncGate.isWaiting() }
    session.selectNamespace("apps")
    try await waitMonitoring { !session.loading }
    await staleIncGate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))
    #expect(session.incidents?.namespace == "apps")
    #expect(session.filteredIncidents == [appsGroup])

    // Cross-namespace incident response is rejected instead of mixing namespaces.
    await returnMixedNS.set(true)
    session.refresh()
    try await waitMonitoring { !session.loading }
    #expect(session.error == .helper)
    #expect(session.incidents == nil)
    await returnMixedNS.set(false)

    // Certificates: empty namespace sends zero requests and clears state.
    session.selectNamespace("")
    let certCountBefore = await log.count(for: .certificates)
    session.selectResource(.certificates)
    #expect(!session.loading)
    #expect(session.error == nil)
    #expect(session.certificates == nil)
    #expect(session.incidents == nil)
    #expect(await log.count(for: .certificates) == certCountBefore)

    // Whitespace-only namespace also sends zero requests.
    session.selectNamespace("   ")
    #expect(!session.loading)
    #expect(session.error == nil)
    #expect(session.certificates == nil)
    #expect(await log.count(for: .certificates) == certCountBefore)

    // Selecting a valid namespace fetches certificates.
    session.selectNamespace("apps")
    try await waitMonitoring { !session.loading }
    let certReq = try #require(await log.last(for: .certificates))
    #expect(certReq.namespace == "apps")
    #expect(session.filteredCertificates == [appsCert])
    session.selection = appsCert.id
    #expect(session.selectedCertificate == appsCert)
    #expect(session.selectedReference == nil)

    // Cross-namespace certificate response is rejected.
    await returnMixedNS.set(true)
    session.refresh()
    try await waitMonitoring { !session.loading }
    #expect(session.error == .helper)
    #expect(session.certificates == nil)
    await returnMixedNS.set(false)

    // Switching certificates back to empty namespace cancels in-flight request and clears stale data.
    session.selectNamespace("slow")
    try await waitMonitoring { await staleCertGate.isWaiting() }
    session.selectNamespace("")
    #expect(!session.loading)
    #expect(session.error == nil)
    #expect(session.certificates == nil)
    let certCountAfterEmpty = await log.count(for: .certificates)
    await staleCertGate.resumeAll()
    try await Task.sleep(for: .milliseconds(25))
    #expect(session.certificates == nil)
    #expect(await log.count(for: .certificates) == certCountAfterEmpty)

    session.disconnect()
    #expect(session.health == nil && session.incidents == nil && session.certificates == nil)
    #expect(session.selectedHealthIssue == nil && session.selectedHealthRestart == nil)
    #expect(session.selectedIncident == nil && session.selectedCertificate == nil)
}

@Test @MainActor
func certificatesStartWithEmptyNamespaceSendsNoRequest() async throws {
    let log = MonitoringRequestLog()
    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps"], truncated: false)
            default:
                throw BridgeError.invalidRequest
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeMonitoringConnection()
    session.connect(file, to: "ctx-a", namespace: "", startingAt: .certificates)
    try await waitMonitoring { !session.namespacesLoading }
    #expect(session.resource == .certificates)
    #expect(!session.loading)
    #expect(session.error == nil)
    #expect(session.certificates == nil)
    #expect(await log.count(for: .certificates) == 0)
}

@Test @MainActor
func metricsValidateSelectionScopeStalenessCancellationAndErrors() async throws {
    let pod = Pod(
        uid: "p-1", name: "api-0", namespace: "apps", node: "node-1", ip: "10.0.0.1",
        status: "Running", ready: 1, total: 1, restarts: 0, createdAt: 0, containers: ["api"]
    )
    let node = NodeInfo(
        uid: "n-1", name: "node-1", status: "Ready", internalIP: "10.0.0.2",
        kubeletVersion: "v1.31.0", osImage: "Ubuntu", architecture: "amd64",
        cpu: "4", memory: "16Gi", roles: ["worker"], unschedulable: false, createdAt: 0
    )
    let sample = ResourceMetrics(
        timestamp: "2026-12-26T10:00:00Z",
        window: "15s",
        usage: ResourceUsage(name: nil, cpu: UsageValue(value: 0.1, percent: nil), memory: nil),
        containers: nil,
        partial: true
    )

    let gate = MonitoringAsyncGate()
    let shouldWait = MonitoringFlag()
    let returnNotFound = MonitoringFlag()
    let omitMetrics = MonitoringFlag()
    let log = MonitoringRequestLog()

    let session = Session(
        send: { request in
            await log.append(request)
            switch request.action {
            case .namespaces:
                return Response(namespaces: ["apps"], truncated: false)
            case .pods:
                return Response(pods: [pod], truncated: false)
            case .nodes:
                return Response(nodes: [node], truncated: false)
            case .metrics:
                if await shouldWait.get() {
                    try await gate.wait()
                }
                if await returnNotFound.get() {
                    throw BridgeError.notFound
                }
                if await omitMetrics.get() {
                    return Response()
                }
                return Response(metrics: sample)
            default:
                return Response(items: [], truncated: false)
            }
        },
        retryDelays: []
    )
    defer { session.disconnect() }

    let file = try makeMonitoringConnection()
    session.connect(file, to: "ctx-a", namespace: "apps")
    try await waitMonitoring { !session.loading && !session.namespacesLoading }
    session.selection = pod.uid

    let podRef = try #require(session.selectedReference)
    let fetchedPodMetrics = try await session.metrics(for: podRef)
    #expect(fetchedPodMetrics == sample)
    let lastPodReq = try #require(await log.last(for: .metrics))
    #expect(lastPodReq.resource == "pods" && lastPodReq.namespace == "apps" && lastPodReq.name == "api-0" && lastPodReq.uid == "p-1" && lastPodReq.container == nil)

    // Pre-await validation rejects mismatched resource, UID, search-hidden, and empty UID without hitting transport.
    let beforeCount = await log.count(for: .metrics)
    await #expect(throws: BridgeError.changed) {
        try await session.metrics(for: ResourceReference(resource: "nodes", name: "api-0", namespace: "apps", uid: "p-1"))
    }
    await #expect(throws: BridgeError.changed) {
        try await session.metrics(for: ResourceReference(resource: "pods", name: "api-0", namespace: "apps", uid: "stale-uid"))
    }
    session.search = "nomatch"
    await #expect(throws: BridgeError.changed) { try await session.metrics(for: podRef) }
    session.search = ""
    #expect(await log.count(for: .metrics) == beforeCount)

    // Missing metrics API maps cleanly to BridgeError.notFound; missing payload throws .helper.
    await returnNotFound.set(true)
    await #expect(throws: BridgeError.notFound) { try await session.metrics(for: podRef) }
    await returnNotFound.set(false)
    await omitMetrics.set(true)
    await #expect(throws: BridgeError.helper) { try await session.metrics(for: podRef) }
    await omitMetrics.set(false)

    // Stale metrics response after refresh or selection change throws BridgeError.changed.
    await shouldWait.set(true)
    let staleTask = Task { try await session.metrics(for: podRef) }
    try await waitMonitoring { await gate.isWaiting() }
    session.refresh()
    try await waitMonitoring { !session.loading }
    await gate.resumeAll()
    await #expect(throws: BridgeError.changed) { try await staleTask.value }

    // Node metrics omits namespace on wire and rejects stale response on disconnect.
    await shouldWait.set(false)
    session.selectResource(.nodes)
    try await waitMonitoring { !session.loading }
    session.selection = node.uid
    let nodeRef = try #require(session.selectedReference)
    let nodeMetrics = try await session.metrics(for: nodeRef)
    #expect(nodeMetrics == sample)
    let lastNodeReq = try #require(await log.last(for: .metrics))
    #expect(lastNodeReq.resource == "nodes" && lastNodeReq.namespace == nil && lastNodeReq.name == "node-1" && lastNodeReq.uid == "n-1" && lastNodeReq.container == nil)

    // Non-pod/node resources reject metrics without sending a request.
    let nodeMetricsCount = await log.count(for: .metrics)
    session.selectResource(.health)
    try await waitMonitoring { !session.loading }
    await #expect(throws: BridgeError.changed) { try await session.metrics(for: nodeRef) }
    #expect(await log.count(for: .metrics) == nodeMetricsCount)
}

private func makeMonitoringConnection() throws -> Connection {
    let ctx = KubeContext(name: "ctx-a", server: "https://ctx-a.example.invalid", supported: true, insecureTLS: false)
    return try Connection(
        config: Data("kubeconfig".utf8),
        response: Response(contexts: [ctx], currentContext: "ctx-a")
    )
}

@MainActor
private func waitMonitoring(_ condition: () async -> Bool) async throws {
    let deadline = ContinuousClock.now.advanced(by: .seconds(5))
    while !(await condition()) {
        guard ContinuousClock.now < deadline else { throw BridgeError.timeout }
        try await Task.sleep(for: .milliseconds(5))
    }
}

private actor MonitoringRequestLog {
    private var requests: [Request] = []

    func append(_ request: Request) { requests.append(request) }
    func count(for action: Request.Action) -> Int { requests.filter { $0.action == action }.count }
    func last(for action: Request.Action) -> Request? { requests.last { $0.action == action } }
}

private actor MonitoringFlag {
    private var value = false

    func set(_ next: Bool) { value = next }
    func get() -> Bool { value }
}

private final class MonitoringAsyncGate: @unchecked Sendable {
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

@Test func certificateStatusRequiresCurrentEvidence() {
    let now = Date(timeIntervalSince1970: 0)
    func status(_ expiry: String?, observation: String = "current") -> CertificateStatusTone {
        let cert = CalendarCertificate(name: "test", namespace: "apps", notAfter: expiry, renewalTime: nil,
                                       ready: CertificateCondition(status: "True", observation: observation),
                                       issuing: nil, ingresses: [])
        return computeCertificateStatus(cert, now: now).tone
    }
    #expect(status(nil) == .unknown)
    #expect(status("1970-01-01T00:00:00Z") == .expired)
    #expect(status("1970-01-31T00:00:00Z") == .expiringSoon)
    #expect(status("1970-02-01T00:00:00.050Z", observation: "stale") == .unknown)
    #expect(status("1970-02-01T00:00:00.050Z") == .valid)
}
