// TicketWatcher against real files in a temp folder (never the real Hook state).
#include <windows.h>
#include <sddl.h>

#include <atomic>
#include <chrono>
#include <filesystem>
#include <fstream>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "check.h"
#include "screen_host/ticket.h"
#include "screen_host/win_acl.h"

namespace {

namespace fs = std::filesystem;
const std::string kToken(64, 'a');

fs::path TempState() {
  wchar_t base[MAX_PATH];
  GetTempPathW(MAX_PATH, base);
  fs::path p = fs::path(base) / (L"shs-ticket-test-" + std::to_wstring(GetCurrentProcessId()) + L"-" +
                                 std::to_wstring(GetTickCount64()));
  fs::create_directories(p);
  return p;
}

std::string Body(const std::string& nonce) {
  return R"({"v":1,"token":")" + kToken + R"(","nonce":")" + nonce + R"("})";
}

// Writes a ticket the way the CLI does: owner-only file, then rename.
bool WriteTicket(const fs::path& dir, const std::string& nonce, const std::string& body, bool ownerOnly = true) {
  const fs::path tmp = dir / ("." + nonce + ".tmp");
  if (ownerOnly) {
    if (!shs::WritePrivateFile(tmp.wstring(), body)) return false;
  } else {
    std::ofstream(tmp, std::ios::binary) << body;  // inherits the folder's ACL
  }
  return MoveFileExW(tmp.c_str(), (dir / (nonce + ".json")).c_str(), 0) != 0;
}

std::wstring CurrentUserSid() {
  HANDLE token = nullptr;
  OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &token);
  DWORD n = 0;
  GetTokenInformation(token, TokenUser, nullptr, 0, &n);
  std::vector<uint8_t> buf(n);
  GetTokenInformation(token, TokenUser, buf.data(), n, &n);
  CloseHandle(token);
  wchar_t* sid = nullptr;
  ConvertSidToStringSidW(reinterpret_cast<TOKEN_USER*>(buf.data())->User.Sid, &sid);
  std::wstring out = sid;
  LocalFree(sid);
  return out;
}

// Replaces the DACL with: this user full access, Everyone read.
bool GrantEveryoneRead(const fs::path& p, bool dir) {
  const std::wstring sddl = std::wstring(L"D:P(A;") + (dir ? L"OICI" : L"") + L";FA;;;" + CurrentUserSid() +
                            L")(A;" + (dir ? L"OICI" : L"") + L";FR;;;WD)";
  PSECURITY_DESCRIPTOR sd = nullptr;
  if (!ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl.c_str(), SDDL_REVISION_1, &sd, nullptr)) {
    return false;
  }
  const BOOL ok = SetFileSecurityW(p.c_str(), DACL_SECURITY_INFORMATION, sd);
  LocalFree(sd);
  return ok != 0;
}

std::string ReadAll(const fs::path& p) {
  std::ifstream f(p, std::ios::binary);
  return std::string(std::istreambuf_iterator<char>(f), {});
}

bool WaitFor(const std::function<bool()>& cond, int ms = 3000) {
  const auto end = std::chrono::steady_clock::now() + std::chrono::milliseconds(ms);
  while (std::chrono::steady_clock::now() < end) {
    if (cond()) return true;
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
  }
  return cond();
}

struct Seen {
  std::mutex mu;
  std::vector<shs::Ticket> tickets;
  size_t size() {
    std::lock_guard<std::mutex> l(mu);
    return tickets.size();
  }
};

TEST(TicketWatcherTakesTicketAndAcks) {
  const fs::path state = TempState();
  Seen seen;
  shs::TicketWatcher w(state.wstring(), [&](const shs::Ticket& t) -> std::optional<shs::TicketAck> {
    std::lock_guard<std::mutex> l(seen.mu);
    seen.tickets.push_back(t);
    return t.nonce == "00000000000000aa" ? shs::TicketAck::kOk : shs::TicketAck::kLocked;
  });
  CHECK(w.Start());
  const fs::path dir = state / "screen-host" / "tickets";
  CHECK(fs::is_directory(dir));
  CHECK(shs::IsPrivateObject(dir.wstring(), true));

  CHECK(WriteTicket(dir, "00000000000000aa", Body("00000000000000aa")));
  CHECK(WaitFor([&] { return fs::exists(dir / "00000000000000aa.ack"); }));
  CHECK(!fs::exists(dir / "00000000000000aa.json"));  // deleted before the answer
  CHECK(ReadAll(dir / "00000000000000aa.ack") == R"({"v":1,"ok":true})");
  CHECK(shs::IsPrivateObject((dir / "00000000000000aa.ack").wstring(), false));

  CHECK(WriteTicket(dir, "00000000000000bb", Body("00000000000000bb")));
  CHECK(WaitFor([&] { return fs::exists(dir / "00000000000000bb.ack"); }));
  CHECK(ReadAll(dir / "00000000000000bb.ack") == R"({"v":1,"ok":false,"reason":"locked"})");
  CHECK(seen.size() == 2);
  if (seen.size() == 2) CHECK(seen.tickets[0].token == kToken);
  w.Stop();
  fs::remove_all(state);
}

