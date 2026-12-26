import Foundation
import SwiftUI

// Units verified against internal/kube/resource_metrics.go:
// - CPU usage value is in cores (divided by 1).
// - Memory usage value is in MiB (divided by 1024 * 1024).
// - Node percentage is relative to Node status.allocatable.
// - Pod container percentage is relative to container resources.limits.
// - Pod total has no overall percentage by design.

private struct MetricsRequestKey: Hashable {
    let connectionID: UUID?
    let contextName: String?
    let reference: ResourceReference
    let lastRefresh: Date?
    let revision: Int
}

struct ResourceMetricsView: View {
    let session: Session
    let reference: ResourceReference

    @ViewState private var revision = 0
    @ViewState private var loading = false
    @ViewState private var loadedKey: MetricsRequestKey?
    @ViewState private var metrics: ResourceMetrics?
    @ViewState private var errorKey: MetricsRequestKey?
    @ViewState private var error: BridgeError?

    private var currentKey: MetricsRequestKey {
        MetricsRequestKey(
            connectionID: session.connection?.id,
            contextName: session.context?.name,
            reference: reference,
            lastRefresh: session.updatedAt,
            revision: revision
        )
    }

    private var isNode: Bool {
        reference.resource == "nodes"
    }

    private var activeMetrics: ResourceMetrics? {
        guard loadedKey == currentKey else { return nil }
        return metrics
    }

    private var activeError: BridgeError? {
        guard errorKey == currentKey else { return nil }
        return error
    }

    var body: some View {
        let key = currentKey
        let currentMetrics = activeMetrics
        let currentError = activeError
        VStack(spacing: 0) {
            metricsToolbar(metrics: currentMetrics)
            Divider()
            metricsBody(metrics: currentMetrics, error: currentError)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .task(id: key) {
            await loadMetrics(for: key)
        }
    }

    private func metricsToolbar(metrics: ResourceMetrics?) -> some View {
        HStack(spacing: 8) {
            if let metrics {
                Text(String(format: localized("metricsWindowLabel"), metrics.window.isEmpty ? "—" : metrics.window))
                    .font(.caption)
                    .monospacedDigit()
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            } else {
                Text(localized("metrics"))
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Spacer(minLength: 4)
            if loading && metrics != nil {
                ProgressView().controlSize(.small)
            }
            Button {
                revision += 1
            } label: {
                Label(localized("refresh"), systemImage: "arrow.clockwise")
            }
            .labelStyle(.iconOnly)
            .buttonStyle(.borderless)
            .disabled(loading)
            .help(localized("refresh"))
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
    }

    @ViewBuilder
    private func metricsBody(metrics: ResourceMetrics?, error: BridgeError?) -> some View {
        if let error {
            MetricsErrorView(error: error, loading: loading) {
                revision += 1
            }
        } else if let metrics {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if metrics.partial {
                        MetricsPartialBanner()
                    }

                    MetricsSummarySection(
                        usage: metrics.usage,
                        isNode: isNode
                    )

                    MetricsMetadataSection(metrics: metrics)

                    if !isNode {
                        MetricsContainersSection(containers: metrics.containers ?? [])
                    }

                    Text(localized(isNode ? "metricsUnitsNodeNote" : "metricsUnitsPodNote"))
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(16)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        } else {
            ProgressView(localized("loadingMetrics"))
                .controlSize(.small)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private func loadMetrics(for key: MetricsRequestKey) async {
        loading = true
        metrics = nil
        loadedKey = nil
        error = nil
        errorKey = nil
        defer {
            if !Task.isCancelled && currentKey == key {
                loading = false
            }
        }
        do {
            let sample = try await session.metrics(for: key.reference)
            guard !Task.isCancelled, currentKey == key else { return }
            metrics = sample
            loadedKey = key
        } catch let problem {
            guard !Task.isCancelled, currentKey == key else { return }
            error = problem as? BridgeError ?? .unreachable
            errorKey = key
        }
    }
}

private struct MetricsPartialBanner: View {
    var body: some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: "exclamationmark.triangle")
                .font(.caption)
                .foregroundStyle(.orange)
                .accessibilityHidden(true)
            Text(localized("metricsPartialNotice"))
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(10)
        .background(Color.orange.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
    }
}

private struct MetricsErrorView: View {
    let error: BridgeError
    let loading: Bool
    let onRetry: () -> Void

    private var message: String {
        if error == .notFound {
            return localized("metricsNotAvailable")
        }
        return localized(error.rawValue)
    }

    private var symbol: String {
        if error == .notFound { return "chart.bar.xaxis" }
        return "exclamationmark.triangle"
    }

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: symbol)
                .font(.title3)
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            if error == .notFound {
                Text(localized("metricsNotAvailableTitle"))
                    .font(.headline)
            }
            Text(message)
                .font(.callout)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
            Button(localized("retry"), action: onRetry)
                .controlSize(.small)
                .disabled(loading)
                .padding(.top, 2)
        }
        .padding(20)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

private struct MetricsSummarySection: View {
    let usage: ResourceUsage
    let isNode: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text(localized(isNode ? "metricsNodeUsage" : "metricsPodTotal"))
                .fontWeight(.semibold)

            MetricValueCard(
                title: localized("cpu"),
                valueText: formatMetricCPU(usage.cpu),
                detailText: rawMetricCPUHelp(usage.cpu),
                percent: usage.cpu?.percent,
                percentLabelKey: isNode ? "metricsPercentAllocatable" : "metricsPercentLimit"
            )

            MetricValueCard(
                title: localized("memory"),
                valueText: formatMetricMemory(usage.memory),
                detailText: rawMetricMemoryHelp(usage.memory),
                percent: usage.memory?.percent,
                percentLabelKey: isNode ? "metricsPercentAllocatable" : "metricsPercentLimit"
            )
        }
    }
}

private struct MetricValueCard: View {
    let title: String
    let valueText: String
    let detailText: String?
    let percent: Double?
    let percentLabelKey: String

