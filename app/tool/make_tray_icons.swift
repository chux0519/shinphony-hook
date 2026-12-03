// Draws the macOS menu bar template glyph for the Hook App icon: ">_" with a
// small display at the lower right (the icon's remote screen badge).
//   swift tool/make_tray_icons.swift assets/tray
// tray_template.png: black on clear, a template image (36 px = 18 pt @2x).
import AppKit

let s: CGFloat = 36
let ctx = CGContext(data: nil, width: Int(s), height: Int(s), bitsPerComponent: 8, bytesPerRow: 0,
                    space: CGColorSpace(name: CGColorSpace.sRGB)!,
                    bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
let black = CGColor(gray: 0, alpha: 1)
ctx.setStrokeColor(black); ctx.setFillColor(black)
ctx.setLineCap(.round); ctx.setLineJoin(.round)
// ">_" in the upper left.
ctx.setLineWidth(3.6)
ctx.move(to: CGPoint(x: 4, y: 32)); ctx.addLine(to: CGPoint(x: 12.5, y: 25.5)); ctx.addLine(to: CGPoint(x: 4, y: 19))
ctx.strokePath()
ctx.move(to: CGPoint(x: 15.5, y: 20.5)); ctx.addLine(to: CGPoint(x: 23, y: 20.5))
ctx.strokePath()
// The display badge in the lower right: screen outline, neck and foot.
ctx.setLineWidth(2.6)
ctx.addPath(CGPath(roundedRect: CGRect(x: 17, y: 5.5, width: 17, height: 10), cornerWidth: 2.5, cornerHeight: 2.5, transform: nil))
ctx.strokePath()
ctx.fill(CGRect(x: 24.4, y: 2.2, width: 2.2, height: 3.4))
ctx.addPath(CGPath(roundedRect: CGRect(x: 20.5, y: 0.6, width: 10, height: 2.2), cornerWidth: 1.2, cornerHeight: 1.2, transform: nil))
ctx.fillPath()
let rep = NSBitmapImageRep(cgImage: ctx.makeImage()!)
try! rep.representation(using: .png, properties: [:])!
  .write(to: URL(fileURLWithPath: CommandLine.arguments[1] + "/tray_template.png"))
