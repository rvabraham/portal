import Foundation

public struct GridPosition: Equatable, Comparable, Sendable {
    public var row: Int
    public var col: Int

    public init(row: Int, col: Int) {
        self.row = row
        self.col = col
    }

    public static func < (lhs: GridPosition, rhs: GridPosition) -> Bool {
        if lhs.row != rhs.row { return lhs.row < rhs.row }
        return lhs.col < rhs.col
    }
}

public enum CopySelectionMode: String, Codable, Equatable, Sendable {
    case char
    case line
    case block
}

public enum CopyModeMotion: String, Codable, CaseIterable, Sendable {
    case left
    case right
    case up
    case down
    case wordForward = "word_forward"
    case wordBackward = "word_backward"
    case wordEnd = "word_end"
    case bigWordForward = "big_word_forward"
    case bigWordBackward = "big_word_backward"
    case bigWordEnd = "big_word_end"
    case lineStart = "line_start"
    case lineFirstNonBlank = "line_first_non_blank"
    case lineEnd = "line_end"
    case screenTop = "screen_top"
    case screenMiddle = "screen_middle"
    case screenBottom = "screen_bottom"
    case halfPageUp = "half_page_up"
    case halfPageDown = "half_page_down"
    case pageUp = "page_up"
    case pageDown = "page_down"
    case scrollUp = "scroll_up"
    case scrollDown = "scroll_down"
    case historyTop = "history_top"
    case historyBottom = "history_bottom"
    case paragraphBackward = "paragraph_backward"
    case paragraphForward = "paragraph_forward"
    case matchingBracket = "matching_bracket"
}

public struct CopyModeSelection: Equatable, Sendable {
    public var anchor: GridPosition
    public var head: GridPosition
    public var mode: CopySelectionMode

    public init(anchor: GridPosition, head: GridPosition, mode: CopySelectionMode) {
        self.anchor = anchor
        self.head = head
        self.mode = mode
    }

    public var start: GridPosition { min(anchor, head) }
    public var end: GridPosition { max(anchor, head) }
}

/// Complete headless Vim/tmux/Windows-Terminal Copy Mode state machine.
public struct CopyModeState: Equatable, Sendable {
    public var isActive: Bool = false
    public var cursor = GridPosition(row: 0, col: 0)
    public var selection: CopyModeSelection?
    public var viewportTopRow: Int = 0
    public var viewportRows: Int = 24
    public var cols: Int = 80
    public var pendingCount: Int?
    public var lastSearchQuery: String = ""
    public var lastSearchForward: Bool = true
    public var lastCharFind: (char: Character, forward: Bool, till: Bool)?
    public var statusMessage: String = ""

    public init(cols: Int = 80, viewportRows: Int = 24) {
        self.cols = max(1, cols)
        self.viewportRows = max(1, viewportRows)
    }

    public static func == (lhs: CopyModeState, rhs: CopyModeState) -> Bool {
        lhs.isActive == rhs.isActive &&
            lhs.cursor == rhs.cursor &&
            lhs.selection == rhs.selection &&
            lhs.viewportTopRow == rhs.viewportTopRow &&
            lhs.viewportRows == rhs.viewportRows &&
            lhs.cols == rhs.cols &&
            lhs.pendingCount == rhs.pendingCount &&
            lhs.lastSearchQuery == rhs.lastSearchQuery &&
            lhs.lastSearchForward == rhs.lastSearchForward &&
            lhs.lastCharFind?.char == rhs.lastCharFind?.char &&
            lhs.lastCharFind?.forward == rhs.lastCharFind?.forward &&
            lhs.lastCharFind?.till == rhs.lastCharFind?.till &&
            lhs.statusMessage == rhs.statusMessage
    }

    public mutating func enter(cursor: GridPosition, viewportTopRow: Int, viewportRows: Int, cols: Int) {
        self.isActive = true
        self.cursor = cursor
        self.viewportTopRow = max(0, viewportTopRow)
        self.viewportRows = max(1, viewportRows)
        self.cols = max(1, cols)
        self.selection = nil
        self.pendingCount = nil
        self.statusMessage = "COPY"
    }

    public mutating func exit() {
        isActive = false
        selection = nil
        pendingCount = nil
        statusMessage = ""
    }

    public mutating func appendCountDigit(_ digit: Int) {
        guard (0...9).contains(digit) else { return }
        if pendingCount == nil && digit == 0 {
            return // bare 0 is line_start
        }
        pendingCount = min(9999, (pendingCount ?? 0) * 10 + digit)
    }

    private mutating func consumeCount(_ explicit: Int?) -> Int {
        defer { pendingCount = nil }
        return max(1, explicit ?? pendingCount ?? 1)
    }

