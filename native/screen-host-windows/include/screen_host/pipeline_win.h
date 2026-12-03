// The Windows video pipeline for a session: Desktop Duplication of the
// primary display -> D3D11 video processor -> Media Foundation hardware
// encoder, on its own capture thread, plus the SendInput sink that uses the
// same display geometry.
#pragma once

#include <atomic>
#include <memory>
#include <mutex>
#include <thread>

#include "screen_host/capture.h"
#include "screen_host/convert.h"
#include "screen_host/d3d.h"
#include "screen_host/encoder.h"
#include "screen_host/input_win.h"
#include "screen_host/server_win.h"

namespace shs {

// The current session's desktop: locked when its WTS lock state says so,
// else secure (UAC or another secure desktop).
DesktopState NotActiveDesktopState();

class DxgiPipeline : public VideoPipeline {
 public:
  explicit DxgiPipeline(PipelineEvents events, CodecPreference codec = CodecPreference::kAuto);
  ~DxgiPipeline() override;

  VideoStart Start(int maxWidth, int maxHeight, int64_t bitsPerSecond, int fps) override;
  void Stop() override;
  void RequestKeyframe() override { forceKeyframe_ = true; }
  void SetRate(int64_t bitsPerSecond, int fps) override;
  void Refine() override { refineRequested_ = true; }

  // For input: the captured display and the video size (thread-safe).
  void Geometry(DisplayGeometry* display, int* videoW, int* videoH);

 private:
  void Loop();
  bool OpenCapture();  // false: not available (secure desktop)
  void Encode(int64_t captureMicros, bool keyframe, bool refine);
  void OnEncoded(const EncodedFrame& f);
  void ReportCursor(const CapturedFrame& frame);

  PipelineEvents events_;
  CodecPreference codecPref_;
  PrimaryDisplay display_;
  ComPtr<ID3D11Device> device_;
  ComPtr<ID3D11DeviceContext> context_;
  DesktopCapture capture_;
  VideoConverter converter_;
  std::unique_ptr<MfEncoder> encoder_;
  Codec codec_ = Codec::kHevc;
  bool mfStarted_ = false;

  std::mutex geoMu_;
  DisplayGeometry geometry_{};
  int videoW_ = 0, videoH_ = 0, desktopW_ = 0, desktopH_ = 0;

  std::thread thread_;
  std::atomic<bool> stop_{false};
  std::atomic<bool> forceKeyframe_{true};
  std::atomic<bool> refineRequested_{false};
  std::atomic<int64_t> refineCapture_{-1};
  int64_t lastCaptureMicros_ = 0;
  bool active_ = false;
  DesktopState reported_ = DesktopState::kActive;
};

class WinInputSink : public InputSink {
 public:
  explicit WinInputSink(DxgiPipeline* pipeline) : pipeline_(pipeline) {}
  void Pointer(int x, int y, uint8_t buttons) override;
  void Scroll(int x, int y, int dx, int dy) override;
  void Key(uint32_t keysym, bool down) override { injector_.Key(keysym, down); }
  void Text(const std::string& utf8) override { injector_.Text(utf8); }
  void Clipboard(const std::string& utf8) override { SetClipboardText(utf8); }
  void ReleaseAll() override { injector_.ReleaseAll(); }

 private:
  void UpdateGeometry();
  DxgiPipeline* pipeline_;
  InputInjector injector_;
};

// The factory ScreenServer needs: a DxgiPipeline and a WinInputSink per session.
ScreenServer::DepsFactory WindowsSessionDeps(CodecPreference codec = CodecPreference::kAuto);

}  // namespace shs
