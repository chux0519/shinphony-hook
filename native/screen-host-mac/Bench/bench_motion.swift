// Motion scene for the screen host bench: opens its OWN window and moves a
// box across it at 60 fps, so every captured frame changes. Reads nothing,
// sends nothing; closes itself after [seconds].
//
//   swift Bench/bench_motion.swift [seconds]
import AppKit

let seconds = Double(CommandLine.arguments.dropFirst().first ?? "45") ?? 45
let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let window = NSWindow(contentRect: NSRect(x: 80, y: 80, width: 900, height: 560),
                      styleMask: [.titled], backing: .buffered, defer: false)
window.title = "Screen host bench: motion"
let view = NSView(frame: window.contentView!.bounds)
view.wantsLayer = true
view.layer?.backgroundColor = NSColor(white: 0.12, alpha: 1).cgColor
let box = CALayer()
box.frame = CGRect(x: 0, y: 200, width: 160, height: 160)
box.backgroundColor = NSColor.systemTeal.cgColor
view.layer?.addSublayer(box)
window.contentView = view
window.orderFrontRegardless()
let start = Date()
Timer.scheduledTimer(withTimeInterval: 1.0 / 60, repeats: true) { _ in
  let t = Date().timeIntervalSince(start)
  if t > seconds { app.terminate(nil) }
  CATransaction.begin()
  CATransaction.setDisableActions(true)
  box.position = CGPoint(x: 80 + (sin(t * 2) + 1) / 2 * 740, y: 280 + sin(t * 3.1) * 120)
  box.backgroundColor = NSColor(hue: CGFloat(t.truncatingRemainder(dividingBy: 6) / 6), saturation: 0.6,
                                brightness: 0.9, alpha: 1).cgColor
  CATransaction.commit()
}
app.run()
