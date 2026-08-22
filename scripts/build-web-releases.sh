#!/bin/sh
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT_DIR=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
BUILD_DIR=$(mktemp -d "${TMPDIR:-/tmp}/industrial-protocol-simulator-web.XXXXXX")
trap 'rm -rf "$BUILD_DIR"' EXIT HUP INT TERM

APP_NAME=IndustrialProtocolSimulator
WINDOWS_PACKAGE="$APP_NAME-Windows-x86_64"
LINUX_PACKAGE="$APP_NAME-Linux-x86_64"
WINDOWS_DIR="$BUILD_DIR/$WINDOWS_PACKAGE"
LINUX_DIR="$BUILD_DIR/$LINUX_PACKAGE"
WINDOWS_ARTIFACT="$ROOT_DIR/dist/$WINDOWS_PACKAGE.zip"
LINUX_ARTIFACT="$ROOT_DIR/dist/$LINUX_PACKAGE.tar.gz"

mkdir -p "$WINDOWS_DIR" "$LINUX_DIR" "$ROOT_DIR/dist"

(
  cd "$ROOT_DIR/backend"
  go test -count=1 ./...
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags='-s -w' \
    -o "$WINDOWS_DIR/iot-device-simulator.exe" .
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' \
    -o "$LINUX_DIR/iot-device-simulator" .
)

cp "$ROOT_DIR/packaging/web/config.example.json" "$WINDOWS_DIR/config.example.json"
cp "$ROOT_DIR/packaging/web/start-windows.cmd" "$WINDOWS_DIR/start.cmd"
cp "$ROOT_DIR/LICENSE" "$ROOT_DIR/THIRD_PARTY_NOTICES.md" "$WINDOWS_DIR/"

cp "$ROOT_DIR/packaging/web/config.example.json" "$LINUX_DIR/config.example.json"
cp "$ROOT_DIR/packaging/web/start-linux.sh" "$LINUX_DIR/start.sh"
cp "$ROOT_DIR/LICENSE" "$ROOT_DIR/THIRD_PARTY_NOTICES.md" "$LINUX_DIR/"
chmod 755 "$LINUX_DIR/iot-device-simulator" "$LINUX_DIR/start.sh"

rm -f "$WINDOWS_ARTIFACT" "$LINUX_ARTIFACT"
(
  cd "$BUILD_DIR"
  zip -q -r "$WINDOWS_ARTIFACT" "$WINDOWS_PACKAGE"
  tar -czf "$LINUX_ARTIFACT" "$LINUX_PACKAGE"
)

shasum -a 256 "$WINDOWS_ARTIFACT" "$LINUX_ARTIFACT"
