#include "window_placement.h"

#include <knownfolders.h>
#include <shlobj.h>

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <limits>
#include <sstream>

namespace chori_window {

namespace {

constexpr UINT kDefaultDpi = 96;
constexpr int kMaxSaneDimensionPx = 32768;
constexpr UINT kMinSaneDpi = 48;
constexpr UINT kMaxSaneDpi = 960;

UINT SanitizeDpi(UINT dpi) {
  if (dpi < kMinSaneDpi || dpi > kMaxSaneDpi) {
    return kDefaultDpi;
  }
  return dpi;
}

const MonitorRectInfo& FindPrimaryMonitor(
    const std::vector<MonitorRectInfo>& monitors) {
  for (const auto& m : monitors) {
    if (m.is_primary) {
      return m;
    }
  }
  return monitors.front();
}

int64_t RectArea(const RECT& r) {
  if (r.right <= r.left || r.bottom <= r.top) {
    return 0;
  }
  return static_cast<int64_t>(r.right - r.left) *
         static_cast<int64_t>(r.bottom - r.top);
}

RECT IntersectRects(const RECT& a, const RECT& b) {
  RECT out{};
  out.left = std::max(a.left, b.left);
  out.top = std::max(a.top, b.top);
  out.right = std::min(a.right, b.right);
  out.bottom = std::min(a.bottom, b.bottom);
  if (out.right <= out.left || out.bottom <= out.top) {
    return RECT{0, 0, 0, 0};
  }
  return out;
}

int64_t SquaredDistanceToRect(LONG px, LONG py, const RECT& r) {
  int64_t dx = 0;
  if (px < r.left) {
    dx = static_cast<int64_t>(r.left) - px;
  } else if (px > r.right) {
    dx = static_cast<int64_t>(px) - r.right;
  }
  int64_t dy = 0;
  if (py < r.top) {
    dy = static_cast<int64_t>(r.top) - py;
  } else if (py > r.bottom) {
    dy = static_cast<int64_t>(py) - r.bottom;
  }
  return dx * dx + dy * dy;
}

void ClampDimensionsToWorkArea(const RECT& work_rect,
                               UINT target_dpi,
                               int min_width_dip,
                               int min_height_dip,
                               int* width,
                               int* height) {
  const int work_w = std::max<int>(1, work_rect.right - work_rect.left);
  const int work_h = std::max<int>(1, work_rect.bottom - work_rect.top);
  const int min_w = std::min(work_w, ScaleByDpi(min_width_dip, target_dpi, kDefaultDpi));
  const int min_h = std::min(work_h, ScaleByDpi(min_height_dip, target_dpi, kDefaultDpi));

  *width = std::clamp(*width, min_w, work_w);
  *height = std::clamp(*height, min_h, work_h);
}

void ClampPositionIntoWorkArea(const RECT& work_rect,
                               int width,
                               int height,
                               int* x,
                               int* y) {
  const int max_x = std::max<int>(work_rect.left, work_rect.right - width);
  const int max_y = std::max<int>(work_rect.top, work_rect.bottom - height);
  *x = std::clamp<int>(*x, work_rect.left, max_x);
  *y = std::clamp<int>(*y, work_rect.top, max_y);
}

struct EnumMonitorContext {
  MonitorDpiFn get_monitor_dpi;
  std::vector<MonitorRectInfo>* monitors;
};

BOOL CALLBACK EnumMonitorProc(HMONITOR monitor,
                              HDC /*hdc*/,
                              LPRECT /*rect*/,
                              LPARAM data) {
  auto* ctx = reinterpret_cast<EnumMonitorContext*>(data);
  MONITORINFO mi{};
  mi.cbSize = sizeof(MONITORINFO);
  if (!::GetMonitorInfoW(monitor, &mi)) {
    return TRUE;
  }
  MonitorRectInfo info{};
  info.monitor_rect = mi.rcMonitor;
  info.work_rect = mi.rcWork;
  UINT raw_dpi = ctx->get_monitor_dpi ? ctx->get_monitor_dpi(monitor) : kDefaultDpi;
  info.dpi = SanitizeDpi(raw_dpi);
  info.is_primary = (mi.dwFlags & MONITORINFOF_PRIMARY) != 0;
  ctx->monitors->push_back(info);
  return TRUE;
}

bool FindJsonTokenValue(const std::string& json,
                        const std::string& key,
                        size_t* value_start) {
  const std::string needle = "\"" + key + "\"";
  size_t pos = 0;
  while (true) {
    pos = json.find(needle, pos);
    if (pos == std::string::npos) {
      return false;
    }
    size_t after_key = pos + needle.size();
    while (after_key < json.size() &&
           std::isspace(static_cast<unsigned char>(json[after_key]))) {
      ++after_key;
    }
    if (after_key < json.size() && json[after_key] == ':') {
      size_t val_pos = after_key + 1;
      while (val_pos < json.size() &&
             std::isspace(static_cast<unsigned char>(json[val_pos]))) {
        ++val_pos;
      }
      *value_start = val_pos;
      return val_pos < json.size();
    }
    pos = after_key;
  }
}

bool ParseJsonInt(const std::string& json, const std::string& key, int* out) {
  size_t start = 0;
  if (!FindJsonTokenValue(json, key, &start)) {
    return false;
  }
  const char* begin = json.c_str() + start;
  char* end = nullptr;
  long long parsed = std::strtoll(begin, &end, 10);
  if (end == begin) {
    return false;
  }
  if (parsed < std::numeric_limits<int>::min() ||
      parsed > std::numeric_limits<int>::max()) {
    return false;
  }
  *out = static_cast<int>(parsed);
  return true;
}

bool ParseJsonBool(const std::string& json,
                   const std::string& key,
                   bool default_value) {
  size_t start = 0;
  if (!FindJsonTokenValue(json, key, &start)) {
    return default_value;
  }
  if (json.compare(start, 4, "true") == 0) {
    return true;
  }
  if (json.compare(start, 5, "false") == 0) {
    return false;
  }
  return default_value;
}

std::wstring GetExeDirectory() {
  std::vector<wchar_t> buf(MAX_PATH);
  while (true) {
    DWORD len = ::GetModuleFileNameW(nullptr, buf.data(),
                                     static_cast<DWORD>(buf.size()));
    if (len == 0) {
      return L"";
    }
    if (len < buf.size() - 1) {
      std::wstring path(buf.data(), len);
      size_t slash = path.find_last_of(L"\\/");
      return (slash == std::wstring::npos) ? L"" : path.substr(0, slash);
    }
    if (buf.size() >= 32768) {
      return L"";
    }
    buf.resize(buf.size() * 2);
  }
}

bool EnsureDirectoryExistsForFile(const std::wstring& file_path) {
  size_t slash = file_path.find_last_of(L"\\/");
  if (slash == std::wstring::npos) {
    return true;
  }
  std::wstring dir = file_path.substr(0, slash);
  int status = ::SHCreateDirectoryExW(nullptr, dir.c_str(), nullptr);
  return status == ERROR_SUCCESS || status == ERROR_ALREADY_EXISTS ||
         status == ERROR_FILE_EXISTS;
}

}  // namespace

int ScaleByDpi(int value, UINT target_dpi, UINT source_dpi) {
  const UINT safe_target = SanitizeDpi(target_dpi);
  const UINT safe_source = SanitizeDpi(source_dpi);
  if (safe_target == safe_source) {
    return value;
  }
  return ::MulDiv(value, static_cast<int>(safe_target),
                  static_cast<int>(safe_source));
}

std::vector<MonitorRectInfo> CollectMonitorInfos(MonitorDpiFn get_monitor_dpi) {
  std::vector<MonitorRectInfo> monitors;
  EnumMonitorContext ctx{get_monitor_dpi, &monitors};
  ::EnumDisplayMonitors(nullptr, nullptr, EnumMonitorProc,
                        reinterpret_cast<LPARAM>(&ctx));

  if (monitors.empty()) {
    int screen_w = ::GetSystemMetrics(SM_CXSCREEN);
    int screen_h = ::GetSystemMetrics(SM_CYSCREEN);
    if (screen_w <= 0) screen_w = 1920;
    if (screen_h <= 0) screen_h = 1080;
    RECT fallback_rect{0, 0, screen_w, screen_h};
    monitors.push_back(MonitorRectInfo{fallback_rect, fallback_rect, kDefaultDpi, true});
  }
  return monitors;
}

WindowBounds ResolveInitialWindowBounds(
    const std::optional<WindowBounds>& saved,
    const std::vector<MonitorRectInfo>& monitors,
    int default_width_dip,
    int default_height_dip,
    int min_width_dip,
    int min_height_dip) {
  if (monitors.empty()) {
    WindowBounds fallback{};
    fallback.x = 40;
    fallback.y = 40;
    fallback.width = default_width_dip;
    fallback.height = default_height_dip;
    fallback.maximized = false;
    fallback.dpi = kDefaultDpi;
    return fallback;
  }

  if (!saved.has_value() || saved->width <= 0 || saved->height <= 0 ||
      saved->width > kMaxSaneDimensionPx ||
      saved->height > kMaxSaneDimensionPx) {
    const MonitorRectInfo& primary = FindPrimaryMonitor(monitors);
    const UINT target_dpi = SanitizeDpi(primary.dpi);
    int w = ScaleByDpi(default_width_dip, target_dpi, kDefaultDpi);
    int h = ScaleByDpi(default_height_dip, target_dpi, kDefaultDpi);
    ClampDimensionsToWorkArea(primary.work_rect, target_dpi, min_width_dip,
                              min_height_dip, &w, &h);
    const int work_w = primary.work_rect.right - primary.work_rect.left;
    const int work_h = primary.work_rect.bottom - primary.work_rect.top;
    WindowBounds result{};
    result.x = primary.work_rect.left + (work_w - w) / 2;
    result.y = primary.work_rect.top + (work_h - h) / 2;
    result.width = w;
    result.height = h;
    result.maximized = false;
    result.dpi = target_dpi;
    return result;
  }

  const WindowBounds& s = *saved;
  const UINT saved_dpi = SanitizeDpi(s.dpi);
  const RECT saved_rect{s.x, s.y, s.x + s.width, s.y + s.height};

  // Account for Windows 10/11 ~7-8 DIP invisible resize borders on left/right
  // when checking if the window's title-bar drag area is reachable.
  const int frame_inset =
      std::min(s.width / 4, ScaleByDpi(8, saved_dpi, kDefaultDpi));
  const int caption_h =
      std::min(s.height, ScaleByDpi(36, saved_dpi, kDefaultDpi));
  const RECT caption_rect{
      s.x + frame_inset,
      s.y,
      s.x + s.width - frame_inset,
      s.y + caption_h,
  };
  const int caption_w = std::max<int>(1, caption_rect.right - caption_rect.left);

  int best_caption_idx = -1;
  int64_t best_caption_area = 0;
  for (size_t i = 0; i < monitors.size(); ++i) {
    const auto& m = monitors[i];
    const UINT m_dpi = SanitizeDpi(m.dpi);
    const RECT inter = IntersectRects(caption_rect, m.work_rect);
    const int64_t area = RectArea(inter);
    if (area <= 0) {
      continue;
    }
    const int inter_w = inter.right - inter.left;
    const int inter_h = inter.bottom - inter.top;
    const int min_grab_w =
        std::min(caption_w, ScaleByDpi(80, m_dpi, kDefaultDpi));
    const int min_grab_h =
        std::min(caption_h, ScaleByDpi(20, m_dpi, kDefaultDpi));
    const int top_tolerance = ScaleByDpi(4, m_dpi, kDefaultDpi);

    if (s.y >= m.work_rect.top - top_tolerance && inter_w >= min_grab_w &&
        inter_h >= min_grab_h) {
      if (area > best_caption_area) {
        best_caption_area = area;
        best_caption_idx = static_cast<int>(i);
      }
    }
  }

  if (best_caption_idx >= 0) {
    const MonitorRectInfo& target = monitors[best_caption_idx];
    const UINT target_dpi = SanitizeDpi(target.dpi);
    int w = s.width;
    int h = s.height;
    int x = s.x;
    int y = s.y;

    if (target_dpi != saved_dpi) {
      w = ScaleByDpi(s.width, target_dpi, saved_dpi);
      h = ScaleByDpi(s.height, target_dpi, saved_dpi);
    }

    const int prev_w = w;
    const int prev_h = h;
    ClampDimensionsToWorkArea(target.work_rect, target_dpi, min_width_dip,
                              min_height_dip, &w, &h);

    // If DPI changed or resolution shrank so dimensions had to be clamped,
    // verify the window remains comfortably inside the target work area.
    if (target_dpi != saved_dpi || w != prev_w || h != prev_h) {
      ClampPositionIntoWorkArea(target.work_rect, w, h, &x, &y);
    }

    WindowBounds result{};
    result.x = x;
    result.y = y;
    result.width = w;
    result.height = h;
    result.maximized = s.maximized;
    result.dpi = target_dpi;
    return result;
  }

  // Title bar is not reachable on any active monitor (monitor unplugged,
  // resolution decreased, or window dragged off-screen). Pick the monitor
  // with largest overlap, or nearest to the saved center.
  int target_idx = -1;
  int64_t best_overlap = 0;
  for (size_t i = 0; i < monitors.size(); ++i) {
    const int64_t overlap =
        RectArea(IntersectRects(saved_rect, monitors[i].work_rect));
    if (overlap > best_overlap) {
      best_overlap = overlap;
      target_idx = static_cast<int>(i);
    }
  }

  if (target_idx < 0) {
    const LONG cx = saved_rect.left + (saved_rect.right - saved_rect.left) / 2;
    const LONG cy = saved_rect.top + (saved_rect.bottom - saved_rect.top) / 2;
    int64_t best_dist = std::numeric_limits<int64_t>::max();
    for (size_t i = 0; i < monitors.size(); ++i) {
      const int64_t dist = SquaredDistanceToRect(cx, cy, monitors[i].work_rect);
      if (dist < best_dist) {
        best_dist = dist;
        target_idx = static_cast<int>(i);
      }
    }
  }

  const MonitorRectInfo& target =
      (target_idx >= 0) ? monitors[target_idx] : FindPrimaryMonitor(monitors);
  const UINT target_dpi = SanitizeDpi(target.dpi);

  int w = ScaleByDpi(s.width, target_dpi, saved_dpi);
  int h = ScaleByDpi(s.height, target_dpi, saved_dpi);
  ClampDimensionsToWorkArea(target.work_rect, target_dpi, min_width_dip,
                            min_height_dip, &w, &h);

  int x = s.x;
  int y = s.y;
  ClampPositionIntoWorkArea(target.work_rect, w, h, &x, &y);

  WindowBounds result{};
  result.x = x;
  result.y = y;
  result.width = w;
  result.height = h;
  result.maximized = s.maximized;
  result.dpi = target_dpi;
  return result;
}

WindowBounds ComputePrimaryCenterBounds(
    const WindowBounds& current,
    const std::vector<MonitorRectInfo>& monitors,
    int min_width_dip,
    int min_height_dip) {
  if (monitors.empty()) {
    return WindowBounds{40, 40, kDefaultWindowWidthDip, kDefaultWindowHeightDip,
                        false, kDefaultDpi};
  }
  const MonitorRectInfo& primary = FindPrimaryMonitor(monitors);
  const UINT target_dpi = SanitizeDpi(primary.dpi);
  const UINT current_dpi = SanitizeDpi(current.dpi);

  int w = (current.width > 0)
              ? ScaleByDpi(current.width, target_dpi, current_dpi)
              : ScaleByDpi(kDefaultWindowWidthDip, target_dpi, kDefaultDpi);
  int h = (current.height > 0)
              ? ScaleByDpi(current.height, target_dpi, current_dpi)
              : ScaleByDpi(kDefaultWindowHeightDip, target_dpi, kDefaultDpi);

  ClampDimensionsToWorkArea(primary.work_rect, target_dpi, min_width_dip,
                            min_height_dip, &w, &h);

  const int work_w = primary.work_rect.right - primary.work_rect.left;
  const int work_h = primary.work_rect.bottom - primary.work_rect.top;

  WindowBounds result{};
  result.x = primary.work_rect.left + (work_w - w) / 2;
  result.y = primary.work_rect.top + (work_h - h) / 2;
  result.width = w;
  result.height = h;
  result.maximized = false;
  result.dpi = target_dpi;
  return result;
}

std::string SerializeWindowStateJson(const WindowBounds& bounds) {
  std::ostringstream oss;
  oss << "{\n"
      << "  \"version\": 1,\n"
      << "  \"x\": " << bounds.x << ",\n"
      << "  \"y\": " << bounds.y << ",\n"
      << "  \"width\": " << bounds.width << ",\n"
      << "  \"height\": " << bounds.height << ",\n"
      << "  \"maximized\": " << (bounds.maximized ? "true" : "false") << ",\n"
      << "  \"dpi\": " << SanitizeDpi(bounds.dpi) << "\n"
      << "}\n";
  return oss.str();
}

std::optional<WindowBounds> ParseWindowStateJson(const std::string& json) {
  WindowBounds bounds{};
  if (!ParseJsonInt(json, "x", &bounds.x) ||
      !ParseJsonInt(json, "y", &bounds.y) ||
      !ParseJsonInt(json, "width", &bounds.width) ||
      !ParseJsonInt(json, "height", &bounds.height)) {
    return std::nullopt;
  }
  if (bounds.width <= 0 || bounds.height <= 0 ||
      bounds.width > kMaxSaneDimensionPx ||
      bounds.height > kMaxSaneDimensionPx) {
    return std::nullopt;
  }
  bounds.maximized = ParseJsonBool(json, "maximized", false);
  int raw_dpi = kDefaultDpi;
  if (ParseJsonInt(json, "dpi", &raw_dpi) && raw_dpi > 0) {
    bounds.dpi = SanitizeDpi(static_cast<UINT>(raw_dpi));
  } else {
    bounds.dpi = kDefaultDpi;
  }
  return bounds;
}

std::wstring GetWindowStateFilePath() {
  PWSTR roaming_path = nullptr;
  if (SUCCEEDED(::SHGetKnownFolderPath(FOLDERID_RoamingAppData, KF_FLAG_DEFAULT,
                                       nullptr, &roaming_path)) &&
      roaming_path != nullptr && roaming_path[0] != L'\0') {
    std::wstring path(roaming_path);
    ::CoTaskMemFree(roaming_path);
    return path + L"\\ChoriConnect\\window_state.json";
  }
  if (roaming_path != nullptr) {
    ::CoTaskMemFree(roaming_path);
  }
  const std::wstring exe_dir = GetExeDirectory();
  if (!exe_dir.empty()) {
    return exe_dir + L"\\data\\window_state.json";
  }
  return L"window_state.json";
}

std::optional<WindowBounds> LoadWindowStateFromFile(const std::wstring& path) {
  HANDLE file = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ,
                              nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL,
                              nullptr);
  if (file == INVALID_HANDLE_VALUE) {
    return std::nullopt;
  }

