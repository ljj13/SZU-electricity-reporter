#!/usr/bin/env bash
set -eu
mkdir -p dist
export CGO_ENABLED=0
for target in windows/amd64 windows/arm64 linux/amd64 linux/arm64 linux/arm darwin/amd64 darwin/arm64; do
 export GOOS=${target%/*} GOARCH=${target#*/}
 name=szu-reporter-$GOOS-$GOARCH
 flags="-s -w -buildid="
 if [ "$GOOS" = windows ]; then flags="$flags -H windowsgui"; name="$name.exe"; fi
 if [ "$GOARCH" = arm ]; then export GOARM=7; name="${name}v7"; fi
 go build -trimpath -buildvcs=false -tags netgo,osusergo -ldflags="$flags" -o "dist/$name" ./cmd/szu-reporter
done
(cd dist && sha256sum szu-reporter-* > SHA256SUMS)