    private var tintColor: Color {
        guard let percent else { return .accentColor }
        if percent >= 90 { return Color(nsColor: .systemRed) }
        if percent >= 75 { return Color(nsColor: .systemOrange) }
        return Color(nsColor: .systemGreen)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .firstTextBaseline) {
                Text(title)
                    .font(.callout)
                    .foregroundStyle(.secondary)
                Spacer(minLength: 4)
                Text(valueText)
                    .font(.system(.callout, design: .monospaced).weight(.semibold))
                    .foregroundStyle(valueText == "—" ? .tertiary : .primary)
                    .textSelection(.enabled)
                    .help(detailText ?? "")
            }

            if let percent {
                ProgressView(value: min(max(percent, 0), 100), total: 100)
                    .tint(tintColor)
                    .controlSize(.small)
                HStack {
                    Text(String(format: localized(percentLabelKey), percent))
                        .font(.caption2)
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                    Spacer(minLength: 0)
                }
            }
        }
        .padding(10)
        .background(Color.secondary.opacity(0.06), in: RoundedRectangle(cornerRadius: 6))
    }
}

private struct MetricsMetadataSection: View {
    let metrics: ResourceMetrics

    private var formattedTimestamp: String {
        guard let date = parseMonitoringRFC3339(metrics.timestamp) else {
            return metrics.timestamp.isEmpty ? "—" : metrics.timestamp
        }
        return date.formatted()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            InspectorFieldRow(localized("metricsSampleTime"), formattedTimestamp)
            InspectorFieldRow(localized("metricsWindow"), metrics.window.isEmpty ? "—" : metrics.window)
        }
    }
}

private struct MetricsContainersSection: View {
    let containers: [ResourceUsage]

