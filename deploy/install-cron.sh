#!/bin/bash
# 仅替换本项目管理的任务块。读取失败时保留原表。
set -euo pipefail
umask 077
APP_DIR="${APP_DIR:-$HOME/szu-electricity-reporter}"
EGRESS_DIR="${EGRESS_DIR:-$HOME/.local/lib/szu-egress}"
port="${SZU_EGRESS_PORT:-7899}"
[[ "$port" =~ ^[1-9][0-9]{0,4}$ && "$port" -le 65535 ]] || exit 2
for path in "$APP_DIR" "$EGRESS_DIR"; do
  if [[ "$path" == *"'"* || "$path" == *%* || "$path" == *$'\n'* ]]; then
    echo "安装目录包含 cron 不支持的字符" >&2
    exit 2
  fi
done
env_prefix="SZU_EGRESS_DIR='$EGRESS_DIR' SZU_EGRESS_PORT=$port"
mkdir -p "$APP_DIR/backups"
backup=$(mktemp "$APP_DIR/backups/crontab-before-$(date +%Y%m%d-%H%M%S).XXXXXX")
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
if LC_ALL=C crontab -l > "$backup" 2>"$work/error"; then
  :
else
  rc=$?
  if [[ $rc != 1 || -s "$backup" || $(cat "$work/error") != "no crontab for $(id -un)" ]]; then
    cat "$work/error" >&2
    exit 1
  fi
fi

begin='# BEGIN szu-electricity-reporter'
end='# END szu-electricity-reporter'
# 兼容旧安装器生成的三条固定命令，保留包含相似关键词的其他任务。
awk -v start="$begin" -v stop="$end" -v app="$APP_DIR" -v proxy="$EGRESS_DIR" '
  $0 == start { if (inside) exit 1; inside=1; next }
  $0 == stop { if (!inside) exit 1; inside=0; next }
  inside { next }
  $0 == "# szu-electricity-reporter: 09:00 起每 15 分钟重试（程序自带每日去重，成功一次后自动跳过）" { next }
  $0 == "@reboot sleep 60 && " proxy "/start.sh >/dev/null 2>&1" { next }
  $0 == "@reboot sleep 90 && " app "/run-once.sh" { next }
  $0 == "*/15 9-12 * * * " app "/run-once.sh" { next }
  { print }
  END { if (inside) exit 1 }
' "$backup" > "$work/new"
{
  echo "$begin"
  echo "@reboot sleep 60 && $env_prefix '$EGRESS_DIR/start.sh' >/dev/null 2>&1"
  echo "@reboot sleep 90 && $env_prefix '$APP_DIR/deploy/run-once.sh'"
  echo "*/15 9-12 * * * $env_prefix '$APP_DIR/deploy/run-once.sh'"
  echo "$end"
  cat "$work/new"
} > "$work/table"
crontab - < "$work/table"
echo "旧表备份：$backup"
