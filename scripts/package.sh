#!/bin/sh
# Builds release bundles for every supported system into dist/:
#   vid2text-<version>-<os>-<arch>.zip (Windows) or .tar.gz (macOS, Linux)
# each holding the program, quick start, README, licences, and empty
# tools/ and models/ folders, plus SHA256SUMS.txt.
set -e
cd "$(dirname "$0")/.."
VERSION=${VERSION:-$(git describe --tags --always 2>/dev/null || echo dev)}
rm -rf dist
mkdir -p dist
for target in windows/amd64 windows/arm64 darwin/arm64 darwin/amd64 linux/amd64 linux/arm64; do
	os=${target%/*}; arch=${target#*/}
	ext=""; [ "$os" = windows ] && ext=".exe"
	name="vid2text-$VERSION-$os-$arch"
	dir="dist/$name"
	echo "building $name"
	mkdir -p "$dir/tools" "$dir/models" "$dir/licenses"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
		-ldflags "-s -w -X main.version=$VERSION" -o "$dir/vid2text$ext" ./cmd/vid2text
	cp README.md "$dir/"
	cp packaging/tools-README.txt "$dir/tools/README.txt"
	cp packaging/models-README.txt "$dir/models/README.txt"
	cp internal/fonts/files/LICENSE-OFL.txt "$dir/licenses/Liberation-fonts-OFL.txt"
	[ -f LICENSE ] && cp LICENSE "$dir/licenses/vid2text-LICENSE.txt"
	if [ "$os" = windows ]; then
		sed 's/$/\r/' packaging/QUICKSTART.txt > "$dir/QUICKSTART.txt"
		cp packaging/drop-video-here.bat "$dir/"
		(cd dist && zip -qr "$name.zip" "$name")
	else
		cp packaging/QUICKSTART.txt "$dir/"
		(cd dist && tar -czf "$name.tar.gz" "$name")
	fi
	rm -rf "$dir"
done
(cd dist && sha256sum *.zip *.tar.gz > SHA256SUMS.txt)
ls -l dist
