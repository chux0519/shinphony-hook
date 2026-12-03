#include <windows.h>
#include <aclapi.h>
#include <sddl.h>

#include <string>
#include <vector>

#include "screen_host/ticket.h"
#include "screen_host/win_acl.h"

namespace shs {

namespace {

constexpr DWORD kMaxTicketBytes = 4096;

std::vector<uint8_t> CurrentUserSid() {
  HANDLE token = nullptr;
  std::vector<uint8_t> out;
  if (!OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &token)) return out;
  DWORD n = 0;
  GetTokenInformation(token, TokenUser, nullptr, 0, &n);
  std::vector<uint8_t> buf(n);
  if (n && GetTokenInformation(token, TokenUser, buf.data(), n, &n)) {
    PSID sid = reinterpret_cast<TOKEN_USER*>(buf.data())->User.Sid;
    const DWORD len = GetLengthSid(sid);
    out.assign(static_cast<uint8_t*>(sid), static_cast<uint8_t*>(sid) + len);
  }
  CloseHandle(token);
  return out;
}

std::wstring SidString(const std::vector<uint8_t>& sid) {
  wchar_t* s = nullptr;
  if (sid.empty() || !ConvertSidToStringSidW(const_cast<uint8_t*>(sid.data()), &s)) return {};
  std::wstring out = s;
  LocalFree(s);
  return out;
}

bool IsWellKnown(PSID sid, WELL_KNOWN_SID_TYPE type) { return IsWellKnownSid(sid, type) != FALSE; }

bool IsAdministrator() {
  BYTE buf[SECURITY_MAX_SID_SIZE];
  DWORD n = sizeof buf;
  if (!CreateWellKnownSid(WinBuiltinAdministratorsSid, nullptr, buf, &n)) return false;
  BOOL member = FALSE;
  // A filtered (non-elevated) token still lists the group as deny-only; the
  // Hook CLI accepts an Administrators owner for any administrator account.
  HANDLE token = nullptr;
  if (!OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &token)) return false;
  DWORD size = 0;
  GetTokenInformation(token, TokenGroups, nullptr, 0, &size);
  std::vector<uint8_t> groups(size);
  if (size && GetTokenInformation(token, TokenGroups, groups.data(), size, &size)) {
    auto* g = reinterpret_cast<TOKEN_GROUPS*>(groups.data());
    for (DWORD i = 0; i < g->GroupCount; ++i) {
      if (EqualSid(g->Groups[i].Sid, buf)) member = TRUE;
    }
  }
  CloseHandle(token);
  return member != FALSE;
}

// Owner: this user, or Administrators for an administrator account. DACL:
// present, and every allow entry is for this user, SYSTEM or Administrators.
bool PrivateSecurity(HANDLE h) {
  PSID owner = nullptr;
  PACL dacl = nullptr;
  PSECURITY_DESCRIPTOR sd = nullptr;
  if (GetSecurityInfo(h, SE_FILE_OBJECT, OWNER_SECURITY_INFORMATION | DACL_SECURITY_INFORMATION, &owner, nullptr,
                      &dacl, nullptr, &sd) != ERROR_SUCCESS) {
    return false;
  }
  const std::vector<uint8_t> me = CurrentUserSid();
  bool ok = !me.empty() && owner && dacl;
  if (ok && !EqualSid(owner, const_cast<uint8_t*>(me.data()))) {
    ok = IsWellKnown(owner, WinBuiltinAdministratorsSid) && IsAdministrator();
  }
  for (DWORD i = 0; ok && i < dacl->AceCount; ++i) {
    ACE_HEADER* ace = nullptr;
    if (!GetAce(dacl, i, reinterpret_cast<void**>(&ace))) {
      ok = false;
      break;
    }
    if (ace->AceType == ACCESS_DENIED_ACE_TYPE) continue;
    if (ace->AceType != ACCESS_ALLOWED_ACE_TYPE) {
      ok = false;  // object, callback and other allow forms are not ours
      break;
    }
    PSID sid = &reinterpret_cast<ACCESS_ALLOWED_ACE*>(ace)->SidStart;
    ok = EqualSid(sid, const_cast<uint8_t*>(me.data())) || IsWellKnown(sid, WinLocalSystemSid) ||
         IsWellKnown(sid, WinBuiltinAdministratorsSid);
  }
  LocalFree(sd);
  return ok;
}

