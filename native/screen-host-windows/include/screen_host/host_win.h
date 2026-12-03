// The screen host as the Hook App runs it (docs/screen-host.md): the ticket
// watcher and token gate, the loopback server while switched on, and
// <state>\screen-host\status.json rewritten atomically on every change.
// The app passes the Hook state directory (the CLI owns its path).
#pragma once

#include <atomic>
#include <functional>
#include <memory>
#include <mutex>
#include <string>
#include <thread>

#include "screen_host/encoder.h"
#include "screen_host/server_win.h"
#include "screen_host/ticket.h"

namespace shs {

// active, or locked when the input desktop is not this user's (lock screen,
// UAC or another secure desktop).
std::string ConsoleDesktopName();

class ScreenHost {
 public:
  struct Options {
    std::wstring stateDir;
    ScreenServer::Config server;
    CodecPreference codec = CodecPreference::kAuto;
    // "active" or "locked"; tests replace it (an SSH session has no input desktop).
    std::function<std::string()> desktop = ConsoleDesktopName;
  };

  explicit ScreenHost(Options options);
  ~ScreenHost();
  ScreenHost(const ScreenHost&) = delete;
  ScreenHost& operator=(const ScreenHost&) = delete;

  // Applies the user's saved switch, then starts the ticket watcher (a
  // ticket already waiting is answered with the switch applied) and the
  // desktop monitor; false when the state folders cannot be made private.
  bool Start(bool enabled);
  void Stop();
  // The user's switch: on starts the listener, off stops it (and a session).
  void SetEnabled(bool enabled);
  bool enabled() const { return enabled_; }
  int port() const { return server_ ? server_->port() : 0; }
  std::string StatusJson();

 private:
  std::optional<TicketAck> OnTicket(const Ticket& ticket);
  void WriteStatus();
  void MonitorLoop();

  Options options_;
  TokenGate gate_;
  std::unique_ptr<TicketWatcher> watcher_;
  std::unique_ptr<ScreenServer> server_;
  std::atomic<bool> enabled_{false};
  std::mutex mu_;
  std::string desktop_ = "active";
  std::string lastStatus_;
  int64_t startedAtMs_ = 0;
  std::thread monitor_;
  void* stopEvent_ = nullptr;
};

}  // namespace shs

// C API for the Hook App runner (UTF-16 state directory).
extern "C" {
typedef struct shs_host shs_host;
// Starts with the switch as the user left it (enabled 0/1).
shs_host* shs_host_create(const wchar_t* state_dir, int enabled);
int shs_host_set_enabled(shs_host* host, int enabled);  // 1 when listening (or off as asked)
int shs_host_port(shs_host* host);
// Writes the status JSON (UTF-8, NUL-terminated) into buf; returns its length.
int shs_host_status(shs_host* host, char* buf, int size);
void shs_host_destroy(shs_host* host);
}
