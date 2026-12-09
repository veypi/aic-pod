//
//  WatchAPIClient.swift
//  aic-pod · mobile/ios
//
//  iPhone 控制面 API。Watch 不持有 refresh token，也不直接调用这些管理接口。
//

import Foundation

struct WatchAgentRecord {
    var agent: WatchAgent
    var iconPath: String
}

enum WatchPhoneError: LocalizedError {
    case authRequired
    case staleRevision
    case agentUnavailable
    case phoneUnreachable
    case badResponse
    case unsupportedDriver(String)
    case server(status: Int, message: String)

    var errorDescription: String? {
        switch self {
        case .authRequired: return "请先在 iPhone 上登录。"
        case .staleRevision: return "账号已经变化，请刷新后重试。"
        case .agentUnavailable: return "这个 Agent 已不可用。"
        case .phoneUnreachable: return "iPhone 当前不可达。"
        case .badResponse: return "平台返回了无法识别的数据。"
        case let .unsupportedDriver(driver): return "Watch 暂不支持 \(driver) 实时驱动。"
        case let .server(_, message): return message.isEmpty ? "平台请求失败。" : message
        }
    }

    var replyCode: String {
        switch self {
        case .authRequired: return "auth_required"
        case .staleRevision: return "stale_revision"
        case .agentUnavailable: return "agent_unavailable"
        case .phoneUnreachable: return "phone_unreachable"
        case .badResponse: return "bad_response"
        case .unsupportedDriver: return "unsupported_driver"
        case let .server(status, _): return "server_\(status)"
        }
    }
}

@MainActor
final class WatchAPIClient {
    private let auth: AuthManager
    private let session: URLSession

    init(auth: AuthManager, session: URLSession? = nil) {
        self.auth = auth
        if let session {
            self.session = session
        } else {
            let configuration = URLSessionConfiguration.ephemeral
            configuration.httpCookieStorage = nil
            configuration.httpShouldSetCookies = false
            configuration.timeoutIntervalForRequest = 20
            configuration.timeoutIntervalForResource = 45
            self.session = URLSession(configuration: configuration)
        }
    }

    func fetchAgents() async throws -> [WatchAgentRecord] {
        var page = 1
        var result: [WatchAgentRecord] = []
        while true {
            let response: AgentListResponse = try await request(
                path: "/api/ai/agents?page=\(page)&size=100", method: "GET"
            )
            result += response.items.compactMap { item in
                guard item.status.isEmpty || item.status == "active" else { return nil }
                let agent = WatchAgent(
                    id: item.id, name: item.name, model: item.model,
                    iconVersion: item.updatedAt + "|" + item.ico
                )
                return WatchAgentRecord(agent: agent, iconPath: item.ico)
            }
            if result.count >= response.total || response.items.count < 100 { break }
            page += 1
        }
        return result
    }

    func prepareRealtime(agentID: String, model: String, cachedSessionID: String?) async throws -> RealtimeResponse {
        if let cachedSessionID {
            do {
                let existing: RealtimeResponse = try await request(
                    path: "/api/ai/sessions/\(cachedSessionID)/realtime/config", method: "GET"
                )
                if existing.agentID == agentID {
                    return try await normalize(existing, model: model)
                }
            } catch let error as WatchPhoneError {
                guard case let .server(status, _) = error, status == 404 else { throw error }
            }
        }
        var body: [String: Any] = ["agent_id": agentID, "driver": "chat", "auto_tts": true]
        if !model.isEmpty { body["model"] = model }
        let created: RealtimeResponse = try await request(path: "/api/ai/sessions/realtime", method: "POST", body: body)
        return try await normalize(created, model: model)
    }

    func downloadIcon(path: String) async throws -> Data {
        guard !path.isEmpty else { throw WatchPhoneError.badResponse }
        let data = try await requestData(path: path, method: "GET", body: nil)
        guard data.count <= 8 << 20 else { throw WatchPhoneError.badResponse }
        return data
    }

