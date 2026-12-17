#include <flutter/dart_project.h>
#include <flutter/flutter_view_controller.h>
#include <windows.h>

#include "flutter_window.h"
#include "utils.h"

namespace {

constexpr wchar_t kSingleInstanceMutexName[] =
    L"Local\\ChoriConnectSingleInstanceMutex";
constexpr wchar_t kActivateExistingWindowMsg[] =
    L"ChoriConnectActivateExistingWindow";

// The title shows live speeds while connected, so match the marker the window
// sets on itself. Titles only find versions that do not set it.
BOOL CALLBACK FindMarkedWindow(HWND hwnd, LPARAM result) {
  if (!::GetPropW(hwnd, kMainWindowProp)) {
    return TRUE;
  }
  *reinterpret_cast<HWND*>(result) = hwnd;
  return FALSE;
}

// Returns false when no window exists, which means the previous instance is
// still shutting down (stopping the core) and has nothing left to show.
bool ActivateExistingInstance() {
  HWND existing = nullptr;
  ::EnumWindows(FindMarkedWindow, reinterpret_cast<LPARAM>(&existing));
  if (!existing) {
    existing = ::FindWindowW(L"FLUTTER_RUNNER_WIN32_WINDOW", L"chori");
  }
  if (!existing) {
    existing = ::FindWindowW(L"FLUTTER_RUNNER_WIN32_WINDOW", L"chori DEV");
  }
  if (!existing) {
    return false;
  }
  DWORD pid = 0;
  ::GetWindowThreadProcessId(existing, &pid);
  if (pid != 0) {
    ::AllowSetForegroundWindow(pid);
  }
  const UINT activate_msg =
      ::RegisterWindowMessageW(kActivateExistingWindowMsg);
  if (activate_msg != 0) {
    ::PostMessageW(existing, activate_msg, 0, 0);
  }
  return true;
}

bool HasArg(const std::vector<std::string>& args, const char* flag) {
  for (const auto& arg : args) {
    if (arg == flag) {
      return true;
    }
  }
  return false;
}

}  // namespace

int APIENTRY wWinMain(_In_ HINSTANCE instance, _In_opt_ HINSTANCE prev,
                      _In_ wchar_t *command_line, _In_ int show_command) {
  std::vector<std::string> command_line_arguments =
      GetCommandLineArguments();
  const bool wait_for_relaunch = HasArg(command_line_arguments, "--relaunch");
  const bool start_in_tray = HasArg(command_line_arguments, "--startup");

  HANDLE single_instance_mutex =
      ::CreateMutexW(nullptr, TRUE, kSingleInstanceMutexName);
  bool owns_mutex = false;
  if (!single_instance_mutex) {
    if (::GetLastError() == ERROR_ACCESS_DENIED) {
      if (!start_in_tray) {
        (void)ActivateExistingInstance();
      }
      return EXIT_SUCCESS;
    }
  } else if (::GetLastError() == ERROR_ALREADY_EXISTS) {
    bool acquired = false;
    if (wait_for_relaunch) {
      const DWORD wait_res =
          ::WaitForSingleObject(single_instance_mutex, 5000);
      acquired = (wait_res == WAIT_OBJECT_0 || wait_res == WAIT_ABANDONED);
    } else if (start_in_tray) {
      ::CloseHandle(single_instance_mutex);
      return EXIT_SUCCESS;
    } else if (!ActivateExistingInstance()) {
      // The old instance is exiting: wait for it instead of silently
      // quitting, so a single click after Quit still opens the app.
      const DWORD wait_res =
          ::WaitForSingleObject(single_instance_mutex, 10000);
      acquired = (wait_res == WAIT_OBJECT_0 || wait_res == WAIT_ABANDONED);
      if (!acquired) {
        ::CloseHandle(single_instance_mutex);
        return EXIT_SUCCESS;
      }
    } else {
      ::CloseHandle(single_instance_mutex);
      return EXIT_SUCCESS;
    }
    if (!acquired) {
      ActivateExistingInstance();
      ::CloseHandle(single_instance_mutex);
      return EXIT_SUCCESS;
    }
    owns_mutex = true;
  } else {
    owns_mutex = true;
  }

  // Attach to console when present (e.g., 'flutter run') or create a
  // new console when running with a debugger.
  if (!::AttachConsole(ATTACH_PARENT_PROCESS) && ::IsDebuggerPresent()) {
    CreateAndAttachConsole();
  }

  // Initialize COM, so that it is available for use in the library and/or
  // plugins.
  ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);

  flutter::DartProject project(L"data");

  project.set_dart_entrypoint_arguments(std::move(command_line_arguments));

  FlutterWindow window(project, start_in_tray);
  if (!window.CreateRestored(L"chori")) {
    ::CoUninitialize();
    if (single_instance_mutex) {
      if (owns_mutex) ::ReleaseMutex(single_instance_mutex);
      ::CloseHandle(single_instance_mutex);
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
  if (single_instance_mutex) {
    if (owns_mutex) ::ReleaseMutex(single_instance_mutex);
    ::CloseHandle(single_instance_mutex);
  }
  return EXIT_SUCCESS;
}
