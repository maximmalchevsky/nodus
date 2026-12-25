import AppKit
import Foundation
import SwiftUI

struct PodTable: NSViewRepresentable {
    let pods: [Pod]
    @Binding var selection: String?
    let showInspector: () -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(parent: self)
    }

    func makeNSView(context: Context) -> NSScrollView {
        let scrollView = NSScrollView()
        scrollView.hasVerticalScroller = true
        scrollView.hasHorizontalScroller = true
        scrollView.autohidesScrollers = true
        scrollView.borderType = .noBorder
        scrollView.drawsBackground = true
        scrollView.backgroundColor = .controlBackgroundColor

        let tableView = PodNSTableView()
        tableView.style = .inset
        tableView.usesAlternatingRowBackgroundColors = false
        tableView.gridStyleMask = []
        tableView.backgroundColor = .clear
        tableView.rowHeight = 32
        tableView.intercellSpacing = NSSize(width: 12, height: 0)
        tableView.allowsColumnReordering = true
        tableView.allowsColumnResizing = true
        tableView.allowsColumnSelection = false
        tableView.allowsMultipleSelection = false
        tableView.allowsEmptySelection = true
        tableView.allowsTypeSelect = true
        tableView.columnAutoresizingStyle = .uniformColumnAutoresizingStyle
        tableView.usesAutomaticRowHeights = false
        tableView.focusRingType = .none
        tableView.autosaveTableColumns = false
        tableView.setAccessibilityLabel(L10n.podsTable)

        for spec in Column.allCases {
            let column = NSTableColumn(identifier: spec.identifier)
            column.title = spec.title
            column.width = spec.defaultWidth
            column.minWidth = spec.minWidth
            column.maxWidth = spec.maxWidth
            column.resizingMask = spec.resizingMask
            column.headerCell.alignment = spec.alignment
            column.sortDescriptorPrototype = NSSortDescriptor(key: spec.rawValue, ascending: true)
            tableView.addTableColumn(column)
        }

        let coordinator = context.coordinator
        coordinator.tableView = tableView
        tableView.dataSource = coordinator
        tableView.delegate = coordinator
        tableView.target = coordinator
        tableView.doubleAction = #selector(Coordinator.handleDoubleClick(_:))
        tableView.sortDescriptors = [NSSortDescriptor(key: Column.name.rawValue, ascending: true)]

        tableView.onCopySelectedPod = { [weak coordinator] in
            coordinator?.copySelectedPodName()
        }
        tableView.onActivateSelectedPod = { [weak coordinator] in
            coordinator?.activateSelectedPod()
        }
        tableView.contextMenuProvider = { [weak coordinator] row in
            coordinator?.makeContextMenu(forRow: row)
        }

        scrollView.documentView = tableView
        coordinator.applyPods(pods, preferredSelection: selection, in: tableView)
        coordinator.startAgeTimer()
        return scrollView
    }

    func updateNSView(_ scrollView: NSScrollView, context: Context) {
        let coordinator = context.coordinator
        coordinator.parent = self
        guard let tableView = scrollView.documentView as? PodNSTableView else { return }

        if coordinator.sourcePods != pods {
            coordinator.applyPods(pods, preferredSelection: selection, in: tableView)
        } else {
            coordinator.syncSelection(to: selection, in: tableView, scrollIfNeeded: true)
        }
    }

    static func dismantleNSView(_ scrollView: NSScrollView, coordinator: Coordinator) {
        coordinator.stopAgeTimer()
        if let tableView = scrollView.documentView as? PodNSTableView {
            tableView.dataSource = nil
            tableView.delegate = nil
            tableView.target = nil
            tableView.doubleAction = nil
            tableView.onCopySelectedPod = nil
            tableView.onActivateSelectedPod = nil
            tableView.contextMenuProvider = nil
        }
    }

    @MainActor
    final class Coordinator: NSObject, NSTableViewDataSource, NSTableViewDelegate {
        var parent: PodTable
        weak var tableView: NSTableView?
        private(set) var sourcePods: [Pod] = []
        private var displayedPods: [Pod] = []
        private var isUpdatingSelection = false
        private var ageTimer: Timer?

        init(parent: PodTable) {
            self.parent = parent
        }

        func startAgeTimer() {
            ageTimer?.invalidate()
            ageTimer = Timer.scheduledTimer(withTimeInterval: 30, repeats: true) { [weak self] _ in
                Task { @MainActor [weak self] in
                    self?.refreshAgeColumn()
                }
            }
        }

        func stopAgeTimer() {
            ageTimer?.invalidate()
            ageTimer = nil
        }

        func applyPods(_ newPods: [Pod], preferredSelection: String?, in tableView: NSTableView) {
            let preservedUID = preferredSelection ?? selectedUID(in: tableView)
            let savedScrollOrigin = tableView.enclosingScrollView?.contentView.bounds.origin

            sourcePods = newPods
            displayedPods = sortedPods(newPods, using: tableView.sortDescriptors)

            isUpdatingSelection = true
            tableView.reloadData()
            isUpdatingSelection = false

            syncSelection(to: preservedUID, in: tableView, scrollIfNeeded: false)

            if let origin = savedScrollOrigin,
               let clipView = tableView.enclosingScrollView?.contentView {
                tableView.tile()
                let maxY = max(0, tableView.bounds.height - clipView.bounds.height)
                let clampedOrigin = NSPoint(x: origin.x, y: min(max(0, origin.y), maxY))
                clipView.scroll(to: clampedOrigin)
                tableView.enclosingScrollView?.reflectScrolledClipView(clipView)
            }
        }

        func syncSelection(to targetUID: String?, in tableView: NSTableView, scrollIfNeeded: Bool) {
            isUpdatingSelection = true
            defer { isUpdatingSelection = false }

            guard let targetUID,
                  let targetRow = displayedPods.firstIndex(where: { $0.uid == targetUID }) else {
                if tableView.selectedRow != -1 {
                    tableView.deselectAll(nil)
                }
                return
            }

            if tableView.selectedRow != targetRow {
                tableView.selectRowIndexes(IndexSet(integer: targetRow), byExtendingSelection: false)
                if scrollIfNeeded {
                    tableView.scrollRowToVisible(targetRow)
                }
            }
        }

        func selectedUID(in tableView: NSTableView) -> String? {
            let row = tableView.selectedRow
            guard row >= 0, row < displayedPods.count else { return nil }
            return displayedPods[row].uid
        }

        func copySelectedPodName() {
            guard let tableView else { return }
            copyPodName(at: tableView.selectedRow)
        }

        func copyPodName(at row: Int) {
            guard row >= 0, row < displayedPods.count else { return }
            let pasteboard = NSPasteboard.general
            pasteboard.clearContents()
            pasteboard.setString(displayedPods[row].name, forType: .string)
        }

        func activateSelectedPod() {
            guard let tableView else { return }
            let row = tableView.selectedRow
            guard row >= 0, row < displayedPods.count else { return }
            let uid = displayedPods[row].uid
            if parent.selection != uid {
                parent.selection = uid
            }
            parent.showInspector()
        }

        func makeContextMenu(forRow row: Int) -> NSMenu? {
            guard row >= 0, row < displayedPods.count else { return nil }

            let menu = NSMenu()

            let copyItem = NSMenuItem(
                title: L10n.copyPodName,
                action: #selector(handleContextCopyPodName(_:)),
                keyEquivalent: "c"
            )
            copyItem.keyEquivalentModifierMask = [.command]
            copyItem.target = self
            copyItem.representedObject = row
            menu.addItem(copyItem)

            menu.addItem(.separator())

            let inspectItem = NSMenuItem(
                title: L10n.showInspector,
                action: #selector(handleContextShowInspector(_:)),
                keyEquivalent: "\r"
            )
            inspectItem.keyEquivalentModifierMask = []
            inspectItem.target = self
            inspectItem.representedObject = row
            menu.addItem(inspectItem)

            return menu
        }

        @objc func handleDoubleClick(_ sender: Any?) {
            guard let tableView else { return }
            let row = tableView.clickedRow
            guard row >= 0, row < displayedPods.count else { return }

            let uid = displayedPods[row].uid
            if tableView.selectedRow != row {
                isUpdatingSelection = true
                tableView.selectRowIndexes(IndexSet(integer: row), byExtendingSelection: false)
                isUpdatingSelection = false
            }
            if parent.selection != uid {
                parent.selection = uid
            }
            parent.showInspector()
        }

        @objc private func handleContextCopyPodName(_ sender: NSMenuItem) {
            guard let row = sender.representedObject as? Int else { return }
            copyPodName(at: row)
        }

        @objc private func handleContextShowInspector(_ sender: NSMenuItem) {
            guard let tableView,
                  let row = sender.representedObject as? Int,
                  row >= 0,
                  row < displayedPods.count else { return }

            let uid = displayedPods[row].uid
            if tableView.selectedRow != row {
                isUpdatingSelection = true
                tableView.selectRowIndexes(IndexSet(integer: row), byExtendingSelection: false)
                isUpdatingSelection = false
            }
            if parent.selection != uid {
                parent.selection = uid
            }
            parent.showInspector()
        }

        private func refreshAgeColumn() {
            guard let tableView else { return }
            let visibleRange = tableView.rows(in: tableView.visibleRect)
            guard visibleRange.length > 0 else { return }
            let ageColumnIndex = tableView.column(withIdentifier: Column.age.identifier)
            guard ageColumnIndex >= 0 else { return }

            let rows = IndexSet(integersIn: visibleRange.location..<(visibleRange.location + visibleRange.length))
            tableView.reloadData(forRowIndexes: rows, columnIndexes: IndexSet(integer: ageColumnIndex))
        }

        // MARK: - NSTableViewDataSource

        func numberOfRows(in tableView: NSTableView) -> Int {
            displayedPods.count
        }

        func tableView(_ tableView: NSTableView, sortDescriptorsDidChange oldDescriptors: [NSSortDescriptor]) {
            let preservedUID = selectedUID(in: tableView) ?? parent.selection
            displayedPods = sortedPods(sourcePods, using: tableView.sortDescriptors)

            isUpdatingSelection = true
            tableView.reloadData()
            isUpdatingSelection = false

            syncSelection(to: preservedUID, in: tableView, scrollIfNeeded: true)
        }

        func tableView(
            _ tableView: NSTableView,
            typeSelectStringFor tableColumn: NSTableColumn?,
            row: Int
        ) -> String? {
            guard row >= 0, row < displayedPods.count else { return nil }
            return displayedPods[row].name
        }

        // MARK: - NSTableViewDelegate

        func tableViewSelectionDidChange(_ notification: Notification) {
            guard !isUpdatingSelection,
                  let tableView = notification.object as? NSTableView else { return }

            let newUID = selectedUID(in: tableView)
            if parent.selection != newUID {
                parent.selection = newUID
            }
        }

        func tableView(_ tableView: NSTableView, rowViewForRow row: Int) -> NSTableRowView? {
            let identifier = NSUserInterfaceItemIdentifier("PodTableRowView")
            let rowView: PodTableRowView
            if let existing = tableView.makeView(withIdentifier: identifier, owner: nil) as? PodTableRowView {
                rowView = existing
            } else {
                rowView = PodTableRowView()
                rowView.identifier = identifier
            }
            rowView.isLastRow = (row == displayedPods.count - 1)
            return rowView
        }

        func tableView(_ tableView: NSTableView, didAdd rowView: NSTableRowView, forRow row: Int) {
            (rowView as? PodTableRowView)?.isLastRow = (row == displayedPods.count - 1)
        }

        func tableView(_ tableView: NSTableView, viewFor tableColumn: NSTableColumn?, row: Int) -> NSView? {
            guard let tableColumn,
                  let column = Column(rawValue: tableColumn.identifier.rawValue),
                  row >= 0,
                  row < displayedPods.count else {
                return nil
            }

            let pod = displayedPods[row]

            switch column {
            case .status:
                let cell = dequeueOrMakeStatusCell(in: tableView, identifier: tableColumn.identifier)
                let statusText = pod.status.isEmpty ? "—" : pod.status
                let tone = PodStatusTone.classify(pod.status)
                cell.configure(status: statusText, tone: tone)
                return cell

            case .name:
                let cell = dequeueOrMakeTextCell(in: tableView, identifier: tableColumn.identifier)
                let tooltip = pod.containers.isEmpty
                    ? pod.name
                    : "\(pod.name)\n" + L10n.containersTooltip(pod.containers.joined(separator: ", "))
                cell.configure(
                    text: pod.name,
                    font: .systemFont(ofSize: 13, weight: .medium),
                    alignment: .left,
                    baseColor: .labelColor,
                    toolTip: tooltip,
                    accessibilityLabel: column.title
                )
                return cell

            case .namespace:
                let cell = dequeueOrMakeTextCell(in: tableView, identifier: tableColumn.identifier)
                let isEmpty = pod.namespace.isEmpty
                cell.configure(
                    text: isEmpty ? "—" : pod.namespace,
                    font: .systemFont(ofSize: 12.5, weight: .regular),
                    alignment: .left,
                    baseColor: isEmpty ? .tertiaryLabelColor : .secondaryLabelColor,
                    toolTip: isEmpty ? nil : pod.namespace,
                    accessibilityLabel: column.title
                )
                return cell

            case .ready:
                let cell = dequeueOrMakeTextCell(in: tableView, identifier: tableColumn.identifier)
                let readyText = "\(pod.ready)/\(pod.total)"
                let isFullyReady = pod.total > 0 && pod.ready >= pod.total
                cell.configure(
                    text: readyText,
                    font: .monospacedSystemFont(ofSize: 12, weight: .regular),
                    alignment: .right,
                    baseColor: isFullyReady ? .labelColor : .secondaryLabelColor,
                    toolTip: readyText,
                    accessibilityLabel: column.title
                )
                return cell

            case .restarts:
                let cell = dequeueOrMakeTextCell(in: tableView, identifier: tableColumn.identifier)
                let restartText = "\(pod.restarts)"
                cell.configure(
                    text: restartText,
                    font: .monospacedSystemFont(ofSize: 12, weight: pod.restarts > 0 ? .medium : .regular),
                    alignment: .right,
                    baseColor: pod.restarts > 0 ? .labelColor : .secondaryLabelColor,
                    toolTip: restartText,
                    accessibilityLabel: column.title
                )
                return cell

            case .node:
                let cell = dequeueOrMakeTextCell(in: tableView, identifier: tableColumn.identifier)
                let isEmpty = pod.node.isEmpty
                cell.configure(
                    text: isEmpty ? "—" : pod.node,
                    font: .systemFont(ofSize: 12.5, weight: .regular),
                    alignment: .left,
                    baseColor: isEmpty ? .tertiaryLabelColor : .secondaryLabelColor,
                    toolTip: isEmpty ? nil : pod.node,
                    accessibilityLabel: column.title
                )
                return cell

            case .ip:
                let cell = dequeueOrMakeTextCell(in: tableView, identifier: tableColumn.identifier)
                let isEmpty = pod.ip.isEmpty
                cell.configure(
                    text: isEmpty ? "—" : pod.ip,
                    font: .monospacedSystemFont(ofSize: 12, weight: .regular),
                    alignment: .left,
                    baseColor: isEmpty ? .tertiaryLabelColor : .secondaryLabelColor,
                    toolTip: isEmpty ? nil : pod.ip,
                    accessibilityLabel: column.title
                )
                return cell

            case .age:
                let cell = dequeueOrMakeTextCell(in: tableView, identifier: tableColumn.identifier)
                let ageText = Self.formatAge(createdAt: pod.createdAt, now: Date())
                let isInvalid = pod.createdAt <= 0
                cell.configure(
                    text: ageText,
                    font: .monospacedSystemFont(ofSize: 12, weight: .regular),
                    alignment: .right,
                    baseColor: isInvalid ? .tertiaryLabelColor : .secondaryLabelColor,
                    toolTip: isInvalid ? nil : Self.formatAbsoluteDate(createdAt: pod.createdAt),
                    accessibilityLabel: column.title
                )
                return cell
            }
        }

        private func dequeueOrMakeTextCell(
            in tableView: NSTableView,
            identifier: NSUserInterfaceItemIdentifier
        ) -> MetricTextCellView {
            if let existing = tableView.makeView(withIdentifier: identifier, owner: nil) as? MetricTextCellView {
                return existing
            }
            let cell = MetricTextCellView()
            cell.identifier = identifier
            return cell
        }

        private func dequeueOrMakeStatusCell(
            in tableView: NSTableView,
            identifier: NSUserInterfaceItemIdentifier
        ) -> StatusTableCellView {
            if let existing = tableView.makeView(withIdentifier: identifier, owner: nil) as? StatusTableCellView {
                return existing
            }
            let cell = StatusTableCellView()
            cell.identifier = identifier
            return cell
        }

        // MARK: - Sorting

        private func sortedPods(_ input: [Pod], using descriptors: [NSSortDescriptor]) -> [Pod] {
            let activeDescriptors = descriptors.isEmpty
                ? [NSSortDescriptor(key: Column.name.rawValue, ascending: true)]
                : descriptors

            return input.sorted { lhs, rhs in
                for descriptor in activeDescriptors {
                    guard let key = descriptor.key,
                          let column = Column(rawValue: key) else { continue }
                    let comparison = Self.compare(lhs, rhs, by: column, ascending: descriptor.ascending)
                    if comparison != .orderedSame {
                        return comparison == .orderedAscending
                    }
                }
                return Self.tieBreak(lhs, rhs)
            }
        }

        private static func compare(
            _ lhs: Pod,
            _ rhs: Pod,
            by column: Column,
            ascending: Bool
        ) -> ComparisonResult {
            switch column {
            case .name:
                let result = lhs.name.localizedStandardCompare(rhs.name)
                return ascending ? result : result.inverted

            case .namespace:
                let result = lhs.namespace.localizedStandardCompare(rhs.namespace)
                return ascending ? result : result.inverted

            case .status:
                let result = lhs.status.localizedStandardCompare(rhs.status)
                return ascending ? result : result.inverted

            case .ready:
                if lhs.ready != rhs.ready {
                    let result: ComparisonResult = lhs.ready < rhs.ready ? .orderedAscending : .orderedDescending
                    return ascending ? result : result.inverted
                }
                if lhs.total != rhs.total {
                    let result: ComparisonResult = lhs.total < rhs.total ? .orderedAscending : .orderedDescending
                    return ascending ? result : result.inverted
                }
                return .orderedSame

            case .restarts:
                if lhs.restarts != rhs.restarts {
                    let result: ComparisonResult = lhs.restarts < rhs.restarts ? .orderedAscending : .orderedDescending
                    return ascending ? result : result.inverted
                }
                return .orderedSame

            case .node:
                return compareOptionalString(lhs.node, rhs.node, ascending: ascending)

            case .ip:
                return compareIPs(lhs.ip, rhs.ip, ascending: ascending)

            case .age:
                let lhsInvalid = lhs.createdAt <= 0
                let rhsInvalid = rhs.createdAt <= 0
                if lhsInvalid != rhsInvalid {
                    return lhsInvalid ? .orderedDescending : .orderedAscending
                }
                if lhs.createdAt != rhs.createdAt {
                    // Ascending age shows youngest pods (larger unix timestamp) first.
                    let result: ComparisonResult = lhs.createdAt > rhs.createdAt ? .orderedAscending : .orderedDescending
                    return ascending ? result : result.inverted
                }
                return .orderedSame
            }
        }

        private static func compareOptionalString(_ lhs: String, _ rhs: String, ascending: Bool) -> ComparisonResult {
            let lhsEmpty = lhs.isEmpty
            let rhsEmpty = rhs.isEmpty
            if lhsEmpty != rhsEmpty {
                return lhsEmpty ? .orderedDescending : .orderedAscending
            }
            let result = lhs.localizedStandardCompare(rhs)
            return ascending ? result : result.inverted
        }

        private static func compareIPs(_ lhs: String, _ rhs: String, ascending: Bool) -> ComparisonResult {
            let lhsEmpty = lhs.isEmpty
            let rhsEmpty = rhs.isEmpty
            if lhsEmpty != rhsEmpty {
                return lhsEmpty ? .orderedDescending : .orderedAscending
            }
            if let lhsOctets = parseIPv4(lhs), let rhsOctets = parseIPv4(rhs) {
                for index in 0..<4 where lhsOctets[index] != rhsOctets[index] {
                    let result: ComparisonResult = lhsOctets[index] < rhsOctets[index]
                        ? .orderedAscending
                        : .orderedDescending
                    return ascending ? result : result.inverted
                }
                return .orderedSame
            }
            let result = lhs.localizedStandardCompare(rhs)
            return ascending ? result : result.inverted
        }

        private static func parseIPv4(_ value: String) -> [UInt8]? {
            let parts = value.split(separator: ".", omittingEmptySubsequences: false)
            guard parts.count == 4 else { return nil }
            var octets: [UInt8] = []
            octets.reserveCapacity(4)
            for part in parts {
                guard let octet = UInt8(part) else { return nil }
                octets.append(octet)
            }
            return octets
        }

        private static func tieBreak(_ lhs: Pod, _ rhs: Pod) -> Bool {
            let nameOrder = lhs.name.localizedStandardCompare(rhs.name)
            if nameOrder != .orderedSame { return nameOrder == .orderedAscending }
            let namespaceOrder = lhs.namespace.localizedStandardCompare(rhs.namespace)
            if namespaceOrder != .orderedSame { return namespaceOrder == .orderedAscending }
            return lhs.uid < rhs.uid
        }

        // MARK: - Formatting

        private static func formatAge(createdAt: Int64, now: Date) -> String {
            guard createdAt > 0 else { return "—" }
            let elapsed = max(0, Int64(now.timeIntervalSince1970) - createdAt)

            let minute: Int64 = 60
            let hour: Int64 = 3_600
            let day: Int64 = 86_400
            let year: Int64 = 365 * day

            if elapsed < minute {
                return String(format: L10n.ageSecondsFormat, elapsed)
            } else if elapsed < hour {
                return String(format: L10n.ageMinutesFormat, elapsed / minute)
            } else if elapsed < day {
                return String(format: L10n.ageHoursFormat, elapsed / hour)
            } else if elapsed < year {
                return String(format: L10n.ageDaysFormat, elapsed / day)
            } else {
                return String(format: L10n.ageYearsFormat, elapsed / year)
            }
        }

        private static func formatAbsoluteDate(createdAt: Int64) -> String {
            let date = Date(timeIntervalSince1970: TimeInterval(createdAt))
            return date.formatted(date: .abbreviated, time: .standard)
        }
    }
}