    public mutating func move(
        _ motion: CopyModeMotion,
        lines: [String],
        count explicitCount: Int? = nil,
        extendSelection: Bool = false
    ) {
        guard isActive, !lines.isEmpty else { return }
        let n = consumeCount(explicitCount)
        let maxRow = max(0, lines.count - 1)
        let maxCol = max(0, cols - 1)

        if extendSelection && selection == nil {
            selection = CopyModeSelection(anchor: cursor, head: cursor, mode: .char)
        }

        for _ in 0..<n {
            switch motion {
            case .left: cursor.col = max(0, cursor.col - 1)
            case .right: cursor.col = min(maxCol, cursor.col + 1)
            case .up: cursor.row = max(0, cursor.row - 1)
            case .down: cursor.row = min(maxRow, cursor.row + 1)
            case .lineStart: cursor.col = 0
            case .lineFirstNonBlank:
                let line = Array(lines[min(cursor.row, maxRow)])
                cursor.col = line.firstIndex(where: { !$0.isWhitespace }) ?? 0
            case .lineEnd:
                let line = lines[min(cursor.row, maxRow)]
                cursor.col = max(0, line.count - 1)
            case .screenTop: cursor.row = min(maxRow, viewportTopRow)
            case .screenMiddle: cursor.row = min(maxRow, viewportTopRow + viewportRows / 2)
            case .screenBottom: cursor.row = min(maxRow, viewportTopRow + viewportRows - 1)
            case .halfPageUp:
                let delta = max(1, viewportRows / 2)
                cursor.row = max(0, cursor.row - delta)
                viewportTopRow = max(0, viewportTopRow - delta)
            case .halfPageDown:
                let delta = max(1, viewportRows / 2)
                cursor.row = min(maxRow, cursor.row + delta)
                viewportTopRow = min(max(0, maxRow - viewportRows + 1), viewportTopRow + delta)
            case .pageUp:
                cursor.row = max(0, cursor.row - viewportRows)
                viewportTopRow = max(0, viewportTopRow - viewportRows)
            case .pageDown:
                cursor.row = min(maxRow, cursor.row + viewportRows)
                viewportTopRow = min(max(0, maxRow - viewportRows + 1), viewportTopRow + viewportRows)
            case .scrollUp:
                viewportTopRow = max(0, viewportTopRow - 1)
                cursor.row = min(cursor.row, viewportTopRow + viewportRows - 1)
            case .scrollDown:
                viewportTopRow = min(max(0, maxRow - viewportRows + 1), viewportTopRow + 1)
                cursor.row = max(cursor.row, viewportTopRow)
            case .historyTop:
                cursor = GridPosition(row: 0, col: 0)
                viewportTopRow = 0
            case .historyBottom:
                cursor.row = maxRow
                viewportTopRow = max(0, maxRow - viewportRows + 1)
            case .wordForward, .bigWordForward:
                cursor = Self.advanceWord(from: cursor, lines: lines, big: motion == .bigWordForward)
            case .wordBackward, .bigWordBackward:
                cursor = Self.retreatWord(from: cursor, lines: lines, big: motion == .bigWordBackward)
            case .wordEnd, .bigWordEnd:
                cursor = Self.endOfWord(from: cursor, lines: lines, big: motion == .bigWordEnd)
            case .paragraphBackward:
                var r = max(0, cursor.row - 1)
                while r > 0 && lines[r].trimmingCharacters(in: .whitespaces).isEmpty { r -= 1 }
                while r > 0 && !lines[r - 1].trimmingCharacters(in: .whitespaces).isEmpty { r -= 1 }
                cursor = GridPosition(row: r, col: 0)
            case .paragraphForward:
                var r = min(maxRow, cursor.row + 1)
                while r < maxRow && !lines[r].trimmingCharacters(in: .whitespaces).isEmpty { r += 1 }
                while r < maxRow && lines[r].trimmingCharacters(in: .whitespaces).isEmpty { r += 1 }
                cursor = GridPosition(row: r, col: 0)
            case .matchingBracket:
                if let match = Self.findMatchingBracket(from: cursor, lines: lines) {
                    cursor = match
                }
            }
        }

        // Keep cursor visible inside viewport
        if cursor.row < viewportTopRow {
            viewportTopRow = cursor.row
        } else if cursor.row >= viewportTopRow + viewportRows {
            viewportTopRow = max(0, cursor.row - viewportRows + 1)
        }

        if var sel = selection {
            sel.head = cursor
            selection = sel
        }
    }

