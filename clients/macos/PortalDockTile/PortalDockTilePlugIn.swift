import AppKit
import Foundation

/// Dock tile plug-in displaying Portal's live attention badge count and status dot.
@MainActor
public final class PortalDockTilePlugIn: NSObject, @preconcurrency NSDockTilePlugIn {
    public static let suiteName = "dev.portal.app.docktile"
    public static let badgeCountKey = "badgeCount"
    public static let hasBlockedKey = "hasBlocked"
    public static let badgeChangedNotification = Notification.Name("dev.portal.app.dockBadgeChanged")

    private var dockTile: NSDockTile?
    private nonisolated(unsafe) var observer: NSObjectProtocol?

    public func setDockTile(_ dockTile: NSDockTile?) {
        if let observer {
            DistributedNotificationCenter.default().removeObserver(observer)
            self.observer = nil
        }
        self.dockTile = dockTile
        guard dockTile != nil else { return }

        observer = DistributedNotificationCenter.default().addObserver(
            forName: Self.badgeChangedNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.refreshBadge()
            }
        }
        refreshBadge()
    }

    public func refreshBadge() {
        guard let dockTile else { return }
        let defaults = UserDefaults(suiteName: Self.suiteName)
        let count = defaults?.integer(forKey: Self.badgeCountKey) ?? 0
        if count > 0 {
            dockTile.badgeLabel = "\(count)"
        } else {
            dockTile.badgeLabel = nil
        }
        dockTile.display()
    }

    deinit {
        if let observer {
            DistributedNotificationCenter.default().removeObserver(observer)
        }
    }
}