    private var sortedContainers: [ResourceUsage] {
        containers.sorted { ($0.name ?? "") < ($1.name ?? "") }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Divider().padding(.vertical, 2)
            Text(localized("containers"))
                .fontWeight(.semibold)

            if sortedContainers.isEmpty {
                Text(localized("metricsNoContainers"))
                    .font(.caption)
                    .foregroundStyle(.secondary)
            } else {
                ForEach(Array(sortedContainers.enumerated()), id: \.offset) { index, container in
                    ContainerMetricsRow(usage: container)
                    if index < sortedContainers.count - 1 {
                        Divider()
                    }
                }
            }
        }
    }
}

private struct ContainerMetricsRow: View {
    let usage: ResourceUsage

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(usage.name?.isEmpty == false ? (usage.name ?? "") : "—")
                .font(.system(.callout, design: .monospaced).weight(.medium))
                .textSelection(.enabled)
                .lineLimit(1)
                .truncationMode(.middle)

            compactMetricLine(
                title: localized("cpu"),
                valueText: formatMetricCPU(usage.cpu),
                helpText: rawMetricCPUHelp(usage.cpu),
                percent: usage.cpu?.percent
            )

            compactMetricLine(
                title: localized("memory"),
                valueText: formatMetricMemory(usage.memory),
                helpText: rawMetricMemoryHelp(usage.memory),
                percent: usage.memory?.percent
            )
        }
        .padding(.vertical, 2)
    }

    private func compactMetricLine(
        title: String,
        valueText: String,
        helpText: String?,
        percent: Double?
    ) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            HStack(spacing: 6) {
                Text(title)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .frame(width: 58, alignment: .leading)
                Text(valueText)
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(valueText == "—" ? .tertiary : .primary)
                    .help(helpText ?? "")
                Spacer(minLength: 4)
                if let percent {
                    Text(String(format: "%.1f%%", percent))
                        .font(.system(.caption2, design: .monospaced))
                        .foregroundStyle(percentColor(percent))
                }
            }
            if let percent {
                ProgressView(value: min(max(percent, 0), 100), total: 100)
                    .tint(percentColor(percent))
                    .controlSize(.mini)
            }
        }
    }

    private func percentColor(_ percent: Double) -> Color {
        if percent >= 90 { return Color(nsColor: .systemRed) }
        if percent >= 75 { return Color(nsColor: .systemOrange) }
        return Color(nsColor: .systemGreen)
    }
}

// MARK: - Metrics Unit Formatters (verified from internal/kube/resource_metrics.go)

func formatMetricCPU(_ usage: UsageValue?) -> String {
    guard let usage else { return "—" }
    let cores = usage.value
    guard cores.isFinite && cores >= 0 else { return "—" }
    if cores == 0 {
        return "0 m"
    }
    if cores < 1.0 {
        let millicores = cores * 1000.0
        if millicores < 1.0 {
            return String(format: "%.1f m", millicores)
        }
        return String(format: "%.0f m", millicores)
    }
    return String(format: "%.2f cores", cores)
}

func rawMetricCPUHelp(_ usage: UsageValue?) -> String? {
    guard let usage, usage.value.isFinite, usage.value >= 0 else { return nil }
    return String(format: "%.4f cores", usage.value)
}

func formatMetricMemory(_ usage: UsageValue?) -> String {
    guard let usage else { return "—" }
    let mib = usage.value
    guard mib.isFinite && mib >= 0 else { return "—" }
    if mib == 0 {
        return "0 MiB"
    }
    if mib >= 1024.0 {
        return String(format: "%.2f GiB", mib / 1024.0)
    }
    if mib < 1.0 {
        return String(format: "%.0f KiB", mib * 1024.0)
    }
    return String(format: "%.1f MiB", mib)
}

func rawMetricMemoryHelp(_ usage: UsageValue?) -> String? {
    guard let usage, usage.value.isFinite, usage.value >= 0 else { return nil }
    return String(format: "%.2f MiB", usage.value)
}
