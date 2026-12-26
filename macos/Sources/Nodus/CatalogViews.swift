import AppKit
import SwiftUI

// MARK: - Catalog Schema

struct CatalogColumn: Identifiable, Sendable {
    enum ValueKind: Sendable {
        case name
        case namespace
        case status
        case number(key: String)
        case ratio(readyKey: String, desiredKey: String)
        case completions(key: String)
        case duration(key: String)
        case boolean(key: String)
        case age(key: String?)
        case mono(key: String)
        case text(key: String)
    }

    let id: String
    let titleKey: String
    let valueKind: ValueKind
    let minWidth: CGFloat
    let idealWidth: CGFloat
    let maxWidth: CGFloat
    let alignment: NSTextAlignment

    var title: String {
        switch titleKey {
        case "Namespace": return "Namespace"
        case "Claim": return "Claim"
        case "StorageClass": return "StorageClass"
        case "Pod Selector": return "Pod Selector"
        default: return localized(titleKey)
        }
    }

    init(
        id: String,
        titleKey: String,
        valueKind: ValueKind,
        minWidth: CGFloat,
        idealWidth: CGFloat,
        maxWidth: CGFloat = 600,
        alignment: NSTextAlignment = .left
    ) {
        self.id = id
        self.titleKey = titleKey
        self.valueKind = valueKind
        self.minWidth = minWidth
        self.idealWidth = idealWidth
        self.maxWidth = maxWidth
        self.alignment = alignment
    }
}

struct CatalogFieldDescriptor: Sendable {
    enum Format: Sendable {
        case text
        case boolean
        case duration
        case timestamp
    }

    let key: String
    let titleKey: String
    var format: Format = .text

    var title: String {
        switch titleKey {
        case "Claim": return "Claim"
        case "StorageClass": return "StorageClass"
        case "Pod Selector": return "Pod Selector"
        default: return localized(titleKey)
        }
    }
}

struct CatalogListDescriptor: Sendable {
    let key: String
    let titleKey: String
    let copyTitleKey: String

    var title: String { localized(titleKey) }
    var copyTitle: String { localized(copyTitleKey) }
}

struct CatalogKindSchema: Sendable {
    let columns: [CatalogColumn]
    let statusKey: String?
    let inspectorFields: [CatalogFieldDescriptor]
    let lists: [CatalogListDescriptor]
}

