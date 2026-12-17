#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CORE_DIR="$ROOT/core"
APP_DIR="$ROOT/app"
LIBS_DIR="$APP_DIR/android/app/libs"

mkdir -p "$LIBS_DIR"

echo "==> Building gomobile AAR (chori_core.aar) for Android..."
cd "$CORE_DIR"
GOBIN="$CORE_DIR/build/tools" go install golang.org/x/mobile/cmd/gobind golang.org/x/mobile/cmd/gomobile
export PATH="$CORE_DIR/build/tools:$PATH"

mkdir -p "$CORE_DIR/build"
go mod download golang.org/x/sys
XSYS_DIR="$(go list -m -f '{{.Dir}}' golang.org/x/sys)"
XSYS_BUILD="$CORE_DIR/build/xsys"
rm -rf "$XSYS_BUILD"
cp -R "$XSYS_DIR" "$XSYS_BUILD"
chmod -R u+w "$XSYS_BUILD"
cp "$CORE_DIR/mobile/overlay/cpu_linux_arm64.go.src" "$XSYS_BUILD/cpu/cpu_linux_arm64.go"

cp "$CORE_DIR/go.mod" "$CORE_DIR/build/go.mod.bak"
cp "$CORE_DIR/go.sum" "$CORE_DIR/build/go.sum.bak"
restore_gomod() {
  if [[ -f "$CORE_DIR/build/go.mod.bak" ]]; then
    mv -f "$CORE_DIR/build/go.mod.bak" "$CORE_DIR/go.mod"
  fi
  if [[ -f "$CORE_DIR/build/go.sum.bak" ]]; then
    mv -f "$CORE_DIR/build/go.sum.bak" "$CORE_DIR/go.sum"
  fi
  rm -rf "$XSYS_BUILD"
}
trap restore_gomod EXIT

go mod edit -replace="golang.org/x/sys=./build/xsys"
gomobile bind -target=android/arm64,android/arm -androidapi 24 -trimpath -ldflags="-s -w" -o "$LIBS_DIR/chori_core.aar" ./mobile
restore_gomod
trap - EXIT

echo "==> Building Flutter Android APK..."
cd "$APP_DIR"
flutter pub get
flutter build apk --release --target-platform android-arm64,android-arm --dart-define-from-file="$ROOT/private/build.json" "$@"
echo "==> Done: $APP_DIR/build/app/outputs/flutter-apk/app-release.apk"
