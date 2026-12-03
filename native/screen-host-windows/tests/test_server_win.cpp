// ScreenServer over real loopback sockets with a fake pipeline, on ports
// 47380-47389 so a running host on 47310-47319 is never touched.
#include <winsock2.h>
#include <ws2tcpip.h>

#include <chrono>
#include <cstdio>
#include <string>
#include <thread>
#include <vector>

#include "check.h"
#include "screen_host/clock.h"
#include "screen_host/protocol.h"
#include "screen_host/server_win.h"

namespace {

namespace p = shs::proto;
using Bytes = std::vector<uint8_t>;

struct WsaInit {
  WsaInit() {
    WSADATA d;
    WSAStartup(MAKEWORD(2, 2), &d);
  }
};
WsaInit g_wsa;

const std::string kToken(64, 'b');

struct NullVideo : shs::VideoPipeline {
  shs::PipelineEvents events;
  shs::VideoStart Start(int, int, int64_t, int) override {
    shs::VideoStart s;
    s.ok = true;
    s.width = 640;
    s.height = 360;
    s.codec = shs::Codec::kH264;
    // A frame right away, as a real pipeline would.
    shs::EncodedUnit u;
    u.captureMicros = 1;
    u.encodedMicros = 2;
    u.keyframe = true;
    u.parameterSets = {{0x67, 1}, {0x68, 2}};
    u.sample = {0, 0, 0, 1, 0x65};
    if (events.frame) std::thread([f = events.frame, u] { f(u); }).detach();
    return s;
  }
  void Stop() override {}
  void RequestKeyframe() override {}
  void SetRate(int64_t, int) override {}
  void Refine() override {}
};

struct NullInput : shs::InputSink {
  void Pointer(int, int, uint8_t) override {}
  void Scroll(int, int, int, int) override {}
  void Key(uint32_t, bool) override {}
  void Text(const std::string&) override {}
  void Clipboard(const std::string&) override {}
  void ReleaseAll() override {}
};

shs::ScreenServer::Config TestConfig() {
  shs::ScreenServer::Config c;
  c.firstPort = 47380;
  c.lastPort = 47389;
  c.helloTimeoutMs = 300;
  return c;
}

struct Server {
  shs::TokenGate gate;
  shs::ScreenServer server;
  Server()
      : server(TestConfig(), &gate,
               [](const shs::PipelineEvents& ev) {
                 auto v = std::make_unique<NullVideo>();
                 v->events = ev;
                 return shs::SessionDeps{std::move(v), std::make_unique<NullInput>()};
               },
               [] { return shs::DesktopState::kActive; }) {}
};

SOCKET Connect(int port) {
  SOCKET s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_port = htons(static_cast<u_short>(port));
  inet_pton(AF_INET, "127.0.0.1", &a.sin_addr);
  if (connect(s, reinterpret_cast<sockaddr*>(&a), sizeof a) != 0) {
    closesocket(s);
    return INVALID_SOCKET;
  }
  DWORD timeout = 3000;
  setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&timeout), sizeof timeout);
  return s;
}

void SendAll(SOCKET s, const Bytes& b) { send(s, reinterpret_cast<const char*>(b.data()), static_cast<int>(b.size()), 0); }

// Reads messages until the connection closes, `count` messages arrived, or the timeout.
std::vector<std::pair<uint8_t, Bytes>> Read(SOCKET s, size_t count) {
  std::vector<std::pair<uint8_t, Bytes>> out;
  Bytes buf;
  char tmp[65536];
  while (out.size() < count) {
    const int n = recv(s, tmp, sizeof tmp, 0);
    if (n <= 0) break;
    buf.insert(buf.end(), tmp, tmp + n);
    while (buf.size() >= 5) {
      const size_t len = (size_t{buf[1]} << 24) | (size_t{buf[2]} << 16) | (size_t{buf[3]} << 8) | buf[4];
      if (buf.size() < 5 + len) break;
      out.emplace_back(buf[0], Bytes(buf.begin() + 5, buf.begin() + 5 + static_cast<std::ptrdiff_t>(len)));
      buf.erase(buf.begin(), buf.begin() + 5 + static_cast<std::ptrdiff_t>(len));
    }
  }
  return out;
}

bool Closed(SOCKET s) {
  char c;
  return recv(s, &c, 1, 0) <= 0;
}

TEST(ServerWrongTokenGetsByeAuth) {
  Server srv;
  CHECK(srv.server.Start());
  CHECK(srv.server.port() >= 47380 && srv.server.port() <= 47389);
  SOCKET s = Connect(srv.server.port());
  SendAll(s, p::EncodeClient(p::Hello{1, std::string(64, 'c'), 0, 0}));
  auto m = Read(s, 1);
  CHECK(m.size() == 1 && m[0].first == 0x8F && m[0].second[0] == 1);
  CHECK(Closed(s));
  closesocket(s);
  srv.server.Stop();
}

TEST(ServerNoHelloInTimeGetsByeAuth) {
  Server srv;
  CHECK(srv.server.Start());
  SOCKET s = Connect(srv.server.port());
  auto m = Read(s, 1);
  CHECK(m.size() == 1 && m[0].first == 0x8F && m[0].second[0] == 1);
  closesocket(s);
  // A first message that is not Hello: same.
  s = Connect(srv.server.port());
  SendAll(s, p::EncodeClient(p::Ping{1}));
  m = Read(s, 1);
  CHECK(m.size() == 1 && m[0].first == 0x8F && m[0].second[0] == 1);
  closesocket(s);
  srv.server.Stop();
}

