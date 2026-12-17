#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BUNDLE_DIR="$ROOT/app/build/linux/x64/release/bundle"
VERSION="${1:-${VERSION:-}}"
if [[ -z "$VERSION" ]]; then
  VERSION="$(sed -n 's/^version:[[:space:]]*\([^+[:space:]]*\).*/\1/p' "$ROOT/app/pubspec.yaml" | head -n1)"
fi
VERSION="${VERSION#v}"
VERSION="${VERSION:-0.0.0}"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

mkdir -p "$ROOT/dist"

# AppImage
cp -r "$BUNDLE_DIR" "$WORK/chori.AppDir"
cp "$ROOT/app/assets/chori-logo.png" "$WORK/chori.AppDir/chori.png"
cat > "$WORK/chori.AppDir/chori.desktop" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=chori
Exec=chori
Icon=chori
Categories=Network;
DESKTOP
cat > "$WORK/chori.AppDir/AppRun" <<'RUN'
#!/bin/sh
exec "$(dirname "$(readlink -f "$0")")/chori" "$@"
RUN
chmod +x "$WORK/chori.AppDir/AppRun"

curl -fsSL -o "$WORK/appimagetool" https://github.com/AppImage/appimagetool/releases/download/1.9.0/appimagetool-x86_64.AppImage
chmod +x "$WORK/appimagetool"
ARCH=x86_64 "$WORK/appimagetool" --appimage-extract-and-run "$WORK/chori.AppDir" "$ROOT/dist/chori-linux.AppImage"

# Debian package (.deb)
DEB_DIR="$WORK/chori-deb"
mkdir -p \
  "$DEB_DIR/DEBIAN" \
  "$DEB_DIR/opt/chori" \
  "$DEB_DIR/usr/bin" \
  "$DEB_DIR/usr/share/applications" \
  "$DEB_DIR/usr/share/icons/hicolor/256x256/apps"

cp -a "$BUNDLE_DIR/." "$DEB_DIR/opt/chori/"
chmod 0755 "$DEB_DIR/opt/chori/chori" "$DEB_DIR/opt/chori/chori-core"
ln -s /opt/chori/chori "$DEB_DIR/usr/bin/chori"
cp "$ROOT/app/assets/chori-logo.png" "$DEB_DIR/usr/share/icons/hicolor/256x256/apps/chori.png"
chmod 0644 "$DEB_DIR/usr/share/icons/hicolor/256x256/apps/chori.png"

cat > "$DEB_DIR/usr/share/applications/dev.choriconnect.chori_connect.desktop" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=chori
Comment=Proxy-chain scanner and Xray tunnel client
Exec=/usr/bin/chori
Icon=chori
Terminal=false
Categories=Network;
StartupWMClass=dev.choriconnect.chori_connect
DESKTOP
chmod 0644 "$DEB_DIR/usr/share/applications/dev.choriconnect.chori_connect.desktop"

INSTALLED_SIZE="$(du -sk "$DEB_DIR/opt" "$DEB_DIR/usr" | awk '{s+=$1} END {print s}')"
cat > "$DEB_DIR/DEBIAN/control" <<CONTROL
Package: chori
Version: $VERSION
Section: net
Priority: optional
Architecture: amd64
Maintainer: shayandrg <shayan.derogarian@gmail.com>
Homepage: https://github.com/shayandrg/chori
Installed-Size: $INSTALLED_SIZE
Depends: libgtk-3-0, libglib2.0-0, liblzma5, iproute2
Description: Proxy-chain scanner and Xray tunnel client
 Cross-platform proxy-chain scanner and Xray tunnel client supporting
 System Proxy and Whole System Tunnel (TUN) modes.
CONTROL
chmod 0755 "$DEB_DIR/DEBIAN"
chmod 0644 "$DEB_DIR/DEBIAN/control"

dpkg-deb --build --root-owner-group "$DEB_DIR" "$ROOT/dist/chori-linux.deb"