extension ResourceKind {
    var catalogSchema: CatalogKindSchema? {
        switch self {
        case .pods, .deployments, .health, .incidents, .certificates, .discovery, .topology, .helm, .gitOps, .services, .ingresses, .events, .nodes:
            return nil

        case .namespaceList:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 140, idealWidth: 240, maxWidth: 1200),
                    .init(id: "status", titleKey: "status", valueKind: .status, minWidth: 96, idealWidth: 120, maxWidth: 280),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 56, idealWidth: 72, maxWidth: 140, alignment: .right),
                ],
                statusKey: "status",
                inspectorFields: [],
                lists: []
            )

        case .replicaSets:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 140, idealWidth: 210, maxWidth: 1200),
                    .init(id: "desired", titleKey: "desired", valueKind: .number(key: "desired"), minWidth: 66, idealWidth: 80, maxWidth: 140, alignment: .right),
                    .init(id: "current", titleKey: "current", valueKind: .number(key: "current"), minWidth: 64, idealWidth: 78, maxWidth: 140, alignment: .right),
                    .init(id: "ready", titleKey: "ready", valueKind: .number(key: "ready"), minWidth: 56, idealWidth: 66, maxWidth: 120, alignment: .right),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 52, idealWidth: 64, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 124, maxWidth: 420),
                ],
                statusKey: nil,
                inspectorFields: [
                    .init(key: "desired", titleKey: "desired"),
                    .init(key: "current", titleKey: "current"),
                    .init(key: "ready", titleKey: "ready"),
                ],
                lists: [
                    .init(key: "images", titleKey: "images", copyTitleKey: "copyImage"),
                ]
            )

        case .statefulSets:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 140, idealWidth: 210, maxWidth: 1200),
                    .init(id: "ready", titleKey: "ready", valueKind: .ratio(readyKey: "ready", desiredKey: "desired"), minWidth: 64, idealWidth: 78, maxWidth: 140, alignment: .right),
                    .init(id: "updated", titleKey: "updated", valueKind: .number(key: "updated"), minWidth: 74, idealWidth: 90, maxWidth: 160, alignment: .right),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 52, idealWidth: 64, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 124, maxWidth: 420),
                ],
                statusKey: nil,
                inspectorFields: [
                    .init(key: "desired", titleKey: "desired"),
                    .init(key: "current", titleKey: "current"),
                    .init(key: "ready", titleKey: "ready"),
                    .init(key: "updated", titleKey: "updated"),
                ],
                lists: [
                    .init(key: "images", titleKey: "images", copyTitleKey: "copyImage"),
                ]
            )

        case .daemonSets:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 130, idealWidth: 180, maxWidth: 1200),
                    .init(id: "desired", titleKey: "desired", valueKind: .number(key: "desired"), minWidth: 60, idealWidth: 74, maxWidth: 130, alignment: .right),
                    .init(id: "current", titleKey: "current", valueKind: .number(key: "current"), minWidth: 58, idealWidth: 70, maxWidth: 130, alignment: .right),
                    .init(id: "ready", titleKey: "ready", valueKind: .number(key: "ready"), minWidth: 52, idealWidth: 62, maxWidth: 120, alignment: .right),
                    .init(id: "updated", titleKey: "updated", valueKind: .number(key: "updated"), minWidth: 72, idealWidth: 84, maxWidth: 150, alignment: .right),
                    .init(id: "available", titleKey: "available", valueKind: .number(key: "available"), minWidth: 68, idealWidth: 80, maxWidth: 140, alignment: .right),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 50, idealWidth: 62, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 120, maxWidth: 420),
                ],
                statusKey: nil,
                inspectorFields: [
                    .init(key: "desired", titleKey: "desired"),
                    .init(key: "current", titleKey: "current"),
                    .init(key: "ready", titleKey: "ready"),
                    .init(key: "updated", titleKey: "updated"),
                    .init(key: "available", titleKey: "available"),
                ],
                lists: [
                    .init(key: "images", titleKey: "images", copyTitleKey: "copyImage"),
                ]
            )

        case .jobs:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 140, idealWidth: 200, maxWidth: 1200),
                    .init(id: "status", titleKey: "status", valueKind: .status, minWidth: 86, idealWidth: 104, maxWidth: 260),
                    .init(id: "completions", titleKey: "completions", valueKind: .completions(key: "completions"), minWidth: 78, idealWidth: 94, maxWidth: 160, alignment: .right),
                    .init(id: "duration", titleKey: "duration", valueKind: .duration(key: "duration"), minWidth: 76, idealWidth: 92, maxWidth: 160, alignment: .right),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 52, idealWidth: 64, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 120, maxWidth: 420),
                ],
                statusKey: "status",
                inspectorFields: [
                    .init(key: "completions", titleKey: "completions"),
                    .init(key: "duration", titleKey: "duration", format: .duration),
                    .init(key: "active", titleKey: "active"),
                    .init(key: "failed", titleKey: "failed"),
                ],
                lists: [
                    .init(key: "images", titleKey: "images", copyTitleKey: "copyImage"),
                ]
            )

        case .cronJobs:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 130, idealWidth: 180, maxWidth: 1200),
                    .init(id: "schedule", titleKey: "schedule", valueKind: .mono(key: "schedule"), minWidth: 94, idealWidth: 120, maxWidth: 280),
                    .init(id: "suspend", titleKey: "suspend", valueKind: .boolean(key: "suspend"), minWidth: 56, idealWidth: 68, maxWidth: 120),
                    .init(id: "active", titleKey: "active", valueKind: .number(key: "active"), minWidth: 64, idealWidth: 76, maxWidth: 130, alignment: .right),
                    .init(id: "lastSchedule", titleKey: "lastSchedule", valueKind: .age(key: "lastSchedule"), minWidth: 80, idealWidth: 96, maxWidth: 160, alignment: .right),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 50, idealWidth: 62, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 120, maxWidth: 420),
                ],
                statusKey: nil,
                inspectorFields: [
                    .init(key: "schedule", titleKey: "schedule"),
                    .init(key: "suspend", titleKey: "suspend", format: .boolean),
                    .init(key: "active", titleKey: "active"),
                    .init(key: "lastSchedule", titleKey: "lastSchedule", format: .timestamp),
                    .init(key: "timeZone", titleKey: "timeZone"),
                ],
                lists: [
                    .init(key: "images", titleKey: "images", copyTitleKey: "copyImage"),
                ]
            )

        case .networkPolicies:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 140, idealWidth: 200, maxWidth: 1200),
                    .init(id: "podSelector", titleKey: "Pod Selector", valueKind: .mono(key: "podSelector"), minWidth: 140, idealWidth: 240, maxWidth: 640),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 52, idealWidth: 64, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 124, maxWidth: 420),
                ],
                statusKey: nil,
                inspectorFields: [
                    .init(key: "podSelector", titleKey: "Pod Selector"),
                    .init(key: "ingressRules", titleKey: "ingressRules"),
                    .init(key: "egressRules", titleKey: "egressRules"),
                ],
                lists: [
                    .init(key: "policyTypes", titleKey: "policyTypes", copyTitleKey: "policyTypes"),
                ]
            )

        case .configMaps:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 140, idealWidth: 240, maxWidth: 1200),
                    .init(id: "dataCount", titleKey: "dataCount", valueKind: .number(key: "dataCount"), minWidth: 64, idealWidth: 78, maxWidth: 140, alignment: .right),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 52, idealWidth: 64, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 124, maxWidth: 420),
                ],
                statusKey: nil,
                inspectorFields: [
                    .init(key: "dataCount", titleKey: "dataCount"),
                    .init(key: "immutable", titleKey: "immutable", format: .boolean),
                ],
                lists: [
                    .init(key: "dataKeys", titleKey: "dataKeys", copyTitleKey: "copyKeyName"),
                ]
            )

        case .secrets:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 140, idealWidth: 200, maxWidth: 1200),
                    .init(id: "type", titleKey: "type", valueKind: .text(key: "type"), minWidth: 110, idealWidth: 170, maxWidth: 380),
                    .init(id: "dataCount", titleKey: "dataCount", valueKind: .number(key: "dataCount"), minWidth: 64, idealWidth: 78, maxWidth: 140, alignment: .right),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 52, idealWidth: 64, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 124, maxWidth: 420),
                ],
                statusKey: nil,
                inspectorFields: [
                    .init(key: "type", titleKey: "type"),
                    .init(key: "dataCount", titleKey: "dataCount"),
                    .init(key: "immutable", titleKey: "immutable", format: .boolean),
                ],
                lists: [
                    .init(key: "dataKeys", titleKey: "dataKeys", copyTitleKey: "copyKeyName"),
                ]
            )

        case .persistentVolumeClaims:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 130, idealWidth: 176, maxWidth: 1200),
                    .init(id: "status", titleKey: "status", valueKind: .status, minWidth: 82, idealWidth: 96, maxWidth: 220),
                    .init(id: "capacity", titleKey: "capacity", valueKind: .mono(key: "capacity"), minWidth: 68, idealWidth: 82, maxWidth: 150, alignment: .right),
                    .init(id: "accessModes", titleKey: "accessModes", valueKind: .text(key: "accessModes"), minWidth: 90, idealWidth: 112, maxWidth: 260),
                    .init(id: "volume", titleKey: "volume", valueKind: .mono(key: "volume"), minWidth: 100, idealWidth: 136, maxWidth: 420),
                    .init(id: "storageClass", titleKey: "StorageClass", valueKind: .mono(key: "storageClass"), minWidth: 94, idealWidth: 120, maxWidth: 280),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 50, idealWidth: 62, maxWidth: 120, alignment: .right),
                    .init(id: "namespace", titleKey: "Namespace", valueKind: .namespace, minWidth: 84, idealWidth: 120, maxWidth: 420),
                ],
                statusKey: "status",
                inspectorFields: [
                    .init(key: "volume", titleKey: "volume"),
                    .init(key: "capacity", titleKey: "capacity"),
                    .init(key: "accessModes", titleKey: "accessModes"),
                    .init(key: "storageClass", titleKey: "StorageClass"),
                ],
                lists: []
            )

        case .persistentVolumes:
            return CatalogKindSchema(
                columns: [
                    .init(id: "name", titleKey: "name", valueKind: .name, minWidth: 130, idealWidth: 176, maxWidth: 1200),
                    .init(id: "status", titleKey: "status", valueKind: .status, minWidth: 82, idealWidth: 96, maxWidth: 220),
                    .init(id: "capacity", titleKey: "capacity", valueKind: .mono(key: "capacity"), minWidth: 68, idealWidth: 82, maxWidth: 150, alignment: .right),
                    .init(id: "accessModes", titleKey: "accessModes", valueKind: .text(key: "accessModes"), minWidth: 90, idealWidth: 112, maxWidth: 260),
                    .init(id: "reclaimPolicy", titleKey: "reclaimPolicy", valueKind: .text(key: "reclaimPolicy"), minWidth: 88, idealWidth: 110, maxWidth: 220),
                    .init(id: "claim", titleKey: "Claim", valueKind: .mono(key: "claim"), minWidth: 110, idealWidth: 148, maxWidth: 420),
                    .init(id: "storageClass", titleKey: "StorageClass", valueKind: .mono(key: "storageClass"), minWidth: 94, idealWidth: 120, maxWidth: 280),
                    .init(id: "age", titleKey: "age", valueKind: .age(key: nil), minWidth: 50, idealWidth: 62, maxWidth: 120, alignment: .right),
                ],
                statusKey: "status",
                inspectorFields: [
                    .init(key: "capacity", titleKey: "capacity"),
                    .init(key: "accessModes", titleKey: "accessModes"),
                    .init(key: "reclaimPolicy", titleKey: "reclaimPolicy"),
                    .init(key: "claim", titleKey: "Claim"),
                    .init(key: "storageClass", titleKey: "StorageClass"),
                ],
                lists: []
            )
        }
    }
}

