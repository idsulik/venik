import AppKit

struct Summary: Decodable {
    let Free, Total, LastScan, Errors, Baseline, Delta, ReportAt, Reclaimable: Int64
    let Warning: String
    let Items: [Suggestion]?

    struct Suggestion: Decodable {
        let Title, Label, Safety, Why, How: String
        let Bytes: Int64
        let Paths: [String]?
        let Partial: Bool
    }

    var report: String {
        var lines = ["\(size(Reclaimable)) estimated reclaimable  ·  \(age(ReportAt))",
                     "Risky items are excluded from the estimate. Nothing is deleted."]
        for s in Items ?? [] {
            let name = s.Label.isEmpty || s.Title == s.Label ? s.Title : "\(s.Title) — \(s.Label)"
            lines.append("\n\(s.Safety.uppercased())   \(s.Partial ? "≥ " : "")\(size(s.Bytes))   \(name)")
            lines += s.Paths ?? []
            lines += [s.Why, s.How].filter { !$0.isEmpty }
        }
        if Items?.isEmpty != false { lines.append("\nNo suggestions found.") }
        return lines.joined(separator: "\n")
    }
}

func size(_ bytes: Int64) -> String {
    ByteCountFormatter.string(fromByteCount: bytes, countStyle: .file)
}

func age(_ time: Int64) -> String {
    let formatter = RelativeDateTimeFormatter()
    formatter.locale = Locale(identifier: "en_US")
    formatter.unitsStyle = .abbreviated
    return formatter.localizedString(for: Date(timeIntervalSince1970: Double(time)), relativeTo: Date())
}

final class Dashboard: NSView {
    let heading = NSTextField(labelWithString: "")
    let space = NSTextField(labelWithString: "Loading…")
    let meter = NSProgressIndicator()
    let change = NSTextField(labelWithString: "")
    let scan = NSTextField(labelWithString: "—")
    let reclaim = NSTextField(labelWithString: "—")
    let note = NSTextField(labelWithString: "")

    init() {
        super.init(frame: NSRect(x: 0, y: 0, width: 312, height: 181))
        func place(_ label: NSTextField, _ y: CGFloat, _ font: NSFont, right: Bool = false) {
            label.font = font
            label.frame = NSRect(x: right ? 145 : 16, y: y, width: right ? 151 : 280, height: font.pointSize + 6)
            label.lineBreakMode = .byTruncatingMiddle
            label.alignment = right ? .right : .left
            addSubview(label)
        }
        let small = NSFont.systemFont(ofSize: 11, weight: .medium)
        place(heading, 152, small)
        place(space, 123, .systemFont(ofSize: 19, weight: .semibold))
        meter.frame = NSRect(x: 16, y: 109, width: 280, height: 9)
        meter.isIndeterminate = false
        meter.controlSize = .small
        addSubview(meter)
        place(change, 87, small)
        for (i, pair) in [("Last scan", scan), ("Reclaimable", reclaim)].enumerated() {
            let y = CGFloat(59 - i * 23)
            let label = NSTextField(labelWithString: pair.0)
            place(label, y, .systemFont(ofSize: 13))
            label.frame.size.width = 120
            place(pair.1, y, .monospacedDigitSystemFont(ofSize: 13, weight: .medium), right: true)
        }
        place(note, 9, small)
        for label in [heading, change, note] { label.textColor = .secondaryLabelColor }
    }

    required init?(coder: NSCoder) { fatalError() }

    func display(_ data: Summary?, root: String, status: String?) {
        heading.stringValue = "VENIK    /    " + (root == "/" ? "Startup disk" : (root as NSString).abbreviatingWithTildeInPath)
        heading.toolTip = root
        note.stringValue = status ?? ""
        note.toolTip = status
        guard let d = data else {
            space.stringValue = status == nil ? "Loading…" : "Disk data unavailable"
            meter.doubleValue = 0
            change.stringValue = ""
            for field in [scan, reclaim] { field.stringValue = "—" }
            return
        }
        space.stringValue = "\(size(d.Free)) free of \(size(d.Total))"
        meter.doubleValue = 100 * (1 - Double(d.Free) / Double(max(1, d.Total)))
        change.stringValue = d.Baseline == 0 ? "No earlier disk measurement" :
            "\(d.Delta < 0 ? "↓" : "↑") \(size(abs(d.Delta))) free space vs. \(age(d.Baseline))"
        scan.stringValue = d.LastScan == 0 ? "Never" : age(d.LastScan)
        reclaim.stringValue = d.ReportAt == 0 ? "Not checked" : "≈ " + size(d.Reclaimable)
        let report = d.ReportAt == 0 ? "No report" : "Suggestions " + age(d.ReportAt)
        note.stringValue = status ?? (d.Warning.isEmpty ? report + (d.Errors > 0 ? " · \(d.Errors) scan errors" : "") : d.Warning)
        note.toolTip = note.stringValue
    }
}
