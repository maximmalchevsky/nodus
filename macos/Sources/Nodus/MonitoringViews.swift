import AppKit
import Foundation
import SwiftUI

// MARK: - Shared Monitoring Formatting & Source Helpers

struct MonitoringSourceIssue: Identifiable, Hashable, Sendable {
    let source: String
    let status: String
    var id: String { source }
}

func monitoringSourceIssues(from sources: [String: String]) -> [MonitoringSourceIssue] {
    sources
        .filter { $0.value.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() != "ok" }
        .map { MonitoringSourceIssue(source: $0.key, status: $0.value) }
        .sorted { $0.source < $1.source }
}

func monitoringSourceDisplayName(_ key: String) -> String {
    switch key {
    case "nodes": return "Nodes"
    case "pods": return "Pods"
    case "deployments": return "Deployments"
    case "statefulsets": return "StatefulSets"
    case "replicaSets": return "ReplicaSets"
    case "jobs": return "Jobs"
    case "persistentvolumeclaims", "pvcs": return "PVCs"
    case "events": return "Events"
    case "storageClasses": return "StorageClasses"
    case "ingresses": return "Ingresses"
    default: return key
    }
}

func monitoringSourceStatusText(_ status: String) -> String {
    switch status.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "forbidden": return localized("monitoringSourceForbidden")
    case "unavailable": return localized("monitoringSourceUnavailable")
    case "limit": return localized("monitoringSourceLimit")
    default: return localized("monitoringSourceUnknown")
    }
}

func parseMonitoringRFC3339(_ raw: String) -> Date? {
    let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return nil }
    return (try? Date(trimmed, strategy: .iso8601)) ??
        (try? Date(trimmed, strategy: Date.ISO8601FormatStyle(includingFractionalSeconds: true)))
}

func formatMonitoringMillis(_ ms: Int) -> String {
    guard ms > 0 else { return "—" }
    let date = Date(timeIntervalSince1970: TimeInterval(ms) / 1000.0)
    return date.formatted()
}

func compactAgeFromMillis(_ ms: Int) -> String {
    guard ms > 0 else { return "—" }
    return formatCompactAge(createdAt: Int64(ms) / 1000)
}

func formatMonitoringSnapshotTime(_ ms: Int) -> String {
    guard ms > 0 else { return "—" }
    let date = Date(timeIntervalSince1970: TimeInterval(ms) / 1000.0)
    return date.formatted(date: .omitted, time: .standard)
}

func compactExpiryText(for date: Date, now: Date = Date()) -> String {
    let seconds = Int64(date.timeIntervalSince(now))
    let absSeconds = abs(seconds)
    let durationText = compactDurationSeconds(absSeconds)
    if seconds < 0 {
        return String(format: localized("certExpiredAgo"), durationText)
    }
    return String(format: localized("certExpiresIn"), durationText)
}

private func compactDurationSeconds(_ seconds: Int64) -> String {
    let minute: Int64 = 60
    let hour: Int64 = 3_600
    let day: Int64 = 86_400
    let year: Int64 = 365 * day
    if seconds < minute {
        return String(format: localized("ageSeconds"), seconds)
    } else if seconds < hour {
        return String(format: localized("ageMinutes"), seconds / minute)
    } else if seconds < day {
        return String(format: localized("ageHours"), seconds / hour)
    } else if seconds < year {
        return String(format: localized("ageDays"), seconds / day)
    } else {
        return String(format: localized("ageYears"), seconds / year)
    }
}

func monitoringSeverityColor(_ severity: String) -> Color {
    switch severity.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "critical", "error":
        return Color(nsColor: .systemRed)
    case "warning":
        return Color(nsColor: .systemOrange)
    case "ok", "healthy", "complete", "true":
        return Color(nsColor: .systemGreen)
    default:
        return Color(nsColor: .systemGray)
    }
}

func monitoringSeverityRank(_ severity: String) -> Int {
    switch severity.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "critical", "error": return 0
    case "warning": return 1
    default: return 2
    }
}

func healthResourceDisplayName(_ resource: String) -> String {
    switch resource {
    case "nodes": return "Node"
    case "pods": return "Pod"
    case "deployments": return "Deployment"
    case "statefulsets": return "StatefulSet"
    case "jobs": return "Job"
    case "persistentvolumeclaims": return "PVC"
    default: return resource
    }
}

// MARK: - Partial Source Limitation Banners

