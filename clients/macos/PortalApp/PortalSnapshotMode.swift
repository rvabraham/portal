import Actions
import AppKit
import ClientCore
import Features
import GhosttyRender
import Settings
import SplitEngine
import SwiftUI
import Sync

/// Renders Portal's real shipping SwiftUI views inside real NSWindow/NSHostingView
/// instances when invoked with `--snapshot-dir <path>` (used by macOS CI verification).
@MainActor
enum PortalSnapshotRunner {
    static func argumentOutputDir() -> String? {
        let args = CommandLine.arguments
        guard let idx = args.firstIndex(of: "--snapshot-dir"), idx + 1 < args.count else {
            return nil
        }
        return args[idx + 1]
    }

    static func runAndExit(outputDir: String) {
        NSApplication.shared.setActivationPolicy(.prohibited)

        let outURL = URL(fileURLWithPath: outputDir, isDirectory: true)
        try? FileManager.default.createDirectory(at: outURL, withIntermediateDirectories: true)

        let controller = makeSeededController()

        // 1. Dark theme: 3-pane rounded splits + Rex-style sidebar
        controller.store.appearanceScheme = "dark"
        controller.store.activeThemeID = "portal-obsidian"
        controller.store.sidebarVisible = true
        controller.store.activitySidebarMode = false
        controller.store.toolbarLayout = "left"
        controller.store.commandPaletteOpen = false
        controller.store.preferencesOpen = false
        renderView(
            MainWindowView(controller: controller)
                .environment(\.colorScheme, .dark)
                .preferredColorScheme(.dark),
            size: NSSize(width: 1280, height: 800),
            appearance: .darkAqua,
            to: outURL.appendingPathComponent("m8-live-window-dark-splits.png")
        )

        // 2. Dark theme: Command Palette modal over 238 actions
        controller.store.commandPaletteOpen = true
        controller.commandQuery = "split"
        renderView(
            MainWindowView(controller: controller)
                .environment(\.colorScheme, .dark)
                .preferredColorScheme(.dark),
            size: NSSize(width: 1280, height: 800),
            appearance: .darkAqua,
            to: outURL.appendingPathComponent("m8-live-window-command-palette.png")
        )
        controller.store.commandPaletteOpen = false
        controller.commandQuery = ""

        // 3. Light theme: Preferences window open on Themes pane (41 built-in themes)
        controller.store.appearanceScheme = "light"
        controller.store.activeThemeID = "portal-daylight"
        controller.store.preferencesOpen = true
        renderView(
            PreferencesView(controller: controller, initialPane: "Themes")
                .environment(\.colorScheme, .light)
                .preferredColorScheme(.light),
            size: NSSize(width: 1020, height: 680),
            appearance: .aqua,
            to: outURL.appendingPathComponent("m8-live-window-light-preferences.png")
        )

        // 4. Light theme: Activity View sidebar + rounded split cards
        controller.store.preferencesOpen = false
        controller.store.activitySidebarMode = true
        renderView(
            MainWindowView(controller: controller)
                .environment(\.colorScheme, .light)
                .preferredColorScheme(.light),
            size: NSSize(width: 1280, height: 800),
            appearance: .aqua,
            to: outURL.appendingPathComponent("m8-live-window-light-activity.png")
        )

        let summary: [String: Any] = [
            "client_actions": ActionCatalog.all.count,
            "block_actions": BlockActionCatalog.all.count,
            "settings_count": SettingsCatalog.all.count,
            "themes_count": ThemeLibrary.shared.builtInThemes.count,
            "output_dir": outURL.path,
            "files": [
                "m8-live-window-dark-splits.png",
                "m8-live-window-command-palette.png",
                "m8-live-window-light-preferences.png",
                "m8-live-window-light-activity.png",
            ],
        ]
        if let json = try? JSONSerialization.data(withJSONObject: summary, options: [.prettyPrinted, .sortedKeys]),
           let text = String(data: json, encoding: .utf8) {
            print(text)
        }
        fflush(stdout)
        exit(0)
    }

    private static func terminalBlock(_ id: String, title: String) -> BlockState {
        BlockState(
            from: ViewBlock(
                block_id: id,
                label: title,
                creator_name: PortalProtocol.creatorTerminal,
                flavor: PortalProtocol.flavorTerminalShell
            ),
            existingTitle: title
        )
    }