// MARK: - Columns & Localization

fileprivate extension PodTable {
    enum Column: String, CaseIterable {
        case name
        case status
        case ready
        case restarts
        case age
        case namespace
        case node
        case ip

        var identifier: NSUserInterfaceItemIdentifier {
            NSUserInterfaceItemIdentifier(rawValue)
        }

        var title: String {
            switch self {
            case .name: return L10n.name
            case .status: return L10n.status
            case .ready: return L10n.ready
            case .restarts: return L10n.restarts
            case .age: return L10n.age
            case .namespace: return L10n.namespace
            case .node: return L10n.node
            case .ip: return L10n.ip
            }
        }

        var defaultWidth: CGFloat {
            switch self {
            case .name: return 230
            case .status: return 148
            case .ready: return 72
            case .restarts: return 84
            case .age: return 68
            case .namespace: return 132
            case .node: return 160
            case .ip: return 130
            }
        }

        var minWidth: CGFloat {
            switch self {
            case .name: return 140
            case .status: return 104
            case .ready: return 56
            case .restarts: return 62
            case .age: return 50
            case .namespace: return 84
            case .node: return 96
            case .ip: return 108
            }
        }

        var maxWidth: CGFloat {
            switch self {
            case .name: return 1200
            case .status: return 320
            case .ready: return 120
            case .restarts: return 140
            case .age: return 120
            case .namespace: return 400
            case .node: return 520
            case .ip: return 300
            }
        }

        var resizingMask: NSTableColumn.ResizingOptions {
            switch self {
            case .name, .namespace, .node:
                return [.userResizingMask, .autoresizingMask]
            case .status, .ready, .restarts, .ip, .age:
                return [.userResizingMask]
            }
        }

        var alignment: NSTextAlignment {
            switch self {
            case .ready, .restarts, .age:
                return .right
            case .name, .namespace, .status, .node, .ip:
                return .left
            }
        }
    }

    enum L10n {
        static var name: String { String(localized: "Name", table: "Table", bundle: .module) }
        static var namespace: String { String(localized: "Namespace", table: "Table", bundle: .module) }
        static var status: String { String(localized: "Status", table: "Table", bundle: .module) }
        static var ready: String { String(localized: "Ready", table: "Table", bundle: .module) }
        static var restarts: String { String(localized: "Restarts", table: "Table", bundle: .module) }
        static var node: String { String(localized: "Node", table: "Table", bundle: .module) }
        static var ip: String { String(localized: "IP", table: "Table", bundle: .module) }
        static var age: String { String(localized: "Age", table: "Table", bundle: .module) }
        static var podsTable: String { String(localized: "Pods", table: "Table", bundle: .module) }
        static var copyPodName: String { String(localized: "Copy Pod Name", table: "Table", bundle: .module) }
        static var showInspector: String { String(localized: "Show Inspector", table: "Table", bundle: .module) }

        static var healthy: String { String(localized: "Healthy", table: "Table", bundle: .module) }
        static var pending: String { String(localized: "In progress", table: "Table", bundle: .module) }
        static var completed: String { String(localized: "Completed", table: "Table", bundle: .module) }
        static var error: String { String(localized: "Error", table: "Table", bundle: .module) }
        static var unknown: String { String(localized: "Unknown", table: "Table", bundle: .module) }

        static var ageSecondsFormat: String { String(localized: "%llds", table: "Table", bundle: .module) }
        static var ageMinutesFormat: String { String(localized: "%lldm", table: "Table", bundle: .module) }
        static var ageHoursFormat: String { String(localized: "%lldh", table: "Table", bundle: .module) }
        static var ageDaysFormat: String { String(localized: "%lldd", table: "Table", bundle: .module) }
        static var ageYearsFormat: String { String(localized: "%lldy", table: "Table", bundle: .module) }

        static func containersTooltip(_ containers: String) -> String {
            String(format: String(localized: "Containers: %@", table: "Table", bundle: .module), containers)
        }

        static func statusAccessibility(severity: String) -> String {
            String(format: String(localized: "Status, %@", table: "Table", bundle: .module), severity)
        }
    }
}

