#include "animate.h"

#include <windows.h>

#include <cstdio>

namespace bench {

namespace {

struct PaintState {
  int tick = 0;
};

LRESULT CALLBACK WndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  auto* state = reinterpret_cast<PaintState*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_TIMER:
      if (state) ++state->tick;
      InvalidateRect(hwnd, nullptr, FALSE);
      return 0;
    case WM_PAINT: {
      PAINTSTRUCT ps;
      HDC hdc = BeginPaint(hwnd, &ps);
      RECT rc;
      GetClientRect(hwnd, &rc);
      const int w = rc.right, h = rc.bottom;
      HDC mem = CreateCompatibleDC(hdc);
      HBITMAP bmp = CreateCompatibleBitmap(hdc, w, h);
      HGDIOBJ old = SelectObject(mem, bmp);
      const int t = state ? state->tick : 0;
      HBRUSH bg = CreateSolidBrush(RGB(245, 245, 240));
      FillRect(mem, &rc, bg);
      DeleteObject(bg);
      // Scrolling text: like reading a document or a terminal.
      SetBkMode(mem, TRANSPARENT);
      SetTextColor(mem, RGB(30, 30, 30));
      const int lineH = 22;
      const int scroll = (t * 3) % lineH;
      wchar_t line[160];
      for (int y = -scroll, n = (t * 3) / lineH; y < h; y += lineH, ++n) {
        swprintf_s(line, L"%06d  The quick brown fox jumps over the lazy dog. 0123456789 "
                         L"Lorem ipsum dolor sit amet, consectetur adipiscing elit.", n);
        TextOutW(mem, 12, y, line, static_cast<int>(wcslen(line)));
      }
      // A moving coloured bar.
      RECT bar{(t * 8) % (w > 0 ? w : 1), 0, 0, h};
      bar.right = bar.left + w / 12;
      HBRUSH b = CreateSolidBrush(RGB((t * 5) & 255, 120, 200));
      FillRect(mem, &bar, b);
      DeleteObject(b);
      BitBlt(hdc, 0, 0, w, h, mem, 0, 0, SRCCOPY);
      SelectObject(mem, old);
      DeleteObject(bmp);
      DeleteDC(mem);
      EndPaint(hwnd, &ps);
      return 0;
    }
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
}

}  // namespace

void Animator::Start(AnimateMode mode) {
  if (mode == AnimateMode::kNone) return;
  stop_ = false;
  thread_ = std::thread([this, mode] { Run(mode); });
}

void Animator::Stop() {
  stop_ = true;
  if (threadId_) PostThreadMessageW(threadId_, WM_QUIT, 0, 0);
  if (thread_.joinable()) thread_.join();
}

void Animator::Run(AnimateMode mode) {
  threadId_ = GetCurrentThreadId();
  WNDCLASSW wc{};
  wc.lpfnWndProc = WndProc;
  wc.hInstance = GetModuleHandleW(nullptr);
  wc.lpszClassName = L"ScreenHostBenchPattern";
  wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  RegisterClassW(&wc);
  const int sw = GetSystemMetrics(SM_CXSCREEN), sh = GetSystemMetrics(SM_CYSCREEN);
  int x = 0, y = 0, w = sw, h = sh;
  if (mode == AnimateMode::kBox) {
    w = sw / 2;
    h = sh / 2;
    x = (sw - w) / 2;
    y = (sh - h) / 2;
  }
  PaintState state;
  HWND hwnd = CreateWindowExW(WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE, wc.lpszClassName,
                              L"Screen host bench", WS_POPUP, x, y, w, h, nullptr, nullptr, wc.hInstance,
                              nullptr);
  if (!hwnd) return;
  SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(&state));
  ShowWindow(hwnd, SW_SHOWNOACTIVATE);
  SetTimer(hwnd, 1, 15, nullptr);
  MSG msg;
  while (!stop_ && GetMessageW(&msg, nullptr, 0, 0) > 0) {
    TranslateMessage(&msg);
    DispatchMessageW(&msg);
  }
  KillTimer(hwnd, 1);
  DestroyWindow(hwnd);
  UnregisterClassW(wc.lpszClassName, wc.hInstance);
}

}  // namespace bench
