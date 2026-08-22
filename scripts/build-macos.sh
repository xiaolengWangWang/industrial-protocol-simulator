#!/bin/zsh
set -euo pipefail

SCRIPT_DIR=${0:A:h}
ROOT_DIR=${SCRIPT_DIR:h}
TASK_BUILD_DIR=$(mktemp -d "${TMPDIR:-/tmp}/industrial-protocol-simulator.XXXXXX")
trap 'rm -rf "$TASK_BUILD_DIR"' EXIT

APP_NAME="IndustrialProtocolSimulator"
APP_PATH="$TASK_BUILD_DIR/$APP_NAME.app"
MACOS_DIR="$APP_PATH/Contents/MacOS"
RESOURCES_DIR="$APP_PATH/Contents/Resources"
ARTIFACT="$ROOT_DIR/dist/$APP_NAME-macOS-x86_64.zip"

mkdir -p "$MACOS_DIR" "$RESOURCES_DIR" "$ROOT_DIR/dist"

(
  cd "$ROOT_DIR/backend"
  go test ./...
  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$MACOS_DIR/iot-device-simulator" .
)

swiftc \
  -parse-as-library \
  -target x86_64-apple-macosx13.0 \
  -framework SwiftUI \
  -framework AppKit \
  -O \
  -o "$MACOS_DIR/$APP_NAME" \
  "$ROOT_DIR/macos/SimulatorGUI.swift"

cp "$ROOT_DIR/macos/Info.plist" "$APP_PATH/Contents/Info.plist"
cp "$ROOT_DIR/macos/local-config.json" "$RESOURCES_DIR/local-config.json"
cp "$ROOT_DIR/LICENSE" "$RESOURCES_DIR/LICENSE"
cp "$ROOT_DIR/THIRD_PARTY_NOTICES.md" "$RESOURCES_DIR/THIRD_PARTY_NOTICES.md"
chmod 755 "$MACOS_DIR/$APP_NAME" "$MACOS_DIR/iot-device-simulator"
codesign --force --deep --sign - "$APP_PATH"

rm -f "$ARTIFACT"
ditto -c -k --sequesterRsrc --keepParent "$APP_PATH" "$ARTIFACT"
shasum -a 256 "$ARTIFACT"
