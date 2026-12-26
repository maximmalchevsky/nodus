import AppKit
import Foundation
import SwiftUI

// MARK: - Topology Helpers & Indexed Graph

private let topologyInitialFanOutLimit = 20
private let topologyExpandedFanOutLimit = 200

private func topologyKindName(for resource: String) -> String {
    switch resource {
    case "ingresses": return "Ingress"
    case "services": return "Service"
    case "deployments": return "Deployment"
    case "replicasets": return "ReplicaSet"
    case "pods": return "Pod"
    default: return resource
    }
}

private func topologyKindRank(for resource: String) -> Int {
    switch resource {
    case "ingresses": return 0
    case "services": return 1
    case "deployments": return 2
    case "replicasets": return 3
    case "pods": return 4
    default: return 5
    }
}

private func topologyKindSymbol(for resource: String) -> String {
    switch resource {
    case "ingresses": return "globe"
    case "services": return "network"
    case "deployments": return "square.3.layers.3d"
    case "replicasets": return "square.on.square"
    case "pods": return "shippingbox"
    default: return "circle"
    }
}

private func topologySourceDisplayName(_ key: String) -> String {
    switch key {
    case "ingresses": return "Ingresses"
    case "services": return "Services"
    case "endpointslices": return "EndpointSlices"
    case "deployments": return "Deployments"
    case "replicasets": return "ReplicaSets"
    case "pods": return "Pods"
    default: return key
    }
}

private func topologyRelationLabel(_ relation: String) -> String {
    switch relation {
    case "owner": return localized("topologyRelOwner")
    case "backend": return localized("topologyRelBackend")
    case "endpoint": return localized("topologyRelEndpoint")
    default: return relation
    }
}

private func topologyReadinessLabel(_ readiness: String) -> String {
    switch readiness {
    case "ready": return localized("topologyReadinessReady")
    case "notReady": return localized("topologyReadinessNotReady")
    default: return localized("topologyReadinessUnknown")
    }
}

private func topologyReadinessColor(_ readiness: String) -> Color {
    switch readiness {
    case "ready": return Color(nsColor: .systemGreen)
    case "notReady": return Color(nsColor: .systemRed)
    default: return Color(nsColor: .systemOrange)
    }
}

private struct TopologyLink: Identifiable, Hashable {
    let edge: TopologyEdge
    let neighbor: TopologyNode
    var id: String { "\(edge.from)|\(edge.to)|\(edge.relation)" }
}

private struct TopologyTwoHopEntry: Identifiable, Hashable {
    let via: TopologyLink
    let secondary: [TopologyLink]
    let totalSecondaryCount: Int
    var id: String { via.id }
}

private struct TopologyIndex {
    let nodesByUID: [String: TopologyNode]
    let outgoing: [String: [TopologyEdge]]
    let incoming: [String: [TopologyEdge]]
    let countsByResource: [String: Int]
    let sourceIssues: [MonitoringSourceIssue]
    let truncated: Bool

    var isIncomplete: Bool {
        truncated || !sourceIssues.isEmpty
    }

    init(graph: TopologyGraph) {
        var nodesMap: [String: TopologyNode] = [:]
        nodesMap.reserveCapacity(graph.nodes.count)
        var counts: [String: Int] = [:]
        for node in graph.nodes {
            nodesMap[node.uid] = node
            counts[node.resource, default: 0] += 1
        }

        var outMap: [String: [TopologyEdge]] = [:]
        var inMap: [String: [TopologyEdge]] = [:]
        for edge in graph.edges {
            if nodesMap[edge.from] != nil && nodesMap[edge.to] != nil {
                outMap[edge.from, default: []].append(edge)
                inMap[edge.to, default: []].append(edge)
            }
        }

        self.nodesByUID = nodesMap
        self.outgoing = outMap
        self.incoming = inMap
        self.countsByResource = counts
        self.sourceIssues = monitoringSourceIssues(from: graph.sources)
        self.truncated = graph.truncated
    }