struct MonitoringSourceLimitationsBanner: View {
    let title: String
    let issues: [MonitoringSourceIssue]

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Image(systemName: "exclamationmark.triangle")
                    .font(.caption)
                    .foregroundStyle(.orange)
                    .accessibilityHidden(true)
                Text(title)
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.primary)
                Spacer(minLength: 0)
            }
            ForEach(issues) { issue in
                HStack(spacing: 6) {
                    Text(monitoringSourceDisplayName(issue.source))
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

struct MonitoringSnapshotBar<Trailing: View>: View {
    let asOfMillis: Int
    @ViewBuilder let trailing: () -> Trailing

    var body: some View {
        HStack(spacing: 10) {
            trailing()
            Spacer(minLength: 8)
            if asOfMillis > 0 {
                Text(String(format: localized("monitoringAsOf"), formatMonitoringSnapshotTime(asOfMillis)))
                    .font(.caption)
                    .monospacedDigit()
                    .foregroundStyle(.secondary)
                    .help(formatMonitoringMillis(asOfMillis))
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
    }
}

// MARK: - Cluster Health View

enum HealthViewMode: String, CaseIterable, Identifiable, Sendable {
    case issues
    case restarts

    var id: String { rawValue }

    var title: String {
        switch self {
        case .issues: return localized("healthIssues")
        case .restarts: return localized("healthRestarts")
        }
    }
}

struct HealthContentView: View {
    @Bindable var session: Session
    @ViewState private var mode: HealthViewMode = .issues

    private var sourceIssues: [MonitoringSourceIssue] {
        guard let health = session.health else { return [] }
        return monitoringSourceIssues(from: health.sources)
    }

    var body: some View {
        VStack(spacing: 0) {
            MonitoringSnapshotBar(asOfMillis: session.health?.asOf ?? 0) {
                Picker(localized("healthViewMode"), selection: $mode) {
                    Text(issuesSegmentTitle).tag(HealthViewMode.issues)
                    Text(restartsSegmentTitle).tag(HealthViewMode.restarts)
                }
                .labelsHidden()
                .pickerStyle(.segmented)
                .controlSize(.small)
                .fixedSize()
            }

            Divider()

            if !sourceIssues.isEmpty {
                MonitoringSourceLimitationsBanner(
                    title: localized("healthPartialBanner"),
                    issues: sourceIssues
                )
                Divider()
            }

            healthBody
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .onChange(of: mode) {
            syncSelectionForMode()
        }
    }

    private var issuesSegmentTitle: String {
        guard session.health != nil else { return HealthViewMode.issues.title }
        return "\(HealthViewMode.issues.title) (\(session.filteredHealthIssues.count))"
    }

    private var restartsSegmentTitle: String {
        guard session.health != nil else { return HealthViewMode.restarts.title }
        return "\(HealthViewMode.restarts.title) (\(session.filteredHealthRestarts.count))"
    }

    @ViewBuilder
    private var healthBody: some View {
        if session.health == nil && session.loading {
            ProgressView()
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            switch mode {
            case .issues:
                issuesContent
            case .restarts:
                restartsContent
            }
        }
    }

    @ViewBuilder
    private var issuesContent: some View {
        if session.filteredHealthIssues.isEmpty {
            if !session.search.isEmpty {
                ContentUnavailableView.search(text: session.search)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ContentUnavailableView {
                    Label(
                        localized(sourceIssues.isEmpty ? "healthNoIssues" : "healthNoIssuesPartial"),
                        systemImage: sourceIssues.isEmpty ? "checkmark.circle" : "exclamationmark.circle"
                    )
                } description: {
                    Text(localized(sourceIssues.isEmpty ? "healthNoIssuesHint" : "healthNoIssuesPartialHint"))
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else {
            HealthIssuesTable(
                issues: session.filteredHealthIssues,
                selection: $session.selection
            ) {
                session.inspector = true
            }
        }
    }

    @ViewBuilder
    private var restartsContent: some View {
        if session.filteredHealthRestarts.isEmpty {
            if !session.search.isEmpty {
                ContentUnavailableView.search(text: session.search)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ContentUnavailableView {
                    Label(
                        localized(sourceIssues.isEmpty ? "healthNoRestarts" : "healthNoRestartsPartial"),
                        systemImage: "arrow.counterclockwise.circle"
                    )
                } description: {
                    Text(localized(sourceIssues.isEmpty ? "healthNoRestartsHint" : "healthNoRestartsPartialHint"))
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else {
            HealthRestartsTable(
                restarts: session.filteredHealthRestarts,
                selection: $session.selection
            ) {
                session.inspector = true
            }
        }
    }

    private func syncSelectionForMode() {
        guard let selectedID = session.selection else { return }
        switch mode {
        case .issues:
            if !session.filteredHealthIssues.contains(where: { $0.id == selectedID }) {
                session.selection = nil
            }
        case .restarts:
            if !session.filteredHealthRestarts.contains(where: { $0.id == selectedID }) {
                session.selection = nil
            }
        }
    }
}

struct HealthIssuesTable: View {
    let issues: [HealthIssue]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [
        KeyPathComparator(\HealthIssue.severitySortKey),
        KeyPathComparator(\HealthIssue.name)
    ]

    private var sortedIssues: [HealthIssue] {
        issues.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedIssues, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("severity"), value: \.severitySortKey) { issue in
                ResourceStatusLabel(
                    status: issue.severity,
                    colorOverride: monitoringSeverityColor(issue.severity)
                )
            }
            .width(min: 82, ideal: 100)

            TableColumn(localized("kind"), value: \.resource) { issue in
                monospacedCell(healthResourceDisplayName(issue.resource))
            }
            .width(min: 88, ideal: 112)

            TableColumn(localized("name"), value: \.name) { issue in
                Text(issue.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(issue.name)
            }
            .width(min: 140, ideal: 220)

            TableColumn("Namespace", value: \.namespace) { issue in
                Text(issue.namespace.isEmpty ? "—" : issue.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(issue.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(issue.namespace)
            }
            .width(min: 86, ideal: 126)

            TableColumn(localized("reason"), value: \.reason) { issue in
                monospacedCell(issue.reason)
            }
            .width(min: 130, ideal: 200)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: issues,
            name: \.name,
            copyTitle: localized("copyResourceName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct HealthRestartsTable: View {
    let restarts: [HealthRestart]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [
        KeyPathComparator(\HealthRestart.count, order: .reverse),
        KeyPathComparator(\HealthRestart.name)
    ]

    private var sortedRestarts: [HealthRestart] {
        restarts.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedRestarts, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { restart in
                Text(restart.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(restart.name)
            }
            .width(min: 160, ideal: 280)

            TableColumn("Namespace", value: \.namespace) { restart in
                Text(restart.namespace.isEmpty ? "—" : restart.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(restart.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(restart.namespace)
            }
            .width(min: 100, ideal: 160)

            TableColumn(localized("restarts"), value: \.count) { restart in
                Text(String(restart.count))
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(restart.count >= 10 ? Color(nsColor: .systemRed) : (restart.count >= 3 ? Color(nsColor: .systemOrange) : .primary))
                    .frame(maxWidth: .infinity, alignment: .trailing)
            }
            .width(min: 76, ideal: 96)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: restarts,
            name: \.name,
            copyTitle: localized("copyName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct HealthIssueInspector: View {
    let issue: HealthIssue

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                InspectorHeader(
                    name: issue.name,
                    status: issue.severity,
                    subtitle: issue.namespace.isEmpty ? healthResourceDisplayName(issue.resource) : "\(healthResourceDisplayName(issue.resource)) · \(issue.namespace)",
                    copyTitle: localized("copyResourceName"),
                    statusColor: monitoringSeverityColor(issue.severity)
                )
                Divider()
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("severity"), issue.severity)
                    InspectorFieldRow(localized("reason"), issue.reason)
                    InspectorFieldRow(localized("kind"), healthResourceDisplayName(issue.resource))
                    if !issue.namespace.isEmpty {
                        InspectorFieldRow("Namespace", issue.namespace)
                    }
                    if !issue.uid.isEmpty {
                        InspectorFieldRow("UID", issue.uid)
                    }
                }
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

struct HealthRestartInspector: View {
    let restart: HealthRestart

    private var restartTone: Color {
        if restart.count >= 10 { return Color(nsColor: .systemRed) }
        if restart.count >= 3 { return Color(nsColor: .systemOrange) }
        return Color(nsColor: .systemGray)
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                InspectorHeader(
                    name: restart.name,
                    status: "\(restart.count) \(localized("restarts").lowercased())",
                    subtitle: restart.namespace.isEmpty ? nil : restart.namespace,
                    copyTitle: localized("copyName"),
                    statusColor: restartTone
                )
                Divider()
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("restarts"), String(restart.count))
                    if !restart.namespace.isEmpty {
                        InspectorFieldRow("Namespace", restart.namespace)
                    }
                    if !restart.uid.isEmpty {
                        InspectorFieldRow("UID", restart.uid)
                    }
                }
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

// MARK: - Incidents View

struct IncidentsContentView: View {
    @Bindable var session: Session
    @ViewState private var taintsExpanded = false

    private var sourceIssues: [MonitoringSourceIssue] {
        guard let snapshot = session.incidents else { return [] }
        return monitoringSourceIssues(from: snapshot.sources)
    }

    private var nodeTaints: [String] {
        session.incidents?.nodeTaints ?? []
    }

    var body: some View {
        VStack(spacing: 0) {
            if let snapshot = session.incidents, snapshot.asOf > 0 || !nodeTaints.isEmpty {
                MonitoringSnapshotBar(asOfMillis: snapshot.asOf) {
                    if !nodeTaints.isEmpty {
                        Button {
                            taintsExpanded.toggle()
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: taintsExpanded ? "chevron.down" : "chevron.right")
                                    .font(.caption2.weight(.semibold))
                                    .accessibilityHidden(true)
                                Text(String(format: localized("incidentNodeTaintsCount"), nodeTaints.count))
                                    .font(.caption.weight(.medium))
                            }
                            .foregroundStyle(.secondary)
                        }
                        .buttonStyle(.borderless)
                    }
                }
                if taintsExpanded && !nodeTaints.isEmpty {
                    IncidentNodeTaintsBar(taints: nodeTaints)
                }
                Divider()
            }

            if !sourceIssues.isEmpty {
                MonitoringSourceLimitationsBanner(
                    title: localized("incidentsPartialBanner"),
                    issues: sourceIssues
                )
                Divider()
            }

            incidentsBody
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    @ViewBuilder
    private var incidentsBody: some View {
        if session.incidents == nil && session.loading {
            ProgressView()
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if session.filteredIncidents.isEmpty {
            if !session.search.isEmpty {
                ContentUnavailableView.search(text: session.search)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ContentUnavailableView {
                    Label(
                        localized(sourceIssues.isEmpty ? "emptyIncidents" : "emptyIncidentsPartial"),
                        systemImage: sourceIssues.isEmpty ? "checkmark.circle" : "exclamationmark.triangle"
                    )
                } description: {
                    Text(localized(sourceIssues.isEmpty ? "emptyIncidentsHint" : "emptyIncidentsPartialHint"))
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else {
            IncidentsTable(
                groups: session.filteredIncidents,
                selection: $session.selection
            ) {
                session.inspector = true
            }
        }
    }
}

private struct IncidentNodeTaintsBar: View {
    let taints: [String]

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(Array(taints.enumerated()), id: \.offset) { _, taint in
                    Text(taint)
                        .font(.system(.caption2, design: .monospaced))
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.12), in: RoundedRectangle(cornerRadius: 4))
                        .textSelection(.enabled)
                }
            }
            .padding(.horizontal, 12)
            .padding(.bottom, 8)
        }
    }
}

struct IncidentsTable: View {
    let groups: [IncidentGroup]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [
        KeyPathComparator(\IncidentGroup.severitySortKey),
        KeyPathComparator(\IncidentGroup.ownerName)
    ]

    private var sortedGroups: [IncidentGroup] {
        groups.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedGroups, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("severity"), value: \.severitySortKey) { group in
                ResourceStatusLabel(
                    status: group.severity,
                    colorOverride: monitoringSeverityColor(group.severity)
                )
            }
            .width(min: 82, ideal: 100)

            TableColumn(localized("owner"), value: \.ownerName) { group in
                HStack(spacing: 5) {
                    Text(group.ownerName)
                        .font(.system(size: 13, weight: .medium))
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .help(group.ownerName)
                    if !group.ownerResolved {
                        Text(localized("incidentUnresolvedBadge"))
                            .font(.caption2)
                            .foregroundStyle(.orange)
                            .padding(.horizontal, 4)
                            .padding(.vertical, 1)
                            .background(Color.orange.opacity(0.14), in: RoundedRectangle(cornerRadius: 3))
                    }
                }
            }
            .width(min: 140, ideal: 220)

            TableColumn(localized("kind"), value: \.ownerKind) { group in
                monospacedCell(group.ownerKind)
            }
            .width(min: 84, ideal: 112)

            TableColumn("Namespace", value: \.namespace) { group in
                Text(group.namespace.isEmpty ? "—" : group.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(group.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(group.namespace)
            }
            .width(min: 86, ideal: 126)

            TableColumn(localized("members"), value: \.membersCount) { group in
                monospacedCell(String(group.membersCount), alignment: .trailing)
            }
            .width(min: 62, ideal: 76)

            TableColumn(localized("reason"), value: \.topReason) { group in
                monospacedCell(group.topReason)
            }
            .width(min: 130, ideal: 200)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: groups,
            name: \.ownerName,
            copyTitle: localized("copyIncidentOwner"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct IncidentInspector: View {
    let group: IncidentGroup

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                InspectorHeader(
                    name: group.ownerName,
                    status: group.severity,
                    subtitle: group.namespace.isEmpty ? group.ownerKind : "\(group.ownerKind) · \(group.namespace)",
                    copyTitle: localized("copyIncidentOwner"),
                    statusColor: monitoringSeverityColor(group.severity)
                )

                Divider()

                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("kind"), group.ownerKind)
                    InspectorFieldRow(
                        localized("incidentOwnerResolved"),
                        group.ownerResolved ? localized("yes") : localized("no")
                    )
                    if !group.namespace.isEmpty {
                        InspectorFieldRow("Namespace", group.namespace)
                    }
                    InspectorFieldRow(localized("members"), String(group.members.count))
                    InspectorFieldRow("ID", group.id)
                }

                Divider().padding(.vertical, 2)

                VStack(alignment: .leading, spacing: 12) {
                    Text(localized("members"))
                        .fontWeight(.semibold)
                    if group.members.isEmpty {
                        Text("—")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    } else {
                        ForEach(Array(group.members.enumerated()), id: \.offset) { index, member in
                            IncidentMemberCard(member: member)
                            if index < group.members.count - 1 {
                                Divider()
                            }
                        }
                    }
                }
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

private struct IncidentMemberCard: View {
    let member: IncidentMember

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(member.kind)
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.secondary)
                Text(member.name)
                    .font(.system(.callout, design: .monospaced).weight(.medium))
                    .textSelection(.enabled)
                    .lineLimit(2)
                    .truncationMode(.middle)
                Spacer(minLength: 4)
                ResourceCopyButton(value: member.name, title: localized("copyResourceName"))
                    .controlSize(.mini)
            }

            HStack(spacing: 8) {
                if !member.status.isEmpty {
                    Text(member.status)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.12), in: RoundedRectangle(cornerRadius: 4))
                }
                if !member.reason.isEmpty {
                    Text(member.reason)
                        .font(.system(.caption, design: .monospaced))
                        .foregroundStyle(.primary)
                        .textSelection(.enabled)
                }
            }

            if !member.images.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    Text(localized("images"))
                        .font(.caption.weight(.medium))
                        .foregroundStyle(.secondary)
                    ForEach(Array(member.images.enumerated()), id: \.offset) { _, image in
                        HStack(alignment: .top, spacing: 6) {
                            Text(image)
                                .font(.system(.caption2, design: .monospaced))
                                .foregroundStyle(.secondary)
                                .textSelection(.enabled)
                                .fixedSize(horizontal: false, vertical: true)
                            Spacer(minLength: 2)
                            ResourceCopyButton(value: image, title: localized("copyImage"))
                                .controlSize(.mini)
                        }
                    }
                }
            }

            if !member.events.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    Text(localized("incidentEvidence"))
                        .font(.caption.weight(.medium))
                        .foregroundStyle(.secondary)
                    ForEach(Array(member.events.enumerated()), id: \.offset) { _, ev in
                        IncidentEvidenceRow(evidence: ev)
                    }
                }
            }

            if let scheduling = member.scheduling {
                IncidentSchedulingSection(scheduling: scheduling)
            }
        }
        .padding(.vertical, 4)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct IncidentEvidenceRow: View {
    let evidence: IncidentEvidence

    private var isWarning: Bool {
        evidence.type.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "warning"
    }

    var body: some View {
        HStack(spacing: 6) {
            Circle()
                .fill(isWarning ? Color(nsColor: .systemOrange) : Color(nsColor: .systemGray))
                .frame(width: 6, height: 6)
                .accessibilityHidden(true)
            Text(evidence.reason.isEmpty ? evidence.type : evidence.reason)
                .font(.system(.caption, design: .monospaced))
                .foregroundStyle(isWarning ? .primary : .secondary)
                .lineLimit(1)
                .truncationMode(.tail)
            Spacer(minLength: 4)
            if evidence.count > 1 {
                Text("×\(evidence.count)")
                    .font(.system(.caption2, design: .monospaced))
                    .foregroundStyle(.secondary)
            }
            Text(compactAgeFromMillis(evidence.at))
                .font(.system(.caption2, design: .monospaced))
                .foregroundStyle(.secondary)
                .help(formatMonitoringMillis(evidence.at))
        }
    }
}

private struct IncidentSchedulingSection: View {
    let scheduling: IncidentScheduling

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(localized("scheduling"))
                .font(.caption.weight(.medium))
                .foregroundStyle(.secondary)
            if !scheduling.message.isEmpty {
                Text(scheduling.message)
                    .font(.caption)
                    .foregroundStyle(.primary)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
            }
            compactFactList(title: localized("incidentRequests"), items: scheduling.requests)
            compactFactList(title: "nodeSelector", items: scheduling.nodeSelector)
            compactFactList(title: "tolerations", items: scheduling.tolerations)
            compactFactList(title: "affinity", items: scheduling.affinity)
            compactFactList(title: localized("incidentClaims"), items: scheduling.claims)
        }
        .padding(8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.secondary.opacity(0.06), in: RoundedRectangle(cornerRadius: 6))
    }

    @ViewBuilder
    private func compactFactList(title: String, items: [String]) -> some View {
        if !items.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.caption2.weight(.medium))
                    .foregroundStyle(.secondary)
                ForEach(Array(items.enumerated()), id: \.offset) { _, item in
                    Text(item)
                        .font(.system(.caption2, design: .monospaced))
                        .foregroundStyle(.primary)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
    }
}

// MARK: - Certificates View

enum CertificateStatusTone {
    case valid
    case expiringSoon
    case expired
    case notReady
    case unknown

    var color: Color {
        switch self {
        case .valid: return Color(nsColor: .systemGreen)
        case .expiringSoon: return Color(nsColor: .systemOrange)
        case .expired, .notReady: return Color(nsColor: .systemRed)
        case .unknown: return Color(nsColor: .systemGray)
        }
    }
}

struct CertificateComputedStatus {
    let label: String
    let tone: CertificateStatusTone
}

func computeCertificateStatus(_ cert: CalendarCertificate, now: Date = Date()) -> CertificateComputedStatus {
    let expiry = cert.notAfter.flatMap(parseMonitoringRFC3339)
    if let expiry, expiry <= now {
        return CertificateComputedStatus(label: localized("certStatusExpired"), tone: .expired)
    }
    let currentReady = cert.ready?.observation == "current" ? cert.ready?.status : nil
    if currentReady == "False" {
        return CertificateComputedStatus(label: localized("certStatusNotReady"), tone: .notReady)
    }
    if let expiry, expiry.timeIntervalSince(now) <= 30 * 86_400 {
        return CertificateComputedStatus(label: localized("certStatusExpiringSoon"), tone: .expiringSoon)
    }
    guard expiry != nil, currentReady == "True" else {
        return CertificateComputedStatus(label: localized("certStatusUnknown"), tone: .unknown)
    }
    return CertificateComputedStatus(label: localized("certStatusValid"), tone: .valid)
}

func certificateIngressLimitationText(status: String) -> String? {
    switch status.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "complete", "":
        return nil
    case "forbidden":
        return localized("certIngressForbidden")
    case "unavailable":
        return localized("certIngressUnavailable")
    default:
        return localized("certIngressUnavailable")
    }
}

struct CertificatesContentView: View {
    @Bindable var session: Session

    private var ingressWarning: String? {
        guard let calendar = session.certificates else { return nil }
        return certificateIngressLimitationText(status: calendar.ingressStatus)
    }

    var body: some View {
        if session.namespace.isEmpty {
            namespaceRequiredPrompt
        } else {
            VStack(spacing: 0) {
                if let ingressWarning {
                    CertificateIngressLimitationBanner(message: ingressWarning)
                    Divider()
                }
                certificatesBody
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
    }

    private var namespaceRequiredPrompt: some View {
        ContentUnavailableView {
            Label(localized("certChooseNamespaceTitle"), systemImage: "lock.shield")
        } description: {
            Text(localized("certChooseNamespaceHint"))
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
    private var certificatesBody: some View {
        if session.certificates == nil && session.loading {
            ProgressView()
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if session.filteredCertificates.isEmpty {
            if !session.search.isEmpty {
                ContentUnavailableView.search(text: session.search)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ContentUnavailableView {
                    Label(localized("emptyCertificates"), systemImage: "lock.shield")
                } description: {
                    Text(String(format: localized("emptyCertificatesInNamespace"), session.namespace))
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else {
            CertificatesTable(
                certificates: session.filteredCertificates,
                ingressStatus: session.certificates?.ingressStatus ?? "complete",
                selection: $session.selection
            ) {
                session.inspector = true
            }
        }
    }
}

private struct CertificateIngressLimitationBanner: View {
    let message: String

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "exclamationmark.triangle")
                .font(.caption)
                .foregroundStyle(.orange)
                .accessibilityHidden(true)
            Text(message)
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
        .background(Color.orange.opacity(0.08))
    }
}

struct CertificatesTable: View {
    let certificates: [CalendarCertificate]
    let ingressStatus: String
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [
        KeyPathComparator(\CalendarCertificate.notAfterSortKey),
        KeyPathComparator(\CalendarCertificate.name)
    ]

    private var sortedCertificates: [CalendarCertificate] {
        certificates.sorted(using: sortOrder)
    }

    private var ingressLinksAvailable: Bool {
        certificateIngressLimitationText(status: ingressStatus) == nil
    }

    var body: some View {
        Table(sortedCertificates, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { cert in
                Text(cert.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(cert.name)
            }
            .width(min: 140, ideal: 210)

            TableColumn(localized("status"), value: \.statusSortKey) { cert in
                let computed = computeCertificateStatus(cert)
                ResourceStatusLabel(status: computed.label, colorOverride: computed.tone.color)
            }
            .width(min: 100, ideal: 120)

            TableColumn(localized("certNotAfter"), value: \.notAfterSortKey) { cert in
                certificateDateCell(cert.notAfter)
            }
            .width(min: 112, ideal: 142)

            TableColumn(localized("certRenewalTime"), value: \.renewalSortKey) { cert in
                certificateDateCell(cert.renewalTime)
            }
            .width(min: 112, ideal: 142)

            TableColumn(localized("ready"), value: \.readySortKey) { cert in
                CertificateConditionCell(condition: cert.ready)
            }
            .width(min: 76, ideal: 96)

            TableColumn(localized("certIssuing"), value: \.issuingSortKey) { cert in
                CertificateConditionCell(condition: cert.issuing)
            }
            .width(min: 76, ideal: 96)

            TableColumn(localized("ingresses"), value: \.ingressesSortKey) { cert in
                if !ingressLinksAvailable {
                    Text("—")
                        .font(.system(size: 12, design: .monospaced))
                        .foregroundStyle(.tertiary)
                } else {
                    monospacedCell(cert.ingresses.joined(separator: ", "))
                }
            }
            .width(min: 96, ideal: 160)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: certificates,
            name: \.name,
            copyTitle: localized("copyCertificateName"),
            selection: $selection,
            onInspect: onInspect
        )
    }

    @ViewBuilder
    private func certificateDateCell(_ raw: String?) -> some View {
        if let raw, let date = parseMonitoringRFC3339(raw) {
            Text(compactExpiryText(for: date))
                .font(.system(size: 12, design: .monospaced))
                .foregroundStyle(date < Date() ? Color(nsColor: .systemRed) : .secondary)
                .lineLimit(1)
                .help(date.formatted())
        } else {
            Text("—")
                .font(.system(size: 12, design: .monospaced))
                .foregroundStyle(.tertiary)
        }
    }
}

private struct CertificateConditionCell: View {
    let condition: CertificateCondition?

    var body: some View {
        if let condition {
            HStack(spacing: 4) {
                Text(condition.status)
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(condition.status.lowercased() == "true" ? Color.primary : Color.secondary)
                if condition.observation.lowercased() == "stale" {
                    Text("(\(localized("stale").lowercased()))")
                        .font(.caption2)
                        .foregroundStyle(.orange)
                }
            }
            .lineLimit(1)
        } else {
            Text("—")
                .font(.system(size: 12, design: .monospaced))
                .foregroundStyle(.tertiary)
        }
    }
}

struct CertificateInspector: View {
    let certificate: CalendarCertificate
    let ingressStatus: String

    private var computed: CertificateComputedStatus {
        computeCertificateStatus(certificate)
    }

    private var ingressWarning: String? {
        certificateIngressLimitationText(status: ingressStatus)
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                InspectorHeader(
                    name: certificate.name,
                    status: computed.label,
                    subtitle: certificate.namespace.isEmpty ? nil : certificate.namespace,
                    copyTitle: localized("copyCertificateName"),
                    statusColor: computed.tone.color
                )

                Divider()

                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("certNotAfter"), formattedDate(certificate.notAfter))
                    if let raw = certificate.notAfter, let date = parseMonitoringRFC3339(raw) {
                        InspectorFieldRow(localized("certRemaining"), compactExpiryText(for: date))
                    }
                    InspectorFieldRow(localized("certRenewalTime"), formattedDate(certificate.renewalTime))
                }

                Divider().padding(.vertical, 2)

                VStack(alignment: .leading, spacing: 10) {
                    Text(localized("conditions"))
                        .fontWeight(.semibold)
                    CertificateConditionRow(title: localized("ready"), condition: certificate.ready)
                    CertificateConditionRow(title: localized("certIssuing"), condition: certificate.issuing)
                }

                Divider().padding(.vertical, 2)

                if let ingressWarning {
                    VStack(alignment: .leading, spacing: 8) {
                        Text(localized("certLinkedIngresses"))
                            .fontWeight(.semibold)
                        HStack(alignment: .top, spacing: 6) {
                            Image(systemName: "exclamationmark.triangle")
                                .font(.caption)
                                .foregroundStyle(.orange)
                                .accessibilityHidden(true)
                            Text(ingressWarning)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }
                } else {
                    InspectorListSection(
                        title: localized("certLinkedIngresses"),
                        items: certificate.ingresses,
                        copyTitle: localized("copyIngressName")
                    )
                }
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }

    private func formattedDate(_ raw: String?) -> String {
        guard let raw, let date = parseMonitoringRFC3339(raw) else { return "—" }
        return date.formatted()
    }
}

private struct CertificateConditionRow: View {
    let title: String
    let condition: CertificateCondition?

    var body: some View {
        HStack(spacing: 8) {
            Text(title)
                .foregroundStyle(.secondary)
                .fixedSize()
            Spacer(minLength: 4)
            if let condition {
                if !condition.observation.isEmpty && condition.observation.lowercased() != "current" {
                    Text(observationLabel(condition.observation))
                        .font(.caption2)
                        .foregroundStyle(condition.observation.lowercased() == "stale" ? .orange : .secondary)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(Color.secondary.opacity(0.12), in: RoundedRectangle(cornerRadius: 3))
                }
                Text(condition.status)
                    .font(.system(.callout, design: .monospaced))
                    .foregroundStyle(conditionColor(condition.status))
            } else {
                Text("—")
                    .font(.system(.callout, design: .monospaced))
                    .foregroundStyle(.tertiary)
            }
        }
    }

    private func observationLabel(_ observation: String) -> String {
        switch observation.lowercased() {
        case "current": return localized("certObservationCurrent")
        case "stale": return localized("stale")
        default: return localized("certObservationUnknown")
        }
    }

    private func conditionColor(_ status: String) -> Color {
        switch status.lowercased() {
        case "true": return Color(nsColor: .systemGreen)
        case "false": return Color(nsColor: .systemRed)
        default: return .secondary
        }
    }
}

// MARK: - Table Sort Key Extensions

private extension HealthIssue {
    var severitySortKey: Int {
        monitoringSeverityRank(severity)
    }
}

private extension IncidentGroup {
    var severitySortKey: Int {
        monitoringSeverityRank(severity)
    }

    var membersCount: Int {
        members.count
    }

    var topReason: String {
        for member in members where !member.reason.isEmpty {
            return member.reason
        }
        for member in members {
            if let first = member.events.first, !first.reason.isEmpty {
                return first.reason
            }
        }
        return ""
    }
}

private extension CalendarCertificate {
    var notAfterSortKey: Double {
        guard let notAfter, let date = parseMonitoringRFC3339(notAfter) else {
            return .greatestFiniteMagnitude
        }
        return date.timeIntervalSince1970
    }

    var renewalSortKey: Double {
        guard let renewalTime, let date = parseMonitoringRFC3339(renewalTime) else {
            return .greatestFiniteMagnitude
        }
        return date.timeIntervalSince1970
    }

    var readySortKey: String {
        ready?.status ?? ""
    }

    var issuingSortKey: String {
        issuing?.status ?? ""
    }

    var ingressesSortKey: Int {
        ingresses.count
    }

    var statusSortKey: Int {
        switch computeCertificateStatus(self).tone {
        case .expired: return 0
        case .notReady: return 1
        case .expiringSoon: return 2
        case .valid: return 3
        case .unknown: return 4
        }
    }
}
