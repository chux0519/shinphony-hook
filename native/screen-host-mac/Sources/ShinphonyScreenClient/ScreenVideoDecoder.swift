import CoreMedia
import CoreVideo
import Foundation
import ShinphonyScreenHost
import VideoToolbox

/// Engine C decoder: VideoToolbox into IOSurface-backed BGRA buffers.
final class ScreenVideoDecoder {
  private var session: VTDecompressionSession?
  private var format: CMVideoFormatDescription?

  /// Throws when the parameter sets are not usable.
  func configure(codec: ScreenHostCodec, parameterSets: [Data]) throws {
    invalidate()
    var made: CMFormatDescription?
    let status: OSStatus = withPointers(parameterSets) { pointers, sizes in
      codec == .hevc
        ? CMVideoFormatDescriptionCreateFromHEVCParameterSets(
          allocator: nil, parameterSetCount: parameterSets.count, parameterSetPointers: pointers,
          parameterSetSizes: sizes, nalUnitHeaderLength: 4, extensions: nil, formatDescriptionOut: &made)
        : CMVideoFormatDescriptionCreateFromH264ParameterSets(
          allocator: nil, parameterSetCount: parameterSets.count, parameterSetPointers: pointers,
          parameterSetSizes: sizes, nalUnitHeaderLength: 4, formatDescriptionOut: &made)
    }
    guard status == noErr, let made else { throw ScreenHostProtocolError.malformed }
    let attrs: [CFString: Any] = [
      kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_32BGRA,
      kCVPixelBufferIOSurfacePropertiesKey: [:] as [CFString: Any],
      kCVPixelBufferMetalCompatibilityKey: true,
    ]
    var s: VTDecompressionSession?
    guard VTDecompressionSessionCreate(allocator: nil, formatDescription: made, decoderSpecification: nil,
                                       imageBufferAttributes: attrs as CFDictionary, outputCallback: nil,
                                       decompressionSessionOut: &s) == noErr, let s
    else { throw ScreenHostProtocolError.malformed }
    format = made
    session = s
  }

  /// Decodes one sample synchronously; nil on a decode error.
  func decode(_ data: Data) -> CVPixelBuffer? {
    guard let session, let format else { return nil }
    var block: CMBlockBuffer?
    guard CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil, blockLength: data.count,
                                             blockAllocator: nil, customBlockSource: nil, offsetToData: 0,
                                             dataLength: data.count, flags: 0, blockBufferOut: &block) == noErr,
          let block else { return nil }
    let copied = data.withUnsafeBytes {
      CMBlockBufferReplaceDataBytes(with: $0.baseAddress!, blockBuffer: block, offsetIntoDestination: 0,
                                    dataLength: data.count)
    }
    guard copied == noErr else { return nil }
    var sample: CMSampleBuffer?
    var size = data.count
    guard CMSampleBufferCreateReady(allocator: nil, dataBuffer: block, formatDescription: format, sampleCount: 1,
                                    sampleTimingEntryCount: 0, sampleTimingArray: nil, sampleSizeEntryCount: 1,
                                    sampleSizeArray: &size, sampleBufferOut: &sample) == noErr, let sample
    else { return nil }
    var out: CVPixelBuffer?
    let status = VTDecompressionSessionDecodeFrame(session, sampleBuffer: sample, flags: [],
                                                   infoFlagsOut: nil) { status, _, image, _, _ in
      if status == noErr { out = image }
    }
    return status == noErr ? out : nil
  }

  func invalidate() {
    if let session { VTDecompressionSessionInvalidate(session) }
    session = nil
    format = nil
  }

  private func withPointers<R>(_ sets: [Data], _ body: ([UnsafePointer<UInt8>], [Int]) -> R) -> R {
    let copies = sets.map { [UInt8]($0) }
    let pointers = copies.map { c -> UnsafeMutablePointer<UInt8> in
      let p = UnsafeMutablePointer<UInt8>.allocate(capacity: max(1, c.count))
      p.initialize(from: c, count: c.count)
      return p
    }
    defer { pointers.forEach { $0.deallocate() } }
    return body(pointers.map { UnsafePointer($0) }, copies.map(\.count))
  }
}
