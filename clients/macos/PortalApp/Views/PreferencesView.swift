import Actions
import ClientCore
import Features
import GhosttyRender
import PortalMigrate
import Settings
import SwiftUI

struct PreferencesView: View {
    @Bindable var controller: AppController
    @State private var selectedPane: String = "General"
    @State private var searchQuery: String = ""
    @State private var showMigrateSheet: Bool = false
    @State private var migrateOutput: String = ""
    @State private var themeImportMessage: String = ""

    private var isDark: Bool { controller.store.isDarkAppearance }
    private var bgSidebar: Color { isDark ? Color(red: 0.067, green: 0.075, blue: 0.098) : Color(red: 0.945, green: 0.949, blue: 0.961) }
    private var bgDetail: Color { isDark ? Color(red: 0.043, green: 0.051, blue: 0.071) : Color(red: 0.973, green: 0.976, blue: 0.984) }
    private var bgCard: Color { isDark ? Color(red: 0.078, green: 0.090, blue: 0.118) : Color.white }
    private var borderCol: Color { isDark ? Color.white.opacity(0.09) : Color.black.opacity(0.08) }

    init(controller: AppController, initialPane: String = "General") {
        self.controller = controller
        self._selectedPane = State(initialValue: initialPane)
    }

    var body: some View {
        HStack(spacing: 0) {
            // Left Preferences Sidebar
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Image(systemName: "slider.horizontal.3")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(.secondary)
                    Text("Settings")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(.secondary)
                    Spacer()
                }
                .padding(.horizontal, 14)
                .padding(.top, 14)
                .padding(.bottom, 8)

                ForEach(SettingsCatalog.panes, id: \.self) { pane in
                    let active = (pane == selectedPane)
                    Button {
                        selectedPane = pane
                        searchQuery = ""
                    } label: {
                        HStack(spacing: 9) {
                            RoundedRectangle(cornerRadius: 5, style: .continuous)
                                .fill(badgeColor(for: pane))
                                .frame(width: 20, height: 20)
                                .overlay(
                                    Image(systemName: icon(for: pane))
                                        .font(.system(size: 10, weight: .semibold))
                                        .foregroundStyle(.white)
                                )
                            Text(pane)
                                .font(.system(size: 12.5, weight: active ? .semibold : .regular))
                                .foregroundStyle(active ? (isDark ? Color.white : Color(red: 0.08, green: 0.09, blue: 0.13)) : .primary)
                            Spacer()
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                        .background(
                            RoundedRectangle(cornerRadius: 7, style: .continuous)
                                .fill(active ? (isDark ? Color.white.opacity(0.11) : Color.black.opacity(0.07)) : Color.clear)
                        )
                    }
                    .buttonStyle(.plain)
                    .padding(.horizontal, 8)
                    .accessibilityIdentifier("portal.preferences.pane.\(pane.lowercased().replacingOccurrences(of: " ", with: "_"))")
                }

                Spacer()

                HStack {
                    Text("\(SettingsCatalog.all.count) settings")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(.tertiary)
                    Spacer()
                    Text("\(ThemeLibrary.shared.builtInThemes.count) themes")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(.tertiary)
                }
                .padding(.horizontal, 14)
                .padding(.bottom, 12)
            }
            .frame(width: 208)
            .background(bgSidebar)

            Rectangle().fill(borderCol).frame(width: 1)

            // Right Detail Pane
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    Text(searchQuery.isEmpty ? selectedPane : "Search Results")
                        .font(.system(size: 18, weight: .semibold))
                    Spacer()
                    HStack(spacing: 6) {
                        Image(systemName: "magnifyingglass")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                        TextField("Search \(SettingsCatalog.all.count) settings…", text: $searchQuery)
                            .textFieldStyle(.plain)
                            .font(.system(size: 12))
                            .accessibilityIdentifier("portal.preferences.search")
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 5)
                    .frame(width: 220)
                    .background(
                        RoundedRectangle(cornerRadius: 7, style: .continuous)
                            .fill(isDark ? Color.white.opacity(0.06) : Color.black.opacity(0.05))
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 7, style: .continuous)
                            .stroke(borderCol, lineWidth: 1)
                    )
                    Button {
                        controller.store.preferencesOpen = false
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .foregroundStyle(.secondary)
                    }
                    .buttonStyle(.borderless)
                    .accessibilityIdentifier("portal.preferences.close")
                    .accessibilityLabel("Close Settings")
                }
                .padding(.horizontal, 22)
                .padding(.vertical, 14)
                .background(bgDetail)

                Rectangle().fill(borderCol).frame(height: 1)

                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 18) {
                        if selectedPane == "Themes" && searchQuery.isEmpty {
                            themePickerCard
                        }
                        if selectedPane == "General" && searchQuery.isEmpty {
                            sparkleCard
                        }
                        if selectedPane == "Integrations" && searchQuery.isEmpty {
                            migrateCard
                        }

                        if !searchQuery.isEmpty {
                            let results = controller.settings.search(searchQuery)
                            VStack(spacing: 0) {
                                ForEach(results) { def in
                                    settingRow(def)
                                    if def.id != results.last?.id {
                                        Rectangle().fill(borderCol).frame(height: 1).padding(.leading, 14)
                                    }
                                }
                            }
                            .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(bgCard))
                            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).stroke(borderCol, lineWidth: 1))
                        } else {
                            ForEach(controller.settings.sections(in: selectedPane), id: \.name) { sec in
                                VStack(alignment: .leading, spacing: 7) {
                                    Text(sec.name.uppercased())
                                        .font(.system(size: 10.5, weight: .semibold))
                                        .foregroundStyle(.secondary)
                                        .padding(.leading, 4)
                                    VStack(spacing: 0) {
                                        ForEach(sec.items) { def in
                                            settingRow(def)
                                            if def.id != sec.items.last?.id {
                                                Rectangle().fill(borderCol).frame(height: 1).padding(.leading, 14)
                                            }
                                        }
                                    }
                                    .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(bgCard))
                                    .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).stroke(borderCol, lineWidth: 1))
                                }
                            }
                        }
                    }
                    .padding(22)
                }
                .background(bgDetail)
            }
        }
        .frame(minWidth: 780, minHeight: 540)
        .background(SettingsWindowFrameAutosave(name: "PortalSettingsWindow"))
        .accessibilityIdentifier("portal.preferences.root")
        .sheet(isPresented: $showMigrateSheet) {
            VStack(alignment: .leading, spacing: 12) {
                Text("PortalMigrate Preview (init.lua)").font(.headline)
                ScrollView {
                    Text(migrateOutput.isEmpty ? "-- No legacy configs found in standard paths." : migrateOutput)
                        .font(.system(.caption, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(10)
                }
                .background(Color(nsColor: .textBackgroundColor))
                .clipShape(RoundedRectangle(cornerRadius: 6))
                HStack {
                    Spacer()
                    Button("Close") { showMigrateSheet = false }
                        .buttonStyle(.borderedProminent)
                }
            }
            .padding(20)
            .frame(width: 560, height: 420)
        }
    }

    private var themePickerCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("Built-in Portal Themes (\(ThemeLibrary.shared.builtInThemes.count))")
                    .font(.headline)
                Spacer()
                Button("Import Ghostty / .itermcolors…") {
                    controller.promptImportThemeFile { msg in
                        themeImportMessage = msg
                    }
                }
            }
            if !themeImportMessage.isEmpty {
                Text(themeImportMessage).font(.caption).foregroundStyle(.secondary)
            }
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 10)], spacing: 10) {
                ForEach(ThemeLibrary.shared.builtInThemes) { doc in
                    let t = doc.toPortalTheme()
                    let isSelected = (doc.id == controller.store.activeThemeID)
                    Button {
                        controller.applyTheme(doc)
                    } label: {
                        HStack(spacing: 8) {
                            RoundedRectangle(cornerRadius: 4)
                                .fill(Color(red: Double(t.background.r)/255, green: Double(t.background.g)/255, blue: Double(t.background.b)/255))
                                .overlay(
                                    Circle()
                                        .fill(Color(red: Double(t.paneBorderActive.r)/255, green: Double(t.paneBorderActive.g)/255, blue: Double(t.paneBorderActive.b)/255))
                                        .frame(width: 8, height: 8)
                                )
                                .frame(width: 24, height: 24)
                            VStack(alignment: .leading, spacing: 1) {
                                Text(doc.name).font(.caption.weight(.medium)).lineLimit(1)
                                Text(doc.appearance.capitalized).font(.caption2).foregroundStyle(.secondary)
                            }
                            Spacer()
                        }
                        .padding(8)
                        .background(isSelected ? Color.accentColor.opacity(isDark ? 0.22 : 0.12) : bgCard)
                        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).stroke(isSelected ? Color.accentColor : borderCol, lineWidth: isSelected ? 1.5 : 1))
                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("portal.preferences.theme.\(doc.id)")
                }
            }
        }
    }

    private var sparkleCard: some View {
        VStack(alignment: .leading, spacing: 7) {
            Text("SOFTWARE UPDATES").font(.system(size: 10.5, weight: .semibold)).foregroundStyle(.secondary).padding(.leading, 4)
            VStack(alignment: .leading, spacing: 12) {
                HStack(alignment: .center) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Release Channel")
                            .font(.system(size: 13, weight: .medium))
                        Text(controller.store.updateConfig.channel.summary)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Picker("Release Channel", selection: Binding(
                        get: { controller.store.updateConfig.channel },
                        set: { newChannel in
                            _ = controller.dispatcher.dispatch(
                                "client.update.set_channel",
                                args: ["channel": newChannel.rawValue],
                                source: .menu
                            )
                        }
                    )) {
                        ForEach(ReleaseChannel.allCases) { ch in
                            Text(ch.displayName).tag(ch)
                        }
                    }
                    .labelsHidden()
                    .pickerStyle(.segmented)
                    .frame(width: 240)
                    .accessibilityIdentifier("portal.preferences.releaseChannel")
                }

                Rectangle().fill(borderCol).frame(height: 1)

                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Feed URL: \(controller.store.updateConfig.activeFeedURL)")
                            .font(.system(.caption, design: .monospaced))
                        Text("Channel: \(controller.store.updateConfig.channel.rawValue) · Automation: \(controller.store.updateConfig.automation.rawValue) · SHA-256 verified")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Check Now") {
                        _ = controller.dispatcher.dispatch("client.update.check", source: .menu)
                        let cfg = controller.store.updateConfig
                        let version = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "0.1.0-preview.1"
                        Task { @MainActor in
                            let result = await UpdateChecker.checkLatestRelease(config: cfg, currentVersion: version)
                            controller.store.lastStatusMessage = result.message
                        }
                    }
                    .accessibilityIdentifier("portal.preferences.checkUpdates")
                }
            }
            .padding(14)
            .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(bgCard))
            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).stroke(borderCol, lineWidth: 1))
        }
    }

    private var migrateCard: some View {
        VStack(alignment: .leading, spacing: 7) {
            Text("MIGRATE EXISTING TERMINAL CONFIG").font(.system(size: 10.5, weight: .semibold)).foregroundStyle(.secondary).padding(.leading, 4)
            HStack {
                Text("Import keybindings from tmux, iTerm2, Ghostty, WezTerm, or Kitty into init.lua while enforcing the macOS reserved-key blacklist.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Spacer()
                Button("Preview Migration…") {
                    migrateOutput = controller.previewConfigMigration()
                    showMigrateSheet = true
                }
                .accessibilityIdentifier("portal.preferences.previewMigration")
            }
            .padding(14)
            .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(bgCard))
            .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).stroke(borderCol, lineWidth: 1))
        }
    }

    @ViewBuilder
    private func settingRow(_ def: SettingDefinition) -> some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(def.label).font(.system(size: 13, weight: .medium))
                Text(def.description)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer()
            switch def.kind {
            case .bool:
                Toggle("", isOn: Binding(
                    get: { controller.settings.bool(for: def.key) },
                    set: { controller.settings.setBool($0, for: def.key) }
                ))
                .labelsHidden()
            case .choice:
                Picker("", selection: Binding(
                    get: { controller.settings.string(for: def.key) },
                    set: { controller.settings.set($0, for: def.key) }
                )) {
                    ForEach(def.options, id: \.self) { opt in
                        Text(opt.replacingOccurrences(of: "_", with: " ").capitalized).tag(opt)
                    }
                }
                .labelsHidden()
                .frame(width: 170)
            case .number:
                HStack(spacing: 6) {
                    Slider(
                        value: Binding(
                            get: { controller.settings.double(for: def.key) },
                            set: { controller.settings.setDouble($0, for: def.key) }
                        ),
                        in: def.minValue...max(def.minValue + 0.01, def.maxValue)
                    )
                    .frame(width: 120)
                    Text(controller.settings.string(for: def.key))
                        .font(.system(.caption, design: .monospaced))
                        .frame(width: 44, alignment: .trailing)
                }
            case .string:
                TextField(def.defaultValue, text: Binding(
                    get: { controller.settings.string(for: def.key) },
                    set: { controller.settings.set($0, for: def.key) }
                ))
                .textFieldStyle(.roundedBorder)
                .frame(width: 180)
            case .statusGroup:
                let statusKey = def.key.replacingOccurrences(of: "notifications.activity.status_", with: "")
                Toggle("Enabled", isOn: Binding(
                    get: { controller.settings.statusPreference(for: statusKey).enabled },
                    set: { newVal in
                        var p = controller.settings.statusPreference(for: statusKey)
                        p.enabled = newVal
                        controller.settings.updateStatusPreference(statusKey, p)
                    }
                ))
                .labelsHidden()
            case .actionOnly:
                Text("Managed")
                    .font(.caption2)
                    .foregroundStyle(.tertiary)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .accessibilityIdentifier("portal.setting.\(def.key)")
    }

    private func icon(for pane: String) -> String {
        switch pane {
        case "General": return "gearshape.fill"
        case "Interface": return "macwindow"
        case "Themes": return "paintpalette.fill"
        case "Terminal": return "terminal.fill"
        case "Notifications": return "bell.badge.fill"
        case "Integrations": return "puzzlepiece.extension.fill"
        case "Server": return "server.rack"
        case "Remote Hosts": return "network"
        case "Developer": return "hammer.fill"
        default: return "slider.horizontal.3"
        }
    }

    private func badgeColor(for pane: String) -> Color {
        switch pane {
        case "General": return Color(red: 0.44, green: 0.48, blue: 0.56)
        case "Interface": return Color(red: 0.23, green: 0.51, blue: 0.96)
        case "Themes": return Color(red: 0.66, green: 0.33, blue: 0.97)
        case "Terminal": return Color(red: 0.14, green: 0.17, blue: 0.23)
        case "Notifications": return Color(red: 0.94, green: 0.27, blue: 0.27)
        case "Integrations": return Color(red: 0.06, green: 0.72, blue: 0.51)
        case "Server": return Color(red: 0.96, green: 0.62, blue: 0.04)
        case "Remote Hosts": return Color(red: 0.08, green: 0.60, blue: 0.85)
        case "Developer": return Color(red: 0.93, green: 0.38, blue: 0.17)
        default: return Color.accentColor
        }
    }
}

private struct SettingsWindowFrameAutosave: NSViewRepresentable {
    let name: String

    func makeNSView(context: Context) -> NSView {
        let view = NSView(frame: .zero)
        DispatchQueue.main.async {
            guard let window = view.window else { return }
            if window.frameAutosaveName != name {
                window.setFrameUsingName(name)
                window.setFrameAutosaveName(name)
            }
        }
        return view
    }

    func updateNSView(_ nsView: NSView, context: Context) {
        DispatchQueue.main.async {
            guard let window = nsView.window, window.frameAutosaveName != name else { return }
            window.setFrameUsingName(name)
            window.setFrameAutosaveName(name)
        }
    }
}
