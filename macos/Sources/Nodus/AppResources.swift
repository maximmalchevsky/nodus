import Foundation

extension Bundle {
    // SwiftPM's command-line accessor can search the .app root and the build
    // machine's output directory. Packaged apps must use their own Resources.
    static let nodus: Bundle = {
        guard Bundle.main.bundleURL.pathExtension == "app" else { return .module }
        guard let url = Bundle.main.url(forResource: "Nodus_Nodus", withExtension: "bundle"),
              let bundle = Bundle(url: url) else { return .main }
        return bundle
    }()
}

func localized(_ key: String) -> String {
    Bundle.nodus.localizedString(forKey: key, value: nil, table: "Localizable")
}
