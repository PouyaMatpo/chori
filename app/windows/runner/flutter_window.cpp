#include "flutter_window.h"

#include <flutter/method_result_functions.h>
#include <flutter/standard_method_codec.h>
#include <flutter_windows.h>
#include <shellapi.h>

#include <optional>
#include <vector>

#include "flutter/generated_plugin_registrant.h"
#include "resource.h"
#include "utils.h"

namespace {

constexpr UINT kTrayIconId = 1;
constexpr UINT kTrayIconCallbackMessage = WM_APP + 100;
constexpr UINT_PTR kQuitFallbackTimerId = 2001;
constexpr UINT_PTR kSaveWindowStateTimerId = 2002;
constexpr UINT_PTR kPromoteTrayTimerId = 2003;
constexpr UINT kSaveWindowStateDebounceMs = 300;

constexpr UINT kCmdShowWindow = 1001;
constexpr UINT kCmdModeLocalProxy = 1002;
constexpr UINT kCmdModeSystemProxy = 1003;
constexpr UINT kCmdModeTun = 1004;
constexpr UINT kCmdQuit = 1005;
constexpr UINT kCmdResetWindowPosition = 1006;

UINT GetMonitorDpi(HMONITOR monitor) {
  if (!monitor) {
    return 96;
  }
  UINT dpi = ::FlutterDesktopGetDpiForMonitor(monitor);
  return dpi == 0 ? 96 : dpi;
}

constexpr wchar_t kRunRegKey[] =
    L"Software\\Microsoft\\Windows\\CurrentVersion\\Run";
constexpr wchar_t kStartupApprovedRegKey[] =
    L"Software\\Microsoft\\Windows\\CurrentVersion\\Explorer\\StartupApproved\\Run";
constexpr wchar_t kStartupValueName[] = L"ChoriConnect";
constexpr wchar_t kStartupTaskName[] = L"ChoriConnectStartup";

bool RunSchtasksHidden(const std::wstring& args, DWORD* exit_code_out = nullptr) {
  std::wstring cmd = L"schtasks.exe " + args;
  std::vector<wchar_t> cmd_buf(cmd.begin(), cmd.end());
  cmd_buf.push_back(L'\0');

  STARTUPINFOW si{};
  si.cb = sizeof(si);
  si.dwFlags = STARTF_USESHOWWINDOW;
  si.wShowWindow = SW_HIDE;
  PROCESS_INFORMATION pi{};

  if (!::CreateProcessW(nullptr, cmd_buf.data(), nullptr, nullptr, FALSE,
                        CREATE_NO_WINDOW, nullptr, nullptr, &si, &pi)) {
    return false;
  }
  ::WaitForSingleObject(pi.hProcess, 5000);
  DWORD code = 1;
  ::GetExitCodeProcess(pi.hProcess, &code);
  ::CloseHandle(pi.hThread);
  ::CloseHandle(pi.hProcess);
  if (exit_code_out) {
    *exit_code_out = code;
  }
  return code == 0;
}

std::wstring GetCurrentExePath() {
  std::vector<wchar_t> buf(MAX_PATH);
  while (true) {
    DWORD len = ::GetModuleFileNameW(nullptr, buf.data(),
                                     static_cast<DWORD>(buf.size()));
    if (len == 0) {
      return L"";
    }
    if (len < buf.size() - 1) {
      return std::wstring(buf.data(), len);
    }
    if (buf.size() >= 32768) {
      return L"";
    }
    buf.resize(buf.size() * 2);
  }
}

enum class TrayPromotion { kNotListed, kAlreadySet, kPromoted };

// Windows 11 hides new tray icons in the overflow menu. Shows ours once, and
// leaves it alone when the user has already chosen.
TrayPromotion PromoteTrayIcon() {
  std::wstring exe = GetCurrentExePath();
  HKEY root = nullptr;
  if (exe.empty() ||
      ::RegOpenKeyExW(HKEY_CURRENT_USER, L"Control Panel\\NotifyIconSettings",
                      0, KEY_READ, &root) != ERROR_SUCCESS) {
    return TrayPromotion::kNotListed;
  }
  TrayPromotion result = TrayPromotion::kNotListed;
  wchar_t name[256];
  for (DWORD i = 0; result == TrayPromotion::kNotListed; ++i) {
    DWORD name_len = 256;
    if (::RegEnumKeyExW(root, i, name, &name_len, nullptr, nullptr, nullptr,
                        nullptr) != ERROR_SUCCESS) {
      break;
    }
    wchar_t path[1024];
    DWORD path_size = sizeof(path);
    if (::RegGetValueW(root, name, L"ExecutablePath", RRF_RT_REG_SZ, nullptr,
                       path, &path_size) != ERROR_SUCCESS) {
      continue;
    }
    // Known folders are stored as "{GUID}\\chori\\chori.exe".
    std::wstring listed = path;
    if (!listed.empty() && listed[0] == L'{') {
      const size_t end = listed.find(L'}');
      listed = end == std::wstring::npos ? L"" : listed.substr(end + 1);
    }
    if (listed.empty() || listed.size() > exe.size() ||
        ::_wcsicmp(exe.c_str() + exe.size() - listed.size(),
                   listed.c_str()) != 0) {
      continue;
    }
    if (::RegGetValueW(root, name, L"IsPromoted", RRF_RT_REG_DWORD, nullptr,
                       nullptr, nullptr) == ERROR_SUCCESS) {
      result = TrayPromotion::kAlreadySet;
      break;
    }
    const DWORD promoted = 1;
    result = ::RegSetKeyValueW(root, name, L"IsPromoted", REG_DWORD, &promoted,
                               sizeof(promoted)) == ERROR_SUCCESS
                 ? TrayPromotion::kPromoted
                 : TrayPromotion::kAlreadySet;
  }
  ::RegCloseKey(root);
  return result;
}

void DeleteStartupApprovedOverride() {
  HKEY approved_key = nullptr;
  if (::RegOpenKeyExW(HKEY_CURRENT_USER, kStartupApprovedRegKey, 0,
                      KEY_SET_VALUE, &approved_key) == ERROR_SUCCESS) {
    ::RegDeleteValueW(approved_key, kStartupValueName);
    ::RegCloseKey(approved_key);
  }
}

}  // namespace

