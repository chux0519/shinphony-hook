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

// The p-th percentile (0..100, nearest rank) of the values; 0 when empty.
// Sorts the vector in place.
double Percentile(std::vector<double>& values, double p);

}  // namespace shs
