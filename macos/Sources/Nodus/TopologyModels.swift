import Foundation

struct TopologyNode: Identifiable, Decodable, Hashable, Sendable {
    let uid: String
    let name: String
    let resource: String

    var id: String { uid }

    func matches(_ query: String) -> Bool {
        let fields = [name, resource]
        return query.split(whereSeparator: \.isWhitespace).allSatisfy { term in
            fields.contains { $0.localizedCaseInsensitiveContains(String(term)) }
        }
    }
}

struct TopologyEdge: Decodable, Hashable, Sendable {
    let from: String
    let to: String
    let relation: String
    let readiness: String
}

struct TopologyGraph: Decodable, Hashable, Sendable {
    let namespace: String
    let sources: [String: String]
    let nodes: [TopologyNode]
    let edges: [TopologyEdge]
    let truncated: Bool
}
