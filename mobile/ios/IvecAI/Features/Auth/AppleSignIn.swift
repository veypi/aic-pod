//
//  AppleSignIn.swift
//  aic-pod · mobile/ios
//
//  Sign in with Apple 原生授权。服务端先签发一次性 nonce，Apple 返回的
//  identityToken 与该 nonce 一起交给 vbase Exchange 验签，不能信任客户端资料。
//

import AuthenticationServices
import UIKit

struct AppleSignInCredential {
    var identityToken: String
    /// vbase ProfileProvider 的形状；只传姓名，邮箱以 identityToken 为准。
    var profile: String
}

@MainActor
final class AppleSignInClient: NSObject {
    private var continuation: CheckedContinuation<AppleSignInCredential, Error>?
    /// 必须强引用持有控制器直到回调结束：delegate 是弱引用，仅局部变量会在弹窗期间被 ARC 回收，
    /// 提前析构会让授权流程以 ASAuthorizationErrorUnknown(1000) 中断。
    private var activeController: ASAuthorizationController?

    func signIn(nonce: String) async throws -> AppleSignInCredential {
        // 重入保护：先让旧请求按取消结束，避免两个 continuation 串台。
        if activeController != nil || continuation != nil {
            let oldController = activeController
            activeController = nil
            finish(.failure(AppleSignInError.cancelled))
            oldController?.cancel()
        }
        let request = ASAuthorizationAppleIDProvider().createRequest()
        request.requestedScopes = [.fullName, .email]
        request.nonce = nonce
        let controller = ASAuthorizationController(authorizationRequests: [request])
        controller.delegate = self
        controller.presentationContextProvider = self
        activeController = controller
        return try await withCheckedThrowingContinuation { continuation in
            self.continuation = continuation
            controller.performRequests()
        }
    }

    private func finish(_ result: Result<AppleSignInCredential, Error>) {
        let continuation = continuation
        self.continuation = nil
        activeController = nil
        continuation?.resume(with: result)
    }
}

extension AppleSignInClient: ASAuthorizationControllerPresentationContextProviding {
    func presentationAnchor(for controller: ASAuthorizationController) -> ASPresentationAnchor {
        for scene in UIApplication.shared.connectedScenes {
            guard let windowScene = scene as? UIWindowScene,
                  let window = windowScene.windows.first(where: { $0.isKeyWindow }) else { continue }
            return window
        }
        return UIWindow()
    }
}

extension AppleSignInClient: ASAuthorizationControllerDelegate {
    func authorizationController(controller: ASAuthorizationController,
                                 didCompleteWithAuthorization authorization: ASAuthorization) {
        guard controller === activeController else { return }
        do {
            guard let credential = authorization.credential as? ASAuthorizationAppleIDCredential,
                  let tokenData = credential.identityToken,
                  let identityToken = String(data: tokenData, encoding: .utf8),
                  !identityToken.isEmpty else {
                throw AuthError.invalidToken
            }
            var name: [String: String] = [:]
            if let firstName = credential.fullName?.givenName, !firstName.isEmpty {
                name["firstName"] = firstName
            }
            if let lastName = credential.fullName?.familyName, !lastName.isEmpty {
                name["lastName"] = lastName
            }
            let profile = name.isEmpty ? [:] : ["name": name]
            let data = try JSONSerialization.data(withJSONObject: profile)
            let profileJSON = String(data: data, encoding: .utf8) ?? ""
            finish(.success(AppleSignInCredential(identityToken: identityToken, profile: profileJSON)))
        } catch {
            finish(.failure(error))
        }
    }

    func authorizationController(controller: ASAuthorizationController, didCompleteWithError error: Error) {
        guard controller === activeController else { return }
        let classified = AppleSignInErrorClassifier.classify(error)
        if case .authorizationFailed(let domain, let code) = classified {
            let chain = AppleSignInErrorClassifier.underlyingChain(of: error as NSError)
                .map { "\($0.domain):\($0.code)" }
                .joined(separator: ",")
            AicLog.debug("Apple sign-in failed domain=\(domain) code=\(code) underlying=[\(chain)]")
        }
        finish(.failure(classified))
    }
}