FlutterWindow::FlutterWindow(const flutter::DartProject& project,
                             bool start_in_tray)
    : project_(project), start_in_tray_(start_in_tray) {
  if (start_in_tray_) {
    window_visible_ = false;
  }
}

FlutterWindow::~FlutterWindow() {}

bool FlutterWindow::CreateRestored(const std::wstring& title) {
  window_state_path_ = chori_window::GetWindowStateFilePath();
  const auto saved = chori_window::LoadWindowStateFromFile(window_state_path_);
  const auto monitors = chori_window::CollectMonitorInfos(GetMonitorDpi);
  const chori_window::WindowBounds resolved =
      chori_window::ResolveInitialWindowBounds(saved, monitors);

  last_normal_bounds_ = resolved;
  last_normal_bounds_.maximized = false;
  has_normal_bounds_ = true;
  is_maximized_ = resolved.maximized;
  window_state_dirty_ =
      !saved.has_value() || resolved.x != saved->x || resolved.y != saved->y ||
      resolved.width != saved->width || resolved.height != saved->height ||
      resolved.dpi != saved->dpi;

  if (!CreateWithPhysicalBounds(title, resolved.x, resolved.y, resolved.width,
                                resolved.height, resolved.maximized)) {
    return false;
  }

  if (!is_maximized_) {
    CaptureCurrentBoundsIfNormal();
  }
  placement_tracking_ready_ = true;
  if (window_state_dirty_) {
    SaveWindowStateNow();
  }
  return true;
}

bool FlutterWindow::OnCreate() {
  if (!Win32Window::OnCreate()) {
    return false;
  }

  RECT frame = GetClientArea();

  // The size here must match the window dimensions to avoid unnecessary surface
  // creation / destruction in the startup path.
  flutter_controller_ = std::make_unique<flutter::FlutterViewController>(
      frame.right - frame.left, frame.bottom - frame.top, project_);
  // Ensure that basic setup of the controller was successful.
  if (!flutter_controller_->engine() || !flutter_controller_->view()) {
    return false;
  }
  RegisterPlugins(flutter_controller_->engine());
  SetChildContent(flutter_controller_->view()->GetNativeWindow());

  SetupTrayChannel();
  SetupStartupChannel();
  taskbar_created_msg_ = ::RegisterWindowMessageW(L"TaskbarCreated");
  activate_instance_msg_ =
      ::RegisterWindowMessageW(L"ChoriConnectActivateExistingWindow");
  if (activate_instance_msg_ != 0) {
    ::ChangeWindowMessageFilterEx(GetHandle(), activate_instance_msg_,
                                   MSGFLT_ALLOW, nullptr);
  }
  ::SetPropW(GetHandle(), kMainWindowProp, reinterpret_cast<HANDLE>(1));
  // Explorer runs without admin rights, so its message must be let through.
  taskbar_button_created_msg_ =
      ::RegisterWindowMessageW(L"TaskbarButtonCreated");
  if (taskbar_button_created_msg_ != 0) {
    ::ChangeWindowMessageFilterEx(GetHandle(), taskbar_button_created_msg_,
                                   MSGFLT_ALLOW, nullptr);
  }
  AddTrayIcon();
  ::SetTimer(GetHandle(), kPromoteTrayTimerId, 1000, nullptr);

  flutter_controller_->engine()->SetNextFrameCallback([&]() {
    if (start_in_tray_) {
      this->NotifyWindowVisibilityChanged(false);
    } else {
      this->Show();
      if (HWND hwnd = this->GetHandle()) {
        ::SetForegroundWindow(hwnd);
      }
    }
  });

  // Flutter can complete the first frame before the "show window" callback is
  // registered. The following call ensures a frame is pending to ensure the
  // window is shown. It is a no-op if the first frame hasn't completed yet.
  flutter_controller_->ForceRedraw();

  return true;
}

