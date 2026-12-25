import AppKit
import Combine
import Sparkle
import SwiftUI

enum Preferences {
    static let startResource = "startResource"
    static let appearance = "appearance"

    static func resource(for value: String) -> ResourceKind {
        ResourceKind(rawValue: value) ?? .pods
    }

    enum Appearance: String, CaseIterable {
        case system, light, dark

        var name: NSAppearance.Name? {
            switch self {
            case .system: nil
            case .light: .aqua
            case .dark: .darkAqua
            }
        }
    }
}

struct PreferredAppearance: ViewModifier {
    @AppStorage(Preferences.appearance) private var appearance = Preferences.Appearance.system

    func body(content: Content) -> some View {
        content.onChange(of: appearance, initial: true) { _, value in
            NSApp.appearance = value.name.flatMap { NSAppearance(named: $0) }
        }
    }
}

@MainActor
final class AppUpdates: ObservableObject {
    private let controller: SPUStandardUpdaterController
    @Published private(set) var canCheck = false
    @Published private(set) var automatic = false
    @Published private(set) var lastCheck: Date?

    init() {
        controller = SPUStandardUpdaterController(
            startingUpdater: true, updaterDelegate: nil, userDriverDelegate: nil
        )
        let updater = controller.updater
        updater.publisher(for: \.canCheckForUpdates).assign(to: &$canCheck)
        updater.publisher(for: \.automaticallyChecksForUpdates).assign(to: &$automatic)
        updater.publisher(for: \.lastUpdateCheckDate).assign(to: &$lastCheck)
    }

    func setAutomatic(_ enabled: Bool) {
        controller.updater.automaticallyChecksForUpdates = enabled
    }

    func check() {
        guard controller.updater.canCheckForUpdates else { return }
        controller.checkForUpdates(nil)
    }
}

struct NodusSettings: View {
    @ObservedObject var updates: AppUpdates
    @AppStorage(Preferences.appearance) private var appearance = Preferences.Appearance.system
    @AppStorage(Preferences.startResource) private var startResource = ResourceKind.pods.rawValue

    var body: some View {
        TabView {
            Form {
                Picker(localized("settingsAppearance"), selection: $appearance) {
                    ForEach(Preferences.Appearance.allCases, id: \.self) { choice in
                        Text(localized("appearance." + choice.rawValue)).tag(choice)
                    }
                }
                .pickerStyle(.segmented)
                Picker(localized("settingsStartResource"), selection: $startResource) {
                    ForEach(ResourceGroup.allCases) { group in
                        Section(group.title) {
                            ForEach(group.kinds, id: \.self) { kind in
                                Text(kind.title).tag(kind.rawValue)
                            }
                        }
                    }
                }
                .onAppear { startResource = Preferences.resource(for: startResource).rawValue }
            }
            .tabItem { Label(localized("settingsGeneral"), systemImage: "gearshape") }

            Form {
                Section {
                    LabeledContent(localized("installedVersion")) {
                        Text(Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "—")
                            .monospacedDigit()
                        Button(localized("checkForUpdates")) { updates.check() }
                            .disabled(!updates.canCheck)
                    }
                    if let date = updates.lastCheck {
                        LabeledContent(localized("lastUpdateCheck")) {
                            Text(date.formatted(date: .abbreviated, time: .shortened))
                                .foregroundStyle(.secondary)
                        }
                    }
                }
                Section {
                    Toggle(localized("automaticChecks"), isOn: Binding(
                        get: { updates.automatic }, set: updates.setAutomatic
                    ))
                } footer: {
                    Text(localized("updateConsent"))
                }
            }
            .tabItem { Label(localized("settingsUpdates"), systemImage: "arrow.triangle.2.circlepath") }
        }
        .formStyle(.grouped)
        .frame(width: 520, height: 245)
    }
}
