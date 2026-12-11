#!/bin/sh
# Builds standalone vid2text executables (no Python or other runtime
# needed) for Linux, Windows and macOS into dist/.
set -e
cd "$(dirname "$0")/.."
VERSION=${VERSION:-$(git describe --tags --always 2>/dev/null || echo dev)}
mkdir -p dist
for target in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64; do
	os=${target%/*}; arch=${target#*/}
	ext=""; [ "$os" = windows ] && ext=".exe"
	out="dist/vid2text-$os-$arch$ext"
	echo "building $out"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$out" ./cmd/vid2text
done