void FlutterWindow::OnDestroy() {
  HWND hwnd = GetHandle();
  if (hwnd) {
    ::KillTimer(hwnd, kQuitFallbackTimerId);
    ::KillTimer(hwnd, kSaveWindowStateTimerId);
    ::KillTimer(hwnd, kPromoteTrayTimerId);
    if (placement_tracking_ready_) {
      if (window_state_dirty_) {
        SaveWindowStateNow();
      }
      placement_tracking_ready_ = false;
    }
  }
  RemoveTrayIcon();
  if (hwnd) {
    ::RemovePropW(hwnd, kMainWindowProp);
  }
  if (taskbar_) {
    taskbar_->Release();
    taskbar_ = nullptr;
  }
  if (tray_icon_) {
    ::DestroyIcon(tray_icon_);
    tray_icon_ = nullptr;
  }
  tray_channel_.reset();
  startup_channel_.reset();

  if (flutter_controller_) {
    flutter_controller_ = nullptr;
  }

  Win32Window::OnDestroy();
}

void FlutterWindow::SetupTrayChannel() {
  tray_channel_ =
      std::make_unique<flutter::MethodChannel<flutter::EncodableValue>>(
          flutter_controller_->engine()->messenger(),
          "dev.choriconnect/desktop_tray",
          &flutter::StandardMethodCodec::GetInstance());

  tray_channel_->SetMethodCallHandler(
      [this](const flutter::MethodCall<flutter::EncodableValue>& call,
             std::unique_ptr<flutter::MethodResult<flutter::EncodableValue>>
                 result) {
        if (call.method_name() == "syncState") {
          const auto* args =
              std::get_if<flutter::EncodableMap>(call.arguments());
          if (args) {
            auto mode_it = args->find(flutter::EncodableValue("tunnelMode"));
            if (mode_it != args->end()) {
              if (const auto* s = std::get_if<std::string>(&mode_it->second)) {
                tunnel_mode_ = *s;
              }
            }
            auto busy_it =
                args->find(flutter::EncodableValue("busyConnecting"));
            if (busy_it != args->end()) {
              if (const auto* b = std::get_if<bool>(&busy_it->second)) {
                tunnel_busy_ = *b;
              }
            }
            auto close_it =
                args->find(flutter::EncodableValue("closeBehavior"));
            if (close_it != args->end()) {
              if (const auto* s = std::get_if<std::string>(&close_it->second)) {
                minimize_to_tray_ = (*s != "exit_app");
              }
            }
            auto badge_it = args->find(flutter::EncodableValue("badge"));
            if (badge_it != args->end()) {
              if (const auto* b = std::get_if<std::string>(&badge_it->second)) {
                SetBadge(StatusBadgeFromName(*b));
              }
            }
            auto dev_it = args->find(flutter::EncodableValue("isDev"));
            if (dev_it != args->end()) {
              if (const auto* b = std::get_if<bool>(&dev_it->second)) {
                if (is_dev_ != *b) {
                  is_dev_ = *b;
                  SetHoverText(AppName(), AppName());
                }
              }
            }
          }
          result->Success();
          return;
        }
        if (call.method_name() == "setDevMode") {
          const auto* args =
              std::get_if<flutter::EncodableMap>(call.arguments());
          if (args) {
            auto dev_it = args->find(flutter::EncodableValue("isDev"));
            if (dev_it != args->end()) {
              if (const auto* b = std::get_if<bool>(&dev_it->second)) {
                if (is_dev_ != *b) {
                  is_dev_ = *b;
                  SetHoverText(AppName(), AppName());
                }
              }
            }
          }
          result->Success();
          return;
        }
        if (call.method_name() == "setHoverText") {
          const auto* args =
              std::get_if<flutter::EncodableMap>(call.arguments());
          if (args) {
            auto text = [args](const char* key) {
              auto it = args->find(flutter::EncodableValue(key));
              const auto* s = it == args->end()
                                  ? nullptr
                                  : std::get_if<std::string>(&it->second);
              return s ? Utf16FromUtf8(*s) : std::wstring();
            };
            SetHoverText(text("title"), text("tooltip"));
          }
          result->Success();
          return;
        }
        if (call.method_name() == "removeTrayIcon") {
          RemoveTrayIcon();
          // After a log out the window stays open with nothing connected.
          SetBadge(StatusBadge::kOff);
          SetHoverText(AppName(), AppName());
          result->Success();
          return;
        }
        result->NotImplemented();
      });
}

