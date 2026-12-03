// Text scene for the screen host bench.
// Opens its OWN window with an empty text view, brings it to the front and
// records what is typed into it. Nothing else is read or sent.
//
//   swift Bench/bench_text.swift <dir> [seconds]
// <dir>/ready   written while this window is key and this app is active
// <dir>/lost    written if it stops being key after it was ready
// <dir>/typed.txt  the text view's contents after every change
import AppKit

let dir = URL(fileURLWithPath: CommandLine.arguments.dropFirst().first ?? ".")
let seconds = Double(CommandLine.arguments.dropFirst(2).first ?? "60") ?? 60
let fm = FileManager.default
for name in ["ready", "lost", "typed.txt"] { try? fm.removeItem(at: dir.appendingPathComponent(name)) }

final class Delegate: NSObject, NSTextViewDelegate {
  func textDidChange(_ notification: Notification) {
    guard let view = notification.object as? NSTextView else { return }
    try? view.string.write(to: dir.appendingPathComponent("typed.txt"), atomically: true, encoding: .utf8)
  }
}

let app = NSApplication.shared
app.setActivationPolicy(.regular)
let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 640, height: 360),
                      styleMask: [.titled], backing: .buffered, defer: false)
window.title = "Shinphony bench (text)"
let scroll = NSScrollView(frame: window.contentLayoutRect)
let text = NSTextView(frame: scroll.bounds)
text.font = NSFont.systemFont(ofSize: 20)
text.isRichText = false
text.isAutomaticQuoteSubstitutionEnabled = false
text.isAutomaticDashSubstitutionEnabled = false
text.isAutomaticTextReplacementEnabled = false
text.isAutomaticSpellingCorrectionEnabled = false
let delegate = Delegate()
text.delegate = delegate
scroll.documentView = text
window.contentView = scroll
window.center()
window.makeKeyAndOrderFront(nil)
window.makeFirstResponder(text)
app.activate(ignoringOtherApps: true)

var wasReady = false
let timer = Timer(timeInterval: 0.05, repeats: true) { _ in
  let ready = app.isActive && window.isKeyWindow && window.firstResponder === text
  let readyURL = dir.appendingPathComponent("ready")
  if ready && !wasReady {
    fm.createFile(atPath: readyURL.path, contents: Data())
    wasReady = true
  } else if !ready && wasReady {
    try? fm.removeItem(at: readyURL)
    fm.createFile(atPath: dir.appendingPathComponent("lost").path, contents: Data())
    wasReady = false
  }
}
RunLoop.main.add(timer, forMode: .common)
DispatchQueue.main.asyncAfter(deadline: .now() + seconds) { app.terminate(nil) }
app.run()
