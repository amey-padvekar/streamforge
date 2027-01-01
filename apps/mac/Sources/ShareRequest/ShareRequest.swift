import Foundation

/// What a `streamforge://share` link asks for. Any website can open one, so everything in it is checked.
public struct ShareRequest {
    /// The server, as shown to the user.
    public let site: String
    public let allowsControl: Bool
    /// False when tokens and the signalling would cross a network unprotected.
    public let isEncrypted: Bool
    /// The settings of the agent.
    public let environment: [String: String]

    public init?(url: URL) {
        guard url.scheme == "streamforge", url.host == "share",
            let items = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems,
            Set(items.map(\.name)).count == items.count
        else { return nil }
        let values = Dictionary(uniqueKeysWithValues: items.map { ($0.name, $0.value ?? "") })
        guard let server = values["server"].flatMap(serverAddress), server.absoluteString == values["server"],
            let host = server.host,
            let session = values["session"], isHex(session),
            let token = values["token"], isHex(token)
        else { return nil }

        site = server.port.map { "\(host):\($0)" } ?? host
        allowsControl = values["control"] == "true"
        isEncrypted = server.scheme == "https" || isThisComputer(host)
        var environment = ["SERVER_URL": server.absoluteString, "SESSION_ID": session, "AGENT_TOKEN": token]
        if let key = values["key"] {
            guard isHex(key), key.count == 32 else { return nil }
            environment["SESSION_KEY"] = key
        }
        if allowsControl {
            environment["ALLOW_INPUT"] = "true"
        }
        self.environment = environment
    }
}

/// Reads a server address that someone typed. Returns only the scheme, host and port.
public func serverAddress(_ text: String) -> URL? {
    var text = text.trimmingCharacters(in: .whitespaces)
    if !text.contains("://") {
        let host = text.hasPrefix("[") ? String(text.prefix { $0 != "]" }) + "]" : String(text.prefix { $0 != ":" && $0 != "/" })
        text = (isThisComputer(host) ? "http://" : "https://") + text
    }
    guard let parts = URLComponents(string: text), let scheme = parts.scheme, ["http", "https"].contains(scheme),
        let host = parts.host, !host.isEmpty, parts.user == nil, parts.password == nil,
        ["", "/"].contains(parts.path), parts.query == nil, parts.fragment == nil
    else { return nil }
    var address = URLComponents()
    address.scheme = scheme
    address.host = host
    address.port = parts.port
    return address.url
}

private func isThisComputer(_ host: String) -> Bool {
    host == "localhost" || host == "[::1]" || host == "::1" || host.range(of: #"^127(\.\d{1,3}){3}$"#, options: .regularExpression) != nil
}

private func isHex(_ text: String) -> Bool {
    text.range(of: "^[0-9a-f]{1,128}$", options: .regularExpression) != nil
}
