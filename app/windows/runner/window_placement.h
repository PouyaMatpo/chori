#ifndef RUNNER_WINDOW_PLACEMENT_H_
#define RUNNER_WINDOW_PLACEMENT_H_

#include <windows.h>

#include <optional>
#include <string>
#include <vector>

namespace chori_window {

inline constexpr int kDefaultWindowWidthDip = 420;
inline constexpr int kDefaultWindowHeightDip = 720;
inline constexpr int kMinWindowWidthDip = 360;
inline constexpr int kMinWindowHeightDip = 520;

struct WindowBounds {
  int x = 0;
  int y = 0;
  int width = 0;
  int height = 0;
  bool maximized = false;
  UINT dpi = 96;
};

struct MonitorRectInfo {
  RECT monitor_rect{};
  RECT work_rect{};
  UINT dpi = 96;
  bool is_primary = false;
};

using MonitorDpiFn = UINT (*)(HMONITOR monitor);

// Scales a value from |source_dpi| to |target_dpi| with nearest rounding.
int ScaleByDpi(int value, UINT target_dpi, UINT source_dpi);

// Enumerates all active display monitors with their work areas and DPIs.
std::vector<MonitorRectInfo> CollectMonitorInfos(MonitorDpiFn get_monitor_dpi);

// Resolves initial physical window bounds from optional saved state and active
// monitors. Handles multi-monitor coordinates (including negative values),
// DPI changes, disconnected monitors, and off-screen title bar clamping.
WindowBounds ResolveInitialWindowBounds(
    const std::optional<WindowBounds>& saved,
    const std::vector<MonitorRectInfo>& monitors,
    int default_width_dip = kDefaultWindowWidthDip,
    int default_height_dip = kDefaultWindowHeightDip,
    int min_width_dip = kMinWindowWidthDip,
    int min_height_dip = kMinWindowHeightDip);

// Computes bounds centered in the primary monitor's work area while preserving
// the window's logical size (adjusted for primary monitor DPI and clamped to
// primary work area).
WindowBounds ComputePrimaryCenterBounds(
    const WindowBounds& current,
    const std::vector<MonitorRectInfo>& monitors,
    int min_width_dip = kMinWindowWidthDip,
    int min_height_dip = kMinWindowHeightDip);

// Serializes / parses window bounds JSON.
std::string SerializeWindowStateJson(const WindowBounds& bounds);
std::optional<WindowBounds> ParseWindowStateJson(const std::string& json);

// Resolves %APPDATA%\ChoriConnect\window_state.json (with executable-relative
// fallback) and loads/saves atomically.
std::wstring GetWindowStateFilePath();
std::optional<WindowBounds> LoadWindowStateFromFile(const std::wstring& path);
bool SaveWindowStateToFile(const std::wstring& path, const WindowBounds& bounds);

}  // namespace chori_window

#endif  // RUNNER_WINDOW_PLACEMENT_H_
