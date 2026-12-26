import AppKit
import SwiftUI

// Use the property wrapper even on SDKs that also declare a State macro.
// The standalone Command Line Tools do not ship the SwiftUIMacros plugin.
typealias ViewState<Value> = SwiftUI.State<Value>

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        if CommandLine.arguments.contains("--check-launch") {
            guard Bundle.nodus.bundleURL.lastPathComponent == "Nodus_Nodus.bundle",
                  localized("checkForUpdates") != "checkForUpdates",
                  Bundle.nodus.url(forResource: "Table", withExtension: "strings") != nil,
                  BrandAssets.horizontalLockup != nil, BrandAssets.menuSymbol18 != nil else {
                exit(EXIT_FAILURE)
            }
            print("Nodus launch OK", Bundle.nodus.preferredLocalizations.first ?? "unknown")
            exit(EXIT_SUCCESS)
        }
        // The Dock can retain the generic icon after an in-place app update.
        guard let iconFile = Bundle.main.object(forInfoDictionaryKey: "CFBundleIconFile") as? String,
              let url = Bundle.main.url(forResource: iconFile, withExtension: nil),
              let image = NSImage(contentsOf: url) else {
            return
        }
        NSApp.applicationIconImage = image
    }
}

@main
struct NodusApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    @StateObject private var updates = AppUpdates()

    var body: some Scene {
        WindowGroup {
            Workspace()
                .modifier(PreferredAppearance())
        }
        .defaultSize(width: 1180, height: 710)
        .windowResizability(.contentSize)
        .windowToolbarStyle(.unified)
        .commands {
            CommandGroup(after: .appInfo) {
                Button(localized("checkForUpdates")) { updates.check() }
                    .disabled(!updates.canCheck)
            }
            SidebarCommands()
            WorkspaceCommands()
        }
        Settings {
            NodusSettings(updates: updates)
                .modifier(PreferredAppearance())
        }
    }
}

private struct SessionKey: FocusedValueKey {
    typealias Value = Session
}

extension FocusedValues {
    var session: Session? {
        get { self[SessionKey.self] }
        set { self[SessionKey.self] = newValue }
    }
}

private struct WorkspaceCommands: Commands {
    @FocusedValue(\.session) private var session

    var body: some Commands {
        CommandGroup(after: .newItem) {
            Button(localized("open")) { session?.chooseFile() }
                .keyboardShortcut("o")
                .disabled(session == nil || session?.importing == true)
            Button(localized("disconnect")) { session?.disconnect() }
                .disabled(session?.context == nil)
        }
        CommandGroup(after: .toolbar) {
            Button(localized("refresh")) { session?.refresh() }
                .keyboardShortcut("r")
                .disabled(
                    session?.context == nil
                        || session?.loading == true
                        || ((session?.resource == .certificates || session?.resource == .topology) && session?.namespace.isEmpty == true)
                )
            Button(localized("find")) { session?.searchPresented = true }
                .keyboardShortcut("f")
                .disabled(session?.context == nil)
            Button(localized("inspector")) { session?.inspector.toggle() }
                .keyboardShortcut("i", modifiers: [.command, .option])
                .disabled(session?.selection == nil)
        }
    }
}

private struct Workspace: View {
    @ViewState private var session = Session()
    @ViewState private var browsingDiscovery: DiscoveredResource?

    var body: some View {
        @Bindable var model = session
        ZStack {
            if let context = session.context {
                connected(context)
                    .frame(minWidth: 790, idealWidth: 1180, minHeight: 470, idealHeight: 710)
            } else {
                ConnectionStart(session: session)
                    .frame(width: 530, height: 350)
            }
        }
        .focusedSceneValue(\.session, session)
        .sheet(item: $model.pending) { file in
            ContextPicker(session: session, file: file)
        }
        .sheet(item: $browsingDiscovery) { item in
            CustomResourceBrowseSheet(
                session: session,
                resource: item,
                onClose: { browsingDiscovery = nil }
            )
            .id("\(session.connection?.id.uuidString ?? "")|\(session.context?.name ?? "")|\(item.id)|\(item.namespaced)|\(item.kind)")
        }
        .onChange(of: session.connection?.id) {
            browsingDiscovery = nil
        }
        .onChange(of: session.context?.name) {
            browsingDiscovery = nil
        }
        .onChange(of: session.resource) {
            if session.resource != .discovery {
                browsingDiscovery = nil
            }
        }
        .onChange(of: session.selection) {
            if let current = browsingDiscovery, session.selection != current.id {
                browsingDiscovery = nil
            }
        }
        .onChange(of: session.discovery) {
            guard let current = browsingDiscovery else { return }
            guard let updated = session.discovery?.resources.first(where: { $0.id == current.id }),
                  updated.browsable else {
                browsingDiscovery = nil
                return
            }
            if updated.namespaced != current.namespaced
                || updated.kind != current.kind
                || updated.canonicalResource != current.canonicalResource {
                browsingDiscovery = updated
            }
        }
        .alert(localized("importFailed"), isPresented: Binding(
            get: { session.importError != nil }, set: { if !$0 { session.importError = nil } }
        )) {
            Button("OK", role: .cancel) {}
        } message: {
            if let error = session.importError { Text(localized(error.rawValue)) }
        }
        .onDisappear { session.disconnect() }
    }