    func incomingLinks(for uid: String) -> [TopologyLink] {
        guard let edges = incoming[uid] else { return [] }
        return edges.compactMap { edge in
            guard let node = nodesByUID[edge.from] else { return nil }
            return TopologyLink(edge: edge, neighbor: node)
        }
    }

    func outgoingLinks(for uid: String) -> [TopologyLink] {
        guard let edges = outgoing[uid] else { return [] }
        return edges.compactMap { edge in
            guard let node = nodesByUID[edge.to] else { return nil }
            return TopologyLink(edge: edge, neighbor: node)
        }
    }

    func incomingCount(for uid: String) -> Int {
        incoming[uid]?.count ?? 0
    }

    func outgoingCount(for uid: String) -> Int {
        outgoing[uid]?.count ?? 0
    }

    func twoHopUpstream(from uid: String, maxFirstHop: Int, maxSecondHop: Int) -> ([TopologyTwoHopEntry], Int) {
        let firstHop = incomingLinks(for: uid)
        let cappedFirst = Array(firstHop.prefix(maxFirstHop))
        let entries = cappedFirst.map { link in
            let second = incomingLinks(for: link.neighbor.uid)
                .filter { $0.neighbor.uid != uid }
            return TopologyTwoHopEntry(
                via: link,
                secondary: Array(second.prefix(maxSecondHop)),
                totalSecondaryCount: second.count
            )
        }
        return (entries, firstHop.count)
    }

    func twoHopDownstream(from uid: String, maxFirstHop: Int, maxSecondHop: Int) -> ([TopologyTwoHopEntry], Int) {
        let firstHop = outgoingLinks(for: uid)
        let cappedFirst = Array(firstHop.prefix(maxFirstHop))
        let entries = cappedFirst.map { link in
            let second = outgoingLinks(for: link.neighbor.uid)
                .filter { $0.neighbor.uid != uid }
            return TopologyTwoHopEntry(
                via: link,
                secondary: Array(second.prefix(maxSecondHop)),
                totalSecondaryCount: second.count
            )
        }
        return (entries, firstHop.count)
    }
}

private struct TopologyTableRow: Identifiable, Hashable {
    let id: String
    let uid: String
    let name: String
    let resource: String
    let kindName: String
    let kindRank: Int
    let inCount: Int
    let outCount: Int
}

// MARK: - Topology Content View

struct TopologyContentView: View {
    @Bindable var session: Session

