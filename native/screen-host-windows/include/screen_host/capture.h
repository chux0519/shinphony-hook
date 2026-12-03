// DXGI Desktop Duplication of one output: changed pictures (with dirty
// rectangles), pointer position and pointer shape.
#pragma once

#include <d3d11.h>
#include <dxgi1_6.h>
#include <wrl/client.h>

#include <cstdint>
#include <vector>

namespace shs {

using Microsoft::WRL::ComPtr;

struct PointerShape {
  UINT type = 0;  // DXGI_OUTDUPL_POINTER_SHAPE_TYPE_*
  UINT width = 0, height = 0, pitch = 0;
  POINT hotspot{};
  std::vector<uint8_t> pixels;
};

struct CapturedFrame {
  bool pictureChanged = false;       // the desktop image was updated
  ID3D11Texture2D* texture = nullptr;  // our BGRA copy, valid until the next Next()
  int64_t acquiredMicros = 0;        // when AcquireNextFrame returned (QPC us)
  int64_t presentMicros = 0;         // DXGI LastPresentTime (QPC us), 0 if none
  UINT accumulatedFrames = 0;
  std::vector<RECT> dirty;           // dirty + move destination rects

  bool pointerUpdated = false;
  bool pointerVisible = false;
  POINT pointer{};
  bool shapeChanged = false;
  PointerShape shape;
};

enum class CaptureResult {
  kFrame,       // see CapturedFrame
  kTimeout,     // nothing changed
  kAccessLost,  // mode change, desktop switch: call Init again
  kUnavailable, // secure desktop (lock screen, UAC) or no access: report locked
  kError,
};

class DesktopCapture {
 public:
  HRESULT Init(ID3D11Device* device, IDXGIOutput1* output);
  CaptureResult Next(UINT timeoutMs, CapturedFrame* frame);
  ID3D11Texture2D* texture() const { return copy_.Get(); }
  int width() const { return width_; }
  int height() const { return height_; }
  DXGI_MODE_ROTATION rotation() const { return rotation_; }

 private:
  ComPtr<ID3D11Device> device_;
  ComPtr<ID3D11DeviceContext> context_;
  ComPtr<IDXGIOutputDuplication> dupl_;
  ComPtr<ID3D11Texture2D> copy_;
  std::vector<uint8_t> metadata_;
  int width_ = 0, height_ = 0;
  DXGI_MODE_ROTATION rotation_ = DXGI_MODE_ROTATION_IDENTITY;
};

}  // namespace shs
