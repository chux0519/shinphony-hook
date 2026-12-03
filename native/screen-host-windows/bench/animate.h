// A test-pattern window that keeps the desktop changing while the bench runs:
// scrolling text lines and a moving bar, repainted about 60 times a second.
// It never takes focus.
#pragma once

#include <atomic>
#include <thread>

namespace bench {

enum class AnimateMode { kNone, kBox, kFull };

class Animator {
 public:
  void Start(AnimateMode mode);
  void Stop();
  ~Animator() { Stop(); }

 private:
  void Run(AnimateMode mode);
  std::thread thread_;
  std::atomic<bool> stop_{false};
  std::atomic<unsigned long> threadId_{0};
};

}  // namespace bench
