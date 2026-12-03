#include <cstdint>
#include <vector>

#include "check.h"
#include "screen_host/cursor.h"

namespace {

using Bytes = std::vector<uint8_t>;

uint32_t Px(const shs::CursorBitmap& b, int x, int y) {
  const uint8_t* p = &b.bgra[(static_cast<size_t>(y) * b.width + x) * 4];
  return static_cast<uint32_t>(p[0]) | (static_cast<uint32_t>(p[1]) << 8) | (static_cast<uint32_t>(p[2]) << 16) |
         (static_cast<uint32_t>(p[3]) << 24);
}

TEST(CursorColorIsCopied) {
  // 2x1, pitch 12 (padding ignored).
  Bytes px = {1, 2, 3, 255, 4, 5, 6, 128, 9, 9, 9, 9};
  auto b = shs::CursorToBgra(shs::kPointerColor, 2, 1, 12, px);
  CHECK(b.width == 2 && b.height == 1);
  CHECK(Px(b, 0, 0) == 0xFF030201u);
  CHECK(Px(b, 1, 0) == 0x80060504u);
}

TEST(CursorMonochromeMasks) {
  // 8x1 cursor: AND row then XOR row, 1 bit per pixel, pitch 1.
  // Pixels: 0 transparent (and 1, xor 0), 1 black (0, 0), 2 white (0, 1), 3 inverted (1, 1).
  Bytes px = {0b10010000, 0b00110000};
  auto b = shs::CursorToBgra(shs::kPointerMonochrome, 8, 2, 1, px);
  CHECK(b.width == 8 && b.height == 1);
  CHECK(Px(b, 0, 0) == 0x00000000u);
  CHECK(Px(b, 1, 0) == 0xFF000000u);
  CHECK(Px(b, 2, 0) == 0xFFFFFFFFu);
  CHECK(Px(b, 3, 0) == 0xFF000000u);  // inverted shown black
  CHECK(Px(b, 4, 0) == 0xFF000000u);  // and 0, xor 0 (bits beyond the first four)
}

TEST(CursorMaskedColor) {
  // Mask (alpha) 0: the color replaces the screen; 0xFF with color 0: transparent;
  // 0xFF with a color: XOR, shown as the color.
  Bytes px = {10, 20, 30, 0x00, 0, 0, 0, 0xFF, 40, 50, 60, 0xFF};
  auto b = shs::CursorToBgra(shs::kPointerMaskedColor, 3, 1, 12, px);
  CHECK(Px(b, 0, 0) == 0xFF1E140Au);
  CHECK(Px(b, 1, 0) == 0x00000000u);
  CHECK(Px(b, 2, 0) == 0xFF3C3228u);
}

TEST(CursorBadInputIsEmpty) {
  CHECK(shs::CursorToBgra(shs::kPointerColor, 4, 4, 16, Bytes(10)).bgra.empty());
  CHECK(shs::CursorToBgra(99, 1, 1, 4, Bytes(4)).bgra.empty());
}

TEST(CursorPng) {
  shs::CursorBitmap b{2, 2, Bytes(16, 0x7F)};
  const Bytes png = shs::EncodePng(b);
  CHECK(png.size() > 8);
  CHECK(png.size() > 8 && png[0] == 0x89 && png[1] == 'P' && png[2] == 'N' && png[3] == 'G');
}

}  // namespace
