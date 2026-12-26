import AppKit
import SwiftUI

enum ResourceGroup: String, CaseIterable, Identifiable, Sendable {
    case cluster
    case monitoring
    case workloads
    case delivery
    case network
    case configuration
    case storage

    var id: String { rawValue }

    var title: String {
        switch self {
        case .cluster: return localized("groupCluster")
        case .monitoring: return localized("groupMonitoring")
        case .workloads: return localized("groupWorkloads")
        case .delivery: return localized("groupDelivery")
        case .network: return localized("groupNetwork")
        case .configuration: return localized("groupConfiguration")
        case .storage: return localized("groupStorage")
        }
    }

    var kinds: [ResourceKind] {
        switch self {
        case .cluster: return [.nodes, .namespaceList, .events, .discovery, .topology]
        case .monitoring: return [.health, .incidents, .certificates]
        case .workloads: return [.pods, .deployments, .replicaSets, .statefulSets, .daemonSets, .jobs, .cronJobs]
        case .delivery: return [.helm, .gitOps]
        case .network: return [.services, .ingresses, .networkPolicies]
        case .configuration: return [.configMaps, .secrets]
        case .storage: return [.persistentVolumeClaims, .persistentVolumes]
        }
    }
}

extension ResourceKind {
    var title: String {
        switch self {
        case .pods: return localized("pods")
        case .deployments: return localized("deployments")
        case .health: return localized("monitoringHealth")
        case .incidents: return localized("monitoringIncidents")
        case .certificates: return localized("monitoringCertificates")
        case .helm: return "Helm"
        case .gitOps: return "GitOps"
        case .services: return localized("services")
        case .ingresses: return localized("ingresses")
        case .events: return localized("events")
        case .discovery: return localized("apiCatalog")
        case .topology: return localized("topology")
        case .nodes: return localized("nodes")
        case .namespaceList: return "Namespaces"
        case .replicaSets: return "ReplicaSets"
        case .statefulSets: return "StatefulSets"
        case .daemonSets: return "DaemonSets"
        case .jobs: return "Jobs"
        case .cronJobs: return "CronJobs"
        case .networkPolicies: return "NetworkPolicies"
        case .configMaps: return "ConfigMaps"
        case .secrets: return "Secrets"
        case .persistentVolumeClaims: return "PersistentVolumeClaims"
        case .persistentVolumes: return "PersistentVolumes"
        }
    }

    var singularName: String {
        switch self {
        case .pods: return "Pod"
        case .deployments: return "Deployment"
        case .health: return "Health"
        case .incidents: return "Incident"
        case .certificates: return "Certificate"
        case .helm: return "Helm"
        case .gitOps: return "GitOps"
        case .services: return "Service"
        case .ingresses: return "Ingress"
        case .events: return "Event"
        case .discovery: return "API Resource"
        case .topology: return "Topology"
        case .nodes: return "Node"
        case .namespaceList: return "Namespace"
        case .replicaSets: return "ReplicaSet"
        case .statefulSets: return "StatefulSet"
        case .daemonSets: return "DaemonSet"
        case .jobs: return "Job"
        case .cronJobs: return "CronJob"
        case .networkPolicies: return "NetworkPolicy"
        case .configMaps: return "ConfigMap"
        case .secrets: return "Secret"
        case .persistentVolumeClaims: return "PersistentVolumeClaim"
        case .persistentVolumes: return "PersistentVolume"
        }
    }

    var copyNameTitle: String {
        String(format: localized("copyKindName"), singularName)
    }

