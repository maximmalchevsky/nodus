import AppKit
import Observation

struct Connection: Identifiable {
    let id = UUID()
    let config: Data
    let contexts: [KubeContext]
    let current: String

    init(config: Data, response: Response) throws {
        guard let contexts = response.contexts, !contexts.isEmpty else { throw BridgeError.invalidConfig }
        self.config = config
        self.contexts = contexts.sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
        current = contexts.first { $0.name == response.currentContext && $0.usable }?.name
            ?? self.contexts.first(where: \.usable)?.name ?? ""
    }
}

enum ResourceKind: String, CaseIterable, Sendable {
    case pods, nodes, deployments, services, ingresses, events
    case namespaceList, replicaSets, statefulSets, daemonSets, jobs, cronJobs
    case networkPolicies, configMaps, secrets, persistentVolumeClaims, persistentVolumes
    case helm, gitOps
    case health, incidents, certificates
    case discovery, topology
}

struct ResourceReference: Hashable, Sendable {
    let resource, name, namespace, uid: String
}

struct NamespaceListing: Equatable, Sendable {
    let names: [String]
    let limited: Bool

    init(names: [String] = [], limited: Bool = false) {
        self.names = names
        self.limited = limited
    }
}

@MainActor @Observable
final class Session {
    typealias Transport = @Sendable (Request) async throws -> Response
    typealias Sleeper = @Sendable (Duration) async throws -> Void
    typealias Clock = @Sendable () -> ContinuousClock.Instant

    private static let defaultRetryDelays: [Duration] = [.milliseconds(250), .milliseconds(500)]
    private static let defaultMaxRetryElapsed: Duration = .seconds(5)

    private let transport: Transport
    private let retryDelays: [Duration]
    private let maxRetryElapsed: Duration
    private let sleep: Sleeper
    private let now: Clock
    private(set) var connection: Connection?
    private(set) var context: KubeContext?
    var pending: Connection?
    var importError: BridgeError?
    private(set) var importing = false
    private(set) var loading = false
    private(set) var error: BridgeError?
    private(set) var resource: ResourceKind = .pods
    private(set) var pods: [Pod] = []
    private(set) var nodes: [NodeInfo] = []
    private(set) var deployments: [DeploymentInfo] = []
    private(set) var services: [ServiceInfo] = []
    private(set) var ingresses: [IngressInfo] = []
    private(set) var events: [EventInfo] = []
    private(set) var items: [CatalogItem] = []
    private(set) var helm: [HelmRelease] = []
    private(set) var helmSkipped = 0
    private(set) var gitOps: GitOpsResult?
    private(set) var health: HealthSummary?
    private(set) var incidents: IncidentSnapshot?
    private(set) var certificates: CertificateCalendar?
    private(set) var discovery: DiscoveryResult?
    private(set) var topology: TopologyGraph?
    private(set) var truncated = false
    private(set) var namespaces: [String] = []
    private(set) var namespacesLoading = false
    private(set) var namespacesLimited = false
    private(set) var updatedAt: Date?
    var namespace = ""
    var search = ""
    var gitOpsProvider = ""
    var selection: String?
    var inspector = true
    var searchPresented = false
    @ObservationIgnored private var request: Task<Void, Never>?
    @ObservationIgnored private var namespaceTask: Task<Void, Never>?
    @ObservationIgnored private var read: Task<Void, Never>?
    @ObservationIgnored private var resourceRequestID: UInt64 = 0
    @ObservationIgnored private var namespaceRequestID: UInt64 = 0
    @ObservationIgnored private var discoveredNamespaces: [String]?
    @ObservationIgnored private var derivedNamespaces: [ResourceKind: Set<String>] = [:]

    init(
        bridge: Bridge = Bridge(),
        send: Transport? = nil,
        retryDelays: [Duration] = defaultRetryDelays,
        maxRetryElapsed: Duration = defaultMaxRetryElapsed,
        sleep: @escaping Sleeper = { try await Task.sleep(for: $0) },
        now: @escaping Clock = { ContinuousClock.now }
    ) {
        self.transport = send ?? { try await bridge.send($0) }
        self.retryDelays = retryDelays
        self.maxRetryElapsed = maxRetryElapsed
        self.sleep = sleep
        self.now = now
    }

