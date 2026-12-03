// Draws the tray / menu bar glyph (">_" from the Shinphony mark) as PNGs.
//   swift tool/make_tray_icons.swift assets/tray
// tray_template.png: black on clear, macOS template image (36 px = 18 pt @2x).
// tray.png: mint on clear for Linux and Windows panels (64 px).
import AppKit

func draw(size: Int, color: CGColor, to path: String) {
    let s = CGFloat(size)
    let ctx = CGContext(data: nil, width: size, height: size, bitsPerComponent: 8, bytesPerRow: 0,
                        space: CGColorSpace(name: CGColorSpace.sRGB)!,
                        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
    let w = s * 0.13
    ctx.setStrokeColor(color); ctx.setFillColor(color)
    ctx.setLineWidth(w); ctx.setLineCap(.round); ctx.setLineJoin(.round)
    // Chevron.
    ctx.move(to: CGPoint(x: s * 0.16, y: s * 0.76))
    ctx.addLine(to: CGPoint(x: s * 0.44, y: s * 0.52))
    ctx.addLine(to: CGPoint(x: s * 0.16, y: s * 0.28))
    ctx.strokePath()
    // Cursor bar.
    ctx.move(to: CGPoint(x: s * 0.56, y: s * 0.26))
    ctx.addLine(to: CGPoint(x: s * 0.84, y: s * 0.26))
    ctx.strokePath()
    let rep = NSBitmapImageRep(cgImage: ctx.makeImage()!)
    try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: path))
}

let out = CommandLine.arguments[1]
draw(size: 36, color: CGColor(gray: 0, alpha: 1), to: out + "/tray_template.png")
draw(size: 64, color: CGColor(red: 0x80/255, green: 0xc6/255, blue: 0x9a/255, alpha: 1), to: out + "/tray.png")
