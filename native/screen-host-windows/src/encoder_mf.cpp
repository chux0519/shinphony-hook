#include "screen_host/encoder.h"

#include <codecapi.h>
#include <mferror.h>
#include <mfidl.h>
#include <strmif.h>

#include <chrono>
#include <cstdio>
#include <vector>

namespace shs {

// Receives the asynchronous MFT's events (needs input, has output, drain done)
// on a Media Foundation work queue thread and re-arms itself.
class MfEncoder::EventCallback : public IMFAsyncCallback {
 public:
  explicit EventCallback(MfEncoder* owner) : owner_(owner) {}
  STDMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
    if (riid == __uuidof(IUnknown) || riid == __uuidof(IMFAsyncCallback)) {
      *ppv = static_cast<IMFAsyncCallback*>(this);
      AddRef();
      return S_OK;
    }
    *ppv = nullptr;
    return E_NOINTERFACE;
  }
  STDMETHODIMP_(ULONG) AddRef() override { return ++refs_; }
  STDMETHODIMP_(ULONG) Release() override {
    const ULONG n = --refs_;
    if (n == 0) delete this;
    return n;
  }
  STDMETHODIMP GetParameters(DWORD*, DWORD*) override { return E_NOTIMPL; }
  STDMETHODIMP Invoke(IMFAsyncResult* result) override {
    ComPtr<IMFMediaEvent> event;
    MfEncoder* owner = owner_.load();
    if (!owner) return S_OK;
    if (FAILED(owner->events_->EndGetEvent(result, &event))) return S_OK;
    owner->OnEvent(event.Get());
    owner = owner_.load();
    if (owner && !owner->drained_) owner->events_->BeginGetEvent(this, nullptr);
    return S_OK;
  }
  void Detach() { owner_.store(nullptr); }

 private:
  std::atomic<ULONG> refs_{1};
  std::atomic<MfEncoder*> owner_;
};

namespace {

HRESULT SetUInt32(ICodecAPI* api, const GUID& key, ULONG value) {
  VARIANT v;
  VariantInit(&v);
  v.vt = VT_UI4;
  v.ulVal = value;
  return api->SetValue(&key, &v);
}

HRESULT SetBool(ICodecAPI* api, const GUID& key, bool value) {
  VARIANT v;
  VariantInit(&v);
  v.vt = VT_BOOL;
  v.boolVal = value ? VARIANT_TRUE : VARIANT_FALSE;
  return api->SetValue(&key, &v);
}

std::wstring FriendlyName(IMFActivate* activate) {
  WCHAR* name = nullptr;
  UINT32 len = 0;
  std::wstring out;
  if (SUCCEEDED(activate->GetAllocatedString(MFT_FRIENDLY_NAME_Attribute, &name, &len))) {
    out.assign(name, len);
    CoTaskMemFree(name);
  }
  return out;
}

}  // namespace

MfEncoder::MfEncoder() = default;

void MfEncoder::Note(const char* key, unsigned long value) {
  char buf[64];
  std::snprintf(buf, sizeof buf, "%s%s=0x%lX", diagnostics_.empty() ? "" : " ", key, value);
  diagnostics_ += buf;
}

MfEncoder::~MfEncoder() { Shutdown(); }

