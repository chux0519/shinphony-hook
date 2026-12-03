import Foundation

/// Engine C pacing for slow links (docs/screen-protocol.md › Host behaviour): at most
/// [maxFps], no new frame while more than a quarter second of video at the
/// current bitrate is still queued in the transport, and a bitrate between
/// the floor and the ceiling that backs off while the link is behind and
/// climbs back while it keeps up. Not thread-safe; the session queue owns it.
public final class ScreenRateController {
  public private(set) var bitsPerSecond: Int

  private var minBitsPerSecond: Int
  private var maxBitsPerSecond: Int
  private var frameIntervalMicros: UInt64
  private let defaultMin: Int, defaultMax: Int
  private var lastAdmitted: UInt64?
  private var lastChange: UInt64 = 0
  private var lastBehind: UInt64?

  private var budgetSeconds: Double
  static let backOffMicros: UInt64 = 500_000
  static let calmMicros: UInt64 = 2_000_000
  static let climbMicros: UInt64 = 1_000_000

  public init(minBitsPerSecond: Int = 2_000_000, maxBitsPerSecond: Int = 6_000_000,
              startBitsPerSecond: Int = 4_000_000, maxFps: Int = 30, budgetSeconds: Double = 0.25) {
    self.budgetSeconds = budgetSeconds
    defaultMin = minBitsPerSecond
    defaultMax = maxBitsPerSecond
    self.minBitsPerSecond = minBitsPerSecond
    self.maxBitsPerSecond = max(minBitsPerSecond, maxBitsPerSecond)
    bitsPerSecond = min(self.maxBitsPerSecond, max(minBitsPerSecond, startBitsPerSecond))
    frameIntervalMicros = UInt64(1_000_000 / max(1, maxFps))
  }

  /// The client's limits; 0 keeps the default ceiling / 30 fps.
  public func configure(maxBitsPerSecond: Int, maxFps: Int) {
    let ceiling = maxBitsPerSecond > 0 ? Swift.max(250_000, maxBitsPerSecond) : defaultMax
    self.maxBitsPerSecond = ceiling
    minBitsPerSecond = Swift.min(defaultMin, ceiling / 4)
    bitsPerSecond = Swift.min(ceiling, Swift.max(minBitsPerSecond, bitsPerSecond))
    frameIntervalMicros = UInt64(1_000_000 / Swift.max(1, maxFps > 0 ? maxFps : 30))
  }

  /// The client's round trip: the backlog becomes 2 x RTT, between 50 and 250 ms.
  public func setRoundTrip(millis: Int) {
    budgetSeconds = min(0.25, max(0.05, 2 * Double(millis) / 1000))
  }

  /// Bytes the transport may hold before frames are skipped.
  public var budgetBytes: Int { Int(Double(bitsPerSecond) / 8 * budgetSeconds) }

  /// Whether a frame captured [now] should be encoded and sent.
  public func admit(atMicros now: UInt64, inFlightBytes: Int) -> Bool {
    let behind = inFlightBytes > budgetBytes
    adjust(now: now, behind: behind)
    if behind { return false }
    if let last = lastAdmitted, now &- last + 2_000 < frameIntervalMicros { return false }
    lastAdmitted = now
    return true
  }

  private func adjust(now: UInt64, behind: Bool) {
    if behind {
      lastBehind = now
      if now &- lastChange >= Self.backOffMicros || lastChange == 0 {
        bitsPerSecond = max(minBitsPerSecond, Int(Double(bitsPerSecond) * 0.7))
        lastChange = now
      }
      return
    }
    let calmSince = lastBehind ?? 0
    if lastBehind != nil, now &- calmSince < Self.calmMicros { return }
    if bitsPerSecond < maxBitsPerSecond, now &- lastChange >= Self.climbMicros {
      bitsPerSecond = min(maxBitsPerSecond, Int(Double(bitsPerSecond) * 1.15))
      lastChange = now
    }
  }
}

/// Capture size: the display in points (not Retina pixels), fitted inside
/// the client's requested size (0 = no limit), even dimensions.
public enum ScreenCaptureGeometry {
  public static func size(points: (Int, Int), max limit: (Int, Int)) -> (Int, Int) {
    let w = Swift.max(2, points.0), h = Swift.max(2, points.1)
    let scale = Swift.min(1, Double(limit.0 > 0 ? limit.0 : w) / Double(w),
                          Double(limit.1 > 0 ? limit.1 : h) / Double(h))
    return (Int(Double(w) * scale) & ~1, Int(Double(h) * scale) & ~1)
  }
}
