#!/bin/sh
# Builds the desktop bundled AppImage for $GOARCH into dist/, from the
# tools fetch-tools.sh left.
set -eu

. ./packaging/release-env.sh
. ./packaging/appimage-core.sh

appimage_begin

CGO_ENABLED=1 go build -trimpath -tags "$STATIC_TAGS" \
  -ldflags="-s -w $STATIC_LDFLAGS $LDFLAGS -X '$MOD.Package=appimage' -X 'main.defaultDesktop=true'" \
  -o "$app/usr/bin/monbooru" ./cmd/monbooru

# The worker and its ONNX Runtime sit beside monbooru, where each looks.
cp tools/ffmpeg tools/ffprobe worker/monworker worker/*.so "$app/usr/bin/"
cp -r tools/licenses worker/licenses "$app/usr/share/"

appimage_finish
