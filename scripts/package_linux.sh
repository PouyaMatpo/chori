#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

cp -r "$ROOT/app/build/linux/x64/release/bundle" "$WORK/chori.AppDir"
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
mkdir -p "$ROOT/dist"
ARCH=x86_64 "$WORK/appimagetool" --appimage-extract-and-run "$WORK/chori.AppDir" "$ROOT/dist/chori-linux.AppImage"
