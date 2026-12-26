import Foundation

struct DiscoveryTarget: Decodable, Hashable, Sendable {
    let group: String
    let version: String
    let resource: String
}

struct DiscoveredResource: Identifiable, Decodable, Hashable, Sendable {
    let group: String
    let version: String
    let resource: String
    let kind: String
    let namespaced: Bool
    let verbs: [String]
    let canonicalResource: String?
    let browsable: Bool

    var id: String { "\(group)/\(version)/\(resource)" }
    var target: DiscoveryTarget { DiscoveryTarget(group: group, version: version, resource: resource) }

    func matches(_ query: String) -> Bool {
        var fields = [group, version, resource, kind, id]
        if let canonicalResource {
            fields.append(canonicalResource)
        }
        fields.append(contentsOf: verbs)
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct DiscoveryFailure: Decodable, Hashable, Sendable {
    let group: String
    let version: String
    let code: String
    let message: String
}

struct DiscoveryResult: Decodable, Hashable, Sendable {
    let resources: [DiscoveredResource]
    let fetchedAt: String
    let partial: Bool
    let failures: [DiscoveryFailure]
}

struct CustomResourceItem: Identifiable, Decodable, Hashable, Sendable {
    let uid: String
    let name: String
    let namespace: String
    let createdAt: Int

    var id: String { uid }
}

struct CustomResourcesResult: Decodable, Hashable, Sendable {
    let target: DiscoveryTarget
    let kind: String
    let namespaced: Bool
    let items: [CustomResourceItem]
    let truncated: Bool
}

struct SchemaVersion: Decodable, Hashable, Sendable {
    let name: String
    let served: Bool
    let storage: Bool
}

struct SchemaField: Decodable, Hashable, Sendable {
    let path: String
    let type: String
    let required: Bool
}

struct CustomSchema: Decodable, Hashable, Sendable {
    let target: DiscoveryTarget
    let kind: String
    let namespaced: Bool
    let versions: [SchemaVersion]
    let fields: [SchemaField]
    let truncated: Bool
}
