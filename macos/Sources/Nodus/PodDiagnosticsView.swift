import SwiftUI

struct PodDiagnosticsSection: View {
    let pod: Pod
    let diagnostics: PodDiagnostics?
    let loading: Bool
    let error: BridgeError?
    let onRetry: () -> Void
    let onOpenLogs: (String, Bool) -> Void

    private var sortedContainers: [PodContainerDiagnostic] {
        guard let containers = diagnostics?.containers else { return [] }
        return containers.sorted { lhs, rhs in
            if lhs.isInit != rhs.isInit { return lhs.isInit }
            return false
        }
    }

    private var runningInitContainerName: String? {
        sortedContainers.first { $0.isInit && $0.state.lowercased() == "running" }?.name
    }

    private var nextSteps: [String] {
        guard let diagnostics else { return [] }
        return PodDiagnosticGuidance.nextSteps(
            for: diagnostics,
            runningInitContainer: runningInitContainerName
        )
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            if let diagnostics, !diagnostics.reason.isEmpty {
                InspectorFieldRow(localized("reason"), diagnostics.reason)
            }

            if !nextSteps.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    Text(localized("diagnostics"))
                        .fontWeight(.semibold)
                    ForEach(Array(nextSteps.enumerated()), id: \.offset) { _, step in
                        HStack(alignment: .top, spacing: 6) {
                            Image(systemName: "arrow.turn.down.right")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .padding(.top, 2)
                                .accessibilityHidden(true)
                            Text(step)
                                .font(.callout)
                                .foregroundStyle(.secondary)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }
                }
            }

            if let conditions = diagnostics?.conditions, !conditions.isEmpty {
                Divider().padding(.vertical, 2)
                VStack(alignment: .leading, spacing: 8) {
                    Text(localized("conditions"))
                        .fontWeight(.semibold)
                    ForEach(Array(conditions.enumerated()), id: \.offset) { _, condition in
                        PodConditionRow(condition: condition)
                    }
                }
            }

            Divider().padding(.vertical, 2)

            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 6) {
                    Text(localized("containers"))
                        .fontWeight(.semibold)
                    Spacer(minLength: 4)
                    if loading {
                        ProgressView()
                            .controlSize(.small)
                            .accessibilityLabel(localized("loadingDiagnostics"))
                    }
                    Button(action: onRetry) {
                        Label(localized("refresh"), systemImage: "arrow.clockwise")
                    }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
                    .disabled(loading)
                    .help(localized("refresh"))
                }

                if let error, diagnostics == nil {
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(localized(error.rawValue))
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                        Spacer(minLength: 4)
                        Button(localized("retry"), action: onRetry)
                            .controlSize(.mini)
                    }
                }

                if !sortedContainers.isEmpty {
                    ForEach(Array(sortedContainers.enumerated()), id: \.offset) { index, container in
                        PodContainerDiagnosticRow(
                            container: container,
                            canOpenLogs: pod.containers.contains(container.name) || container.isInit,
                            onOpenLogs: onOpenLogs
                        )
                        if index < sortedContainers.count - 1 {
                            Divider()
                        }
                    }
                } else {
                    ForEach(pod.containers, id: \.self) { name in
                        HStack {
                            Text(name)
                                .font(.system(.callout, design: .monospaced))
                                .textSelection(.enabled)
                            Spacer()
                            Button {
                                onOpenLogs(name, false)
                            } label: {
                                Label(localized("logs") + " · " + name, systemImage: "text.alignleft")
                            }
                            .labelStyle(.iconOnly)
                            .buttonStyle(.borderless)
                            .help(localized("logs") + " · " + name)
                        }
                    }
                }
            }
        }
    }
}

private struct PodConditionRow: View {
    let condition: PodConditionDiagnostic