    private func connected(_ context: KubeContext) -> some View {
        @Bindable var model = session
        return NavigationSplitView {
            VStack(spacing: 0) {
                Menu {
                    Button(localized("context")) { session.pending = session.connection }
                    Button(localized("open"), action: session.chooseFile).disabled(session.importing)
                    SettingsLink { Label(localized("appSettings"), systemImage: "gearshape") }
                    Divider()
                    Button(localized("disconnect"), action: session.disconnect)
                } label: {
                    HStack(spacing: 10) {
                        if let symbol = BrandAssets.menuSymbol18 {
                            Image(nsImage: symbol)
                                .renderingMode(.template)
                                .resizable()
                                .aspectRatio(contentMode: .fit)
                                .frame(width: 18, height: 18)
                                .foregroundStyle(.primary)
                                .accessibilityHidden(true)
                        } else {
                            Image(systemName: "server.rack").font(.title3)
                        }
                        VStack(alignment: .leading, spacing: 2) {
                            Text(context.name).fontWeight(.semibold)
                            Text(URL(string: context.server)?.host ?? context.server)
                                .font(.system(.caption, design: .monospaced)).foregroundStyle(.secondary)
                        }
                        .lineLimit(1).truncationMode(.middle)
                        Spacer(minLength: 0)
                    }
                    .contentShape(Rectangle())
                }
                .menuStyle(.borderlessButton)
                .help(context.server)
                .padding(.horizontal, 15).padding(.vertical, 12)

                List(selection: Binding<ResourceKind?>(
                    get: { session.resource },
                    set: { if let kind = $0 { session.selectResource(kind) } }
                )) {
                    ForEach(ResourceGroup.allCases) { group in
                        Section(group.title) {
                            ForEach(group.kinds, id: \.self) { kind in
                                Label(kind.title, systemImage: kind.systemImage)
                                    .lineLimit(1)
                                    .truncationMode(.tail)
                                    .tag(kind)
                            }
                        }
                    }
                }
                .listStyle(.sidebar)
                .accessibilityLabel(localized("resources"))

                Divider()

                if session.resource.isNamespaced {
                    NamespacePicker(
                        selection: Binding(
                            get: { session.namespace },
                            set: { session.selectNamespace($0) }
                        ),
                        namespaces: session.namespaces,
                        loading: session.namespacesLoading,
                        limited: session.namespacesLimited,
                        arrowEdge: .trailing
                    )
                    .buttonStyle(.bordered)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                } else {
                    Text(localized("clusterScoped"))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 12)
                }
            }
            .navigationSplitViewColumnWidth(min: 178, ideal: 226, max: 360)
        } detail: {
            ResourceList(session: session) { item in
                if item.browsable {
                    browsingDiscovery = item
                }
            }
                .navigationTitle(session.resource.title)
                .navigationSubtitle(navigationSubtitle)
                .searchable(
                    text: $model.search,
                    isPresented: $model.searchPresented,
                    prompt: session.resource.searchPrompt
                )
                .inspector(isPresented: Binding(
                    get: { session.inspector && hasSelectedResource },
                    set: { if hasSelectedResource { session.inspector = $0 } }
                )) {
                    ResourceInspectorShell(session: session) { item in
                        if item.browsable {
                            browsingDiscovery = item
                        }
                    }
                    .inspectorColumnWidth(min: 300, ideal: 360, max: 680)
                }
                .toolbar {
                    ToolbarItemGroup {
                        Button(action: session.refresh) {
                            Label(localized("refresh"), systemImage: "arrow.clockwise")
                        }
                        .help(localized("refresh"))
                        .disabled(session.loading || ((session.resource == .certificates || session.resource == .topology) && session.namespace.isEmpty))
                        Button { session.inspector.toggle() } label: {
                            Label(localized("inspector"), systemImage: "sidebar.right")
                        }.help(localized("inspector")).disabled(!hasSelectedResource)
                    }
                }
        }
    }

    private var navigationSubtitle: String {
        if (session.resource == .certificates || session.resource == .topology) && session.namespace.isEmpty {
            return localized("certSelectNamespaceShort")
        }
        return session.resource.isNamespaced
            ? (session.namespace.isEmpty ? localized("all") : session.namespace)
            : localized("clusterScoped")
    }

    private var hasSelectedResource: Bool {
        switch session.resource {
        case .pods: return session.selected != nil
        case .deployments: return session.selectedDeployment != nil
        case .health: return session.selectedHealthIssue != nil || session.selectedHealthRestart != nil
        case .incidents: return session.selectedIncident != nil
        case .certificates: return session.selectedCertificate != nil
        case .discovery: return session.selectedDiscovery != nil
        case .topology: return session.selectedTopologyNode != nil
        case .helm: return session.selectedHelm != nil
        case .gitOps: return session.selectedGitOps != nil
        case .services: return session.selectedService != nil
        case .ingresses: return session.selectedIngress != nil
        case .events: return session.selectedEvent != nil
        case .nodes: return session.selectedNode != nil
        default: return session.selectedItem != nil
        }
    }
}

