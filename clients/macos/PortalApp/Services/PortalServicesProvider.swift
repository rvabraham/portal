import AppKit
import Features
import Foundation
import UserNotifications

/// Handles macOS Services (`newTabAtFolder`, `newSessionAtFolder`), Handoff (`rex.handoff.pane`),
/// user notifications, and Dock tile badge propagation.
@MainActor
public final class PortalServicesProvider: NSObject {
    public var onOpenFolderAsTab: ((String) -> Void)?
    public var onOpenFolderAsSession: ((String) -> Void)?
    public var onActivateActivityTarget: ((String, String) -> Void)?

    public override init() {
        super.init()
    }

    @objc public func newTabAtFolder(_ pboard: NSPasteboard, userData: String?, error: AutoreleasingUnsafeMutablePointer<NSString?>) {
        for path in Self.folderPaths(from: pboard) {
            onOpenFolderAsTab?(path)
        }
    }

    @objc public func newSessionAtFolder(_ pboard: NSPasteboard, userData: String?, error: AutoreleasingUnsafeMutablePointer<NSString?>) {
        for path in Self.folderPaths(from: pboard) {
            onOpenFolderAsSession?(path)
        }
    }

    public static func folderPaths(from pboard: NSPasteboard) -> [String] {
        guard let urls = pboard.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL] else {
            return []
        }
        return urls.map(\.path)
    }

    // MARK: - Handoff (`rex.handoff.pane`)

    public func makeUserActivity(for payload: PaneHandoffPayload) -> NSUserActivity {
        let activity = NSUserActivity(activityType: PaneHandoffPayload.activityType)
        activity.title = payload.title
        activity.isEligibleForHandoff = true
        activity.userInfo = payload.toUserInfo()
        activity.webpageURL = payload.deepLinkURL
        return activity
    }

    public func restorePayload(from activity: NSUserActivity) -> PaneHandoffPayload? {
        guard activity.activityType == PaneHandoffPayload.activityType,
              let info = activity.userInfo else {
            return nil
        }
        return PaneHandoffPayload.from(userInfo: info)
    }

    // MARK: - Notifications & Dock Tile Sync

    public func updateDockBadge(count: Int, hasBlocked: Bool) {
        let defaults = UserDefaults(suiteName: "dev.portal.app.docktile")
        defaults?.set(count, forKey: "badgeCount")
        defaults?.set(hasBlocked, forKey: "hasBlocked")
        DistributedNotificationCenter.default().post(
            name: Notification.Name("dev.portal.app.dockBadgeChanged"),
            object: nil
        )
        NSApp.dockTile.badgeLabel = count > 0 ? "\(count)" : nil
        NSApp.dockTile.display()
    }

    public func deliverUserNotification(for notice: InAppNotice) {
        let center = UNUserNotificationCenter.current()
        let content = UNMutableNotificationContent()
        content.title = notice.title
        content.body = notice.body
        content.sound = .default
        if let sid = notice.sessionID, let bid = notice.blockID {
            content.userInfo = ["sessionID": sid, "blockID": bid]
        }
        let req = UNNotificationRequest(identifier: notice.id, content: content, trigger: nil)
        center.add(req, withCompletionHandler: nil)
    }
}