    public mutating func toggleSelection(mode: CopySelectionMode) {
        guard isActive else { return }
        if let sel = selection, sel.mode == mode {
            selection = nil
            statusMessage = "COPY"
        } else if var sel = selection {
            sel.mode = mode
            sel.head = cursor
            selection = sel
            statusMessage = "COPY [\(mode.rawValue.uppercased())]"
        } else {
            selection = CopyModeSelection(anchor: cursor, head: cursor, mode: mode)
            statusMessage = "COPY [\(mode.rawValue.uppercased())]"
        }
    }

    public mutating func swapEnds() {
        guard var sel = selection else { return }
        let oldHead = sel.head
        sel.head = sel.anchor
        sel.anchor = oldHead
        cursor = sel.head
        selection = sel
    }

    public mutating func findChar(_ char: Character, forward: Bool, till: Bool, lines: [String]) -> Bool {
        guard isActive, lines.indices.contains(cursor.row) else { return false }
        lastCharFind = (char, forward, till)
        let chars = Array(lines[cursor.row])
        if forward {
            var idx = cursor.col + 1
            while idx < chars.count {
                if chars[idx] == char {
                    cursor.col = till ? max(cursor.col, idx - 1) : idx
                    if var sel = selection { sel.head = cursor; selection = sel }
                    return true
                }
                idx += 1
            }
        } else {
            var idx = min(chars.count - 1, cursor.col - 1)
            while idx >= 0 {
                if chars[idx] == char {
                    cursor.col = till ? min(cursor.col, idx + 1) : idx
                    if var sel = selection { sel.head = cursor; selection = sel }
                    return true
                }
                idx -= 1
            }
        }
        return false
    }

    public mutating func repeatFindChar(opposite: Bool, lines: [String]) -> Bool {
        guard let last = lastCharFind else { return false }
        return findChar(last.char, forward: opposite ? !last.forward : last.forward, till: last.till, lines: lines)
    }

    public mutating func search(query: String, forward: Bool, lines: [String]) -> Bool {
        guard isActive, !query.isEmpty, !lines.isEmpty else { return false }
        lastSearchQuery = query
        lastSearchForward = forward
        return repeatSearch(opposite: false, lines: lines)
    }

    public mutating func repeatSearch(opposite: Bool, lines: [String]) -> Bool {
        guard isActive, !lastSearchQuery.isEmpty, !lines.isEmpty else { return false }
        let forward = opposite ? !lastSearchForward : lastSearchForward
        let q = lastSearchQuery.lowercased()
        let count = lines.count
        if forward {
            for offset in 0..<count {
                let row = (cursor.row + offset) % count
                let line = lines[row].lowercased()
                let startCol = (offset == 0) ? min(line.count, cursor.col + 1) : 0
                if startCol < line.count {
                    let startIdx = line.index(line.startIndex, offsetBy: startCol)
                    if let r = line[startIdx...].range(of: q) {
                        cursor = GridPosition(row: row, col: line.distance(from: line.startIndex, to: r.lowerBound))
                        if var sel = selection { sel.head = cursor; selection = sel }
                        statusMessage = "MATCH \(row + 1):\(cursor.col + 1)"
                        return true
                    }
                }
            }
        } else {
            for offset in 0..<count {
                let row = (cursor.row - offset + count) % count
                let line = lines[row].lowercased()
                let endCol = (offset == 0) ? max(0, cursor.col) : line.count
                if endCol > 0 {
                    let endIdx = line.index(line.startIndex, offsetBy: min(endCol, line.count))
                    if let r = line[..<endIdx].range(of: q, options: .backwards) {
                        cursor = GridPosition(row: row, col: line.distance(from: line.startIndex, to: r.lowerBound))
                        if var sel = selection { sel.head = cursor; selection = sel }
                        statusMessage = "MATCH \(row + 1):\(cursor.col + 1)"
                        return true
                    }
                }
            }
        }
        statusMessage = "NO MATCH"
        return false
    }

    /// Extracts selected text and exits copy mode.
    public mutating func yank(lines: [String]) -> String {
        let text = extractSelection(lines: lines)
        exit()
        return text
    }

    public mutating func copyToLineEnd(lines: [String]) -> String {
        defer { exit() }
        guard lines.indices.contains(cursor.row) else { return "" }
        let chars = Array(lines[cursor.row])
        guard cursor.col < chars.count else { return "" }
        return String(chars[cursor.col...])
    }

