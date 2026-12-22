import Actions
import Foundation
import Observation

public enum StatusSoundName: String, CaseIterable, Codable, Sendable {
    case attention
    case warning
    case error
    case success
    case ready
    case loading
    case tap
}

public struct ActivityStatusPreference: Codable, Equatable, Sendable {
    public var enabled: Bool
    public var tabs: Bool
    public var notifications: Bool
    public var dockBadge: Bool
    public var sound: Bool
    public var soundName: StatusSoundName

    public init(
        enabled: Bool = true,
        tabs: Bool = true,
        notifications: Bool = true,
        dockBadge: Bool = true,
        sound: Bool = false,
        soundName: StatusSoundName = .attention
    ) {
        self.enabled = enabled
        self.tabs = tabs
        self.notifications = notifications
        self.dockBadge = dockBadge
        self.sound = sound
        self.soundName = soundName
    }
}

public struct SettingsChangeEvent: Equatable, Sendable {
    public let key: String
    public let value: String
}

/// Persistent, observable store backing all 150 macOS Settings rows and all 87 `client.setting.*` actions.
@MainActor
@Observable
public final class SettingsStore {
    public static let defaultConfigURL: URL = {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent(".config/portal/settings.json")
    }()

    public private(set) var values: [String: String] = [:]
    public private(set) var statusPreferences: [String: ActivityStatusPreference] = [
        "working": ActivityStatusPreference(enabled: true, tabs: true, notifications: false, dockBadge: false, sound: false, soundName: .loading),
        "blocked": ActivityStatusPreference(enabled: true, tabs: true, notifications: true, dockBadge: true, sound: true, soundName: .attention),
        "error": ActivityStatusPreference(enabled: true, tabs: true, notifications: true, dockBadge: true, sound: true, soundName: .error),
        "done": ActivityStatusPreference(enabled: true, tabs: true, notifications: true, dockBadge: true, sound: true, soundName: .success),
    ]

    public let fileURL: URL
    public var onChange: ((SettingsChangeEvent) -> Void)?
    private var continuations: [UUID: AsyncStream<SettingsChangeEvent>.Continuation] = [:]

    public init(fileURL: URL = SettingsStore.defaultConfigURL, loadFromDisk: Bool = true) {
        self.fileURL = fileURL
        // Seed defaults from catalog
        for def in SettingsCatalog.all {
            values[def.key] = def.defaultValue
        }
        // Additional non-action defaults
        values["general.client_info.remote_control"] = "true"
        values["general.client_info.label"] = Host.current().localizedName ?? "Mac"
        values["terminal.permissions.clipboard_read_access"] = "ask"
        values["notifications.program_activity.animate_blocked_tabs"] = "true"
        values["interface.floating_windows.minimized_floating_windows"] = "bottom_right"
        values["interface.keyboard_and_trackpad.vim_motions_in_list_search_fields"] = "true"
        values["interface.quick_terminal.shortcut"] = "ctrl+shift+space"
        values["interface.quick_terminal.close_when_focus_is_lost"] = "true"
        values["interface.quick_terminal_window.pin_to"] = "top"
        values["interface.quick_terminal_window.width"] = "100"
        values["interface.quick_terminal_window.height"] = "45"
        values["interface.quick_terminal_window.hide_during_screen_sharing"] = "false"
        values["app.version.update.channel"] = "stable"

        if loadFromDisk {
            load()
        }
    }

    public func changes() -> AsyncStream<SettingsChangeEvent> {
        let id = UUID()
        return AsyncStream { cont in
            continuations[id] = cont
            cont.onTermination = { [weak self] _ in
                Task { @MainActor in self?.continuations.removeValue(forKey: id) }
            }
        }
    }

    private func emit(key: String, value: String) {
        let ev = SettingsChangeEvent(key: key, value: value)
        onChange?(ev)
        for cont in continuations.values {
            cont.yield(ev)
        }
    }

    // MARK: - Typed Getters / Setters

    public func string(for key: String) -> String {
        values[key] ?? SettingsCatalog.byKey[key]?.defaultValue ?? ""
    }

    public func bool(for key: String) -> Bool {
        let v = string(for: key).lowercased()
        return v == "true" || v == "1" || v == "yes"
    }

    public func double(for key: String) -> Double {
        Double(string(for: key)) ?? Double(SettingsCatalog.byKey[key]?.defaultValue ?? "0") ?? 0
    }

    public func set(_ value: String, for key: String, persist: Bool = true) {
        var finalValue = value
        if let def = SettingsCatalog.byKey[key], def.kind == .number, let num = Double(value) {
            let clamped = min(def.maxValue, max(def.minValue, num))
            finalValue = (clamped == clamped.rounded()) ? String(Int(clamped)) : String(format: "%.2f", clamped)
        }
        values[key] = finalValue
        emit(key: key, value: finalValue)
        if persist { try? save() }
    }

    public func setBool(_ value: Bool, for key: String, persist: Bool = true) {
        set(value ? "true" : "false", for: key, persist: persist)
    }

    public func setDouble(_ value: Double, for key: String, persist: Bool = true) {
        set(String(value), for: key, persist: persist)
    }

    public func reset(key: String) {
        guard let def = SettingsCatalog.byKey[key] else { return }
        set(def.defaultValue, for: key)
    }

    // MARK: - Status Group Updates

    public func statusPreference(for status: String) -> ActivityStatusPreference {
        statusPreferences[status] ?? ActivityStatusPreference()
    }

