import Foundation

enum JSONValue: Decodable, Sendable {
    case null
    case bool(Bool)
    case number(Double)
    case string(String)
    case object([String: JSONValue])
    case array([JSONValue])

    init(from decoder: any Decoder) throws {
        let value = try decoder.singleValueContainer()
        if value.decodeNil() { self = .null }
        else if let flag = try? value.decode(Bool.self) { self = .bool(flag) }
        else if let number = try? value.decode(Double.self) { self = .number(number) }
        else if let string = try? value.decode(String.self) { self = .string(string) }
        else if let object = try? value.decode([String: JSONValue].self) { self = .object(object) }
        else { self = .array(try value.decode([JSONValue].self)) }
    }

    var object: Record { if case .object(let value) = self { value } else { [:] } }
    var array: [JSONValue] { if case .array(let value) = self { value } else { [] } }
    var string: String? { if case .string(let value) = self, !value.isEmpty { value } else { nil } }
    var flag: Bool { if case .bool(let value) = self { value } else { false } }
    var boolean: Bool? { if case .bool(let value) = self { value } else { nil } }
    var number: Double? {
        let value: Double?
        switch self {
        case .number(let n): value = n
        case .string(let text): value = Double(text.trimmingCharacters(in: .whitespaces))
        default: value = nil
        }
        return value.flatMap { $0.isFinite ? $0 : nil }
    }
    var date: Date? {
        if let number, number > 0, number < 253_402_300_800 { return Date(timeIntervalSince1970: number) }
        guard let string else { return nil }
        let parser = ISO8601DateFormatter()
        parser.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = parser.date(from: string) { return date }
        parser.formatOptions = [.withInternetDateTime]
        return parser.date(from: string)
    }
}

typealias Record = [String: JSONValue]
extension Record {
    func text(_ key: String) -> String? { self[key]?.string }
    func number(_ key: String) -> Double? { self[key]?.number }
    func flag(_ key: String) -> Bool { self[key]?.flag == true }
    func object(_ key: String) -> Record { self[key]?.object ?? [:] }
    func list(_ key: String) -> [Record] { self[key]?.array.map(\.object) ?? [] }
    func value(_ key: String) -> JSONValue? {
        if case .null = self[key] { return nil }
        return self[key]
    }
}

struct Quota: Decodable, Sendable {
    struct Credits: Decodable, Sendable { let providers: [String: Record] }
    let providers: [String: Record]
    let apiCredits: Credits
    let generatedAt: String?

    enum CodingKeys: String, CodingKey {
        case providers
        case apiCredits = "api_credits"
        case generatedAt = "generated_at"
    }
}

struct Health: Decodable, Sendable {
    let status: String
    let version: String?
    let widgetBridge: Record?

    enum CodingKeys: String, CodingKey {
        case status, version
        case widgetBridge = "widget_bridge"
    }
}

enum Provider: String, CaseIterable {
    case claude, codex, google, gemini, googleFlow = "google_flow", copilot, grok
    case deepseek, venice, runninghub, cloudflare, llmAPI = "llm_api"

    var name: String {
        switch self {
        case .claude: "Claude Code"
        case .codex: "Codex"
        case .google: "Google · Antigravity"
        case .gemini: "Gemini"
        case .googleFlow: "Google Flow"
        case .copilot: "GitHub Copilot"
        case .grok: "Grok"
        case .deepseek: "DeepSeek"
        case .venice: "Venice"
        case .runninghub: "RunningHub"
        case .cloudflare: "Cloudflare"
        case .llmAPI: "LLM API"
        }
    }

    var dashboard: URL? {
        switch self {
        case .claude: URL(string: "https://claude.ai/settings/usage")
        case .codex: URL(string: "https://chatgpt.com/codex/cloud/settings/analytics")
        case .google: URL(string: "https://antigravity.google/docs/cli-credits")
        case .gemini: URL(string: "https://gemini.google.com/usage")
        case .googleFlow: URL(string: "https://flow.google.com/")
        case .copilot: URL(string: "https://github.com/settings/billing")
        case .grok: URL(string: "https://grok.com/?_s=usage")
        case .deepseek: URL(string: "https://platform.deepseek.com/usage")
        case .venice: URL(string: "https://venice.ai/settings/api")
        case .runninghub: URL(string: "https://www.runninghub.ai/")
        case .cloudflare: URL(string: "https://dash.cloudflare.com/?to=/:account/ai/ai-gateway/credits")
        case .llmAPI: nil
        }
    }

    var endpoint: String? {
        switch self {
        case .claude, .codex, .copilot, .grok, .venice, .runninghub, .cloudflare: rawValue
        case .googleFlow: "google-flow"
        default: nil
        }
    }
}

enum Billing: String, CaseIterable {
    case claude, google, openai

    var name: String {
        switch self {
        case .claude: "Claude API"
        case .google: "Google API"
        case .openai: "OpenAI API"
        }
    }

    var url: URL {
        switch self {
        case .claude: URL(string: "https://platform.claude.com/settings/billing")!
        case .google: URL(string: "https://me.developers.google.com/benefits")!
        case .openai: URL(string: "https://platform.openai.com/settings/organization/billing/overview")!
        }
    }
}

struct QuotaAPI: Sendable {
    private let session: URLSession
    let base: URL

    init(base: URL = URL(string: "http://127.0.0.1:17655")!) {
        self.base = base
        let configuration = URLSessionConfiguration.ephemeral
        configuration.timeoutIntervalForRequest = 12
        configuration.timeoutIntervalForResource = 15
        configuration.urlCache = nil
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        self.session = URLSession(configuration: configuration, delegate: LoopbackOnly(), delegateQueue: nil)
    }

    func quota(fresh: Bool) async throws -> Quota {
        let url = base.appending(path: "v1/quota")
        return try await get(fresh ? url.appending(queryItems: [URLQueryItem(name: "fresh", value: "1")]) : url)
    }

    func health() async throws -> Health { try await get(base.appending(path: "health")) }

    func provider(_ path: String) async throws -> Record {
        try await get(base.appending(path: "v1/quota").appending(path: path))
    }

    private func get<T: Decodable>(_ url: URL) async throws -> T {
        let (data, response) = try await session.data(from: url)
        guard let response = response as? HTTPURLResponse, response.statusCode == 200,
              data.count <= 4 * 1024 * 1024 else { throw URLError(.badServerResponse) }
        return try JSONDecoder().decode(T.self, from: data)
    }
}

private final class LoopbackOnly: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
                    completionHandler: @escaping @Sendable (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}
