import Foundation

struct HealthIssue: Identifiable, Decodable, Hashable, Sendable {
    let resource: String
    let namespace: String
    let name: String
    let uid: String
    let reason: String
    let severity: String

    var id: String { "\(resource)/\(namespace)/\(name)/\(uid)/\(reason)/\(severity)" }

    func matches(_ query: String) -> Bool {
        let fields = [resource, namespace, name, reason, severity]
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct HealthRestart: Identifiable, Decodable, Hashable, Sendable {
    let namespace: String
    let name: String
    let uid: String
    let count: Int

    var id: String { uid.isEmpty ? "\(namespace)/\(name)" : "\(namespace)/\(name)/\(uid)" }

    func matches(_ query: String) -> Bool {
        let fields = [namespace, name]
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct HealthSummary: Decodable, Hashable, Sendable {
    let asOf: Int
    let sources: [String: String]
    let issues: [HealthIssue]
    let restarts: [HealthRestart]
}

struct IncidentEvidence: Decodable, Hashable, Sendable {
    let reason: String
    let type: String
    let count: Int
    let at: Int
}

struct IncidentScheduling: Decodable, Hashable, Sendable {
    let message: String
    let requests: [String]
    let nodeSelector: [String]
    let tolerations: [String]
    let affinity: [String]
    let claims: [String]
}

struct IncidentMember: Decodable, Hashable, Sendable {
    let kind: String
    let name: String
    let status: String
    let reason: String
    let images: [String]
    let events: [IncidentEvidence]
    let scheduling: IncidentScheduling?
}

struct IncidentGroup: Identifiable, Decodable, Hashable, Sendable {
    let id: String
    let namespace: String
    let ownerKind: String
    let ownerName: String
    let ownerResolved: Bool
    let severity: String
    let members: [IncidentMember]

    func matches(_ query: String) -> Bool {
        var fields = [namespace, ownerKind, ownerName, severity]
        for member in members {
            fields.append(member.kind)
            fields.append(member.name)
            fields.append(member.status)
            fields.append(member.reason)
            fields.append(contentsOf: member.images)
            for event in member.events {
                fields.append(event.reason)
                fields.append(event.type)
            }
            if let scheduling = member.scheduling {
                fields.append(scheduling.message)
                fields.append(contentsOf: scheduling.requests)
                fields.append(contentsOf: scheduling.nodeSelector)
                fields.append(contentsOf: scheduling.tolerations)
                fields.append(contentsOf: scheduling.affinity)
                fields.append(contentsOf: scheduling.claims)
            }
        }
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct IncidentSnapshot: Decodable, Hashable, Sendable {
    let asOf: Int
    let namespace: String
    let sources: [String: String]
    let groups: [IncidentGroup]
    let nodeTaints: [String]
}

struct CertificateCondition: Decodable, Hashable, Sendable {
    let status: String
    let observation: String
}

struct CalendarCertificate: Identifiable, Decodable, Hashable, Sendable {
    let name: String
    let namespace: String
    let notAfter: String?
    let renewalTime: String?
    let ready: CertificateCondition?
    let issuing: CertificateCondition?
    let ingresses: [String]

    var id: String { "\(namespace)/\(name)" }

    func matches(_ query: String) -> Bool {
        var fields = [name, namespace]
        if let ready {
            fields.append(ready.status)
            fields.append(ready.observation)
        }
        if let issuing {
            fields.append(issuing.status)
            fields.append(issuing.observation)
        }
        fields.append(contentsOf: ingresses)
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct CertificateCalendar: Decodable, Hashable, Sendable {
    let certificates: [CalendarCertificate]
    let ingressStatus: String
}

struct UsageValue: Decodable, Hashable, Sendable {
    let value: Double
    let percent: Double?
}

struct ResourceUsage: Decodable, Hashable, Sendable {
    let name: String?
    let cpu: UsageValue?
    let memory: UsageValue?
}

struct ResourceMetrics: Decodable, Hashable, Sendable {
    let timestamp: String
    let window: String
    let usage: ResourceUsage
    let containers: [ResourceUsage]?
    let partial: Bool
}
