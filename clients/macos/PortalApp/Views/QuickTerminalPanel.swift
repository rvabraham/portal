import AppKit
import Carbon.HIToolbox
import ClientCore
import Features
import SwiftUI

/// Global slide-down NSPanel hosting Portal's Quick Terminal overlay, with Carbon global hotkey support.
@MainActor
public final class QuickTerminalPanelController {
    private var panel: NSPanel?
    private var hotKeyRef: EventHotKeyRef?
    private var eventHandlerRef: EventHandlerRef?
    private var onHotKeyPressed: (() -> Void)?
    private static let hotKeySignature: OSType = 0x5052_544C // "PRTL"
    private static let hotKeyIDValue: UInt32 = 1

    public init() {}

    public func registerGlobalHotKey(shortcut: String, onTrigger: @escaping () -> Void) {
        unregisterGlobalHotKey()
        guard let parsed = Self.parseCarbonShortcut(shortcut) else { return }
        onHotKeyPressed = onTrigger

        var eventType = EventTypeSpec(
            eventClass: OSType(kEventClassKeyboard),
            eventKind: UInt32(kEventHotKeyPressed)
        )
        let userData = Unmanaged.passUnretained(self).toOpaque()
        let installStatus = InstallEventHandler(
            GetApplicationEventTarget(),
            { _, _, refCon in
                guard let refCon else { return OSStatus(eventNotHandledErr) }
                return MainActor.assumeIsolated {
                    let controller = Unmanaged<QuickTerminalPanelController>.fromOpaque(refCon).takeUnretainedValue()
                    controller.onHotKeyPressed?()
                    return OSStatus(noErr)
                }
            },
            1,
            &eventType,
            userData,
            &eventHandlerRef
        )
        guard installStatus == noErr else { return }

        let hkID = EventHotKeyID(signature: Self.hotKeySignature, id: Self.hotKeyIDValue)
        var ref: EventHotKeyRef?
        let regStatus = RegisterEventHotKey(
            parsed.keyCode,
            parsed.modifiers,
            hkID,
            GetApplicationEventTarget(),
            0,
            &ref
        )
        if regStatus == noErr {
            hotKeyRef = ref
        }
    }

    public func unregisterGlobalHotKey() {
        if let ref = hotKeyRef {
            UnregisterEventHotKey(ref)
            hotKeyRef = nil
        }
        if let handler = eventHandlerRef {
            RemoveEventHandler(handler)
            eventHandlerRef = nil
        }
        onHotKeyPressed = nil
    }

    private static func parseCarbonShortcut(_ raw: String) -> (keyCode: UInt32, modifiers: UInt32)? {
        let parts = raw.lowercased().split(separator: "+").map { $0.trimmingCharacters(in: .whitespaces) }
        guard let keyToken = parts.last, !keyToken.isEmpty else { return nil }
        var modifiers: UInt32 = 0
        for token in parts.dropLast() {
            switch token {
            case "cmd", "command", "super": modifiers |= UInt32(cmdKey)
            case "shift": modifiers |= UInt32(shiftKey)
            case "alt", "option", "opt": modifiers |= UInt32(optionKey)
            case "ctrl", "control": modifiers |= UInt32(controlKey)
            default: break
            }
        }
        guard modifiers != 0 else { return nil }
        let keyCode: UInt32? = switch keyToken {
        case "`", "grave", "backquote": UInt32(kVK_ANSI_Grave)
        case "space": UInt32(kVK_Space)
        case "enter", "return": UInt32(kVK_Return)
        case "tab": UInt32(kVK_Tab)
        case "esc", "escape": UInt32(kVK_Escape)
        case "a": UInt32(kVK_ANSI_A)
        case "b": UInt32(kVK_ANSI_B)
        case "c": UInt32(kVK_ANSI_C)
        case "d": UInt32(kVK_ANSI_D)
        case "e": UInt32(kVK_ANSI_E)
        case "f": UInt32(kVK_ANSI_F)
        case "g": UInt32(kVK_ANSI_G)
        case "h": UInt32(kVK_ANSI_H)
        case "i": UInt32(kVK_ANSI_I)
        case "j": UInt32(kVK_ANSI_J)
        case "k": UInt32(kVK_ANSI_K)
        case "l": UInt32(kVK_ANSI_L)
        case "m": UInt32(kVK_ANSI_M)
        case "n": UInt32(kVK_ANSI_N)
        case "o": UInt32(kVK_ANSI_O)
        case "p": UInt32(kVK_ANSI_P)
        case "q": UInt32(kVK_ANSI_Q)
        case "r": UInt32(kVK_ANSI_R)
        case "s": UInt32(kVK_ANSI_S)
        case "t": UInt32(kVK_ANSI_T)
        case "u": UInt32(kVK_ANSI_U)
        case "v": UInt32(kVK_ANSI_V)
        case "w": UInt32(kVK_ANSI_W)
        case "x": UInt32(kVK_ANSI_X)
        case "y": UInt32(kVK_ANSI_Y)
        case "z": UInt32(kVK_ANSI_Z)
        default: nil
        }
        guard let keyCode else { return nil }
        return (keyCode, modifiers)
    }

