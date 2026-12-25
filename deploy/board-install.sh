#!/bin/bash
# 用法：bash deploy/board-install.sh <独立的源码暂存目录>
set -euo pipefail
umask 077
APP_DIR=$(realpath -m "${APP_DIR:-$HOME/szu-electricity-reporter}")
EGRESS_DIR=$(realpath -m "${EGRESS_DIR:-$HOME/.local/lib/szu-egress}")
if [[ ! -d "${1:-}" ]]; then
  echo "用法: board-install.sh <staging-dir>" >&2
  exit 2
fi
STAGE=$(realpath "$1")
if [[ "$STAGE" == "$APP_DIR" || "$STAGE" == "$EGRESS_DIR" ]]; then
  echo '须从独立暂存目录安装，不能在安装目录内原地覆盖' >&2
  exit 2
fi

# 先完整核对交付文件，再修改安装目录。禁止借用旧安装中的模块补齐缺失文件。
files=(main.py requirements.txt docs/config.example.json
       szu_reporter/{__init__,analysis,atomic_file,buildings,charts,config_gui,config_store}.py
       szu_reporter/{crawler,data_store,net_egress,reporting,run_state,sc_sender,weather}.py
       deploy/{board-install,install-cron,run-once,egress-install,egress-start,egress-stop,egress-status}.sh
       tests/__init__.py tests/test_linux_install.py)
for file in "${files[@]}"; do
  if [[ ! -f "$STAGE/$file" || ! -r "$STAGE/$file" ]]; then
    echo "安装包缺少或无法读取 $file，未修改原安装" >&2
    exit 2
  fi
done
for test in "$STAGE"/tests/test_*.py; do
  [[ "$test" == "$STAGE/tests/test_linux_install.py" ]] || files+=("tests/${test##*/}")
done
for script in "$STAGE"/deploy/*.sh; do bash -n "$script"; done

mkdir -p "$APP_DIR/backups" "$APP_DIR/logs" "$EGRESS_DIR"
exec 9>"$APP_DIR/.install.lock"
flock -n 9 || { echo '另一个安装进程正在运行' >&2; exit 1; }
TS=$(date +%Y%m%d-%H%M%S)
BACKUP_DIR=$(mktemp -d "$APP_DIR/backups/pre-upgrade-$TS.XXXXXX")
echo "备份目录: $BACKUP_DIR"
# 只跟踪本次写入的文件。旧版没有的模块在回滚时移除。
targets=()
backups=()
snapshot() {
  local target=$1 backup="$BACKUP_DIR/$2"
  if [[ -L "$target" || ( -e "$target" && ! -f "$target" ) ]]; then
    echo "安装目标不是普通文件: $target" >&2
    exit 2
  fi
  if [[ -f "$target" ]]; then
    mkdir -p "$(dirname "$backup")"
    cp -p "$target" "$backup"
  fi
  targets+=("$target")
  backups+=("$backup")
}
for file in "${files[@]}"; do snapshot "$APP_DIR/$file" "app/$file"; done
for file in install.sh start.sh stop.sh status.sh mihomo config.yaml; do
  snapshot "$EGRESS_DIR/$file" "egress/$file"
done

venv="$APP_DIR/.venv"
if [[ -L "$venv" ]]; then
  echo '无法安全备份符号链接虚拟环境，请使用独立 .venv 目录' >&2
  exit 2
fi
if [[ -d "$venv" ]]; then
  cp -a --reflink=auto "$venv" "$BACKUP_DIR/venv"
fi

rollback() {
  local i failed=0
  echo '安装失败，正在回滚…' >&2
  for ((i=${#targets[@]}-1; i>=0; i--)); do
    if [[ -f "${backups[i]}" ]]; then
      if ! cmp -s "${backups[i]}" "${targets[i]}"; then
        cp -pf "${backups[i]}" "${targets[i]}" || failed=1
      fi
    else
      rm -f -- "${targets[i]}" || failed=1
    fi
  done
  if [[ -d "$venv" ]]; then mv "$venv" "$BACKUP_DIR/failed-venv" || failed=1; fi
  if [[ -d "$BACKUP_DIR/venv" ]]; then mv -T "$BACKUP_DIR/venv" "$venv" || failed=1; fi
  if ((failed)); then echo "回滚未完成，请检查 $BACKUP_DIR" >&2; fi
}
on_exit() {
  local rc=$?
  trap - EXIT INT TERM HUP
  if ((rc != 0)); then rollback; fi
  exit "$rc"
}
trap on_exit EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

PYTHON_BIN="$venv/bin/python"
if [[ ! -x "$PYTHON_BIN" ]]; then python3 -m venv "$venv"; fi
"$PYTHON_BIN" -m pip install -r "$STAGE/requirements.txt"
mkdir -p "$APP_DIR"/{szu_reporter,docs,tests,deploy}
for file in "${files[@]}"; do cp -f "$STAGE/$file" "$APP_DIR/$file"; done
chmod +x "$APP_DIR"/deploy/{board-install,install-cron,run-once,egress-*}.sh
if [[ -f "$APP_DIR/config.json" ]]; then chmod 600 "$APP_DIR/config.json"; fi
for name in install start stop status; do
  install -m 700 "$STAGE/deploy/egress-$name.sh" "$EGRESS_DIR/$name.sh"
done

cd "$APP_DIR"
TEST_LOG="$APP_DIR/logs/test-$TS.log"
set +e
"$PYTHON_BIN" -m unittest discover -s tests -t . > "$TEST_LOG" 2>&1
TEST_EXIT=$?
set -e
if [ $TEST_EXIT -ne 0 ]; then
  tail -n 25 "$TEST_LOG" >&2
  exit "$TEST_EXIT"
fi
tail -n 5 "$TEST_LOG"
"$EGRESS_DIR/install.sh"
APP_DIR="$APP_DIR" EGRESS_DIR="$EGRESS_DIR" bash "$APP_DIR/deploy/install-cron.sh"
trap - EXIT INT TERM HUP
# 所有必须步骤已成功，再启动常驻进程，避免继承安装锁。
rm -rf -- "$BACKUP_DIR/venv" || echo '临时虚拟环境备份清理失败' >&2
"$EGRESS_DIR/start.sh" 9>&- || echo '警告：出口启动失败，run-once.sh 仍会自愈重试' >&2
echo "安装完成。备份目录: $BACKUP_DIR"