bool PrivateHandle(HANDLE h, bool directory) {
  BY_HANDLE_FILE_INFORMATION info{};
  if (!GetFileInformationByHandle(h, &info)) return false;
  if (info.dwFileAttributes & FILE_ATTRIBUTE_REPARSE_POINT) return false;
  const bool isDir = (info.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY) != 0;
  if (isDir != directory) return false;
  if (!directory && info.nNumberOfLinks != 1) return false;
  return PrivateSecurity(h);
}

HANDLE OpenNoFollow(const std::wstring& path, DWORD access, bool directory) {
  return CreateFileW(path.c_str(), access, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, nullptr,
                     OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT | (directory ? FILE_FLAG_BACKUP_SEMANTICS : 0),
                     nullptr);
}

struct PrivateAttributes {
  explicit PrivateAttributes(bool directory) {
    const std::wstring sid = SidString(CurrentUserSid());
    if (sid.empty()) return;
    const std::wstring sddl = L"O:" + sid + (directory ? L"D:P(A;OICI;FA;;;" : L"D:P(A;;FA;;;") + sid + L")";
    if (ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl.c_str(), SDDL_REVISION_1, &sd, nullptr)) {
      sa.nLength = sizeof sa;
      sa.lpSecurityDescriptor = sd;
      sa.bInheritHandle = FALSE;
    }
  }
  ~PrivateAttributes() {
    if (sd) LocalFree(sd);
  }
  SECURITY_ATTRIBUTES* get() { return sd ? &sa : nullptr; }
  PSECURITY_DESCRIPTOR sd = nullptr;
  SECURITY_ATTRIBUTES sa{};
};

std::string Narrow(const std::wstring& w) {
  std::string out;
  for (wchar_t c : w) {
    if (c > 0x7F) return {};  // handoff names are ASCII
    out.push_back(static_cast<char>(c));
  }
  return out;
}

int64_t FileTimeMicros(FILETIME ft) {
  ULARGE_INTEGER v;
  v.LowPart = ft.dwLowDateTime;
  v.HighPart = ft.dwHighDateTime;
  return static_cast<int64_t>(v.QuadPart / 10);
}

}  // namespace

bool IsPrivateObject(const std::wstring& path, bool directory) {
  HANDLE h = OpenNoFollow(path, READ_CONTROL | FILE_READ_ATTRIBUTES, directory);
  if (h == INVALID_HANDLE_VALUE) return false;
  const bool ok = PrivateHandle(h, directory);
  CloseHandle(h);
  return ok;
}

bool CreatePrivateDirectory(const std::wstring& path) {
  PrivateAttributes attrs(true);
  if (!attrs.get()) return false;
  if (CreateDirectoryW(path.c_str(), attrs.get())) return true;
  return GetLastError() == ERROR_ALREADY_EXISTS;
}

bool WritePrivateFile(const std::wstring& path, const std::string& content) {
  PrivateAttributes attrs(false);
  if (!attrs.get()) return false;
  HANDLE h = CreateFileW(path.c_str(), GENERIC_WRITE, 0, attrs.get(), CREATE_NEW,
                         FILE_ATTRIBUTE_NORMAL | FILE_FLAG_OPEN_REPARSE_POINT, nullptr);
  if (h == INVALID_HANDLE_VALUE) return false;
  DWORD written = 0;
  const BOOL ok = WriteFile(h, content.data(), static_cast<DWORD>(content.size()), &written, nullptr);
  CloseHandle(h);
  if (!ok || written != content.size()) {
    DeleteFileW(path.c_str());
    return false;
  }
  return true;
}

TicketWatcher::TicketWatcher(std::wstring stateDir, Handler handler)
    : hostDir_(stateDir + L"\\screen-host"), dir_(hostDir_ + L"\\tickets"), handler_(std::move(handler)) {}

TicketWatcher::~TicketWatcher() { Stop(); }

bool TicketWatcher::Start() {
  if (thread_) return true;
  if (!CreatePrivateDirectory(hostDir_) || !CreatePrivateDirectory(dir_)) return false;
  if (!IsPrivateObject(dir_, true)) return false;
  stopEvent_ = CreateEventW(nullptr, TRUE, FALSE, nullptr);
  thread_ = CreateThread(
      nullptr, 0,
      [](void* self) -> DWORD {
        static_cast<TicketWatcher*>(self)->Run();
        return 0;
      },
      this, 0, nullptr);
  return thread_ != nullptr;
}

