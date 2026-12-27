//
//  AppleSignInSupport.swift
//  aic-pod · mobile/ios
//
//  Apple 原生登录取消/失败分类（纯 Foundation，可独立编译测试）。
//  官方用户取消 = ASAuthorizationErrorCanceled (1001)；
//  1000 是 ASAuthorizationErrorUnknown，不能一律当取消静默吞掉（也可能是真实失败）。
//

import Foundation

enum AppleSignInError: Error, Equatable {
    case cancelled
    case authorizationFailed(domain: String, code: Int)
}

enum AppleSignInErrorClassifier {
    static let authorizationDomain = "com.apple.AuthenticationServices.AuthorizationError"
    static let canceledCode = 1001

    static func isCancellation(domain: String, code: Int, underlying: [(domain: String, code: Int)]) -> Bool {
        if domain == authorizationDomain && code == canceledCode { return true }
        for item in underlying where item.domain == authorizationDomain && item.code == canceledCode {
            return true
        }
        return false
    }

    static func underlyingChain(of error: NSError) -> [(domain: String, code: Int)] {
        var out: [(domain: String, code: Int)] = []
        var current = error.userInfo[NSUnderlyingErrorKey] as? NSError
        var depth = 0
        while let err = current, depth < 5 {
            out.append((domain: err.domain, code: err.code))
            current = err.userInfo[NSUnderlyingErrorKey] as? NSError
            depth += 1
        }
        return out
    }

    static func classify(_ error: Error) -> AppleSignInError {
        if let known = error as? AppleSignInError { return known }
        let ns = error as NSError
        if isCancellation(domain: ns.domain, code: ns.code, underlying: underlyingChain(of: ns)) {
            return .cancelled
        }
        return .authorizationFailed(domain: ns.domain, code: ns.code)
    }
}
