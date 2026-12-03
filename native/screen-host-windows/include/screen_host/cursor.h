// Pointer shapes from Desktop Duplication as straight-alpha BGRA, and PNG
// encoding (WIC) for CursorImage.
#pragma once

#include <cstdint>
#include <vector>

namespace shs {

// DXGI_OUTDUPL_POINTER_SHAPE_TYPE values.
constexpr unsigned kPointerMonochrome = 1;
constexpr unsigned kPointerColor = 2;
constexpr unsigned kPointerMaskedColor = 4;

struct CursorBitmap {
  int width = 0, height = 0;
  std::vector<uint8_t> bgra;  // width * height * 4, straight alpha
};

// height is the shape's height as DXGI reports it (twice the cursor for
// monochrome: AND mask then XOR mask). Empty bgra on bad input.
CursorBitmap CursorToBgra(unsigned type, int width, int height, int pitch, const std::vector<uint8_t>& pixels);

// PNG bytes; empty on failure. Needs COM initialized on this thread.
std::vector<uint8_t> EncodePng(const CursorBitmap& bitmap);

}  // namespace shs
