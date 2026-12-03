#include "screen_host/pipeline_win.h"

#include <mfapi.h>
#include <wtsapi32.h>

#include <algorithm>

#include "screen_host/cursor.h"
#include "screen_host/nal.h"
#include "screen_host/video_math.h"

namespace shs {

PipelineCounters& GlobalPipelineCounters() {
  static PipelineCounters c;
  return c;
}

DesktopState CurrentDesktopState() {
  bool locked = false;
  WTSINFOEXW* info = nullptr;
  DWORD bytes = 0;
  if (WTSQuerySessionInformationW(WTS_CURRENT_SERVER_HANDLE, WTS_CURRENT_SESSION, WTSSessionInfoEx,
                                  reinterpret_cast<LPWSTR*>(&info), &bytes) &&
      info) {
    locked = info->Level == 1 && info->Data.WTSInfoExLevel1.SessionFlags == WTS_SESSIONSTATE_LOCK;
    WTSFreeMemory(info);
  }
  bool isDefault = false;
  if (HDESK desk = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS)) {
    wchar_t name[64] = {};
    DWORD needed = 0;
    isDefault = GetUserObjectInformationW(desk, UOI_NAME, name, sizeof name, &needed) && _wcsicmp(name, L"Default") == 0;
    CloseDesktop(desk);
  }
  return DesktopFrom(locked, isDefault);
}

DxgiPipeline::DxgiPipeline(PipelineEvents events, CodecPreference codec)
    : events_(std::move(events)), codecPref_(codec) {}

DxgiPipeline::~DxgiPipeline() { Stop(); }

VideoStart DxgiPipeline::Start(int maxWidth, int maxHeight, int64_t bitsPerSecond, int fps) {
  Stop();
  VideoStart out;
  if (!mfStarted_) {
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    mfStarted_ = SUCCEEDED(MFStartup(MF_VERSION, MFSTARTUP_LITE));
  }
  HRESULT hr = FindPrimaryDisplay(&display_);
  if (SUCCEEDED(hr)) hr = CreateVideoDevice(display_.adapter.Get(), &device_, &context_);
  if (FAILED(hr)) {
    out.error = "no display";
    return out;
  }
  active_ = CurrentDesktopState() == DesktopState::kActive && OpenCapture();
  desktopW_ = display_.desktop.right - display_.desktop.left;
  desktopH_ = display_.desktop.bottom - display_.desktop.top;
  if (active_) {
    desktopW_ = capture_.width();
    desktopH_ = capture_.height();
  }
  const Size size = FitSize(desktopW_, desktopH_, maxWidth, maxHeight);
  if (FAILED(converter_.Init(device_.Get(), desktopW_, desktopH_, size.width, size.height))) {
    out.error = "video processor";
    return out;
  }
  {
    std::lock_guard<std::mutex> lock(geoMu_);
    videoW_ = size.width;
    videoH_ = size.height;
  }
  encoderFps_ = wantFps_ = fps > 0 ? fps : 30;
  bitsPerSecond_ = bitsPerSecond;
  if (!MakeEncoder()) {
    out.error = "no hardware video encoder";
    return out;
  }
  {
    std::lock_guard<std::mutex> lock(geoMu_);
    geometry_.left = display_.desktop.left;
    geometry_.top = display_.desktop.top;
    geometry_.width = desktopW_;
    geometry_.height = desktopH_;
    geometry_.virtualLeft = GetSystemMetrics(SM_XVIRTUALSCREEN);
    geometry_.virtualTop = GetSystemMetrics(SM_YVIRTUALSCREEN);
    geometry_.virtualWidth = GetSystemMetrics(SM_CXVIRTUALSCREEN);
    geometry_.virtualHeight = GetSystemMetrics(SM_CYVIRTUALSCREEN);
  }
  forceKeyframe_ = true;
  refineRequested_ = false;
  stop_ = false;
  reported_ = DesktopState::kActive;
  thread_ = std::thread([this] { Loop(); });
  out.ok = true;
  out.width = size.width;
  out.height = size.height;
  out.codec = codec_;
  out.lowLatency = encoder_->lowLatency();
  return out;
}

void DxgiPipeline::Stop() {
  stop_ = true;
  if (thread_.joinable()) thread_.join();
  if (encoder_) {
    encoder_->Shutdown();
    encoder_.reset();
  }
}

bool DxgiPipeline::MakeEncoder() {
  if (encoder_) encoder_->Shutdown();
  encoder_ = std::make_unique<MfEncoder>();
  EncoderConfig ec;
  ec.codec = codecPref_;
  {
    std::lock_guard<std::mutex> lock(geoMu_);
    ec.width = videoW_;
    ec.height = videoH_;
  }
  ec.fps = encoderFps_;
  ec.bitsPerSecond = static_cast<uint32_t>(bitsPerSecond_.load());
  if (FAILED(encoder_->Init(device_.Get(), ec, [this](const EncodedFrame& f) { OnEncoded(f); }))) {
    encoder_.reset();
    return false;
  }
  codec_ = encoder_->codec();
  return true;
}

