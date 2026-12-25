import AppKit
import SwiftUI

@MainActor
enum BrandAssets {
    static let horizontalLockup: NSImage? = {
        guard let url = Bundle.module.url(forResource: "horizontal", withExtension: "svg"),
              let image = NSImage(contentsOf: url) else {
            return nil
        }
        image.isTemplate = true
        return image
    }()

    static let menuSymbol18: NSImage? = {
        let size = NSSize(width: 18, height: 18)
        let image = NSImage(size: size)
        if let url1x = Bundle.module.url(forResource: "NodusTemplate-18", withExtension: "png"),
           let data1x = try? Data(contentsOf: url1x),
           let rep1x = NSBitmapImageRep(data: data1x) {
            rep1x.size = size
            image.addRepresentation(rep1x)
        }
        if let url2x = Bundle.module.url(forResource: "NodusTemplate-18@2x", withExtension: "png"),
           let data2x = try? Data(contentsOf: url2x),
           let rep2x = NSBitmapImageRep(data: data2x) {
            rep2x.size = size
            image.addRepresentation(rep2x)
        }
        guard !image.representations.isEmpty else { return nil }
        image.isTemplate = true
        return image
    }()
}

struct ConnectionStart: View {
    let session: Session
    @ViewState private var targeted = false

    var body: some View {
        VStack(spacing: 0) {
            if let lockup = BrandAssets.horizontalLockup {
                Image(nsImage: lockup)
                    .renderingMode(.template)
                    .resizable()
                    .aspectRatio(contentMode: .fit)
                    .frame(width: 180)
                    .foregroundStyle(.primary)
                    .accessibilityLabel("Nodus")
            } else {
                Text("Nodus").font(.system(size: 32, weight: .semibold)).tracking(-1)
            }
            Text(localized("welcome")).font(.body).foregroundStyle(.secondary).padding(.top, 8)

            VStack(spacing: 12) {
                if session.importing {
                    ProgressView().controlSize(.small)
                } else {
                    openButton
                    Button {
                        session.inspect(FileManager.default.homeDirectoryForCurrentUser
                            .appendingPathComponent(".kube/config"))
                    } label: {
                        Text(localized("useDefault")) + Text(" ~/.kube/config").monospaced()
                    }
                    .buttonStyle(.link)
                }
            }
            .frame(height: 78)
            .padding(.top, 26)
            Text(localized("dropHint")).font(.callout).foregroundStyle(.secondary).padding(.top, 24)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .contentShape(Rectangle())
        .overlay {
            if targeted {
                RoundedRectangle(cornerRadius: 16).stroke(.tint, lineWidth: 2).padding(10)
                    .allowsHitTesting(false)
            }
        }
        .dropDestination(for: URL.self) { urls, _ in
            guard !session.importing, urls.count == 1, let url = urls.first, url.isFileURL else { return false }
            session.inspect(url)
            return true
        } isTargeted: { targeted = $0 }
        .navigationTitle("")
        .overlay(alignment: .bottomTrailing) {
            SettingsLink { Image(systemName: "gearshape") }
                .buttonStyle(.borderless)
                .accessibilityLabel(localized("appSettings"))
                .help(localized("appSettings"))
                .padding(16)
        }
        .toolbarBackground(.hidden, for: .windowToolbar)
    }

    @ViewBuilder private var openButton: some View {
        let button = Button(action: session.chooseFile) {
            Label(localized("open"), systemImage: "folder").fontWeight(.medium)
                .frame(minWidth: 208, minHeight: 28)
        }
        .controlSize(.large)
        .buttonBorderShape(.capsule)
        if #available(macOS 26, *) {
            button.buttonStyle(.glassProminent)
        } else {
            button.buttonStyle(.borderedProminent)
        }
    }
}

struct ContextPicker: View {
    @AppStorage(Preferences.startResource) private var startResource = ResourceKind.pods.rawValue
    let session: Session
    let file: Connection
    @ViewState private var selected = ""
    @ViewState private var namespace = ""
    @ViewState private var loadedContext: String?
    @ViewState private var loadedListing: NamespaceListing?
    @ViewState private var loadingNamespaces = false
    @ViewState private var loadingContext: String?
    @ViewState private var loadTask: Task<Void, Never>?
    @Environment(\.dismiss) private var dismiss

    private var context: KubeContext? {
        file.contexts.first { $0.name == selected }
    }

