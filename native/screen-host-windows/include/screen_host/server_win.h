// The loopback listener (127.0.0.1, first free port of 47310-47319, exclusive)
// with engine C's pre-auth rules, and one session at a time on its own
// threads: a strand that runs the Session, a reader and a writer.
#pragma once

#include <winsock2.h>

#include <atomic>
#include <condition_variable>
#include <deque>
#include <functional>
#include <memory>
#include <mutex>
#include <thread>
#include <vector>

#include "screen_host/session.h"
#include "screen_host/ticket.h"

namespace shs {

// What a session needs from the platform; made per session.
struct SessionDeps {
  std::unique_ptr<VideoPipeline> video;
  std::unique_ptr<InputSink> input;
};

// Events the video pipeline reports; the runner forwards them to the strand.
struct PipelineEvents {
  std::function<bool(int64_t captureMicros)> admit;
  std::function<void(EncodedUnit)> frame;
  std::function<void(double changedShare)> picture;
  std::function<void(int x, int y, bool visible)> cursor;
  std::function<void(int hotX, int hotY, int w, int h, std::vector<uint8_t> png)> cursorImage;
  std::function<void(DesktopState)> desktop;
};

class SessionRunner;

class ScreenServer {
 public:
  struct Config {
    int firstPort = 47310;
    int lastPort = 47319;
    int helloTimeoutMs = 5000;
    int maxPending = 4;
  };
  // makeDeps gets the events the pipeline must report into.
  using DepsFactory = std::function<SessionDeps(const PipelineEvents&)>;

  ScreenServer(Config config, TokenGate* gate, DepsFactory makeDeps, std::function<DesktopState()> desktop,
               std::function<void(DesktopState)> desktopChanged = nullptr);
  ~ScreenServer();
  ScreenServer(const ScreenServer&) = delete;
  ScreenServer& operator=(const ScreenServer&) = delete;

  // Binds the first free port and starts accepting; false when none is free.
  bool Start();
  // Closes the listener and any session (Bye host stopped).
  void Stop();
  int port() const { return port_; }
  bool sessionActive();

 private:
  void AcceptLoop();
  void PreAuth(SOCKET s);

  Config config_;
  TokenGate* gate_;
  DepsFactory makeDeps_;
  std::function<DesktopState()> desktop_;
  std::function<void(DesktopState)> desktopChanged_;
  SOCKET listener_ = INVALID_SOCKET;
  int port_ = 0;
  std::thread acceptThread_;
  std::atomic<bool> stopping_{false};
  std::atomic<int> pending_{0};
  std::mutex mu_;
  std::condition_variable pendingDone_;
  std::vector<SOCKET> pendingSockets_;
  std::shared_ptr<SessionRunner> session_;
};

}  // namespace shs
