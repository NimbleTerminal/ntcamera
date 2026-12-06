#!/bin/sh
# Run a Go build or link against the arm64 iOS AVFoundation bridge.
#
#   ios-go.sh GO-ARGS...       build the bridge, then run go with GO-ARGS
#   ios-go.sh --bridge [OUT]   build only the bridge, copy it to OUT and
#                              print OUT's absolute path
#
# IOS_SDK selects iphoneos (the default) or iphonesimulator. With --bridge,
# OUT defaults to $IOS_BRIDGE_OUT, else build/$IOS_SDK/libNTCameraCapture.a
# under the current directory; an existing directory gets the archive inside
# it. Only the path goes to standard output.
set -eu
# With CDPATH set, cd can print the directory it chose, which would end up
# in root and in the printed path.
unset CDPATH
root=$(cd "$(dirname "$0")/.." && pwd)
sdk=${IOS_SDK:-iphoneos}
case "$sdk" in
    iphoneos) target=arm64-apple-ios16.0 ;;
    iphonesimulator) target=arm64-apple-ios16.0-simulator ;;
    *) echo "IOS_SDK must be iphoneos or iphonesimulator" >&2; exit 2 ;;
esac
bridge_only=
if [ "${1:-}" = "--bridge" ]; then
    shift
    if [ $# -gt 1 ]; then
        echo "usage: ios-go.sh --bridge [OUT]" >&2
        exit 2
    fi
    bridge_only=1
    # An empty OUT or IOS_BRIDGE_OUT counts as unset.
    out=${1:-${IOS_BRIDGE_OUT:-build/$sdk/libNTCameraCapture.a}}
    if [ -d "$out" ]; then
        out=${out%/}/libNTCameraCapture.a
    fi
fi
sdkpath=$(xcrun --sdk "$sdk" --show-sdk-path)
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
swiftc=$(xcrun --find swiftc)
swiftlib=$(dirname "$swiftc")/../lib/swift/$sdk
"$swiftc" -target "$target" -sdk "$sdkpath" -parse-as-library -O -emit-library -static \
    -module-name NTCameraCapture "$root/internal/avfoundation/Capture.swift" -o "$build/libNTCameraCapture.a" >&2
if [ -n "$bridge_only" ]; then
    dir=$(dirname "$out")
    mkdir -p "$dir"
    cp "$build/libNTCameraCapture.a" "$out"
    # An assignment, so that set -e stops on a failed cd instead of
    # printing a wrong path.
    absdir=$(cd "$dir" && pwd)
    printf '%s/%s\n' "$absdir" "$(basename "$out")"
    exit 0
fi
export GOOS=ios GOARCH=arm64 CGO_ENABLED=1
export CC="\"$(xcrun --find clang)\" -target $target -isysroot \"$sdkpath\""
export CGO_LDFLAGS="\"-L$build\" \"-L$swiftlib\" ${CGO_LDFLAGS:-}"
go "$@"
# A c-archive leaves Swift symbols for the containing app's final link.
if [ -n "${IOS_BRIDGE_OUT:-}" ]; then
    mkdir -p "$(dirname "$IOS_BRIDGE_OUT")"
    cp "$build/libNTCameraCapture.a" "$IOS_BRIDGE_OUT"
fi
