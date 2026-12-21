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

    var body: some View {
        NavigationSplitView {
            List(SettingsCatalog.panes, id: \.self, selection: $selectedPane) { pane in
                Label(pane, systemImage: icon(for: pane))
                    .tag(pane)
            }
            .listStyle(.sidebar)
            .navigationSplitViewColumnWidth(min: 180, ideal: 200, max: 240)
        } detail: {
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    Text(selectedPane)
                        .font(.title2.weight(.semibold))
                    Spacer()
                    TextField("Search 150 settings…", text: $searchQuery)
                        .textFieldStyle(.roundedBorder)
                        .frame(width: 240)
                }
                .padding(.horizontal, 20)
                .padding(.vertical, 12)

                Divider()

                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 20) {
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
                            ForEach(results) { def in
                                settingRow(def)
                            }
                        } else {
                            ForEach(controller.settings.sections(in: selectedPane), id: \.name) { sec in
                                VStack(alignment: .leading, spacing: 8) {
                                    Text(sec.name)
                                        .font(.headline)
                                    VStack(spacing: 0) {
                                        ForEach(sec.items) { def in
                                            settingRow(def)
                                            if def.id != sec.items.last?.id {
                                                Divider().padding(.leading, 12)
                                            }
                                        }
                                    }
                                    .padding(.vertical, 4)
                                    .background(Color(nsColor: .controlBackgroundColor))
                                    .clipShape(RoundedRectangle(cornerRadius: 8))
                                }
                            }
                        }
                    }
                    .padding(20)
                }
            }
        }
        .frame(minWidth: 760, minHeight: 520)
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
                        .background(isSelected ? Color.accentColor.opacity(0.16) : Color(nsColor: .controlBackgroundColor))
                        .overlay(RoundedRectangle(cornerRadius: 6).stroke(isSelected ? Color.accentColor : Color.secondary.opacity(0.2), lineWidth: 1))
                        .clipShape(RoundedRectangle(cornerRadius: 6))
                    }
                    .buttonStyle(.plain)
                }
            }
        }
    }

    private var sparkleCard: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Software Updates (Sparkle Feed)").font(.headline)
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Feed URL: \(controller.store.updateConfig.activeFeedURL)")
                        .font(.system(.caption, design: .monospaced))
                    Text("Channel: \(controller.store.updateConfig.channel.rawValue) · Automation: \(controller.store.updateConfig.automation.rawValue) · Signed feeds required")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button("Check Now") {
                    _ = controller.dispatcher.dispatch("client.update.check", source: .menu)
                }
            }
            .padding(12)
            .background(Color(nsColor: .controlBackgroundColor))
            .clipShape(RoundedRectangle(cornerRadius: 8))
        }
    }

    private var migrateCard: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("Migrate Existing Terminal Config").font(.headline)
            HStack {
                Text("Import keybindings from tmux, iTerm2, Ghostty, WezTerm, or Kitty into init.lua while enforcing the macOS reserved-key blacklist.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Spacer()
                Button("Preview Migration…") {
                    migrateOutput = controller.previewConfigMigration()
                    showMigrateSheet = true
                }
            }
            .padding(12)
            .background(Color(nsColor: .controlBackgroundColor))
            .clipShape(RoundedRectangle(cornerRadius: 8))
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
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
    }

    private func icon(for pane: String) -> String {
        switch pane {
        case "General": return "gearshape"
        case "Interface": return "macwindow"
        case "Themes": return "paintpalette"
        case "Terminal": return "terminal"
        case "Notifications": return "bell.badge"
        case "Integrations": return "puzzlepiece.extension"
        case "Server": return "server.rack"
        case "Remote Hosts": return "network"
        case "Developer": return "hammer"
        default: return "slider.horizontal.3"
        }
    }
}