// MARK: - Reusable Catalog Table (AppKit NSTableView)

struct CatalogTable: NSViewRepresentable {
    let kind: ResourceKind
    let schema: CatalogKindSchema
    let items: [CatalogItem]
    @Binding var selection: String?
    let onInspect: () -> Void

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

        let tableView = CatalogNSTableView()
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

        let coordinator = context.coordinator
        coordinator.tableView = tableView
        tableView.dataSource = coordinator
        tableView.delegate = coordinator
        tableView.target = coordinator
        tableView.doubleAction = #selector(Coordinator.handleDoubleClick(_:))

        tableView.onCopySelected = { [weak coordinator] in coordinator?.copySelectedName() }
        tableView.onActivateSelected = { [weak coordinator] in coordinator?.activateSelected() }
        tableView.contextMenuProvider = { [weak coordinator] row in coordinator?.makeContextMenu(forRow: row) }

        scrollView.documentView = tableView
        coordinator.configure(kind: kind, schema: schema, items: items, preferredSelection: selection, in: tableView)
        return scrollView
    }

    func updateNSView(_ scrollView: NSScrollView, context: Context) {
        let coordinator = context.coordinator
        coordinator.parent = self
        guard let tableView = scrollView.documentView as? CatalogNSTableView else { return }

        if coordinator.currentKind != kind {
            coordinator.configure(kind: kind, schema: schema, items: items, preferredSelection: selection, in: tableView)
        } else if coordinator.sourceItems != items {
            coordinator.applyItems(items, preferredSelection: selection, in: tableView)
        } else {
            coordinator.syncSelection(to: selection, in: tableView, scrollIfNeeded: true)
        }
    }

    static func dismantleNSView(_ scrollView: NSScrollView, coordinator: Coordinator) {
        if let tableView = scrollView.documentView as? CatalogNSTableView {
            tableView.dataSource = nil
            tableView.delegate = nil
            tableView.target = nil
            tableView.doubleAction = nil
            tableView.onCopySelected = nil
            tableView.onActivateSelected = nil
            tableView.contextMenuProvider = nil
        }
    }

    @MainActor
    final class Coordinator: NSObject, NSTableViewDataSource, NSTableViewDelegate {
        var parent: CatalogTable
        weak var tableView: NSTableView?
        private(set) var currentKind: ResourceKind?
        private var currentSchema: CatalogKindSchema?
        private(set) var sourceItems: [CatalogItem] = []
        private var displayedItems: [CatalogItem] = []
        private var isUpdatingSelection = false

        init(parent: CatalogTable) {
            self.parent = parent
        }

        func configure(
            kind: ResourceKind,
            schema: CatalogKindSchema,
            items: [CatalogItem],
            preferredSelection: String?,
            in tableView: NSTableView
        ) {
            currentKind = kind
            currentSchema = schema
            tableView.setAccessibilityLabel(kind.title)

            for column in tableView.tableColumns {
                tableView.removeTableColumn(column)
            }
            for col in schema.columns {
                let column = NSTableColumn(identifier: NSUserInterfaceItemIdentifier(col.id))
                column.title = col.title
                column.width = col.idealWidth
                column.minWidth = col.minWidth
                column.maxWidth = col.maxWidth
                column.headerCell.alignment = col.alignment
                column.resizingMask = (col.id == "name" || col.id == "namespace" || col.id == "podSelector" || col.id == "volume" || col.id == "claim")
                    ? [.userResizingMask, .autoresizingMask]
                    : [.userResizingMask]
                column.sortDescriptorPrototype = NSSortDescriptor(key: col.id, ascending: true)
                tableView.addTableColumn(column)
            }
            tableView.sortDescriptors = [NSSortDescriptor(key: "name", ascending: true)]
            applyItems(items, preferredSelection: preferredSelection, in: tableView, resetScroll: true)
        }

        func applyItems(
            _ newItems: [CatalogItem],
            preferredSelection: String?,
            in tableView: NSTableView,
            resetScroll: Bool = false
        ) {
            let preservedID = preferredSelection ?? selectedID(in: tableView)
            let savedScrollOrigin = resetScroll ? NSPoint.zero : tableView.enclosingScrollView?.contentView.bounds.origin

            sourceItems = newItems
            displayedItems = sortedItems(newItems, using: tableView.sortDescriptors)

            isUpdatingSelection = true
            tableView.reloadData()
            isUpdatingSelection = false

            syncSelection(to: preservedID, in: tableView, scrollIfNeeded: false)

            if let origin = savedScrollOrigin,
               let clipView = tableView.enclosingScrollView?.contentView {
                tableView.tile()
                let maxY = max(0, tableView.bounds.height - clipView.bounds.height)
                clipView.scroll(to: NSPoint(x: origin.x, y: min(max(0, origin.y), maxY)))
                tableView.enclosingScrollView?.reflectScrolledClipView(clipView)
            }
        }

        func syncSelection(to targetID: String?, in tableView: NSTableView, scrollIfNeeded: Bool) {
            isUpdatingSelection = true
            defer { isUpdatingSelection = false }

            guard let targetID,
                  let row = displayedItems.firstIndex(where: { $0.id == targetID }) else {
                if tableView.selectedRow != -1 {
                    tableView.deselectAll(nil)
                }
                return
            }

            if tableView.selectedRow != row {
                tableView.selectRowIndexes(IndexSet(integer: row), byExtendingSelection: false)
                if scrollIfNeeded {
                    tableView.scrollRowToVisible(row)
                }
            }
        }

        private func selectedID(in tableView: NSTableView) -> String? {
            let row = tableView.selectedRow
            guard row >= 0, row < displayedItems.count else { return nil }
            return displayedItems[row].id
        }

        func copySelectedName() {
            guard let tableView else { return }
            copyName(at: tableView.selectedRow)
        }

        private func copyName(at row: Int) {
            guard row >= 0, row < displayedItems.count else { return }
            copyToPasteboard(displayedItems[row].name)
        }

        func activateSelected() {
            guard let tableView else { return }
            let row = tableView.selectedRow
            guard row >= 0, row < displayedItems.count else { return }
            let id = displayedItems[row].id
            if parent.selection != id { parent.selection = id }
            parent.onInspect()
        }

        func makeContextMenu(forRow row: Int) -> NSMenu? {
            guard row >= 0, row < displayedItems.count, let kind = currentKind else { return nil }
            let menu = NSMenu()
            let copyItem = NSMenuItem(
                title: kind.copyNameTitle,
                action: #selector(handleContextCopy(_:)),
                keyEquivalent: "c"
            )
            copyItem.keyEquivalentModifierMask = [.command]
            copyItem.target = self
            copyItem.representedObject = row
            menu.addItem(copyItem)
            menu.addItem(.separator())
            let inspectItem = NSMenuItem(
                title: localized("inspector"),
                action: #selector(handleContextInspect(_:)),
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
            guard row >= 0, row < displayedItems.count else { return }
            let id = displayedItems[row].id
            if tableView.selectedRow != row {
                isUpdatingSelection = true
                tableView.selectRowIndexes(IndexSet(integer: row), byExtendingSelection: false)
                isUpdatingSelection = false
            }
            if parent.selection != id { parent.selection = id }
            parent.onInspect()
        }

        @objc private func handleContextCopy(_ sender: NSMenuItem) {
            guard let row = sender.representedObject as? Int else { return }
            copyName(at: row)
        }

        @objc private func handleContextInspect(_ sender: NSMenuItem) {
            guard let tableView,
                  let row = sender.representedObject as? Int,
                  row >= 0,
                  row < displayedItems.count else { return }
            let id = displayedItems[row].id
            if tableView.selectedRow != row {
                isUpdatingSelection = true
                tableView.selectRowIndexes(IndexSet(integer: row), byExtendingSelection: false)
                isUpdatingSelection = false
            }
            if parent.selection != id { parent.selection = id }
            parent.onInspect()
        }

        // MARK: - NSTableViewDataSource

        func numberOfRows(in tableView: NSTableView) -> Int {
            displayedItems.count
        }

        func tableView(_ tableView: NSTableView, sortDescriptorsDidChange oldDescriptors: [NSSortDescriptor]) {
            let preservedID = selectedID(in: tableView) ?? parent.selection
            displayedItems = sortedItems(sourceItems, using: tableView.sortDescriptors)
            isUpdatingSelection = true
            tableView.reloadData()
            isUpdatingSelection = false
            syncSelection(to: preservedID, in: tableView, scrollIfNeeded: true)
        }

        func tableView(_ tableView: NSTableView, typeSelectStringFor tableColumn: NSTableColumn?, row: Int) -> String? {
            guard row >= 0, row < displayedItems.count else { return nil }
            return displayedItems[row].name
        }

        // MARK: - NSTableViewDelegate

        func tableViewSelectionDidChange(_ notification: Notification) {
            guard !isUpdatingSelection, let tableView = notification.object as? NSTableView else { return }
            let newID = selectedID(in: tableView)
            if parent.selection != newID {
                parent.selection = newID
            }
        }

        func tableView(_ tableView: NSTableView, rowViewForRow row: Int) -> NSTableRowView? {
            let identifier = NSUserInterfaceItemIdentifier("CatalogTableRowView")
            let rowView = (tableView.makeView(withIdentifier: identifier, owner: nil) as? CatalogTableRowView)
                ?? {
                    let v = CatalogTableRowView()
                    v.identifier = identifier
                    return v
                }()
            rowView.isLastRow = (row == displayedItems.count - 1)
            return rowView
        }

        func tableView(_ tableView: NSTableView, didAdd rowView: NSTableRowView, forRow row: Int) {
            (rowView as? CatalogTableRowView)?.isLastRow = (row == displayedItems.count - 1)
        }

        func tableView(_ tableView: NSTableView, viewFor tableColumn: NSTableColumn?, row: Int) -> NSView? {
            guard let tableColumn,
                  let schema = currentSchema,
                  let column = schema.columns.first(where: { $0.id == tableColumn.identifier.rawValue }),
                  row >= 0,
                  row < displayedItems.count else {
                return nil
            }

            let item = displayedItems[row]

            switch column.valueKind {
            case .status:
                let id = NSUserInterfaceItemIdentifier("CatalogStatusCell")
                let cell = (tableView.makeView(withIdentifier: id, owner: nil) as? CatalogStatusCellView)
                    ?? {
                        let c = CatalogStatusCellView()
                        c.identifier = id
                        return c
                    }()
                let raw = schema.statusKey.flatMap { item.fields[$0] } ?? ""
                cell.configure(status: raw.isEmpty ? "—" : raw, color: catalogStatusColor(raw), accessibilityLabel: column.title)
                return cell

            default:
                let id = NSUserInterfaceItemIdentifier("CatalogTextCell")
                let cell = (tableView.makeView(withIdentifier: id, owner: nil) as? CatalogTextCellView)
                    ?? {
                        let c = CatalogTextCellView()
                        c.identifier = id
                        return c
                    }()
                let (text, font, color, tip) = Self.display(item: item, column: column)
                cell.configure(
                    text: text,
                    font: font,
                    alignment: column.alignment,
                    baseColor: color,
                    toolTip: tip,
                    accessibilityLabel: column.title
                )
                return cell
            }
        }

        private static func display(
            item: CatalogItem,
            column: CatalogColumn
        ) -> (String, NSFont, NSColor, String?) {
            switch column.valueKind {
            case .name:
                return (item.name, .systemFont(ofSize: 13, weight: .medium), .labelColor, item.name)
            case .namespace:
                let empty = item.namespace.isEmpty
                return (empty ? "—" : item.namespace, .systemFont(ofSize: 12.5), empty ? .tertiaryLabelColor : .secondaryLabelColor, empty ? nil : item.namespace)
            case .status:
                return ("—", .systemFont(ofSize: 13), .secondaryLabelColor, nil)
            case .number(let key):
                guard let raw = item.fields[key], !raw.isEmpty else {
                    return ("—", .monospacedSystemFont(ofSize: 12, weight: .regular), .tertiaryLabelColor, nil)
                }
                return (raw, .monospacedSystemFont(ofSize: 12, weight: .regular), .secondaryLabelColor, raw)
            case .ratio(let readyKey, let desiredKey):
                let r = item.fields[readyKey]
                let d = item.fields[desiredKey]
                guard r != nil || d != nil else {
                    return ("—", .monospacedSystemFont(ofSize: 12, weight: .regular), .tertiaryLabelColor, nil)
                }
                let text = "\(r ?? "—")/\(d ?? "—")"
                let readyInt = r.flatMap(Int64.init)
                let desiredInt = d.flatMap(Int64.init)
                let fullyReady = readyInt != nil && desiredInt != nil && desiredInt! > 0 && readyInt! >= desiredInt!
                return (text, .monospacedSystemFont(ofSize: 12, weight: .regular), fullyReady ? .labelColor : .secondaryLabelColor, text)
            case .completions(let key):
                guard let raw = item.fields[key], !raw.isEmpty else {
                    return ("—", .monospacedSystemFont(ofSize: 12, weight: .regular), .tertiaryLabelColor, nil)
                }
                return (raw, .monospacedSystemFont(ofSize: 12, weight: .regular), .secondaryLabelColor, raw)
            case .duration(let key):
                let formatted = formatDuration(item.fields[key])
                let empty = formatted == "—"
                return (formatted, .monospacedSystemFont(ofSize: 12, weight: .regular), empty ? .tertiaryLabelColor : .secondaryLabelColor, empty ? nil : formatted)
            case .boolean(let key):
                let formatted = formatCatalogBool(item.fields[key])
                let empty = formatted == "—"
                return (formatted, .systemFont(ofSize: 12.5), empty ? .tertiaryLabelColor : .secondaryLabelColor, empty ? nil : formatted)
            case .age(let key):
                let ts: Int64
                if let key {
                    ts = item.fields[key].flatMap(Int64.init) ?? 0
                } else {
                    ts = item.createdAt
                }
                let text = formatCompactAge(createdAt: ts)
                let tip = ts > 0 ? Date(timeIntervalSince1970: TimeInterval(ts)).formatted() : nil
                return (text, .monospacedSystemFont(ofSize: 12, weight: .regular), ts > 0 ? .secondaryLabelColor : .tertiaryLabelColor, tip)
            case .mono(let key):
                guard let raw = item.fields[key], !raw.isEmpty else {
                    return ("—", .monospacedSystemFont(ofSize: 12, weight: .regular), .tertiaryLabelColor, nil)
                }
                return (raw, .monospacedSystemFont(ofSize: 12, weight: .regular), .secondaryLabelColor, raw)
            case .text(let key):
                guard let raw = item.fields[key], !raw.isEmpty else {
                    return ("—", .systemFont(ofSize: 12.5), .tertiaryLabelColor, nil)
                }
                return (raw, .systemFont(ofSize: 12.5), .secondaryLabelColor, raw)
            }
        }

        // MARK: - Sorting

        private func sortedItems(_ input: [CatalogItem], using descriptors: [NSSortDescriptor]) -> [CatalogItem] {
            guard let schema = currentSchema else { return input }
            let active = descriptors.isEmpty
                ? [NSSortDescriptor(key: "name", ascending: true)]
                : descriptors

            return input.sorted { lhs, rhs in
                for descriptor in active {
                    guard let key = descriptor.key,
                          let col = schema.columns.first(where: { $0.id == key }) else { continue }
                    let result = Self.compare(lhs, rhs, by: col, statusKey: schema.statusKey, ascending: descriptor.ascending)
                    if result != .orderedSame {
                        return result == .orderedAscending
                    }
                }
                let nameOrder = lhs.name.localizedStandardCompare(rhs.name)
                if nameOrder != .orderedSame { return nameOrder == .orderedAscending }
                let nsOrder = lhs.namespace.localizedStandardCompare(rhs.namespace)
                if nsOrder != .orderedSame { return nsOrder == .orderedAscending }
                return lhs.id < rhs.id
            }
        }

        private static func compare(
            _ lhs: CatalogItem,
            _ rhs: CatalogItem,
            by col: CatalogColumn,
            statusKey: String?,
            ascending: Bool
        ) -> ComparisonResult {
            switch col.valueKind {
            case .name:
                return ordered(lhs.name.localizedStandardCompare(rhs.name), ascending: ascending)
            case .namespace:
                return compareStrings(lhs.namespace, rhs.namespace, ascending: ascending)
            case .status:
                let lk = statusKey.flatMap { lhs.fields[$0] } ?? ""
                let rk = statusKey.flatMap { rhs.fields[$0] } ?? ""
                return compareStrings(lk, rk, ascending: ascending)
            case .number(let key), .duration(let key):
                return compareOptionalInt(lhs.fields[key].flatMap(Int64.init), rhs.fields[key].flatMap(Int64.init), ascending: ascending)
            case .ratio(let rKey, let dKey):
                let first = compareOptionalInt(lhs.fields[rKey].flatMap(Int64.init), rhs.fields[rKey].flatMap(Int64.init), ascending: ascending)
                if first != .orderedSame { return first }
                return compareOptionalInt(lhs.fields[dKey].flatMap(Int64.init), rhs.fields[dKey].flatMap(Int64.init), ascending: ascending)
            case .completions(let key):
                let lParts = parseRatio(lhs.fields[key])
                let rParts = parseRatio(rhs.fields[key])
                let first = compareOptionalInt(lParts.0, rParts.0, ascending: ascending)
                if first != .orderedSame { return first }
                return compareOptionalInt(lParts.1, rParts.1, ascending: ascending)
            case .age(let key):
                let lts = (key.flatMap { lhs.fields[$0].flatMap(Int64.init) } ?? (key == nil ? lhs.createdAt : 0))
                let rts = (key.flatMap { rhs.fields[$0].flatMap(Int64.init) } ?? (key == nil ? rhs.createdAt : 0))
                let lInvalid = lts <= 0
                let rInvalid = rts <= 0
                if lInvalid != rInvalid { return lInvalid ? .orderedDescending : .orderedAscending }
                if lts != rts {
                    let result: ComparisonResult = lts > rts ? .orderedAscending : .orderedDescending
                    return ascending ? result : invert(result)
                }
                return .orderedSame
            case .boolean(let key):
                return compareStrings(formatCatalogBool(lhs.fields[key]), formatCatalogBool(rhs.fields[key]), ascending: ascending, emptyToken: "—")
            case .mono(let key), .text(let key):
                return compareStrings(lhs.fields[key] ?? "", rhs.fields[key] ?? "", ascending: ascending)
            }
        }

        private static func compareStrings(_ lhs: String, _ rhs: String, ascending: Bool, emptyToken: String = "") -> ComparisonResult {
            let lEmpty = lhs.isEmpty || lhs == emptyToken
            let rEmpty = rhs.isEmpty || rhs == emptyToken
            if lEmpty != rEmpty { return lEmpty ? .orderedDescending : .orderedAscending }
            return ordered(lhs.localizedStandardCompare(rhs), ascending: ascending)
        }

        private static func compareOptionalInt(_ lhs: Int64?, _ rhs: Int64?, ascending: Bool) -> ComparisonResult {
            switch (lhs, rhs) {
            case (nil, nil): return .orderedSame
            case (nil, _): return .orderedDescending
            case (_, nil): return .orderedAscending
            case let (l?, r?):
                if l == r { return .orderedSame }
                let result: ComparisonResult = l < r ? .orderedAscending : .orderedDescending
                return ascending ? result : invert(result)
            }
        }

        private static func parseRatio(_ raw: String?) -> (Int64?, Int64?) {
            guard let raw, !raw.isEmpty else { return (nil, nil) }
            let parts = raw.split(separator: "/", maxSplits: 1)
            let a = parts.first.flatMap { Int64($0) }
            let b = parts.count > 1 ? Int64(parts[1]) : nil
            return (a, b)
        }

        private static func ordered(_ result: ComparisonResult, ascending: Bool) -> ComparisonResult {
            ascending ? result : invert(result)
        }

        private static func invert(_ result: ComparisonResult) -> ComparisonResult {
            switch result {
            case .orderedAscending: return .orderedDescending
            case .orderedDescending: return .orderedAscending
            case .orderedSame: return .orderedSame
            }
        }
    }
}