void DxgiPipeline::SetRate(int64_t bitsPerSecond, int fps) {
  bitsPerSecond_ = bitsPerSecond;
  wantFps_ = fps > 0 ? fps : 30;  // the capture thread makes a new encoder when it differs
  if (encoder_) encoder_->SetBitrate(static_cast<uint32_t>(bitsPerSecond));
}

void DxgiPipeline::Geometry(DisplayGeometry* display, int* videoW, int* videoH) {
  std::lock_guard<std::mutex> lock(geoMu_);
  *display = geometry_;
  *videoW = videoW_;
  *videoH = videoH_;
}

bool DxgiPipeline::OpenCapture() {
  return SUCCEEDED(capture_.Init(device_.Get(), display_.output.Get()));
}

void DxgiPipeline::Encode(int64_t captureMicros, bool keyframe, bool refine) {
  PipelineCounters& c = GlobalPipelineCounters();
  ID3D11Texture2D* nv12 = nullptr;
  const int64_t t0 = NowMicros();
  if (!capture_.texture() || FAILED(converter_.Convert(capture_.texture(), &nv12))) return;
  const int64_t t1 = NowMicros();
  c.convertMicros += t1 - t0;
  // Media Foundation needs increasing sample times.
  captureMicros = std::max(captureMicros, lastCaptureMicros_ + 1);
  if (refine) {
    encoder_->SetRefine(true);
    refineCapture_ = captureMicros;
  }
  const bool taken = encoder_->Encode(nv12, captureMicros, keyframe || refine, 100);
  c.encodeWaitMicros += NowMicros() - t1;
  if (taken) {
    ++c.encoded;
    lastCaptureMicros_ = captureMicros;
  } else {
    ++c.encoderBusy;
  }
  if (!taken && refine) {
    encoder_->SetRefine(false);
    refineCapture_ = -1;
  }
}

void DxgiPipeline::OnEncoded(const EncodedFrame& f) {
  PackedAccessUnit packed = PackAccessUnit(codec_, f.annexB, f.size);
  EncodedUnit u;
  u.captureMicros = f.captureMicros;
  u.encodedMicros = NowMicros();
  u.keyframe = packed.keyframe;
  u.parameterSets = std::move(packed.parameterSets);
  u.sample = std::move(packed.sample);
  ++GlobalPipelineCounters().outputs;
  GlobalPipelineCounters().encodeMicros += u.encodedMicros - f.captureMicros;
  if (f.captureMicros == refineCapture_.load()) {
    u.refine = true;
    refineCapture_ = -1;
    encoder_->SetRefine(false);
  }
  if (events_.frame) events_.frame(std::move(u));
}

void DxgiPipeline::ReportCursor(const CapturedFrame& frame) {
  int vw, vh;
  {
    std::lock_guard<std::mutex> lock(geoMu_);
    vw = videoW_;
    vh = videoH_;
  }
  if (desktopW_ <= 0 || desktopH_ <= 0) return;
  if (frame.pointerUpdated && events_.cursor) {
    const int x = static_cast<int>(static_cast<int64_t>(frame.pointer.x) * vw / desktopW_);
    const int y = static_cast<int>(static_cast<int64_t>(frame.pointer.y) * vh / desktopH_);
    events_.cursor(std::clamp(x, 0, vw), std::clamp(y, 0, vh), frame.pointerVisible);
  }
  if (frame.shapeChanged && events_.cursorImage) {
    const CursorBitmap bmp = CursorToBgra(frame.shape.type, static_cast<int>(frame.shape.width),
                                          static_cast<int>(frame.shape.height), static_cast<int>(frame.shape.pitch),
                                          frame.shape.pixels);
    std::vector<uint8_t> png = EncodePng(bmp);
    if (png.empty()) return;
    const auto scale = [](int v, int num, int den) { return std::max(1, static_cast<int>(int64_t{v} * num / den)); };
    events_.cursorImage(static_cast<int>(int64_t{frame.shape.hotspot.x} * vw / desktopW_),
                        static_cast<int>(int64_t{frame.shape.hotspot.y} * vh / desktopH_), scale(bmp.width, vw, desktopW_),
                        scale(bmp.height, vh, desktopH_), std::move(png));
  }
}

