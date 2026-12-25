import SwiftUI

// MARK: - Services Table & Inspector

struct ServicesTable: View {
    let services: [ServiceInfo]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [KeyPathComparator(\ServiceInfo.name)]

    private var sortedServices: [ServiceInfo] {
        services.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedServices, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { service in
                Text(service.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(service.name)
            }
            .width(min: 130, ideal: 180)

            TableColumn(localized("type"), value: \.type) { service in
                Text(service.type.isEmpty ? "—" : service.type)
                    .font(.system(size: 12.5))
                    .foregroundStyle(service.type.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .help(service.type)
            }
            .width(min: 76, ideal: 96)

            TableColumn(localized("clusterIP"), value: \.clusterIP) { service in
                monospacedCell(service.clusterIP)
            }
            .width(min: 94, ideal: 112)

            TableColumn(localized("ports"), value: \.portsSummary) { service in
                monospacedCell(service.portsSummary)
            }
            .width(min: 88, ideal: 120)

            TableColumn(localized("age"), value: \.createdAt) { service in
                ageCell(createdAt: service.createdAt)
            }
            .width(min: 52, ideal: 64)

            TableColumn("Namespace", value: \.namespace) { service in
                Text(service.namespace.isEmpty ? "—" : service.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(service.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(service.namespace)
            }
            .width(min: 84, ideal: 120)

            TableColumn(localized("externalIP"), value: \.externalSummary) { service in
                monospacedCell(service.externalSummary)
            }
            .width(min: 96, ideal: 126)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: services,
            name: \.name,
            copyTitle: localized("copyServiceName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct ServiceInspector: View {
    let service: ServiceInfo

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            InspectorHeader(
                name: service.name,
                status: service.type,
                subtitle: service.namespace.isEmpty ? nil : service.namespace,
                copyTitle: localized("copyServiceName"),
                statusColor: Color(nsColor: .systemGray)
            )
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("type"), service.type)
                    InspectorFieldRow(localized("clusterIP"), service.clusterIP)
                    InspectorFieldRow(localized("externalName"), service.externalName)
                    if service.createdAt > 0 {
                        InspectorFieldRow(
                            localized("created"),
                            Date(timeIntervalSince1970: TimeInterval(service.createdAt)).formatted()
                        )
                    }
                    InspectorFieldRow("UID", service.uid)

                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("externalIP"),
                        items: service.externalIPs,
                        copyTitle: localized("externalIP")
                    )
                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("ports"),
                        items: service.ports,
                        copyTitle: localized("ports")
                    )
                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("selector"),
                        items: service.selector,
                        copyTitle: localized("selector")
                    )
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

// MARK: - Ingresses Table & Inspector

struct IngressesTable: View {
    let ingresses: [IngressInfo]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [KeyPathComparator(\IngressInfo.name)]

    private var sortedIngresses: [IngressInfo] {
        ingresses.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedIngresses, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("name"), value: \.name) { ingress in
                Text(ingress.name)
                    .font(.system(size: 13, weight: .medium))
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(ingress.name)
            }
            .width(min: 130, ideal: 180)

            TableColumn(localized("ingressClass"), value: \.ingressClass) { ingress in
                Text(ingress.ingressClass.isEmpty ? "—" : ingress.ingressClass)
                    .font(.system(size: 12.5))
                    .foregroundStyle(ingress.ingressClass.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .help(ingress.ingressClass)
            }
            .width(min: 72, ideal: 96)

            TableColumn(localized("hosts"), value: \.hostsSummary) { ingress in
                monospacedCell(ingress.hostsSummary)
            }
            .width(min: 120, ideal: 180)

            TableColumn(localized("age"), value: \.createdAt) { ingress in
                ageCell(createdAt: ingress.createdAt)
            }
            .width(min: 52, ideal: 64)

            TableColumn(localized("address"), value: \.addressesSummary) { ingress in
                monospacedCell(ingress.addressesSummary)
            }
            .width(min: 100, ideal: 132)

            TableColumn("Namespace", value: \.namespace) { ingress in
                Text(ingress.namespace.isEmpty ? "—" : ingress.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(ingress.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(ingress.namespace)
            }
            .width(min: 84, ideal: 120)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: ingresses,
            name: \.name,
            copyTitle: localized("copyIngressName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct IngressInspector: View {
    let ingress: IngressInfo

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            InspectorHeader(
                name: ingress.name,
                status: ingress.ingressClass,
                subtitle: ingress.namespace.isEmpty ? nil : ingress.namespace,
                copyTitle: localized("copyIngressName"),
                statusColor: Color(nsColor: .systemGray)
            )
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("ingressClass"), ingress.ingressClass)
                    if ingress.createdAt > 0 {
                        InspectorFieldRow(
                            localized("created"),
                            Date(timeIntervalSince1970: TimeInterval(ingress.createdAt)).formatted()
                        )
                    }
                    InspectorFieldRow("UID", ingress.uid)

                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("hosts"),
                        items: ingress.hosts,
                        copyTitle: localized("hosts")
                    )
                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("address"),
                        items: ingress.addresses,
                        copyTitle: localized("address")
                    )
                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("routes"),
                        items: ingress.routes,
                        copyTitle: localized("routes")
                    )
                    Divider().padding(.vertical, 4)
                    InspectorListSection(
                        title: localized("tlsHosts"),
                        items: ingress.tlsHosts,
                        copyTitle: localized("tlsHosts")
                    )
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

// MARK: - Events Table & Inspector

struct EventsTable: View {
    let events: [EventInfo]
    @Binding var selection: String?
    let onInspect: () -> Void

    @ViewState private var sortOrder = [KeyPathComparator(\EventInfo.sortLastSeen, order: .reverse)]

    private var sortedEvents: [EventInfo] {
        events.sorted(using: sortOrder)
    }

    var body: some View {
        Table(sortedEvents, selection: $selection, sortOrder: $sortOrder) {
            TableColumn(localized("lastSeen"), value: \.sortLastSeen) { event in
                ageCell(createdAt: event.sortLastSeen)
            }
            .width(min: 62, ideal: 76)

            TableColumn(localized("type"), value: \.type) { event in
                let isWarning = event.isWarning
                ResourceStatusLabel(
                    status: event.type,
                    colorOverride: eventTypeColor(event.type)
                )
                .foregroundStyle(isWarning ? .primary : .secondary)
            }
            .width(min: 76, ideal: 88)

            TableColumn(localized("reason"), value: \.reason) { event in
                Text(event.reason.isEmpty ? "—" : event.reason)
                    .font(.system(size: 12.5, weight: event.isWarning ? .medium : .regular))
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .help(event.reason)
            }
            .width(min: 92, ideal: 126)

            TableColumn(localized("object"), value: \.object) { event in
                monospacedCell(event.object)
            }
            .width(min: 110, ideal: 160)

            TableColumn(localized("count"), value: \.count) { event in
                monospacedCell(String(event.count), alignment: .trailing)
            }
            .width(min: 48, ideal: 58)

            TableColumn(localized("message"), value: \.message) { event in
                Text(event.message.isEmpty ? "—" : event.message)
                    .font(.system(size: 12.5))
                    .foregroundStyle(event.message.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .help(event.message)
            }
            .width(min: 160, ideal: 260)

            TableColumn("Namespace", value: \.namespace) { event in
                Text(event.namespace.isEmpty ? "—" : event.namespace)
                    .font(.system(size: 12.5))
                    .foregroundStyle(event.namespace.isEmpty ? .tertiary : .secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(event.namespace)
            }
            .width(min: 84, ideal: 120)
        }
        .tableStyle(.inset)
        .resourceTableInteractions(
            items: events,
            name: \.name,
            copyTitle: localized("copyEventName"),
            selection: $selection,
            onInspect: onInspect
        )
    }
}

struct EventInspector: View {
    let event: EventInfo

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            InspectorHeader(
                name: event.name,
                status: event.type,
                subtitle: event.namespace.isEmpty ? nil : event.namespace,
                copyTitle: localized("copyEventName"),
                statusColor: eventTypeColor(event.type)
            )
            Divider()
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    InspectorFieldRow(localized("reason"), event.reason)
                    InspectorFieldRow(localized("object"), event.object)
                    InspectorFieldRow(localized("source"), event.source)
                    InspectorFieldRow(localized("count"), String(event.count))
                    if event.lastSeen > 0 {
                        InspectorFieldRow(
                            localized("lastSeen"),
                            Date(timeIntervalSince1970: TimeInterval(event.lastSeen)).formatted()
                        )
                    }
                    if event.firstSeen > 0 {
                        InspectorFieldRow(
                            localized("firstSeen"),
                            Date(timeIntervalSince1970: TimeInterval(event.firstSeen)).formatted()
                        )
                    }
                    if event.createdAt > 0 {
                        InspectorFieldRow(
                            localized("created"),
                            Date(timeIntervalSince1970: TimeInterval(event.createdAt)).formatted()
                        )
                    }
                    InspectorFieldRow("UID", event.uid)

                    Divider().padding(.vertical, 4)
                    HStack {
                        Text(localized("message")).fontWeight(.semibold)
                        Spacer(minLength: 4)
                        if !event.message.isEmpty {
                            ResourceCopyButton(value: event.message, title: localized("copyMessage"))
                        }
                    }
                    Text(event.message.isEmpty ? "—" : event.message)
                        .font(.system(.callout, design: .monospaced))
                        .foregroundStyle(event.message.isEmpty ? .secondary : .primary)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
    }
}

// MARK: - Formatting Helpers

private func eventTypeColor(_ type: String) -> Color {
    type.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "warning"
        ? Color(nsColor: .systemOrange)
        : Color(nsColor: .systemGray)
}

private extension ServiceInfo {
    var portsSummary: String {
        ports.joined(separator: ", ")
    }

    var externalSummary: String {
        externalIPs.isEmpty ? externalName : externalIPs.joined(separator: ", ")
    }
}

private extension IngressInfo {
    var hostsSummary: String {
        hosts.joined(separator: ", ")
    }

    var addressesSummary: String {
        addresses.joined(separator: ", ")
    }
}

private extension EventInfo {
    var isWarning: Bool {
        type.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "warning"
    }

    var sortLastSeen: Int64 {
        lastSeen > 0 ? lastSeen : createdAt
    }
}
