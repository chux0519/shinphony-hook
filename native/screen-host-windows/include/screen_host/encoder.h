// Media Foundation hardware video encoder (asynchronous MFT) fed with NV12
// D3D11 textures: HEVC when available, else H.264; low latency, no B-frames,
// constant bitrate, keyframes on request.
#pragma once

#include <d3d11.h>
#include <mfapi.h>
#include <mftransform.h>
#include <codecapi.h>
#include <strmif.h>
#include <wrl/client.h>

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>

#include "screen_host/nal.h"

namespace shs {

using Microsoft::WRL::ComPtr;

enum class CodecPreference { kAuto, kHevc, kH264 };

struct EncoderConfig {
  CodecPreference codec = CodecPreference::kAuto;
  int width = 0;
  int height = 0;
  int fps = 30;
  uint32_t bitsPerSecond = 6'000'000;
  int keyframeSeconds = 4;
  // Tuning; -1 leaves the encoder's default.
  // Peak-constrained VBR: the AMD HEVC encoder overshoots CBR about 3x when
  // low-latency mode is on, and holds this mode on target.
  int rateControlMode = eAVEncCommonRateControlMode_PeakConstrainedVBR;
  int lowLatency = 1;
  int qualityVsSpeed = -1;  // 0 fastest .. 100 best
  int mfLowLatency = 1;     // MF_LOW_LATENCY on the MFT's attributes
  int realTime = -1;        // CODECAPI_AVEncCommonRealTime
};

struct EncodedFrame {
  const uint8_t* annexB = nullptr;  // Annex B access unit as the MFT emits it
  size_t size = 0;
  int64_t captureMicros = 0;        // as given to Encode
  bool cleanPoint = false;          // MFSampleExtension_CleanPoint
};

class MfEncoder {
 public:
  using OutputFn = std::function<void(const EncodedFrame&)>;

  MfEncoder();
  ~MfEncoder();
  MfEncoder(const MfEncoder&) = delete;
  MfEncoder& operator=(const MfEncoder&) = delete;

  // Needs MFStartup. Output arrives on a Media Foundation work queue thread.
  HRESULT Init(ID3D11Device* device, const EncoderConfig& config, OutputFn onOutput);
  // Queues one picture; waits up to timeoutMs for the encoder to ask for
  // input. false = the encoder was busy and the picture was not taken.
  bool Encode(ID3D11Texture2D* nv12, int64_t captureMicros, bool keyframe, DWORD timeoutMs);
  HRESULT SetBitrate(uint32_t bitsPerSecond);
  // Refine mode: QP capped at 24 and the rate limit lifted (x8) so a still
  // picture comes out sharp; off restores both.
  void SetRefine(bool on);
  // Drains and stops; safe to call twice.
  void Shutdown();

  Codec codec() const { return codec_; }
  const std::wstring& name() const { return name_; }
  bool lowLatency() const { return lowLatency_; }
  HRESULT lastError() const { return lastError_; }
  // Settings the encoder refused or reported, for logs and the bench.
  const std::string& diagnostics() const { return diagnostics_; }

 private:
  class EventCallback;
  void OnEvent(IMFMediaEvent* event);
  void PullOutput();
  void Note(const char* key, unsigned long value);
  std::string diagnostics_;

  ComPtr<IMFTransform> mft_;
  ComPtr<IMFMediaEventGenerator> events_;
  ComPtr<ICodecAPI> codecApi_;
  ComPtr<IMFDXGIDeviceManager> deviceManager_;
  ComPtr<IMFActivate> activate_;
  EventCallback* callback_ = nullptr;
  OutputFn onOutput_;
  Codec codec_ = Codec::kH264;
  std::wstring name_;
  bool lowLatency_ = false;
  bool providesSamples_ = true;
  DWORD outputBufferSize_ = 0;
  int64_t frameDuration100ns_ = 0;
  uint32_t bitsPerSecond_ = 0;
  bool refining_ = false;
  // Sample times start at 0: the first picture's capture time.
  std::atomic<int64_t> timeBase_{-1};

  std::mutex mu_;
  std::condition_variable cv_;
  int inputCredits_ = 0;
  bool draining_ = false;
  std::atomic<bool> drained_{false};
  bool started_ = false;
  std::atomic<HRESULT> lastError_{S_OK};
};

}  // namespace shs
