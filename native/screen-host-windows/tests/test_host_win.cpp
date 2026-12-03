// ScreenHost with a temp state folder and test ports 47390-47399.

#include <chrono>
#include <filesystem>
#include <fstream>
#include <string>
#include <thread>

#include "check.h"
#include <winsock2.h>
#include <ws2tcpip.h>

#include "screen_host/host_win.h"
#include "screen_host/protocol.h"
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

namespace {

TEST(HostStateDirResolution) {
  using shs::ResolveStateDir;
  // --state-dir (absolute) wins, then SHINPHONY_HOOK_STATE_DIR (absolute), then the CLI's default.
  CHECK(ResolveStateDir({"app.exe", "--state-dir", "C:\\s"}, L"D:\\env", L"C:\\Users\\someone") == L"C:\\s");
  CHECK(ResolveStateDir({"app.exe", "--background"}, L"D:\\env", L"C:\\Users\\someone") == L"D:\\env");
  CHECK(ResolveStateDir({"app.exe"}, L"", L"C:\\Users\\someone") == L"C:\\Users\\someone\\.shinphony-agent");
  // Relative values are ignored.
  CHECK(ResolveStateDir({"app.exe", "--state-dir", "rel"}, L"rel2", L"C:\\Users\\someone") ==
        L"C:\\Users\\someone\\.shinphony-agent");
  // A trailing value-less flag is ignored; UTF-8 arguments become UTF-16.
  CHECK(ResolveStateDir({"app.exe", "--state-dir"}, L"", L"C:\\h") == L"C:\\h\\.shinphony-agent");
  CHECK(ResolveStateDir({"app.exe", "--state-dir", "C:\\\xE6\x97\xA5"}, L"", L"C:\\h") == L"C:\\\x65E5");
  CHECK(ResolveStateDir({}, L"", L"").empty());
}

TEST(HostRemembersTheSwitch) {
  const fs::path state = TempState();
  CHECK(!shs::ReadSavedSwitch(state.wstring()));  // never set: off
  {
    shs::ScreenHost host(TestOptions(state));
    CHECK(host.Start(false));
    host.SetEnabled(true);
    host.Stop();  // stopping the app is not switching off
  }
  CHECK(shs::ReadSavedSwitch(state.wstring()));
  CHECK(shs::IsPrivateObject((state / "screen-host" / "switch.json").wstring(), false));
  {
    shs::ScreenHost host(TestOptions(state));
    CHECK(host.Start(shs::ReadSavedSwitch(state.wstring())));
    CHECK(host.enabled());
    host.SetEnabled(false);
  }
  CHECK(!shs::ReadSavedSwitch(state.wstring()));
  fs::remove_all(state);
}

TEST(HostStatusFields) {
  const fs::path state = TempState();
  shs::ScreenHost host(TestOptions(state));
  CHECK(host.Start(true));
  const shs::HostStatus s = host.Status();
  CHECK(s.pid == static_cast<int64_t>(GetCurrentProcessId()));
  CHECK(s.enabled && s.listening && s.port >= 47390 && s.port <= 47399);
  CHECK(s.screenPermission && s.inputPermission && s.desktop == "active" && s.startedAtMs > 0);
  host.Stop();
  fs::remove_all(state);
}

}  // namespace

namespace {

struct QuietVideo : shs::VideoPipeline {
  shs::VideoStart Start(int, int, int64_t, int) override {
    shs::VideoStart v;
    v.ok = true;
    v.width = 640;
    v.height = 360;
    return v;
  }
  void Stop() override {}
  void RequestKeyframe() override {}
  void SetRate(int64_t, int) override {}
  void Refine() override {}
};

struct QuietInput : shs::InputSink {
  void Pointer(int, int, uint8_t) override {}
  void Scroll(int, int, int, int) override {}
  void Key(uint32_t, bool) override {}
  void Text(const std::string&) override {}
  void Clipboard(const std::string&) override {}
  void ReleaseAll() override {}
};

bool WaitStatus(const fs::path& state, const std::string& needle, int ms = 3000) {
  const auto end = std::chrono::steady_clock::now() + std::chrono::milliseconds(ms);
  while (std::chrono::steady_clock::now() < end) {
    if (ReadStatus(state).find(needle) != std::string::npos) return true;
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
  }
  return false;
}

// status.json says whether a client session is open (the app's update waits for it).
TEST(HostStatusTellsWhetherASessionIsOpen) {
  const fs::path state = TempState();
  shs::ScreenHost::Options o = TestOptions(state);
  o.sessionDeps = [](const shs::PipelineEvents&) {
    return shs::SessionDeps{std::make_unique<QuietVideo>(), std::make_unique<QuietInput>()};
  };
  shs::ScreenHost host(o);
  CHECK(host.Start(true));
  CHECK(WaitStatus(state, R"("session":false)"));
  WriteTicket(state, "00000000000000d1");
  CHECK(WaitAck(state, "00000000000000d1") == R"({"v":1,"ok":true})");

  SOCKET s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_port = htons(static_cast<u_short>(host.port()));
  inet_pton(AF_INET, "127.0.0.1", &a.sin_addr);
  CHECK(connect(s, reinterpret_cast<sockaddr*>(&a), sizeof a) == 0);
  const auto hello = shs::proto::EncodeClient(shs::proto::Hello{1, std::string(64, 'a'), 0, 0});
  send(s, reinterpret_cast<const char*>(hello.data()), static_cast<int>(hello.size()), 0);
  CHECK(WaitStatus(state, R"("session":true)"));
  CHECK(host.Status().session);
  closesocket(s);
  CHECK(WaitStatus(state, R"("session":false)"));
  CHECK(!host.Status().session);
  host.Stop();
  fs::remove_all(state);
}

}  // namespace