HRESULT MfEncoder::Init(ID3D11Device* device, const EncoderConfig& config, OutputFn onOutput) {
  onOutput_ = std::move(onOutput);
  frameDuration100ns_ = 10'000'000 / (config.fps > 0 ? config.fps : 30);
  bitsPerSecond_ = config.bitsPerSecond;

  std::vector<Codec> order;
  if (config.codec != CodecPreference::kH264) order.push_back(Codec::kHevc);
  if (config.codec != CodecPreference::kHevc) order.push_back(Codec::kH264);

  UINT resetToken = 0;
  HRESULT hr = MFCreateDXGIDeviceManager(&resetToken, &deviceManager_);
  if (FAILED(hr)) return hr;
  hr = deviceManager_->ResetDevice(device, resetToken);
  if (FAILED(hr)) return hr;

  // The adapter's LUID so a hardware MFT of another GPU is never chosen.
  ComPtr<IDXGIDevice> dxgiDevice;
  ComPtr<IDXGIAdapter> adapter;
  DXGI_ADAPTER_DESC adapterDesc{};
  if (SUCCEEDED(device->QueryInterface(IID_PPV_ARGS(&dxgiDevice))) &&
      SUCCEEDED(dxgiDevice->GetAdapter(&adapter))) {
    adapter->GetDesc(&adapterDesc);
  }

  hr = MF_E_TOPO_CODEC_NOT_FOUND;
  for (Codec codec : order) {
    MFT_REGISTER_TYPE_INFO in{MFMediaType_Video, MFVideoFormat_NV12};
    MFT_REGISTER_TYPE_INFO out{MFMediaType_Video,
                               codec == Codec::kHevc ? MFVideoFormat_HEVC : MFVideoFormat_H264};
    ComPtr<IMFAttributes> enumAttrs;
    MFCreateAttributes(&enumAttrs, 1);
    enumAttrs->SetBlob(MFT_ENUM_ADAPTER_LUID, reinterpret_cast<const UINT8*>(&adapterDesc.AdapterLuid),
                       sizeof(adapterDesc.AdapterLuid));
    IMFActivate** activates = nullptr;
    UINT32 count = 0;
    HRESULT e = MFTEnum2(MFT_CATEGORY_VIDEO_ENCODER, MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER,
                         &in, &out, enumAttrs.Get(), &activates, &count);
    if (FAILED(e) || count == 0) {
      e = MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER, MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER, &in, &out,
                    &activates, &count);
    }
    ComPtr<IMFTransform> mft;
    for (UINT32 i = 0; i < count; ++i) {
      if (!mft && SUCCEEDED(activates[i]->ActivateObject(IID_PPV_ARGS(&mft)))) {
        activate_ = activates[i];
        name_ = FriendlyName(activates[i]);
      }
      activates[i]->Release();
    }
    CoTaskMemFree(activates);
    if (!mft) continue;

    ComPtr<IMFAttributes> attrs;
    mft->GetAttributes(&attrs);
    UINT32 isAsync = 0;
    if (attrs && SUCCEEDED(attrs->GetUINT32(MF_TRANSFORM_ASYNC, &isAsync)) && isAsync) {
      attrs->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, TRUE);
    } else {
      hr = E_NOTIMPL;  // hardware encoders are asynchronous
      continue;
    }
    if (config.mfLowLatency >= 0) attrs->SetUINT32(MF_LOW_LATENCY, config.mfLowLatency ? TRUE : FALSE);

    e = mft->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, reinterpret_cast<ULONG_PTR>(deviceManager_.Get()));
    if (FAILED(e)) {
      hr = e;
      continue;
    }

    ComPtr<ICodecAPI> api;
    mft.As(&api);
    if (api) {
      if (config.lowLatency >= 0) {
        HRESULT ll = SetBool(api.Get(), CODECAPI_AVLowLatencyMode, config.lowLatency != 0);
        lowLatency_ = SUCCEEDED(ll) && config.lowLatency;
        Note("lowLatency", ll);
      }
      if (config.rateControlMode >= 0) {
        Note("rcMode", SetUInt32(api.Get(), CODECAPI_AVEncCommonRateControlMode,
                                 static_cast<ULONG>(config.rateControlMode)));
      }
      if (config.realTime >= 0) {
        Note("realTime", SetUInt32(api.Get(), CODECAPI_AVEncCommonRealTime, static_cast<ULONG>(config.realTime)));
      }
      if (config.qualityVsSpeed >= 0) {
        Note("qvs", SetUInt32(api.Get(), CODECAPI_AVEncCommonQualityVsSpeed,
                              static_cast<ULONG>(config.qualityVsSpeed)));
      }
      Note("meanBitRate", SetUInt32(api.Get(), CODECAPI_AVEncCommonMeanBitRate, config.bitsPerSecond));
      // At most 1.5x the average over a moment, as the macOS host.
      Note("maxBitRate", SetUInt32(api.Get(), CODECAPI_AVEncCommonMaxBitRate, config.bitsPerSecond / 2 * 3));
      Note("gop", SetUInt32(api.Get(), CODECAPI_AVEncMPVGOPSize,
                            static_cast<ULONG>(config.fps * config.keyframeSeconds)));
      Note("bframes", SetUInt32(api.Get(), CODECAPI_AVEncMPVDefaultBPictureCount, 0));
    }

    ComPtr<IMFMediaType> outType;
    MFCreateMediaType(&outType);
    outType->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
    outType->SetGUID(MF_MT_SUBTYPE, codec == Codec::kHevc ? MFVideoFormat_HEVC : MFVideoFormat_H264);
    outType->SetUINT32(MF_MT_AVG_BITRATE, config.bitsPerSecond);
    MFSetAttributeSize(outType.Get(), MF_MT_FRAME_SIZE, config.width, config.height);
    MFSetAttributeRatio(outType.Get(), MF_MT_FRAME_RATE, config.fps, 1);
    MFSetAttributeRatio(outType.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
    outType->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
    outType->SetUINT32(MF_MT_MPEG2_PROFILE,
                       codec == Codec::kHevc ? eAVEncH265VProfile_Main_420_8 : eAVEncH264VProfile_High);
    outType->SetUINT32(MF_MT_VIDEO_PRIMARIES, MFVideoPrimaries_BT709);
    outType->SetUINT32(MF_MT_TRANSFER_FUNCTION, MFVideoTransFunc_709);
    outType->SetUINT32(MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709);
    outType->SetUINT32(MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235);
    e = mft->SetOutputType(0, outType.Get(), 0);
    if (FAILED(e)) {
      hr = e;
      continue;
    }

    ComPtr<IMFMediaType> inType;
    MFCreateMediaType(&inType);
    inType->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
    inType->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12);
    MFSetAttributeSize(inType.Get(), MF_MT_FRAME_SIZE, config.width, config.height);
    MFSetAttributeRatio(inType.Get(), MF_MT_FRAME_RATE, config.fps, 1);
    MFSetAttributeRatio(inType.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
    inType->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
    e = mft->SetInputType(0, inType.Get(), 0);
    if (FAILED(e)) {
      hr = e;
      continue;
    }

    MFT_OUTPUT_STREAM_INFO osi{};
    mft->GetOutputStreamInfo(0, &osi);
    providesSamples_ = (osi.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES |
                                       MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) != 0;
    outputBufferSize_ = osi.cbSize ? osi.cbSize : static_cast<DWORD>(config.width * config.height * 3 / 2);

    hr = mft.As(&events_);
    if (FAILED(hr)) continue;
    mft_ = mft;
    codecApi_ = api;
    codec_ = codec;
    break;
  }
  if (!mft_) return FAILED(hr) ? hr : MF_E_TOPO_CODEC_NOT_FOUND;

  callback_ = new EventCallback(this);
  hr = events_->BeginGetEvent(callback_, nullptr);
  if (FAILED(hr)) return hr;
  mft_->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
  mft_->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
  started_ = true;
  if (codecApi_) {
    VARIANT v;
    VariantInit(&v);
    if (SUCCEEDED(codecApi_->GetValue(&CODECAPI_AVEncCommonRateControlMode, &v))) Note("rcModeNow", v.ulVal);
    VariantClear(&v);
    if (SUCCEEDED(codecApi_->GetValue(&CODECAPI_AVEncCommonMeanBitRate, &v))) Note("meanBitRateNow", v.ulVal);
    VariantClear(&v);
    Note("rcModeSupported", codecApi_->IsSupported(&CODECAPI_AVEncCommonRateControlMode));
  }
  return S_OK;
}

