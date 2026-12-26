import AppKit
import Foundation
import SwiftUI

// MARK: - Helpers

private func discoveryFailureLabel(for code: String) -> String {
    switch code.trimmingCharacters(in: .whitespacesAndNewlines).uppercased() {
    case "UNAUTHORIZED": return localized("unauthorized")
    case "FORBIDDEN": return localized("forbidden")
    case "NOT_FOUND": return localized("notFound")
    case "TLS_ERROR": return localized("tlsFailure")
    case "UNREACHABLE": return localized("unreachable")
    case "LIMIT_EXCEEDED": return localized("discoveryLimitExceeded")
    case "INVALID_REQUEST": return localized("invalidRequest")
    case "RESOURCE_CHANGED": return localized("discoveryChanged")
    default: return localized("discoveryGroupFailed")
    }
}

private func discoveryGroupVersion(group: String, version: String) -> String {
    group.isEmpty ? "core/\(version)" : "\(group)/\(version)"
}

private func discoveryScopeLabel(namespaced: Bool) -> String {
    namespaced ? "Namespaced" : "Cluster"
}

private extension DiscoveredResource {
    var groupDisplay: String {
        group.isEmpty ? "core" : group
    }

    var scopeSortKey: Int {
        namespaced ? 0 : 1
    }

    var browsableSortKey: Int {
        browsable ? 0 : 1
    }
}

private struct SchemaVersionRow: Identifiable, Hashable {
    let id: String
    let name: String
    let served: Bool
    let storage: Bool

    var servedSortKey: Int { served ? 0 : 1 }
    var storageSortKey: Int { storage ? 0 : 1 }
}

private struct SchemaFieldRow: Identifiable, Hashable {
    let id: String
    let path: String
    let type: String
    let required: Bool

    var requiredSortKey: Int { required ? 0 : 1 }
}

// MARK: - API Catalog Content View

struct DiscoveryContentView: View {
    @Bindable var session: Session
    let onBrowse: (DiscoveredResource) -> Void

    private var discovery: DiscoveryResult? { session.discovery }

    private var hasPartialNotice: Bool {
        guard let discovery else { return false }
        return discovery.partial || !discovery.failures.isEmpty
    }

    private var browsableCount: Int {
        session.filteredDiscovery.filter(\.browsable).count
    }

