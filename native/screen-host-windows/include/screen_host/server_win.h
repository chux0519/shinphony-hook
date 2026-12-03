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

#include "screen_host/server_config.h"
#include "screen_host/session_deps.h"
#include "screen_host/session.h"
#include "screen_host/ticket.h"

namespace shs {

class SessionRunner;

class ScreenServer {
 public:
  using Config = ServerConfig;
  using DepsFactory = SessionDepsFactory;

  ScreenServer(Config config, TokenGate* gate, DepsFactory makeDeps, std::function<DesktopState()> desktop,
               std::function<void(DesktopState)> desktopChanged = nullptr);
  ~ScreenServer();
  ScreenServer(const ScreenServer&) = delete;
  ScreenServer& operator=(const ScreenServer&) = delete;

  // Told true when an authenticated session starts and false when it ended;
  // set before Start.
  void SetSessionChanged(std::function<void(bool open)> fn) { sessionChanged_ = std::move(fn); }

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
  std::function<void(bool)> sessionChanged_;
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