    private static func singlePaneWindow(id: String, paneID: String, title: String) -> WindowState {
        WindowState(
            id: id,
            label: title,
            splitTree: SplitTreeState(root: .leaf(paneID: paneID), focusedPaneID: paneID),
            blocks: [paneID: terminalBlock(paneID, title: title)]
        )
    }

    private static func makeSeededController() -> AppController {
        let controller = AppController()
        let store = controller.store

        // Replace default placeholder host so the snapshot displays only active workspaces.
        _ = store.removeHost(idOrName: "local")
        store.upsertHost(HostState(id: "studio", name: "Studio", endpointDescription: "Local Unix Socket", isLocal: true, status: .connected))
        store.upsertHost(HostState(id: "staging", name: "staging-1", endpointDescription: "deploy@staging-1:22", isLocal: false, status: .connected))
        store.upsertHost(HostState(id: "macbook", name: "MacBook Air", endpointDescription: "tailscale://macbook-air", isLocal: false, status: .connected))

        // Build storefront session with 3 rounded split panes (Claude Code | Vite / Vercel)
        var tree = SplitTreeState(root: .leaf(paneID: "pane-claude"), focusedPaneID: "pane-claude")
        tree.split(anchorID: "pane-claude", newPaneID: "pane-vite", splitID: "sp-1", direction: .horizontal, side: .after, ratio: 0.56)
        tree.split(anchorID: "pane-vite", newPaneID: "pane-vercel", splitID: "sp-2", direction: .vertical, side: .after, ratio: 0.54)
        tree.focusedPaneID = "pane-claude"

        let mainWin = WindowState(
            id: "win-storefront-1",
            label: "Claude Code ~/code/storefront",
            splitTree: tree,
            blocks: [
                "pane-claude": terminalBlock("pane-claude", title: "Claude Code ~/code/storefront"),
                "pane-vite": terminalBlock("pane-vite", title: "Vite ~/code/storefront"),
                "pane-vercel": terminalBlock("pane-vercel", title: "Vercel ~/code/storefront"),
            ]
        )
        let gitWin = singlePaneWindow(id: "win-storefront-2", paneID: "pane-git", title: "Git Changes ~/code/storefront")
        let nvimWin = singlePaneWindow(id: "win-storefront-3", paneID: "pane-nvim", title: "Neovim ~/code/storefront")

        store.sessions["storefront"] = SessionState(id: "storefront", hostID: "studio", label: "storefront", activeWindowID: "win-storefront-1", windows: [mainWin, gitWin, nvimWin])
        store.sessions["design-system"] = SessionState(
            id: "design-system", hostID: "studio", label: "design-system", activeWindowID: "win-ds-1",
            windows: [singlePaneWindow(id: "win-ds-1", paneID: "pane-ds", title: "Turborepo ~/code/design-system")]
        )
        store.sessions["api"] = SessionState(
            id: "api", hostID: "staging", label: "api", activeWindowID: "win-api-1",
            windows: [singlePaneWindow(id: "win-api-1", paneID: "pane-api", title: "Docker ~/api")]
        )
        store.sessions["deploys"] = SessionState(
            id: "deploys", hostID: "staging", label: "deploys", activeWindowID: "win-dep-1",
            windows: [singlePaneWindow(id: "win-dep-1", paneID: "pane-dep", title: "K9s ~/infra")]
        )
        store.sessions["marketing-site"] = SessionState(
            id: "marketing-site", hostID: "macbook", label: "marketing-site", activeWindowID: "win-mkt-1",
            windows: [singlePaneWindow(id: "win-mkt-1", paneID: "pane-mkt", title: "Bun ~/code/marketing")]
        )

        store.activeHostID = "studio"
        store.activeSessionID = "storefront"

        controller.previewLinesByBlock["pane-claude"] = [
            "╭──────────────────────────────────────────────────────╮",
            "│ ✻ Welcome to Claude Code · Portal Pure Swift 6       │",
            "│   cwd: ~/code/storefront                             │",
            "╰──────────────────────────────────────────────────────╯",
            "",
            "> Wire all 238 client actions and 150 live settings",
            "  into Portal.app with 1:1 Rex visual parity.",
            "",
            "● ActionCatalog audit",
            "  └ Verified 238 client + 30 block actions (268 / 268)",
            "",
            "● Update(PortalApp/Views/MainWindowView.swift)",
            "  + Rounded 12pt pane cards with active accent border",
            "  + Dual dark/light appearance (obsidian / daylight)",
            "  + Activity Eye sidebar with live status capsules",
            "  + Accessibility IDs across interactive controls",
            "",
            "● Bash(swift test -v)",
            "  └ ✓ PortalM6Tests: 268/268 actions · 0 warnings",
            "  └ ✓ DefaultKeymap: 133/133 bindings resolved",
            "",
            "✻ Verified on macOS 15 arm64 runner",
            "",
            "❯ ▌",
        ]
        controller.previewLinesByBlock["pane-vite"] = [
            "❯ ~/code/storefront feat/portal-parity > pnpm dev",
            "",
            "  VITE v7.1.4  ready in 312 ms",
            "",
            "  ➜  Local:   http://localhost:5173/",
            "  ➜  Network: http://10.0.1.24:5173/",
            "",
            "10:38:52 [vite] hmr update /src/App.tsx",
            "10:39:20 [vite] hmr update /src/components/Sidebar.tsx",
            "10:40:03 [vite] hmr update /src/styles/portal.css",
            "10:41:47 [vite] hmr update /src/hooks/usePortalSync.ts",
        ]
        controller.previewLinesByBlock["pane-vercel"] = [
            "❯ ~/code/storefront feat/portal-parity > vc deploy",
            "Vercel CLI 48.2.0",
            "",
            "Building",
            "  ✓ Installed dependencies (4s)",
            "  ✓ Compiled 214 modules (11s)",
            "  ✓ Generated 38 routes (3s)",
            "  ✓ Uploaded build output (2s)",
            "",
            "✓ Preview ready [24s]",
            "❯ ~/code/storefront feat/portal-parity > ▌",
        ]

        // Seed realistic Activity Capsules
        _ = store.activity.upsert(ProgramActivityReport(
            blockID: "pane-claude", sessionID: "storefront", windowID: "win-storefront-1",
            programName: "Claude Code", state: .working, message: "Wiring 268 actions & live settings"
        ))
        _ = store.activity.upsert(ProgramActivityReport(
            blockID: "pane-git", sessionID: "storefront", windowID: "win-storefront-2",
            programName: "Allow pnpm db:migrate?", state: .blocked, blockedKind: .permission, message: "Waiting for approval"
        ))
        _ = store.activity.upsert(ProgramActivityReport(
            blockID: "pane-api", sessionID: "api", windowID: "win-api-1",
            programName: "Docker", state: .working, message: "Healthy · 4 containers up"
        ))
        _ = store.activity.upsert(ProgramActivityReport(
            blockID: "pane-dep", sessionID: "deploys", windowID: "win-dep-1",
            programName: "K9s", state: .done, message: "Rollout complete"
        ))
        // Keep the initial hero captures clear of transient toast overlays.
        _ = store.activity.dismissTopNotice()

        return controller
    }

