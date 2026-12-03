import CoreMedia
import CoreVideo
import Foundation
import VideoToolbox

/// Engine C encoder: VideoToolbox, real time, no reordering, low-latency rate
/// control when the system allows it (docs/screen-protocol.md › Host behaviour).
final class ScreenVideoEncoder {
  struct Output {
    let parameterSets: [Data]?
    let data: Data
    let keyframe: Bool
    let captureMicros: UInt64
  }

  let codec: ScreenHostCodec
  /// Low-latency rate control was accepted by the system encoder.
  private(set) var lowLatency = false
  private let session: VTCompressionSession
  private let onOutput: (Output) -> Void
  private var lastFormat: CMFormatDescription?
  private var forceKeyframe = true
  private var bitsPerSecond = 4_000_000
  private var refining = false
  /// Highest QP of a refine keyframe (lower is sharper; HEVC/H.264 go to 51).
  static let refineMaxQP = 24
  /// Bitrate and rate-limit factor for that one frame, so it is not dropped.
  static let refineBoost = 8
  private let lock = NSLock()

  init(width: Int, height: Int, prefer: ScreenHostCodec = .hevc, onOutput: @escaping (Output) -> Void) throws {
    self.onOutput = onOutput
    var made: (VTCompressionSession, ScreenHostCodec)?
    var lowLatencyAccepted = false
    for codec in prefer == .hevc ? [ScreenHostCodec.hevc, .h264] : [.h264] {
      let type = codec == .hevc ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264
      for lowLatency in [true, false] {
        var spec: [CFString: Any] = [:]
        if lowLatency { spec[kVTVideoEncoderSpecification_EnableLowLatencyRateControl] = true }
        var s: VTCompressionSession?
        let status = VTCompressionSessionCreate(
          allocator: nil, width: Int32(width), height: Int32(height), codecType: type,
          encoderSpecification: spec as CFDictionary, imageBufferAttributes: nil,
          compressedDataAllocator: nil, outputCallback: nil, refcon: nil, compressionSessionOut: &s)
        if status == noErr, let s { made = (s, codec); lowLatencyAccepted = lowLatency; break }
      }
      if made != nil { break }
    }
    guard let (session, codec) = made else { throw ScreenHostProtocolError.malformed }
    self.session = session
    self.codec = codec
    self.lowLatency = lowLatencyAccepted
    VTSessionSetProperty(session, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
    VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
    VTSessionSetProperty(session, key: kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, value: 4 as CFNumber)
    VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: 60 as CFNumber)
    setBitrate(bitsPerSecond)
    VTCompressionSessionPrepareToEncodeFrames(session)
  }

  /// Average bitrate, with a hard limit of 1.5× over any one second.
  func setBitrate(_ bitsPerSecond: Int) {
    self.bitsPerSecond = bitsPerSecond
    VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate, value: bitsPerSecond as CFNumber)
    let limit = [bitsPerSecond * 3 / 16, 1] as CFArray
    VTSessionSetProperty(session, key: kVTCompressionPropertyKey_DataRateLimits, value: limit)
  }

  func requestKeyframe() {
    lock.lock(); forceKeyframe = true; lock.unlock()
  }

  /// [refine]: a keyframe of a still picture at high quality (QP capped, rate
  /// limit lifted for this one frame); the next normal frame restores both.
  func encode(_ buffer: CVPixelBuffer, captureMicros: UInt64, refine: Bool = false) {
    lock.lock()
    let key = forceKeyframe || refine
    forceKeyframe = false
    lock.unlock()
    if refine != refining {
      refining = refine
      if #available(macOS 14.0, iOS 17.0, *) {
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_MaxAllowedFrameQP,
                             value: (refine ? Self.refineMaxQP : 51) as CFNumber)
      }
      let boost = refine ? Self.refineBoost : 1
      VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate,
                           value: bitsPerSecond * boost as CFNumber)
      let limit = [bitsPerSecond * 3 / 16 * boost, 1] as CFArray
      VTSessionSetProperty(session, key: kVTCompressionPropertyKey_DataRateLimits, value: limit)
    }
    let props = key ? [kVTEncodeFrameOptionKey_ForceKeyFrame: true] as CFDictionary : nil
    let pts = CMTime(value: CMTimeValue(captureMicros), timescale: 1_000_000)
    VTCompressionSessionEncodeFrame(
      session, imageBuffer: buffer, presentationTimeStamp: pts, duration: .invalid,
      frameProperties: props, infoFlagsOut: nil
    ) { [weak self] status, _, sample in
      guard status == noErr, let sample, let self else { return }
      self.emit(sample, captureMicros: captureMicros)
    }
  }

  private func emit(_ sample: CMSampleBuffer, captureMicros: UInt64) {
    guard let block = CMSampleBufferGetDataBuffer(sample) else { return }
    var length = 0
    var pointer: UnsafeMutablePointer<CChar>?
    guard CMBlockBufferGetDataPointer(block, atOffset: 0, lengthAtOffsetOut: nil, totalLengthOut: &length,
                                      dataPointerOut: &pointer) == noErr, let pointer else { return }
    let data = Data(bytes: pointer, count: length)
    let attachments = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[CFString: Any]]
    let keyframe = !((attachments?.first?[kCMSampleAttachmentKey_NotSync] as? Bool) ?? false)
    var sets: [Data]?
    if let format = CMSampleBufferGetFormatDescription(sample) {
      lock.lock()
      let changed = lastFormat.map { !CMFormatDescriptionEqual($0, otherFormatDescription: format) } ?? true
      if changed { lastFormat = format }
      lock.unlock()
      if changed { sets = Self.parameterSets(format, codec: codec) }
    }
    onOutput(Output(parameterSets: sets, data: data, keyframe: keyframe, captureMicros: captureMicros))
  }

  static func parameterSets(_ format: CMFormatDescription, codec: ScreenHostCodec) -> [Data] {
    var count = 0
    if codec == .hevc {
      CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(format, parameterSetIndex: 0, parameterSetPointerOut: nil,
                                                         parameterSetSizeOut: nil, parameterSetCountOut: &count,
                                                         nalUnitHeaderLengthOut: nil)
    } else {
      CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, parameterSetIndex: 0, parameterSetPointerOut: nil,
                                                         parameterSetSizeOut: nil, parameterSetCountOut: &count,
                                                         nalUnitHeaderLengthOut: nil)
    }
    return (0..<count).compactMap { i in
      var p: UnsafePointer<UInt8>?
      var size = 0
      let status = codec == .hevc
        ? CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(format, parameterSetIndex: i, parameterSetPointerOut: &p,
                                                             parameterSetSizeOut: &size, parameterSetCountOut: nil,
                                                             nalUnitHeaderLengthOut: nil)
        : CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, parameterSetIndex: i, parameterSetPointerOut: &p,
                                                             parameterSetSizeOut: &size, parameterSetCountOut: nil,
                                                             nalUnitHeaderLengthOut: nil)
      guard status == noErr, let p else { return nil }
      return Data(bytes: p, count: size)
    }
  }

  func close() {
    VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: .invalid)
    VTCompressionSessionInvalidate(session)
  }
}