void MfEncoder::OnEvent(IMFMediaEvent* event) {
  MediaEventType type = MEUnknown;
  event->GetType(&type);
  switch (type) {
    case METransformNeedInput: {
      std::lock_guard<std::mutex> lock(mu_);
      ++inputCredits_;
      cv_.notify_all();
      break;
    }
    case METransformHaveOutput:
      PullOutput();
      break;
    case METransformDrainComplete: {
      std::lock_guard<std::mutex> lock(mu_);
      drained_ = true;
      cv_.notify_all();
      break;
    }
    default: {
      HRESULT status = S_OK;
      event->GetStatus(&status);
      if (FAILED(status)) lastError_ = status;
      if (type == MEError) {
        std::lock_guard<std::mutex> lock(mu_);
        drained_ = true;
        cv_.notify_all();
      }
      break;
    }
  }
}

void MfEncoder::PullOutput() {
  MFT_OUTPUT_DATA_BUFFER out{};
  ComPtr<IMFSample> own;
  if (!providesSamples_) {
    ComPtr<IMFMediaBuffer> buffer;
    MFCreateSample(&own);
    MFCreateMemoryBuffer(outputBufferSize_, &buffer);
    own->AddBuffer(buffer.Get());
    out.pSample = own.Get();
  }
  DWORD status = 0;
  HRESULT hr = mft_->ProcessOutput(0, 1, &out, &status);
  if (out.pEvents) out.pEvents->Release();
  if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
    ComPtr<IMFMediaType> type;
    if (SUCCEEDED(mft_->GetOutputAvailableType(0, 0, &type))) mft_->SetOutputType(0, type.Get(), 0);
    if (out.pSample && !own) out.pSample->Release();
    return;
  }
  if (FAILED(hr) || !out.pSample) {
    if (hr != MF_E_TRANSFORM_NEED_MORE_INPUT) lastError_ = hr;
    return;
  }
  ComPtr<IMFSample> sample;
  if (own) {
    sample = own;
  } else {
    sample.Attach(out.pSample);
  }
  ComPtr<IMFMediaBuffer> buffer;
  if (FAILED(sample->ConvertToContiguousBuffer(&buffer))) return;
  BYTE* data = nullptr;
  DWORD length = 0;
  if (FAILED(buffer->Lock(&data, nullptr, &length))) return;
  LONGLONG time = 0;
  sample->GetSampleTime(&time);
  EncodedFrame frame;
  frame.annexB = data;
  frame.size = length;
  frame.captureMicros = time / 10 + timeBase_;
  frame.cleanPoint = MFGetAttributeUINT32(sample.Get(), MFSampleExtension_CleanPoint, 0) != 0;
  if (onOutput_) onOutput_(frame);
  buffer->Unlock();
}

