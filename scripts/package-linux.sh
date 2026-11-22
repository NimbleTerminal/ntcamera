#!/bin/sh
set -eu

export GOOS=linux CGO_ENABLED=0 GOWORK=off
arch=$(go env GOARCH)
case "$arch" in
    amd64|arm64) ;;
    *) echo "ntcamera supports Linux amd64 and arm64 workers" >&2; exit 1 ;;
esac

mkdir -p bin
stage=$(mktemp -d bin/.ntcamera.XXXXXXXX)
trap 'rm -rf "$stage"' EXIT
name="ntcamera-linux-$arch"
bundle="$stage/$name"
mkdir "$bundle"

go build -mod=readonly -o "$bundle/ntcamera-worker" ./cmd/ntcamera-worker
go build -mod=readonly -o "$bundle/ntconfine-stage" nimbleterminal.dev/ntconfine/cmd/ntconfine-stage
go -C cmd/ntcamera build -mod=readonly -o "../../$bundle/ntcamera" .
cp LICENSE "$bundle/"

# Use the actual Linux link inputs, including replaced modules. The picker
# already includes the worker's ntmediabox, ntconfine and x/sys dependencies.
go -C cmd/ntcamera list -mod=readonly -deps -f '{{with .Module}}{{.Path}} {{.Dir}}{{end}}' . > "$stage/modules"
sort -u "$stage/modules" > "$stage/licenses"
while read -r module src; do
    case "$module" in
        ""|nimbleterminal.dev/ntcamera|nimbleterminal.dev/ntcamera/cmd/ntcamera) continue ;;
    esac
    dest="$bundle/licenses/$module"
    mkdir -p "$dest"
    if [ -f "$src/LICENSE" ]; then
        cp "$src/LICENSE" "$dest/"
    else
        cp "$src/LICENSE.txt" "$dest/"
    fi
    for notice in PATENTS LICENSE-COMMERCIAL.md NOTICE.md THIRD_PARTY_NOTICES.md; do
        if [ -f "$src/$notice" ]; then cp "$src/$notice" "$dest/"; fi
    done
done < "$stage/licenses"

COPYFILE_DISABLE=1 tar --format ustar -czf "$stage/$name.tar.gz" -C "$stage" "$name"
mv "$stage/$name.tar.gz" "bin/$name.tar.gz"