void FlutterWindow::SetupStartupChannel() {
  startup_channel_ =
      std::make_unique<flutter::MethodChannel<flutter::EncodableValue>>(
          flutter_controller_->engine()->messenger(),
          "dev.choriconnect/startup",
          &flutter::StandardMethodCodec::GetInstance());

  startup_channel_->SetMethodCallHandler(
      [this](const flutter::MethodCall<flutter::EncodableValue>& call,
             std::unique_ptr<flutter::MethodResult<flutter::EncodableValue>>
                 result) {
        if (call.method_name() == "isEnabled") {
          result->Success(flutter::EncodableValue(IsRunAtStartupEnabled()));
          return;
        }
        if (call.method_name() == "setEnabled") {
          const auto* args =
              std::get_if<flutter::EncodableMap>(call.arguments());
          bool enabled = false;
          if (args) {
            auto it = args->find(flutter::EncodableValue("enabled"));
            if (it != args->end()) {
              if (const auto* b = std::get_if<bool>(&it->second)) {
                enabled = *b;
              }
            }
          }
          std::string error;
          if (SetRunAtStartup(enabled, &error)) {
            result->Success(flutter::EncodableValue(enabled));
          } else {
            result->Error("startup_error", error);
          }
          return;
        }
        result->NotImplemented();
      });
}

bool FlutterWindow::IsRunAtStartupEnabled() const {
  DWORD code = 1;
  if (RunSchtasksHidden(std::wstring(L"/Query /TN \"") + kStartupTaskName + L"\"", &code) &&
      code == 0) {
    return true;
  }
  return false;
}

bool FlutterWindow::SetRunAtStartup(bool enabled, std::string* error_message) {
  // Always clean up legacy HKCU\...\Run entry since elevated binaries cannot
  // start via HKCU\Run under Windows UAC.
  HKEY legacy_key = nullptr;
  if (::RegOpenKeyExW(HKEY_CURRENT_USER, kRunRegKey, 0, KEY_SET_VALUE,
                      &legacy_key) == ERROR_SUCCESS) {
    ::RegDeleteValueW(legacy_key, kStartupValueName);
    ::RegCloseKey(legacy_key);
  }
  DeleteStartupApprovedOverride();

  if (enabled) {
    std::wstring exe_path = GetCurrentExePath();
    if (exe_path.empty()) {
      if (error_message) {
        *error_message = "Failed to resolve executable path";
      }
      return false;
    }
    std::wstring args = std::wstring(L"/Create /TN \"") + kStartupTaskName +
                        L"\" /TR \"\\\"" + exe_path +
                        L"\\\" --startup\" /SC ONLOGON /RL HIGHEST /F";
    DWORD code = 1;
    if (!RunSchtasksHidden(args, &code)) {
      if (error_message) {
        *error_message =
            "Failed to create elevated startup task (exit code " +
            std::to_string(code) + ")";
      }
      return false;
    }
    return true;
  }

  DWORD code = 1;
  RunSchtasksHidden(std::wstring(L"/Delete /TN \"") + kStartupTaskName + L"\" /F",
                    &code);
  return true;
}

std::wstring FlutterWindow::AppName() const {
  return is_dev_ ? L"chori DEV" : L"chori";
}

void FlutterWindow::AddTrayIcon() {
  tray_added_ = SendTrayIcon(NIM_ADD) || SendTrayIcon(NIM_MODIFY);
}

bool FlutterWindow::SendTrayIcon(DWORD action) {
  HWND hwnd = GetHandle();
  if (!hwnd) {
    return false;
  }
  const int size = ::GetSystemMetrics(SM_CXSMICON);
  HICON base = static_cast<HICON>(
      ::LoadImageW(::GetModuleHandleW(nullptr), MAKEINTRESOURCEW(IDI_APP_ICON),
                   IMAGE_ICON, size, size, LR_DEFAULTCOLOR));
  HICON icon = CreateBadgedIcon(base, size, badge_);
  if (!icon) {
    icon = base;
  } else if (base) {
    ::DestroyIcon(base);
  }

  NOTIFYICONDATAW nid{};
  nid.cbSize = sizeof(NOTIFYICONDATAW);
  nid.hWnd = hwnd;
  nid.uID = kTrayIconId;
  nid.uFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP;
  nid.uCallbackMessage = kTrayIconCallbackMessage;
  nid.hIcon = icon;
  wcsncpy_s(nid.szTip, tooltip_.empty() ? AppName().c_str() : tooltip_.c_str(),
            _TRUNCATE);
  const bool sent = ::Shell_NotifyIconW(action, &nid) != FALSE;

  if (tray_icon_) {
    ::DestroyIcon(tray_icon_);
  }
  tray_icon_ = icon;
  return sent;
}

void FlutterWindow::UpdateTaskbarBadge() {
  HWND hwnd = GetHandle();
  if (!hwnd || !taskbar_) {
    return;
  }
  HICON icon =
      CreateBadgeOverlayIcon(::GetSystemMetrics(SM_CXSMICON), badge_);
  taskbar_->SetOverlayIcon(hwnd, icon, StatusBadgeLabel(badge_));
  if (icon) {
    ::DestroyIcon(icon);  // The taskbar keeps its own copy.
  }
}

void FlutterWindow::SetBadge(StatusBadge badge) {
  if (badge_ == badge) {
    return;
  }
  badge_ = badge;
  if (tray_added_) {
    SendTrayIcon(NIM_MODIFY);
  }
  UpdateTaskbarBadge();
}

