#!/bin/bash
# Exercise upgrade and rollback against a local fake crontab and proxy.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export HOME="$tmp" APP_DIR="$tmp/app" EGRESS_DIR="$tmp/proxy" PATH="$tmp/bin:$PATH"
stage="$tmp/stage"
mkdir -p "$APP_DIR" "$stage/docs" "$tmp/bin"
cp -r "$root/deploy" "$stage/"
cp "$root/docs/config.example.json" "$stage/docs/"
cp "$root/dist/szu-reporter-linux-amd64" "$stage/szu-reporter"
echo previous > "$APP_DIR/szu-reporter"
echo original > "$APP_DIR/config.json"
echo history > "$APP_DIR/electricity_history.csv"
echo '0 1 * * * backup' > "$tmp/table"
cat > "$tmp/bin/crontab" <<'MOCK'
#!/bin/bash
if [[ "$1" == -l ]]; then
 if [[ -n "${DENY:-}" ]]; then echo denied >&2; exit 1; fi
 cat "$HOME/table"
else
 cat > "$HOME/table"
fi
MOCK
printf '#!/bin/sh\nexit 0\n' > "$tmp/bin/core"
printf '#!/bin/sh\necho 127.0.0.1:7899\n' > "$tmp/bin/ss"
chmod +x "$tmp/bin/"*
export CORE_SRC="$tmp/bin/core" SC_CONFIG="$tmp/fake.yml"
echo 'url: "https://example.invalid/subscribe"' > "$SC_CONFIG"
install_stage() { bash "$stage/deploy/board-install.sh" "$stage"; }
mv "$stage/deploy/run-once.sh" "$tmp/hold"
if install_stage; then exit 1; fi
mv "$tmp/hold" "$stage/deploy/run-once.sh"
if DENY=1 install_stage; then exit 1; fi
grep -qx previous "$APP_DIR/szu-reporter"
test ! -e "$EGRESS_DIR/install.sh"
install_stage
install_stage
test "$(grep -c '9-12' "$tmp/table")" = 1
grep -q backup "$tmp/table"
grep -qx original "$APP_DIR/config.json"
grep -qx history "$APP_DIR/electricity_history.csv"
"$APP_DIR/szu-reporter" --version
