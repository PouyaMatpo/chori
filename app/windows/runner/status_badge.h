#ifndef RUNNER_STATUS_BADGE_H_
#define RUNNER_STATUS_BADGE_H_

#include <windows.h>

#include <string>

// The connection status dot drawn on the taskbar button and the tray icon.
enum class StatusBadge {
  kOff,       // Grey: not connected.
  kFinding,   // Amber: scanning or connecting.
  kVpn,       // Solid green: connected, whole device.
  kProxy,     // Green ring: connected, proxy only.
  kBlocked,   // Red: kill switch is holding traffic.
};

// Maps the name sent by the Dart side. Unknown names mean kOff.
StatusBadge StatusBadgeFromName(const std::string& name);

// Describes the dot for screen readers.
const wchar_t* StatusBadgeLabel(StatusBadge badge);

// Returns |base| with the dot in its bottom right corner, or null on failure.
// The caller owns the icon.
HICON CreateBadgedIcon(HICON base, int size, StatusBadge badge);

// Returns a transparent icon holding only the dot, for the taskbar overlay
// slot. The caller owns the icon.
HICON CreateBadgeOverlayIcon(int size, StatusBadge badge);

#endif  // RUNNER_STATUS_BADGE_H_
