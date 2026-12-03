#include "screen_host/cursor.h"

#include <windows.h>
#include <wincodec.h>
#include <wrl/client.h>

namespace shs {

using Microsoft::WRL::ComPtr;

CursorBitmap CursorToBgra(unsigned type, int width, int height, int pitch, const std::vector<uint8_t>& px) {
  CursorBitmap out;
  if (width <= 0 || height <= 0 || pitch <= 0 || width > 1024 || height > 2048) return out;
  const int h = type == kPointerMonochrome ? height / 2 : height;
  if (h <= 0) return out;
  const size_t need = static_cast<size_t>(pitch) * static_cast<size_t>(height);
  if (px.size() < need) return out;
  if (type == kPointerMonochrome && pitch * 8 < width) return out;
  if ((type == kPointerColor || type == kPointerMaskedColor) && pitch < width * 4) return out;
  if (type != kPointerMonochrome && type != kPointerColor && type != kPointerMaskedColor) return out;

  out.width = width;
  out.height = h;
  out.bgra.assign(static_cast<size_t>(width) * h * 4, 0);
  for (int y = 0; y < h; ++y) {
    for (int x = 0; x < width; ++x) {
      uint8_t* d = &out.bgra[(static_cast<size_t>(y) * width + x) * 4];
      if (type == kPointerMonochrome) {
        const uint8_t bit = static_cast<uint8_t>(0x80 >> (x % 8));
        const bool andBit = (px[static_cast<size_t>(y) * pitch + x / 8] & bit) != 0;
        const bool xorBit = (px[static_cast<size_t>(y + h) * pitch + x / 8] & bit) != 0;
        if (andBit && !xorBit) continue;  // transparent
        const uint8_t v = (!andBit && xorBit) ? 0xFF : 0x00;  // white, else black (inverted shown black)
        d[0] = d[1] = d[2] = v;
        d[3] = 0xFF;
      } else {
        const uint8_t* s = &px[static_cast<size_t>(y) * pitch + static_cast<size_t>(x) * 4];
        if (type == kPointerColor) {
          d[0] = s[0], d[1] = s[1], d[2] = s[2], d[3] = s[3];
        } else {
          // Masked color: alpha 0 replaces the screen; 0xFF XORs it (shown as
          // the color, or nothing when the color is black).
          if (s[3] == 0xFF && s[0] == 0 && s[1] == 0 && s[2] == 0) continue;
          d[0] = s[0], d[1] = s[1], d[2] = s[2], d[3] = 0xFF;
        }
      }
    }
  }
  return out;
}

std::vector<uint8_t> EncodePng(const CursorBitmap& b) {
  std::vector<uint8_t> out;
  if (b.width <= 0 || b.height <= 0 || b.bgra.size() != static_cast<size_t>(b.width) * b.height * 4) return out;
  const HRESULT co = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  {
    ComPtr<IWICImagingFactory> factory;
    ComPtr<IWICBitmap> bitmap;
    ComPtr<IStream> stream;
    ComPtr<IWICBitmapEncoder> encoder;
    ComPtr<IWICBitmapFrameEncode> frame;
    WICPixelFormatGUID format = GUID_WICPixelFormat32bppBGRA;
    bool ok = SUCCEEDED(CoCreateInstance(CLSID_WICImagingFactory, nullptr, CLSCTX_INPROC_SERVER,
                                         IID_PPV_ARGS(&factory))) &&
              SUCCEEDED(factory->CreateBitmapFromMemory(
                  static_cast<UINT>(b.width), static_cast<UINT>(b.height), GUID_WICPixelFormat32bppBGRA,
                  static_cast<UINT>(b.width * 4), static_cast<UINT>(b.bgra.size()),
                  const_cast<BYTE*>(b.bgra.data()), &bitmap)) &&
              SUCCEEDED(CreateStreamOnHGlobal(nullptr, TRUE, &stream)) &&
              SUCCEEDED(factory->CreateEncoder(GUID_ContainerFormatPng, nullptr, &encoder)) &&
              SUCCEEDED(encoder->Initialize(stream.Get(), WICBitmapEncoderNoCache)) &&
              SUCCEEDED(encoder->CreateNewFrame(&frame, nullptr)) && SUCCEEDED(frame->Initialize(nullptr)) &&
              SUCCEEDED(frame->SetSize(static_cast<UINT>(b.width), static_cast<UINT>(b.height))) &&
              SUCCEEDED(frame->SetPixelFormat(&format)) && SUCCEEDED(frame->WriteSource(bitmap.Get(), nullptr)) &&
              SUCCEEDED(frame->Commit()) && SUCCEEDED(encoder->Commit());
    HGLOBAL mem = nullptr;
    if (ok && SUCCEEDED(GetHGlobalFromStream(stream.Get(), &mem))) {
      STATSTG st{};
      stream->Stat(&st, STATFLAG_NONAME);
      const auto* p = static_cast<const uint8_t*>(GlobalLock(mem));
      if (p) {
        out.assign(p, p + st.cbSize.QuadPart);
        GlobalUnlock(mem);
      }
    }
  }
  if (SUCCEEDED(co)) CoUninitialize();
  return out;
}

}  // namespace shs
