import AppKit
import SwiftUI

enum InspectorTab: String, Hashable, Sendable {
    case overview
    case logs
    case metrics
    case yaml
    case events

    var title: String {
        switch self {
        case .overview: return localized("overview")
        case .logs: return localized("logs")
        case .metrics: return localized("metrics")
        case .yaml: return localized("yaml")
        case .events: return localized("events")
        }
    }
}

private struct InspectorSelectionKey: Hashable {
    let connectionID: UUID?
    let contextName: String?
    let resource: ResourceKind
    let selection: String?
    let reference: ResourceReference?
}

struct ResourceInspectorShell: View {
    let session: Session
    var onBrowseDiscovery: (DiscoveredResource) -> Void = { _ in }
    @ViewState private var tab: InspectorTab = .overview
    @ViewState private var tabOwnerKey: InspectorSelectionKey?
    @ViewState private var selectedContainer = ""
    @ViewState private var logsPrevious = false

    private var availableTabs: [InspectorTab] {
        switch session.resource {
        case .pods:
            return [.overview, .logs, .metrics, .yaml, .events]
        case .nodes:
            return [.overview, .metrics, .yaml, .events]
        case .events:
            return [.overview, .yaml]
        default:
            return [.overview, .yaml, .events]
        }
    }

    private var selectionKey: InspectorSelectionKey {
        InspectorSelectionKey(
            connectionID: session.connection?.id,
            contextName: session.context?.name,
            resource: session.resource,
            selection: session.selection,
            reference: session.selectedReference
        )
    }

    private func activeTab(for key: InspectorSelectionKey) -> InspectorTab {
        guard tabOwnerKey == key else { return .overview }
        return availableTabs.contains(tab) ? tab : .overview
    }

    var body: some View {
        if session.resource == .helm {
            if let release = session.selectedHelm {
                HelmInspector(session: session, release: release)
                    .id("\(session.connection?.id.uuidString ?? "")|\(session.context?.name ?? "")|\(release.uid)|\(release.resourceVersion)")
            }
        } else if session.resource == .gitOps {
            if let item = session.selectedGitOps {
                GitOpsInspector(item: item)
                    .id(item.uid)
            }
        } else if session.resource == .health {
            if let issue = session.selectedHealthIssue {
                HealthIssueInspector(issue: issue)
                    .id(issue.id)
            } else if let restart = session.selectedHealthRestart {
                HealthRestartInspector(restart: restart)
                    .id(restart.id)
            }
        } else if session.resource == .incidents {
            if let group = session.selectedIncident {
                IncidentInspector(group: group)
                    .id(group.id)
            }
        } else if session.resource == .certificates {
            if let certificate = session.selectedCertificate {
                CertificateInspector(
                    certificate: certificate,
                    ingressStatus: session.certificates?.ingressStatus ?? "complete"
                )
                .id(certificate.id)
            }
        } else if session.resource == .discovery {
            if let item = session.selectedDiscovery {
                DiscoveryInspector(item: item, onBrowse: onBrowseDiscovery)
                    .id(item.id)
            }
        } else if session.resource == .topology {
            if let node = session.selectedTopologyNode {
                TopologyInspector(session: session, node: node)
                    .id(node.uid)
            }
        } else {
            standardInspectorBody
        }
    }

