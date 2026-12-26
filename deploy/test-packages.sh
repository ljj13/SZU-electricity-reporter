#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../dist"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sha256sum -c SHA256SUMS
for arch in amd64 arm64; do
  unzip -p "szu-reporter-windows-$arch.zip" szu-reporter.exe | cmp - "szu-reporter-windows-$arch.exe"
done
for arch in amd64 arm64 armhf; do
  deb="szu-reporter-linux-$arch.deb"
  target=$arch
  if [[ $arch == armhf ]]; then target=armv7; fi
  bin="szu-reporter-linux-$target"
  tar -xOf "$bin.tar.gz" szu-reporter | cmp - "$bin"
  test "$(dpkg-deb -f "$deb" Architecture)" = "$arch"
  dpkg-deb -x "$deb" "$tmp/$arch"
  cmp "$tmp/$arch/usr/lib/szu-reporter/szu-reporter" "$bin"
  test -x "$tmp/$arch/usr/bin/szu-reporter"
done
# Run the packaged command against the extracted tree, without root.
sed "s|exec /usr/lib/|exec $tmp/amd64/usr/lib/|" "$tmp/amd64/usr/bin/szu-reporter" > "$tmp/run"
unset SZU_REPORTER_DIR DISPLAY
export XDG_DATA_HOME="$tmp/data dir"
test "$(sh "$tmp/run" --version)" = "szu-reporter $(dpkg-deb -f szu-reporter-linux-amd64.deb Version | cut -d~ -f1)"
test -z "$(sh "$tmp/run" --quiet --configure)"
test -s "$XDG_DATA_HOME/szu-reporter/config.json"
SZU_REPORTER_DIR="$tmp/custom" sh "$tmp/run" --self-check
test -d "$tmp/custom"