bool MfEncoder::Encode(ID3D11Texture2D* nv12, int64_t captureMicros, bool keyframe, DWORD timeoutMs) {
  {
    std::unique_lock<std::mutex> lock(mu_);
    if (!cv_.wait_for(lock, std::chrono::milliseconds(timeoutMs),
                      [&] { return inputCredits_ > 0 || drained_.load(); })) {
      return false;
    }
    if (drained_ || draining_) return false;
    --inputCredits_;
  }
  ComPtr<IMFMediaBuffer> buffer;
  HRESULT hr = MFCreateDXGISurfaceBuffer(__uuidof(ID3D11Texture2D), nv12, 0, FALSE, &buffer);
  ComPtr<IMFSample> sample;
  if (SUCCEEDED(hr)) hr = MFCreateSample(&sample);
  if (SUCCEEDED(hr)) hr = sample->AddBuffer(buffer.Get());
  if (SUCCEEDED(hr)) {
    if (timeBase_ < 0) timeBase_ = captureMicros;
    sample->SetSampleTime((captureMicros - timeBase_) * 10);
    sample->SetSampleDuration(frameDuration100ns_);
    if (keyframe && codecApi_) SetUInt32(codecApi_.Get(), CODECAPI_AVEncVideoForceKeyFrame, 1);
    hr = mft_->ProcessInput(0, sample.Get(), 0);
  }
  if (FAILED(hr)) {
    lastError_ = hr;
    std::lock_guard<std::mutex> lock(mu_);
    ++inputCredits_;  // not consumed
    return false;
  }
  return true;
}

void MfEncoder::SetRefine(bool on) {
  if (!codecApi_ || on == refining_) return;
  refining_ = on;
  const uint32_t boost = on ? 8 : 1;
  SetUInt32(codecApi_.Get(), CODECAPI_AVEncVideoMaxQP, on ? 24 : 51);
  SetUInt32(codecApi_.Get(), CODECAPI_AVEncCommonMaxBitRate, bitsPerSecond_ / 2 * 3 * boost);
  SetUInt32(codecApi_.Get(), CODECAPI_AVEncCommonMeanBitRate, bitsPerSecond_ * boost);
}

HRESULT MfEncoder::SetBitrate(uint32_t bitsPerSecond) {
  if (!codecApi_) return E_NOINTERFACE;
  bitsPerSecond_ = bitsPerSecond;
  if (refining_) return S_OK;  // applied when refine ends
  SetUInt32(codecApi_.Get(), CODECAPI_AVEncCommonMaxBitRate, bitsPerSecond / 2 * 3);
  return SetUInt32(codecApi_.Get(), CODECAPI_AVEncCommonMeanBitRate, bitsPerSecond);
}

void MfEncoder::Shutdown() {
  if (!mft_) return;
  if (started_) {
    {
      std::lock_guard<std::mutex> lock(mu_);
      draining_ = true;
    }
    mft_->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
    mft_->ProcessMessage(MFT_MESSAGE_COMMAND_DRAIN, 0);
    std::unique_lock<std::mutex> lock(mu_);
    cv_.wait_for(lock, std::chrono::seconds(2), [&] { return drained_.load(); });
    drained_ = true;
    started_ = false;
  }
  if (callback_) {
    callback_->Detach();
    callback_->Release();
    callback_ = nullptr;
  }
  ComPtr<IMFShutdown> shutdown;
  if (SUCCEEDED(mft_.As(&shutdown))) shutdown->Shutdown();
  if (activate_) activate_->ShutdownObject();
  mft_.Reset();
  events_.Reset();
  codecApi_.Reset();
  activate_.Reset();
  deviceManager_.Reset();
}

}  // namespace shs
