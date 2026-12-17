#include "status_badge.h"

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <vector>

namespace {

struct Rgb {
  double r, g, b;
};

// Same hues as ChoriPalette.dark and the status light in the app.
constexpr Rgb kOutline = {0x0B, 0x0D, 0x14};
constexpr Rgb kGrey = {0x8A, 0x92, 0xA6};
constexpr Rgb kAmber = {0xF2, 0xB4, 0x5A};
constexpr Rgb kGreen = {0x6B, 0xE3, 0xA4};
constexpr Rgb kRed = {0xFF, 0x7A, 0x7F};

Rgb ColorOf(StatusBadge badge) {
  switch (badge) {
    case StatusBadge::kFinding:
      return kAmber;
    case StatusBadge::kVpn:
    case StatusBadge::kProxy:
      return kGreen;
    case StatusBadge::kBlocked:
      return kRed;
    case StatusBadge::kOff:
      break;
  }
  return kGrey;
}

// Blends the dot over premultiplied BGRA |pixels|, anchored bottom right.
void PaintDot(uint8_t* pixels, int size, double diameter, StatusBadge badge) {
  constexpr int kSamples = 8;
  const Rgb color = ColorOf(badge);
  const double outer = diameter / 2.0;
  const double inner = outer - std::max(1.0, diameter * 0.12);
  const double hole = badge == StatusBadge::kProxy ? inner * 0.5 : 0.0;
  const double center = size - outer;

  for (int y = 0; y < size; ++y) {
    for (int x = 0; x < size; ++x) {
      int filled = 0;
      int outlined = 0;
      for (int sy = 0; sy < kSamples; ++sy) {
        for (int sx = 0; sx < kSamples; ++sx) {
          const double dx = x + (sx + 0.5) / kSamples - center;
          const double dy = y + (sy + 0.5) / kSamples - center;
          const double distance = std::sqrt(dx * dx + dy * dy);
          if (distance > outer) continue;
          if (distance <= inner && distance >= hole) {
            ++filled;
          } else {
            ++outlined;
          }
        }
      }
      if (filled + outlined == 0) continue;
      constexpr double kTotal = kSamples * kSamples;
      const double f = filled / kTotal;
      const double o = outlined / kTotal;
      const double keep = 1.0 - f - o;
      uint8_t* px = pixels + (static_cast<size_t>(y) * size + x) * 4;
      px[0] = static_cast<uint8_t>(
          std::lround(px[0] * keep + color.b * f + kOutline.b * o));
      px[1] = static_cast<uint8_t>(
          std::lround(px[1] * keep + color.g * f + kOutline.g * o));
      px[2] = static_cast<uint8_t>(
          std::lround(px[2] * keep + color.r * f + kOutline.r * o));
      px[3] = static_cast<uint8_t>(std::lround(px[3] * keep + 255 * (f + o)));
    }
  }
}

HICON CreateIconWithDot(HICON base, int size, double diameter,
                        StatusBadge badge) {
  if (size <= 0) {
    return nullptr;
  }
  BITMAPINFO info{};
  info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
  info.bmiHeader.biWidth = size;
  info.bmiHeader.biHeight = -size;  // Top-down rows.
  info.bmiHeader.biPlanes = 1;
  info.bmiHeader.biBitCount = 32;
  info.bmiHeader.biCompression = BI_RGB;

  void* bits = nullptr;
  HBITMAP color =
      ::CreateDIBSection(nullptr, &info, DIB_RGB_COLORS, &bits, nullptr, 0);
  if (!color) {
    return nullptr;
  }
  const size_t bytes = static_cast<size_t>(size) * size * 4;
  auto* pixels = static_cast<uint8_t*>(bits);
  std::fill(pixels, pixels + bytes, static_cast<uint8_t>(0));

  bool ok = true;
  if (base) {
    HDC dc = ::CreateCompatibleDC(nullptr);
    ok = dc != nullptr;
    if (ok) {
      HGDIOBJ previous = ::SelectObject(dc, color);
      ok = ::DrawIconEx(dc, 0, 0, base, size, size, 0, nullptr, DI_NORMAL) !=
           FALSE;
      ::GdiFlush();
      ::SelectObject(dc, previous);
      ::DeleteDC(dc);
    }
  }

  HICON icon = nullptr;
  if (ok) {
    PaintDot(pixels, size, diameter, badge);
    // Icons store straight alpha, while the blending above is premultiplied.
    for (size_t i = 0; i < bytes; i += 4) {
      const int alpha = pixels[i + 3];
      if (alpha == 0 || alpha == 255) continue;
      for (size_t c = i; c < i + 3; ++c) {
        pixels[c] =
            static_cast<uint8_t>(std::min(255, pixels[c] * 255 / alpha));
      }
    }
    // Ignored for 32-bit icons, but must exist. Rows are 16-bit aligned.
    const std::vector<uint8_t> mask_bits(
        static_cast<size_t>((size + 15) / 16 * 2) * size, 0);
    HBITMAP mask = ::CreateBitmap(size, size, 1, 1, mask_bits.data());
    if (mask) {
      ICONINFO icon_info{};
      icon_info.fIcon = TRUE;
      icon_info.hbmMask = mask;
      icon_info.hbmColor = color;
      icon = ::CreateIconIndirect(&icon_info);
      ::DeleteObject(mask);
    }
  }
  ::DeleteObject(color);
  return icon;
}

}  // namespace

StatusBadge StatusBadgeFromName(const std::string& name) {
  if (name == "finding") return StatusBadge::kFinding;
  if (name == "vpn") return StatusBadge::kVpn;
  if (name == "proxy") return StatusBadge::kProxy;
  if (name == "blocked") return StatusBadge::kBlocked;
  return StatusBadge::kOff;
}

const wchar_t* StatusBadgeLabel(StatusBadge badge) {
  switch (badge) {
    case StatusBadge::kFinding:
      return L"Connecting";
    case StatusBadge::kVpn:
      return L"VPN connected";
    case StatusBadge::kProxy:
      return L"Proxy connected";
    case StatusBadge::kBlocked:
      return L"Traffic blocked";
    case StatusBadge::kOff:
      break;
  }
  return L"Not connected";
}

HICON CreateBadgedIcon(HICON base, int size, StatusBadge badge) {
  return base ? CreateIconWithDot(base, size, size * 0.5, badge) : nullptr;
}

HICON CreateBadgeOverlayIcon(int size, StatusBadge badge) {
  return CreateIconWithDot(nullptr, size, size * 0.7, badge);
}
