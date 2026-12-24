import AppKit

func broom(_ pixels: Int, template: Bool) -> NSImage {
    let side = CGFloat(pixels)
    let image = NSImage(size: NSSize(width: side, height: side), flipped: true) { _ in
        let c = NSGraphicsContext.current!.cgContext
        c.scaleBy(x: side / 100, y: side / 100)
        if !template {
            let tile = NSBezierPath(roundedRect: NSRect(x: 9, y: 9, width: 82, height: 82), xRadius: 19, yRadius: 19)
            NSGradient(starting: NSColor(srgbRed: 0.1, green: 0.42, blue: 0.55, alpha: 1),
                       ending: NSColor(srgbRed: 0.04, green: 0.12, blue: 0.24, alpha: 1))!.draw(in: tile, angle: 90)
            c.translateBy(x: 50, y: 50)
            c.rotate(by: .pi / 8)
            c.scaleBy(x: 0.72, y: 0.72)
            c.translateBy(x: -50, y: -50)
        }
        let p = NSBezierPath()
        p.move(to: NSPoint(x: 42, y: 6))
        p.curve(to: NSPoint(x: 58, y: 6), controlPoint1: NSPoint(x: 41, y: 0), controlPoint2: NSPoint(x: 59, y: 0))
        p.line(to: NSPoint(x: 60, y: 44))
        p.curve(to: NSPoint(x: 83, y: 91), controlPoint1: NSPoint(x: 75, y: 56), controlPoint2: NSPoint(x: 77, y: 78))
        p.curve(to: NSPoint(x: 17, y: 91), controlPoint1: NSPoint(x: 69, y: 98), controlPoint2: NSPoint(x: 31, y: 98))
        p.curve(to: NSPoint(x: 40, y: 44), controlPoint1: NSPoint(x: 23, y: 78), controlPoint2: NSPoint(x: 25, y: 56))
        p.close()
        if template { NSColor.black.setFill(); p.fill() }
        else { NSGradient(starting: .init(srgbRed: 1, green: 0.92, blue: 0.61, alpha: 1),
                          ending: .init(srgbRed: 1, green: 0.64, blue: 0.16, alpha: 1))!.draw(in: p, angle: 85) }
        p.addClip()
        if template { c.setBlendMode(.clear) }
        for y in template ? [24,42,61] : [10,25,41,60] {
            (y == 60 ? NSColor.systemRed : NSColor.systemTeal).setFill()
            NSRect(x: 10, y: y, width: 80, height: 5).fill()
        }
        return true
    }
    image.isTemplate = template
    image.accessibilityDescription = "Venik"
    return image
}
