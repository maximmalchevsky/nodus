import SwiftUI

struct PodInspector: View {
    let session: Session
    let pod: Pod
    let onOpenLogs: (String, Bool) -> Void

    @ViewState private var revision = 0
    @ViewState private var loading = false
    @ViewState private var diagnostics: PodDiagnostics?
    @ViewState private var error: BridgeError?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                VStack(alignment: .leading, spacing: 7) {
                    HStack(alignment: .top) {
                        Text(pod.name).font(.headline).textSelection(.enabled)
                            .lineLimit(3).truncationMode(.middle).help(pod.name)
                        Spacer(minLength: 4)
                        ResourceCopyButton(value: pod.name, title: localized("copyName"))
                    }
                    HStack(spacing: 6) {
                        Circle().fill(Color(nsColor: PodStatusTone.classify(pod.status).color))
                            .frame(width: 8, height: 8).accessibilityHidden(true)
                        Text(pod.status.isEmpty ? "—" : pod.status)
                        Text("·").accessibilityHidden(true)
                        Text(pod.namespace).lineLimit(1).truncationMode(.middle).textSelection(.enabled)
                    }
                    .font(.callout).foregroundStyle(.secondary)
                }
                Divider()
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("ready"), "\(pod.ready)/\(pod.total)")
                    InspectorFieldRow(localized("restarts"), String(pod.restarts))
                    InspectorFieldRow(localized("node"), pod.node)
                    InspectorFieldRow("IP", pod.ip)
                    if pod.createdAt > 0 {
                        InspectorFieldRow(
                            localized("created"),
                            Date(timeIntervalSince1970: TimeInterval(pod.createdAt)).formatted()
                        )
                    }
                    InspectorFieldRow("UID", pod.uid)
                    Divider().padding(.vertical, 4)
                    PodDiagnosticsSection(
                        pod: pod,
                        diagnostics: diagnostics,
                        loading: loading,
                        error: error,
                        onRetry: { revision += 1 },
                        onOpenLogs: onOpenLogs
                    )
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(16)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .task(id: "\(pod.uid)|\(revision)") {
            loading = true
            diagnostics = nil
            error = nil
            defer {
                if !Task.isCancelled { loading = false }
            }
            do {
                let result = try await session.podDiagnostics(for: pod)
                guard !Task.isCancelled else { return }
                diagnostics = result
            } catch let problem {
                guard !Task.isCancelled else { return }
                error = problem as? BridgeError ?? .unreachable
            }
        }
    }
}

struct PodLogView: View {
    let session: Session
    let pod: Pod
    @Binding var selected: String
    @Binding var previous: Bool

    @ViewState private var revision = 0
    @ViewState private var loading = false
    @ViewState private var response: Response?
    @ViewState private var error: BridgeError?
    @ViewState private var loadedKey: String?

    private var container: String {
        if !selected.isEmpty {
            return selected
        }
        return pod.containers.first ?? ""
    }

    private var requestKey: String {
        "\(pod.uid)|\(container)|\(previous)|\(revision)"
    }

    private var activeResponse: Response? {
        loadedKey == requestKey ? response : nil
    }

    private var activeError: BridgeError? {
        loadedKey == requestKey ? error : nil
    }

