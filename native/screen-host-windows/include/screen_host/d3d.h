// Direct3D 11 device on the adapter that drives the primary display.
#pragma once

#include <d3d11.h>
#include <dxgi1_6.h>
#include <wrl/client.h>

#include <string>

namespace shs {

using Microsoft::WRL::ComPtr;

struct PrimaryDisplay {
  ComPtr<IDXGIAdapter1> adapter;
  ComPtr<IDXGIOutput1> output;
  std::wstring adapterName;
  RECT desktop{};  // in desktop coordinates (physical pixels)
};

// The output whose desktop rectangle contains (0, 0), on whichever adapter
// owns it. Virtual adapters without an attached output are skipped.
HRESULT FindPrimaryDisplay(PrimaryDisplay* out);

// A device with video support (video processor, Media Foundation encoder)
// and multithread protection (the encoder uses it from its own threads).
HRESULT CreateVideoDevice(IDXGIAdapter1* adapter, ComPtr<ID3D11Device>* device,
                          ComPtr<ID3D11DeviceContext>* context);

// Microseconds from QueryPerformanceCounter.
int64_t NowMicros();
int64_t QpcToMicros(int64_t qpc);

}  // namespace shs