private extension ComparisonResult {
    var inverted: ComparisonResult {
        switch self {
        case .orderedAscending: return .orderedDescending
        case .orderedDescending: return .orderedAscending
        case .orderedSame: return .orderedSame
        }
    }
}

// MARK: - Semantic Status Classification

enum PodStatusTone: Sendable {
    case healthy
    case pending
    case completed
    case error
    case unknown

    var color: NSColor {
        switch self {
        case .healthy: return .systemGreen
        case .pending: return .systemOrange
        case .completed: return .systemBlue
        case .error: return .systemRed
        case .unknown: return .systemGray
        }
    }

    var accessibilityLabel: String {
        switch self {
        case .healthy: return PodTable.L10n.healthy
        case .pending: return PodTable.L10n.pending
        case .completed: return PodTable.L10n.completed
        case .error: return PodTable.L10n.error
        case .unknown: return PodTable.L10n.unknown
        }
    }

    static func classify(_ rawStatus: String) -> PodStatusTone {
        let normalized = rawStatus.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        switch normalized {
        case "running", "active", "ready":
            return .healthy
        case "succeeded", "completed":
            return .completed
        case "pending", "containercreating", "podinitializing", "terminating", "creating", "waiting":
            return .pending
        case "crashloopbackoff", "error", "failed", "imagepullbackoff", "errimagepull",
             "oomkilled", "evicted", "createcontainererror", "createcontainerconfigerror",
             "invalidimagename", "runcontainererror", "deadlineexceeded":
            return .error
        case "", "unknown":
            return .unknown
        default:
            if normalized.hasPrefix("init:") {
                return normalized.contains("error") || normalized.contains("crash") || normalized.contains("backoff")
                    ? .error
                    : .pending
            }
            if normalized.contains("error") || normalized.contains("fail") || normalized.contains("crash")
                || normalized.contains("oom") || normalized.contains("backoff")
                || normalized.contains("unschedulable") || normalized.contains("denied") {
                return .error
            }
            return .unknown
        }
    }
}

