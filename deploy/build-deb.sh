#!/bin/bash
# Invoked from the repository root after cross compilation.
set -euo pipefail
version=$(sed -n 's/^const Version = "\([^"]*\)"/\1/p' internal/reporter/runtime.go)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
pkg=$(mktemp -d)
trap 'rm -rf "$pkg"' EXIT
chmod 755 "$pkg"
install -d -m 755 "$pkg/DEBIAN" "$pkg/usr/share/doc/szu-reporter"
install -Dm755 deploy/debian-launcher.sh "$pkg/usr/bin/szu-reporter"
install -m644 README.md docs/config.example.json "$pkg/usr/share/doc/szu-reporter/"
install -m644 LICENSE "$pkg/usr/share/doc/szu-reporter/copyright"
for target in amd64 arm64 armv7; do
  arch=$target
  if [[ $target == armv7 ]]; then arch=armhf; fi
  install -Dm755 "dist/szu-reporter-linux-$target" "$pkg/usr/lib/szu-reporter/szu-reporter"
  cat > "$pkg/DEBIAN/control" <<META
Package: szu-reporter
Version: $version~pre1
Section: utils
Priority: optional
Architecture: $arch
Maintainer: ljj13 <ljj13@users.noreply.github.com>
Depends: ca-certificates
Suggests: tcl, tk
Homepage: https://github.com/ljj13/SZU-electricity-reporter
Description: SZU dormitory electricity reporter
 Queries electricity readings and sends daily reports via ServerChan.
META
  chmod 644 "$pkg/DEBIAN/control"
  dpkg-deb --root-owner-group -Zgzip --build "$pkg" "dist/szu-reporter-linux-$arch.deb"
done