  LARGE_INTEGER size{};
  if (!::GetFileSizeEx(file, &size) || size.QuadPart <= 0 ||
      size.QuadPart > 65536) {
    ::CloseHandle(file);
    return std::nullopt;
  }

  std::string contents(static_cast<size_t>(size.QuadPart), '\0');
  DWORD bytes_read = 0;
  BOOL ok = ::ReadFile(file, contents.data(),
                       static_cast<DWORD>(contents.size()), &bytes_read,
                       nullptr);
  ::CloseHandle(file);
  if (!ok || bytes_read == 0) {
    return std::nullopt;
  }
  contents.resize(bytes_read);
  return ParseWindowStateJson(contents);
}

bool SaveWindowStateToFile(const std::wstring& path,
                           const WindowBounds& bounds) {
  if (!EnsureDirectoryExistsForFile(path)) {
    return false;
  }

  const std::wstring tmp_path = path + L".tmp";
  const std::string data = SerializeWindowStateJson(bounds);

  HANDLE file = ::CreateFileW(tmp_path.c_str(), GENERIC_WRITE, 0, nullptr,
                              CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (file == INVALID_HANDLE_VALUE) {
    return false;
  }

  DWORD bytes_written = 0;
  const BOOL wrote =
      ::WriteFile(file, data.data(), static_cast<DWORD>(data.size()),
                  &bytes_written, nullptr);
  const BOOL flushed = wrote ? ::FlushFileBuffers(file) : FALSE;
  ::CloseHandle(file);

  if (!wrote || !flushed || bytes_written != data.size()) {
    ::DeleteFileW(tmp_path.c_str());
    return false;
  }

  if (!::MoveFileExW(tmp_path.c_str(), path.c_str(),
                     MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)) {
    ::DeleteFileW(tmp_path.c_str());
    return false;
  }
  return true;
}

}  // namespace chori_window