    public func updateStatusPreference(_ status: String, _ pref: ActivityStatusPreference, persist: Bool = true) {
        statusPreferences[status] = pref
        values["notifications.activity.status_\(status)"] = pref.enabled ? "true" : "false"
        emit(key: "notifications.activity.status_\(status)", value: pref.enabled ? "true" : "false")
        if persist { try? save() }
    }

    // MARK: - Execute any of the 87 `client.setting.*` Actions

    @discardableResult
    public func applySettingAction(id: String, args: [String: String] = [:]) -> ActionResult {
        guard let def = SettingsCatalog.byActionID[id] else {
            return .rejected("Unknown setting action: \(id)")
        }

        switch def.kind {
        case .bool:
            let next: Bool
            if let raw = args["value"]?.lowercased() {
                next = (raw == "true" || raw == "1" || raw == "yes")
            } else {
                next = !bool(for: def.key)
            }
            setBool(next, for: def.key)
            return .ok("\(def.label) = \(next)", data: ["value": next ? "true" : "false"])

        case .choice:
            let next: String
            if let val = args["value"], def.options.contains(val) {
                next = val
            } else if let val = args["value"], !def.options.isEmpty {
                return .rejected("Invalid choice '\(val)' for \(def.key). Expected one of: \(def.options.joined(separator: ", ")).")
            } else if let idx = def.options.firstIndex(of: string(for: def.key)), !def.options.isEmpty {
                next = def.options[(idx + 1) % def.options.count]
            } else {
                next = def.options.first ?? ""
            }
            set(next, for: def.key)
            return .ok("\(def.label) = \(next)", data: ["value": next])

        case .number:
            if args["reset"]?.lowercased() == "true" {
                reset(key: def.key)
                return .ok("\(def.label) reset to \(string(for: def.key))", data: ["value": string(for: def.key)])
            }
            var current = double(for: def.key)
            if let raw = args["value"], let val = Double(raw) {
                current = val
            } else if let inc = args["increase"].flatMap(Double.init) {
                current += inc * def.step
            } else if let dec = args["decrease"].flatMap(Double.init) {
                current -= dec * def.step
            } else {
                return .rejected("Provide value, increase, decrease, or reset=true for \(def.key).")
            }
            let clamped = min(def.maxValue, max(def.minValue, current))
            setDouble(clamped, for: def.key)
            return .ok("\(def.label) = \(string(for: def.key))", data: ["value": string(for: def.key)])

        case .string:
            guard let val = args["value"] else {
                return .rejected("Missing required 'value' argument for \(def.key).")
            }
            set(val, for: def.key)
            return .ok("\(def.label) updated", data: ["value": val])

        case .statusGroup:
            let statusName = def.key.replacingOccurrences(of: "notifications.activity.status_", with: "")
            var pref = statusPreference(for: statusName)
            if args.isEmpty {
                pref.enabled.toggle()
            } else {
                if let raw = args["value"]?.lowercased() {
                    let on = (raw == "true" || raw == "1")
                    pref.enabled = on
                    pref.tabs = on
                    pref.notifications = on
                    pref.dockBadge = on
                    pref.sound = on
                }
                if let v = args["tabs"]?.lowercased() { pref.tabs = (v == "true" || v == "1") }
                if let v = args["notifications"]?.lowercased() { pref.notifications = (v == "true" || v == "1") }
                if let v = args["dock_badge"]?.lowercased() { pref.dockBadge = (v == "true" || v == "1") }
                if let v = args["sound"]?.lowercased() { pref.sound = (v == "true" || v == "1") }
                if let sn = args["sound_name"], let parsed = StatusSoundName(rawValue: sn) {
                    pref.soundName = parsed
                }
            }
            updateStatusPreference(statusName, pref)
            return .ok("\(def.label) updated", data: ["enabled": pref.enabled ? "true" : "false"])

        case .actionOnly:
            return .ok("\(def.label) requires UI interaction.")
        }
    }

    // MARK: - Persistence (`~/.config/portal/settings.json`)

    private struct PersistedDocument: Codable {
        var version: Int = 1
        var values: [String: String]
        var statusPreferences: [String: ActivityStatusPreference]
    }

    public func save() throws {
        let dir = fileURL.deletingLastPathComponent()
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let doc = PersistedDocument(values: values, statusPreferences: statusPreferences)
        let enc = JSONEncoder()
        enc.outputFormatting = [.prettyPrinted, .sortedKeys]
        let data = try enc.encode(doc)
        try data.write(to: fileURL, options: .atomic)
    }

    public func load() {
        guard let data = try? Data(contentsOf: fileURL),
              let doc = try? JSONDecoder().decode(PersistedDocument.self, from: data) else {
            return
        }
        for (k, v) in doc.values {
            values[k] = v
        }
        for (k, v) in doc.statusPreferences {
            statusPreferences[k] = v
        }
    }

    public func search(_ query: String, pane: String? = nil) -> [SettingDefinition] {
        let base = pane == nil ? SettingsCatalog.all : SettingsCatalog.all.filter { $0.pane == pane }
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return base }
        return base.filter { def in
            def.label.lowercased().contains(q)
                || def.description.lowercased().contains(q)
                || def.section.lowercased().contains(q)
                || def.key.lowercased().contains(q)
                || def.keywords.contains { $0.lowercased().contains(q) }
        }
    }

    public func sections(in pane: String) -> [(name: String, items: [SettingDefinition])] {
        var order: [String] = []
        var grouped: [String: [SettingDefinition]] = [:]
        for def in SettingsCatalog.all where def.pane == pane {
            if grouped[def.section] == nil {
                order.append(def.section)
                grouped[def.section] = []
            }
            grouped[def.section]?.append(def)
        }
        return order.map { ($0, grouped[$0] ?? []) }
    }
}
