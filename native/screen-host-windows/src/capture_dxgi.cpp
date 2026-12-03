#include "screen_host/capture.h"

#include "screen_host/d3d.h"

namespace shs {

HRESULT DesktopCapture::Init(ID3D11Device* device, IDXGIOutput1* output) {
  dupl_.Reset();
  copy_.Reset();
  device_ = device;
  device->GetImmediateContext(context_.ReleaseAndGetAddressOf());

  // Duplication follows the thread's desktop: attach to the input desktop
  // first. On the secure desktop (lock screen, UAC) a user process cannot.
  HDESK desk = OpenInputDesktop(0, FALSE, GENERIC_ALL);
  if (!desk) return E_ACCESSDENIED;
  const BOOL attached = SetThreadDesktop(desk);
  CloseDesktop(desk);
  if (!attached) return E_ACCESSDENIED;

  HRESULT hr = E_NOINTERFACE;
  ComPtr<IDXGIOutput5> output5;
  if (SUCCEEDED(output->QueryInterface(IID_PPV_ARGS(&output5)))) {
    const DXGI_FORMAT formats[] = {DXGI_FORMAT_B8G8R8A8_UNORM};
    hr = output5->DuplicateOutput1(device, 0, ARRAYSIZE(formats), formats, &dupl_);
  }
  if (FAILED(hr)) hr = output->DuplicateOutput(device, &dupl_);
  if (FAILED(hr)) return hr;

  DXGI_OUTDUPL_DESC desc{};
  dupl_->GetDesc(&desc);
  rotation_ = desc.Rotation;
  width_ = static_cast<int>(desc.ModeDesc.Width);
  height_ = static_cast<int>(desc.ModeDesc.Height);
  if (rotation_ == DXGI_MODE_ROTATION_ROTATE90 || rotation_ == DXGI_MODE_ROTATION_ROTATE270) {
    std::swap(width_, height_);
  }

  D3D11_TEXTURE2D_DESC td{};
  td.Width = desc.ModeDesc.Width;
  td.Height = desc.ModeDesc.Height;
  td.MipLevels = 1;
  td.ArraySize = 1;
  td.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
  td.SampleDesc.Count = 1;
  td.Usage = D3D11_USAGE_DEFAULT;
  td.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
  return device->CreateTexture2D(&td, nullptr, &copy_);
}

CaptureResult DesktopCapture::Next(UINT timeoutMs, CapturedFrame* frame) {
  frame->pictureChanged = false;
  frame->pointerUpdated = false;
  frame->shapeChanged = false;
  frame->dirty.clear();
  frame->texture = copy_.Get();
  if (!dupl_) return CaptureResult::kAccessLost;

  DXGI_OUTDUPL_FRAME_INFO info{};
  ComPtr<IDXGIResource> resource;
  HRESULT hr = dupl_->AcquireNextFrame(timeoutMs, &info, &resource);
  if (hr == DXGI_ERROR_WAIT_TIMEOUT) return CaptureResult::kTimeout;
  if (hr == DXGI_ERROR_ACCESS_LOST || hr == DXGI_ERROR_INVALID_CALL) {
    dupl_.Reset();
    return CaptureResult::kAccessLost;
  }
  if (hr == E_ACCESSDENIED) return CaptureResult::kUnavailable;
  if (FAILED(hr)) return CaptureResult::kError;

  frame->acquiredMicros = NowMicros();
  frame->presentMicros = info.LastPresentTime.QuadPart ? QpcToMicros(info.LastPresentTime.QuadPart) : 0;
  frame->accumulatedFrames = info.AccumulatedFrames;

  if (info.LastPresentTime.QuadPart != 0 && info.AccumulatedFrames > 0) {
    frame->pictureChanged = true;
    if (info.TotalMetadataBufferSize > 0) {
      metadata_.resize(info.TotalMetadataBufferSize);
      UINT used = 0;
      if (SUCCEEDED(dupl_->GetFrameMoveRects(static_cast<UINT>(metadata_.size()),
                                             reinterpret_cast<DXGI_OUTDUPL_MOVE_RECT*>(metadata_.data()),
                                             &used))) {
        auto* moves = reinterpret_cast<DXGI_OUTDUPL_MOVE_RECT*>(metadata_.data());
        for (UINT i = 0; i < used / sizeof(DXGI_OUTDUPL_MOVE_RECT); ++i) {
          frame->dirty.push_back(moves[i].DestinationRect);
        }
      }
      if (SUCCEEDED(dupl_->GetFrameDirtyRects(static_cast<UINT>(metadata_.size()),
                                              reinterpret_cast<RECT*>(metadata_.data()), &used))) {
        auto* rects = reinterpret_cast<RECT*>(metadata_.data());
        for (UINT i = 0; i < used / sizeof(RECT); ++i) frame->dirty.push_back(rects[i]);
      }
    }
    ComPtr<ID3D11Texture2D> desktop;
    if (SUCCEEDED(resource.As(&desktop))) context_->CopyResource(copy_.Get(), desktop.Get());
  }

  if (info.LastMouseUpdateTime.QuadPart != 0) {
    frame->pointerUpdated = true;
    frame->pointerVisible = info.PointerPosition.Visible != FALSE;
    frame->pointer = info.PointerPosition.Position;
  }
  if (info.PointerShapeBufferSize > 0) {
    frame->shape.pixels.resize(info.PointerShapeBufferSize);
    UINT used = 0;
    DXGI_OUTDUPL_POINTER_SHAPE_INFO si{};
    if (SUCCEEDED(dupl_->GetFramePointerShape(info.PointerShapeBufferSize, frame->shape.pixels.data(),
                                              &used, &si))) {
      frame->shapeChanged = true;
      frame->shape.pixels.resize(used);
      frame->shape.type = si.Type;
      frame->shape.width = si.Width;
      frame->shape.height = si.Height;
      frame->shape.pitch = si.Pitch;
      frame->shape.hotspot = si.HotSpot;
    }
  }
  dupl_->ReleaseFrame();
  return CaptureResult::kFrame;
}

}  // namespace shs
