//
//  MobileHostSupport.swift
//  aic-pod · mobile/ios
//
//  JS Host 桥的纯逻辑部分：稳定错误码、逻辑路径校验、composite 设备凭证解析、
//  安全 JSON 回包序列化。不依赖 UIKit/WebKit，可用 swiftc 在 macOS 上单测。
//

import Foundation

struct MobileHostFault: LocalizedError {
    let code: String
    let message: String

    var errorDescription: String? { message }

    static func invalidArgument(_ message: String) -> MobileHostFault {
        MobileHostFault(code: "invalid_argument", message: message)
    }

    static func notFound(_ message: String) -> MobileHostFault {
        MobileHostFault(code: "not_found", message: message)
    }

    static func permissionDenied(_ message: String) -> MobileHostFault {
        MobileHostFault(code: "permission_denied", message: message)
    }

    static func unsupported(_ message: String) -> MobileHostFault {
        MobileHostFault(code: "unsupported", message: message)
    }

    static func unavailable(_ message: String) -> MobileHostFault {
        MobileHostFault(code: "unavailable", message: message)
    }

    static func internalError(_ message: String) -> MobileHostFault {
        MobileHostFault(code: "internal", message: message)
    }
}

enum MobileHostPaths {
    /// 逻辑绝对路径 → 分段。必须以 `/` 开头，逐段拒绝空段、`.`、`..` 与 NUL；根 `/` 返回空数组。
    static func segments(for logicalPath: String) throws -> [String] {
        guard !logicalPath.contains("\0") else {
            throw MobileHostFault.invalidArgument("path must not contain NUL")
        }
        guard logicalPath.hasPrefix("/") else {
            throw MobileHostFault.invalidArgument("logical path must start with /")
        }
        if logicalPath == "/" { return [] }
        let raw = String(logicalPath.dropFirst())
        let parts = raw.split(separator: "/", omittingEmptySubsequences: false).map(String.init)
        for part in parts {
            if part.isEmpty {
                throw MobileHostFault.invalidArgument("path contains an empty segment")
            }
            if part == "." || part == ".." {
                throw MobileHostFault.invalidArgument("path segment must not be . or ..")
            }
        }
        return parts
    }

    static func isInside(_ childPath: String, root rootPath: String) -> Bool {
        let base = rootPath.hasSuffix("/") && rootPath.count > 1
            ? String(rootPath.dropLast()) : rootPath
        return childPath == base || childPath.hasPrefix(base + "/")
    }
}

struct MobileHostCredentialInfo {
    let hostID: String
    let uid: String
    /// 4 段 vbase credential 的前三段 JWT（AuthToken）。
    let authToken: String
    let composite: String
    let expiresAt: TimeInterval?

    func isValid(now: Date = Date(), skew: TimeInterval = 60) -> Bool {
        guard let expiresAt else { return false }
        return expiresAt > now.addingTimeInterval(skew).timeIntervalSince1970
    }

    /// 解析 `<36位host_id>.<4段credential>`；host_id = 32位小写hex uid + 4位非零十进制序号。
    static func parse(_ composite: String) -> MobileHostCredentialInfo? {
        let trimmed = composite.trimmingCharacters(in: .whitespacesAndNewlines)
        let parts = trimmed.split(separator: ".", omittingEmptySubsequences: false).map(String.init)
        guard parts.count == 5 else { return nil }
        let hostID = parts[0]
        guard hostID.utf8.count == 36 else { return nil }
        let chars = Array(hostID)
        for ch in chars[0..<32] {
            guard (ch >= "0" && ch <= "9") || (ch >= "a" && ch <= "f") else { return nil }
        }
        let suffix = String(chars[32..<36])
        guard suffix.allSatisfy({ $0 >= "0" && $0 <= "9" }), suffix != "0000" else { return nil }
        let credParts = Array(parts[1...4])
        guard credParts.allSatisfy({ !$0.isEmpty }) else { return nil }
        guard let payload = decodeBase64URLJSON(credParts[1]) else { return nil }
        let uid = (payload["uid"] as? String).flatMap { $0.isEmpty ? nil : $0 }
            ?? (payload["sub"] as? String) ?? ""
        guard uid.utf8.count == 32, hostID.hasPrefix(uid) else { return nil }
        return MobileHostCredentialInfo(
            hostID: hostID,
            uid: uid,
            authToken: credParts[0..<3].joined(separator: "."),
            composite: trimmed,
            expiresAt: (payload["exp"] as? NSNumber)?.doubleValue
        )
    }

    private static func decodeBase64URLJSON(_ segment: String) -> [String: Any]? {
        var base64 = segment
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let remainder = base64.count % 4
        if remainder != 0 {
            base64 += String(repeating: "=", count: 4 - remainder)
        }
        guard let data = Data(base64Encoded: base64),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return nil
        }
        return obj
    }
}

enum MobileHostEnvelope {
    /// 序列化 `window.__aicMobileHostReceive(<objectLiteral>)` 的单个 JSON 参数。
    static func replyObjectJSON(id: String, ok: Bool, result: Any? = nil,
                                errorCode: String? = nil, errorMessage: String? = nil) -> String {
        var dict: [String: Any] = ["type": "reply", "id": id, "ok": ok]
        if ok {
            dict["result"] = result ?? NSNull()
        } else {
            dict["error"] = [
                "code": errorCode ?? "internal",
                "message": errorMessage ?? "unknown error",
            ]
        }
        guard let data = try? JSONSerialization.data(withJSONObject: dict, options: [.fragmentsAllowed]),
              let text = String(data: data, encoding: .utf8) else {
            return "{\"type\":\"reply\",\"id\":\"\",\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"encode failed\"}}"
        }
        return text
    }

    /// 把任意 JSON 字符串安全嵌入 JS 双引号字符串字面量。
    static func jsStringLiteral(_ value: String) -> String {
        guard let data = try? JSONSerialization.data(withJSONObject: [value]),
              let array = String(data: data, encoding: .utf8) else {
            return "\"\""
        }
        return String(array.dropFirst().dropLast())
    }

    static func versionWithVPrefix(_ raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        let bare = trimmed.hasPrefix("v") ? String(trimmed.dropFirst()) : trimmed
        return bare.isEmpty ? "v0.1.0" : "v" + bare
    }
}

/// 设备硬件型号标识：模拟器优先 SIMULATOR_MODEL_IDENTIFIER，否则用 uname.machine，最后回退通用机型名。
func resolveDeviceModelIdentifier(environment: [String: String], machine: String, fallbackModel: String) -> String {
    if let simModel = environment["SIMULATOR_MODEL_IDENTIFIER"], !simModel.isEmpty {
        return simModel
    }
    if !machine.isEmpty {
        return machine
    }
    return fallbackModel
}
