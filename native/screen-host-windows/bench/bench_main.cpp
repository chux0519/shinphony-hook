// screen_host_bench: capture (DXGI Desktop Duplication) -> GPU convert/scale
// (D3D11 video processor) -> hardware encode (Media Foundation) for a few
// seconds, then one JSON line with fps, Mbit/s and latencies.
//
//   screen_host_bench [--seconds N] [--fps N] [--max WxH] [--codec auto|hevc|h264]
//                     [--mbps N] [--animate none|box|full] [--out FILE] [--dump FILE]
//
// Must run in the signed-in user's interactive desktop session (not an SSH
// session); tool/run_interactive.ps1 does that through a scheduled task.
#include <windows.h>
#include <mfapi.h>
#include <timeapi.h>

#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <string>
#include <vector>

#include "animate.h"
#include "screen_host/capture.h"
#include "screen_host/convert.h"
#include "screen_host/d3d.h"
#include "screen_host/encoder.h"
#include "screen_host/nal.h"
#include "screen_host/video_math.h"

namespace {

struct Options {
  int seconds = 10;
  int fps = 60;
  int maxW = 0, maxH = 0;
  shs::CodecPreference codec = shs::CodecPreference::kAuto;
  double mbps = 0;  // 0 = from the size
  bench::AnimateMode animate = bench::AnimateMode::kBox;
  std::string out, dump, trace;
  bool patternOnly = false;  // only show the test pattern (to load another capturer)
  int rc = eAVEncCommonRateControlMode_PeakConstrainedVBR, lowLatency = 1, qvs = -1, flush = 1, gpuSync = 0, timer1ms = 0, mfLowLatency = 1, realTime = -1;
};

bool Parse(int argc, char** argv, Options* o) {
  for (int i = 1; i < argc; ++i) {
    std::string a = argv[i];
    auto next = [&]() -> const char* { return i + 1 < argc ? argv[++i] : ""; };
    if (a == "--seconds") {
      o->seconds = std::atoi(next());
    } else if (a == "--fps") {
      o->fps = std::atoi(next());
    } else if (a == "--max") {
      if (sscanf_s(next(), "%dx%d", &o->maxW, &o->maxH) != 2) return false;
    } else if (a == "--codec") {
      std::string c = next();
      o->codec = c == "hevc" ? shs::CodecPreference::kHevc
                 : c == "h264" ? shs::CodecPreference::kH264
                               : shs::CodecPreference::kAuto;
    } else if (a == "--mbps") {
      o->mbps = std::atof(next());
    } else if (a == "--animate") {
      std::string m = next();
      o->animate = m == "none" ? bench::AnimateMode::kNone
                   : m == "full" ? bench::AnimateMode::kFull
                                 : bench::AnimateMode::kBox;
    } else if (a == "--rc") {
      o->rc = std::atoi(next());
    } else if (a == "--low-latency") {
      o->lowLatency = std::atoi(next());
    } else if (a == "--mf-low-latency") {
      o->mfLowLatency = std::atoi(next());
    } else if (a == "--realtime") {
      o->realTime = std::atoi(next());
    } else if (a == "--timer1ms") {
      o->timer1ms = std::atoi(next());
    } else if (a == "--gpu-sync") {
      o->gpuSync = std::atoi(next());
    } else if (a == "--flush") {
      o->flush = std::atoi(next());
    } else if (a == "--qvs") {
      o->qvs = std::atoi(next());
    } else if (a == "--pattern-only") {
      o->patternOnly = true;
    } else if (a == "--out") {
      o->out = next();
    } else if (a == "--trace") {
      o->trace = next();
    } else if (a == "--dump") {
      o->dump = next();
    } else {
      return false;
    }
  }
  return o->seconds > 0 && o->fps > 0 && o->fps <= 240;
}

std::string Narrow(const std::wstring& w) {
  if (w.empty()) return {};
  int n = WideCharToMultiByte(CP_UTF8, 0, w.c_str(), static_cast<int>(w.size()), nullptr, 0, nullptr, nullptr);
  std::string s(n, '\0');
  WideCharToMultiByte(CP_UTF8, 0, w.c_str(), static_cast<int>(w.size()), s.data(), n, nullptr, nullptr);
  std::string escaped;
  for (char c : s) {
    if (c == '"' || c == '\\') escaped += '\\';
    escaped += c;
  }
  return escaped;
}

struct Dist {
  std::vector<double> v;
  std::string Json() {
    double sum = 0, mx = 0;
    for (double x : v) {
      sum += x;
      if (x > mx) mx = x;
    }
    const double avg = v.empty() ? 0 : sum / v.size();
    char buf[160];
    const double p50 = shs::Percentile(v, 50), p95 = shs::Percentile(v, 95);
    std::snprintf(buf, sizeof buf, "{\"avg\":%.2f,\"p50\":%.2f,\"p95\":%.2f,\"max\":%.2f}", avg, p50, p95, mx);
    return buf;
  }
};

void Emit(const Options& o, const std::string& line) {
  std::printf("%s\n", line.c_str());
  std::fflush(stdout);
  if (!o.out.empty()) {
    FILE* f = nullptr;
    if (fopen_s(&f, o.out.c_str(), "wb") == 0 && f) {
      std::fprintf(f, "%s\n", line.c_str());
      std::fclose(f);
    }
  }
}

std::string Fail(const char* step, HRESULT hr) {
  char buf[160];
  std::snprintf(buf, sizeof buf, "{\"ok\":false,\"step\":\"%s\",\"hr\":\"0x%08lX\"}", step,
                static_cast<unsigned long>(hr));
  return buf;
}

double CpuSeconds() {
  FILETIME c, e, k, u;
  GetProcessTimes(GetCurrentProcess(), &c, &e, &k, &u);
  auto f = [](FILETIME t) { return (static_cast<double>(t.dwHighDateTime) * 4294967296.0 + t.dwLowDateTime) / 1e7; };
  return f(k) + f(u);
}

}  // namespace

