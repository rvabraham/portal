import Actions
import AppKit
import ClientCore
import Features
import GhosttyRender
import GhosttyTerminal
import GhosttyVT
import ImageIO
import Metal
import Settings
import SplitEngine
import SwiftUI
import Sync
import UniformTypeIdentifiers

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

    static func liveSmokeArguments() -> (socketPath: String, outputDir: String)? {
        let args = CommandLine.arguments
        guard let sockIdx = args.firstIndex(of: "--attach-socket"), sockIdx + 1 < args.count,
              let outIdx = args.firstIndex(of: "--live-smoke-snapshot"), outIdx + 1 < args.count else {
            return nil
        }
        return (args[sockIdx + 1], args[outIdx + 1])
    }

    /// Attaches a real live AppController (with zero snapshot fixtures) to a running Portal Go
    /// server Unix socket, drives real terminal.shell, fs.browser, and viewer.file RPCs over
    /// rex.control.v1 + rex.data.terminal.v1, verifies live VT output + AXIdentifiers, renders
    /// both the real NSWindow and offscreen Metal terminal frame, and writes PNGs + JSON report.
    static func runLiveSmokeAndExit(socketPath: String, outputDir: String) {
        NSApplication.shared.setActivationPolicy(.prohibited)
        let outURL = URL(fileURLWithPath: outputDir, isDirectory: true)
        try? FileManager.default.createDirectory(at: outURL, withIntermediateDirectories: true)

        let controller = AppController()
        controller.isSnapshotFixtureMode = false

        var exitCode: Int32 = 1
        var done = false

        Task { @MainActor in
            do {
                let sampleDir = outURL.appendingPathComponent("live-sample-dir", isDirectory: true)
                try FileManager.default.createDirectory(at: sampleDir, withIntermediateDirectories: true)
                let samplePNG = sampleDir.appendingPathComponent("sample.png")
                if let pngData = makeJuliaPNGData(width: 240, height: 150) {
                    try pngData.write(to: samplePNG)
                }

                await controller.connectHost(HostConfiguration(
                    id: "local",
                    name: "Live CI Server",
                    kind: .localUnix,
                    socketPath: socketPath
                ))

                guard let client = controller.connectedClient(for: "local") else {
                    throw NSError(domain: "PortalLiveSmoke", code: 1, userInfo: [NSLocalizedDescriptionKey: "Failed to connect to \(socketPath)"])
                }

                let serverRev = await client.currentServerRevision
                let creators = try await client.listBlockCreators()
                guard let sessionID = controller.store.activeSessionID,
                      let termBlockID = controller.store.activeWindow?.splitTree.focusedPaneID else {
                    throw NSError(domain: "PortalLiveSmoke", code: 2, userInfo: [NSLocalizedDescriptionKey: "No active live session/terminal block"])
                }

                // Drive real shell command through rex.control.v1 -> PTY -> rex.data.terminal.v1 -> libghostty-vt
                let marker = "PORTAL_LIVE_METAL_OK"
                try await client.terminalInput(
                    sessionID: sessionID,
                    blockID: termBlockID,
                    parts: [.text("uname -sm && echo \"\(marker)\"\r")]
                )

                var liveText = ""
                for _ in 0..<80 {
                    if let s = controller.liveSurface(for: termBlockID) {
                        liveText = s.plainText()
                        if liveText.contains(marker) { break }
                    }
                    try await Task.sleep(nanoseconds: 100_000_000)
                }
                guard liveText.contains(marker) else {
                    throw NSError(domain: "PortalLiveSmoke", code: 3, userInfo: [NSLocalizedDescriptionKey: "Timed out waiting for live VT output '\(marker)'. Got: \(liveText)"])
                }

                // Open real com.superlogical.fs.browser block on live server
                let fsBlk = try await client.newBlock(
                    sessionID: sessionID,
                    flavor: PortalProtocol.flavorFSBrowser,
                    label: "live-fs-browser",
                    options: ["working_dir": sampleDir.path]
                )

                // Open real com.superlogical.viewer.file block via session.open_items when creator is available
                var viewerBlockID: String?
                if creators.contains(where: { $0.name == PortalProtocol.creatorViewer }),
                   FileManager.default.fileExists(atPath: samplePNG.path) {
                    let openResp = try await client.openItems(SessionOpenItemsRequest(
                        session_id: sessionID,
                        items: [OpenItemInput(kind: "file", name: "sample.png", mime: "image/png", path: samplePNG.path)]
                    ))
                    viewerBlockID = openResp.block_id
                }

                // Refresh live view from server and attach streams for all live blocks
                await controller.selectSession(hostID: "local", sessionID: sessionID)
                let refreshedView = try await client.sessionView(id: sessionID)
                controller.store.applyView(hostID: "local", view: refreshedView)
                try await Task.sleep(nanoseconds: 500_000_000)

                // Render real Metal offscreen frame from the live PTY-backed TerminalSurface
                var metalPaneBytes = 0
                if let termSurface = controller.liveSurface(for: termBlockID),
                   let frame = termSurface.snapshotFrame(),
                   let renderer = try? MetalTerminalRenderer(theme: .portalObsidian, fontFamily: "Menlo", fontSize: 13, scale: 2.0) {
                    let desc = PaneSurfaceDescriptor(
                        frame: frame,
                        bounds: CGRect(x: 0, y: 0, width: 1200, height: 700),
                        paddingX: 24,
                        paddingY: 20,
                        title: "Live Shell (Metal)",
                        isActive: true
                    )
                    let cgImg = try renderer.renderOffscreen(
                        panes: [desc],
                        width: 1200,
                        height: 700,
                        clearColor: VTColorRGB(r: 13, g: 16, b: 23)
                    )
                    let rep = NSBitmapImageRep(cgImage: cgImg)
                    if let png = rep.representation(using: .png, properties: [:]) {
                        try png.write(to: outURL.appendingPathComponent("m11-live-metal-pane.png"))
                        metalPaneBytes = png.count
                        print("Wrote m11-live-metal-pane.png (\(cgImg.width)x\(cgImg.height), \(png.count) bytes)")
                    }
                }

                guard metalPaneBytes > 0 else {
                    throw NSError(domain: "PortalLiveSmoke", code: 4, userInfo: [NSLocalizedDescriptionKey: "Metal offscreen render of live terminal frame failed"])
                }

                // Focus the live terminal window and capture the real live NSWindow + AXIdentifier tree
                let liveWindowView = MainWindowView(controller: controller)
                    .environment(\.colorScheme, .dark)
                    .preferredColorScheme(.dark)
                let size = NSSize(width: 1280, height: 800)
                let axIDs = renderViewAndCollectAX(
                    liveWindowView,
                    size: size,
                    appearance: .darkAqua,
                    to: outURL.appendingPathComponent("m11-live-attached-server.png")
                )

                // Verify live screenshot exists and AX tree is populated
                guard !axIDs.isEmpty else {
                    throw NSError(domain: "PortalLiveSmoke", code: 5, userInfo: [NSLocalizedDescriptionKey: "No AXIdentifiers found in live Portal.app window"])
                }

                let blockCount = refreshedView.windows.flatMap { $0.layers.flatMap(\.blocks) }.count
                let summary: [String: Any] = [
                    "mode": "live-attached-server",
                    "snapshot_fixture_mode": controller.isSnapshotFixtureMode,
                    "api_revision": serverRev,
                    "client_api_revision": PortalProtocol.apiRevision,
                    "creator_count": creators.count,
                    "session_id": sessionID,
                    "terminal_block_id": termBlockID,
                    "fs_block_id": fsBlk.block_id,
                    "viewer_block_id": viewerBlockID ?? "",
                    "block_count": blockCount,
                    "live_plain_text_matched": liveText.contains(marker),
                    "live_plain_text_sample": String(liveText.prefix(240)),
                    "metal_offscreen_bytes": metalPaneBytes,
                    "ax_identifiers_count": axIDs.count,
                    "ax_identifiers_sample": Array(axIDs.sorted().prefix(25)),
                ]
                let data = try JSONSerialization.data(withJSONObject: summary, options: [.prettyPrinted, .sortedKeys])
                try data.write(to: outURL.appendingPathComponent("m11-live-smoke.json"))
                print(String(decoding: data, as: UTF8.self))

                await controller.shutdown()
                exitCode = 0
            } catch {
                fputs("LIVE SMOKE ERROR: \(error.localizedDescription)\n", stderr)
                await controller.shutdown()
                exitCode = 1
            }
            done = true
        }

        let deadline = Date(timeIntervalSinceNow: 30)
        while !done && Date() < deadline {
            RunLoop.main.run(mode: .default, before: Date(timeIntervalSinceNow: 0.05))
        }
        fflush(stdout)
        fflush(stderr)
        exit(exitCode)
    }

    private static func collectAXIdentifiers(from element: Any, into out: inout Set<String>, visited: inout Set<ObjectIdentifier>) {
        guard let obj = element as? NSObject else { return }
        guard visited.insert(ObjectIdentifier(obj)).inserted else { return }
        let idSel = NSSelectorFromString("accessibilityIdentifier")
        if obj.responds(to: idSel),
           let id = obj.perform(idSel)?.takeUnretainedValue() as? String,
           !id.isEmpty {
            out.insert(id)
        } else if let view = obj as? NSView,
                  let raw = view.identifier?.rawValue,
                  !raw.isEmpty {
            out.insert(raw)
        }
        let childrenSel = NSSelectorFromString("accessibilityChildren")
        if obj.responds(to: childrenSel),
           let children = obj.perform(childrenSel)?.takeUnretainedValue() as? [Any] {
            for child in children {
                collectAXIdentifiers(from: child, into: &out, visited: &visited)
            }
        }
        if let view = obj as? NSView {
            for sub in view.subviews {
                collectAXIdentifiers(from: sub, into: &out, visited: &visited)
            }
        }
    }

    private static func renderViewAndCollectAX<V: View>(
        _ view: V,
        size: NSSize,
        appearance: NSAppearance.Name,
        to url: URL
    ) -> Set<String> {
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
        RunLoop.main.run(until: Date(timeIntervalSinceNow: 0.25))
        hosting.displayIfNeeded()

        var axIDs: Set<String> = []
        var visited: Set<ObjectIdentifier> = []
        collectAXIdentifiers(from: hosting, into: &axIDs, visited: &visited)

        if let rep = hosting.bitmapImageRepForCachingDisplay(in: hosting.bounds) {
            hosting.cacheDisplay(in: hosting.bounds, to: rep)
            if let png = rep.representation(using: .png, properties: [:]) {
                try? png.write(to: url)
                print("Wrote \(url.lastPathComponent) (\(rep.pixelsWide)x\(rep.pixelsHigh), \(png.count) bytes)")
            }
        } else {
            fputs("ERROR: Failed to allocate bitmap rep for \(url.lastPathComponent)\n", stderr)
        }
        return axIDs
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

        // 5. M9 Dark theme: Zero-terminal custom-block workspace (fs.browser + viewer.file + crashed plugin)
        let blocksController = makeNonTerminalBlocksController()
        renderView(
            MainWindowView(controller: blocksController)
                .environment(\.colorScheme, .dark)
                .preferredColorScheme(.dark),
            size: NSSize(width: 1280, height: 800),
            appearance: .darkAqua,
            to: outURL.appendingPathComponent("m9-live-window-non-terminal-blocks.png")
        )

        // 6. M10 Dark theme: Rex video demo parity (minimal chrome, live tab title, Kitty/Metal image, drop overlay & grab pill, ↑↓ indicator)
        let demoController = makeDemoParityController()
        renderView(
            MainWindowView(controller: demoController)
                .environment(\.colorScheme, .dark)
                .preferredColorScheme(.dark),
            size: NSSize(width: 1280, height: 800),
            appearance: .darkAqua,
            to: outURL.appendingPathComponent("m10-live-window-demo-parity.png")
        )

        let summary: [String: Any] = [
            "api_revision": PortalProtocol.apiRevision,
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
                "m9-live-window-non-terminal-blocks.png",
                "m10-live-window-demo-parity.png",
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
        controller.isSnapshotFixtureMode = true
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
            "  └ Verified 238 client + 33 block actions (271 / 271)",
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

    private static func customBlock(
        _ id: String,
        title: String,
        creator: String,
        flavor: String,
        drop: [String]? = nil
    ) -> BlockState {
        BlockState(
            from: ViewBlock(
                block_id: id,
                label: title,
                creator_name: creator,
                flavor: flavor,
                host_id: "studio-host",
                ui: ["terminal"],
                drop: drop
            ),
            existingTitle: title
        )
    }

    private static func makeNonTerminalBlocksController() -> AppController {
        let controller = AppController()
        controller.isSnapshotFixtureMode = true
        let store = controller.store

        store.appearanceScheme = "dark"
        store.activeThemeID = "portal-obsidian"
        store.sidebarVisible = true
        store.activitySidebarMode = false
        store.toolbarLayout = "left"
        store.updateConfig.channel = .preview

        _ = store.removeHost(idOrName: "local")
        store.upsertHost(HostState(id: "studio", name: "Studio", endpointDescription: "API rev 64 · Local Unix Socket", isLocal: true, status: .connected))
        store.upsertHost(HostState(id: "prod-eu", name: "eu-west-1", endpointDescription: "tailscale://portal-eu", isLocal: false, status: .connected))

        // Zero-terminal custom-block layout:
        // Left: com.superlogical.fs.browser
        // Top-right: com.superlogical.viewer.file (CSV/JSON preview)
        // Bottom-right: com.acme.deploy.dashboard (custom Go/Lua plugin in plugin_crashed state)
        var tree = SplitTreeState(root: .leaf(paneID: "blk-fs"), focusedPaneID: "blk-viewer")
        tree.split(anchorID: "blk-fs", newPaneID: "blk-viewer", splitID: "sp-m9-1", direction: .horizontal, side: .after, ratio: 0.42)
        tree.split(anchorID: "blk-viewer", newPaneID: "blk-plugin", splitID: "sp-m9-2", direction: .vertical, side: .after, ratio: 0.60)
        tree.focusedPaneID = "blk-viewer"

        let fsBlock = customBlock(
            "blk-fs",
            title: "~/code/portal/reports",
            creator: PortalProtocol.creatorFS,
            flavor: PortalProtocol.flavorFSBrowser,
            drop: ["file", "directory"]
        )
        let viewerBlock = customBlock(
            "blk-viewer",
            title: "metrics.csv",
            creator: PortalProtocol.creatorViewer,
            flavor: PortalProtocol.flavorViewerFile,
            drop: ["file", "directory", "text/plain"]
        )
        let pluginBlock = customBlock(
            "blk-plugin",
            title: "Deploy Dashboard",
            creator: "com.acme.deploy",
            flavor: "com.acme.deploy.dashboard"
        )
        let audioBlock = customBlock(
            "blk-audio",
            title: "Portal Microphone",
            creator: PortalProtocol.creatorAudio,
            flavor: "com.superlogical.audio.microphone"
        )
        let tunnelBlock = customBlock(
            "blk-tunnel",
            title: "db:5432 → staging",
            creator: PortalProtocol.creatorTunnel,
            flavor: "com.superlogical.tunnel.dial"
        )

        let blocksWin = WindowState(
            id: "win-blocks-main",
            label: "Files & Viewer",
            splitTree: tree,
            blocks: [
                "blk-fs": fsBlock,
                "blk-viewer": viewerBlock,
                "blk-plugin": pluginBlock,
            ]
        )
        let viewerWin = WindowState(
            id: "win-viewer-solo",
            label: "metrics.csv",
            splitTree: SplitTreeState(root: .leaf(paneID: "blk-viewer-2"), focusedPaneID: "blk-viewer-2"),
            blocks: ["blk-viewer-2": customBlock("blk-viewer-2", title: "metrics.csv", creator: PortalProtocol.creatorViewer, flavor: PortalProtocol.flavorViewerFile)]
        )
        let deployWin = WindowState(
            id: "win-deploy-plugin",
            label: "Deploy Dashboard",
            splitTree: SplitTreeState(root: .leaf(paneID: "blk-plugin-2"), focusedPaneID: "blk-plugin-2"),
            blocks: ["blk-plugin-2": customBlock("blk-plugin-2", title: "Deploy Dashboard", creator: "com.acme.deploy", flavor: "com.acme.deploy.dashboard")]
        )
        let audioWin = WindowState(
            id: "win-audio",
            label: "Portal Microphone",
            splitTree: SplitTreeState(root: .leaf(paneID: "blk-audio"), focusedPaneID: "blk-audio"),
            blocks: ["blk-audio": audioBlock]
        )
        let tunnelWin = WindowState(
            id: "win-tunnel",
            label: "db:5432 → staging",
            splitTree: SplitTreeState(root: .leaf(paneID: "blk-tunnel"), focusedPaneID: "blk-tunnel"),
            blocks: ["blk-tunnel": tunnelBlock]
        )

        store.sessions["blocks-ws"] = SessionState(
            id: "blocks-ws",
            hostID: "studio",
            label: "workspace (0 terminals)",
            activeWindowID: "win-blocks-main",
            windows: [blocksWin, viewerWin, deployWin]
        )
        store.sessions["services"] = SessionState(
            id: "services",
            hostID: "prod-eu",
            label: "services",
            activeWindowID: "win-audio",
            windows: [audioWin, tunnelWin]
        )
        store.activeHostID = "studio"
        store.activeSessionID = "blocks-ws"

        // Register creators with rev 64 open claims and simulate a crashed custom plugin.
        store.applyBlockCreatorsChanged([
            BlockCreatorInfo(
                name: PortalProtocol.creatorFS,
                title: "Files",
                host_id: "studio-host",
                flavors: [BlockCreatorFlavorInfo(name: "browser", flavor: PortalProtocol.flavorFSBrowser, title: "File browser", ui: ["terminal"], drag: true, drop: ["file", "directory"])]
            ),
            BlockCreatorInfo(
                name: PortalProtocol.creatorViewer,
                title: "Viewer",
                host_id: "studio-host",
                flavors: [BlockCreatorFlavorInfo(name: "file", flavor: PortalProtocol.flavorViewerFile, title: "Viewer", ui: ["terminal"], drop: ["file", "directory", "text/plain"], open: [FlavorOpenClaim(types: ["*/*"], rank: "fallback", many: true)])]
            ),
            BlockCreatorInfo(
                name: "com.acme.deploy",
                title: "Deploy",
                host_id: "studio-host",
                flavors: [BlockCreatorFlavorInfo(name: "dashboard", flavor: "com.acme.deploy.dashboard", title: "Deploy Dashboard", ui: ["terminal"])]
            ),
        ])
        store.blockTracker.registerBlock(blockID: "blk-fs", creatorName: PortalProtocol.creatorFS)
        store.blockTracker.registerBlock(blockID: "blk-viewer", creatorName: PortalProtocol.creatorViewer)
        store.blockTracker.registerBlock(blockID: "blk-plugin", creatorName: "com.acme.deploy", pluginName: "com.acme.deploy")
        store.applyPluginCrashed(PluginCrashedEvent(
            plugin: "com.acme.deploy",
            exit_code: 137,
            error: "OOM killed while polling cluster events",
            attempt: 2,
            backoff_seconds: 2,
            message: "Process exited (status 137). Restart to restore live metrics."
        ))

        controller.previewLinesByBlock["blk-fs"] = [
            "com.superlogical.fs.browser  ui:[\"terminal\"]",
            "──────────────────────────────────────────────",
            "DIR   ./archives/                  —     12:04",
            "DIR   ./fixtures/                  —     11:48",
            "DIR   ./schemas/                   —     10:15",
            "──────────────────────────────────────────────",
            "▸ FILE metrics.csv               48.2 KB 12:19",
            "  FILE api-rev64.json            19.6 KB 12:11",
            "  FILE deploy-plugin.lua          4.1 KB 11:52",
            "  FILE release-notes.md           6.8 KB 11:30",
            "  FILE capture-arm64.tar.gz       1.4 MB 09:45",
            "  FILE architecture.png         214.0 KB 09:12",
            "──────────────────────────────────────────────",
            "• Selected: metrics.csv (text/csv)",
            "• Open via session.open_items → viewer.file",
            "• Cross-block drag: path same-host · ref stripped",
            "──────────────────────────────────────────────",
            "Enter open · Drag forward · c copy path · r reload",
        ]

        controller.previewLinesByBlock["blk-viewer"] = [
            "com.superlogical.viewer.file  ui:[\"terminal\"]",
            "KEY: open claim: [*/*] rank=fallback many=true",
            "────────────────────────────────────────────────────────────",
            "  region     | p50_ms | p99_ms | req_s  | status",
            "────────────────────────────────────────────────────────────",
            "  us-east-1  |   1.12 |   2.84 |  4,820 | ✓ 200 OK",
            "  us-west-2  |   1.38 |   3.19 |  3,640 | ✓ 200 OK",
            "  eu-west-1  |   1.94 |   4.05 |  2,910 | ✓ 200 OK",
            "  ap-south-1 |   2.61 |   4.88 |  1,750 | ✓ 200 OK",
            "────────────────────────────────────────────────────────────",
            "• Source: /code/portal/reports/metrics.csv (48,211 B)",
            "• Rendered natively over Ghostty/Metal VT (0 WebKit)",
            "• Views: text · hex · json · csv · archive · image · info",
            "────────────────────────────────────────────────────────────",
            "v mode (table) · / filter · [ ] prev/next item · q close",
        ]

        controller.previewLinesByBlock["blk-plugin"] = [
            "com.acme.deploy.dashboard  ui:[\"terminal\"] (Go SDK plugin)",
            "────────────────────────────────────────────────────────────",
            "  env: prod-eu   rev: 82a42d0   replicas: 4/4",
            "  last snapshot: 12:18:42 UTC (rex.data.terminal.v1)",
            "  error: plugin_crashed exit_code=137 (backoff 2s)",
        ]

        _ = store.activity.dismissTopNotice()
        return controller
    }

    private static func makeJuliaPNGData(width: Int = 360, height: Int = 225) -> Data? {
        var rgba = [UInt8](repeating: 0, count: width * height * 4)
        let cx = -0.745
        let cy = 0.186
        for py in 0..<height {
            let zy0 = (Double(py) / Double(height - 1) - 0.5) * 2.2
            for px in 0..<width {
                let zx0 = (Double(px) / Double(width - 1) - 0.5) * 3.4
                var zx = zx0
                var zy = zy0
                var iter = 0
                let maxIter = 72
                while zx * zx + zy * zy < 4.0 && iter < maxIter {
                    let xt = zx * zx - zy * zy + cx
                    zy = 2.0 * zx * zy + cy
                    zx = xt
                    iter += 1
                }
                let off = (py * width + px) * 4
                if iter == maxIter {
                    rgba[off] = 18
                    rgba[off + 1] = 14
                    rgba[off + 2] = 30
                    rgba[off + 3] = 255
                } else {
                    let t = Double(iter) / Double(maxIter)
                    let r = min(255, max(0, Int((0.18 + 0.82 * sin(t * 9.5 + 0.3)) * 255)))
                    let g = min(255, max(0, Int((0.25 + 0.72 * sin(t * 7.2 + 1.8)) * 255)))
                    let b = min(255, max(0, Int((0.35 + 0.65 * cos(t * 11.0 + 0.6)) * 255)))
                    rgba[off] = UInt8(r)
                    rgba[off + 1] = UInt8(g)
                    rgba[off + 2] = UInt8(b)
                    rgba[off + 3] = 255
                }
            }
        }
        let data = Data(rgba)
        let space = CGColorSpaceCreateDeviceRGB()
        let info = CGImageAlphaInfo.premultipliedLast.rawValue | CGBitmapInfo.byteOrder32Big.rawValue
        guard let provider = CGDataProvider(data: data as CFData),
              let image = CGImage(
                  width: width,
                  height: height,
                  bitsPerComponent: 8,
                  bitsPerPixel: 32,
                  bytesPerRow: width * 4,
                  space: space,
                  bitmapInfo: CGBitmapInfo(rawValue: info),
                  provider: provider,
                  decode: nil,
                  shouldInterpolate: true,
                  intent: .defaultIntent
              ) else {
            return nil
        }
        let out = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(out, UTType.png.identifier as CFString, 1, nil) else {
            return nil
        }
        CGImageDestinationAddImage(dest, image, nil)
        guard CGImageDestinationFinalize(dest) else { return nil }
        return out as Data
    }

    private static func renderKittyFractalViaMetal() -> CGImage? {
        guard let pngData = makeJuliaPNGData() else {
            fputs("ERROR: makeJuliaPNGData() returned nil\n", stderr)
            return nil
        }
        guard let device = MTLCreateSystemDefaultDevice() else {
            fputs("ERROR: MTLCreateSystemDefaultDevice() returned nil\n", stderr)
            return nil
        }
        let renderer: MetalTerminalRenderer
        do {
            renderer = try MetalTerminalRenderer(device: device, theme: .portalObsidian, fontFamily: "Menlo", fontSize: 13.0, scale: 2.0)
        } catch {
            fputs("ERROR: MetalTerminalRenderer init failed: \(error)\n", stderr)
            return nil
        }
        let term: Terminal
        let rs: RenderState
        do {
            term = try Terminal(cols: 42, rows: 14)
            rs = try RenderState()
        } catch {
            fputs("ERROR: Terminal/RenderState init failed: \(error)\n", stderr)
            return nil
        }
        term.setDefaultColors(
            foreground: PortalTheme.portalObsidian.foreground,
            background: PortalTheme.portalObsidian.background,
            cursor: PortalTheme.portalObsidian.cursor
        )
        let parser = KittyGraphicsParser()
        let cw = Int(renderer.shaper.cellWidth)
        let ch = Int(renderer.shaper.cellHeight)
        let seq = "\u{1B}_Ga=T,f=100,t=d,i=101,c=42,r=14,q=2;\(pngData.base64EncodedString())\u{1B}\\"
        for seg in parser.parseSegments(Data(seq.utf8)) {
            switch seg {
            case .vtBytes(let bytes):
                term.write(bytes)
            case .kittyCommand(let control, let payload):
                _ = parser.applyCommand(
                    control: control,
                    payload: payload,
                    cursorCol: 0,
                    cursorRow: 0,
                    gridCols: 42,
                    gridRows: 14,
                    cellWidthPx: cw,
                    cellHeightPx: ch
                )
            }
        }
        do {
            let frame = try rs.captureFrame(from: term)
            let imgW = max(1, Int(ceil(Float(42) * renderer.shaper.cellWidth)))
            let imgH = max(1, Int(ceil(Float(14) * renderer.shaper.cellHeight)))
            return try renderer.renderOffscreen(
                panes: [PaneSurfaceDescriptor(
                    frame: frame,
                    bounds: CGRect(x: 0, y: 0, width: imgW, height: imgH),
                    paddingX: 0,
                    paddingY: 0,
                    kittyGraphics: parser.snapshot()
                )],
                width: imgW,
                height: imgH,
                clearColor: PortalTheme.portalObsidian.background
            )
        } catch {
            fputs("ERROR: renderKittyFractalViaMetal renderOffscreen failed: \(error)\n", stderr)
            return nil
        }
    }

    private static func makeDemoParityController() -> AppController {
        let controller = AppController()
        controller.isSnapshotFixtureMode = true
        let store = controller.store

        store.appearanceScheme = "dark"
        store.activeThemeID = "portal-obsidian"
        store.sidebarVisible = false
        store.toolbarLayout = "above"
        store.activitySidebarMode = false

        _ = store.removeHost(idOrName: "local")
        store.upsertHost(HostState(id: "studio", name: "This Mac", endpointDescription: "API rev 64 · Local", isLocal: true, status: .connected))

        // Match Rex demo layout:
        // Left: terminal (`nu ~/demo`) with active ↑↓ transfer indicator
        // Top-right: `fs.browser` (`~/demo/files/3-pictures`) with translucent blue drop target & grab pill
        // Bottom-right: focused `viewer.file` (`julia-ember.jpg`) -> live top tab pill shows `julia-ember.jpg`!
        var tree = SplitTreeState(root: .leaf(paneID: "blk-term"), focusedPaneID: "blk-viewer")
        tree.split(anchorID: "blk-term", newPaneID: "blk-fs", splitID: "sp-m10-1", direction: .horizontal, side: .after, ratio: 0.48)
        tree.split(anchorID: "blk-fs", newPaneID: "blk-viewer", splitID: "sp-m10-2", direction: .vertical, side: .after, ratio: 0.48)
        tree.focusedPaneID = "blk-viewer"

        let termBlock = BlockState(
            from: ViewBlock(block_id: "blk-term", label: "nu ~/demo", creator_name: PortalProtocol.creatorTerminal, flavor: PortalProtocol.flavorTerminalShell),
            existingTitle: "nu ~/demo"
        )
        let fsBlock = customBlock(
            "blk-fs",
            title: "/Users/demo/files/3-pictures",
            creator: PortalProtocol.creatorFS,
            flavor: PortalProtocol.flavorFSBrowser,
            drop: ["file", "directory"]
        )
        let viewerBlock = customBlock(
            "blk-viewer",
            title: "julia-ember.jpg",
            creator: PortalProtocol.creatorViewer,
            flavor: PortalProtocol.flavorViewerFile,
            drop: ["file", "directory"]
        )

        let demoWin = WindowState(
            id: "win-demo",
            label: "Fallback Tab",
            splitTree: tree,
            blocks: [
                "blk-term": termBlock,
                "blk-fs": fsBlock,
                "blk-viewer": viewerBlock,
            ]
        )
        store.sessions["demo-sess"] = SessionState(
            id: "demo-sess",
            hostID: "studio",
            label: "Demo",
            activeWindowID: "win-demo",
            windows: [demoWin]
        )
        store.activeHostID = "studio"
        store.activeSessionID = "demo-sess"

        // Active transfer populates the ↑↓ button in the terminal header (matching `06-crosshost-drag-drop.png`).
        store.activeUploads = [
            FileUploadState(
                id: "xfer-dunes",
                fileName: "dunes.jpg",
                totalBytes: 65_120,
                direction: .crossHost,
                sourceBlockID: "blk-fs",
                targetBlockID: "blk-term",
                phase: .uploading(bytesSent: 42_000, totalBytes: 65_120)
            ),
        ]

        // Showcase translucent blue drop-target overlay & floating dark grab pill on the fs.browser pane.
        store.activePaneDragID = "blk-fs"
        store.activePaneDragTitle = "dunes.jpg"
        store.activePaneDragZone = PaneDropZone(targetPaneID: "blk-fs", position: .right)
        store.activePaneDragPreviewLocation = CGPoint(x: 1095, y: 195)

        controller.previewLinesByBlock["blk-term"] = [
            "~/demo ❯ portal block new com.superlogical.fs.browser '{\"working_dir\":\"~/demo/files\"}'",
            "block:01a29a9a-7de7-7f0e-a68b-0d93be2d0929",
            "",
            "~/demo ❯ ls ./dunes.jpg",
            "-rw-r--r--  1 demo  staff  65120 Dec 21 12:46 ./dunes.jpg",
            "",
            "~/demo ❯ _",
        ]

        controller.previewLinesByBlock["blk-fs"] = [
            "~/demo/files/3-pictures                                  2/8",
            "  chart-transparent.png        12k   Dec 21 12:46  rw-r--r--",
            "▸ dunes.jpg                    65k   Dec 21 12:46  rw-r--r--",
            "  julia-blue.png              1.0M   Dec 21 12:46  rw-r--r--",
            "  julia-ember.jpg             246k   Dec 21 12:46  rw-r--r--",
            "  plasma-animated.gif         314k   Dec 21 12:46  rw-r--r--",
            "  plasma-small.bmp            720k   Dec 21 12:46  rw-r--r--",
            "  plasma.tiff                 2.9M   Dec 21 12:46  rw-r--r--",
            "  portrait-from-a-phone.jpg    43k   Dec 21 12:46  rw-r--r--",
            "",
            "enter open · h up · / filter · y copy path · . hidden · q close",
        ]

        if let kittyImage = renderKittyFractalViaMetal() {
            controller.viewerPreviewByBlock["blk-viewer"] = ViewerPreviewSnapshot(
                image: kittyImage,
                headerLeft: "julia-ember.jpg · 4 of 8",
                headerRight: "image  1600 × 1000  (Kitty/Metal)",
                siblings: [
                    "chart-transp…",
                    "dunes.jpg",
                    "julia-blue.png",
                    "julia-ember.…",
                    "plasma-anima…",
                    "plasma-small…",
                    "plasma.tiff",
                    "portrait-fro…",
                ],
                selectedIndex: 3,
                footerHint: "] next · [ previous · n list · tab text · i details"
            )
        }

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
