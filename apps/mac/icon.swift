// Draws the app icon, the same test card as on the share page: swift icon.swift <folder.iconset>
import AppKit

let colors: [UInt32] = [0xC9C9C9, 0xC6C620, 0x23BFBF, 0x28B348, 0xB83AB3, 0xC23030, 0x1D3FBB]
let folder = URL(fileURLWithPath: CommandLine.arguments[1])
try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)

func color(_ hex: UInt32) -> NSColor {
    NSColor(srgbRed: CGFloat(hex >> 16) / 255, green: CGFloat(hex >> 8 & 255) / 255, blue: CGFloat(hex & 255) / 255, alpha: 1)
}

for (name, pixels) in [16, 32, 128, 256, 512].flatMap({ [("\($0)x\($0)", $0), ("\($0)x\($0)@2x", $0 * 2)] }) {
    let bitmap = NSBitmapImageRep(
        bitmapDataPlanes: nil, pixelsWide: pixels, pixelsHigh: pixels, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
    let scale = CGFloat(pixels) / 1024
    NSGraphicsContext.current!.cgContext.scaleBy(x: scale, y: scale)
    color(0x10171F).setFill()
    NSBezierPath(roundedRect: NSRect(x: 100, y: 100, width: 824, height: 824), xRadius: 185, yRadius: 185).fill()
    NSBezierPath(roundedRect: NSRect(x: 180, y: 180, width: 664, height: 664), xRadius: 110, yRadius: 110).addClip()
    for (index, hex) in colors.enumerated() {
        color(hex).setFill()
        NSRect(x: 180 + CGFloat(index) * 664 / 7, y: 180, width: 664 / 7 + 1, height: 664).fill()
    }
    let circle = NSBezierPath(ovalIn: NSRect(x: 292, y: 292, width: 440, height: 440))
    circle.lineWidth = 44
    NSColor.white.setStroke()
    circle.stroke()
    try bitmap.representation(using: .png, properties: [:])!.write(to: folder.appending(path: "icon_\(name).png"))
}