    var body: some View {
        if session.namespace.isEmpty {
            namespaceRequiredPrompt
        } else {
            let graph = session.topology
            let index = graph.map { TopologyIndex(graph: $0) }
            VStack(spacing: 0) {
                if let index {
                    TopologySummaryBar(
                        countsByResource: index.countsByResource,
                        edgeCount: graph?.edges.count ?? 0,
                        incomplete: index.isIncomplete
                    )
                    Divider()

                    if index.isIncomplete {
                        TopologyLimitationsBanner(
                            sourceIssues: index.sourceIssues,
                            truncated: index.truncated
                        )
                        Divider()
                    }
                }

                topologyBody(graph: graph, index: index)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
    }

    private var namespaceRequiredPrompt: some View {
        ContentUnavailableView {
            Label(localized("topologyChooseNamespaceTitle"), systemImage: "point.3.connected.trianglepath.dotted")
        } description: {
            Text(localized("topologyChooseNamespaceHint"))
        } actions: {
            NamespacePicker(
                selection: Binding(
                    get: { session.namespace },
                    set: { session.selectNamespace($0) }
                ),
                namespaces: session.namespaces,
                loading: session.namespacesLoading,
                limited: session.namespacesLimited,
                arrowEdge: .bottom
            ) {
                Label(localized("chooseNS"), systemImage: "square.stack.3d.up")
            }
            .buttonStyle(.borderedProminent)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    @ViewBuilder
    private func topologyBody(graph: TopologyGraph?, index: TopologyIndex?) -> some View {
        if graph == nil && session.loading {
            ProgressView()
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if session.filteredTopologyNodes.isEmpty {
            if !session.search.isEmpty {
                ContentUnavailableView.search(text: session.search)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                let incomplete = index?.isIncomplete == true
                ContentUnavailableView {
                    Label(
                        localized(incomplete ? "emptyTopologyPartial" : "emptyTopology"),
                        systemImage: incomplete ? "exclamationmark.triangle" : "point.3.connected.trianglepath.dotted"
                    )
                } description: {
                    Text(
                        incomplete
                            ? localized("emptyTopologyPartialHint")
                            : String(format: localized("emptyTopologyInNamespace"), session.namespace)
                    )
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else if let index {
            TopologyIndexTable(
                nodes: session.filteredTopologyNodes,
                index: index,
                selection: $session.selection
            ) {
                session.inspector = true
            }
        }
    }
}

private struct TopologySummaryBar: View {
    let countsByResource: [String: Int]
    let edgeCount: Int
    let incomplete: Bool

    private static let orderedKinds = ["ingresses", "services", "deployments", "replicasets", "pods"]

    var body: some View {
        HStack(spacing: 10) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 10) {
                    ForEach(Self.orderedKinds, id: \.self) { resource in
                        let count = countsByResource[resource] ?? 0
                        if count > 0 {
                            HStack(spacing: 4) {
                                Image(systemName: topologyKindSymbol(for: resource))
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                                    .accessibilityHidden(true)
                                Text("\(topologyKindName(for: resource)) \(count)")
                                    .font(.caption)
                                    .monospacedDigit()
                                    .foregroundStyle(.secondary)
                            }
                        }
                    }
                }
            }
            Spacer(minLength: 8)
            Text(String(format: localized("topologyEdgeCount"), edgeCount))
                .font(.caption)
                .monospacedDigit()
                .foregroundStyle(incomplete ? Color.orange : Color.secondary)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
    }
}

private struct TopologyLimitationsBanner: View {
    let sourceIssues: [MonitoringSourceIssue]
    let truncated: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Image(systemName: "exclamationmark.triangle")
                    .font(.caption)
                    .foregroundStyle(.orange)
                    .accessibilityHidden(true)
                Text(localized("topologyPartialBanner"))
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.primary)
                Spacer(minLength: 0)
            }
            if truncated {
                Text(localized("topologyTruncatedNotice"))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .padding(.leading, 18)
            }
            ForEach(sourceIssues) { issue in
                HStack(spacing: 6) {
                    Text(topologySourceDisplayName(issue.source))
                        .font(.system(.caption, design: .monospaced))
                        .foregroundStyle(.primary)
                    Text("—")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .accessibilityHidden(true)
                    Text(monitoringSourceStatusText(issue.status))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    Spacer(minLength: 0)
                }
                .padding(.leading, 18)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(Color.orange.opacity(0.08))
    }
}

// MARK: - Compact Node Index Table

private struct TopologyIndexTable: View {
    let nodes: [TopologyNode]
    let index: TopologyIndex
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [
        KeyPathComparator(\TopologyTableRow.kindRank),
        KeyPathComparator(\TopologyTableRow.name)
    ]

    private var rows: [TopologyTableRow] {
        nodes.map { node in
            TopologyTableRow(
                id: node.uid,
                uid: node.uid,
                name: node.name,
                resource: node.resource,
                kindName: topologyKindName(for: node.resource),
                kindRank: topologyKindRank(for: node.resource),
                inCount: index.incomingCount(for: node.uid),
                outCount: index.outgoingCount(for: node.uid)
            )
        }
        .sorted(using: sortOrder)
    }

    var body: some View {
        Table(rows, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("kind"), value: \.kindRank) { row in
                HStack(spacing: 6) {
                    Image(systemName: topologyKindSymbol(for: row.resource))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .accessibilityHidden(true)
                    Text(row.kindName)
                        .font(.system(size: 12.5))
                        .lineLimit(1)
                }
            }
            .width(min: 100, ideal: 124)

            TableColumn(localized("name"), value: \.name) { row in
                Text(row.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(row.name)
            }
            .width(min: 160, ideal: 280)

            TableColumn(localized("topologyIn"), value: \.inCount) { row in
                monospacedCell(String(row.inCount), alignment: .trailing)
            }
            .width(min: 52, ideal: 68)

            TableColumn(localized("topologyOut"), value: \.outCount) { row in
                monospacedCell(String(row.outCount), alignment: .trailing)
            }
            .width(min: 52, ideal: 68)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: rows,
            name: \.name,
            copyTitle: localized("copyResourceName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

// MARK: - 2-Hop Neighborhood Inspector

struct TopologyInspector: View {
    @Bindable var session: Session
    let node: TopologyNode

    @ViewState private var expandUpstream = false
    @ViewState private var expandDownstream = false

    var body: some View {
        let graph = session.topology
        let index = graph.map { TopologyIndex(graph: $0) }
        let upstream = index?.twoHopUpstream(
            from: node.uid,
            maxFirstHop: expandUpstream ? topologyExpandedFanOutLimit : topologyInitialFanOutLimit,
            maxSecondHop: 6
        ) ?? ([], 0)
        let downstream = index?.twoHopDownstream(
            from: node.uid,
            maxFirstHop: expandDownstream ? topologyExpandedFanOutLimit : topologyInitialFanOutLimit,
            maxSecondHop: 6
        ) ?? ([], 0)
        let hasLinks = upstream.1 > 0 || downstream.1 > 0
        let incomplete = index?.isIncomplete == true

        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                InspectorHeader(
                    name: node.name,
                    status: topologyKindName(for: node.resource),
                    subtitle: graph?.namespace,
                    copyTitle: localized("copyResourceName"),
                    statusColor: incomplete ? Color(nsColor: .systemOrange) : Color(nsColor: .systemBlue)
                )

                HStack(spacing: 12) {
                    Text(String(format: localized("topologyCountsFormat"), upstream.1, downstream.1))
                        .font(.caption)
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                    Spacer(minLength: 4)
                    if incomplete {
                        Text(localized("topologyIncompleteShort"))
                            .font(.caption2.weight(.medium))
                            .foregroundStyle(.orange)
                    }
                }

                Divider()

                if !hasLinks {
                    TopologyNoLinksNotice(incomplete: incomplete)
                } else {
                    if upstream.1 > 0 {
                        TopologyDirectionSection(
                            title: localized("topologyUpstream"),
                            entries: upstream.0,
                            totalFirstHop: upstream.1,
                            isUpstream: true,
                            expanded: $expandUpstream,
                            onSelectNode: focusNode
                        )
                    }

                    if upstream.1 > 0 && downstream.1 > 0 {
                        Divider()
                    }

                    if downstream.1 > 0 {
                        TopologyDirectionSection(
                            title: localized("topologyDownstream"),
                            entries: downstream.0,
                            totalFirstHop: downstream.1,
                            isUpstream: false,
                            expanded: $expandDownstream,
                            onSelectNode: focusNode
                        )
                    }
                }

                Divider()

                Text(localized("topologyScopeDisclaimer"))
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }

    private func focusNode(_ uid: String) {
        if !session.search.isEmpty {
            session.search = ""
        }
        session.selection = uid
        session.inspector = true
    }
}

private struct TopologyNoLinksNotice: View {
    let incomplete: Bool

    var body: some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: incomplete ? "exclamationmark.triangle" : "info.circle")
                .font(.caption)
                .foregroundStyle(incomplete ? Color.orange : Color.secondary)
                .accessibilityHidden(true)
            Text(localized(incomplete ? "topologyNoLinksIncomplete" : "topologyNoLinksComplete"))
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(10)
        .background(
            (incomplete ? Color.orange : Color.secondary).opacity(0.08),
            in: RoundedRectangle(cornerRadius: 6)
        )
    }
}

private struct TopologyDirectionSection: View {
    let title: String
    let entries: [TopologyTwoHopEntry]
    let totalFirstHop: Int
    let isUpstream: Bool
    @Binding var expanded: Bool
    let onSelectNode: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Text("\(title) (\(totalFirstHop))")
                    .font(.callout.weight(.semibold))
                Spacer(minLength: 4)
                if totalFirstHop > topologyInitialFanOutLimit {
                    Button(expanded ? localized("topologyShowFewer") : localized("topologyShowMore")) {
                        expanded.toggle()
                    }
                    .buttonStyle(.borderless)
                    .font(.caption)
                }
            }

            if totalFirstHop > entries.count {
                Text(String(format: localized("topologyShowingBounded"), entries.count, totalFirstHop))
                    .font(.caption2)
                    .foregroundStyle(.secondary)
            }

            ForEach(entries) { entry in
                TopologyPathEntryView(
                    entry: entry,
                    isUpstream: isUpstream,
                    onSelectNode: onSelectNode
                )
            }
        }
    }
}

private struct TopologyPathEntryView: View {
    let entry: TopologyTwoHopEntry
    let isUpstream: Bool
    let onSelectNode: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            TopologyNeighborButton(
                link: entry.via,
                directionSymbol: isUpstream ? "arrow.up.left" : "arrow.down.right",
                onSelect: { onSelectNode(entry.via.neighbor.uid) }
            )

            if !entry.secondary.isEmpty {
                VStack(alignment: .leading, spacing: 3) {
                    ForEach(entry.secondary) { hop in
                        TopologyNeighborButton(
                            link: hop,
                            directionSymbol: isUpstream ? "arrow.turn.left.down" : "arrow.turn.down.right",
                            compact: true,
                            onSelect: { onSelectNode(hop.neighbor.uid) }
                        )
                    }
                    if entry.totalSecondaryCount > entry.secondary.count {
                        Text(String(format: localized("topologyMoreLinks"), entry.totalSecondaryCount - entry.secondary.count))
                            .font(.caption2)
                            .foregroundStyle(.tertiary)
                            .padding(.leading, 18)
                    }
                }
                .padding(.leading, 16)
            }
        }
        .padding(8)
        .background(Color.secondary.opacity(0.05), in: RoundedRectangle(cornerRadius: 6))
    }
}

private struct TopologyNeighborButton: View {
    let link: TopologyLink
    let directionSymbol: String
    var compact: Bool = false
    let onSelect: () -> Void

