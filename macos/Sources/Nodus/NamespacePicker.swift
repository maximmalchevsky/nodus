import SwiftUI

struct NamespacePickerDefaultLabel: View {
    let selection: String

    var body: some View {
        HStack(spacing: 6) {
            Text(selection.isEmpty ? localized("all") : selection)
                .lineLimit(1)
                .truncationMode(.middle)
                .foregroundStyle(.primary)
            Spacer(minLength: 4)
            Image(systemName: "chevron.up.chevron.down")
                .font(.caption2.weight(.semibold))
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .contentShape(Rectangle())
    }
}

struct NamespacePicker<Label: View>: View {
    @Binding var selection: String
    let namespaces: [String]
    let loading: Bool
    let limited: Bool
    var arrowEdge: Edge = .bottom
    @ViewBuilder let label: () -> Label

    @ViewState private var isPresented = false

    var body: some View {
        Button {
            isPresented.toggle()
        } label: {
            label()
        }
        .accessibilityLabel(Text("Namespace"))
        .accessibilityValue(Text(selection.isEmpty ? localized("all") : selection))
        .popover(isPresented: $isPresented, arrowEdge: arrowEdge) {
            NamespacePopoverContent(
                selection: selection,
                namespaces: namespaces,
                loading: loading,
                limited: limited,
                onSelect: { chosen in
                    selection = chosen
                    isPresented = false
                },
                onDismiss: {
                    isPresented = false
                }
            )
        }
    }
}

extension NamespacePicker where Label == NamespacePickerDefaultLabel {
    init(
        selection: Binding<String>,
        namespaces: [String],
        loading: Bool,
        limited: Bool,
        arrowEdge: Edge = .bottom
    ) {
        let currentSelection = selection.wrappedValue
        self._selection = selection
        self.namespaces = namespaces
        self.loading = loading
        self.limited = limited
        self.arrowEdge = arrowEdge
        self.label = {
            NamespacePickerDefaultLabel(selection: currentSelection)
        }
    }
}

private struct NamespacePopoverContent: View {
    private enum Option: Hashable, Identifiable {
        case all
        case named(String)
        case custom(String)

        var id: String {
            switch self {
            case .all: return "\u{0}all"
            case .named(let name): return "\u{0}named:\(name)"
            case .custom(let name): return "\u{0}custom:\(name)"
            }
        }

        var value: String {
            switch self {
            case .all: return ""
            case .named(let name), .custom(let name): return name
            }
        }
    }

    let selection: String
    let namespaces: [String]
    let loading: Bool
    let limited: Bool
    let onSelect: (String) -> Void
    let onDismiss: () -> Void

    @ViewState private var query = ""
    @ViewState private var highlightedIndex: Int?
    @FocusState private var searchFocused: Bool

    private var trimmedQuery: String {
        query.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var knownNamespaces: [String] {
        var unique = Set(namespaces.filter { !$0.isEmpty })
        if !selection.isEmpty {
            unique.insert(selection)
        }
        return unique.sorted { $0.localizedStandardCompare($1) == .orderedAscending }
    }

    private var filteredNamespaces: [String] {
        let q = trimmedQuery
        guard !q.isEmpty else { return knownNamespaces }
        return knownNamespaces.filter { $0.localizedCaseInsensitiveContains(q) }
    }

    private var showAllOption: Bool {
        let q = trimmedQuery
        if q.isEmpty { return true }
        return localized("all").localizedCaseInsensitiveContains(q)
            || "all".localizedCaseInsensitiveContains(q)
    }

    private var customCandidate: String? {
        let q = trimmedQuery
        guard !q.isEmpty,
              isValidNamespaceName(q),
              !knownNamespaces.contains(q) else {
            return nil
        }
        return q
    }

    private var options: [Option] {
        var list: [Option] = []
        if showAllOption {
            list.append(.all)
        }
        for name in filteredNamespaces {
            list.append(.named(name))
        }
        if let custom = customCandidate {
            list.append(.custom(custom))
        }
        return list
    }

    private var showInvalidHint: Bool {
        let q = trimmedQuery
        return !q.isEmpty
            && filteredNamespaces.isEmpty
            && customCandidate == nil
            && !knownNamespaces.contains(q)
            && !isValidNamespaceName(q)
    }

    private var statusHint: String? {
        if limited && !loading {
            return knownNamespaces.isEmpty
                ? localized("namespacesUnavailable")
                : localized("namespacesPartial")
        }
        return nil
    }

    var body: some View {
        let currentOptions = options
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 6) {
                Image(systemName: "magnifyingglass")
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .accessibilityHidden(true)
                TextField(localized("findNamespace"), text: $query)
                    .textFieldStyle(.plain)
                    .font(.callout)
                    .focused($searchFocused)
                    .accessibilityLabel(localized("findNamespace"))
                    .onSubmit {
                        confirmSelection(in: currentOptions)
                    }
                if !query.isEmpty {
                    Button {
                        query = ""
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(localized("cancel"))
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 6)
            .background(
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .fill(Color.primary.opacity(0.06))
            )
            .padding(8)

            Divider()

            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 2) {
                        if currentOptions.isEmpty && !loading {
                            Text(showInvalidHint
                                 ? localized("invalidNamespace")
                                 : localized("noMatchingNamespaces"))
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 10)
                        } else {
                            ForEach(Array(currentOptions.enumerated()), id: \.element.id) { index, option in
                                optionRow(option, isHighlighted: highlightedIndex == index)
                                    .id(option.id)
                            }
                            if showInvalidHint {
                                Text(localized("invalidNamespace"))
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .padding(.horizontal, 10)
                                    .padding(.top, 4)
                                    .padding(.bottom, 6)
                            }
                        }
                    }
                    .padding(6)
                }
                .frame(maxHeight: 240)
                .fixedSize(horizontal: false, vertical: true)
                .onChange(of: highlightedIndex) {
                    guard let index = highlightedIndex, currentOptions.indices.contains(index) else { return }
                    withAnimation(.easeOut(duration: 0.1)) {
                        proxy.scrollTo(currentOptions[index].id, anchor: .center)
                    }
                }
            }