// MARK: - Native AppKit Views

private final class PodTableRowView: NSTableRowView {
    var isLastRow = false {
        didSet {
            if oldValue != isLastRow { needsDisplay = true }
        }
    }

    override var isSelected: Bool {
        didSet {
            if oldValue != isSelected { needsDisplay = true }
        }
    }

    override var isNextRowSelected: Bool {
        didSet {
            if oldValue != isNextRowSelected { needsDisplay = true }
        }
    }

    override func drawBackground(in dirtyRect: NSRect) {
        super.drawBackground(in: dirtyRect)

        guard !isSelected, !isNextRowSelected, !isLastRow else { return }

        let scale = window?.backingScaleFactor ?? 2.0
        let lineHeight = 1.0 / max(scale, 1.0)
        let inset: CGFloat = 12
        let width = max(0, bounds.width - inset * 2)
        guard width > 0 else { return }

        let separatorRect = NSRect(
            x: inset,
            y: bounds.height - lineHeight,
            width: width,
            height: lineHeight
        )
        NSColor.separatorColor.withAlphaComponent(0.32).setFill()
        separatorRect.fill()
    }
}

private final class PodNSTableView: NSTableView {
    var onCopySelectedPod: (() -> Void)?
    var onActivateSelectedPod: (() -> Void)?
    var contextMenuProvider: ((Int) -> NSMenu?)?

