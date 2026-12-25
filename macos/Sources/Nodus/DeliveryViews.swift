import SwiftUI

// MARK: - Helm Table, Banner & Inspector

struct HelmSkippedBanner: View {
    let count: Int

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "exclamationmark.triangle")
                .font(.caption)
                .foregroundStyle(.orange)
                .accessibilityHidden(true)
            Text(String(format: localized("helmSkippedNotice"), count))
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

struct HelmTable: View {
    let releases: [HelmRelease]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [KeyPathComparator(\HelmRelease.name)]

    private var sortedReleases: [HelmRelease] {
        releases.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedReleases, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { release in
                Text(release.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(release.name)
            }
            .width(min: 130, ideal: 180)

            TableColumn(localized("status"), value: \.status) { release in
                ResourceStatusLabel(
                    status: release.status,
                    colorOverride: helmStatusColor(release.status)
                )
            }
            .width(min: 86, ideal: 108)

            TableColumn(localized("revision"), value: \.revision) { release in
                monospacedCell(String(release.revision), alignment: .trailing)
            }
            .width(min: 62, ideal: 72)

            TableColumn(localized("chart"), value: \.chartDisplay) { release in
                monospacedCell(release.chartDisplay)
            }
            .width(min: 110, ideal: 160)

            TableColumn(localized("updated"), value: \.updatedSortKey) { release in
                isoAgeCell(release.updated)
            }
            .width(min: 56, ideal: 68)

            TableColumn("Namespace", value: \.namespace) { release in
                Text(release.namespace.isEmpty ? "—" : release.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(release.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(release.namespace)
            }
            .width(min: 84, ideal: 120)

            TableColumn(localized("appVersion"), value: \.appVersion) { release in
                monospacedCell(release.appVersion)
            }
            .width(min: 82, ideal: 100)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: releases,
            name: \.name,
            copyTitle: localized("copyHelmName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct HelmInspector: View {
    let session: Session
    let release: HelmRelease

    @ViewState private var historyRequested = false
    @ViewState private var historyRevision = 0
    @ViewState private var loadingHistory = false
    @ViewState private var history: [HelmRelease]?
    @ViewState private var historyError: BridgeError?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                InspectorHeader(
                    name: release.name,
                    status: release.status,
                    subtitle: release.namespace.isEmpty ? nil : release.namespace,
                    copyTitle: localized("copyHelmName"),
                    statusColor: helmStatusColor(release.status)
                )
                Divider()
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("revision"), String(release.revision))
                    InspectorFieldRow(localized("chart"), release.chart)
                    InspectorFieldRow(localized("chartVersion"), release.chartVersion)
                    InspectorFieldRow(localized("appVersion"), release.appVersion)
                    InspectorFieldRow(localized("updated"), formatISODate(release.updated) ?? release.updated)
                    InspectorFieldRow("UID", release.uid)
                    InspectorFieldRow("ResourceVersion", release.resourceVersion)
                }
                Divider().padding(.vertical, 2)
                historySection
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .task(id: historyRequested ? "\(release.uid)|\(release.resourceVersion)|\(historyRevision)" : "") {
            guard historyRequested else { return }
            loadingHistory = true
            historyError = nil
            defer {
                if !Task.isCancelled { loadingHistory = false }
            }
            do {
                let items = try await session.helmHistory(for: release)
                guard !Task.isCancelled else { return }
                history = items.sorted {
                    if $0.revision != $1.revision { return $0.revision > $1.revision }
                    return $0.uid < $1.uid
                }
            } catch let problem {
                guard !Task.isCancelled else { return }
                history = nil
                historyError = problem as? BridgeError ?? .unreachable
            }
        }
    }

    private var historySection: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Text(localized("helmHistory"))
                    .fontWeight(.semibold)
                Spacer(minLength: 4)
                if loadingHistory {
                    ProgressView().controlSize(.small)
                }
                if historyRequested {
                    Button {
                        historyRevision += 1
                    } label: {
                        Label(localized("refresh"), systemImage: "arrow.clockwise")
                    }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
                    .disabled(loadingHistory)
                    .help(localized("refresh"))
                }
            }

            if !historyRequested {
                Button(localized("loadHistory")) {
                    historyRequested = true
                    historyRevision = 1
                }
                .controlSize(.small)
            } else if let historyError {
                VStack(alignment: .leading, spacing: 6) {
                    Text(localized(historyError.rawValue))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                    Button(localized("retry")) {
                        historyRevision += 1
                    }
                    .controlSize(.mini)
                }
            } else if let history {
                if history.isEmpty {
                    Text(localized("emptyHistory"))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(Array(history.enumerated()), id: \.element.id) { index, entry in
                        HelmHistoryRow(entry: entry, isCurrent: entry.uid == release.uid)
                        if index < history.count - 1 {
                            Divider()
                        }
                    }
                }
            } else if loadingHistory {
                Text(localized("loadingHistory"))
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
    }
}

private struct HelmHistoryRow: View {
    let entry: HelmRelease
    let isCurrent: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Circle()
                    .fill(helmStatusColor(entry.status))
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text("#\(entry.revision)")
                    .font(.system(.callout, design: .monospaced).weight(isCurrent ? .semibold : .regular))
                Text(entry.status.isEmpty ? "—" : entry.status)
                    .font(.caption)
                    .foregroundStyle(isCurrent ? .primary : .secondary)
                if isCurrent {
                    Text("· \(localized("currentRevision"))")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
                Spacer(minLength: 4)
                Text(isoAgeText(entry.updated))
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .help(formatISODate(entry.updated) ?? entry.updated)
            }
            let chartText = [entry.chartDisplay, entry.appVersion].filter { !$0.isEmpty }.joined(separator: " · ")
            if !chartText.isEmpty {
                Text(chartText)
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .padding(.leading, 13)
            }
        }
        .padding(.vertical, 2)
    }
}

