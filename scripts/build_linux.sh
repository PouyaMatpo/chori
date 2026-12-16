#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CORE_DIR="$ROOT/core"
APP_DIR="$ROOT/app"

echo "==> Building Go core for Linux..."
cd "$CORE_DIR"
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/chori-core ./cmd/chori-core

echo "==> Building Flutter Linux release (chori)..."
cd "$APP_DIR"
flutter pub get
flutter build linux --release --dart-define-from-file="$ROOT/private/build.json" "$@"

BUNDLE_DIR="$APP_DIR/build/linux/x64/release/bundle"
cp "$CORE_DIR/build/chori-core" "$BUNDLE_DIR/chori-core"
echo "==> Done: $BUNDLE_DIR/chori"