    public func extractSelection(lines: [String]) -> String {
        guard let sel = selection, !lines.isEmpty else { return "" }
        let start = sel.start
        let end = sel.end
        let minR = max(0, min(start.row, lines.count - 1))
        let maxR = max(0, min(end.row, lines.count - 1))

        switch sel.mode {
        case .line:
            return lines[minR...maxR].joined(separator: "\n")
        case .block:
            let c0 = min(sel.anchor.col, sel.head.col)
            let c1 = max(sel.anchor.col, sel.head.col)
            return (minR...maxR).map { r in
                let chars = Array(lines[r])
                guard c0 < chars.count else { return "" }
                return String(chars[c0...min(c1, chars.count - 1)])
            }.joined(separator: "\n")
        case .char:
            if minR == maxR {
                let chars = Array(lines[minR])
                guard start.col < chars.count else { return "" }
                return String(chars[start.col...min(end.col, chars.count - 1)])
            }
            var parts: [String] = []
            for r in minR...maxR {
                let chars = Array(lines[r])
                if r == minR {
                    parts.append(start.col < chars.count ? String(chars[start.col...]) : "")
                } else if r == maxR {
                    parts.append(chars.isEmpty ? "" : String(chars[...min(end.col, chars.count - 1)]))
                } else {
                    parts.append(lines[r])
                }
            }
            return parts.joined(separator: "\n")
        }
    }

    // MARK: - Word & Bracket Helpers

    private static func isWordChar(_ c: Character, big: Bool) -> Bool {
        if big { return !c.isWhitespace }
        return c.isLetter || c.isNumber || c == "_"
    }

    private static func advanceWord(from pos: GridPosition, lines: [String], big: Bool) -> GridPosition {
        var r = pos.row
        var c = pos.col
        let chars = Array(lines[min(r, lines.count - 1)])
        if c < chars.count {
            let startClass = isWordChar(chars[c], big: big)
            while c < chars.count && !chars[c].isWhitespace && isWordChar(chars[c], big: big) == startClass { c += 1 }
            while c < chars.count && chars[c].isWhitespace { c += 1 }
            if c < chars.count { return GridPosition(row: r, col: c) }
        }
        r += 1
        while r < lines.count {
            let next = Array(lines[r])
            if let idx = next.firstIndex(where: { !$0.isWhitespace }) {
                return GridPosition(row: r, col: idx)
            }
            r += 1
        }
        return pos
    }

    private static func retreatWord(from pos: GridPosition, lines: [String], big: Bool) -> GridPosition {
        var r = pos.row
        var c = pos.col - 1
        while r >= 0 {
            let chars = Array(lines[r])
            if c < 0 && r > 0 {
                r -= 1
                c = max(0, lines[r].count - 1)
                continue
            }
            while c >= 0 && c < chars.count && chars[c].isWhitespace { c -= 1 }
            if c >= 0 && c < chars.count {
                let cls = isWordChar(chars[c], big: big)
                while c > 0 && !chars[c - 1].isWhitespace && isWordChar(chars[c - 1], big: big) == cls { c -= 1 }
                return GridPosition(row: r, col: c)
            }
            r -= 1
            if r >= 0 { c = max(0, lines[r].count - 1) }
        }
        return GridPosition(row: 0, col: 0)
    }

    private static func endOfWord(from pos: GridPosition, lines: [String], big: Bool) -> GridPosition {
        let chars = Array(lines[min(pos.row, lines.count - 1)])
        var c = pos.col + 1
        while c < chars.count && chars[c].isWhitespace { c += 1 }
        guard c < chars.count else { return pos }
        let cls = isWordChar(chars[c], big: big)
        while c + 1 < chars.count && !chars[c + 1].isWhitespace && isWordChar(chars[c + 1], big: big) == cls { c += 1 }
        return GridPosition(row: pos.row, col: c)
    }

    private static func findMatchingBracket(from pos: GridPosition, lines: [String]) -> GridPosition? {
        let pairs: [Character: (match: Character, forward: Bool)] = [
            "(": (")", true), ")": ("(", false),
            "[": ("]", true), "]": ("[", false),
            "{": ("}", true), "}": ("{", false),
        ]
        guard lines.indices.contains(pos.row) else { return nil }
        let rowChars = Array(lines[pos.row])
        guard rowChars.indices.contains(pos.col), let info = pairs[rowChars[pos.col]] else { return nil }
        let open = rowChars[pos.col]
        var depth = 0
        if info.forward {
            for r in pos.row..<lines.count {
                let cs = Array(lines[r])
                let start = (r == pos.row) ? pos.col : 0
                for c in start..<cs.count {
                    if cs[c] == open { depth += 1 }
                    else if cs[c] == info.match {
                        depth -= 1
                        if depth == 0 { return GridPosition(row: r, col: c) }
                    }
                }
            }
        } else {
            for r in stride(from: pos.row, through: 0, by: -1) {
                let cs = Array(lines[r])
                let end = (r == pos.row) ? pos.col : cs.count - 1
                for c in stride(from: end, through: 0, by: -1) {
                    if cs[c] == open { depth += 1 }
                    else if cs[c] == info.match {
                        depth -= 1
                        if depth == 0 { return GridPosition(row: r, col: c) }
                    }
                }
            }
        }
        return nil
    }
}