    private static func renderView<V: View>(
        _ view: V,
        size: NSSize,
        appearance: NSAppearance.Name,
        to url: URL
    ) {
        let window = NSWindow(
            contentRect: NSRect(origin: .zero, size: size),
            styleMask: [.borderless, .fullSizeContentView],
            backing: .buffered,
            defer: false
        )
        window.appearance = NSAppearance(named: appearance)
        window.isOpaque = true

        let hosting = NSHostingView(rootView: view.frame(width: size.width, height: size.height))
        hosting.frame = NSRect(origin: .zero, size: size)
        hosting.appearance = NSAppearance(named: appearance)
        window.contentView = hosting
        window.layoutIfNeeded()
        hosting.layoutSubtreeIfNeeded()
        RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.15))
        hosting.displayIfNeeded()

        guard let rep = hosting.bitmapImageRepForCachingDisplay(in: hosting.bounds) else {
            fputs("ERROR: Failed to allocate bitmap rep for \(url.lastPathComponent)\n", stderr)
            return
        }
        hosting.cacheDisplay(in: hosting.bounds, to: rep)
        guard let png = rep.representation(using: .png, properties: [:]) else {
            fputs("ERROR: Failed to encode PNG for \(url.lastPathComponent)\n", stderr)
            return
        }
        try? png.write(to: url)
        print("Wrote \(url.lastPathComponent) (\(rep.pixelsWide)x\(rep.pixelsHigh), \(png.count) bytes)")
    }
}