// MARK: - Reusable Flat Catalog Inspector

struct CatalogInspector: View {
    let kind: ResourceKind
    let schema: CatalogKindSchema
    let item: CatalogItem

    var body: some View {
        let status = schema.statusKey.flatMap { item.fields[$0] } ?? ""
        VStack(alignment: .leading, spacing: 16) {
            InspectorHeader(
                name: item.name,
                status: status.isEmpty ? kind.singularName : status,
                subtitle: item.namespace.isEmpty ? nil : item.namespace,
                copyTitle: kind.copyNameTitle,
                statusColor: status.isEmpty ? Color(nsColor: .systemGray) : Color(nsColor: catalogStatusColor(status))
            )
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    if let statusKey = schema.statusKey, let value = item.fields[statusKey], !value.isEmpty {
                        InspectorFieldRow(localized("status"), value)
                    }
                    ForEach(schema.inspectorFields, id: \.key) { field in
                        let display = formatInspectorField(field, value: item.fields[field.key])
                        InspectorFieldRow(field.title, display)
                    }
                    if item.createdAt > 0 {
                        InspectorFieldRow(
                            localized("created"),
                            Date(timeIntervalSince1970: TimeInterval(item.createdAt)).formatted()
                        )
                    }
                    InspectorFieldRow(
                        item.uid.isEmpty ? "ID" : "UID",
                        item.uid.isEmpty ? item.id : item.uid
                    )

                    ForEach(schema.lists, id: \.key) { list in
                        Divider().padding(.vertical, 4)
                        InspectorListSection(
                            title: list.title,
                            items: item.lists[list.key] ?? [],
                            copyTitle: list.copyTitle
                        )
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }

    private func formatInspectorField(_ descriptor: CatalogFieldDescriptor, value: String?) -> String {
        guard let value, !value.isEmpty else { return "—" }
        switch descriptor.format {
        case .text:
            return value
        case .boolean:
            return formatCatalogBool(value)
        case .duration:
            return formatDuration(value)
        case .timestamp:
            guard let ts = Int64(value), ts > 0 else { return "—" }
            return Date(timeIntervalSince1970: TimeInterval(ts)).formatted()
        }
    }
}

// MARK: - Formatting & AppKit Views

private func formatCatalogBool(_ raw: String?) -> String {
    guard let raw = raw?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() else { return "—" }
    switch raw {
    case "true": return localized("yes")
    case "false": return localized("no")
    default: return "—"
    }
}

private func formatDuration(_ raw: String?) -> String {
    guard let raw, let total = Int64(raw), total >= 0 else { return "—" }
    if total < 60 { return String(format: localized("ageSeconds"), total) }
    if total < 3_600 {
        let m = total / 60
        let s = total % 60
        return s == 0 ? String(format: localized("ageMinutes"), m) : "\(String(format: localized("ageMinutes"), m)) \(String(format: localized("ageSeconds"), s))"
    }
    if total < 86_400 {
        let h = total / 3_600
        let m = (total % 3_600) / 60
        return m == 0 ? String(format: localized("ageHours"), h) : "\(String(format: localized("ageHours"), h)) \(String(format: localized("ageMinutes"), m))"
    }
    let d = total / 86_400
    let h = (total % 86_400) / 3_600
    return h == 0 ? String(format: localized("ageDays"), d) : "\(String(format: localized("ageDays"), d)) \(String(format: localized("ageHours"), h))"
}

private func catalogStatusColor(_ rawStatus: String) -> NSColor {
    let normalized = rawStatus.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    switch normalized {
    case "active", "bound", "complete", "completed", "succeeded", "ready", "available":
        return .systemGreen
    case "terminating", "pending", "running", "progressing", "released":
        return .systemOrange
    case "failed", "lost", "notready", "degraded", "error":
        return .systemRed
    case "unknown", "":
        return .systemGray
    default:
        return PodStatusTone.classify(rawStatus).color
    }
}

private final class CatalogTableRowView: NSTableRowView {
    var isLastRow = false {
        didSet { if oldValue != isLastRow { needsDisplay = true } }
    }
    override var isSelected: Bool {
        didSet { if oldValue != isSelected { needsDisplay = true } }
    }
    override var isNextRowSelected: Bool {
        didSet { if oldValue != isNextRowSelected { needsDisplay = true } }
    }

    override func drawBackground(in dirtyRect: NSRect) {
        super.drawBackground(in: dirtyRect)
        guard !isSelected, !isNextRowSelected, !isLastRow else { return }
        let scale = window?.backingScaleFactor ?? 2.0
        let lineHeight = 1.0 / max(scale, 1.0)
        let inset: CGFloat = 12
        let width = max(0, bounds.width - inset * 2)
        guard width > 0 else { return }
        NSColor.separatorColor.withAlphaComponent(0.32).setFill()
        NSRect(x: inset, y: bounds.height - lineHeight, width: width, height: lineHeight).fill()
    }
}

private final class CatalogNSTableView: NSTableView {
    var onCopySelected: (() -> Void)?
    var onActivateSelected: (() -> Void)?
    var contextMenuProvider: ((Int) -> NSMenu?)?

    override func menu(for event: NSEvent) -> NSMenu? {
        let row = row(at: convert(event.locationInWindow, from: nil))
        guard row >= 0 else { return nil }
        return contextMenuProvider?(row)
    }

    @objc func copy(_ sender: Any?) { onCopySelected?() }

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
            let chars = event.charactersIgnoringModifiers?.lowercased()
            if chars == "c" || chars == "с" || (chars == nil && event.keyCode == 8) {
                onCopySelected?()
                return
            }
        }
        if modifiers.isEmpty && (event.keyCode == 36 || event.keyCode == 76) {
            onActivateSelected?()
            return
        }
        super.keyDown(with: event)
    }
}

