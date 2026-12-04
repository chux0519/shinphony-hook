#include <string>
#include <vector>

#include "check.h"
#include "screen_host/input_map.h"

namespace {

using shs::KeyAction;

TEST(InputKeysymNamedKeys) {
  auto k = shs::MapKeysym(0xff0d);  // Return
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x1C && !k.extended);
  k = shs::MapKeysym(0xff51);  // Left: E0 4B
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x4B && k.extended);
  k = shs::MapKeysym(0xffff);  // Delete: E0 53
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x53 && k.extended);
  k = shs::MapKeysym(0xff08);  // BackSpace
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x0E);
  k = shs::MapKeysym(0xffbe);  // F1
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x3B);
  k = shs::MapKeysym(0xffc9);  // F12
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x58);
  k = shs::MapKeysym(0xffe3);  // Control_L
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x1D && !k.extended);
  k = shs::MapKeysym(0xffe4);  // Control_R: E0 1D
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x1D && k.extended);
  k = shs::MapKeysym(0xffeb);  // Super_L -> left Windows key E0 5B
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x5B && k.extended);
  k = shs::MapKeysym(0xffe9);  // Alt_L
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x38 && !k.extended);
  k = shs::MapKeysym(0x20);  // space
  CHECK(k.kind == KeyAction::kScan && k.scan == 0x39);
}

TEST(InputKeysymLettersDigitsPunctuationArePositional) {
  CHECK(shs::MapKeysym('a').scan == 0x1E && shs::MapKeysym('A').scan == 0x1E);
  CHECK(shs::MapKeysym('q').scan == 0x10 && shs::MapKeysym('z').scan == 0x2C);
  CHECK(shs::MapKeysym('m').scan == 0x32);
  CHECK(shs::MapKeysym('1').scan == 0x02 && shs::MapKeysym('0').scan == 0x0B);
  CHECK(shs::MapKeysym('-').scan == 0x0C && shs::MapKeysym('=').scan == 0x0D);
  CHECK(shs::MapKeysym('[').scan == 0x1A && shs::MapKeysym(']').scan == 0x1B);
  CHECK(shs::MapKeysym('\\').scan == 0x2B && shs::MapKeysym(';').scan == 0x27);
  CHECK(shs::MapKeysym('\'').scan == 0x28 && shs::MapKeysym('`').scan == 0x29);
  CHECK(shs::MapKeysym(',').scan == 0x33 && shs::MapKeysym('.').scan == 0x34 && shs::MapKeysym('/').scan == 0x35);
}

TEST(InputKeysymCharacters) {
  auto k = shs::MapKeysym('!');  // no plain key: typed as the character
  CHECK(k.kind == KeyAction::kUnicode && k.text == std::u16string(u"!"));
  k = shs::MapKeysym(0xe9);  // eacute (Latin-1)
  CHECK(k.kind == KeyAction::kUnicode && k.text == std::u16string(u"é"));
  k = shs::MapKeysym(0x01000000 + 0x65e5);  // U+65E5
  CHECK(k.kind == KeyAction::kUnicode && k.text == std::u16string(u"日"));
  k = shs::MapKeysym(0x01000000 + 0x1F600);  // outside the BMP: a surrogate pair
  CHECK(k.kind == KeyAction::kUnicode && k.text.size() == 2);
  CHECK(shs::MapKeysym(0xfe50).kind == KeyAction::kNone);  // dead key: nothing
  CHECK(shs::MapKeysym(0x01000000 + 0xD800).kind == KeyAction::kNone);  // lone surrogate
  CHECK(shs::MapKeysym(0x01000000 + 0x110000).kind == KeyAction::kNone);
}

TEST(InputSplitText) {
  auto pieces = shs::SplitText("ab\ncd\r\ne\r");
  // "ab", Return, "cd", Return, "e", Return
  CHECK(pieces.size() == 6);
  if (pieces.size() == 6) {
    CHECK(!pieces[0].isReturn && pieces[0].units == std::u16string(u"ab"));
    CHECK(pieces[1].isReturn);
    CHECK(pieces[2].units == std::u16string(u"cd"));
    CHECK(pieces[3].isReturn);
    CHECK(pieces[4].units == std::u16string(u"e"));
    CHECK(pieces[5].isReturn);
  }
  // Runs of at most 20 UTF-16 units; a surrogate pair is never split.
  std::string s(19, 'x');
  s += "\xF0\x9F\x98\x80";  // U+1F600
  s += "y";
  pieces = shs::SplitText(s);
  CHECK(pieces.size() == 2);
  if (pieces.size() == 2) {
    CHECK(pieces[0].units.size() == 19);
    CHECK(pieces[1].units.size() == 3);
  }
  CHECK(shs::SplitText("").empty());
  CHECK(shs::SplitText(std::string(45, 'z')).size() == 3);
}

TEST(InputTextCharacters) {
  CHECK((shs::TextCharacters("h\xC3\xA9\xF0\x9F\x91\x8B\r\nx\n\r") ==
         std::vector<std::string>{"h", "\xC3\xA9", "\xF0\x9F\x91\x8B", "\r\n", "x", "\n", "\r"}));
  CHECK(shs::TextCharacters("").empty());
  CHECK(shs::TextCharacters("hello from my phone").size() == 19);
}

TEST(InputPointerToAbsolute) {
  // A 2560x1440 primary display at (0,0) inside a 4480x1440 virtual desktop
  // that starts at x = -1920; video 1920x1080.
  shs::DisplayGeometry g{0, 0, 2560, 1440, -1920, 0, 4480, 1440};
  auto p = shs::PointerToAbsolute(0, 0, 1920, 1080, g);
  CHECK(p.x == (1920 * 65535 + 4479 / 2) / 4479 && p.y == 0);
  p = shs::PointerToAbsolute(1919, 1079, 1920, 1080, g);
  // Last video pixel -> last display pixel (2559, 1439) -> virtual (4479, 1439).
  CHECK(p.x == 65535 && p.y == 65535);
  p = shs::PointerToAbsolute(960, 540, 1920, 1080, g);
  CHECK(p.x == ((1920 + 1280) * 65535 + 4479 / 2) / 4479);
  CHECK(p.y == (720 * 65535 + 1439 / 2) / 1439);
  // Out of range clamps to the display.
  p = shs::PointerToAbsolute(5000, 5000, 1920, 1080, g);
  CHECK(p.x == 65535 && p.y == 65535);
}

TEST(InputScrollDirections) {
  // Positive dy = content moves up = wheel turned towards the user (negative).
  CHECK(shs::WheelDelta(1) == -120 && shs::WheelDelta(-2) == 240);
  // Positive dx = content moves left = tilt right (positive).
  CHECK(shs::HWheelDelta(1) == 120 && shs::HWheelDelta(-1) == -120);
}

}  // namespace
