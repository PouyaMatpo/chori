#ifndef RUNNER_FLUTTER_WINDOW_H_
#define RUNNER_FLUTTER_WINDOW_H_

#include <flutter/dart_project.h>
#include <flutter/encodable_value.h>
#include <flutter/flutter_view_controller.h>
#include <flutter/method_channel.h>

#include <shobjidl.h>

#include <memory>
#include <string>

#include "status_badge.h"
#include "win32_window.h"
#include "window_placement.h"

// Window property that marks the main window for later launches of the app.
inline constexpr wchar_t kMainWindowProp[] = L"ChoriConnectMainWindow";

// A window that does nothing but host a Flutter view.
class FlutterWindow : public Win32Window {
 public:
  // Creates a new FlutterWindow hosting a Flutter view running |project|.
  explicit FlutterWindow(const flutter::DartProject& project,
                         bool start_in_tray = false);
  virtual ~FlutterWindow();

  // Creates and positions the window using persisted placement and active
  // multi-monitor layout, falling back to centered on the primary monitor.
  bool CreateRestored(const std::wstring& title);

 protected:
  // Win32Window:
  bool OnCreate() override;
  void OnDestroy() override;
  LRESULT MessageHandler(HWND window, UINT const message, WPARAM const wparam,
                         LPARAM const lparam) noexcept override;

 private:
  void SetupTrayChannel();
  void SetupStartupChannel();
  bool SetRunAtStartup(bool enabled, std::string* error_message);
  bool IsRunAtStartupEnabled() const;
  void AddTrayIcon();
  bool SendTrayIcon(DWORD action);
  void UpdateTaskbarBadge();
  void SetBadge(StatusBadge badge);
  void SetHoverText(const std::wstring& title, const std::wstring& tooltip);
  std::wstring AppName() const;
  void RemoveTrayIcon();
  void RestoreFromTray();
  void ResetWindowPosition();
  void EnsureVisibleOnActiveMonitor();
  void CaptureCurrentBoundsIfNormal();
  void ScheduleWindowStateSave();
  void SaveWindowStateNow();
  void ShowTrayContextMenu();
  void NotifyTunnelModeSelected(const std::string& mode);
  void NotifyWindowVisibilityChanged(bool visible);
  void RequestAppQuit();
  void ForceQuitNow();

  // The project to run.
  flutter::DartProject project_;

  // The Flutter instance hosted by this window.
  std::unique_ptr<flutter::FlutterViewController> flutter_controller_;

  // Channel for syncing tunnel mode, close behavior, and quit lifecycle.
  std::unique_ptr<flutter::MethodChannel<flutter::EncodableValue>>
      tray_channel_;

  // Channel for managing Windows Run-at-Startup registry registration.
  std::unique_ptr<flutter::MethodChannel<flutter::EncodableValue>>
      startup_channel_;

  HICON tray_icon_ = nullptr;
  ITaskbarList3* taskbar_ = nullptr;
  StatusBadge badge_ = StatusBadge::kOff;
  std::wstring tooltip_;
  UINT taskbar_button_created_msg_ = 0;
  UINT taskbar_created_msg_ = 0;
  UINT activate_instance_msg_ = 0;
  bool tray_added_ = false;
  int promote_attempts_ = 0;
  bool minimize_to_tray_ = true;
  bool tunnel_busy_ = false;
  bool is_dev_ = false;
  bool force_quit_ = false;
  bool quit_in_progress_ = false;
  bool has_normal_bounds_ = false;
  bool is_maximized_ = false;
  bool window_state_dirty_ = false;
  bool start_in_tray_ = false;
  bool window_visible_ = true;
  bool placement_tracking_ready_ = false;
  bool suppress_dpi_change_move_ = false;
  chori_window::WindowBounds last_normal_bounds_{};
  std::wstring window_state_path_;
  std::string tunnel_mode_ = "tun";
};

#endif  // RUNNER_FLUTTER_WINDOW_H_
