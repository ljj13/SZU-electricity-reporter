#!/usr/bin/env bash
set -eu
mkdir -p dist
export CGO_ENABLED=0
for target in windows/amd64 windows/arm64 linux/amd64 linux/arm64 linux/arm; do
 export GOOS=${target%/*} GOARCH=${target#*/}
 name=szu-reporter-$GOOS-$GOARCH
 flags="-s -w -buildid="
 if [ "$GOOS" = windows ]; then flags="$flags -H windowsgui"; name="$name.exe"; fi
 if [ "$GOARCH" = arm ]; then export GOARM=7; name="${name}v7"; fi
 go build -trimpath -buildvcs=false -tags netgo,osusergo -ldflags="$flags" -o "dist/$name" ./cmd/szu-reporter
done

# Build packages from an explicit file list so local settings never ship.
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage"/{docs,deploy/windows}
cp README.md LICENSE CHANGELOG.md "$stage/"
cp docs/config.example.json "$stage/docs/"
cp deploy/windows/{install_scheduled_task.ps1,uninstall_scheduled_task.ps1,start_silent.vbs} "$stage/deploy/windows/"
cp deploy/{board-install,install-cron,run-once,egress-install,egress-start,egress-stop,egress-status}.sh "$stage/deploy/"
common=(README.md LICENSE CHANGELOG.md docs/config.example.json)
assets=()
for arch in amd64 arm64; do
 name="szu-reporter-windows-$arch"
 cp "dist/$name.exe" "$stage/szu-reporter.exe"
 (cd "$stage" && zip -q "$name.zip" szu-reporter.exe "${common[@]}" deploy/windows/*)
 mv "$stage/$name.zip" dist/
 assets+=("$name.exe" "$name.zip")
done
for arch in amd64 arm64 armv7; do
 name="szu-reporter-linux-$arch"
 install -m 755 "dist/$name" "$stage/szu-reporter"
 (cd "$stage" && tar czf "$name.tar.gz" szu-reporter "${common[@]}" deploy/*.sh)
 mv "$stage/$name.tar.gz" dist/
 assets+=("$name" "$name.tar.gz")
done
bash deploy/build-deb.sh
assets+=(szu-reporter-linux-{amd64,arm64,armhf}.deb)
(cd dist && sha256sum "${assets[@]}" > SHA256SUMS)
