#!/bin/sh
set -eu

root=$(pwd)
confine=${NTCONFINE_DIR:-"$root/../ntconfine"}
contents="$root/bin/CameraLab.app/Contents"
mkdir -p "$contents/MacOS"
build=$(mktemp -d "$root/bin/.mac-build.XXXXXXXX")
trap 'rm -rf "$build"' EXIT

# The camera policy has to be built into the launcher as well as its policy types.
# Use released module versions for other platforms and dependencies.
if [ ! -d "$confine/pkg/confine" ]; then
    echo "Set NTCONFINE_DIR to the ntconfine checkout with Policy.Camera." >&2
    exit 1
fi
confine=$(cd "$confine" && pwd)
(cd "$build" && GOWORK=off go work init "$root" "$root/examples/cameralab")
export GOWORK="$build/go.work"
# Resolve every requested version locally, including unpublished nested-module tags.
go work edit "-replace=nimbleterminal.dev/ntconfine=$confine" \
    "-replace=nimbleterminal.dev/ntconfine/pkg/confine=$confine/pkg/confine"
xcrun swiftc -parse-as-library -O -emit-library -static \
    -module-name NTCameraCapture internal/avfoundation/Capture.swift -o "$build/libNTCameraCapture.a"
swiftc=$(xcrun --find swiftc)
swiftlib="$(dirname "$swiftc")/../lib/swift/macosx"
CGO_ENABLED=1 CGO_LDFLAGS="\"-L$build\" \"-L$swiftlib\"" \
    go build -mod=readonly -tags 'ntcamera_macos ntcamera_avfoundation' -o "$contents/MacOS/ntcamera-worker" ./cmd/ntcamera-worker
go -C examples/cameralab build -mod=readonly -tags ntcamera_macos -o "$contents/MacOS/cameralab" .
cp scripts/macos/Info.plist "$contents/Info.plist"
identity=${MACOS_SIGN_IDENTITY:--}
codesign --force --options runtime --sign "$identity" --entitlements scripts/macos/camera.entitlements \
    --identifier dev.nimbleterminal.ntcamera.worker "$contents/MacOS/ntcamera-worker"
codesign --force --options runtime --sign "$identity" --entitlements scripts/macos/camera.entitlements "$contents/.."
codesign --verify --deep --strict "$contents/.."

if [ "${1:-}" = "--check-worker" ]; then
    NTCAMERA_TEST_WORKER="$contents/MacOS/ntcamera-worker" go test -mod=readonly -tags ntcamera_macos \
        -run '^TestMacWorker(Paused|Discovery)$' -count=1 -v .
fi