int main(int argc, char** argv) {
  Options o;
  if (!Parse(argc, argv, &o)) {
    std::fprintf(stderr,
                 "usage: screen_host_bench [--seconds N] [--fps N] [--max WxH] [--codec auto|hevc|h264] "
                 "[--mbps N] [--animate none|box|full] [--out FILE] [--dump FILE]\n");
    return 2;
  }
  if (o.timer1ms) timeBeginPeriod(1);
  SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
  if (o.patternOnly) {
    bench::Animator a;
    a.Start(o.animate);
    Sleep(static_cast<DWORD>(o.seconds) * 1000);
    a.Stop();
    Emit(o, "{\"ok\":true,\"pattern\":true}");
    return 0;
  }
  CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  MFStartup(MF_VERSION, MFSTARTUP_LITE);

  shs::PrimaryDisplay display;
  HRESULT hr = shs::FindPrimaryDisplay(&display);
  if (FAILED(hr)) return Emit(o, Fail("display", hr)), 1;
  shs::ComPtr<ID3D11Device> device;
  shs::ComPtr<ID3D11DeviceContext> context;
  hr = shs::CreateVideoDevice(display.adapter.Get(), &device, &context);
  if (FAILED(hr)) return Emit(o, Fail("device", hr)), 1;

  shs::DesktopCapture capture;
  hr = capture.Init(device.Get(), display.output.Get());
  if (FAILED(hr)) return Emit(o, Fail(hr == E_ACCESSDENIED ? "capture-locked" : "capture", hr)), 1;

  const shs::Size size = shs::FitSize(capture.width(), capture.height(), o.maxW, o.maxH);
  // Engine C's size rule: about 0.1 bit per pixel per frame at 30 fps, at most 20 Mbit/s.
  uint32_t bps = o.mbps > 0 ? static_cast<uint32_t>(o.mbps * 1e6)
                            : static_cast<uint32_t>(std::min(20e6, size.width * size.height * 3.0));

  shs::VideoConverter converter;
  hr = converter.Init(device.Get(), capture.width(), capture.height(), size.width, size.height);
  if (FAILED(hr)) return Emit(o, Fail("convert", hr)), 1;
  converter.set_flush(o.flush != 0);

  std::mutex statsMu;
  Dist captureToEncoded, presentToEncoded, convertSubmitMs;
  struct Pending {
    int64_t capture;
    int64_t present;
  };
  std::vector<Pending> inflight;
  struct TraceEvent {
    int64_t at;
    char kind;  // 's' submitted, 'o' output
    int64_t capture;
  };
  std::vector<TraceEvent> traceEvents;
  uint64_t encodedFrames = 0, encodedBytes = 0, keyframes = 0, paramSetsSeen = 0;
  FILE* dump = nullptr;
  if (!o.dump.empty()) fopen_s(&dump, o.dump.c_str(), "wb");
  shs::Codec codec = shs::Codec::kH264;

  shs::MfEncoder encoder;
  shs::EncoderConfig ec;
  ec.codec = o.codec;
  ec.width = size.width;
  ec.height = size.height;
  ec.fps = o.fps;
  ec.bitsPerSecond = bps;
  ec.rateControlMode = o.rc;
  ec.lowLatency = o.lowLatency;
  ec.qualityVsSpeed = o.qvs;
  ec.mfLowLatency = o.mfLowLatency;
  ec.realTime = o.realTime;
  hr = encoder.Init(device.Get(), ec, [&](const shs::EncodedFrame& f) {
    const int64_t now = shs::NowMicros();
    auto packed = shs::PackAccessUnit(codec, f.annexB, f.size);
    std::lock_guard<std::mutex> lock(statsMu);
    ++encodedFrames;
    encodedBytes += packed.sample.size();
    if (packed.keyframe) ++keyframes;
    if (!packed.parameterSets.empty()) ++paramSetsSeen;
    captureToEncoded.v.push_back((now - f.captureMicros) / 1000.0);
    traceEvents.push_back({now, 'o', f.captureMicros});
    for (size_t i = 0; i < inflight.size(); ++i) {
      if (inflight[i].capture == f.captureMicros) {
        if (inflight[i].present) presentToEncoded.v.push_back((now - inflight[i].present) / 1000.0);
        inflight.erase(inflight.begin(), inflight.begin() + i + 1);
        break;
      }
    }
    if (dump) std::fwrite(f.annexB, 1, f.size, dump);
  });
  if (FAILED(hr)) return Emit(o, Fail("encoder", hr)), 1;
  codec = encoder.codec();

  bench::Animator animator;
  animator.Start(o.animate);
  Sleep(300);  // let the pattern window appear before measuring

  const int64_t interval = 1'000'000 / o.fps;
  const int64_t start = shs::NowMicros();
  const int64_t end = start + static_cast<int64_t>(o.seconds) * 1'000'000;
  const double cpuStart = CpuSeconds();
  uint64_t captured = 0, pointerUpdates = 0, shapes = 0, busyDrops = 0, accessLost = 0, submitted = 0;
  int64_t lastEncode = 0;
  bool pending = false, forceKey = true;
  int64_t pendingCapture = 0, pendingPresent = 0;
  shs::CapturedFrame frame;
  shs::ComPtr<ID3D11Query> gpuDone;
  while (shs::NowMicros() < end) {
    const int64_t now = shs::NowMicros();
    const int64_t wait = pending ? std::max<int64_t>(0, lastEncode + interval - now) / 1000 : 100;
    const shs::CaptureResult r = capture.Next(static_cast<UINT>(wait), &frame);
    if (r == shs::CaptureResult::kAccessLost) {
      ++accessLost;
      if (FAILED(capture.Init(device.Get(), display.output.Get()))) Sleep(100);
      forceKey = true;
      continue;
    }
    if (r == shs::CaptureResult::kUnavailable || r == shs::CaptureResult::kError) {
      Sleep(50);
      continue;
    }
    if (r == shs::CaptureResult::kFrame) {
      if (frame.pointerUpdated) ++pointerUpdates;
      if (frame.shapeChanged) ++shapes;
      if (frame.pictureChanged) {
        ++captured;
        pending = true;
        pendingCapture = frame.acquiredMicros;
        pendingPresent = frame.presentMicros;
      }
    }
    if (pending && shs::NowMicros() - lastEncode >= interval - 2000) {
      const int64_t t0 = shs::NowMicros();
      ID3D11Texture2D* nv12 = nullptr;
      if (FAILED(converter.Convert(frame.texture ? frame.texture : nullptr, &nv12))) break;
      if (o.gpuSync) {
        // Measure when the GPU finished the copy and the conversion.
        if (!gpuDone) {
          D3D11_QUERY_DESC qd{D3D11_QUERY_EVENT, 0};
          device->CreateQuery(&qd, &gpuDone);
        }
        context->End(gpuDone.Get());
        context->Flush();
        BOOL done = FALSE;
        while (context->GetData(gpuDone.Get(), &done, sizeof done, 0) != S_OK || !done) YieldProcessor();
      }
      const int64_t t1 = shs::NowMicros();
      {
        std::lock_guard<std::mutex> lock(statsMu);
        convertSubmitMs.v.push_back((t1 - t0) / 1000.0);
        inflight.push_back({pendingCapture, pendingPresent});
      }
      if (encoder.Encode(nv12, pendingCapture, forceKey, 50)) {
        ++submitted;
        std::lock_guard<std::mutex> lock(statsMu);
        traceEvents.push_back({shs::NowMicros(), 's', pendingCapture});
        forceKey = false;
      } else {
        ++busyDrops;
      }
      lastEncode = shs::NowMicros();
      pending = false;
    }
  }
  const int64_t elapsed = shs::NowMicros() - start;
  const double cpu = CpuSeconds() - cpuStart;
  animator.Stop();
  encoder.Shutdown();
  if (dump) std::fclose(dump);

  std::lock_guard<std::mutex> lock(statsMu);
  const double secs = elapsed / 1e6;
  char head[2048];
  std::snprintf(head, sizeof head,
                "{\"ok\":true,\"adapter\":\"%s\",\"encoder\":\"%s\",\"codec\":\"%s\",\"lowLatency\":%s,"
                "\"desktop\":[%d,%d],\"size\":[%d,%d],\"targetFps\":%d,\"targetMbps\":%.2f,\"seconds\":%.2f,"
                "\"captured\":%llu,\"submitted\":%llu,\"encoded\":%llu,\"busyDrops\":%llu,\"keyframes\":%llu,"
                "\"paramSetFrames\":%llu,\"pointerUpdates\":%llu,\"shapes\":%llu,\"accessLost\":%llu,"
                "\"captureFps\":%.1f,\"fps\":%.1f,\"mbps\":%.2f,\"cpuPercent\":%.1f,\"encoderError\":\"0x%08lX\",\"encoderNotes\":\"%s\",",
                Narrow(display.adapterName).c_str(), Narrow(encoder.name()).c_str(),
                codec == shs::Codec::kHevc ? "hevc" : "h264", encoder.lowLatency() ? "true" : "false",
                capture.width(), capture.height(), size.width, size.height, o.fps, bps / 1e6, secs,
                (unsigned long long)captured, (unsigned long long)submitted, (unsigned long long)encodedFrames,
                (unsigned long long)busyDrops, (unsigned long long)keyframes, (unsigned long long)paramSetsSeen,
                (unsigned long long)pointerUpdates, (unsigned long long)shapes, (unsigned long long)accessLost,
                captured / secs, encodedFrames / secs, encodedBytes * 8 / secs / 1e6, cpu / secs * 100,
                static_cast<unsigned long>(encoder.lastError()), encoder.diagnostics().c_str());
  std::string line = head;
  line += "\"captureToEncodedMs\":" + captureToEncoded.Json();
  line += ",\"presentToEncodedMs\":" + presentToEncoded.Json();
  line += ",\"convertSubmitMs\":" + convertSubmitMs.Json() + "}";
  Emit(o, line);
  if (!o.trace.empty()) {
    FILE* t = nullptr;
    if (fopen_s(&t, o.trace.c_str(), "wb") == 0 && t) {
      for (const auto& e : traceEvents) {
        std::fprintf(t, "%lld %c %lld\n", (long long)(e.at - start), e.kind, (long long)(e.capture - start));
      }
      std::fclose(t);
    }
  }
  MFShutdown();
  CoUninitialize();
  return 0;
}