TEST(ServerOversizedPreAuthMessageIsAProtocolError) {
  Server srv;
  CHECK(srv.server.Start());
  SOCKET s = Connect(srv.server.port());
  SendAll(s, Bytes{0x13, 0, 0, 0x10, 0x01});
  auto m = Read(s, 1);
  CHECK(m.size() == 1 && m[0].first == 0x8F && m[0].second[0] == 4);
  closesocket(s);
  srv.server.Stop();
}

TEST(ServerArmedTokenOpensASessionOnce) {
  Server srv;
  CHECK(srv.server.Start());
  srv.gate.Arm(kToken, "00000000000000f1", shs::NowMicros());
  SOCKET s = Connect(srv.server.port());
  SendAll(s, p::EncodeClient(p::Hello{1, kToken, 0, 0}));
  auto m = Read(s, 5);  // Accepted, Welcome, Stats, VideoFormat, VideoFrame
  CHECK(m.size() == 5);
  if (m.size() == 5) {
    CHECK(m[0].first == 0x86);
    CHECK(m[1].first == 0x80 && m[1].second == (Bytes{0, 1, 0x02, 0x80, 0x01, 0x68, 2}));
    CHECK(m[2].first == 0x85);
    CHECK(m[3].first == 0x82);
    CHECK(m[4].first == 0x83);
  }
  CHECK(srv.server.sessionActive());
  BOOL nodelay = TRUE;
  setsockopt(s, IPPROTO_TCP, TCP_NODELAY, reinterpret_cast<const char*>(&nodelay), sizeof nodelay);
  // A Pong comes back promptly (no waiting for the session's tick).
  for (int i = 0; i < 5; ++i) {
    const auto t0 = std::chrono::steady_clock::now();
    SendAll(s, p::EncodeClient(p::Ping{77}));
    m = Read(s, 1);
    const auto ms = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t0).count();
    CHECK(m.size() == 1 && m[0].first == 0x81);
    if (ms >= 10) std::fprintf(stderr, "pong took %.1f ms\n", ms);
    CHECK(ms < 10);
  }

  // A second client with an armed token is busy; the used token is refused.
  srv.gate.Arm(std::string(64, 'd'), "00000000000000f2", shs::NowMicros());
  SOCKET s2 = Connect(srv.server.port());
  SendAll(s2, p::EncodeClient(p::Hello{1, std::string(64, 'd'), 0, 0}));
  m = Read(s2, 1);
  CHECK(m.size() == 1 && m[0].first == 0x8F && m[0].second[0] == 2);
  closesocket(s2);
  SOCKET s3 = Connect(srv.server.port());
  SendAll(s3, p::EncodeClient(p::Hello{1, kToken, 0, 0}));
  m = Read(s3, 1);
  CHECK(m.size() == 1 && m[0].first == 0x8F && m[0].second[0] == 1);
  closesocket(s3);

  // The client leaves: the session ends and a new one may start.
  closesocket(s);
  for (int i = 0; i < 50 && srv.server.sessionActive(); ++i) std::this_thread::sleep_for(std::chrono::milliseconds(20));
  CHECK(!srv.server.sessionActive());
  srv.server.Stop();
}

TEST(ServerStopSaysHostStopped) {
  Server srv;
  CHECK(srv.server.Start());
  srv.gate.Arm(kToken, "00000000000000f3", shs::NowMicros());
  SOCKET s = Connect(srv.server.port());
  SendAll(s, p::EncodeClient(p::Hello{1, kToken, 0, 0}));
  Read(s, 5);
  srv.server.Stop();
  auto m = Read(s, 100);
  bool bye = false;
  for (auto& msg : m) bye |= msg.first == 0x8F && msg.second[0] == 3;
  CHECK(bye);
  closesocket(s);
}

TEST(ServerTooManyWaitingConnectionsAreBusy) {
  Server srv;
  CHECK(srv.server.Start());
  std::vector<SOCKET> waiting;
  for (int i = 0; i < 4; ++i) waiting.push_back(Connect(srv.server.port()));
  std::this_thread::sleep_for(std::chrono::milliseconds(50));
  SOCKET extra = Connect(srv.server.port());
  auto m = Read(extra, 1);
  CHECK(m.size() == 1 && m[0].first == 0x8F && m[0].second[0] == 2);
  closesocket(extra);
  for (SOCKET s : waiting) closesocket(s);
  srv.server.Stop();
}

TEST(ServerSkipsAPortInUse) {
  // Hold the first port exclusively.
  SOCKET hold = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  BOOL on = TRUE;
  setsockopt(hold, SOL_SOCKET, SO_EXCLUSIVEADDRUSE, reinterpret_cast<const char*>(&on), sizeof on);
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_port = htons(47380);
  inet_pton(AF_INET, "127.0.0.1", &a.sin_addr);
  const bool held = bind(hold, reinterpret_cast<sockaddr*>(&a), sizeof a) == 0 && listen(hold, 1) == 0;
  Server srv;
  CHECK(srv.server.Start());
  if (held) CHECK(srv.server.port() == 47381);
  srv.server.Stop();
  closesocket(hold);
}

}  // namespace