    override func menu(for event: NSEvent) -> NSMenu? {
        let point = convert(event.locationInWindow, from: nil)
        let row = row(at: point)
        guard row >= 0 else { return nil }
        return contextMenuProvider?(row)
    }

    @objc func copy(_ sender: Any?) {
        onCopySelectedPod?()
    }

    override func validateUserInterfaceItem(_ item: any NSValidatedUserInterfaceItem) -> Bool {
        if item.action == #selector(copy(_:)) {
            return selectedRow >= 0 && selectedRow < numberOfRows
        }
        return super.validateUserInterfaceItem(item)
    }

    override func keyDown(with event: NSEvent) {
        let modifiers = event.modifierFlags
            .intersection(.deviceIndependentFlagsMask)
            .subtracting([.capsLock, .numericPad, .function])
        if modifiers == .command {
            let characters = event.charactersIgnoringModifiers?.lowercased()
            if characters == "c" || characters == "с" || (characters == nil && event.keyCode == 8) {
                onCopySelectedPod?()
                return
            }
        }
        if modifiers.isEmpty && (event.keyCode == 36 || event.keyCode == 76) {
            onActivateSelectedPod?()
            return
        }
        super.keyDown(with: event)
    }
}

private final class MetricTextCellView: NSTableCellView {
    private let label = NSTextField(labelWithString: "")
    private var baseTextColor: NSColor = .labelColor

