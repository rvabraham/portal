import Foundation
import Keymap

/// macOS reserved-key blacklist from the oracle migration rules.
/// Any binding matching one of these chords in ANY modifier order (including
/// inside a key sequence prefix or mode) must NEVER emit `rex.bind`.
public enum ReservedKeyBlacklist {
    public static let canonicalKeys: Set<String> = [
        "cmd+q",
        "cmd+h",
        "cmd+m",
        "cmd+tab",
        "cmd+space",
        "cmd+shift+3",
        "cmd+shift+4",
        "cmd+shift+5",
        "cmd+ctrl+q",
    ]

    public static func normalizeChord(_ raw: String) -> String {
        let lower = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if let parsed = KeyChord.parse(lower) {
            return parsed.description
        }
        return lower
    }

    public static func isReserved(_ rawKey: String) -> Bool {
        // Strip mode prefix like `resize/shift+h`
        let keyPart: String
        if let slashIdx = rawKey.lastIndex(of: "/"), rawKey.count > 1, slashIdx != rawKey.startIndex {
            keyPart = String(rawKey[rawKey.index(after: slashIdx)...])
        } else {
            keyPart = rawKey
        }
        // Check each step of a sequence (`ctrl+a>cmd+q`)
        for step in keyPart.split(separator: ">") {
            let normalized = normalizeChord(String(step))
            if canonicalKeys.contains(normalized) {
                return true
            }
        }
        return false
    }
}
