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
printf 'date,cost,rest\n2026-01-02 00:00:00,2,10\n' > "$APP_DIR/electricity_history.csv"
export SZU_EGRESS_PORT=17999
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
printf '#!/bin/sh\necho 127.0.0.1:17999\n' > "$tmp/bin/ss"
chmod +x "$tmp/bin/"*
export CORE_SRC="$tmp/bin/core" SC_CONFIG="$tmp/fake.yml"
echo 'provider: {type: "http", url: "https://example.invalid/subscribe"}' > "$SC_CONFIG"
install_stage() { bash "$stage/deploy/board-install.sh" "$stage"; }
mv "$stage/deploy/run-once.sh" "$tmp/hold"
if install_stage; then exit 1; fi
mv "$tmp/hold" "$stage/deploy/run-once.sh"
if install_stage; then exit 1; fi
grep -qx previous "$APP_DIR/szu-reporter"
echo '{"room_name":"x","room_id":"1","client":"abc"}' > "$APP_DIR/config.json"
cp "$APP_DIR/config.json" "$tmp/config-copy"
if DENY=1 install_stage; then exit 1; fi
grep -qx previous "$APP_DIR/szu-reporter"
test ! -e "$EGRESS_DIR/install.sh"
install_stage
install_stage
test "$(grep -c '9-12' "$tmp/table")" = 1
grep -q backup "$tmp/table"
cmp "$tmp/config-copy" "$APP_DIR/config.json"
grep -qx '2026-01-02 00:00:00,2,10' "$APP_DIR/electricity_history.csv"
test "$(grep -Fc "SZU_EGRESS_DIR='$EGRESS_DIR' SZU_EGRESS_PORT=17999" "$tmp/table")" = 3
grep -Fq 'url: "https://example.invalid/subscribe"' "$EGRESS_DIR/config.yaml"
grep -Fq 'mixed-port: 17999' "$EGRESS_DIR/config.yaml"
"$APP_DIR/szu-reporter" --version