private final class CatalogTextCellView: NSTableCellView {
    private let label = NSTextField(labelWithString: "")
    private var baseTextColor: NSColor = .labelColor

    override var backgroundStyle: NSView.BackgroundStyle {
        didSet { label.textColor = backgroundStyle == .emphasized ? .alternateSelectedControlTextColor : baseTextColor }
    }

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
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

    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }

    func configure(text: String, font: NSFont, alignment: NSTextAlignment, baseColor: NSColor, toolTip: String?, accessibilityLabel: String) {
        label.stringValue = text
        label.font = font
        label.alignment = alignment
        label.setAccessibilityLabel(accessibilityLabel)
        baseTextColor = baseColor
        self.toolTip = toolTip
        label.textColor = backgroundStyle == .emphasized ? .alternateSelectedControlTextColor : baseTextColor
    }
}

private final class CatalogStatusCellView: NSTableCellView {
    private let dot = CatalogDotView()
    private let label = NSTextField(labelWithString: "")

    override var backgroundStyle: NSView.BackgroundStyle {
        didSet {
            let emphasized = backgroundStyle == .emphasized
            dot.isEmphasized = emphasized
            label.textColor = emphasized ? .alternateSelectedControlTextColor : .labelColor
        }
    }

    override init(frame frameRect: NSRect) {
        super.init(frame: frameRect)
        dot.translatesAutoresizingMaskIntoConstraints = false
        dot.setAccessibilityElement(false)
        label.translatesAutoresizingMaskIntoConstraints = false
        label.font = .systemFont(ofSize: 13)
        label.lineBreakMode = .byTruncatingTail
        label.maximumNumberOfLines = 1
        label.usesSingleLineMode = true
        label.cell?.truncatesLastVisibleLine = true
        addSubview(dot)
        addSubview(label)
        textField = label
        NSLayoutConstraint.activate([
            dot.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 2),
            dot.centerYAnchor.constraint(equalTo: centerYAnchor),
            dot.widthAnchor.constraint(equalToConstant: 8),
            dot.heightAnchor.constraint(equalToConstant: 8),
            label.leadingAnchor.constraint(equalTo: dot.trailingAnchor, constant: 8),
            label.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -2),
            label.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) has not been implemented") }

    func configure(status: String, color: NSColor, accessibilityLabel: String) {
        dot.dotColor = color
        label.stringValue = status
        label.setAccessibilityLabel(accessibilityLabel)
        toolTip = status
        label.textColor = backgroundStyle == .emphasized ? .alternateSelectedControlTextColor : .labelColor
    }
}

private final class CatalogDotView: NSView {
    var dotColor: NSColor = .systemGray { didSet { needsDisplay = true } }
    var isEmphasized = false { didSet { needsDisplay = true } }

    override func draw(_ dirtyRect: NSRect) {
        super.draw(dirtyRect)
        let path = NSBezierPath(ovalIn: bounds.insetBy(dx: 0.5, dy: 0.5))
        dotColor.setFill()
        path.fill()
        (isEmphasized ? NSColor.white.withAlphaComponent(0.7) : NSColor.labelColor.withAlphaComponent(0.08)).setStroke()
        path.lineWidth = isEmphasized ? 1.0 : 0.5
        path.stroke()
    }
}