    private var isSameActiveContext: Bool {
        file.id == session.connection?.id && selected == session.context?.name
    }

    private var pickerNamespaces: [String] {
        if loadedContext == selected, let loadedListing {
            return loadedListing.names
        }
        if isSameActiveContext {
            return session.namespaces
        }
        return []
    }

    private var pickerLoading: Bool {
        if loadingNamespaces && loadingContext == selected {
            return true
        }
        if isSameActiveContext && !(loadedContext == selected && loadedListing != nil) {
            return session.namespacesLoading
        }
        return false
    }

    private var pickerLimited: Bool {
        if loadedContext == selected, let loadedListing {
            return loadedListing.limited
        }
        if isSameActiveContext {
            return session.namespacesLimited
        }
        return false
    }

    private var namespaceStatusHint: String? {
        guard pickerLimited, !pickerLoading else { return nil }
        return pickerNamespaces.isEmpty
            ? localized("namespacesUnavailable")
            : localized("namespacesPartial")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text(localized("context")).font(.title2.weight(.semibold))
            VStack(alignment: .leading, spacing: 6) {
                if file.contexts.count == 1 {
                    Text(file.contexts[0].name).fontWeight(.medium).textSelection(.enabled)
                } else {
                    Picker(localized("context"), selection: $selected) {
                        ForEach(file.contexts) { item in
                            Text(item.name).tag(item.name)
                        }
                    }.labelsHidden().frame(maxWidth: .infinity)
                }
                if let context, !context.server.isEmpty {
                    Text(context.server).font(.system(.callout, design: .monospaced))
                        .foregroundStyle(.secondary).textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            if context?.usable == true {
                Text(localized("trust")).foregroundStyle(.secondary).font(.callout)
            } else {
                Text(localized("unsupported")).foregroundStyle(.orange).font(.callout)
            }
            Divider()
            VStack(alignment: .leading, spacing: 8) {
                LabeledContent("Namespace") {
                    NamespacePicker(
                        selection: $namespace,
                        namespaces: pickerNamespaces,
                        loading: pickerLoading,
                        limited: pickerLimited
                    )
                    .buttonStyle(.bordered)
                    .frame(maxWidth: 260)
                }
                HStack(spacing: 8) {
                    Spacer()
                    if pickerLoading {
                        ProgressView().controlSize(.small)
                    }
                    Button(localized("loadNamespaces"), action: loadNamespaces)
                        .controlSize(.small)
                        .disabled(context?.usable != true || pickerLoading)
                }
                if let namespaceStatusHint {
                    Text(namespaceStatusHint)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
            }
            HStack {
                Spacer()
                Button(localized("cancel")) {
                    cancelLoad()
                    dismiss()
                }.keyboardShortcut(.cancelAction)
                Button(localized("connect")) {
                    cancelLoad()
                    session.connect(file, to: selected, namespace: namespace,
                                    startingAt: Preferences.resource(for: startResource))
                }
                .keyboardShortcut(.defaultAction)
                .disabled(context?.usable != true)
            }.padding(.top, 4)
        }
        .padding(24)
        .frame(width: 460)
        .fixedSize(horizontal: false, vertical: true)
        .onAppear {
            let existing = file.id == session.connection?.id
            let initial = existing ? session.context?.name ?? file.current : file.current
            selected = initial.isEmpty ? file.contexts.first?.name ?? "" : initial
            namespace = existing && selected == session.context?.name ? session.namespace : ""
        }
        .onChange(of: selected) { oldValue, newValue in
            guard !oldValue.isEmpty, oldValue != newValue else { return }
            cancelLoad()
            loadedListing = nil
            loadedContext = nil
            namespace = isSameActiveContext ? session.namespace : ""
        }
        .onDisappear {
            cancelLoad()
        }
    }

    private func loadNamespaces() {
        guard context?.usable == true else { return }
        let targetContext = selected
        cancelLoad()
        loadingNamespaces = true
        loadingContext = targetContext
        loadedListing = nil
        loadedContext = nil
        loadTask = Task {
            let listing = await session.discoverNamespaces(file, to: targetContext)
            guard !Task.isCancelled, selected == targetContext, loadingContext == targetContext else { return }
            loadedListing = listing
            loadedContext = targetContext
            loadingNamespaces = false
            loadingContext = nil
            loadTask = nil
        }
    }

    private func cancelLoad() {
        loadTask?.cancel()
        loadTask = nil
        loadingNamespaces = false
        loadingContext = nil
    }
}