// The taskbar button shows the window title on hover, the tray its tooltip.
void FlutterWindow::SetHoverText(const std::wstring& title,
                                 const std::wstring& tooltip) {
  HWND hwnd = GetHandle();
  if (!hwnd) {
    return;
  }
  ::SetWindowTextW(hwnd, title.empty() ? AppName().c_str() : title.c_str());
  if (tooltip_ == tooltip) {
    return;
  }
  tooltip_ = tooltip;
  if (!tray_added_) {
    return;
  }
  NOTIFYICONDATAW nid{};
  nid.cbSize = sizeof(NOTIFYICONDATAW);
  nid.hWnd = hwnd;
  nid.uID = kTrayIconId;
  nid.uFlags = NIF_TIP;
  wcsncpy_s(nid.szTip, tooltip_.empty() ? AppName().c_str() : tooltip_.c_str(),
            _TRUNCATE);
  ::Shell_NotifyIconW(NIM_MODIFY, &nid);
}

void FlutterWindow::RemoveTrayIcon() {
  HWND hwnd = GetHandle();
  if (!tray_added_ || !hwnd) {
    return;
  }
  NOTIFYICONDATAW nid{};
  nid.cbSize = sizeof(NOTIFYICONDATAW);
  nid.hWnd = hwnd;
  nid.uID = kTrayIconId;
  ::Shell_NotifyIconW(NIM_DELETE, &nid);
  tray_added_ = false;
}

void FlutterWindow::RestoreFromTray() {
  HWND hwnd = GetHandle();
  if (!hwnd) {
    return;
  }
  EnsureVisibleOnActiveMonitor();
  if (!::IsWindowVisible(hwnd)) {
    ::ShowWindow(hwnd, is_maximized_ ? SW_SHOWMAXIMIZED : SW_SHOW);
  }
  if (::IsIconic(hwnd)) {
    ::ShowWindow(hwnd, SW_RESTORE);
  }
  ::SetForegroundWindow(hwnd);
  NotifyWindowVisibilityChanged(true);
  if (flutter_controller_) {
    flutter_controller_->ForceRedraw();
  }
}

void FlutterWindow::ResetWindowPosition() {
  HWND hwnd = GetHandle();
  if (!hwnd) {
    return;
  }
  const auto monitors = chori_window::CollectMonitorInfos(GetMonitorDpi);
  if (monitors.empty()) {
    RestoreFromTray();
    return;
  }

  CaptureCurrentBoundsIfNormal();
  chori_window::WindowBounds current =
      has_normal_bounds_
          ? last_normal_bounds_
          : chori_window::WindowBounds{
                0,
                0,
                chori_window::kDefaultWindowWidthDip,
                chori_window::kDefaultWindowHeightDip,
                false,
                96,
            };

  const chori_window::WindowBounds centered =
      chori_window::ComputePrimaryCenterBounds(current, monitors);

  ::KillTimer(hwnd, kSaveWindowStateTimerId);
  suppress_dpi_change_move_ = true;
  const bool was_hidden = (::IsWindowVisible(hwnd) == FALSE);
  if (::IsZoomed(hwnd) || ::IsIconic(hwnd)) {
    ::ShowWindow(hwnd, SW_RESTORE);
  }
  ::SetWindowPos(hwnd, nullptr, centered.x, centered.y, centered.width,
                 centered.height,
                 SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED);
  if (was_hidden || !::IsWindowVisible(hwnd)) {
    ::ShowWindow(hwnd, SW_SHOWNORMAL);
  }
  ::SetForegroundWindow(hwnd);
  suppress_dpi_change_move_ = false;

  is_maximized_ = false;
  last_normal_bounds_ = centered;
  has_normal_bounds_ = true;
  CaptureCurrentBoundsIfNormal();
  window_state_dirty_ = true;
  SaveWindowStateNow();
}

