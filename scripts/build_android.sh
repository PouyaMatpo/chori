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
gomobile bind -target=android/arm64,android/arm -androidapi 24 -trimpath -ldflags="-s -w" -o "$LIBS_DIR/chori_core.aar" ./mobile

echo "==> Building Flutter Android APK..."
cd "$APP_DIR"
flutter pub get
flutter build apk --release --target-platform android-arm64,android-arm --dart-define-from-file="$ROOT/private/build.json" "$@"
echo "==> Done: $APP_DIR/build/app/outputs/flutter-apk/app-release.apk"