    private var kindName: String {
        topologyKindName(for: link.neighbor.resource)
    }

    private var isEndpointEdge: Bool {
        link.edge.relation == "endpoint"
    }

    private var accessibilityText: String {
        let base = "\(kindName) \(link.neighbor.name), \(topologyRelationLabel(link.edge.relation))"
        if isEndpointEdge {
            return "\(base), \(topologyReadinessLabel(link.edge.readiness))"
        }
        return base
    }

    var body: some View {
        Button(action: onSelect) {
            HStack(spacing: 6) {
                Image(systemName: directionSymbol)
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .accessibilityHidden(true)
                Image(systemName: topologyKindSymbol(for: link.neighbor.resource))
                    .font(compact ? .caption2 : .caption)
                    .foregroundStyle(.secondary)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 1) {
                    Text(link.neighbor.name)
                        .font(.system(size: compact ? 11.5 : 12.5, weight: compact ? .regular : .medium))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    HStack(spacing: 5) {
                        Text(kindName)
                            .foregroundStyle(.secondary)
                        Text("·")
                            .foregroundStyle(.tertiary)
                            .accessibilityHidden(true)
                        Text(topologyRelationLabel(link.edge.relation))
                            .foregroundStyle(.secondary)
                        if isEndpointEdge {
                            Text("·")
                                .foregroundStyle(.tertiary)
                                .accessibilityHidden(true)
                            HStack(spacing: 3) {
                                Circle()
                                    .fill(topologyReadinessColor(link.edge.readiness))
                                    .frame(width: 6, height: 6)
                                    .accessibilityHidden(true)
                                Text(topologyReadinessLabel(link.edge.readiness))
                                    .foregroundStyle(topologyReadinessColor(link.edge.readiness))
                            }
                        }
                    }
                    .font(.caption2)
                }
                Spacer(minLength: 4)
                Image(systemName: "chevron.right")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .accessibilityHidden(true)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(accessibilityText)
        .accessibilityHint(localized("topologyFocusNeighborHint"))
        .help(link.neighbor.name)
    }
}