void FlutterWindow::EnsureVisibleOnActiveMonitor() {
  HWND hwnd = GetHandle();
  if (!hwnd || ::IsIconic(hwnd) || !has_normal_bounds_) {
    return;
  }
  const auto monitors = chori_window::CollectMonitorInfos(GetMonitorDpi);
  if (monitors.empty()) {
    return;
  }
  if (is_maximized_ || ::IsZoomed(hwnd)) {
    if (::MonitorFromWindow(hwnd, MONITOR_DEFAULTTONULL) != nullptr) {
      return;
    }
    const chori_window::WindowBounds rescued =
        chori_window::ResolveInitialWindowBounds(last_normal_bounds_, monitors);
    suppress_dpi_change_move_ = true;
    ::ShowWindow(hwnd, SW_RESTORE);
    ::SetWindowPos(hwnd, nullptr, rescued.x, rescued.y, rescued.width,
                   rescued.height,
                   SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED);
    ::ShowWindow(hwnd, SW_SHOWMAXIMIZED);
    suppress_dpi_change_move_ = false;
    last_normal_bounds_ = rescued;
    last_normal_bounds_.maximized = false;
    window_state_dirty_ = true;
    SaveWindowStateNow();
    return;
  }

  const chori_window::WindowBounds resolved =
      chori_window::ResolveInitialWindowBounds(last_normal_bounds_, monitors);
  if (resolved.x != last_normal_bounds_.x ||
      resolved.y != last_normal_bounds_.y ||
      resolved.width != last_normal_bounds_.width ||
      resolved.height != last_normal_bounds_.height ||
      resolved.dpi != last_normal_bounds_.dpi) {
    suppress_dpi_change_move_ = true;
    ::SetWindowPos(hwnd, nullptr, resolved.x, resolved.y, resolved.width,
                   resolved.height,
                   SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED);
    suppress_dpi_change_move_ = false;
    last_normal_bounds_ = resolved;
    last_normal_bounds_.maximized = false;
    CaptureCurrentBoundsIfNormal();
    window_state_dirty_ = true;
    SaveWindowStateNow();
  }
}

void FlutterWindow::CaptureCurrentBoundsIfNormal() {
  HWND hwnd = GetHandle();
  if (!hwnd || ::IsIconic(hwnd) || ::IsZoomed(hwnd)) {
    return;
  }
  RECT rc{};
  if (!::GetWindowRect(hwnd, &rc)) {
    return;
  }
  const int w = rc.right - rc.left;
  const int h = rc.bottom - rc.top;
  if (w <= 0 || h <= 0 || rc.left <= -32000 || rc.top <= -32000) {
    return;
  }
  HMONITOR monitor = ::MonitorFromRect(&rc, MONITOR_DEFAULTTONEAREST);
  last_normal_bounds_.x = rc.left;
  last_normal_bounds_.y = rc.top;
  last_normal_bounds_.width = w;
  last_normal_bounds_.height = h;
  last_normal_bounds_.maximized = false;
  last_normal_bounds_.dpi = GetMonitorDpi(monitor);
  has_normal_bounds_ = true;
}

void FlutterWindow::ScheduleWindowStateSave() {
  window_state_dirty_ = true;
  HWND hwnd = GetHandle();
  if (hwnd) {
    ::SetTimer(hwnd, kSaveWindowStateTimerId, kSaveWindowStateDebounceMs,
               nullptr);
  }
}

void FlutterWindow::SaveWindowStateNow() {
  if (!has_normal_bounds_ || window_state_path_.empty()) {
    return;
  }
  chori_window::WindowBounds to_save = last_normal_bounds_;
  to_save.maximized = is_maximized_;
  chori_window::SaveWindowStateToFile(window_state_path_, to_save);
  window_state_dirty_ = false;
}

void FlutterWindow::ShowTrayContextMenu() {
  HWND hwnd = GetHandle();
  if (!hwnd) {
    return;
  }
  POINT pt{};
  ::GetCursorPos(&pt);

  HMENU menu = ::CreatePopupMenu();
  HMENU tunnel_menu = ::CreatePopupMenu();
  if (!menu || !tunnel_menu) {
    if (tunnel_menu) ::DestroyMenu(tunnel_menu);
    if (menu) ::DestroyMenu(menu);
    return;
  }

  UINT mode_flags = MF_STRING | (tunnel_busy_ ? MF_GRAYED : MF_ENABLED);
  ::AppendMenuW(tunnel_menu, mode_flags, kCmdModeLocalProxy,
                L"Local Proxy");
  ::AppendMenuW(tunnel_menu, mode_flags, kCmdModeSystemProxy,
                L"System proxy");
  ::AppendMenuW(tunnel_menu, mode_flags, kCmdModeTun, L"System VPN");

  UINT checked_cmd = kCmdModeLocalProxy;
  if (tunnel_mode_ == "system_proxy") {
    checked_cmd = kCmdModeSystemProxy;
  } else if (tunnel_mode_ == "tun") {
    checked_cmd = kCmdModeTun;
  }
  ::CheckMenuRadioItem(tunnel_menu, kCmdModeLocalProxy, kCmdModeTun,
                       checked_cmd, MF_BYCOMMAND);

  ::AppendMenuW(menu, MF_STRING, kCmdShowWindow,
                is_dev_ ? L"Open chori DEV" : L"Open chori");
  ::SetMenuDefaultItem(menu, kCmdShowWindow, FALSE);
  ::AppendMenuW(menu, MF_STRING, kCmdResetWindowPosition,
                L"Reset Window Position");
  ::AppendMenuW(menu, MF_SEPARATOR, 0, nullptr);
  ::AppendMenuW(menu, MF_POPUP, reinterpret_cast<UINT_PTR>(tunnel_menu),
                L"Mode");
  ::AppendMenuW(menu, MF_SEPARATOR, 0, nullptr);
  ::AppendMenuW(menu, MF_STRING, kCmdQuit, L"Quit");

  ::SetForegroundWindow(hwnd);
  UINT cmd = static_cast<UINT>(
      ::TrackPopupMenu(menu, TPM_RETURNCMD | TPM_RIGHTBUTTON | TPM_NONOTIFY,
                       pt.x, pt.y, 0, hwnd, nullptr));
  ::PostMessage(hwnd, WM_NULL, 0, 0);
  ::DestroyMenu(menu);

  switch (cmd) {
    case kCmdShowWindow:
      RestoreFromTray();
      break;
    case kCmdResetWindowPosition:
      ResetWindowPosition();
      break;
    case kCmdModeLocalProxy:
      NotifyTunnelModeSelected("local_proxy");
      break;
    case kCmdModeSystemProxy:
      NotifyTunnelModeSelected("system_proxy");
      break;
    case kCmdModeTun:
      NotifyTunnelModeSelected("tun");
      break;
    case kCmdQuit:
      RestoreFromTray();
      RequestAppQuit();
      break;
    default:
      break;
  }
}