// MARK: - GitOps Controls, Availability, Banner, Table & Inspector

enum GitOpsEmptyKind: Equatable, Sendable {
    case readFailed
    case notInstalled
    case providerNotInstalled
    case empty
}

struct GitOpsAvailability: Equatable, Sendable {
    let provider: String
    let installed: [String]
    let issues: [GitOpsIssue]
    let hasVisibleItems: Bool
    let hasTotalItemsForProvider: Bool

    static func provider(forKind kind: String) -> String? {
        switch kind.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "application":
            return "Argo CD"
        case "kustomization", "helmrelease", "gitrepository":
            return "Flux"
        default:
            return nil
        }
    }

    static func matchesProvider(_ kind: String, provider: String) -> Bool {
        let selected = provider.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !selected.isEmpty else { return true }
        return Self.provider(forKind: kind) == selected
    }

    /// True when no items exist for the selected provider and every installed
    /// kind relevant to that provider (or discovery itself when nothing is
    /// installed) reported an issue.
    var isTotalReadFailure: Bool {
        guard !hasTotalItemsForProvider, !issues.isEmpty else { return false }
        if installed.isEmpty {
            return true
        }
        let installedKeys = Set(
            installed
                .map { $0.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
                .filter { !$0.isEmpty }
        )
        let failedKeys = Set(
            issues
                .map { $0.kind.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
                .filter { !$0.isEmpty }
        )
        guard !installedKeys.isEmpty else { return true }
        return installedKeys.isSubset(of: failedKeys)
    }

    var emptyKind: GitOpsEmptyKind {
        if isTotalReadFailure {
            return .readFailed
        }
        if installed.isEmpty {
            return provider.isEmpty ? .notInstalled : .providerNotInstalled
        }
        return .empty
    }

    static func evaluate(
        result: GitOpsResult?,
        provider: String,
        visibleCount: Int
    ) -> GitOpsAvailability {
        let selected = provider.trimmingCharacters(in: .whitespacesAndNewlines)
        let rawInstalled = result?.installed ?? []
        let rawIssues = result?.issues ?? []
        let rawItems = result?.items ?? []

        var seenInstalled = Set<String>()
        var filteredInstalled: [String] = []
        for entry in rawInstalled {
            let trimmed = entry.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else { continue }
            guard matchesProvider(trimmed, provider: selected) else { continue }
            if seenInstalled.insert(trimmed.lowercased()).inserted {
                filteredInstalled.append(trimmed)
            }
        }

        let filteredIssues = rawIssues.filter { issue in
            guard !selected.isEmpty else { return true }
            return matchesProvider(issue.kind, provider: selected)
        }

        let hasTotalItems = rawItems.contains { item in
            guard !selected.isEmpty else { return true }
            return item.provider == selected || matchesProvider(item.kind, provider: selected)
        }

        return GitOpsAvailability(
            provider: selected,
            installed: filteredInstalled,
            issues: filteredIssues,
            hasVisibleItems: visibleCount > 0,
            hasTotalItemsForProvider: hasTotalItems
        )
    }
}

struct GitOpsFilterBar: View {
    @Binding var provider: String
    let installed: [String]
    let hasLoaded: Bool

    var body: some View {
        HStack(spacing: 10) {
            Picker(localized("provider"), selection: $provider) {
                Text(localized("gitOpsAllProviders")).tag("")
                Text("Argo CD").tag("Argo CD")
                Text("Flux").tag("Flux")
            }
            .pickerStyle(.menu)
            .controlSize(.small)
            .fixedSize()

            Spacer(minLength: 4)

            if hasLoaded && !installed.isEmpty {
                Text(installed.joined(separator: ", "))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .help(installed.joined(separator: ", "))
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
    }
}

struct GitOpsIssuesBanner: View {
    let issues: [GitOpsIssue]

    private var grouped: [(code: String, kinds: [String])] {
        var map: [String: [String]] = [:]
        var order: [String] = []
        for issue in issues {
            let code = issue.code.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
            let key = code.isEmpty ? "UNKNOWN" : code
            let kind = issue.kind.trimmingCharacters(in: .whitespacesAndNewlines)
            if map[key] == nil {
                map[key] = []
                order.append(key)
            }
            if !kind.isEmpty && !(map[key]?.contains(kind) ?? false) {
                map[key]?.append(kind)
            }
        }
        return order.map { ($0, map[$0] ?? []) }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            ForEach(grouped, id: \.code) { group in
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Image(systemName: "exclamationmark.triangle")
                        .font(.caption)
                        .foregroundStyle(.orange)
                        .accessibilityHidden(true)
                    Text(group.code)
                        .font(.system(.caption, design: .monospaced).weight(.semibold))
                    Text(issueDescription(for: group.code))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    if !group.kinds.isEmpty {
                        Text("(\(group.kinds.joined(separator: ", ")))")
                            .font(.caption)
                            .foregroundStyle(.tertiary)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                    Spacer(minLength: 0)
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
        .background(Color.orange.opacity(0.08))
    }

    private func issueDescription(for code: String) -> String {
        switch code {
        case "FORBIDDEN": return localized("gitOpsIssueForbidden")
        case "DISCOVERY_FAILED": return localized("gitOpsIssueDiscovery")
        case "UNAVAILABLE": return localized("gitOpsIssueUnavailable")
        default: return localized("gitOpsIssueGeneric")
        }
    }
}

struct GitOpsTable: View {
    let items: [GitOpsItem]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [KeyPathComparator(\GitOpsItem.name)]

    private var sortedItems: [GitOpsItem] {
        items.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedItems, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { item in
                HStack(spacing: 5) {
                    Text(item.name)
                        .font(.system(size: 13, weight: .medium))
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .help(item.name)
                    if item.suspended {
                        Image(systemName: "pause.circle")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .help(localized("suspended"))
                            .accessibilityLabel(localized("suspended"))
                    }
                    if item.stale {
                        Image(systemName: "clock.badge.exclamationmark")
                            .font(.caption)
                            .foregroundStyle(.orange)
                            .help(localized("stale"))
                            .accessibilityLabel(localized("stale"))
                    }
                }
            }
            .width(min: 130, ideal: 176)

            TableColumn(localized("provider"), value: \.provider) { item in
                Text(item.provider.isEmpty ? "—" : item.provider)
                    .font(.system(size: 12.5))
                    .foregroundStyle(item.provider.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
            }
            .width(min: 68, ideal: 80)

            TableColumn(localized("sync"), value: \.sync) { item in
                ResourceStatusLabel(
                    status: item.sync,
                    colorOverride: gitOpsStatusColor(item.sync)
                )
            }
            .width(min: 76, ideal: 94)

            TableColumn(localized("health"), value: \.health) { item in
                ResourceStatusLabel(
                    status: item.health,
                    colorOverride: gitOpsStatusColor(item.health)
                )
            }
            .width(min: 78, ideal: 96)

            TableColumn(localized("ready"), value: \.ready) { item in
                ResourceStatusLabel(
                    status: item.ready,
                    colorOverride: gitOpsStatusColor(item.ready)
                )
            }
            .width(min: 64, ideal: 78)

            TableColumn(localized("revision"), value: \.revision) { item in
                monospacedCell(shortenGitRevision(item.revision))
            }
            .width(min: 78, ideal: 96)

            TableColumn(localized("updated"), value: \.updatedSortKey) { item in
                isoAgeCell(item.updated)
            }
            .width(min: 54, ideal: 66)

            TableColumn(localized("kind"), value: \.kind) { item in
                Text(item.kind.isEmpty ? "—" : item.kind)
                    .font(.system(size: 12.5))
                    .foregroundStyle(item.kind.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }
            .width(min: 86, ideal: 112)

            TableColumn("Namespace", value: \.namespace) { item in
                Text(item.namespace.isEmpty ? "—" : item.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(item.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(item.namespace)
            }
            .width(min: 82, ideal: 116)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: items,
            name: \.name,
            copyTitle: localized("copyGitOpsName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct GitOpsInspector: View {
    let item: GitOpsItem

    private var primaryStatus: String {
        if !item.health.isEmpty { return item.health }
        if !item.sync.isEmpty { return item.sync }
        return item.ready
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                InspectorHeader(
                    name: item.name,
                    status: primaryStatus,
                    subtitle: [item.provider, item.kind, item.namespace].filter { !$0.isEmpty }.joined(separator: " · "),
                    copyTitle: localized("copyGitOpsName"),
                    statusColor: gitOpsStatusColor(primaryStatus)
                )

                if item.suspended || item.stale {
                    HStack(spacing: 12) {
                        if item.suspended {
                            Label(localized("suspended"), systemImage: "pause.circle")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        if item.stale {
                            Label(localized("stale"), systemImage: "clock.badge.exclamationmark")
                                .font(.caption)
                                .foregroundStyle(.orange)
                        }
                    }
                }

                Divider()

                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("provider"), item.provider)
                    InspectorFieldRow(localized("kind"), item.kind)
                    InspectorFieldRow(localized("sync"), item.sync)
                    InspectorFieldRow(localized("health"), item.health)
                    InspectorFieldRow(localized("ready"), item.ready)
                    InspectorFieldRow(localized("suspended"), localized(item.suspended ? "yes" : "no"))
                    InspectorFieldRow(localized("stale"), localized(item.stale ? "yes" : "no"))
                    InspectorFieldRow(localized("revision"), item.revision)
                    InspectorFieldRow(localized("source"), item.source)
                    InspectorFieldRow(localized("path"), item.path)
                    InspectorFieldRow(localized("destination"), item.destination)
                    InspectorFieldRow(localized("project"), item.project)
                    InspectorFieldRow(localized("updated"), formatISODate(item.updated) ?? item.updated)
                    InspectorFieldRow("UID", item.uid)
                    InspectorFieldRow("ResourceVersion", item.resourceVersion)
                }

                Divider().padding(.vertical, 2)
                VStack(alignment: .leading, spacing: 8) {
                    Text(localized("conditions"))
                        .fontWeight(.semibold)
                    if item.conditions.isEmpty {
                        Text("—")
                            .font(.system(.callout, design: .monospaced))
                            .foregroundStyle(.secondary)
                    } else {
                        ForEach(Array(item.conditions.enumerated()), id: \.offset) { index, condition in
                            GitOpsConditionRow(condition: condition)
                            if index < item.conditions.count - 1 {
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

private struct GitOpsConditionRow: View {
    let condition: GitOpsCondition

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 6) {
                Circle()
                    .fill(gitOpsStatusColor(condition.status))
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text(condition.type.isEmpty ? "Condition" : condition.type)
                    .font(.system(.callout, design: .monospaced))
                Spacer(minLength: 4)
                Text(condition.status.isEmpty ? "Unknown" : condition.status)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            if !condition.reason.isEmpty {
                Text(condition.reason)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
                    .padding(.leading, 13)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if !condition.updated.isEmpty {
                Text(formatISODate(condition.updated) ?? condition.updated)
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .padding(.leading, 13)
            }
        }
        .padding(.vertical, 2)
    }
}

// MARK: - Helpers

private func helmStatusColor(_ raw: String) -> Color {
    switch raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "deployed":
        return Color(nsColor: .systemGreen)
    case "failed":
        return Color(nsColor: .systemRed)
    case "pending-install", "pending-upgrade", "pending-rollback", "uninstalling":
        return Color(nsColor: .systemOrange)
    default:
        return Color(nsColor: .systemGray)
    }
}

private func gitOpsStatusColor(_ raw: String) -> Color {
    switch raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "healthy", "synced", "true":
        return Color(nsColor: .systemGreen)
    case "degraded", "false", "missing":
        return Color(nsColor: .systemRed)
    case "outofsync", "progressing", "unknown", "suspended", "stale":
        return Color(nsColor: .systemOrange)
    default:
        return Color(nsColor: .systemGray)
    }
}

private func parseISODate(_ raw: String) -> Date? {
    let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return nil }
    let fractional = ISO8601DateFormatter()
    fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    if let date = fractional.date(from: trimmed) { return date }
    let standard = ISO8601DateFormatter()
    standard.formatOptions = [.withInternetDateTime]
    return standard.date(from: trimmed)
}

private func formatISODate(_ raw: String) -> String? {
    parseISODate(raw)?.formatted()
}

private func isoAgeText(_ raw: String) -> String {
    guard let date = parseISODate(raw) else { return "—" }
    return formatCompactAge(createdAt: Int64(date.timeIntervalSince1970))
}

private func isoAgeCell(_ raw: String) -> some View {
    let date = parseISODate(raw)
    let text = date.map { formatCompactAge(createdAt: Int64($0.timeIntervalSince1970)) } ?? "—"
    return Text(text)
        .font(.system(size: 12, design: .monospaced))
        .foregroundStyle(date == nil ? .tertiary : .secondary)
        .lineLimit(1)
        .help(date?.formatted() ?? "")
        .frame(maxWidth: .infinity, alignment: .trailing)
}

private func shortenGitRevision(_ raw: String) -> String {
    let value = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !value.isEmpty else { return "" }
    if value.count >= 12 && value.count <= 64 && value.allSatisfy({ $0.isHexDigit }) {
        return String(value.prefix(8))
    }
    return value
}

private extension HelmRelease {
    var chartDisplay: String {
        if chart.isEmpty { return chartVersion }
        if chartVersion.isEmpty { return chart }
        return "\(chart)-\(chartVersion)"
    }

    var updatedSortKey: Int64 {
        Int64(parseISODate(updated)?.timeIntervalSince1970 ?? 0)
    }
}

private extension GitOpsItem {
    var updatedSortKey: Int64 {
        Int64(parseISODate(updated)?.timeIntervalSince1970 ?? 0)
    }
}
