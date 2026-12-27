//
//  AppleSignInTests.swift
//  纯逻辑测试：Apple 登录取消/失败分类与错误链遍历（swiftc macOS 独立编译）。
//

import Foundation

@main
enum AppleSignInTests {
    static func main() {
        var count = 0
        func expect(_ cond: Bool, _ label: String) {
            count += 1
            if !cond { fatalError("FAILED: \(label)") }
        }

        let domain = AppleSignInErrorClassifier.authorizationDomain
        let directCancel = NSError(domain: domain, code: 1001)
        expect(AppleSignInErrorClassifier.classify(directCancel) == .cancelled, "1001 is cancellation")

        let unknown1000 = NSError(domain: domain, code: 1000, userInfo: [NSLocalizedDescriptionKey: "raw error"])
        expect(AppleSignInErrorClassifier.classify(unknown1000) == .authorizationFailed(domain: domain, code: 1000),
               "bare 1000 must not be silently swallowed as cancel")

        let wrappedCancel = NSError(domain: domain, code: 1000, userInfo: [NSUnderlyingErrorKey: directCancel])
        expect(AppleSignInErrorClassifier.classify(wrappedCancel) == .cancelled, "underlying 1001 inside 1000 is cancellation")

        let deepChain = NSError(domain: "outer", code: 1, userInfo: [
            NSUnderlyingErrorKey: NSError(domain: "mid", code: 2, userInfo: [NSUnderlyingErrorKey: directCancel]),
        ])
        expect(AppleSignInErrorClassifier.classify(deepChain) == .cancelled, "deep underlying cancellation")

        let networkCancelled = NSError(domain: NSURLErrorDomain, code: NSURLErrorCancelled)
        expect(AppleSignInErrorClassifier.classify(networkCancelled) == .authorizationFailed(domain: NSURLErrorDomain, code: NSURLErrorCancelled),
               "bare NSURLErrorCancelled is not Apple cancel")

        let alreadyKnown = AppleSignInError.cancelled as Error
        expect(AppleSignInErrorClassifier.classify(alreadyKnown) == .cancelled, "idempotent classify")

        print("AppleSignInTests passed (\(count) checks)")
    }
}
