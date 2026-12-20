//
//  AuthRequest.swift
//  aic-pod · mobile/ios
//
//  壳侧原生请求的构造。平台对带 Cookie 的写操作（refresh）强制同源：
//  Origin 的协议、主机、端口必须与请求目标完全一致，所以每次请求都由这里统一声明，
//  调用方不能覆盖。
//

import Foundation

enum AuthRequestError: Error {
    /// 服务器地址不是合法的 http(s) origin，或站内路径拼不出 URL。
    case invalidURL
}

enum AuthRequest {
    /// server 必须是完整 origin（ServerHistory.normalize 的产物）。
    static func make(server: URL, path: String, method: String,
                     body: [String: String]?, headers: [String: String]) throws -> URLRequest {
        guard let url = URL(string: path, relativeTo: server)?.absoluteURL,
              let origin = ServerOrigin.canonical(for: server) else {
            throw AuthRequestError.invalidURL
        }
        var request = URLRequest(url: url)
        request.httpMethod = method
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if let body {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        for (key, value) in headers where key.lowercased() != "origin" {
            request.setValue(value, forHTTPHeaderField: key)
        }
        request.setValue(origin, forHTTPHeaderField: "Origin")
        return request
    }
}
