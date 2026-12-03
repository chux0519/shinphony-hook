#include "screen_host/video_math.h"

#include <algorithm>
#include <cmath>

namespace shs {

Size FitSize(int srcW, int srcH, int maxW, int maxH) {
  const double w = std::max(2, srcW);
  const double h = std::max(2, srcH);
  const double capW = maxW > 0 ? maxW : 3840;
  const double capH = maxH > 0 ? maxH : 3840;
  const double scale = std::min({1.0, capW / w, capH / h, 3840 / w, 3840 / h});
  const int outW = static_cast<int>(w * scale) & ~1;
  const int outH = static_cast<int>(h * scale) & ~1;
  return {std::max(2, outW), std::max(2, outH)};
}

double Percentile(std::vector<double>& values, double p) {
  if (values.empty()) return 0;
  std::sort(values.begin(), values.end());
  const double clamped = std::clamp(p, 0.0, 100.0);
  size_t rank = static_cast<size_t>(std::ceil(clamped / 100.0 * values.size()));
  if (rank > 0) --rank;
  return values[std::min(rank, values.size() - 1)];
}

}  // namespace shs