    public func toggle(visible: Bool, config: QuickTerminalConfig, content: () -> AnyView) {
        if visible {
            show(config: config, content: content())
        } else {
            hide()
        }
    }

    public func show(config: QuickTerminalConfig, content: AnyView) {
        let screen = NSScreen.main ?? NSScreen.screens.first
        let visibleFrame = screen?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let targetFrame = config.panelFrame(in: visibleFrame)

        if panel == nil {
            let p = NSPanel(
                contentRect: targetFrame,
                styleMask: [.nonactivatingPanel, .titled, .fullSizeContentView, .resizable],
                backing: .buffered,
                defer: false
            )
            p.level = .floating
            p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
            p.titleVisibility = .hidden
            p.titlebarAppearsTransparent = true
            p.isOpaque = false
            p.backgroundColor = NSColor.windowBackgroundColor.withAlphaComponent(CGFloat(config.transparency))
            p.hidesOnDeactivate = config.closeOnFocusLoss
            self.panel = p
        }

        if let panel {
            panel.sharingType = config.hideDuringScreenSharing ? .none : .readOnly
            panel.contentView = NSHostingView(rootView: content)
            panel.setFrame(targetFrame, display: true, animate: true)
            panel.makeKeyAndOrderFront(nil)
        }
    }

    public func hide() {
        panel?.orderOut(nil)
    }
}

/// Content view rendered inside Portal's slide-down Quick Terminal NSPanel.
struct QuickTerminalContentView: View {
    @Bindable var controller: AppController

    var body: some View {
        let isDark = controller.store.isDarkAppearance
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Image(systemName: "bolt.horizontal.fill")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Text("Quick Terminal")
                    .font(.system(size: 12, weight: .semibold))
                Text(controller.store.activeSession?.label ?? "shell")
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(.secondary)
                Spacer()
                Button {
                    controller.performAction("client.quick_terminal.toggle")
                } label: {
                    Image(systemName: "xmark")
                        .font(.caption)
                }
                .buttonStyle(.borderless)
                .accessibilityIdentifier("portal.quickTerminal.close")
                .accessibilityLabel("Hide Quick Terminal")
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            .background(isDark ? Color.white.opacity(0.04) : Color.black.opacity(0.04))

            Divider()

            VStack(alignment: .leading, spacing: 6) {
                if let win = controller.store.activeWindow, let pid = win.splitTree.focusedPaneID {
                    TerminalPaneRepresentable(
                        paneID: pid,
                        isFSBrowser: win.blocks[pid]?.flavor == PortalProtocol.flavorFSBrowser,
                        controller: controller,
                        surface: controller.surface(for: pid),
                        isActive: true,
                        theme: controller.activeThemeDocument().toPortalTheme(),
                        fontFamily: controller.store.terminalFontFamily,
                        fontSize: CGFloat(controller.store.fontSizePoints),
                        paddingX: CGFloat(controller.store.panePaddingX),
                        paddingY: CGFloat(controller.store.panePaddingY),
                        minimumContrast: controller.store.improveTextContrast ? 3.0 : 1.0,
                        inactiveContentOpacity: 1.0,
                        onKeyEvent: { controller.handleKeyEvent($0) }
                    )
                } else {
                    Text("No active terminal pane.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
        }
        .accessibilityIdentifier("portal.quickTerminal.panel")
    }
}