    private func normalize(_ input: RealtimeResponse, model: String) async throws -> RealtimeResponse {
        var updates: [String: Any] = [:]
        if input.driver != "chat" { updates["driver"] = "chat" }
        if !input.autoTTS { updates["auto_tts"] = true }
        if !model.isEmpty && input.model != model { updates["model"] = model }
        if updates.isEmpty { return input }
        return try await request(
            path: "/api/ai/sessions/\(input.id)/realtime/config", method: "PATCH", body: updates
        )
    }

    private func request<T: Decodable>(path: String, method: String,
                                       body: [String: Any]? = nil) async throws -> T {
        let data = try await requestData(path: path, method: method, body: body)
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw WatchPhoneError.badResponse
        }
    }

    private func requestData(path: String, method: String,
                             body: [String: Any]? = nil) async throws -> Data {
        try await requestData(path: path, method: method, body: body, allowRefresh: true)
    }

    private func requestData(path: String, method: String, body: [String: Any]?,
                             allowRefresh: Bool) async throws -> Data {
        guard auth.isSignedIn else { throw WatchPhoneError.authRequired }
        let token = try await auth.accessToken()
        var request = URLRequest(url: auth.server.sitePath(path))
        request.httpMethod = method
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        if let body {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let (data, response) = try await session.data(for: request)
        guard let http = response as? HTTPURLResponse else { throw WatchPhoneError.badResponse }
        if http.statusCode == 401 && allowRefresh {
            _ = try await auth.refresh()
            return try await requestData(path: path, method: method, body: body, allowRefresh: false)
        }
        guard (200..<300).contains(http.statusCode) else {
            let payload = try? JSONDecoder().decode(ServerError.self, from: data)
            throw WatchPhoneError.server(status: http.statusCode, message: payload?.message ?? "")
        }
        return data
    }
}

private struct AgentListResponse: Decodable {
    var total: Int
    var items: [AgentItem]
}

private struct AgentItem: Decodable {
    var id: String
    var name: String
    var model: String
    var ico: String
    var status: String
    var updatedAt: String

    enum CodingKeys: String, CodingKey {
        case id, name, model, ico, status
        case updatedAt = "updated_at"
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        id = try values.decode(String.self, forKey: .id)
        name = try values.decodeIfPresent(String.self, forKey: .name) ?? id
        model = try values.decodeIfPresent(String.self, forKey: .model) ?? ""
        ico = try values.decodeIfPresent(String.self, forKey: .ico) ?? ""
        status = try values.decodeIfPresent(String.self, forKey: .status) ?? ""
        updatedAt = try values.decodeIfPresent(String.self, forKey: .updatedAt) ?? ""
    }
}

struct RealtimeResponse: Decodable {
    var id: String
    var agentID: String
    var driver: String
    var model: String
    var autoTTS: Bool

    enum CodingKeys: String, CodingKey {
        case id, driver, model
        case agentID = "agent_id"
        case autoTTS = "auto_tts"
    }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        id = try values.decode(String.self, forKey: .id)
        agentID = try values.decode(String.self, forKey: .agentID)
        driver = try values.decode(String.self, forKey: .driver)
        model = try values.decodeIfPresent(String.self, forKey: .model) ?? ""
        autoTTS = try values.decode(Bool.self, forKey: .autoTTS)
    }
}

private struct ServerError: Decodable {
    var message: String

    enum CodingKeys: String, CodingKey { case message, error }
    enum NestedError: String, CodingKey { case message }

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        if let message = try values.decodeIfPresent(String.self, forKey: .message) {
            self.message = message
            return
        }
        if let nested = try? values.nestedContainer(keyedBy: NestedError.self, forKey: .error) {
            message = try nested.decodeIfPresent(String.self, forKey: .message) ?? ""
            return
        }
        message = ""
    }
}
