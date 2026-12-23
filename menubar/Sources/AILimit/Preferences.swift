import Darwin
import Foundation

struct Preferences {
    private static let key = "AILimit.Preferences"
    private let defaults: UserDefaults

    private struct Values: Codable {
        var language = Locale.preferredLanguages.first?.hasPrefix("zh") == true ? "zh" : "en"
        var period = "5h"
        var hiddenProviders: Set<String> = []
        var hiddenCredits: Set<String> = []
        var openDashboard = false
    }

    private struct Legacy: Decodable {
        let lang: String?
        let global: String?
        let services: [String]?
        let widget: Bool?
    }

    private var values: Values

    init(defaults: UserDefaults = .standard, home: URL = FileManager.default.homeDirectoryForCurrentUser) {
        self.defaults = defaults
        if let data = defaults.data(forKey: Self.key),
           let stored = try? JSONDecoder().decode(Values.self, from: data) {
            values = stored
            return
        }
        values = Values()
        guard let data = try? Data(contentsOf: home.appending(path: ".ai-limit-menubar.json")),
              data.count <= 32 * 1024, let legacy = try? JSONDecoder().decode(Legacy.self, from: data) else { return }
        if let language = legacy.lang, ["zh", "en"].contains(language) { values.language = language }
        if let period = legacy.global, ["5h", "7d"].contains(period) { values.period = period }
        if let services = legacy.services, !services.isEmpty {
            values.hiddenProviders = Set(Provider.allCases.filter { $0 != .llmAPI }.map(\.rawValue))
                .subtracting(services)
        }
        values.openDashboard = legacy.widget ?? false
    }

    var labels: Labels { Labels(language: values.language) }

    var language: String {
        get { values.language }
        set { values.language = newValue; save() }
    }

    var period: String {
        get { values.period }
        set { values.period = newValue; save() }
    }

    var openDashboard: Bool {
        get { values.openDashboard }
        set { values.openDashboard = newValue; save() }
    }

    func includes(_ provider: Provider) -> Bool { !values.hiddenProviders.contains(provider.rawValue) }
    func includes(_ credit: Billing) -> Bool { !values.hiddenCredits.contains(credit.rawValue) }

    mutating func set(_ provider: Provider, visible: Bool) {
        if visible { values.hiddenProviders.remove(provider.rawValue) }
        else { values.hiddenProviders.insert(provider.rawValue) }
        save()
    }

    mutating func set(_ credit: Billing, visible: Bool) {
        if visible { values.hiddenCredits.remove(credit.rawValue) }
        else { values.hiddenCredits.insert(credit.rawValue) }
        save()
    }

    private func save() {
        if let data = try? JSONEncoder().encode(values) {
            defaults.set(data, forKey: Self.key)
        }
    }
}

/// Static facade used by the app; every call builds a fresh production store so `Bundle.main` is read live.
enum LoginItem {
    static var available: Bool { LoginItemStore().available }
    static var enabled: Bool { LoginItemStore().enabled }
    static func set(_ state: Bool) throws { try LoginItemStore().set(state) }
}

/// Login-item state and side effects with injectable home, executable, uid and `launchctl` runner.
struct LoginItemStore: Sendable {
    static let label = "com.zhuchenxi.ai-limit"
    static let executable = "/Applications/ai-limit.app/Contents/MacOS/ai-limit"

    let home: URL
    let executablePath: String?
    let uid: uid_t
    let runLaunchctl: @Sendable (_ operation: String, _ target: String) throws -> Void

    init(
        home: URL = FileManager.default.homeDirectoryForCurrentUser,
        executablePath: String? = Bundle.main.executableURL?.resolvingSymlinksInPath().path,
        uid: uid_t = getuid(),
        runLaunchctl: @escaping @Sendable (_ operation: String, _ target: String) throws -> Void = { try LoginItemStore.launchctl($0, $1) }
    ) {
        self.home = home
        self.executablePath = executablePath
        self.uid = uid
        self.runLaunchctl = runLaunchctl
    }

    var plist: URL { home.appending(path: "Library/LaunchAgents/\(Self.label).plist") }
    var target: String { "gui/\(uid)/\(Self.label)" }
    var available: Bool { executablePath == Self.executable }
    var enabled: Bool { FileManager.default.fileExists(atPath: plist.path) }

    func set(_ state: Bool) throws {
        guard available else { throw CocoaError(.featureUnsupported) }
        if state {
            let log = home.appending(path: ".ai-limit-launchd.log").path
            let definition: [String: Any] = [
                "Label": Self.label, "ProgramArguments": [Self.executable], "RunAtLoad": true,
                "KeepAlive": false, "StandardOutPath": log, "StandardErrorPath": log,
            ]
            let data = try PropertyListSerialization.data(fromPropertyList: definition, format: .xml, options: 0)
            try FileManager.default.createDirectory(at: plist.deletingLastPathComponent(), withIntermediateDirectories: true)
            try data.write(to: plist, options: .atomic)
            do {
                try runLaunchctl("enable", target)
            } catch {
                try? FileManager.default.removeItem(at: plist)
                throw error
            }
        } else {
            // A bootout would also terminate this process when it was started at login.
            try runLaunchctl("disable", target)
            do {
                try FileManager.default.removeItem(at: plist)
            } catch {
                try? runLaunchctl("enable", target)
                throw error
            }
        }
    }

    static func launchctl(_ operation: String, _ target: String) throws {
        let task = Process()
        task.executableURL = URL(fileURLWithPath: "/bin/launchctl")
        task.arguments = [operation, target]
        task.standardOutput = FileHandle.nullDevice
        task.standardError = FileHandle.nullDevice
        try task.run()
        task.waitUntilExit()
        guard task.terminationStatus == 0 else { throw CocoaError(.fileWriteUnknown) }
    }
}
