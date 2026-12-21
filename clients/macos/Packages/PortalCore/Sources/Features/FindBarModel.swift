import Foundation

public struct FindMatch: Equatable, Sendable {
    public let lineIndex: Int
    public let range: Range<Int> // UTF-16/char offset within line

    public init(lineIndex: Int, range: Range<Int>) {
        self.lineIndex = lineIndex
        self.range = range
    }
}

/// Find bar state backing `cmd+f` / `cmd+g` / `shift+cmd+g` with regex & case-sensitivity.
public struct FindBarState: Equatable, Sendable {
    public var isOpen: Bool = false
    public var query: String = ""
    public var isCaseSensitive: Bool = false
    public var isRegex: Bool = false
    public var matches: [FindMatch] = []
    public var currentMatchIndex: Int = 0
    public var regexError: String?

    public init() {}

    public var statusLabel: String {
        guard !query.isEmpty else { return "" }
        if let regexError, !regexError.isEmpty { return "Invalid regex" }
        guard !matches.isEmpty else { return "0/0" }
        return "\(currentMatchIndex + 1)/\(matches.count)"
    }

    public var currentMatch: FindMatch? {
        guard matches.indices.contains(currentMatchIndex) else { return nil }
        return matches[currentMatchIndex]
    }

    public mutating func updateMatches(in lines: [String]) {
        matches.removeAll()
        regexError = nil
        currentMatchIndex = 0
        guard !query.isEmpty else { return }

        if isRegex {
            let opts: NSRegularExpression.Options = isCaseSensitive ? [] : [.caseInsensitive]
            do {
                let regex = try NSRegularExpression(pattern: query, options: opts)
                for (row, line) in lines.enumerated() {
                    let ns = line as NSString
                    for hit in regex.matches(in: line, range: NSRange(location: 0, length: ns.length)) where hit.range.length > 0 {
                        matches.append(FindMatch(lineIndex: row, range: hit.range.location..<(hit.range.location + hit.range.length)))
                    }
                }
            } catch {
                regexError = error.localizedDescription
            }
        } else {
            let opts: String.CompareOptions = isCaseSensitive ? [] : [.caseInsensitive]
            for (row, line) in lines.enumerated() {
                var searchStart = line.startIndex
                while searchStart < line.endIndex,
                      let found = line.range(of: query, options: opts, range: searchStart..<line.endIndex) {
                    let lo = line.distance(from: line.startIndex, to: found.lowerBound)
                    let hi = line.distance(from: line.startIndex, to: found.upperBound)
                    matches.append(FindMatch(lineIndex: row, range: lo..<hi))
                    searchStart = found.upperBound
                }
            }
        }
    }

    @discardableResult
    public mutating func next() -> FindMatch? {
        guard !matches.isEmpty else { return nil }
        currentMatchIndex = (currentMatchIndex + 1) % matches.count
        return matches[currentMatchIndex]
    }

    @discardableResult
    public mutating func previous() -> FindMatch? {
        guard !matches.isEmpty else { return nil }
        currentMatchIndex = (currentMatchIndex - 1 + matches.count) % matches.count
        return matches[currentMatchIndex]
    }

    public mutating func clear() {
        query = ""
        matches.removeAll()
        currentMatchIndex = 0
        regexError = nil
    }
}