    var filtered: [Pod] { search.isEmpty ? pods : pods.filter { $0.matches(search) } }
    var filteredNodes: [NodeInfo] { search.isEmpty ? nodes : nodes.filter { $0.matches(search) } }
    var filteredDeployments: [DeploymentInfo] {
        search.isEmpty ? deployments : deployments.filter { $0.matches(search) }
    }
    var filteredServices: [ServiceInfo] {
        search.isEmpty ? services : services.filter { $0.matches(search) }
    }
    var filteredIngresses: [IngressInfo] {
        search.isEmpty ? ingresses : ingresses.filter { $0.matches(search) }
    }
    var filteredEvents: [EventInfo] {
        search.isEmpty ? events : events.filter { $0.matches(search) }
    }
    var filteredItems: [CatalogItem] {
        search.isEmpty ? items : items.filter { $0.matches(search) }
    }
    var filteredHelm: [HelmRelease] {
        search.isEmpty ? helm : helm.filter { $0.matches(search) }
    }
    var filteredGitOps: [GitOpsItem] {
        let all = gitOps?.items ?? []
        let byProvider = gitOpsProvider.isEmpty ? all : all.filter { $0.provider == gitOpsProvider }
        return search.isEmpty ? byProvider : byProvider.filter { $0.matches(search) }
    }
    var filteredHealthIssues: [HealthIssue] {
        let all = health?.issues ?? []
        return search.isEmpty ? all : all.filter { $0.matches(search) }
    }
    var filteredHealthRestarts: [HealthRestart] {
        let all = health?.restarts ?? []
        return search.isEmpty ? all : all.filter { $0.matches(search) }
    }
    var filteredIncidents: [IncidentGroup] {
        let all = incidents?.groups ?? []
        return search.isEmpty ? all : all.filter { $0.matches(search) }
    }
    var filteredCertificates: [CalendarCertificate] {
        let all = certificates?.certificates ?? []
        return search.isEmpty ? all : all.filter { $0.matches(search) }
    }
    var filteredDiscovery: [DiscoveredResource] {
        let all = discovery?.resources ?? []
        return search.isEmpty ? all : all.filter { $0.matches(search) }
    }
    var filteredTopologyNodes: [TopologyNode] {
        let all = topology?.nodes ?? []
        return search.isEmpty ? all : all.filter { $0.matches(search) }
    }
    var selected: Pod? {
        guard resource == .pods, let selection else { return nil }
        return filtered.first { $0.uid == selection }
    }
    var selectedNode: NodeInfo? {
        guard resource == .nodes, let selection else { return nil }
        return filteredNodes.first { $0.uid == selection }
    }
    var selectedDeployment: DeploymentInfo? {
        guard resource == .deployments, let selection else { return nil }
        return filteredDeployments.first { $0.uid == selection }
    }
    var selectedService: ServiceInfo? {
        guard resource == .services, let selection else { return nil }
        return filteredServices.first { $0.uid == selection }
    }
    var selectedIngress: IngressInfo? {
        guard resource == .ingresses, let selection else { return nil }
        return filteredIngresses.first { $0.uid == selection }
    }
    var selectedEvent: EventInfo? {
        guard resource == .events, let selection else { return nil }
        return filteredEvents.first { $0.uid == selection }
    }
    var selectedItem: CatalogItem? {
        guard case .catalog = Self.route(for: resource), let selection else { return nil }
        return filteredItems.first { $0.id == selection }
    }
    var selectedHelm: HelmRelease? {
        guard resource == .helm, let selection else { return nil }
        return filteredHelm.first { $0.uid == selection }
    }
    var selectedGitOps: GitOpsItem? {
        guard resource == .gitOps, let selection else { return nil }
        return filteredGitOps.first { $0.uid == selection }
    }
    var selectedHealthIssue: HealthIssue? {
        guard resource == .health, let selection else { return nil }
        return filteredHealthIssues.first { $0.id == selection }
    }
    var selectedHealthRestart: HealthRestart? {
        guard resource == .health, let selection else { return nil }
        return filteredHealthRestarts.first { $0.id == selection }
    }
    var selectedIncident: IncidentGroup? {
        guard resource == .incidents, let selection else { return nil }
        return filteredIncidents.first { $0.id == selection }
    }
    var selectedCertificate: CalendarCertificate? {
        guard resource == .certificates, let selection else { return nil }
        return filteredCertificates.first { $0.id == selection }
    }
    var selectedDiscovery: DiscoveredResource? {
        guard resource == .discovery, let selection else { return nil }
        return filteredDiscovery.first { $0.id == selection }
    }
    var selectedTopologyNode: TopologyNode? {
        guard resource == .topology, let selection else { return nil }
        return topology?.nodes.first { $0.uid == selection }
    }
    var selectedReference: ResourceReference? {
        let key = Self.descriptorKey(for: resource)
        let clusterScoped = Self.isClusterScoped(resource)
        switch Self.route(for: resource) {
        case .pods:
            guard let item = selected else { return nil }
            return ResourceReference(resource: key, name: item.name, namespace: item.namespace, uid: item.uid)
        case .nodes:
            guard let item = selectedNode else { return nil }
            return ResourceReference(resource: key, name: item.name, namespace: "", uid: item.uid)
        case .deployments:
            guard let item = selectedDeployment else { return nil }
            return ResourceReference(resource: key, name: item.name, namespace: item.namespace, uid: item.uid)
        case .services:
            guard let item = selectedService else { return nil }
            return ResourceReference(resource: key, name: item.name, namespace: item.namespace, uid: item.uid)
        case .ingresses:
            guard let item = selectedIngress else { return nil }
            return ResourceReference(resource: key, name: item.name, namespace: item.namespace, uid: item.uid)
        case .events:
            guard let item = selectedEvent else { return nil }
            return ResourceReference(resource: key, name: item.name, namespace: item.namespace, uid: item.uid)
        case .catalog:
            guard let item = selectedItem else { return nil }
            return ResourceReference(
                resource: key,
                name: item.name,
                namespace: clusterScoped ? "" : item.namespace,
                uid: item.uid
            )
        case .helm, .gitOps, .health, .incidents, .certificates, .discovery, .topology:
            return nil
        }
    }