    private var standardInspectorBody: some View {
        let key = selectionKey
        let currentTab = activeTab(for: key)
        return VStack(spacing: 0) {
            Picker(localized("inspector"), selection: Binding(
                get: { currentTab },
                set: { newTab in
                    tabOwnerKey = key
                    tab = newTab
                }
            )) {
                ForEach(availableTabs, id: \.self) { item in
                    Text(item.title).tag(item)
                }
            }
            .labelsHidden()
            .pickerStyle(.segmented)
            .controlSize(.small)
            .padding(.horizontal, 12)
            .padding(.top, 10)
            .padding(.bottom, 8)

            Divider()

            Group {
                switch currentTab {
                case .overview:
                    overviewContent(for: key)
                case .logs:
                    if session.resource == .pods, let pod = session.selected {
                        PodLogView(
                            session: session,
                            pod: pod,
                            selected: $selectedContainer,
                            previous: $logsPrevious
                        )
                        .padding(16)
                        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                        .id(pod.uid)
                    } else {
                        missingReferenceView
                    }
                case .metrics:
                    if (session.resource == .pods || session.resource == .nodes),
                       let reference = session.selectedReference,
                       !reference.uid.isEmpty {
                        ResourceMetricsView(session: session, reference: reference)
                            .id(key)
                    } else {
                        missingReferenceView
                    }
                case .yaml:
                    if let reference = session.selectedReference, !reference.uid.isEmpty {
                        ResourceYAMLView(session: session, reference: reference)
                            .id(reference)
                    } else {
                        missingReferenceView
                    }
                case .events:
                    if let reference = session.selectedReference, !reference.uid.isEmpty {
                        ResourceEventsView(session: session, reference: reference)
                            .id(reference)
                    } else {
                        missingReferenceView
                    }
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        }
        .onChange(of: key) {
            tab = .overview
            tabOwnerKey = nil
            selectedContainer = ""
            logsPrevious = false
        }
    }

    @ViewBuilder
    private func overviewContent(for key: InspectorSelectionKey) -> some View {
        switch session.resource {
        case .pods:
            if let pod = session.selected {
                PodInspector(session: session, pod: pod) { containerName, previous in
                    selectedContainer = containerName
                    logsPrevious = previous
                    tabOwnerKey = key
                    tab = .logs
                }
                .id(pod.uid)
            }
        case .deployments:
            if let deployment = session.selectedDeployment {
                DeploymentInspector(deployment: deployment).id(deployment.uid)
            }
        case .services:
            if let service = session.selectedService {
                ServiceInspector(service: service).id(service.uid)
            }
        case .ingresses:
            if let ingress = session.selectedIngress {
                IngressInspector(ingress: ingress).id(ingress.uid)
            }
        case .events:
            if let event = session.selectedEvent {
                EventInspector(event: event).id(event.uid)
            }
        case .nodes:
            if let node = session.selectedNode {
                NodeInspector(node: node).id(node.uid)
            }
        default:
            if let schema = session.resource.catalogSchema, let item = session.selectedItem {
                CatalogInspector(kind: session.resource, schema: schema, item: item).id(item.id)
            }
        }
    }

    private var missingReferenceView: some View {
        ContentUnavailableView {
            Label(localized("inspector"), systemImage: "exclamationmark.circle")
        } description: {
            Text(localized("missingUIDHint"))
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

// MARK: - YAML Tab

private struct ResourceYAMLView: View {
    let session: Session
    let reference: ResourceReference

    @ViewState private var revision = 0
    @ViewState private var findTrigger = 0
    @ViewState private var loading = false
    @ViewState private var yaml: String?
    @ViewState private var redacted = false
    @ViewState private var error: BridgeError?

    private var isRedactedNotice: Bool {
        reference.resource == "secrets" || reference.resource == "configmaps" || redacted
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Button {
                    findTrigger += 1
                } label: {
                    Label(localized("yamlFind"), systemImage: "magnifyingglass")
                }
                .buttonStyle(.borderless)
                .controlSize(.small)
                .disabled(loading || (yaml ?? "").isEmpty)
                .help(localized("yamlFind"))

                Spacer(minLength: 4)

                if let yaml, !yaml.isEmpty {
                    ResourceCopyButton(value: yaml, title: localized("copyYAML"))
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

            HStack(alignment: .top, spacing: 6) {
                Image(systemName: isRedactedNotice ? "lock.shield" : "exclamationmark.shield")
                    .font(.caption)
                    .foregroundStyle(isRedactedNotice ? Color.secondary : Color.orange)
                    .accessibilityHidden(true)
                Text(localized(isRedactedNotice ? "yamlRedactedNotice" : "yamlSensitiveWarning"))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 12)
            .padding(.bottom, 8)

            Divider()

            Group {
                if loading && yaml == nil && error == nil {
                    ProgressView(localized("loadingYAML"))
                        .controlSize(.small)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let error {
                    VStack(spacing: 10) {
                        Image(systemName: "exclamationmark.triangle")
                            .font(.title3)
                            .foregroundStyle(.secondary)
                            .accessibilityHidden(true)
                        Text(errorMessage(for: error))
                            .font(.callout)
                            .foregroundStyle(.secondary)
                            .multilineTextAlignment(.center)
                            .textSelection(.enabled)
                        Button(localized("retry")) {
                            revision += 1
                        }
                        .controlSize(.small)
                        .disabled(loading)
                    }
                    .padding(20)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let yaml, !yaml.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    MonospacedReadOnlyText(text: yaml, findTrigger: findTrigger)
                        .padding(.horizontal, 12)
                } else if yaml != nil {
                    ContentUnavailableView(localized("yamlEmpty"), systemImage: "doc.plaintext")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ProgressView(localized("loadingYAML"))
                        .controlSize(.small)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .task(id: revision) {
            loading = true
            yaml = nil
            redacted = false
            error = nil
            defer {
                if !Task.isCancelled {
                    loading = false
                }
            }
            do {
                let response = try await session.resourceYAML(for: reference)
                guard !Task.isCancelled else { return }
                redacted = response.redacted == true
                yaml = response.yaml ?? ""
            } catch let problem {
                guard !Task.isCancelled else { return }
                error = problem as? BridgeError ?? .unreachable
            }
        }
    }

    private func errorMessage(for error: BridgeError) -> String {
        error.rawValue == "tooLarge" ? localized("tooLarge") : localized(error.rawValue)
    }
}

// MARK: - Related Events Tab

private struct ResourceEventsView: View {
    let session: Session
    let reference: ResourceReference

    @ViewState private var revision = 0
    @ViewState private var loading = false
    @ViewState private var events: [EventInfo]?
    @ViewState private var truncated = false
    @ViewState private var error: BridgeError?

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                if let events {
                    Text("\(localized("events"))  \(events.count)")
                        .font(.caption)
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                } else {
                    Text(localized("events"))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                if truncated {
                    Text(localized("eventsTruncated"))
                        .font(.caption)
                        .foregroundStyle(.orange)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
                Spacer(minLength: 4)
                if loading && events != nil {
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

            Divider()

            Group {
                if loading && events == nil && error == nil {
                    ProgressView(localized("loadingEvents"))
                        .controlSize(.small)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let error {
                    VStack(spacing: 10) {
                        Image(systemName: "exclamationmark.triangle")
                            .font(.title3)
                            .foregroundStyle(.secondary)
                            .accessibilityHidden(true)
                        Text(error.rawValue == "tooLarge" ? localized("tooLarge") : localized(error.rawValue))
                            .font(.callout)
                            .foregroundStyle(.secondary)
                            .multilineTextAlignment(.center)
                            .textSelection(.enabled)
                        Button(localized("retry")) {
                            revision += 1
                        }
                        .controlSize(.small)
                        .disabled(loading)
                    }
                    .padding(20)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let events {
                    if events.isEmpty {
                        ContentUnavailableView(localized("emptyEvents"), systemImage: "list.bullet.rectangle")
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    } else {
                        ScrollView {
                            LazyVStack(alignment: .leading, spacing: 0) {
                                ForEach(Array(events.enumerated()), id: \.element.id) { index, event in
                                    RelatedEventRow(event: event)
                                    if index < events.count - 1 {
                                        Divider().padding(.horizontal, 12)
                                    }
                                }
                            }
                        }
                    }
                } else {
                    ProgressView(localized("loadingEvents"))
                        .controlSize(.small)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .task(id: revision) {
            loading = true
            events = nil
            truncated = false
            error = nil
            defer {
                if !Task.isCancelled {
                    loading = false
                }
            }
            do {
                let response = try await session.resourceEvents(for: reference)
                guard !Task.isCancelled else { return }
                let loaded = response.events ?? []
                events = loaded.sorted {
                    let l = $0.lastSeen > 0 ? $0.lastSeen : $0.createdAt
                    let r = $1.lastSeen > 0 ? $1.lastSeen : $1.createdAt
                    if l != r { return l > r }
                    return $0.uid < $1.uid
                }
                truncated = response.truncated == true
            } catch let problem {
                guard !Task.isCancelled else { return }
                error = problem as? BridgeError ?? .unreachable
            }
        }
    }
}

private struct RelatedEventRow: View {
    let event: EventInfo

    private var isWarning: Bool {
        event.type.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "warning"
    }

    private var timestamp: Int64 {
        event.lastSeen > 0 ? event.lastSeen : event.createdAt
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 6) {
                Circle()
                    .fill(isWarning ? Color(nsColor: .systemOrange) : Color(nsColor: .systemGray))
                    .frame(width: 7, height: 7)
                    .accessibilityHidden(true)
                Text(event.reason.isEmpty ? (event.type.isEmpty ? "Event" : event.type) : event.reason)
                    .font(.callout.weight(isWarning ? .semibold : .medium))
                    .foregroundStyle(isWarning ? .primary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Spacer(minLength: 4)
                if event.count > 1 {
                    Text("×\(event.count)")
                        .font(.system(.caption, design: .monospaced))
                        .foregroundStyle(.secondary)
                }
                Text(formatCompactAge(createdAt: timestamp))
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .help(timestamp > 0 ? Date(timeIntervalSince1970: TimeInterval(timestamp)).formatted() : "")
            }

            HStack(alignment: .top, spacing: 6) {
                Text(event.message.isEmpty ? "—" : event.message)
                    .font(.caption)
                    .foregroundStyle(event.message.isEmpty ? .tertiary : .primary)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
                if !event.message.isEmpty {
                    ResourceCopyButton(value: event.message, title: localized("copyMessage"))
                        .controlSize(.mini)
                }
            }

            if !event.source.isEmpty {
                Text(event.source)
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}
