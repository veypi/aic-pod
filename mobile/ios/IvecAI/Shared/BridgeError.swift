//
//  BridgeError.swift
//  aic-pod · mobile/ios
//
//  桥方法的失败原因。失败一律 reject，不静默回退 Web。
//

import Foundation

enum BridgeError: LocalizedError {
    /// 方法不存在。
    case unsupported(String)
    /// 参数非法（白名单外的取值）。
    case invalidValue(method: String, value: String)
    /// 原生内容捕获失败。
    case captureFailed(String)

    var errorDescription: String? {
        switch self {
        case let .unsupported(method):
            return "unsupported aicHost method: \(method)"
        case let .invalidValue(method, value):
            return "invalid value for \(method): \(value)"
        case let .captureFailed(message):
            return message
        }
    }
}