    var body: some View {
        let currentKey = requestKey
        let shownResponse = activeResponse
        let shownError = activeError
        let pickerContainers = pod.containers.contains(container) || container.isEmpty
            ? pod.containers
            : [container] + pod.containers

        VStack(alignment: .leading, spacing: 10) {
            if container.isEmpty {
                ContentUnavailableView(localized("emptyLogs"), systemImage: "doc.plaintext")
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                Picker(localized("logs"), selection: $previous) {
                    Text(localized("currentLogs")).tag(false)
                    Text(localized("previousLogs")).tag(true)
                }
                .labelsHidden()
                .pickerStyle(.segmented)
                .controlSize(.small)

                HStack {
                    Picker(localized("containers"), selection: Binding(
                        get: { container },
                        set: { selected = $0 }
                    )) {
                        ForEach(pickerContainers, id: \.self) { Text($0).tag($0) }
                    }
                    .labelsHidden()
                    if let text = shownResponse?.logs, !text.isEmpty {
                        ResourceCopyButton(value: text, title: localized("copyLogs"))
                    }
                    Button { revision += 1 } label: {
                        Label(localized("refresh"), systemImage: "arrow.clockwise")
                    }
                    .labelStyle(.iconOnly)
                    .disabled(loading && shownResponse == nil && shownError == nil)
                    .help(localized("refresh"))
                }

                Group {
                    if let shownError {
                        VStack(spacing: 10) {
                            Text(logErrorMessage(for: shownError))
                                .font(.callout)
                                .foregroundStyle(.secondary)
                                .multilineTextAlignment(.center)
                                .textSelection(.enabled)
                            Button(localized("retry")) {
                                revision += 1
                            }
                            .controlSize(.small)
                        }
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                    } else if let shownResponse {
                        if let text = shownResponse.logs, !text.isEmpty {
                            MonospacedReadOnlyText(text: text)
                            Text(footerText(truncated: shownResponse.truncated == true))
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        } else {
                            ContentUnavailableView(
                                localized(previous ? "emptyPreviousLogs" : "emptyLogs"),
                                systemImage: "doc.plaintext"
                            )
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                        }
                    } else {
                        ProgressView()
                            .controlSize(.small)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                .task(id: currentKey) {
                    loading = true
                    response = nil
                    error = nil
                    loadedKey = nil
                    defer {
                        if !Task.isCancelled { loading = false }
                    }
                    do {
                        let output = try await session.logs(for: pod, container: container, previous: previous)
                        guard !Task.isCancelled else { return }
                        response = output
                        loadedKey = currentKey
                    } catch let problem {
                        guard !Task.isCancelled else { return }
                        error = problem as? BridgeError ?? .unreachable
                        loadedKey = currentKey
                    }
                }
            }
        }
    }

    private func logErrorMessage(for error: BridgeError) -> String {
        if error.rawValue == "previousLogsMissing" {
            return localized("previousLogsMissing")
        }
        if error == .invalidRequest {
            return localized("logsUnavailable")
        }
        return localized(error.rawValue)
    }

    private func footerText(truncated: Bool) -> String {
        if previous {
            return localized(truncated ? "previousLogLimit" : "previousTail")
        }
        return localized(truncated ? "logLimit" : "tail")
    }
}

struct MonospacedReadOnlyText: NSViewRepresentable {
    let text: String
    var findTrigger: Int = 0

    func makeCoordinator() -> Coordinator {
        Coordinator()
    }

    func makeNSView(context: Context) -> NSScrollView {
        let scroll = NSTextView.scrollableTextView()
        guard let view = scroll.documentView as? NSTextView else { return scroll }
        view.isEditable = false
        view.isSelectable = true
        view.isRichText = false
        view.usesFindBar = true
        view.isIncrementalSearchingEnabled = true
        view.font = .monospacedSystemFont(ofSize: 12, weight: .regular)
        view.drawsBackground = false
        scroll.drawsBackground = false
        view.textContainerInset = NSSize(width: 0, height: 6)
        view.textContainer?.lineFragmentPadding = 0
        view.string = text
        context.coordinator.lastFindTrigger = findTrigger
        return scroll
    }

    func updateNSView(_ scroll: NSScrollView, context: Context) {
        guard let view = scroll.documentView as? NSTextView else { return }
        if view.string != text {
            view.string = text
        }
        if context.coordinator.lastFindTrigger != findTrigger {
            context.coordinator.lastFindTrigger = findTrigger
            view.window?.makeFirstResponder(view)
            let item = NSMenuItem()
            item.tag = NSTextFinder.Action.showFindInterface.rawValue
            view.performTextFinderAction(item)
        }
    }

    @MainActor
    final class Coordinator {
        var lastFindTrigger = 0
    }
}
