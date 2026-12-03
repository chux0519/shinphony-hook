// Size and statistics helpers shared by the host and the bench.
#pragma once

#include <vector>

namespace shs {

struct Size {
  int width = 0;
  int height = 0;
};

// The encoded picture size for a display of srcW x srcH: fitted inside the
// client's limit (0 = no limit on that side) and 3840 on either side, never
// upscaled, aspect kept, even dimensions, at least 2x2 (engine C).
Size FitSize(int srcW, int srcH, int maxW, int maxH);

struct Rect {
  int left = 0, top = 0, right = 0, bottom = 0;
};

// The share of the height rows touched by any of the rectangles (0..1).
double ChangedRowShare(const std::vector<Rect>& rects, int height);

// The p-th percentile (0..100, nearest rank) of the values; 0 when empty.
// Sorts the vector in place.
double Percentile(std::vector<double>& values, double p);

}  // namespace shs