    func chooseFile() {
        let panel = NSOpenPanel()
        panel.canChooseDirectories = false
        panel.allowsMultipleSelection = false
        panel.showsHiddenFiles = true
        panel.message = localized("openHint")
        panel.directoryURL = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".kube")
        panel.begin { [weak self] result in
            guard result == .OK, let url = panel.url else { return }
            self?.inspect(url)
        }
    }

    func inspect(_ url: URL) {
        read?.cancel()
        importing = true
        importError = nil
        pending = nil
        read = Task { [weak self, transport] in
            defer { if !Task.isCancelled { self?.importing = false } }
            do {
                let data = try await Task.detached {
                    let access = url.startAccessingSecurityScopedResource()
                    defer { if access { url.stopAccessingSecurityScopedResource() } }
                    return try Bridge.readConfig(url)
                }.value
                try Task.checkCancellation()
                let result = try await transport(Request(action: .contexts, kubeconfig: data))
                guard !Task.isCancelled else { return }
                self?.pending = try Connection(config: data, response: result)
            } catch {
                if !Task.isCancelled { self?.importError = error as? BridgeError ?? .file }
            }
        }
    }

    func connect(_ file: Connection, to name: String, namespace: String, startingAt: ResourceKind = .pods) {
        guard let chosen = file.contexts.first(where: { $0.name == name && $0.usable }) else { return }
        disconnect()
        connection = file
        context = chosen
        resource = startingAt
        self.namespace = namespace.trimmingCharacters(in: .whitespacesAndNewlines)
        loadResource(retryDelays: retryDelays)
        startNamespaceDiscovery(file, to: chosen.name)
    }

    func disconnect() {
        request?.cancel()
        namespaceTask?.cancel()
        read?.cancel()
        request = nil
        namespaceTask = nil
        read = nil
        resourceRequestID &+= 1
        namespaceRequestID &+= 1
        context = nil
        connection = nil
        pending = nil
        error = nil
        updatedAt = nil
        importError = nil
        importing = false
        loading = false
        resource = .pods
        clearResourceItems()
        namespaces = []
        namespacesLoading = false
        namespacesLimited = false
        discoveredNamespaces = nil
        derivedNamespaces = [:]
        selection = nil
        truncated = false
        search = ""
        gitOpsProvider = ""
        namespace = ""
    }

    func selectResource(_ kind: ResourceKind) {
        guard resource != kind else { return }
        if resource == .gitOps { gitOpsProvider = "" }
        resource = kind
        clearResourceItems()
        selection = nil
        search = ""
        updatedAt = nil
        truncated = false
        error = nil
        refresh()
    }

    func selectNamespace(_ value: String) {
        guard namespace != value else { return }
        namespace = value
        guard !Self.isClusterScoped(resource) else { return }
        clearResourceItems()
        selection = nil
        updatedAt = nil
        truncated = false
        refresh()
    }

    func discoverNamespaces(_ file: Connection, to name: String) async -> NamespaceListing {
        await Self.fetchNamespaces(file, to: name, using: transport) ?? NamespaceListing(names: [], limited: true)
    }

    func refresh() {
        loadResource(retryDelays: [])
    }

    func podDiagnostics(for pod: Pod) async throws -> PodDiagnostics {
        let context = try validatePodSelection(pod)
        let query = Request(
            action: .podDiagnostics,
            kubeconfig: context.kubeconfig,
            context: context.contextName,
            resource: "pods",
            namespace: pod.namespace,
            name: pod.name,
            uid: pod.uid
        )
        let response = try await transport(query)
        try Task.checkCancellation()
        guard matchesActivePod(pod, context: context) else { throw BridgeError.changed }
        guard let diagnostics = response.diagnostics else { throw BridgeError.helper }
        return diagnostics
    }

    func logs(for pod: Pod, container: String, previous: Bool = false) async throws -> Response {
        let context = try validatePodSelection(pod)
        guard !container.isEmpty,
              let selected,
              selected.containers.contains(container),
              pod.containers.contains(container) else {
            throw BridgeError.changed
        }
        let query = Request(
            action: previous ? .previousLogs : .logs,
            kubeconfig: context.kubeconfig,
            context: context.contextName,
            namespace: pod.namespace,
            name: pod.name,
            uid: pod.uid,
            container: container
        )
        let response = try await transport(query)
        try Task.checkCancellation()
        guard matchesActivePod(pod, context: context),
              let current = self.selected,
              current.containers.contains(container) else {
            throw BridgeError.changed
        }
        return response
    }

    private struct PodRequestContext {
        let connectionID: UUID
        let kubeconfig: Data
        let contextName: String
        let token: UInt64
    }

    private func validatePodSelection(_ pod: Pod) throws -> PodRequestContext {
        guard let connection,
              let context,
              resource == .pods,
              let selected,
              !pod.uid.isEmpty,
              !pod.name.isEmpty,
              !pod.namespace.isEmpty,
              selected.uid == pod.uid,
              selected.name == pod.name,
              selected.namespace == pod.namespace else {
            throw BridgeError.changed
        }
        return PodRequestContext(
            connectionID: connection.id,
            kubeconfig: connection.config,
            contextName: context.name,
            token: resourceRequestID
        )
    }

    private func matchesActivePod(_ pod: Pod, context: PodRequestContext) -> Bool {
        connection?.id == context.connectionID
            && self.context?.name == context.contextName
            && resource == .pods
            && resourceRequestID == context.token
            && selected?.uid == pod.uid
            && selected?.name == pod.name
            && selected?.namespace == pod.namespace
    }

    func helmHistory(for release: HelmRelease) async throws -> [HelmRelease] {
        guard let connection,
              let context,
              resource == .helm,
              let selected = selectedHelm,
              !release.uid.isEmpty,
              !release.name.isEmpty,
              !release.namespace.isEmpty,
              selected.uid == release.uid,
              selected.name == release.name,
              selected.namespace == release.namespace else {
            throw BridgeError.changed
        }
        let connectionID = connection.id
        let contextName = context.name
        let token = resourceRequestID
        let query = Request(
            action: .helmHistory,
            kubeconfig: connection.config,
            context: contextName,
            namespace: release.namespace,
            name: release.name,
            uid: release.uid
        )
        let response = try await transport(query)
        try Task.checkCancellation()
        guard self.connection?.id == connectionID,
              self.context?.name == contextName,
              self.resource == .helm,
              self.resourceRequestID == token,
              let current = self.selectedHelm,
              current.uid == release.uid,
              current.name == release.name,
              current.namespace == release.namespace else {
            throw BridgeError.changed
        }
        guard let history = response.helm else { throw BridgeError.helper }
        guard let first = history.first,
              first.uid == release.uid,
              first.name == release.name,
              first.namespace == release.namespace else {
            throw BridgeError.changed
        }
        return history
    }

    func resourceYAML(for reference: ResourceReference) async throws -> Response {
        let response = try await fetchResourceDetail(for: reference, action: .resourceYAML)
        guard response.yaml != nil else { throw BridgeError.helper }
        return response
    }

    func resourceEvents(for reference: ResourceReference) async throws -> Response {
        let response = try await fetchResourceDetail(for: reference, action: .resourceEvents)
        guard response.events != nil else { throw BridgeError.helper }
        return response
    }

    func metrics(for reference: ResourceReference) async throws -> ResourceMetrics {
        guard resource == .pods || resource == .nodes,
              reference.resource == Self.descriptorKey(for: resource) else {
            throw BridgeError.changed
        }
        let response = try await fetchResourceDetail(for: reference, action: .metrics)
        guard let metrics = response.metrics else { throw BridgeError.helper }
        return metrics
    }

    func customResources(for item: DiscoveredResource, namespace: String) async throws -> CustomResourcesResult {
        let scopedNamespace = namespace.trimmingCharacters(in: .whitespacesAndNewlines)
        let response = try await fetchDiscoveryDetail(
            for: item,
            action: .customResources,
            namespace: item.namespaced && !scopedNamespace.isEmpty ? scopedNamespace : nil
        )
        guard let result = response.customResources,
              result.target == item.target,
              result.kind == item.kind,
              result.namespaced == item.namespaced else {
            throw BridgeError.helper
        }
        var seenUIDs = Set<String>()
        for entry in result.items {
            guard !entry.uid.isEmpty, seenUIDs.insert(entry.uid).inserted else {
                throw BridgeError.helper
            }
            if item.namespaced {
                if scopedNamespace.isEmpty {
                    guard !entry.namespace.isEmpty else { throw BridgeError.helper }
                } else {
                    guard entry.namespace == scopedNamespace else { throw BridgeError.helper }
                }
            } else {
                guard entry.namespace.isEmpty else { throw BridgeError.helper }
            }
        }
        return result
    }

    func customSchema(for item: DiscoveredResource) async throws -> CustomSchema {
        let response = try await fetchDiscoveryDetail(for: item, action: .customSchema)
        guard let schema = response.customSchema,
              schema.target == item.target,
              schema.kind == item.kind,
              schema.namespaced == item.namespaced,
              schema.versions.contains(where: { $0.name == item.version && $0.served }) else {
            throw BridgeError.helper
        }
        return schema
    }

    private func fetchDiscoveryDetail(
        for item: DiscoveredResource,
        action: Request.Action,
        namespace: String? = nil
    ) async throws -> Response {
        guard let connection,
              let context,
              resource == .discovery,
              item.browsable,
              selectedDiscovery == item else {
            throw BridgeError.changed
        }
        let connectionID = connection.id
        let contextName = context.name
        let token = resourceRequestID
        let query = Request(
            action: action,
            kubeconfig: connection.config,
            context: contextName,
            resource: item.id,
            namespace: namespace
        )
        let response = try await transport(query)
        try Task.checkCancellation()
        guard self.connection?.id == connectionID,
              self.context?.name == contextName,
              self.resource == .discovery,
              self.resourceRequestID == token,
              self.selectedDiscovery == item else {
            throw BridgeError.changed
        }
        return response
    }

    private func fetchResourceDetail(
        for reference: ResourceReference,
        action: Request.Action
    ) async throws -> Response {
        guard let connection, let context else { throw BridgeError.changed }
        let clusterScoped = Self.isClusterScoped(resource)
        guard selectedReference == reference,
              !reference.uid.isEmpty,
              !reference.name.isEmpty,
              clusterScoped || !reference.namespace.isEmpty else {
            throw BridgeError.changed
        }
        let connectionID = connection.id
        let contextName = context.name
        let targetResource = resource
        let token = resourceRequestID
        let query = Request(
            action: action,
            kubeconfig: connection.config,
            context: contextName,
            resource: reference.resource,
            namespace: clusterScoped ? nil : reference.namespace,
            name: reference.name,
            uid: reference.uid
        )
        let response = try await transport(query)
        try Task.checkCancellation()
        guard self.connection?.id == connectionID,
              self.context?.name == contextName,
              self.resource == targetResource,
              self.resourceRequestID == token,
              self.selectedReference == reference else {
            throw BridgeError.changed
        }
        return response
    }

    private enum ResourcePayload: Sendable {
        case pods([Pod], truncated: Bool)
        case nodes([NodeInfo], truncated: Bool)
        case deployments([DeploymentInfo], truncated: Bool)
        case services([ServiceInfo], truncated: Bool)
        case ingresses([IngressInfo], truncated: Bool)
        case events([EventInfo], truncated: Bool)
        case items(ResourceKind, [CatalogItem], truncated: Bool)
        case helm([HelmRelease], skipped: Int)
        case gitOps(GitOpsResult)
        case health(HealthSummary)
        case incidents(IncidentSnapshot)
        case certificates(CertificateCalendar)
        case discovery(DiscoveryResult)
        case topology(TopologyGraph)
    }

    private func loadResource(retryDelays: [Duration]) {
        guard let connection, let context else { return }
        request?.cancel()
        resourceRequestID &+= 1
        let token = resourceRequestID
        let targetResource = resource
        let currentNamespace = namespace.trimmingCharacters(in: .whitespacesAndNewlines)
        if (targetResource == .certificates || targetResource == .topology) && currentNamespace.isEmpty {
            clearResourceItems()
            selection = nil
            updatedAt = nil
            truncated = false
            error = nil
            loading = false
            return
        }
        loading = true
        error = nil
        let query = Self.makeRequest(
            for: targetResource,
            kubeconfig: connection.config,
            context: context.name,
            namespace: currentNamespace
        )
        request = Task { [weak self, transport, sleep, now, maxRetryElapsed] in
            let startedAt = now()
            var attempt = 0
            while true {
                do {
                    try Task.checkCancellation()
                    let result = try await transport(query)
                    let payload = try Self.decodePayload(result, for: targetResource, scopedNamespace: currentNamespace)
                    guard let self, !Task.isCancelled, self.resourceRequestID == token,
                          self.resource == targetResource,
                          Self.isClusterScoped(targetResource) || self.namespace.trimmingCharacters(in: .whitespacesAndNewlines) == currentNamespace else { return }
                    self.applyPayload(payload, scopedNamespace: currentNamespace)
                    if !self.hasSelectedItem { self.selection = nil }
                    self.updatedAt = Date()
                    self.error = nil
                    self.loading = false
                    return
                } catch is CancellationError {
                    return
                } catch {
                    guard !Task.isCancelled else { return }
                    let elapsed = startedAt.duration(to: now())
                    let retryDelay: Duration? = {
                        guard attempt < retryDelays.count,
                              let bridgeError = error as? BridgeError,
                              bridgeError.isTransientNetwork,
                              elapsed + retryDelays[attempt] <= maxRetryElapsed else { return nil }
                        return retryDelays[attempt]
                    }()
                    if let delay = retryDelay {
                        guard self?.resourceRequestID == token, self?.resource == targetResource else { return }
                        attempt += 1
                        do {
                            try await sleep(delay)
                        } catch {
                            return
                        }
                        guard !Task.isCancelled, self?.resourceRequestID == token,
                              self?.resource == targetResource else { return }
                        continue
                    }
                    guard let self, self.resourceRequestID == token, self.resource == targetResource else { return }
                    self.clearResourceItems()
                    self.selection = nil
                    self.updatedAt = nil
                    self.truncated = false
                    self.error = error as? BridgeError ?? .unreachable
                    self.loading = false
                    return
                }
            }
        }
    }

    private func applyPayload(_ payload: ResourcePayload, scopedNamespace: String) {
        clearResourceItems()
        switch payload {
        case .pods(let list, let isTruncated):
            pods = list
            truncated = isTruncated
            recordDerivedNamespaces(list.map(\.namespace), for: .pods, scopedNamespace: scopedNamespace)
        case .nodes(let list, let isTruncated):
            nodes = list
            truncated = isTruncated
        case .deployments(let list, let isTruncated):
            deployments = list
            truncated = isTruncated
            recordDerivedNamespaces(list.map(\.namespace), for: .deployments, scopedNamespace: scopedNamespace)
        case .services(let list, let isTruncated):
            services = list
            truncated = isTruncated
            recordDerivedNamespaces(list.map(\.namespace), for: .services, scopedNamespace: scopedNamespace)
        case .ingresses(let list, let isTruncated):
            ingresses = list
            truncated = isTruncated
            recordDerivedNamespaces(list.map(\.namespace), for: .ingresses, scopedNamespace: scopedNamespace)
        case .events(let list, let isTruncated):
            events = list
            truncated = isTruncated
            recordDerivedNamespaces(list.map(\.namespace), for: .events, scopedNamespace: scopedNamespace)
        case .items(let kind, let list, let isTruncated):
            items = list
            truncated = isTruncated
            if !Self.isClusterScoped(kind) {
                recordDerivedNamespaces(list.map(\.namespace), for: kind, scopedNamespace: scopedNamespace)
            }
        case .helm(let list, let skipped):
            helm = list
            helmSkipped = skipped
            truncated = false
            recordDerivedNamespaces(list.map(\.namespace), for: .helm, scopedNamespace: scopedNamespace)
        case .gitOps(let result):
            gitOps = result
            truncated = false
            recordDerivedNamespaces(result.items.map(\.namespace), for: .gitOps, scopedNamespace: scopedNamespace)
        case .health(let summary):
            health = summary
            truncated = false
            recordDerivedNamespaces(
                summary.issues.map(\.namespace) + summary.restarts.map(\.namespace),
                for: .health,
                scopedNamespace: ""
            )
        case .incidents(let snapshot):
            incidents = snapshot
            truncated = false
            recordDerivedNamespaces(snapshot.groups.map(\.namespace), for: .incidents, scopedNamespace: scopedNamespace)
        case .certificates(let calendar):
            certificates = calendar
            truncated = false
            recordDerivedNamespaces(calendar.certificates.map(\.namespace), for: .certificates, scopedNamespace: scopedNamespace)
        case .discovery(let result):
            discovery = result
            truncated = false
        case .topology(let graph):
            topology = graph
            truncated = graph.truncated
        }
    }

    private func clearResourceItems() {
        pods = []
        nodes = []
        deployments = []
        services = []
        ingresses = []
        events = []
        items = []
        helm = []
        helmSkipped = 0
        gitOps = nil
        health = nil
        incidents = nil
        certificates = nil
        discovery = nil
        topology = nil
    }

    private var hasSelectedItem: Bool {
        selected != nil
            || selectedNode != nil
            || selectedDeployment != nil
            || selectedService != nil
            || selectedIngress != nil
            || selectedEvent != nil
            || selectedItem != nil
            || selectedHelm != nil
            || selectedGitOps != nil
            || selectedHealthIssue != nil
            || selectedHealthRestart != nil
            || selectedIncident != nil
            || selectedCertificate != nil
            || selectedDiscovery != nil
            || selectedTopologyNode != nil
    }

    private func recordDerivedNamespaces(_ raw: [String], for kind: ResourceKind, scopedNamespace: String) {
        let normalized = Self.normalizeNamespaces(raw)
        if scopedNamespace.isEmpty {
            derivedNamespaces[kind] = Set(normalized)
        } else {
            derivedNamespaces[kind, default: []].formUnion(normalized)
        }
        rebuildNamespaces()
    }

    private enum ResourceRoute {
        case pods
        case nodes
        case deployments
        case services
        case ingresses
        case events
        case helm
        case gitOps
        case health
        case incidents
        case certificates
        case discovery
        case topology
        case catalog(Request.Action)
    }

    private static func isClusterScoped(_ kind: ResourceKind) -> Bool {
        switch kind {
        case .nodes, .namespaceList, .persistentVolumes, .health, .discovery:
            return true
        case .pods, .deployments, .services, .ingresses, .events,
             .replicaSets, .statefulSets, .daemonSets, .jobs, .cronJobs,
             .networkPolicies, .configMaps, .secrets, .persistentVolumeClaims,
             .helm, .gitOps, .incidents, .certificates, .topology:
            return false
        }
    }

    private static func descriptorKey(for kind: ResourceKind) -> String {
        switch kind {
        case .pods: return "pods"
        case .nodes: return "nodes"
        case .deployments: return "deployments"
        case .services: return "services"
        case .ingresses: return "ingresses"
        case .events: return "events"
        case .namespaceList: return "namespaces"
        case .replicaSets: return "replicasets"
        case .statefulSets: return "statefulsets"
        case .daemonSets: return "daemonsets"
        case .jobs: return "jobs"
        case .cronJobs: return "cronjobs"
        case .networkPolicies: return "networkpolicies"
        case .configMaps: return "configmaps"
        case .secrets: return "secrets"
        case .persistentVolumeClaims: return "persistentvolumeclaims"
        case .persistentVolumes: return "persistentvolumes"
        case .helm: return "helm"
        case .gitOps: return "gitOps"
        case .health: return "health"
        case .incidents: return "incidents"
        case .certificates: return "certificates"
        case .discovery: return "discovery"
        case .topology: return "topology"
        }
    }

    private static func route(for kind: ResourceKind) -> ResourceRoute {
        switch kind {
        case .pods: return .pods
        case .nodes: return .nodes
        case .deployments: return .deployments
        case .services: return .services
        case .ingresses: return .ingresses
        case .events: return .events
        case .helm: return .helm
        case .gitOps: return .gitOps
        case .health: return .health
        case .incidents: return .incidents
        case .certificates: return .certificates
        case .discovery: return .discovery
        case .topology: return .topology
        case .namespaceList: return .catalog(.namespaceList)
        case .replicaSets: return .catalog(.replicaSets)
        case .statefulSets: return .catalog(.statefulSets)
        case .daemonSets: return .catalog(.daemonSets)
        case .jobs: return .catalog(.jobs)
        case .cronJobs: return .catalog(.cronJobs)
        case .networkPolicies: return .catalog(.networkPolicies)
        case .configMaps: return .catalog(.configMaps)
        case .secrets: return .catalog(.secrets)
        case .persistentVolumeClaims: return .catalog(.persistentVolumeClaims)
        case .persistentVolumes: return .catalog(.persistentVolumes)
        }
    }

    private static func makeRequest(
        for kind: ResourceKind,
        kubeconfig: Data,
        context: String,
        namespace: String
    ) -> Request {
        let optionalNamespace = namespace.isEmpty ? nil : namespace
        switch route(for: kind) {
        case .pods:
            return Request(action: .pods, kubeconfig: kubeconfig, context: context, namespace: namespace)
        case .nodes:
            return Request(action: .nodes, kubeconfig: kubeconfig, context: context, namespace: nil)
        case .deployments:
            return Request(action: .deployments, kubeconfig: kubeconfig, context: context, namespace: optionalNamespace)
        case .services:
            return Request(action: .services, kubeconfig: kubeconfig, context: context, namespace: optionalNamespace)
        case .ingresses:
            return Request(action: .ingresses, kubeconfig: kubeconfig, context: context, namespace: optionalNamespace)
        case .events:
            return Request(action: .events, kubeconfig: kubeconfig, context: context, namespace: optionalNamespace)
        case .helm:
            return Request(action: .helm, kubeconfig: kubeconfig, context: context, namespace: optionalNamespace)
        case .gitOps:
            return Request(action: .gitOps, kubeconfig: kubeconfig, context: context, namespace: optionalNamespace)
        case .health:
            return Request(action: .health, kubeconfig: kubeconfig, context: context)
        case .incidents:
            return Request(action: .incidents, kubeconfig: kubeconfig, context: context, namespace: optionalNamespace)
        case .certificates:
            return Request(action: .certificates, kubeconfig: kubeconfig, context: context, namespace: namespace)
        case .discovery:
            return Request(action: .discovery, kubeconfig: kubeconfig, context: context)
        case .topology:
            return Request(action: .topology, kubeconfig: kubeconfig, context: context, namespace: namespace)
        case .catalog(let action):
            return Request(
                action: action,
                kubeconfig: kubeconfig,
                context: context,
                namespace: isClusterScoped(kind) ? nil : optionalNamespace
            )
        }
    }

    private static func decodePayload(
        _ response: Response,
        for kind: ResourceKind,
        scopedNamespace: String
    ) throws -> ResourcePayload {
        switch route(for: kind) {
        case .pods:
            guard let list = response.pods else { throw BridgeError.helper }
            return .pods(list, truncated: response.truncated == true)
        case .nodes:
            guard let list = response.nodes else { throw BridgeError.helper }
            return .nodes(list, truncated: response.truncated == true)
        case .deployments:
            guard let list = response.deployments else { throw BridgeError.helper }
            return .deployments(list, truncated: response.truncated == true)
        case .services:
            guard let list = response.services else { throw BridgeError.helper }
            return .services(list, truncated: response.truncated == true)
        case .ingresses:
            guard let list = response.ingresses else { throw BridgeError.helper }
            return .ingresses(list, truncated: response.truncated == true)
        case .events:
            guard let list = response.events else { throw BridgeError.helper }
            return .events(list, truncated: response.truncated == true)
        case .helm:
            guard let list = response.helm else { throw BridgeError.helper }
            return .helm(list, skipped: response.skipped ?? 0)
        case .gitOps:
            guard let result = response.gitOps else { throw BridgeError.helper }
            return .gitOps(result)
        case .health:
            guard let summary = response.health else { throw BridgeError.helper }
            return .health(summary)
        case .incidents:
            guard let snapshot = response.incidents else { throw BridgeError.helper }
            if scopedNamespace.isEmpty {
                guard snapshot.namespace == "*" || snapshot.namespace.isEmpty else { throw BridgeError.helper }
            } else {
                guard snapshot.namespace == scopedNamespace,
                      snapshot.groups.allSatisfy({ $0.namespace == scopedNamespace }) else {
                    throw BridgeError.helper
                }
            }
            return .incidents(snapshot)
        case .certificates:
            guard let calendar = response.certificates,
                  !scopedNamespace.isEmpty,
                  calendar.certificates.allSatisfy({ $0.namespace == scopedNamespace }) else {
                throw BridgeError.helper
            }
            return .certificates(calendar)
        case .discovery:
            guard let result = response.discovery else { throw BridgeError.helper }
            return .discovery(result)
        case .topology:
            guard let graph = response.topology,
                  !scopedNamespace.isEmpty,
                  graph.namespace == scopedNamespace else {
                throw BridgeError.helper
            }
            var nodeIDs = Set<String>()
            for node in graph.nodes {
                guard !node.uid.isEmpty, nodeIDs.insert(node.uid).inserted else {
                    throw BridgeError.helper
                }
            }
            for edge in graph.edges {
                guard nodeIDs.contains(edge.from), nodeIDs.contains(edge.to) else {
                    throw BridgeError.helper
                }
            }
            return .topology(graph)
        case .catalog:
            guard let list = response.items else { throw BridgeError.helper }
            return .items(kind, list, truncated: response.truncated == true)
        }
    }

    private func startNamespaceDiscovery(_ file: Connection, to name: String) {
        namespaceTask?.cancel()
        namespaceRequestID &+= 1
        let token = namespaceRequestID
        namespacesLoading = true
        namespacesLimited = false
        discoveredNamespaces = nil
        namespaceTask = Task { [weak self, transport] in
            let listing = await Self.fetchNamespaces(file, to: name, using: transport)
            guard let self, !Task.isCancelled, self.namespaceRequestID == token else { return }
            self.discoveredNamespaces = listing?.names
            self.namespacesLimited = listing?.limited ?? true
            self.namespacesLoading = false
            self.rebuildNamespaces()
        }
    }

    private static func fetchNamespaces(
        _ file: Connection,
        to name: String,
        using transport: Transport
    ) async -> NamespaceListing? {
        guard let chosen = file.contexts.first(where: { $0.name == name && $0.usable }) else {
            return nil
        }
        do {
            try Task.checkCancellation()
            let result = try await transport(Request(
                action: .namespaces,
                kubeconfig: file.config,
                context: chosen.name
            ))
            guard !Task.isCancelled, let list = result.namespaces else { return nil }
            return NamespaceListing(
                names: normalizeNamespaces(list),
                limited: result.truncated == true
            )
        } catch {
            return nil
        }
    }

    private func rebuildNamespaces() {
        let fallback = derivedNamespaces.values.reduce(into: Set<String>()) { $0.formUnion($1) }
        var values: Set<String>
        if let discovered = discoveredNamespaces {
            values = Set(discovered)
            if namespacesLimited {
                values.formUnion(fallback)
            }
        } else {
            values = fallback
        }
        if !namespace.isEmpty {
            values.insert(namespace)
        }
        namespaces = values.sorted()
    }

    private static func normalizeNamespaces(_ values: [String]) -> [String] {
        var seen = Set<String>()
        for value in values {
            let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty { seen.insert(trimmed) }
        }
        return seen.sorted()
    }
}