    override var backgroundStyle: NSView.BackgroundStyle {
        didSet { updateTextColor() }
    }

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        setup()
    }

    required init?(coder: NSCoder) {
        super.init(coder: coder)
        setup()
    }

    private func setup() {
        label.translatesAutoresizingMaskIntoConstraints = false
        label.lineBreakMode = .byTruncatingTail
        label.maximumNumberOfLines = 1
        label.usesSingleLineMode = true
        label.cell?.truncatesLastVisibleLine = true
        addSubview(label)
        textField = label

        NSLayoutConstraint.activate([
            label.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 2),
            label.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -2),
            label.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
    }

    func configure(
        text: String,
        font: NSFont,
        alignment: NSTextAlignment,
        baseColor: NSColor,
        toolTip: String?,
        accessibilityLabel: String
    ) {
        label.stringValue = text
        label.font = font
        label.alignment = alignment
        label.setAccessibilityLabel(accessibilityLabel)
        baseTextColor = baseColor
        self.toolTip = toolTip
        updateTextColor()
    }

    private func updateTextColor() {
        label.textColor = backgroundStyle == .emphasized ? .alternateSelectedControlTextColor : baseTextColor
    }
}

private final class StatusTableCellView: NSTableCellView {
    private let dotView = StatusDotView()
    private let label = NSTextField(labelWithString: "")