            if loading || statusHint != nil {
                Divider()
                HStack(spacing: 6) {
                    if loading {
                        ProgressView()
                            .controlSize(.small)
                        Text(localized("loadingNamespaces"))
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    } else if let statusHint {
                        Image(systemName: "info.circle")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .accessibilityHidden(true)
                        Text(statusHint)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 7)
            }
        }
        .frame(width: 272)
        .onAppear {
            if let currentIndex = options.firstIndex(where: { $0.value == selection }) {
                highlightedIndex = currentIndex
            } else {
                highlightedIndex = options.isEmpty ? nil : 0
            }
            Task { @MainActor in
                searchFocused = true
            }
        }
        .onChange(of: query) {
            highlightedIndex = options.isEmpty ? nil : 0
        }
        .onKeyPress(.downArrow) {
            moveHighlight(by: 1, count: options.count)
            return .handled
        }
        .onKeyPress(.upArrow) {
            moveHighlight(by: -1, count: options.count)
            return .handled
        }
        .onKeyPress(.return) {
            guard !searchFocused else { return .ignored }
            return confirmSelection(in: options) ? .handled : .ignored
        }
        .onKeyPress(.escape) {
            onDismiss()
            return .handled
        }
        .onExitCommand(perform: onDismiss)
    }

    @ViewBuilder
    private func optionRow(_ option: Option, isHighlighted: Bool) -> some View {
        let isSelected = option.value == selection && {
            if case .custom = option { return false }
            return true
        }()
        Button {
            onSelect(option.value)
        } label: {
            HStack(spacing: 8) {
                switch option {
                case .all:
                    Image(systemName: "square.stack.3d.up")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                        .frame(width: 16)
                        .accessibilityHidden(true)
                    Text(localized("all"))
                        .lineLimit(1)
                case .named(let name):
                    Color.clear
                        .frame(width: 16, height: 1)
                        .accessibilityHidden(true)
                    Text(name)
                        .lineLimit(1)
                        .truncationMode(.middle)
                case .custom(let name):
                    Image(systemName: "plus.circle")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                        .frame(width: 16)
                        .accessibilityHidden(true)
                    Text(String(format: localized("useNamespace"), name))
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
                Spacer(minLength: 4)
                if isSelected {
                    Image(systemName: "checkmark")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.tint)
                        .accessibilityHidden(true)
                }
            }
            .font(.callout)
            .padding(.horizontal, 8)
            .padding(.vertical, 5)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .fill(isHighlighted ? Color.accentColor.opacity(0.14) : Color.clear)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(isSelected ? .isSelected : [])
    }

    private func moveHighlight(by delta: Int, count: Int) {
        guard count > 0 else {
            highlightedIndex = nil
            return
        }
        if let current = highlightedIndex {
            highlightedIndex = min(max(0, current + delta), count - 1)
        } else {
            highlightedIndex = delta > 0 ? 0 : count - 1
        }
    }

    @discardableResult
    private func confirmSelection(in currentOptions: [Option]) -> Bool {
        if let index = highlightedIndex, currentOptions.indices.contains(index) {
            onSelect(currentOptions[index].value)
            return true
        }
        let q = trimmedQuery
        if let exact = currentOptions.first(where: { $0.value == q }) {
            onSelect(exact.value)
            return true
        }
        if let first = currentOptions.first {
            onSelect(first.value)
            return true
        }
        return false
    }
}

private func isValidNamespaceName(_ value: String) -> Bool {
    guard !value.isEmpty, value.utf8.count <= 63 else { return false }
    let bytes = Array(value.utf8)
    func isASCIIAlphanumeric(_ byte: UInt8) -> Bool {
        (byte >= 97 && byte <= 122) || (byte >= 48 && byte <= 57)
    }
    guard isASCIIAlphanumeric(bytes[0]), isASCIIAlphanumeric(bytes[bytes.count - 1]) else {
        return false
    }
    return bytes.allSatisfy { isASCIIAlphanumeric($0) || $0 == 45 }
}
