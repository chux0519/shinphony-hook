#include <flutter/dart_project.h>
#include <flutter/flutter_view_controller.h>
#include <windows.h>

#include <algorithm>
#include <string>
#include <vector>

#include "flutter_window.h"
#include "screen_host/host_win.h"
#include "utils.h"

namespace {

// One app per Windows session ("Local\" is per session). The second launch
// brings the running app's window forward, or does nothing when it was
// started at login with --background, and exits.
constexpr const wchar_t kInstanceMutex[] = L"Local\\net.potafree.shinphony.hook";
constexpr const wchar_t kWindowTitle[] = L"Shinphony Hook";

bool HasArgument(const std::vector<std::string>& args, const char* name) {
  return std::find(args.begin(), args.end(), name) != args.end();
}

void ActivateRunningInstance() {
  HWND window = ::FindWindowW(L"FLUTTER_RUNNER_WIN32_WINDOW", kWindowTitle);
  if (window == nullptr) {
    return;
  }
  ::ShowWindow(window, ::IsIconic(window) ? SW_RESTORE : SW_SHOW);
  ::SetForegroundWindow(window);
}

}  // namespace

int APIENTRY wWinMain(_In_ HINSTANCE instance, _In_opt_ HINSTANCE prev,
                      _In_ wchar_t *command_line, _In_ int show_command) {
  std::vector<std::string> command_line_arguments =
      GetCommandLineArguments();

  HANDLE instance_mutex = ::CreateMutexW(nullptr, FALSE, kInstanceMutex);
  if (instance_mutex != nullptr && ::GetLastError() == ERROR_ALREADY_EXISTS) {
    if (!HasArgument(command_line_arguments, "--background")) {
      ActivateRunningInstance();
    }
    ::CloseHandle(instance_mutex);
    return EXIT_SUCCESS;
  }

  // Attach to console when present (e.g., 'flutter run') or create a
  // new console when running with a debugger.
  if (!::AttachConsole(ATTACH_PARENT_PROCESS) && ::IsDebuggerPresent()) {
    CreateAndAttachConsole();
  }

  // Initialize COM, so that it is available for use in the library and/or
  // plugins.
  ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);

  // The Hook state folder: the CLI passes its own with --state-dir when it
  // starts the app for a phone; else SHINPHONY_HOOK_STATE_DIR, else the
  // CLI's default.
  wchar_t env_state_dir[MAX_PATH] = {};
  ::GetEnvironmentVariableW(L"SHINPHONY_HOOK_STATE_DIR", env_state_dir, MAX_PATH);
  wchar_t home[MAX_PATH] = {};
  ::GetEnvironmentVariableW(L"USERPROFILE", home, MAX_PATH);
  const std::wstring state_dir =
      shs::ResolveStateDir(command_line_arguments, env_state_dir, home);

  flutter::DartProject project(L"data");

  project.set_dart_entrypoint_arguments(std::move(command_line_arguments));

  FlutterWindow window(project, state_dir);
  Win32Window::Point origin(10, 10);
  Win32Window::Size size(1280, 720);
  if (!window.Create(kWindowTitle, origin, size)) {
    if (instance_mutex != nullptr) {
      ::CloseHandle(instance_mutex);
    }
    return EXIT_FAILURE;
  }
  window.SetQuitOnClose(true);

  ::MSG msg;
  while (::GetMessage(&msg, nullptr, 0, 0)) {
    ::TranslateMessage(&msg);
    ::DispatchMessage(&msg);
  }

  ::CoUninitialize();
  if (instance_mutex != nullptr) {
    ::CloseHandle(instance_mutex);
  }
  return EXIT_SUCCESS;
}