void FlutterWindow::NotifyTunnelModeSelected(const std::string& mode) {
  if (!tray_channel_ || tunnel_busy_) {
    return;
  }
  tray_channel_->InvokeMethod(
      "onTunnelModeSelected", std::make_unique<flutter::EncodableValue>(mode));
}

void FlutterWindow::NotifyWindowVisibilityChanged(bool visible) {
  if (window_visible_ == visible) {
    return;
  }
  window_visible_ = visible;
  if (!tray_channel_) {
    return;
  }
  tray_channel_->InvokeMethod(
      "onWindowVisibilityChanged",
      std::make_unique<flutter::EncodableValue>(visible));
}

void FlutterWindow::RequestAppQuit() {
  if (quit_in_progress_) {
    return;
  }
  quit_in_progress_ = true;
  HWND hwnd = GetHandle();
  if (!tray_channel_ || !hwnd) {
    ForceQuitNow();
    return;
  }
  ::SetTimer(hwnd, kQuitFallbackTimerId, 12000, nullptr);
  tray_channel_->InvokeMethod(
      "onQuitRequested", nullptr,
      std::make_unique<flutter::MethodResultFunctions<flutter::EncodableValue>>(
          [this](const flutter::EncodableValue*) { ForceQuitNow(); },
          [this](const std::string&, const std::string&,
                 const flutter::EncodableValue*) { ForceQuitNow(); },
          [this]() { ForceQuitNow(); }));
}

void FlutterWindow::ForceQuitNow() {
  if (force_quit_) {
    return;
  }
  force_quit_ = true;
  HWND hwnd = GetHandle();
  if (hwnd) {
    ::KillTimer(hwnd, kQuitFallbackTimerId);
    RemoveTrayIcon();
    ::PostMessage(hwnd, WM_CLOSE, 0, 0);
  }
}

