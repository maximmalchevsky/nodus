import Foundation

struct Pod: Identifiable, Decodable, Hashable, Sendable {
    let uid, name, namespace, node, ip, status: String
    let ready, total, restarts: Int
    let createdAt: Int64
    let containers: [String]
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, namespace, node, ip, status] + containers
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct NodeInfo: Identifiable, Decodable, Hashable, Sendable {
    let uid, name, status, internalIP, kubeletVersion, osImage, architecture, cpu, memory: String
    let roles: [String]
    let unschedulable: Bool
    let createdAt: Int64
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, status, internalIP, kubeletVersion, osImage, architecture, cpu, memory] + roles
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct DeploymentInfo: Identifiable, Decodable, Hashable, Sendable {
    let uid, name, namespace, status: String
    let images: [String]
    let desired, ready, updated, available: Int
    let paused: Bool
    let createdAt: Int64
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, namespace, status] + images
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct ServiceInfo: Identifiable, Decodable, Hashable, Sendable {
    let uid, name, namespace, type, clusterIP, externalName: String
    let externalIPs, ports, selector: [String]
    let createdAt: Int64
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, namespace, type, clusterIP, externalName] + externalIPs + ports + selector
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct IngressInfo: Identifiable, Decodable, Hashable, Sendable {
    let uid, name, namespace, ingressClass: String
    let hosts, addresses, routes, tlsHosts: [String]
    let createdAt: Int64
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, namespace, ingressClass] + hosts + addresses + routes + tlsHosts
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct EventInfo: Identifiable, Decodable, Hashable, Sendable {
    let uid, name, namespace, type, reason, object, message, source: String
    let count: Int
    let lastSeen, firstSeen, createdAt: Int64
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, namespace, type, reason, object, message, source]
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct CatalogItem: Identifiable, Decodable, Hashable, Sendable {
    let uid, name, namespace: String
    let createdAt: Int64
    let fields: [String: String]
    let lists: [String: [String]]
    var id: String { uid.isEmpty ? "\(namespace)/\(name)" : uid }

    func matches(_ query: String) -> Bool {
        let searchable = [name, namespace] + Array(fields.values) + lists.values.flatMap { $0 }
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            searchable.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct HelmRelease: Identifiable, Decodable, Hashable, Sendable {
    let uid, namespace, name, resourceVersion, chart, chartVersion, appVersion, updated, status: String
    let revision: Int
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, namespace, chart, chartVersion, appVersion, status, "r\(revision)", String(revision)]
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct GitOpsCondition: Decodable, Hashable, Sendable {
    let type, status, reason, updated: String
}

struct GitOpsItem: Identifiable, Decodable, Hashable, Sendable {
    let uid, resourceVersion, kind, provider, namespace, name: String
    let sync, health, ready, revision, source, path, destination, project, updated: String
    let suspended, stale: Bool
    let conditions: [GitOpsCondition]
    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [
            name, namespace, kind, provider, sync, health, ready,
            revision, source, path, destination, project
        ] + conditions.flatMap { [$0.type, $0.status, $0.reason] }
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct GitOpsIssue: Decodable, Hashable, Sendable {
    let kind, code: String
}

struct GitOpsResult: Decodable, Hashable, Sendable {
    let items: [GitOpsItem]
    let installed: [String]
    let issues: [GitOpsIssue]
}

struct KubeContext: Decodable, Identifiable, Hashable, Sendable {
    let name, server: String
    let supported, insecureTLS: Bool
    var id: String { name }
    var usable: Bool { supported && !insecureTLS && server.lowercased().hasPrefix("https://") }
}

struct PodDiagnostics: Equatable, Decodable, Hashable, Sendable {
    let reason: String
    let containers: [PodContainerDiagnostic]
    let conditions: [PodConditionDiagnostic]
}

struct PodContainerDiagnostic: Identifiable, Equatable, Decodable, Hashable, Sendable {
    let name: String
    let isInit: Bool
    let ready: Bool?
    let restarts: Int?
    let state: String
    let reason: String
    let exitCode: Int?
    let lastReason: String
    let lastExitCode: Int?
    let lastFinishedAt: Int64?
    var id: String { "\(isInit ? "init" : "app"):\(name)" }
}

struct PodConditionDiagnostic: Identifiable, Equatable, Decodable, Hashable, Sendable {
    let type: String
    let status: String
    let reason: String
    var id: String { type }
}

struct Request: Encodable, Sendable {
    enum Action: String, Encodable {
        case contexts, pods, nodes, deployments, services, ingresses, events
        case namespaceList, replicaSets, statefulSets, daemonSets, jobs, cronJobs
        case networkPolicies, configMaps, secrets, persistentVolumeClaims, persistentVolumes
        case resourceYAML, resourceEvents, podDiagnostics, metrics
        case helm, helmHistory, gitOps
        case health, incidents, certificates
        case discovery, customResources, customSchema
        case topology
        case namespaces, logs, previousLogs
    }
    let action: Action
    let kubeconfig: Data
    var context: String?
    var resource: String?
    var namespace: String?
    var name: String?
    var uid: String?
    var container: String?
}

struct Response: Decodable, Sendable {
    var contexts: [KubeContext]?
    var currentContext: String?
    var pods: [Pod]?
    var nodes: [NodeInfo]?
    var deployments: [DeploymentInfo]?
    var services: [ServiceInfo]?
    var ingresses: [IngressInfo]?
    var events: [EventInfo]?
    var items: [CatalogItem]?
    var helm: [HelmRelease]?
    var skipped: Int?
    var gitOps: GitOpsResult?
    var health: HealthSummary?
    var incidents: IncidentSnapshot?
    var certificates: CertificateCalendar?
    var metrics: ResourceMetrics?
    var discovery: DiscoveryResult?
    var customResources: CustomResourcesResult?
    var customSchema: CustomSchema?
    var topology: TopologyGraph?
    var namespaces: [String]?
    var diagnostics: PodDiagnostics?
    var yaml: String?
    var redacted: Bool?
    var logs: String?
    var truncated: Bool?
    var error: String?
}

enum BridgeError: String, Error {
    case invalidConfig, unsupported, forbidden, unauthorized, unreachable, changed, notFound
    case tlsExpired, tlsHostname, tlsUntrusted, tlsFailure
    case dns, refused, noRoute, network
    case timeout, invalidRequest, tooLarge, previousLogsMissing, helper, file

    var isTransientNetwork: Bool {
        switch self {
        case .network, .noRoute, .dns, .refused, .timeout, .unreachable:
            return true
        case .invalidConfig, .unsupported, .forbidden, .unauthorized, .changed, .notFound,
             .tlsExpired, .tlsHostname, .tlsUntrusted, .tlsFailure,
             .invalidRequest, .tooLarge, .previousLogsMissing, .helper, .file:
            return false
        }
    }
}

struct Bridge: Sendable {
    let executable: URL

    init(executable: URL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/nodus-mac-helper")) {
        self.executable = executable
    }

    static func readConfig(_ url: URL) throws -> Data {
        guard url.isFileURL,
              try url.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile == true else {
            throw BridgeError.file
        }
        let limit = 2 * 1024 * 1024
        let file = try FileHandle(forReadingFrom: url)
        defer { try? file.close() }
        guard let data = try file.read(upToCount: limit + 1), !data.isEmpty, data.count <= limit else {
            throw BridgeError.invalidConfig
        }
        return data
    }

    // One bounded operation per child. Neither credentials nor Pod data travel in argv.
    func send(_ request: Request) async throws -> Response {
        let process = Process()
        process.executableURL = executable
        let job = Task.detached(priority: .userInitiated) {
            let input = Pipe(), output = Pipe()
            process.standardInput = input
            process.standardOutput = output
            process.standardError = FileHandle.nullDevice
            let writer = input.fileHandleForWriting
            let reader = output.fileHandleForReading
            // A cancellation can close the child's end mid-write. Report EPIPE
            // to this request instead of delivering SIGPIPE to the app.
            guard fcntl(writer.fileDescriptor, F_SETNOSIGPIPE, 1) != -1 else { throw BridgeError.helper }
            let encoder = JSONEncoder()
            encoder.outputFormatting = .withoutEscapingSlashes
            let data = try encoder.encode(request)
            try Task.checkCancellation()
            do {
                try process.run()
                defer {
                    if process.isRunning {
                        process.terminate()
                        process.waitUntilExit()
                    }
                }
                try Task.checkCancellation()
                try writer.write(contentsOf: data)
                try writer.close()
                guard let bytes = try reader.readToEnd() else { throw BridgeError.helper }
                process.waitUntilExit()
                guard process.terminationStatus == 0 else { throw BridgeError.helper }
                return try JSONDecoder().decode(Response.self, from: bytes)
            } catch is CancellationError {
                throw CancellationError()
            } catch let error as BridgeError {
                throw error
            } catch {
                throw BridgeError.helper
            }
        }
        return try await withTaskCancellationHandler {
            let response: Response
            do {
                response = try await job.value
            } catch {
                try Task.checkCancellation()
                throw error
            }
            try Task.checkCancellation()
            if let code = response.error { throw BridgeError(rawValue: code) ?? .helper }
            return response
        } onCancel: {
            job.cancel()
            if process.isRunning { process.terminate() }
        }
    }
}
