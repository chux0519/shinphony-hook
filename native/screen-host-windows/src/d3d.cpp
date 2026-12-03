#include "screen_host/d3d.h"

#include <d3d10.h>

namespace shs {

HRESULT FindPrimaryDisplay(PrimaryDisplay* out) {
  ComPtr<IDXGIFactory1> factory;
  HRESULT hr = CreateDXGIFactory1(IID_PPV_ARGS(&factory));
  if (FAILED(hr)) return hr;
  ComPtr<IDXGIAdapter1> adapter;
  for (UINT a = 0; factory->EnumAdapters1(a, &adapter) != DXGI_ERROR_NOT_FOUND; ++a) {
    ComPtr<IDXGIOutput> output;
    for (UINT o = 0; adapter->EnumOutputs(o, &output) != DXGI_ERROR_NOT_FOUND; ++o) {
      DXGI_OUTPUT_DESC desc{};
      if (FAILED(output->GetDesc(&desc)) || !desc.AttachedToDesktop) continue;
      const RECT& r = desc.DesktopCoordinates;
      if (r.left <= 0 && r.top <= 0 && r.right > 0 && r.bottom > 0) {
        ComPtr<IDXGIOutput1> output1;
        hr = output.As(&output1);
        if (FAILED(hr)) return hr;
        DXGI_ADAPTER_DESC1 ad{};
        adapter->GetDesc1(&ad);
        out->adapter = adapter;
        out->output = output1;
        out->adapterName = ad.Description;
        out->desktop = r;
        return S_OK;
      }
    }
  }
  return DXGI_ERROR_NOT_FOUND;
}

HRESULT CreateVideoDevice(IDXGIAdapter1* adapter, ComPtr<ID3D11Device>* device,
                          ComPtr<ID3D11DeviceContext>* context) {
  const D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
  const UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT;
  HRESULT hr = D3D11CreateDevice(adapter, D3D_DRIVER_TYPE_UNKNOWN, nullptr, flags, levels,
                                 ARRAYSIZE(levels), D3D11_SDK_VERSION, device->ReleaseAndGetAddressOf(),
                                 nullptr, context->ReleaseAndGetAddressOf());
  if (FAILED(hr)) return hr;
  ComPtr<ID3D10Multithread> mt;
  if (SUCCEEDED(device->As(&mt))) mt->SetMultithreadProtected(TRUE);
  return S_OK;
}

namespace {
int64_t Frequency() {
  static const int64_t f = [] {
    LARGE_INTEGER v;
    QueryPerformanceFrequency(&v);
    return v.QuadPart;
  }();
  return f;
}
}  // namespace

int64_t QpcToMicros(int64_t qpc) {
  const int64_t f = Frequency();
  return (qpc / f) * 1'000'000 + (qpc % f) * 1'000'000 / f;
}

int64_t NowMicros() {
  LARGE_INTEGER v;
  QueryPerformanceCounter(&v);
  return QpcToMicros(v.QuadPart);
}

}  // namespace shs