void DxgiPipeline::Loop() {
  CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  // The capture thread must use the input desktop; a secure desktop is polled.
  CapturedFrame frame;
  bool pending = false;  // a changed picture not encoded yet (rate said wait)
  int64_t pendingCapture = 0;
  bool havePicture = false;
  auto report = [&](DesktopState s) {
    if (s != reported_) {
      reported_ = s;
      if (events_.desktop) events_.desktop(s);
    }
  };
  if (!active_) report(CurrentDesktopState());
  while (!stop_) {
    if (!active_) {
      const DesktopState now = CurrentDesktopState();
      if (now == DesktopState::kActive && OpenCapture()) {
        active_ = true;
        forceKeyframe_ = true;
        havePicture = false;
        lastDesktopCheck_ = NowMicros();
        report(DesktopState::kActive);
      } else {
        report(now == DesktopState::kActive ? DesktopState::kSecure : now);
        Sleep(250);
        continue;
      }
    }
    // An administrator's window in front blocks our input (UIPI): tell the
    // client when that changes.
    if (NowMicros() - lastInputCheck_ >= 500'000) {
      lastInputCheck_ = NowMicros();
      const bool blocked = ForegroundBlocksInjection();
      if (blocked != inputBlocked_) {
        inputBlocked_ = blocked;
        if (events_.inputBlocked) events_.inputBlocked(blocked);
      }
    }
    // A lock may keep Desktop Duplication alive (no new frames): look again
    // every 250 ms.
    if (NowMicros() - lastDesktopCheck_ >= 250'000) {
      lastDesktopCheck_ = NowMicros();
      const DesktopState now = CurrentDesktopState();
      if (now != DesktopState::kActive) {
        active_ = false;
        pending = false;
        report(now);
        continue;
      }
    }
    if (wantFps_ != encoderFps_) {
      encoderFps_ = wantFps_.load();
      refineCapture_ = -1;
      if (!MakeEncoder()) {
        Sleep(100);
        continue;
      }
      forceKeyframe_ = true;
    }
    if (!encoder_) {
      Sleep(50);
      continue;
    }
    if (refineRequested_.exchange(false) && havePicture) {
      Encode(NowMicros(), true, true);
      continue;
    }
    const int64_t a0 = NowMicros();
    const CaptureResult r = capture_.Next(pending ? 5 : 50, &frame);
    GlobalPipelineCounters().acquireWaitMicros += NowMicros() - a0;
    if (r == CaptureResult::kAccessLost || r == CaptureResult::kUnavailable) {
      if (OpenCapture()) {
        forceKeyframe_ = true;  // a mode change or a desktop switch we can follow
      } else {
        active_ = false;
        pending = false;
        const DesktopState now = CurrentDesktopState();
        report(now == DesktopState::kActive ? DesktopState::kSecure : now);
      }
      continue;
    }
    if (r == CaptureResult::kError) {
      Sleep(10);
      continue;
    }
    if (r == CaptureResult::kFrame) {
      ++GlobalPipelineCounters().acquired;
      ReportCursor(frame);
      if (frame.pictureChanged) {
        ++GlobalPipelineCounters().pictures;
        if (pending) ++GlobalPipelineCounters().heldBack;  // the previous one was never sent
        std::vector<Rect> rects;
        rects.reserve(frame.dirty.size());
        for (const RECT& d : frame.dirty) rects.push_back({d.left, d.top, d.right, d.bottom});
        if (events_.picture) events_.picture(ChangedRowShare(rects, capture_.height()));
        havePicture = true;
        pending = true;
        pendingCapture = frame.acquiredMicros;
      }
    }
    if (pending && (!events_.admit || events_.admit(std::max(pendingCapture, NowMicros())))) {
      pending = false;
      Encode(pendingCapture, forceKeyframe_.exchange(false), false);
    } else if (!pending && forceKeyframe_ && havePicture && (!events_.admit || events_.admit(NowMicros()))) {
      // A keyframe request with a still screen: send the current picture.
      Encode(NowMicros(), forceKeyframe_.exchange(false), false);
    }
  }
  CoUninitialize();
}

void WinInputSink::UpdateGeometry() {
  DisplayGeometry g;
  int w = 0, h = 0;
  pipeline_->Geometry(&g, &w, &h);
  injector_.SetGeometry(g, w, h);
}

void WinInputSink::Pointer(int x, int y, uint8_t buttons) {
  ++GlobalPipelineCounters().inputCalls;
  UpdateGeometry();
  injector_.Pointer(x, y, buttons);
}

void WinInputSink::Scroll(int x, int y, int dx, int dy) {
  ++GlobalPipelineCounters().inputCalls;
  UpdateGeometry();
  injector_.Scroll(x, y, dx, dy);
}

ScreenServer::DepsFactory WindowsSessionDeps(CodecPreference codec) {
  return [codec](const PipelineEvents& events) {
    auto video = std::make_unique<DxgiPipeline>(events, codec);
    auto input = std::make_unique<WinInputSink>(video.get());
    return SessionDeps{std::move(video), std::move(input)};
  };
}

}  // namespace shs