    var systemImage: String {
        switch self {
        case .pods: return "shippingbox"
        case .deployments: return "square.3.layers.3d"
        case .health: return "heart.text.square"
        case .incidents: return "exclamationmark.triangle"
        case .certificates: return "lock.shield"
        case .helm: return "archivebox"
        case .gitOps: return "arrow.triangle.branch"
        case .services: return "network"
        case .ingresses: return "globe"
        case .events: return "list.bullet.rectangle"
        case .discovery: return "books.vertical"
        case .topology: return "point.3.connected.trianglepath.dotted"
        case .nodes: return "cpu"
        case .namespaceList: return "square.stack.3d.up"
        case .replicaSets: return "square.on.square"
        case .statefulSets: return "cylinder.split.1x2"
        case .daemonSets: return "square.grid.2x2"
        case .jobs: return "checkmark.circle"
        case .cronJobs: return "clock"
        case .networkPolicies: return "shield"
        case .configMaps: return "doc.text"
        case .secrets: return "key"
        case .persistentVolumeClaims: return "externaldrive.badge.plus"
        case .persistentVolumes: return "externaldrive"
        }
    }

    var searchPrompt: String {
        switch self {
        case .health: return localized("findHealth")
        case .incidents: return localized("findIncidents")
        case .certificates: return localized("findCertificates")
        case .discovery: return localized("findDiscovery")
        case .topology: return localized("findTopology")
        case .helm: return localized("findHelm")
        case .gitOps: return localized("findGitOps")
        default: return isNamespaced ? localized("find") : localized("findNodes")
        }
    }

    var emptyTitle: String {
        switch self {
        case .pods: return localized("empty")
        case .deployments: return localized("emptyDeployments")
        case .health: return localized("healthNoIssues")
        case .incidents: return localized("emptyIncidents")
        case .certificates: return localized("emptyCertificates")
        case .helm: return localized("emptyHelm")
        case .gitOps: return localized("emptyGitOps")
        case .services: return localized("emptyServices")
        case .ingresses: return localized("emptyIngresses")
        case .events: return localized("emptyEvents")
        case .discovery: return localized("emptyDiscovery")
        case .topology: return localized("emptyTopology")
        case .nodes: return localized("emptyNodes")
        default: return String(format: localized("emptyKind"), title)
        }
    }

    var loadFailedTitle: String {
        switch self {
        case .pods: return localized("loadFailed")
        case .deployments: return localized("loadFailedDeployments")
        case .health: return localized("loadFailedHealth")
        case .incidents: return localized("loadFailedIncidents")
        case .certificates: return localized("loadFailedCertificates")
        case .helm: return localized("loadFailedHelm")
        case .gitOps: return localized("loadFailedGitOps")
        case .services: return localized("loadFailedServices")
        case .ingresses: return localized("loadFailedIngresses")
        case .events: return localized("loadFailedEvents")
        case .discovery: return localized("loadFailedDiscovery")
        case .topology: return localized("loadFailedTopology")
        case .nodes: return localized("loadFailedNodes")
        default: return String(format: localized("loadFailedKind"), title)
        }
    }

    var isNamespaced: Bool {
        self != .nodes && self != .namespaceList && self != .persistentVolumes && self != .health && self != .discovery
    }
}

// MARK: - Nodes Table & Inspector

struct NodesTable: View {
    let nodes: [NodeInfo]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [KeyPathComparator(\NodeInfo.name)]

