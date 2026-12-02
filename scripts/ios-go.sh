#!/bin/sh
# Run a Go build or link against the arm64 iOS AVFoundation bridge.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
sdk=${IOS_SDK:-iphoneos}
case "$sdk" in
    iphoneos) target=arm64-apple-ios16.0 ;;
    iphonesimulator) target=arm64-apple-ios16.0-simulator ;;
    *) echo "IOS_SDK must be iphoneos or iphonesimulator" >&2; exit 2 ;;
esac
sdkpath=$(xcrun --sdk "$sdk" --show-sdk-path)
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
swiftc=$(xcrun --find swiftc)
swiftlib=$(dirname "$swiftc")/../lib/swift/$sdk
"$swiftc" -target "$target" -sdk "$sdkpath" -parse-as-library -O -emit-library -static \
    -module-name NTCameraCapture "$root/internal/avfoundation/Capture.swift" -o "$build/libNTCameraCapture.a"
export GOOS=ios GOARCH=arm64 CGO_ENABLED=1
export CC="\"$(xcrun --find clang)\" -target $target -isysroot \"$sdkpath\""
export CGO_LDFLAGS="\"-L$build\" \"-L$swiftlib\" ${CGO_LDFLAGS:-}"
go "$@"
# A c-archive leaves Swift symbols for the containing app's final link.
if [ -n "${IOS_BRIDGE_OUT:-}" ]; then
    mkdir -p "$(dirname "$IOS_BRIDGE_OUT")"
    cp "$build/libNTCameraCapture.a" "$IOS_BRIDGE_OUT"
fi
