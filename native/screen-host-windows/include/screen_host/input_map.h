// Platform-independent input mapping for the Windows host: X11 keysyms to
// set-1 scan codes (US positions, as the macOS host's US key codes) or
// Unicode characters, committed text into key runs, and video pixels to
// SendInput's absolute coordinates.
#pragma once

#include <cstdint>
#include <string>
#include <string_view>
#include <vector>

namespace shs {

struct KeyAction {
  enum Kind { kNone, kScan, kUnicode };
  Kind kind = kNone;
  uint16_t scan = 0;     // set-1 make code without the E0 prefix
  bool extended = false; // E0-prefixed key
  std::u16string text;   // kUnicode: the character's UTF-16 units
};

KeyAction MapKeysym(uint32_t keysym);

// Committed text as typed: runs of at most kMaxTextUnits UTF-16 units (a
// surrogate pair is never split) and line breaks ("\n", "\r", "\r\n") as Return.
constexpr size_t kMaxTextUnits = 20;
struct TextPiece {
  bool isReturn = false;
  std::u16string units;
};
std::vector<TextPiece> SplitText(std::string_view utf8);

// Committed text one character at a time (UTF-8 each; "\r\n" stays one).
std::vector<std::string> TextCharacters(std::string_view utf8);

struct DisplayGeometry {
  int left = 0, top = 0, width = 0, height = 0;                      // the captured display
  int virtualLeft = 0, virtualTop = 0, virtualWidth = 0, virtualHeight = 0;  // the virtual desktop
};
struct AbsolutePoint {
  int x = 0, y = 0;  // 0..65535 over the virtual desktop (MOUSEEVENTF_VIRTUALDESK)
};
// Video pixel (x, y) of a videoW x videoH picture of the display.
AbsolutePoint PointerToAbsolute(int x, int y, int videoW, int videoH, const DisplayGeometry& g);

// Wheel steps -> mouseData (WHEEL_DELTA units) with engine C's directions.
int WheelDelta(int dy);
int HWheelDelta(int dx);

}  // namespace shs
