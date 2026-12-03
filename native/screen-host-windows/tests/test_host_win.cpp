// ScreenHost with a temp state folder and test ports 47390-47399.
#include <windows.h>

#include <chrono>
#include <filesystem>
#include <fstream>
#include <string>
#include <thread>

#include "check.h"
#include "screen_host/host_win.h"
#include "screen_host/win_acl.h"

namespace {

namespace fs = std::filesystem;

fs::path TempState() {
  wchar_t base[MAX_PATH];
  GetTempPathW(MAX_PATH, base);
  fs::path p = fs::path(base) / (L"shs-host-test-" + std::to_wstring(GetCurrentProcessId()) + L"-" +
                                 std::to_wstring(GetTickCount64()));
  fs::create_directories(p);
  return p;
}

shs::ScreenHost::Options TestOptions(const fs::path& state) {
  shs::ScreenHost::Options o;
  o.stateDir = state.wstring();
  o.server.firstPort = 47390;
  o.server.lastPort = 47399;
  o.desktop = [] { return std::string("active"); };
  return o;
}

void WriteTicket(const fs::path& state, const std::string& nonce) {
  const fs::path dir = state / "screen-host" / "tickets";
  shs::CreatePrivateDirectory((state / "screen-host").wstring());
  shs::CreatePrivateDirectory(dir.wstring());
  const fs::path tmp = dir / ("." + nonce + ".tmp");
  shs::WritePrivateFile(tmp.wstring(), R"({"v":1,"token":")" + std::string(64, 'a') + R"(","nonce":")" + nonce + R"("})");
  MoveFileExW(tmp.c_str(), (dir / (nonce + ".json")).c_str(), 0);
}

std::string WaitAck(const fs::path& state, const std::string& nonce, int ms = 3000) {
  const fs::path ack = state / "screen-host" / "tickets" / (nonce + ".ack");
  const auto end = std::chrono::steady_clock::now() + std::chrono::milliseconds(ms);
  while (std::chrono::steady_clock::now() < end) {
    std::ifstream f(ack, std::ios::binary);
    std::string s((std::istreambuf_iterator<char>(f)), {});
    if (!s.empty()) {
      f.close();
      fs::remove(ack);
      return s;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
  }
  return {};
}

std::string ReadStatus(const fs::path& state) {
  std::ifstream f(state / "screen-host" / "status.json", std::ios::binary);
  return std::string((std::istreambuf_iterator<char>(f)), {});
}

// The CLI writes the ticket, then starts the app: a ticket waiting at start
// is answered with the saved switch already applied.
TEST(HostTicketWaitingAtStartIsArmed) {
  const fs::path state = TempState();
  WriteTicket(state, "00000000000000a1");
  {
    shs::ScreenHost host(TestOptions(state));
    CHECK(host.Start(true));
    CHECK(WaitAck(state, "00000000000000a1") == R"({"v":1,"ok":true})");
    const std::string status = ReadStatus(state);
    CHECK(status.find(R"("enabled":true,"listening":true,"port":4739)") != std::string::npos);
    CHECK(status.find(R"("pid":)" + std::to_string(GetCurrentProcessId()) + ",") != std::string::npos);
    host.Stop();
  }
  fs::remove_all(state);
}

TEST(HostLockedDesktopRefuses) {
  const fs::path state = TempState();
  shs::ScreenHost::Options o = TestOptions(state);
  o.desktop = [] { return std::string("locked"); };
  shs::ScreenHost host(o);
  CHECK(host.Start(true));
  CHECK(ReadStatus(state).find(R"("desktop":"locked")") != std::string::npos);
  WriteTicket(state, "00000000000000c1");
  CHECK(WaitAck(state, "00000000000000c1") == R"({"v":1,"ok":false,"reason":"locked"})");
  host.Stop();
  fs::remove_all(state);
}

TEST(HostOffRefusesAndRemembersTheNonce) {
  const fs::path state = TempState();
  shs::ScreenHost host(TestOptions(state));
  CHECK(host.Start(false));
  CHECK(ReadStatus(state).find(R"("enabled":false,"listening":false,"port":0)") != std::string::npos);
  WriteTicket(state, "00000000000000b1");
  CHECK(WaitAck(state, "00000000000000b1") == R"({"v":1,"ok":false,"reason":"host-off"})");
  host.SetEnabled(true);
  CHECK(ReadStatus(state).find(R"("enabled":true,"listening":true)") != std::string::npos);
  WriteTicket(state, "00000000000000b1");  // replayed nonce: no answer
  CHECK(WaitAck(state, "00000000000000b1", 600).empty());
  WriteTicket(state, "00000000000000b2");
  CHECK(WaitAck(state, "00000000000000b2") == R"({"v":1,"ok":true})");
  host.Stop();
  fs::remove_all(state);
}

}  // namespace