    private var color: Color {
        switch condition.status.lowercased() {
        case "true": return Color(nsColor: .systemGreen)
        case "false": return Color(nsColor: .systemOrange)
        default: return Color(nsColor: .systemGray)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(spacing: 6) {
                Circle()
                    .fill(color)
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text(condition.type)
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
                    .padding(.leading, 13)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

private struct PodContainerDiagnosticRow: View {
    let container: PodContainerDiagnostic
    let canOpenLogs: Bool
    let onOpenLogs: (String, Bool) -> Void

    private var stateColor: Color {
        let state = container.state.lowercased()
        let reason = container.reason.lowercased()
        if reason == "oomkilled" || reason == "crashloopbackoff" || reason == "errimagepull"
            || reason == "imagepullbackoff" || reason == "invalidimagename"
            || reason == "createcontainerconfigerror" {
            return Color(nsColor: .systemRed)
        }
        if state == "terminated" {
            if let code = container.exitCode, code != 0 {
                return Color(nsColor: .systemRed)
            }
            return Color(nsColor: .systemGray)
        }
        if state == "running" {
            if container.ready == false && !container.isInit {
                return Color(nsColor: .systemOrange)
            }
            return Color(nsColor: .systemGreen)
        }
        if state == "waiting" {
            return Color(nsColor: .systemOrange)
        }
        return Color(nsColor: .systemGray)
    }

    private var hasLastTermination: Bool {
        !container.lastReason.isEmpty || container.lastExitCode != nil || container.lastFinishedAt != nil
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 6) {
                Circle()
                    .fill(stateColor)
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text(container.name)
                    .font(.system(.callout, design: .monospaced).weight(.medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .textSelection(.enabled)
                if container.isInit {
                    Text("init")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 4)
                        .padding(.vertical, 1)
                        .overlay(
                            RoundedRectangle(cornerRadius: 3, style: .continuous)
                                .stroke(Color.secondary.opacity(0.35), lineWidth: 0.5)
                        )
                }
                Spacer(minLength: 4)
                if canOpenLogs {
                    Button {
                        onOpenLogs(container.name, false)
                    } label: {
                        Label(localized("logs") + " · " + container.name, systemImage: "text.alignleft")
                    }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
                    .help(localized("logs") + " · " + container.name)
                }
            }

            HStack(spacing: 8) {
                Text(stateSummary)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                if let ready = container.ready, !container.isInit {
                    Text(ready ? "Ready" : "NotReady")
                        .font(.caption)
                        .foregroundStyle(ready ? Color.secondary : Color.orange)
                }
                if let restarts = container.restarts, restarts > 0 {
                    Text("\(localized("restarts")): \(restarts)")
                        .font(.caption)
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                }
            }
            .padding(.leading, 13)

            if hasLastTermination {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(lastTerminationSummary)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                    Spacer(minLength: 4)
                    if canOpenLogs {
                        Button(localized("previousLogs")) {
                            onOpenLogs(container.name, true)
                        }
                        .buttonStyle(.link)
                        .font(.caption)
                    }
                }
                .padding(.leading, 13)
            }
        }
        .padding(.vertical, 2)
    }

    private var stateSummary: String {
        var parts: [String] = [container.state.isEmpty ? "Unknown" : container.state]
        if !container.reason.isEmpty {
            parts.append(container.reason)
        }
        if let code = container.exitCode {
            parts.append("exit \(code)")
        }
        return parts.joined(separator: " · ")
    }

    private var lastTerminationSummary: String {
        var parts: [String] = [localized("lastTermination")]
        parts.append(container.lastReason.isEmpty ? "Terminated" : container.lastReason)
        if let code = container.lastExitCode {
            parts.append("exit \(code)")
        }
        if let finishedAt = container.lastFinishedAt, finishedAt > 0 {
            parts.append(Date(timeIntervalSince1970: TimeInterval(finishedAt)).formatted())
        }
        return parts.joined(separator: " · ")
    }
}

private enum PodDiagnosticGuidance {
    static func nextSteps(for diagnostics: PodDiagnostics, runningInitContainer: String?) -> [String] {
        var steps: [String] = []
        func add(_ step: String) {
            if !steps.contains(step) { steps.append(step) }
        }

        if diagnostics.reason == "Evicted" {
            add(localized("diagEvicted"))
        }

        for condition in diagnostics.conditions {
            if condition.type == "PodScheduled",
               condition.status == "False",
               condition.reason == "Unschedulable" {
                add(localized("diagUnschedulable"))
            }
        }

        for container in diagnostics.containers {
            let hasLast = !container.lastReason.isEmpty || container.lastExitCode != nil || container.lastFinishedAt != nil
            switch container.state {
            case "Waiting":
                switch container.reason {
                case "CrashLoopBackOff":
                    if container.lastReason == "OOMKilled" {
                        add(localized("diagOOMKilled"))
                    } else if container.lastExitCode == 137 {
                        add(localized("diagExit137"))
                    } else if hasLast {
                        add(localized("diagCrashLoopPrevious"))
                    } else {
                        add(localized("diagCrashLoopEvents"))
                    }
                case "ErrImagePull", "ImagePullBackOff":
                    add(localized("diagImagePull"))
                case "InvalidImageName":
                    add(localized("diagInvalidImage"))
                case "CreateContainerConfigError":
                    add(localized("diagConfigError"))
                case "ContainerCreating":
                    add(localized("diagContainerCreating"))
                case "PodInitializing":
                    if let runningInitContainer {
                        add(String(format: localized("diagPodInitializing"), runningInitContainer))
                    }
                default:
                    break
                }
            case "Terminated":
                if container.reason == "OOMKilled" {
                    add(localized("diagOOMKilled"))
                } else if container.exitCode == 137 {
                    add(localized("diagExit137"))
                } else if let code = container.exitCode, code != 0 {
                    add(localized(container.isInit ? "diagInitStopped" : "diagTerminated"))
                }
            case "Running":
                if container.ready == false && !container.isInit {
                    add(localized("diagNotReady"))
                }
            default:
                break
            }
        }

        return steps
    }
}