    private var sortedNodes: [NodeInfo] {
        nodes.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedNodes, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { node in
                Text(node.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(node.name)
            }
            .width(min: 140, ideal: 210)

            TableColumn(localized("status"), value: \.status) { node in
                HStack(spacing: 6) {
                    ResourceStatusLabel(status: node.status)
                    if node.unschedulable {
                        Image(systemName: "pause.circle")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .help(localized("unschedulable"))
                            .accessibilityLabel(localized("unschedulable"))
                    }
                }
            }
            .width(min: 92, ideal: 112)

            TableColumn(localized("roles"), value: \.rolesSummary) { node in
                let text = node.rolesSummary
                Text(text.isEmpty ? "—" : text)
                    .font(.system(size: 12.5))
                    .foregroundStyle(text.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .help(text)
            }
            .width(min: 80, ideal: 110)

            TableColumn(localized("version"), value: \.kubeletVersion) { node in
                monospacedCell(node.kubeletVersion)
            }
            .width(min: 82, ideal: 100)

            TableColumn(localized("age"), value: \.createdAt) { node in
                ageCell(createdAt: node.createdAt)
            }
            .width(min: 52, ideal: 64)

            TableColumn("IP", value: \.internalIP) { node in
                monospacedCell(node.internalIP)
            }
            .width(min: 96, ideal: 120)

            TableColumn(localized("cpu"), value: \.cpu) { node in
                monospacedCell(node.cpu, alignment: .trailing)
            }
            .width(min: 50, ideal: 64)

            TableColumn(localized("memory"), value: \.memory) { node in
                monospacedCell(node.memory, alignment: .trailing)
            }
            .width(min: 72, ideal: 88)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: nodes,
            name: \.name,
            copyTitle: localized("copyNodeName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct NodeInspector: View {
    let node: NodeInfo

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            InspectorHeader(
                name: node.name,
                status: node.status,
                subtitle: node.unschedulable ? localized("unschedulable") : nil,
                copyTitle: localized("copyNodeName")
            )
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("roles"), node.rolesSummary)
                    InspectorFieldRow(
                        localized("scheduling"),
                        node.unschedulable ? localized("unschedulable") : localized("schedulable")
                    )
                    InspectorFieldRow(localized("internalIP"), node.internalIP)
                    InspectorFieldRow(localized("kubeletVersion"), node.kubeletVersion)
                    InspectorFieldRow(localized("osImage"), node.osImage)
                    InspectorFieldRow(localized("architecture"), node.architecture)
                    InspectorFieldRow(localized("cpu"), node.cpu)
                    InspectorFieldRow(localized("memory"), node.memory)
                    if node.createdAt > 0 {
                        InspectorFieldRow(
                            localized("created"),
                            Date(timeIntervalSince1970: TimeInterval(node.createdAt)).formatted()
                        )
                    }
                    InspectorFieldRow("UID", node.uid)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

// MARK: - Deployments Table & Inspector

struct DeploymentsTable: View {
    let deployments: [DeploymentInfo]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [KeyPathComparator(\DeploymentInfo.name)]

    private var sortedDeployments: [DeploymentInfo] {
        deployments.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedDeployments, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { deployment in
                Text(deployment.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(deployment.name)
            }
            .width(min: 140, ideal: 210)

            TableColumn(localized("status"), value: \.status) { deployment in
                ResourceStatusLabel(status: deployment.status)
            }
            .width(min: 96, ideal: 116)

            TableColumn(localized("ready"), value: \.ready) { deployment in
                let isFullyReady = deployment.desired > 0 && deployment.ready >= deployment.desired
                Text("\(deployment.ready)/\(deployment.desired)")
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(isFullyReady ? .primary : .secondary)
                    .frame(maxWidth: .infinity, alignment: .trailing)
            }
            .width(min: 60, ideal: 72)

            TableColumn(localized("updated"), value: \.updated) { deployment in
                monospacedCell(String(deployment.updated), alignment: .trailing)
            }
            .width(min: 62, ideal: 76)

            TableColumn(localized("available"), value: \.available) { deployment in
                monospacedCell(String(deployment.available), alignment: .trailing)
            }
            .width(min: 64, ideal: 78)

            TableColumn(localized("age"), value: \.createdAt) { deployment in
                ageCell(createdAt: deployment.createdAt)
            }
            .width(min: 52, ideal: 64)

            TableColumn("Namespace", value: \.namespace) { deployment in
                Text(deployment.namespace.isEmpty ? "—" : deployment.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(deployment.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(deployment.namespace)
            }
            .width(min: 84, ideal: 124)

            TableColumn(localized("images"), value: \.imagesSummary) { deployment in
                monospacedCell(deployment.imagesSummary)
            }
            .width(min: 140, ideal: 220)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: deployments,
            name: \.name,
            copyTitle: localized("copyDeploymentName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct DeploymentInspector: View {
    let deployment: DeploymentInfo

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            InspectorHeader(
                name: deployment.name,
                status: deployment.status,
                subtitle: deployment.namespace.isEmpty ? nil : deployment.namespace,
                copyTitle: localized("copyDeploymentName")
            )
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("ready"), "\(deployment.ready)/\(deployment.desired)")
                    InspectorFieldRow(localized("desired"), String(deployment.desired))
                    InspectorFieldRow(localized("updated"), String(deployment.updated))
                    InspectorFieldRow(localized("available"), String(deployment.available))
                    InspectorFieldRow(
                        localized("paused"),
                        deployment.paused ? localized("yes") : localized("no")
                    )
                    if deployment.createdAt > 0 {
                        InspectorFieldRow(
                            localized("created"),
                            Date(timeIntervalSince1970: TimeInterval(deployment.createdAt)).formatted()
                        )
                    }
                    InspectorFieldRow("UID", deployment.uid)

                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("images"),
                        items: deployment.images,
                        copyTitle: localized("copyImage")
                    )
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

// MARK: - Shared Lightweight Components

extension View {
    func resourceTableInteractions<Item: Identifiable>(
        items: [Item],
        name: KeyPath<Item, String>,
        copyTitle: String,
        selection: Binding<String?>,
        onInspect: @escaping () -> Void
    ) -> some View where Item.ID == String {
        contextMenu(forSelectionType: String.self) { ids in
            if let id = ids.first, let item = items.first(where: { $0.id == id }) {
                Button(copyTitle) { copyToPasteboard(item[keyPath: name]) }
                Divider()
                Button(localized("inspector")) {
                    selection.wrappedValue = id
                    onInspect()
                }
            }
        } primaryAction: { ids in
            if let id = ids.first {
                selection.wrappedValue = id
                onInspect()
            }
        }
        .onCopyCommand {
            guard let id = selection.wrappedValue,
                  let item = items.first(where: { $0.id == id }) else {
                return []
            }
            return [NSItemProvider(object: item[keyPath: name] as NSString)]
        }
        .onKeyPress(.return) {
            guard selection.wrappedValue != nil else { return .ignored }
            onInspect()
            return .handled
        }
    }
}

struct InspectorHeader: View {
    let name: String
    let status: String
    let subtitle: String?
    let copyTitle: String
    var statusColor: Color? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(alignment: .top) {
                Text(name)
                    .font(.headline)
                    .textSelection(.enabled)
                    .lineLimit(3)
                    .truncationMode(.middle)
                    .help(name)
                Spacer(minLength: 4)
                ResourceCopyButton(value: name, title: copyTitle)
            }
            HStack(spacing: 6) {
                Circle()
                    .fill(statusColor ?? resourceStatusColor(status))
                    .frame(width: 8, height: 8)
                    .accessibilityHidden(true)
                Text(status.isEmpty ? "—" : status)
                if let subtitle, !subtitle.isEmpty {
                    Text("·").accessibilityHidden(true)
                    Text(subtitle)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .textSelection(.enabled)
                }
            }
            .font(.callout)
            .foregroundStyle(.secondary)
        }
    }
}

struct InspectorFieldRow: View {
    let title: String
    let value: String

    init(_ title: String, _ value: String) {
        self.title = title
        self.value = value
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            Text(title)
                .foregroundStyle(.secondary)
                .fixedSize()
            Spacer(minLength: 0)
            Text(value.isEmpty ? "—" : value)
                .font(.system(.callout, design: .monospaced))
                .textSelection(.enabled)
                .multilineTextAlignment(.trailing)
                .fixedSize(horizontal: false, vertical: true)
        }
    }
}

struct InspectorListSection: View {
    let title: String
    let items: [String]
    let copyTitle: String

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title).fontWeight(.semibold)
            if items.isEmpty {
                Text("—")
                    .font(.system(.callout, design: .monospaced))
                    .foregroundStyle(.secondary)
            } else {
                ForEach(Array(items.enumerated()), id: \.offset) { _, value in
                    HStack(alignment: .top, spacing: 8) {
                        Text(value)
                            .font(.system(.callout, design: .monospaced))
                            .textSelection(.enabled)
                            .fixedSize(horizontal: false, vertical: true)
                        Spacer(minLength: 4)
                        ResourceCopyButton(value: value, title: copyTitle)
                    }
                }
            }
        }
    }
}

struct ResourceStatusLabel: View {
    let status: String
    var colorOverride: Color? = nil

    var body: some View {
        let display = status.isEmpty ? "—" : status
        HStack(spacing: 6) {
            Circle()
                .fill(colorOverride ?? resourceStatusColor(status))
                .frame(width: 8, height: 8)
                .accessibilityHidden(true)
            Text(display)
                .font(.system(size: 13))
                .lineLimit(1)
                .truncationMode(.tail)
                .help(display)
        }
    }
}

struct ResourceCopyButton: View {
    let value: String
    let title: String

    var body: some View {
        Button {
            copyToPasteboard(value)
        } label: {
            Label(title, systemImage: "doc.on.doc")
        }
        .labelStyle(.iconOnly)
        .buttonStyle(.borderless)
        .help(title)
    }
}

func monospacedCell(_ value: String, alignment: Alignment = .leading) -> some View {
    Text(value.isEmpty ? "—" : value)
        .font(.system(size: 12, design: .monospaced))
        .foregroundStyle(value.isEmpty ? .tertiary : .secondary)
        .lineLimit(1)
        .truncationMode(.middle)
        .help(value)
        .frame(maxWidth: .infinity, alignment: alignment)
}

func ageCell(createdAt: Int64) -> some View {
    let text = formatCompactAge(createdAt: createdAt)
    return Text(text)
        .font(.system(size: 12, design: .monospaced))
        .foregroundStyle(createdAt <= 0 ? .tertiary : .secondary)
        .lineLimit(1)
        .help(createdAt <= 0 ? "" : Date(timeIntervalSince1970: TimeInterval(createdAt)).formatted())
        .frame(maxWidth: .infinity, alignment: .trailing)
}

func formatCompactAge(createdAt: Int64) -> String {
    guard createdAt > 0 else { return "—" }
    let elapsed = max(0, Int64(Date().timeIntervalSince1970) - createdAt)
    let minute: Int64 = 60
    let hour: Int64 = 3_600
    let day: Int64 = 86_400
    let year: Int64 = 365 * day

    if elapsed < minute {
        return String(format: localized("ageSeconds"), elapsed)
    } else if elapsed < hour {
        return String(format: localized("ageMinutes"), elapsed / minute)
    } else if elapsed < day {
        return String(format: localized("ageHours"), elapsed / hour)
    } else if elapsed < year {
        return String(format: localized("ageDays"), elapsed / day)
    } else {
        return String(format: localized("ageYears"), elapsed / year)
    }
}

func resourceStatusColor(_ rawStatus: String) -> Color {
    let normalized = rawStatus.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    switch normalized {
    case "ready", "available":
        return Color(nsColor: .systemGreen)
    case "progressing", "warning":
        return Color(nsColor: .systemOrange)
    case "notready", "degraded":
        return Color(nsColor: .systemRed)
    case "normal", "paused", "scaledtozero", "unknown", "":
        return Color(nsColor: .systemGray)
    default:
        return Color(nsColor: PodStatusTone.classify(rawStatus).color)
    }
}

func copyToPasteboard(_ value: String) {
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(value, forType: .string)
}

private extension NodeInfo {
    var rolesSummary: String {
        roles.joined(separator: ", ")
    }
}

private extension DeploymentInfo {
    var imagesSummary: String {
        images.joined(separator: ", ")
    }
}
