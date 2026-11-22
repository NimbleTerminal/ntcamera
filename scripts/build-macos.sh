#!/bin/sh
set -eu

root=$(pwd)
confine=${NTCONFINE_DIR:-"$root/../ntconfine"}
if [ "${1:-}" = "--picker" ]; then
    app=NTCamera
    executable=ntcamera
    module=cmd/ntcamera
else
    app=CameraLab
    executable=cameralab
    module=examples/cameralab
fi
contents="$root/bin/$app.app/Contents"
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
(cd "$build" && GOWORK=off go work init "$root" "$root/$module")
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
go -C "$module" build -mod=readonly -tags ntcamera_macos -o "$contents/MacOS/$executable" .
cp scripts/macos/Info.plist "$contents/Info.plist"
if [ "$app" = NTCamera ]; then
    plutil -replace CFBundleExecutable -string ntcamera "$contents/Info.plist"
    plutil -replace CFBundleIdentifier -string dev.nimbleterminal.ntcamera.picker "$contents/Info.plist"
    plutil -replace CFBundleName -string "Camera Picker" "$contents/Info.plist"
    plutil -replace NSCameraUsageDescription -string "Preview the camera you select in the terminal picker." "$contents/Info.plist"
    plutil -insert NSCameraUseContinuityCameraDeviceType -bool YES "$contents/Info.plist"
fi
identity=${MACOS_SIGN_IDENTITY:--}
codesign --force --options runtime --sign "$identity" --entitlements scripts/macos/camera.entitlements \
    --identifier dev.nimbleterminal.ntcamera.worker "$contents/MacOS/ntcamera-worker"
codesign --force --options runtime --sign "$identity" --entitlements scripts/macos/camera.entitlements "$contents/.."
codesign --verify --deep --strict "$contents/.."

if [ "${1:-}" = "--check-worker" ]; then
    NTCAMERA_TEST_WORKER="$contents/MacOS/ntcamera-worker" go test -mod=readonly -tags ntcamera_macos \
        -run '^TestMacWorker(Paused|Discovery)$' -count=1 -v .
fi
