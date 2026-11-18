#!/bin/sh
set -eu

export GOOS=linux CGO_ENABLED=0 GOWORK=off
arch=$(go env GOARCH)
case "$arch" in
    amd64|arm64) ;;
    *) echo "ntcamera supports Linux amd64 and arm64 workers" >&2; exit 1 ;;
esac

mkdir -p dist
stage=$(mktemp -d dist/.ntcamera.XXXXXXXX)
trap 'rm -rf "$stage"' EXIT
name="ntcamera-linux-$arch"
bundle="$stage/$name"
mkdir "$bundle"

go build -mod=readonly -o "$bundle/ntcamera-worker" ./cmd/ntcamera-worker
go build -mod=readonly -o "$bundle/ntconfine-stage" nimbleterminal.dev/ntconfine/cmd/ntconfine-stage
cp LICENSE "$bundle/"

# Copy the texts from the same module versions used to build the binaries.
for module in nimbleterminal.dev/ntmediabox nimbleterminal.dev/ntconfine \
              nimbleterminal.dev/ntmediabox/pkg/mediabox nimbleterminal.dev/ntconfine/pkg/confine \
              golang.org/x/sys; do
    src=$(go list -mod=readonly -m -f '{{.Dir}}' "$module")
    dest="$bundle/licenses/$module"
    mkdir -p "$dest"
    cp "$src/LICENSE" "$dest/"
    case "$module" in
        nimbleterminal.dev/ntmediabox|nimbleterminal.dev/ntconfine)
            cp "$src/LICENSE-COMMERCIAL.md" "$src/THIRD_PARTY_NOTICES.md" "$dest/" ;;
        golang.org/x/sys)
            cp "$src/PATENTS" "$dest/" ;;
    esac
done

tar -czf "$stage/$name.tar.gz" -C "$stage" "$name"
mv "$stage/$name.tar.gz" "dist/$name.tar.gz"
