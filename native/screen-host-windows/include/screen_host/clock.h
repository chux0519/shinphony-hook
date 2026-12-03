// Monotonic microseconds from QueryPerformanceCounter (Windows).
#pragma once

#include <cstdint>

namespace shs {

int64_t NowMicros();
int64_t QpcToMicros(int64_t qpc);

}  // namespace shs