    override var backgroundStyle: NSView.BackgroundStyle {
        didSet {
            let emphasized = backgroundStyle == .emphasized
            dotView.isEmphasized = emphasized
            label.textColor = emphasized ? .alternateSelectedControlTextColor : .labelColor
        }
    }

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        setup()
    }

    required init?(coder: NSCoder) {
        super.init(coder: coder)
        setup()
    }

    private func setup() {
        dotView.translatesAutoresizingMaskIntoConstraints = false
        dotView.setAccessibilityElement(false)
        dotView.setContentHuggingPriority(.required, for: .horizontal)
        dotView.setContentCompressionResistancePriority(.required, for: .horizontal)

        label.translatesAutoresizingMaskIntoConstraints = false
        label.font = .systemFont(ofSize: 13, weight: .regular)
        label.lineBreakMode = .byTruncatingTail
        label.maximumNumberOfLines = 1
        label.usesSingleLineMode = true
        label.cell?.truncatesLastVisibleLine = true

        addSubview(dotView)
        addSubview(label)
        textField = label

        NSLayoutConstraint.activate([
            dotView.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 2),
            dotView.centerYAnchor.constraint(equalTo: centerYAnchor),
            dotView.widthAnchor.constraint(equalToConstant: 8),
            dotView.heightAnchor.constraint(equalToConstant: 8),

            label.leadingAnchor.constraint(equalTo: dotView.trailingAnchor, constant: 8),
            label.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -2),
            label.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
    }

    func configure(status: String, tone: PodStatusTone) {
        dotView.dotColor = tone.color
        label.stringValue = status
        toolTip = status

        let accessibleLabel = PodTable.L10n.statusAccessibility(severity: tone.accessibilityLabel)
        label.setAccessibilityLabel(accessibleLabel)
        label.textColor = backgroundStyle == .emphasized ? .alternateSelectedControlTextColor : .labelColor
    }
}

private final class StatusDotView: NSView {
    var dotColor: NSColor = .systemGray {
        didSet { needsDisplay = true }
    }

    var isEmphasized = false {
        didSet { needsDisplay = true }
    }

    override var intrinsicContentSize: NSSize {
        NSSize(width: 8, height: 8)
    }

    override func draw(_ dirtyRect: NSRect) {
        super.draw(dirtyRect)
        let insetRect = bounds.insetBy(dx: 0.5, dy: 0.5)
        let path = NSBezierPath(ovalIn: insetRect)
        dotColor.setFill()
        path.fill()

        let strokeColor = isEmphasized
            ? NSColor.white.withAlphaComponent(0.7)
            : NSColor.labelColor.withAlphaComponent(0.08)
        strokeColor.setStroke()
        path.lineWidth = isEmphasized ? 1.0 : 0.5
        path.stroke()
    }
}
