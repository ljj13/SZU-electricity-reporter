#!/bin/sh
set -eu
umask 077
: "${SZU_REPORTER_DIR:=${XDG_DATA_HOME:-$HOME/.local/share}/szu-reporter}"
export SZU_REPORTER_DIR
mkdir -p -- "$SZU_REPORTER_DIR"
exec /usr/lib/szu-reporter/szu-reporter "$@"
