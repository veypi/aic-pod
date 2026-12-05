import Foundation

enum WatchL10n {
    private static let table: [String: [String: String]] = {
        guard let url = Bundle.main.url(forResource: "l10n", withExtension: "json"),
              let data = try? Data(contentsOf: url),
              let table = try? JSONDecoder().decode([String: [String: String]].self, from: data) else {
            return [:]
        }
        return table
    }()

    static func text(_ key: String) -> String {
        let language = Locale.current.language.languageCode?.identifier == "en" ? "en-US" : "zh-CN"
        return table[language]?[key] ?? table["zh-CN"]?[key] ?? key
    }
}