private struct ResourceList: View {
    @Bindable var session: Session
    var onBrowseDiscovery: (DiscoveredResource) -> Void = { _ in }

    private var visibleCount: Int {
        switch session.resource {
        case .pods: return session.filtered.count
        case .deployments: return session.filteredDeployments.count
        case .health: return session.filteredHealthIssues.count + session.filteredHealthRestarts.count
        case .incidents: return session.filteredIncidents.count
        case .certificates: return session.filteredCertificates.count
        case .discovery: return session.filteredDiscovery.count
        case .topology: return session.filteredTopologyNodes.count
        case .helm: return session.filteredHelm.count
        case .gitOps: return session.filteredGitOps.count
        case .services: return session.filteredServices.count
        case .ingresses: return session.filteredIngresses.count
        case .events: return session.filteredEvents.count
        case .nodes: return session.filteredNodes.count
        default: return session.filteredItems.count
        }
    }

    private var selectionIsVisible: Bool {
        guard let selectedID = session.selection else { return true }
        switch session.resource {
        case .pods: return session.filtered.contains { $0.uid == selectedID }
        case .deployments: return session.filteredDeployments.contains { $0.uid == selectedID }
        case .health:
            return session.filteredHealthIssues.contains { $0.id == selectedID }
                || session.filteredHealthRestarts.contains { $0.id == selectedID }
        case .incidents: return session.filteredIncidents.contains { $0.id == selectedID }
        case .certificates: return session.filteredCertificates.contains { $0.id == selectedID }
        case .discovery: return session.filteredDiscovery.contains { $0.id == selectedID }
        case .topology: return session.filteredTopologyNodes.contains { $0.uid == selectedID }
        case .helm: return session.filteredHelm.contains { $0.uid == selectedID }
        case .gitOps: return session.filteredGitOps.contains { $0.uid == selectedID }
        case .services: return session.filteredServices.contains { $0.uid == selectedID }
        case .ingresses: return session.filteredIngresses.contains { $0.uid == selectedID }
        case .events: return session.filteredEvents.contains { $0.uid == selectedID }
        case .nodes: return session.filteredNodes.contains { $0.uid == selectedID }
        default: return session.filteredItems.contains { $0.id == selectedID }
        }
    }

