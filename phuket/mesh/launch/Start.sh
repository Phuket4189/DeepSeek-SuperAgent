#!/bin/sh
# Start a previously enrolled trial from this folder. No automatic enrollment.
set -eu
umask 077
cd "$(dirname "$0")"
export PHUKET_MESH_HOME="$PWD/profile"
if test ! -f "$PHUKET_MESH_HOME/membership.json"; then
  echo 'Run the device pairing steps first.'
  exit 1
fi
if ./phuket-mesh open >/dev/null 2>&1; then exit 0; fi
printf '%s\n' 'Phuket Agent · 设备协作' '保留此窗口即可参与协作，按 Ctrl+C 停止。仅开启了文件统计和文件校验演示。'
exec ./phuket-mesh serve --open --port 17738