void TicketWatcher::Stop() {
  if (thread_) {
    SetEvent(stopEvent_);
    WaitForSingleObject(thread_, INFINITE);
    CloseHandle(thread_);
    thread_ = nullptr;
  }
  if (stopEvent_) {
    CloseHandle(stopEvent_);
    stopEvent_ = nullptr;
  }
}

void TicketWatcher::ScanNow() { Scan(); }

void TicketWatcher::Run() {
  HANDLE change = FindFirstChangeNotificationW(dir_.c_str(), FALSE,
                                               FILE_NOTIFY_CHANGE_FILE_NAME | FILE_NOTIFY_CHANGE_LAST_WRITE);
  Scan();
  for (;;) {
    HANDLE handles[2] = {stopEvent_, change};
    const DWORD count = change != INVALID_HANDLE_VALUE ? 2 : 1;
    // Without a change notification, poll every second; with one, rescan
    // every 15 s anyway to sweep old files.
    const DWORD r = WaitForMultipleObjects(count, handles, FALSE, count == 2 ? 15000 : 1000);
    if (r == WAIT_OBJECT_0) break;
    if (r == WAIT_OBJECT_0 + 1 && !FindNextChangeNotification(change)) {
      FindCloseChangeNotification(change);
      change = INVALID_HANDLE_VALUE;
    }
    Scan();
  }
  if (change != INVALID_HANDLE_VALUE) FindCloseChangeNotification(change);
}

void TicketWatcher::Scan() {
  std::lock_guard<std::mutex> lock(scanMu_);
  if (!IsPrivateObject(dir_, true)) return;
  std::vector<std::wstring> names;
  WIN32_FIND_DATAW fd;
  HANDLE find = FindFirstFileW((dir_ + L"\\*").c_str(), &fd);
  if (find == INVALID_HANDLE_VALUE) return;
  do {
    names.emplace_back(fd.cFileName);
  } while (FindNextFileW(find, &fd));
  FindClose(find);

  FILETIME nowFt;
  GetSystemTimeAsFileTime(&nowFt);
  const int64_t now = FileTimeMicros(nowFt);
  for (const std::wstring& wname : names) {
    const std::string name = Narrow(wname);
    if (name.empty() || !IsHandoffName(name)) continue;
    const std::wstring path = dir_ + L"\\" + wname;
    WIN32_FILE_ATTRIBUTE_DATA attrs;
    if (!GetFileAttributesExW(path.c_str(), GetFileExInfoStandard, &attrs)) continue;
    if (now - FileTimeMicros(attrs.ftLastWriteTime) > kTicketLifetimeMicros) {
      DeleteFileW(path.c_str());
      continue;
    }
    if (auto nonce = TicketNonce(name)) Take(path, *nonce);
  }
}

void TicketWatcher::Take(const std::wstring& path, const std::string& nonce) {
  std::optional<Ticket> ticket;
  HANDLE h = OpenNoFollow(path, GENERIC_READ | READ_CONTROL, false);
  if (h != INVALID_HANDLE_VALUE) {
    LARGE_INTEGER size{};
    if (PrivateHandle(h, false) && GetFileSizeEx(h, &size) && size.QuadPart > 0 && size.QuadPart <= kMaxTicketBytes) {
      std::string body(static_cast<size_t>(size.QuadPart), '\0');
      DWORD read = 0;
      if (ReadFile(h, body.data(), static_cast<DWORD>(body.size()), &read, nullptr) && read == body.size()) {
        ticket = ParseTicket(body, nonce);
      }
    }
    CloseHandle(h);
  }
  // Used once, whatever it held.
  DeleteFileW(path.c_str());
  if (!ticket) return;
  if (std::optional<TicketAck> answer = handler_(*ticket)) WriteAck(nonce, *answer);
}

void TicketWatcher::WriteAck(const std::string& nonce, TicketAck ack) {
  const std::wstring wnonce(nonce.begin(), nonce.end());
  const std::wstring tmp = dir_ + L"\\." + wnonce + L".ack.tmp";
  DeleteFileW(tmp.c_str());
  if (!WritePrivateFile(tmp, AckJson(ack))) return;
  if (!MoveFileExW(tmp.c_str(), (dir_ + L"\\" + wnonce + L".ack").c_str(), MOVEFILE_REPLACE_EXISTING)) {
    DeleteFileW(tmp.c_str());
  }
}

}  // namespace shs