    var body: some View {
        let count = visibleCount
        let hasLoaded = session.error == nil && session.updatedAt != nil
        let gitOpsAvailability: GitOpsAvailability? = (session.resource == .gitOps && hasLoaded)
            ? GitOpsAvailability.evaluate(
                result: session.gitOps,
                provider: session.gitOpsProvider,
                visibleCount: count
            )
            : nil
        VStack(spacing: 0) {
            if session.resource == .gitOps {
                GitOpsFilterBar(
                    provider: $session.gitOpsProvider,
                    installed: gitOpsAvailability?.installed ?? [],
                    hasLoaded: hasLoaded
                )
                Divider()
            }
            if session.resource == .helm && hasLoaded && session.helmSkipped > 0 {
                HelmSkippedBanner(count: session.helmSkipped)
                Divider()
            }
            if let issues = gitOpsAvailability?.issues, !issues.isEmpty {
                GitOpsIssuesBanner(issues: issues)
                Divider()
            }
            Group {
                if session.resource == .certificates && session.namespace.isEmpty {
                    CertificatesContentView(session: session)
                } else if session.resource == .topology && session.namespace.isEmpty {
                    TopologyContentView(session: session)
                } else if let error = session.error {
                    ResourceLoadErrorView(
                        title: session.resource.loadFailedTitle,
                        error: error,
                        messageOverride: (session.resource == .certificates && error == .notFound)
                            ? localized("certAPIUnavailable")
                            : nil,
                        endpoint: session.context.flatMap { safeEndpoint(from: $0.server) },
                        loading: session.loading,
                        onRetry: session.refresh
                    )
                } else if session.resource == .health {
                    HealthContentView(session: session)
                } else if session.resource == .incidents {
                    IncidentsContentView(session: session)
                } else if session.resource == .certificates {
                    CertificatesContentView(session: session)
                } else if session.resource == .discovery {
                    DiscoveryContentView(session: session, onBrowse: onBrowseDiscovery)
                } else if session.resource == .topology {
                    TopologyContentView(session: session)
                } else if count == 0 {
                    if session.loading {
                        ProgressView()
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    } else if let availability = gitOpsAvailability, availability.isTotalReadFailure {
                        gitOpsEmptyState(for: availability)
                    } else if !session.search.isEmpty {
                        ContentUnavailableView.search(text: session.search)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    } else if let availability = gitOpsAvailability {
                        gitOpsEmptyState(for: availability)
                    } else {
                        ContentUnavailableView(
                            session.resource.emptyTitle,
                            systemImage: session.resource.systemImage
                        )
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                } else {
                    switch session.resource {
                    case .pods:
                        PodTable(pods: session.filtered, selection: $session.selection) {
                            session.inspector = true
                        }
                    case .deployments:
                        DeploymentsTable(
                            deployments: session.filteredDeployments,
                            selection: $session.selection
                        ) {
                            session.inspector = true
                        }
                    case .helm:
                        HelmTable(
                            releases: session.filteredHelm,
                            selection: $session.selection
                        ) {
                            session.inspector = true
                        }
                    case .gitOps:
                        GitOpsTable(
                            items: session.filteredGitOps,
                            selection: $session.selection
                        ) {
                            session.inspector = true
                        }
                    case .services:
                        ServicesTable(
                            services: session.filteredServices,
                            selection: $session.selection
                        ) {
                            session.inspector = true
                        }
                    case .ingresses:
                        IngressesTable(
                            ingresses: session.filteredIngresses,
                            selection: $session.selection
                        ) {
                            session.inspector = true
                        }
                    case .events:
                        EventsTable(
                            events: session.filteredEvents,
                            selection: $session.selection
                        ) {
                            session.inspector = true
                        }
                    case .nodes:
                        NodesTable(nodes: session.filteredNodes, selection: $session.selection) {
                            session.inspector = true
                        }
                    default:
                        if let schema = session.resource.catalogSchema {
                            CatalogTable(
                                kind: session.resource,
                                schema: schema,
                                items: session.filteredItems,
                                selection: $session.selection
                            ) {
                                session.inspector = true
                            }
                        }
                    }
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            Divider()
            HStack(spacing: 10) {
                if (session.resource == .certificates || session.resource == .topology) && session.namespace.isEmpty {
                    Text(session.resource.title)
                        .foregroundStyle(.secondary)
                } else if hasLoaded && session.resource == .health {
                    Text("\(session.resource.title)  \(session.filteredHealthIssues.count) · \(session.filteredHealthRestarts.count)")
                        .monospacedDigit()
                        .foregroundStyle(.primary)
                } else if hasLoaded {
                    Text("\(session.resource.title)  \(count)")
                        .monospacedDigit()
                        .foregroundStyle(.primary)
                } else {
                    Text(session.resource.title)
                        .foregroundStyle(.secondary)
                }
                if hasLoaded && session.truncated {
                    Text(session.resource.isNamespaced ? localized("limited") : localized("limitedNodes"))
                        .foregroundStyle(.orange)
                } else if hasLoaded && session.resource == .discovery && session.discovery?.partial == true {
                    Text(localized("discoveryPartialShort"))
                        .foregroundStyle(.orange)
                } else if hasLoaded && session.resource == .topology && session.topology?.truncated == true {
                    Text(localized("topologyTruncatedShort"))
                        .foregroundStyle(.orange)
                }
                Spacer()
                if session.loading && hasLoaded { ProgressView().controlSize(.small) }
                if let date = session.updatedAt {
                    Text(date, format: .dateTime.hour().minute().second()).monospacedDigit()
                }
                Label(localized("readOnly"), systemImage: "lock")
            }
            .font(.caption).foregroundStyle(.secondary).padding(.horizontal, 12).padding(.vertical, 6)
        }
        .onChange(of: session.search) {
            if !selectionIsVisible { session.selection = nil }
        }
        .onChange(of: session.gitOpsProvider) {
            if !selectionIsVisible { session.selection = nil }
        }
    }

    @ViewBuilder
    private func gitOpsEmptyState(for availability: GitOpsAvailability) -> some View {
        switch availability.emptyKind {
        case .readFailed:
            ContentUnavailableView {
                Label(localized("gitOpsReadFailed"), systemImage: "exclamationmark.triangle")
            } description: {
                Text(localized("gitOpsReadFailedHint"))
            } actions: {
                Button(localized("retry"), action: session.refresh)
                    .disabled(session.loading)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        case .notInstalled:
            ContentUnavailableView {
                Label(localized("gitOpsNotInstalled"), systemImage: "arrow.triangle.branch")
            } description: {
                Text(localized("gitOpsNotInstalledHint"))
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        case .providerNotInstalled:
            ContentUnavailableView {
                Label(
                    String(format: localized("gitOpsProviderNotInstalled"), availability.provider),
                    systemImage: "arrow.triangle.branch"
                )
            } description: {
                Text(localized("gitOpsNotInstalledHint"))
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        case .empty:
            ContentUnavailableView {
                Label(localized("emptyGitOps"), systemImage: "arrow.triangle.branch")
            } description: {
                Text(availability.installed.joined(separator: ", "))
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }
}

private struct ResourceLoadErrorView: View {
    let title: String
    let error: BridgeError
    var messageOverride: String? = nil
    let endpoint: String?
    let loading: Bool
    let onRetry: () -> Void

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: Self.symbol(for: error))
                .font(.system(size: 28, weight: .regular))
                .symbolRenderingMode(.hierarchical)
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            Text(title)
                .font(.headline)
            if let endpoint {
                Text(endpoint)
                    .font(.system(.callout, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
            Text(messageOverride ?? localized(error.rawValue))
                .font(.callout)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
            Button(localized("retry"), action: onRetry)
                .controlSize(.regular)
                .disabled(loading)
                .padding(.top, 4)
        }
        .frame(maxWidth: 420)
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private static func symbol(for error: BridgeError) -> String {
        switch error.rawValue {
        case "tlsExpired", "tlsHostname", "tlsUntrusted", "tlsFailure":
            return "lock.slash"
        case "dns", "refused", "noRoute", "network", "unreachable":
            return "network"
        case "timeout":
            return "clock"
        case "forbidden", "unauthorized":
            return "lock"
        default:
            return "exclamationmark.triangle"
        }
    }
}

private func safeEndpoint(from server: String) -> String? {
    let trimmed = server.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty,
          let components = URLComponents(string: trimmed),
          let host = components.host else {
        return nil
    }
    let unbracketed = host.hasPrefix("[") && host.hasSuffix("]")
        ? String(host.dropFirst().dropLast())
        : host
    guard !unbracketed.isEmpty,
          !unbracketed.contains("@"),
          !unbracketed.contains(where: \.isWhitespace) else {
        return nil
    }
    let displayHost = unbracketed.contains(":") ? "[\(unbracketed)]" : unbracketed
    let port: Int?
    if let explicit = components.port, (1...65535).contains(explicit) {
        port = explicit
    } else {
        switch components.scheme?.lowercased() {
        case "https": port = 443
        case "http": port = 80
        default: port = nil
        }
    }
    guard let port else { return displayHost }
    return "\(displayHost):\(port)"
}
