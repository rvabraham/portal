import Foundation
import CGhosttyVT

public final class TerminalSearch: @unchecked Sendable {
    private let search: GhosttySearch

    public init(terminal: Terminal, needle: String) throws {
        var s: GhosttySearch?
        let res = ghostty_search_new(nil, &s, terminal.handle)
        guard res == GHOSTTY_SUCCESS, let search = s else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_search_new")
        }
        self.search = search
        try setNeedle(needle)
    }

    deinit {
        ghostty_search_free(search)
    }

    public func setNeedle(_ needle: String) throws {
        let res: GhosttyResult = needle.utf8CString.withUnsafeBytes { raw in
            let ptr = raw.bindMemory(to: UInt8.self).baseAddress
            let len = max(0, raw.count - 1)
            var str = GhosttyString(ptr: ptr, len: len)
            return ghostty_search_set(search, GHOSTTY_SEARCH_OPT_NEEDLE, &str)
        }
        guard res == GHOSTTY_SUCCESS else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_search_set")
        }
    }

    public func run() throws {
        let res = ghostty_search_run(search)
        guard res == GHOSTTY_SUCCESS else {
            throw GhosttyVTError.result(Int32(res.rawValue), context: "ghostty_search_run")
        }
    }

    public var totalMatches: UInt64 {
        var count: UInt64 = 0
        _ = ghostty_search_get(search, GHOSTTY_SEARCH_DATA_TOTAL_MATCHES, &count)
        return count
    }

    public var selectedIndex: UInt64 {
        var idx: UInt64 = 0
        _ = ghostty_search_get(search, GHOSTTY_SEARCH_DATA_SELECTED_INDEX, &idx)
        return idx
    }

    public func selectNext() {
        _ = ghostty_search_select_next(search)
    }

    public func selectPrevious() {
        _ = ghostty_search_select_prev(search)
    }
}