TEST(TicketWatcherRefusesUnsafeOrMalformedTickets) {
  const fs::path state = TempState();
  Seen seen;
  shs::TicketWatcher w(state.wstring(), [&](const shs::Ticket& t) -> std::optional<shs::TicketAck> {
    std::lock_guard<std::mutex> l(seen.mu);
    seen.tickets.push_back(t);
    return shs::TicketAck::kOk;
  });
  CHECK(w.Start());
  const fs::path dir = state / "screen-host" / "tickets";
  // A good one among the bad ones.
  CHECK(WriteTicket(dir, "00000000000000c1", Body("00000000000000c1")));
  // Nonce not matching the name.
  CHECK(WriteTicket(dir, "00000000000000c2", Body("00000000000000c3")));
  // Not a ticket name: left alone.
  std::ofstream(dir / "notes.txt") << "x";
  // Dotfile: left alone (the CLI's temp file).
  CHECK(shs::WritePrivateFile((dir / ".00000000000000c4.tmp").wstring(), Body("00000000000000c4")));
  // A ticket file granting Everyone read access.
  {
    const fs::path loose = dir / ".loose.tmp";
    CHECK(shs::WritePrivateFile(loose.wstring(), Body("00000000000000c5")));
    CHECK(GrantEveryoneRead(loose, false));
    CHECK(MoveFileExW(loose.c_str(), (dir / "00000000000000c5.json").c_str(), 0));
  }
  w.ScanNow();
  CHECK(WaitFor([&] {
    return !fs::exists(dir / "00000000000000c2.json") && !fs::exists(dir / "00000000000000c5.json");
  }));
  CHECK(!fs::exists(dir / "00000000000000c2.ack"));
  CHECK(!fs::exists(dir / "00000000000000c5.ack"));
  CHECK(fs::exists(dir / "notes.txt"));
  CHECK(fs::exists(dir / ".00000000000000c4.tmp"));
  // c1 was fine.
  CHECK(WaitFor([&] { return fs::exists(dir / "00000000000000c1.ack"); }));
  CHECK(seen.size() == 1);
  w.Stop();
  fs::remove_all(state);
}

TEST(TicketWatcherRefusesALooseFolder) {
  const fs::path state = TempState();
  const fs::path dir = state / "screen-host" / "tickets";
  fs::create_directories(dir);
  CHECK(GrantEveryoneRead(dir, true));
  std::atomic<int> handled{0};
  shs::TicketWatcher w(state.wstring(), [&](const shs::Ticket&) -> std::optional<shs::TicketAck> {
    ++handled;
    return shs::TicketAck::kOk;
  });
  w.Start();
  CHECK(shs::WritePrivateFile((dir / "00000000000000d1.json").wstring(), Body("00000000000000d1")));
  w.ScanNow();
  std::this_thread::sleep_for(std::chrono::milliseconds(200));
  CHECK(handled == 0);
  CHECK(!fs::exists(dir / "00000000000000d1.ack"));
  w.Stop();
  fs::remove_all(state);
}

TEST(TicketWatcherSweepsOldFiles) {
  const fs::path state = TempState();
  shs::TicketWatcher w(state.wstring(), [](const shs::Ticket&) -> std::optional<shs::TicketAck> {
    return shs::TicketAck::kOk;
  });
  CHECK(w.Start());
  w.Stop();
  const fs::path dir = state / "screen-host" / "tickets";
  const fs::path oldAck = dir / "00000000000000e1.ack";
  const fs::path freshAck = dir / "00000000000000e2.ack";
  CHECK(shs::WritePrivateFile(oldAck.wstring(), "{}"));
  CHECK(shs::WritePrivateFile(freshAck.wstring(), "{}"));
  fs::last_write_time(oldAck, fs::file_time_type::clock::now() - std::chrono::seconds(61));
  w.ScanNow();
  CHECK(!fs::exists(oldAck));
  CHECK(fs::exists(freshAck));
  fs::remove_all(state);
}

}  // namespace
