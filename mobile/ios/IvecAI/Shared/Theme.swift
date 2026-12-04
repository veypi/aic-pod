//
//  Theme.swift
//  aic-pod · mobile/ios
//
//  品牌视觉：ivec 是单色系（纯黑标记 + #f1f8ff 浅底），
//  深色模式按品牌规则反相。壳侧不引入额外彩色。
//

import SwiftUI

enum Brand {
    /// 品牌浅底（同时是图标底色）。
    static let field = Color(red: 241 / 255, green: 248 / 255, blue: 255 / 255)

    private static let darkInk = UIColor(red: 17 / 255, green: 24 / 255, blue: 39 / 255, alpha: 1)
    private static let lightInk = UIColor(red: 241 / 255, green: 248 / 255, blue: 255 / 255, alpha: 1)

    /// 主操作底色：浅色用品牌黑，深色反相为品牌浅底。
    static let ink = Color(uiColor: UIColor { traits in
        traits.userInterfaceStyle == .dark ? lightInk : darkInk
    })

    /// 主操作上的文字与图标：始终与 ink 保持反相对比。
    static let onInk = Color(uiColor: UIColor { traits in
        traits.userInterfaceStyle == .dark ? darkInk : .white
    })
}

extension Color {
    /// 语义色：跟随系统浅/深色。
    /// 浅色模式取平台图标 squircle 底色 #f1f8ff（与登录窗背景一致），深色用纯黑并与 aic 网页主题一致。
    static var brandBackground: Color {
        Color(uiColor: UIColor { traits in
            traits.userInterfaceStyle == .dark
                ? .black
                : UIColor(red: 241 / 255, green: 248 / 255, blue: 255 / 255, alpha: 1)
        })
    }

    static var brandSurface: Color {
        Color(uiColor: .secondarySystemGroupedBackground)
    }

    static var brandPrimary: Color {
        Color(uiColor: .label)
    }

    static var brandSecondary: Color {
        Color(uiColor: .secondaryLabel)
    }

    static var brandBorder: Color {
        Color(uiColor: .separator)
    }
}

/// 主题应用：把 ServerConfig 的选择映射成 SwiftUI 配色方案。
struct BrandThemeModifier: ViewModifier {
    let theme: AppTheme

    func body(content: Content) -> some View {
        content
            .preferredColorScheme(scheme)
            .tint(Brand.ink)
    }

    private var scheme: ColorScheme? {
        switch theme {
        case .system: return nil
        case .light: return .light
        case .dark: return .dark
        }
    }
}

extension View {
    func brandTheme(_ theme: AppTheme) -> some View {
        modifier(BrandThemeModifier(theme: theme))
    }
}