    var body: some View {
        VStack(spacing: 0) {
            if let discovery {
                DiscoverySnapshotBar(
                    fetchedAt: discovery.fetchedAt,
                    browsableCount: browsableCount,
                    partial: discovery.partial
                )
                Divider()
            }

            if hasPartialNotice, let discovery {
                DiscoveryFailuresBanner(failures: discovery.failures, partial: discovery.partial)
                Divider()
            }

            discoveryBody
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    @ViewBuilder
    private var discoveryBody: some View {
        if discovery == nil && session.loading {
            ProgressView()
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if session.filteredDiscovery.isEmpty {
            if !session.search.isEmpty {
                ContentUnavailableView.search(text: session.search)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ContentUnavailableView {
                    Label(
                        localized(hasPartialNotice ? "emptyDiscoveryPartial" : "emptyDiscovery"),
                        systemImage: hasPartialNotice ? "exclamationmark.triangle" : "books.vertical"
                    )
                } description: {
                    Text(localized(hasPartialNotice ? "emptyDiscoveryPartialHint" : "emptyDiscoveryHint"))
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        } else {
            DiscoveryTable(
                resources: session.filteredDiscovery,
                selection: $session.selection,
                onInspect: { session.inspector = true },
                onBrowse: onBrowse
            )
        }
    }
}

private struct DiscoverySnapshotBar: View {
    let fetchedAt: String
    let browsableCount: Int
    let partial: Bool

    private var parsedDate: Date? {
        parseMonitoringRFC3339(fetchedAt)
    }

    var body: some View {
        HStack(spacing: 10) {
            Text(String(format: localized("discoveryBrowsableCount"), browsableCount))
                .font(.caption)
                .monospacedDigit()
                .foregroundStyle(.secondary)
            if partial {
                Text(localized("discoveryPartialShort"))
                    .font(.caption.weight(.medium))
                    .foregroundStyle(.orange)
            }
            Spacer(minLength: 8)
            if let date = parsedDate {
                Text(String(format: localized("discoveryFetchedAt"), date.formatted(date: .omitted, time: .standard)))
                    .font(.caption)
                    .monospacedDigit()
                    .foregroundStyle(.secondary)
                    .help(date.formatted())
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
    }
}

private struct DiscoveryFailuresBanner: View {
    let failures: [DiscoveryFailure]
    let partial: Bool
    @ViewState private var expanded = true

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 6) {
                Image(systemName: "exclamationmark.triangle")
                    .font(.caption)
                    .foregroundStyle(.orange)
                    .accessibilityHidden(true)
                Text(
                    failures.isEmpty
                        ? localized("discoveryPartialBannerNoList")
                        : String(format: localized("discoveryPartialBanner"), failures.count)
                )
                .font(.caption.weight(.medium))
                .foregroundStyle(.primary)
                Spacer(minLength: 4)
                if !failures.isEmpty {
                    Button(expanded ? localized("discoveryHideFailures") : localized("discoveryShowFailures")) {
                        expanded.toggle()
                    }
                    .buttonStyle(.borderless)
                    .font(.caption)
                }
            }

            if expanded && !failures.isEmpty {
                ScrollView {
                    VStack(alignment: .leading, spacing: 3) {
                        ForEach(Array(failures.enumerated()), id: \.offset) { _, failure in
                            DiscoveryFailureRow(failure: failure)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .frame(maxHeight: 96)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(Color.orange.opacity(0.08))
    }
}

private struct DiscoveryFailureRow: View {
    let failure: DiscoveryFailure

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            Text(discoveryGroupVersion(group: failure.group, version: failure.version))
                .font(.system(.caption, design: .monospaced))
                .foregroundStyle(.primary)
                .textSelection(.enabled)
            Text("—")
                .font(.caption)
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            Text(discoveryFailureLabel(for: failure.code))
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .truncationMode(.tail)
            Spacer(minLength: 0)
        }
        .padding(.leading, 18)
    }
}

// MARK: - API Catalog Table

struct DiscoveryTable: View {
    let resources: [DiscoveredResource]
    @Binding var selection: String?
    let onInspect: () -> Void
    let onBrowse: (DiscoveredResource) -> Void

    @ViewState private var sortOrder = [
        KeyPathComparator(\DiscoveredResource.kind),
        KeyPathComparator(\DiscoveredResource.groupDisplay)
    ]

    private var sortedResources: [DiscoveredResource] {
        resources.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedResources, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("kind"), value: \.kind) { item in
                Text(item.kind.isEmpty ? "—" : item.kind)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(item.kind)
            }
            .width(min: 130, ideal: 190)

            TableColumn(localized("discoveryResource"), value: \.resource) { item in
                monospacedCell(item.resource)
            }
            .width(min: 110, ideal: 165)

            TableColumn(localized("apiGroup"), value: \.groupDisplay) { item in
                Text(item.groupDisplay)
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(item.group.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(item.groupDisplay)
            }
            .width(min: 110, ideal: 185)

            TableColumn(localized("version"), value: \.version) { item in
                monospacedCell(item.version)
            }
            .width(min: 68, ideal: 90)

            TableColumn(localized("scope"), value: \.scopeSortKey) { item in
                Text(discoveryScopeLabel(namespaced: item.namespaced))
                    .font(.system(size: 12.5))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
            .width(min: 82, ideal: 102)

            TableColumn(localized("discoveryAccess"), value: \.browsableSortKey) { item in
                DiscoveryRowActionCell(item: item) {
                    selection = item.id
                    onBrowse(item)
                }
            }
            .width(min: 84, ideal: 106)
        }
        .tableStyle(.inset)
        .contextMenu(forSelectionType: String.self) { ids in
            if let id = ids.first, let item = resources.first(where: { $0.id == id }) {
                if item.browsable {
                    Button(localized("browseObjects")) {
                        selection = id
                        onBrowse(item)
                    }
                    Divider()
                }
                Button(localized("copyTarget")) { copyToPasteboard(item.id) }
                Button(localized("copyKind")) { copyToPasteboard(item.kind) }
                Divider()
                Button(localized("inspector")) {
                    selection = id
                    onInspect()
                }
            }
        } primaryAction: { ids in
            guard let id = ids.first, let item = resources.first(where: { $0.id == id }) else { return }
            selection = id
            if item.browsable {
                onBrowse(item)
            } else {
                onInspect()
            }
        }
        .onCopyCommand {
            guard let id = selection,
                  let item = resources.first(where: { $0.id == id }) else {
                return []
            }
            return [NSItemProvider(object: item.id as NSString)]
        }
        .onKeyPress(.return) {
            guard let id = selection,
                  let item = resources.first(where: { $0.id == id }) else {
                return .ignored
            }
            if item.browsable {
                onBrowse(item)
            } else {
                onInspect()
            }
            return .handled
        }
    }
}

private struct DiscoveryRowActionCell: View {
    let item: DiscoveredResource
    let onBrowse: () -> Void

    var body: some View {
        if item.browsable {
            Button(localized("browseObjectsShort"), action: onBrowse)
                .buttonStyle(.bordered)
                .controlSize(.small)
        } else if let canonical = item.canonicalResource, !canonical.isEmpty {
            Text(localized("discoveryBuiltIn"))
                .font(.caption)
                .foregroundStyle(.tertiary)
                .help(String(format: localized("discoveryCanonicalHelp"), canonical))
        } else {
            Text("—")
                .font(.system(size: 12, design: .monospaced))
                .foregroundStyle(.tertiary)
        }
    }
}

// MARK: - API Catalog Inspector

struct DiscoveryInspector: View {
    let item: DiscoveredResource
    let onBrowse: (DiscoveredResource) -> Void

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                InspectorHeader(
                    name: item.kind.isEmpty ? item.resource : item.kind,
                    status: discoveryScopeLabel(namespaced: item.namespaced),
                    subtitle: discoveryGroupVersion(group: item.group, version: item.version),
                    copyTitle: localized("copyKind"),
                    statusColor: item.browsable ? Color(nsColor: .systemGreen) : Color(nsColor: .systemGray)
                )

                if item.browsable {
                    Button {
                        onBrowse(item)
                    } label: {
                        Label(localized("browseObjects"), systemImage: "square.stack.3d.down.right")
                            .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.regular)
                } else {
                    DiscoveryNotBrowsableNotice(canonicalResource: item.canonicalResource)
                }

                Divider()

                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("apiGroup"), item.groupDisplay)
                    InspectorFieldRow(localized("version"), item.version)
                    InspectorFieldRow(localized("discoveryResource"), item.resource)
                    InspectorFieldRow(localized("scope"), discoveryScopeLabel(namespaced: item.namespaced))
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        InspectorFieldRow(localized("target"), item.id)
                        ResourceCopyButton(value: item.id, title: localized("copyTarget"))
                            .controlSize(.mini)
                    }
                    if let canonical = item.canonicalResource, !canonical.isEmpty {
                        InspectorFieldRow(localized("canonical"), canonical)
                    }
                }

                Divider().padding(.vertical, 2)

                DiscoveryVerbsSection(verbs: item.verbs)
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

private struct DiscoveryNotBrowsableNotice: View {
    let canonicalResource: String?

    var body: some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: "info.circle")
                .font(.caption)
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            Text(noticeText)
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(10)
        .background(Color.secondary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
    }

    private var noticeText: String {
        if let canonical = canonicalResource, !canonical.isEmpty {
            return String(format: localized("discoveryCanonicalNotice"), canonical)
        }
        return localized("discoveryNotBrowsableNotice")
    }
}

private struct DiscoveryVerbsSection: View {
    let verbs: [String]

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(localized("verbs"))
                .fontWeight(.semibold)
            Text(localized("discoveryVerbsDisclaimer"))
                .font(.caption)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            if verbs.isEmpty {
                Text("—")
                    .font(.system(.callout, design: .monospaced))
                    .foregroundStyle(.secondary)
            } else {
                Text(verbs.joined(separator: ", "))
                    .font(.system(.callout, design: .monospaced))
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

// MARK: - Custom Resource Browse Sheet (Resizable, Local Namespace, Lazy Schema)

private enum CustomBrowseTab: String, CaseIterable, Identifiable, Sendable {
    case objects
    case schema

    var id: String { rawValue }

    var title: String {
        switch self {
        case .objects: return localized("objects")
        case .schema: return localized("schema")
        }
    }
}

private struct CustomObjectsRequestKey: Hashable {
    let connectionID: UUID?
    let contextName: String?
    let resourceID: String
    let namespace: String
    let revision: Int
}

private struct CustomSchemaRequestKey: Hashable {
    let connectionID: UUID?
    let contextName: String?
    let resourceID: String
    let revision: Int
}

struct CustomResourceBrowseSheet: View {
    let session: Session
    let resource: DiscoveredResource
    let onClose: () -> Void

    @ViewState private var activeTab: CustomBrowseTab = .objects
    @ViewState private var localNamespace: String
    @ViewState private var objectSearch = ""
    @ViewState private var fieldSearch = ""
    @ViewState private var selectedUID: String?

    @ViewState private var objectsRevision = 0
    @ViewState private var objectsLoading = false
    @ViewState private var loadedObjectsKey: CustomObjectsRequestKey?
    @ViewState private var objectsResult: CustomResourcesResult?
    @ViewState private var objectsErrorKey: CustomObjectsRequestKey?
    @ViewState private var objectsError: BridgeError?

    @ViewState private var schemaRevision = 0
    @ViewState private var schemaLoading = false
    @ViewState private var loadedSchemaKey: CustomSchemaRequestKey?
    @ViewState private var schemaResult: CustomSchema?
    @ViewState private var schemaErrorKey: CustomSchemaRequestKey?
    @ViewState private var schemaError: BridgeError?

    init(
        session: Session,
        resource: DiscoveredResource,
        onClose: @escaping () -> Void
    ) {
        self.session = session
        self.resource = resource
        self.onClose = onClose
        let initialNamespace = resource.namespaced
            ? session.namespace.trimmingCharacters(in: .whitespacesAndNewlines)
            : ""
        self._localNamespace = ViewState(initialValue: initialNamespace)
    }

    private var objectsKey: CustomObjectsRequestKey {
        CustomObjectsRequestKey(
            connectionID: session.connection?.id,
            contextName: session.context?.name,
            resourceID: resource.id,
            namespace: resource.namespaced ? localNamespace : "",
            revision: objectsRevision
        )
    }

    private var schemaKey: CustomSchemaRequestKey {
        CustomSchemaRequestKey(
            connectionID: session.connection?.id,
            contextName: session.context?.name,
            resourceID: resource.id,
            revision: schemaRevision
        )
    }

    private var activeObjectsResult: CustomResourcesResult? {
        guard loadedObjectsKey == objectsKey else { return nil }
        return objectsResult
    }

    private var activeObjectsError: BridgeError? {
        guard objectsErrorKey == objectsKey else { return nil }
        return objectsError
    }

    private var activeSchemaResult: CustomSchema? {
        guard loadedSchemaKey == schemaKey else { return nil }
        return schemaResult
    }

    private var activeSchemaError: BridgeError? {
        guard schemaErrorKey == schemaKey else { return nil }
        return schemaError
    }

    private var filteredObjects: [CustomResourceItem] {
        let items = activeObjectsResult?.items ?? []
        let query = objectSearch.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !query.isEmpty else { return items }
        let terms = query.split(whereSeparator: \.isWhitespace)
        return items.filter { item in
            let fields = resource.namespaced ? [item.name, item.namespace] : [item.name]
            return terms.allSatisfy { term in
                fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
            }
        }
    }

    private var filteredFields: [SchemaField] {
        let fields = activeSchemaResult?.fields ?? []
        let query = fieldSearch.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !query.isEmpty else { return fields }
        let terms = query.split(whereSeparator: \.isWhitespace)
        return fields.filter { field in
            let values = [field.path, field.type]
            return terms.allSatisfy { term in
                values.contains { $0.localizedCaseInsensitiveContains(String(term)) }
            }
        }
    }

    private var isActiveTabLoading: Bool {
        activeTab == .objects ? objectsLoading : schemaLoading
    }

    var body: some View {
        VStack(spacing: 0) {
            sheetHeader
            Divider()
            sheetControls
            Divider()
            sheetBody
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            Divider()
            sheetFooter
        }
        .frame(minWidth: 680, idealWidth: 840, maxWidth: .infinity, minHeight: 460, idealHeight: 580, maxHeight: .infinity)
        .onChange(of: localNamespace) {
            selectedUID = nil
        }
        .onChange(of: objectSearch) {
            if let uid = selectedUID, !filteredObjects.contains(where: { $0.id == uid }) {
                selectedUID = nil
            }
        }
        .task(id: objectsKey) {
            await loadObjects(for: objectsKey)
        }
        .task(id: activeTab == .schema ? schemaKey : nil) {
            guard activeTab == .schema else { return }
            await loadSchema(for: schemaKey)
        }
    }

    private var sheetHeader: some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 8) {
                    Text(resource.kind.isEmpty ? resource.resource : resource.kind)
                        .font(.headline)
                    Text(discoveryScopeLabel(namespaced: resource.namespaced))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Color.secondary.opacity(0.12), in: RoundedRectangle(cornerRadius: 4))
                }
                Text(resource.id)
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
            Spacer(minLength: 8)
            Picker(localized("discoveryBrowseMode"), selection: $activeTab) {
                ForEach(CustomBrowseTab.allCases) { tab in
                    Text(tab.title).tag(tab)
                }
            }
            .labelsHidden()
            .pickerStyle(.segmented)
            .controlSize(.small)
            .fixedSize()
            Button {
                refreshActiveTab()
            } label: {
                Label(localized("refresh"), systemImage: "arrow.clockwise")
            }
            .labelStyle(.iconOnly)
            .buttonStyle(.bordered)
            .controlSize(.small)
            .disabled(isActiveTabLoading)
            .help(localized("refresh"))
            Button(localized("close"), role: .cancel, action: onClose)
                .keyboardShortcut(.cancelAction)
                .controlSize(.small)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
    }

    @ViewBuilder
    private var sheetControls: some View {
        HStack(spacing: 10) {
            if activeTab == .objects {
                if resource.namespaced {
                    NamespacePicker(
                        selection: $localNamespace,
                        namespaces: session.namespaces,
                        loading: session.namespacesLoading,
                        limited: session.namespacesLimited,
                        arrowEdge: .bottom
                    )
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .frame(maxWidth: 220)
                }
                CustomSearchField(text: $objectSearch, prompt: localized("findObjects"))
            } else {
                Text(String(format: localized("schemaVersionNote"), resource.version))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Spacer(minLength: 8)
                CustomSearchField(text: $fieldSearch, prompt: localized("findSchemaFields"))
                    .frame(maxWidth: 260)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
    }

    @ViewBuilder
    private var sheetBody: some View {
        switch activeTab {
        case .objects:
            objectsContent
        case .schema:
            schemaContent
        }
    }

    @ViewBuilder
    private var objectsContent: some View {
        if !resource.browsable {
            ContentUnavailableView(
                localized("discoveryNotBrowsableNotice"),
                systemImage: "lock"
            )
        } else if let error = activeObjectsError {
            CustomLoadErrorView(
                title: localized("customLoadFailed"),
                message: localized(error.rawValue),
                loading: objectsLoading
            ) {
                objectsRevision += 1
            }
        } else if let result = activeObjectsResult {
            VStack(spacing: 0) {
                if result.truncated {
                    CustomTruncationBanner(message: localized("customObjectsTruncated"))
                    Divider()
                }
                if filteredObjects.isEmpty {
                    if !objectSearch.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        ContentUnavailableView.search(text: objectSearch)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    } else {
                        ContentUnavailableView(
                            localized("emptyCustomObjects"),
                            systemImage: "tray"
                        )
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                } else {
                    CustomResourceObjectsTable(
                        items: filteredObjects,
                        namespaced: result.namespaced,
                        selection: $selectedUID
                    )
                }
            }
        } else {
            ProgressView(localized("loadingCustomObjects"))
                .controlSize(.small)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    @ViewBuilder
    private var schemaContent: some View {
        if let error = activeSchemaError {
            CustomLoadErrorView(
                title: localized("schemaLoadFailed"),
                message: error == .notFound
                    ? localized("schemaUnavailable")
                    : localized(error.rawValue),
                hint: localized("schemaErrorDoesNotBlockObjects"),
                loading: schemaLoading
            ) {
                schemaRevision += 1
            }
        } else if let schema = activeSchemaResult {
            CustomSchemaView(
                schema: schema,
                fields: filteredFields,
                fieldSearch: fieldSearch,
                requestedVersion: resource.version
            )
        } else {
            ProgressView(localized("loadingSchema"))
                .controlSize(.small)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private var sheetFooter: some View {
        HStack(spacing: 10) {
            if activeTab == .objects, let result = activeObjectsResult {
                Text("\(localized("objects"))  \(filteredObjects.count)")
                    .monospacedDigit()
                    .foregroundStyle(.primary)
                if result.truncated {
                    Text(localized("discoveryTruncatedShort"))
                        .foregroundStyle(.orange)
                }
            } else if activeTab == .schema, let schema = activeSchemaResult {
                Text("\(localized("schemaFields"))  \(filteredFields.count)")
                    .monospacedDigit()
                    .foregroundStyle(.primary)
                if schema.truncated {
                    Text(localized("discoveryTruncatedShort"))
                        .foregroundStyle(.orange)
                }
            } else {
                Text(activeTab.title)
                    .foregroundStyle(.secondary)
            }
            Spacer()
            if isActiveTabLoading {
                ProgressView().controlSize(.small)
            }
            Label(localized("readOnly"), systemImage: "lock")
        }
        .font(.caption)
        .foregroundStyle(.secondary)
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
    }

    private func refreshActiveTab() {
        switch activeTab {
        case .objects:
            objectsRevision += 1
        case .schema:
            schemaRevision += 1
        }
    }

    private func loadObjects(for key: CustomObjectsRequestKey) async {
        guard resource.browsable else { return }
        if (loadedObjectsKey == key && objectsResult != nil) || (objectsErrorKey == key && objectsError != nil) {
            return
        }
        objectsLoading = true
        objectsResult = nil
        loadedObjectsKey = nil
        objectsError = nil
        objectsErrorKey = nil
        selectedUID = nil
        defer {
            if !Task.isCancelled && objectsKey == key {
                objectsLoading = false
            }
        }
        do {
            let result = try await session.customResources(for: resource, namespace: key.namespace)
            guard !Task.isCancelled, objectsKey == key else { return }
            objectsResult = result
            loadedObjectsKey = key
        } catch is CancellationError {
            return
        } catch let problem {
            guard !Task.isCancelled, objectsKey == key else { return }
            objectsError = problem as? BridgeError ?? .unreachable
            objectsErrorKey = key
        }
    }

    private func loadSchema(for key: CustomSchemaRequestKey) async {
        if (loadedSchemaKey == key && schemaResult != nil) || (schemaErrorKey == key && schemaError != nil) {
            return
        }
        schemaLoading = true
        schemaResult = nil
        loadedSchemaKey = nil
        schemaError = nil
        schemaErrorKey = nil
        defer {
            if !Task.isCancelled && schemaKey == key {
                schemaLoading = false
            }
        }
        do {
            let result = try await session.customSchema(for: resource)
            guard !Task.isCancelled, schemaKey == key else { return }
            schemaResult = result
            loadedSchemaKey = key
        } catch is CancellationError {
            return
        } catch let problem {
            guard !Task.isCancelled, schemaKey == key else { return }
            schemaError = problem as? BridgeError ?? .unreachable
            schemaErrorKey = key
        }
    }
}

// MARK: - Sheet Subviews

private struct CustomSearchField: View {
    @Binding var text: String
    let prompt: String

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass")
                .font(.caption)
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            TextField(prompt, text: $text)
                .textFieldStyle(.plain)
                .controlSize(.small)
            if !text.isEmpty {
                Button {
                    text = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                .buttonStyle(.borderless)
                .accessibilityLabel(localized("cancel"))
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
        .overlay(
            RoundedRectangle(cornerRadius: 6)
                .stroke(Color.secondary.opacity(0.25), lineWidth: 1)
        )
    }
}

private struct CustomTruncationBanner: View {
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
        .padding(.horizontal, 16)
        .padding(.vertical, 7)
        .background(Color.orange.opacity(0.08))
    }
}

private struct CustomLoadErrorView: View {
    let title: String
    let message: String
    var hint: String? = nil
    let loading: Bool
    let onRetry: () -> Void

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 24, weight: .regular))
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            Text(title)
                .font(.headline)
            Text(message)
                .font(.callout)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
            if let hint, !hint.isEmpty {
                Text(hint)
                    .font(.caption)
                    .foregroundStyle(.tertiary)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Button(localized("retry"), action: onRetry)
                .controlSize(.small)
                .disabled(loading)
                .padding(.top, 2)
        }
        .frame(maxWidth: 420)
        .padding(24)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

private struct CustomResourceObjectsTable: View {
    let items: [CustomResourceItem]
    let namespaced: Bool
    @Binding var selection: String?

    @ViewState private var sortOrder = [KeyPathComparator(\CustomResourceItem.name)]

    private var sortedItems: [CustomResourceItem] {
        items.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedItems, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { item in
                Text(item.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(item.name)
            }
            .width(min: 180, ideal: 320)

            TableColumn("Namespace", value: \.namespace) { item in
                let display = namespaced && !item.namespace.isEmpty ? item.namespace : "—"
                Text(display)
                    .font(.system(size: 12.5))
                    .foregroundStyle(display == "—" ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(item.namespace)
            }
            .width(min: 100, ideal: 180)

            TableColumn(localized("age"), value: \.createdAt) { item in
                ageCell(createdAt: Int64(item.createdAt))
            }
            .width(min: 60, ideal: 80)
        }
        .tableStyle(.inset)
        .contextMenu(forSelectionType: String.self) { ids in
            if let id = ids.first, let item = items.first(where: { $0.id == id }) {
                Button(localized("copyResourceName")) { copyToPasteboard(item.name) }
                if namespaced && !item.namespace.isEmpty {
                    Button(localized("copyTarget")) { copyToPasteboard("\(item.namespace)/\(item.name)") }
                }
                if !item.uid.isEmpty {
                    Button(localized("copyUID")) { copyToPasteboard(item.uid) }
                }
            }
        }
        .onCopyCommand {
            guard let id = selection,
                  let item = items.first(where: { $0.id == id }) else {
                return []
            }
            return [NSItemProvider(object: item.name as NSString)]
        }
    }
}

private struct CustomSchemaView: View {
    let schema: CustomSchema
    let fields: [SchemaField]
    let fieldSearch: String
    let requestedVersion: String

    @ViewState private var versionSort = [KeyPathComparator(\SchemaVersionRow.name)]
    @ViewState private var fieldSort = [KeyPathComparator(\SchemaFieldRow.path)]

    private var sortedVersions: [SchemaVersionRow] {
        schema.versions.enumerated().map { index, version in
            SchemaVersionRow(
                id: "\(index):\(version.name)",
                name: version.name,
                served: version.served,
                storage: version.storage
            )
        }
        .sorted(using: versionSort)
    }

    private var sortedFields: [SchemaFieldRow] {
        fields.enumerated().map { index, field in
            SchemaFieldRow(
                id: "\(index):\(field.path)",
                path: field.path,
                type: field.type,
                required: field.required
            )
        }
        .sorted(using: fieldSort)
    }

    var body: some View {
        VStack(spacing: 0) {
            if schema.truncated {
                CustomTruncationBanner(message: localized("schemaFieldsTruncated"))
                Divider()
            }

            VSplitView {
                VStack(alignment: .leading, spacing: 0) {
                    Text(localized("schemaVersions"))
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 16)
                        .padding(.vertical, 6)
                    Divider()
                    Table(sortedVersions, sortOrder: $versionSort) {
                        TableColumn(localized("version"), value: \.name) { version in
                            HStack(spacing: 6) {
                                Text(version.name)
                                    .font(.system(size: 12.5, design: .monospaced))
                                if version.name == requestedVersion {
                                    Text(localized("schemaActiveVersion"))
                                        .font(.caption2)
                                        .foregroundStyle(.secondary)
                                        .padding(.horizontal, 5)
                                        .padding(.vertical, 1)
                                        .background(Color.secondary.opacity(0.12), in: RoundedRectangle(cornerRadius: 3))
                                }
                            }
                        }
                        .width(min: 120, ideal: 220)

                        TableColumn(localized("served"), value: \.servedSortKey) { version in
                            Text(version.served ? localized("yes") : localized("no"))
                                .font(.caption)
                                .foregroundStyle(version.served ? Color.primary : Color.secondary)
                        }
                        .width(min: 70, ideal: 100)

                        TableColumn(localized("storage"), value: \.storageSortKey) { version in
                            Text(version.storage ? localized("yes") : localized("no"))
                                .font(.caption)
                                .foregroundStyle(version.storage ? Color.primary : Color.secondary)
                        }
                        .width(min: 70, ideal: 100)
                    }
                    .tableStyle(.inset)
                }
                .frame(minHeight: 110, idealHeight: 140)

                VStack(alignment: .leading, spacing: 0) {
                    Text(String(format: localized("schemaFieldsForVersion"), requestedVersion))
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 16)
                        .padding(.vertical, 6)
                    Divider()
                    if sortedFields.isEmpty {
                        if !fieldSearch.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                            ContentUnavailableView.search(text: fieldSearch)
                                .frame(maxWidth: .infinity, maxHeight: .infinity)
                        } else {
                            ContentUnavailableView(
                                localized("emptySchemaFields"),
                                systemImage: "list.bullet.rectangle"
                            )
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                        }
                    } else {
                        Table(sortedFields, sortOrder: $fieldSort) {
                            TableColumn(localized("schemaPath"), value: \.path) { field in
                                Text(field.path)
                                    .font(.system(size: 12, design: .monospaced))
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                                    .textSelection(.enabled)
                                    .help(field.path)
                            }
                            .width(min: 200, ideal: 380)

                            TableColumn(localized("type"), value: \.type) { field in
                                monospacedCell(field.type)
                            }
                            .width(min: 90, ideal: 140)

                            TableColumn(localized("required"), value: \.requiredSortKey) { field in
                                Text(field.required ? localized("yes") : localized("no"))
                                    .font(.caption)
                                    .foregroundStyle(field.required ? Color.primary : Color.secondary)
                            }
                            .width(min: 72, ideal: 90)
                        }
                        .tableStyle(.inset)
                    }
                }
                .frame(minHeight: 180)
            }
        }
    }
}