LRESULT
FlutterWindow::MessageHandler(HWND hwnd, UINT const message,
                              WPARAM const wparam,
                              LPARAM const lparam) noexcept {
  // Give Flutter, including plugins, an opportunity to handle window messages.
  if (flutter_controller_) {
    std::optional<LRESULT> result =
        flutter_controller_->HandleTopLevelWindowProc(hwnd, message, wparam,
                                                      lparam);
    if (result) {
      return *result;
    }
  }

  if (taskbar_created_msg_ != 0 && message == taskbar_created_msg_) {
    AddTrayIcon();
    return 0;
  }
  if (taskbar_button_created_msg_ != 0 &&
      message == taskbar_button_created_msg_) {
    // Sent each time the button appears, which drops any earlier badge.
    if (!taskbar_ &&
        SUCCEEDED(::CoCreateInstance(CLSID_TaskbarList, nullptr,
                                     CLSCTX_INPROC_SERVER,
                                     IID_PPV_ARGS(&taskbar_))) &&
        FAILED(taskbar_->HrInit())) {
      taskbar_->Release();
      taskbar_ = nullptr;
    }
    UpdateTaskbarBadge();
    return 0;
  }
  if (activate_instance_msg_ != 0 && message == activate_instance_msg_) {
    RestoreFromTray();
    return 0;
  }

  switch (message) {
    case WM_FONTCHANGE:
      flutter_controller_->engine()->ReloadSystemFonts();
      break;

    case kTrayIconCallbackMessage: {
      UINT event_msg = LOWORD(lparam);
      if (event_msg == WM_LBUTTONUP || event_msg == WM_LBUTTONDBLCLK) {
        RestoreFromTray();
      } else if (event_msg == WM_RBUTTONUP || event_msg == WM_CONTEXTMENU) {
        ShowTrayContextMenu();
      }
      return 0;
    }

    case WM_GETMINMAXINFO: {
      if (suppress_dpi_change_move_) {
        break;
      }
      auto* mmi = reinterpret_cast<MINMAXINFO*>(lparam);
      if (mmi) {
        HMONITOR monitor =
            ::MonitorFromWindow(hwnd, MONITOR_DEFAULTTONEAREST);
        UINT dpi = GetMonitorDpi(monitor);
        LONG min_w = chori_window::ScaleByDpi(
            chori_window::kMinWindowWidthDip, dpi, 96);
        LONG min_h = chori_window::ScaleByDpi(
            chori_window::kMinWindowHeightDip, dpi, 96);
        if (monitor) {
          MONITORINFO mi{};
          mi.cbSize = sizeof(MONITORINFO);
          if (::GetMonitorInfoW(monitor, &mi)) {
            LONG work_w = mi.rcWork.right - mi.rcWork.left;
            LONG work_h = mi.rcWork.bottom - mi.rcWork.top;
            if (work_w > 0 && min_w > work_w) min_w = work_w;
            if (work_h > 0 && min_h > work_h) min_h = work_h;
          }
        }
        mmi->ptMinTrackSize.x = min_w;
        mmi->ptMinTrackSize.y = min_h;
        return 0;
      }
      break;
    }

    case WM_MOVE:
      if (placement_tracking_ready_ && !::IsIconic(hwnd) && !::IsZoomed(hwnd)) {
        CaptureCurrentBoundsIfNormal();
        ScheduleWindowStateSave();
      }
      break;

    case WM_SHOWWINDOW:
      NotifyWindowVisibilityChanged(wparam != FALSE && !::IsIconic(hwnd));
      break;

    case WM_SIZE:
      if (wparam == SIZE_MINIMIZED) {
        NotifyWindowVisibilityChanged(false);
      } else if ((wparam == SIZE_RESTORED || wparam == SIZE_MAXIMIZED) &&
                 ::IsWindowVisible(hwnd)) {
        NotifyWindowVisibilityChanged(true);
      }
      if (placement_tracking_ready_) {
        if (wparam == SIZE_MAXIMIZED) {
          is_maximized_ = true;
          ScheduleWindowStateSave();
        } else if (wparam == SIZE_RESTORED) {
          is_maximized_ = false;
          CaptureCurrentBoundsIfNormal();
          ScheduleWindowStateSave();
        }
      }
      break;

    case WM_EXITSIZEMOVE:
      if (placement_tracking_ready_) {
        if (!::IsIconic(hwnd) && !::IsZoomed(hwnd)) {
          is_maximized_ = false;
          CaptureCurrentBoundsIfNormal();
        }
        ::KillTimer(hwnd, kSaveWindowStateTimerId);
        SaveWindowStateNow();
      }
      break;

    case WM_DPICHANGED:
      if (suppress_dpi_change_move_) {
        return 0;
      }
      if (placement_tracking_ready_) {
        ScheduleWindowStateSave();
      }
      break;

    case WM_TIMER:
      if (wparam == kQuitFallbackTimerId) {
        ForceQuitNow();
        return 0;
      }
      if (wparam == kSaveWindowStateTimerId) {
        ::KillTimer(hwnd, kSaveWindowStateTimerId);
        SaveWindowStateNow();
        return 0;
      }
      if (wparam == kPromoteTrayTimerId) {
        // Explorer lists a new icon a moment after it is added.
        const TrayPromotion result = PromoteTrayIcon();
        if (result != TrayPromotion::kNotListed || ++promote_attempts_ >= 10) {
          ::KillTimer(hwnd, kPromoteTrayTimerId);
        }
        if (result == TrayPromotion::kPromoted && tray_added_) {
          RemoveTrayIcon();
          AddTrayIcon();
        }
        return 0;
      }
      break;

    case WM_QUERYENDSESSION:
      if (!quit_in_progress_) {
        RequestAppQuit();
      }
      return TRUE;

    case WM_ENDSESSION:
      if (wparam == TRUE) {
        if (placement_tracking_ready_) {
          ::KillTimer(hwnd, kSaveWindowStateTimerId);
          SaveWindowStateNow();
        }
        if (!force_quit_) {
          if (!quit_in_progress_) {
            RequestAppQuit();
          }
          const ULONGLONG deadline = ::GetTickCount64() + 4000;
          MSG end_msg{};
          while (!force_quit_ && ::GetTickCount64() < deadline) {
            while (::PeekMessage(&end_msg, nullptr, 0, 0, PM_REMOVE)) {
              ::TranslateMessage(&end_msg);
              ::DispatchMessage(&end_msg);
            }
            if (!force_quit_) {
              ::Sleep(25);
            }
          }
        }
      }
      break;

    case WM_CLOSE:
      if (placement_tracking_ready_) {
        ::KillTimer(hwnd, kSaveWindowStateTimerId);
        if (window_state_dirty_) {
          SaveWindowStateNow();
        }
      }
      if (!force_quit_) {
        if (quit_in_progress_) {
          return 0;
        }
        if (minimize_to_tray_) {
          ::ShowWindow(hwnd, SW_HIDE);
          NotifyWindowVisibilityChanged(false);
        } else {
          RequestAppQuit();
        }
        return 0;
      }
      RemoveTrayIcon();
      break;
  }

  return Win32Window::MessageHandler(hwnd, message, wparam, lparam);
}
