#!/usr/bin/env python3
"""Assemble private, reproducible development bundles; never read a user's profile."""

import argparse
import hashlib
import os
import subprocess
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ("darwin-arm64", "linux-amd64", "windows-amd64")
SHELL = """#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")"
if ./phuket status >/dev/null 2>&1; then
    exec ./phuket open
fi
printf '%s\\n' 'Phuket Agent · 保留此窗口运行本机核心，按 Ctrl+C 停止。'
exec ./phuket serve --open
"""
WINDOWS = """@echo off
setlocal
cd /d "%~dp0"
"%~dp0phuket.exe" status >nul 2>&1
if errorlevel 1 goto run
"%~dp0phuket.exe" open
if errorlevel 1 pause
exit /b
:run
echo Phuket Agent - Keep this window open. Press Ctrl+C to stop.
"%~dp0phuket.exe" serve --open
if errorlevel 1 pause
""".replace("\n", "\r\n")
README = """Phuket Agent  ·  0.1.0-m1
个人设备单机试用版，未作正式分发签名。解压后在本地磁盘使用。

1. 打开 Start.command、Start.cmd 或运行 sh Start.sh。服务已运行时会直接打开工作台。
2. 点击「核对订单金额」，再点「开始处理」。核对 3 条记录、数量 9、金额 46。
3. 在「原文」查看保存内容。「确认并保存」只会把报告写到用户主目录下的
   .phuket-agent/outputs。选择「拒绝」不会生成该报告文件。
4. 保留首次启动的终端窗口。按 Ctrl+C 或运行 phuket stop 可停止服务。
   重启后已有的任务与暂停状态仍在。连接入口过期时重新启动打开即可。

默认不访问模型。仅使用本机回环地址。原文件不会被改动。任务、快照和草稿存于
本机用户目录，尚未启用端到端加密或同步。请不要使用真实凭据或敏感个人资料测试。
各设备独立运行。此版本不替代 2.1.0 服务。更多说明见 README.md。
"""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def licenses(go, binary, module_dir="phuket"):
    def query(*args):
        return subprocess.check_output([go, *args], cwd=ROOT, text=True).strip()

    toolchain = Path(query("env", "GOROOT"))
    files = {
        "licenses/Go/" + name: (toolchain / name).read_bytes()
        for name in ("LICENSE", "PATENTS")
    }
    packages = set()
    for line in query("version", "-m", str(binary)).splitlines():
        parts = line.split()
        if (
            parts
            and parts[0] == "dep"
            and parts[1]
            not in {
                "superagent.local/demo",
                "github.com/Phuket4189/DeepSeek-SuperAgent/phuket",
            }
        ):
            packages.add((parts[1], parts[2]))
    for module, version in sorted(packages):
        root = Path(query("-C", module_dir, "list", "-m", "-f", "{{.Dir}}", module))
        paths = sorted(root.glob("LICENSE*"))
        if not paths or not root.is_absolute():
            raise RuntimeError("missing license for " + module)
        for path in paths:
            if path.is_file():
                files[f"licenses/{module}@{version}/{path.name}"] = path.read_bytes()
    if not packages:
        raise RuntimeError("no module information")
    return files


def assemble(target, dest, go):
    windows = target.startswith("windows-")
    suffix = ".exe" if windows else ""
    binary = ROOT / "build" / ("phuket-" + target + suffix)
    launcher = "Start." + (
        "cmd" if windows else "command" if target.startswith("darwin") else "sh"
    )
    files = {
        "phuket" + suffix: binary.read_bytes(),
        launcher: (WINDOWS if windows else SHELL).encode(),
        "README.md": (ROOT / "phuket" / "README.md").read_bytes(),
        "RESULTS.md": (ROOT / "phuket" / "RESULTS.md").read_bytes(),
        "examples/orders.csv": (
            ROOT / "phuket" / "examples" / "orders.csv"
        ).read_bytes(),
        "使用说明.txt": README.encode(),
        **licenses(go, binary),
    }
    files["SHA256SUMS"] = "".join(
        sha(files[k]) + "  " + k + "\n" for k in sorted(files)
    ).encode()
    name = "Phuket-Agent-0.1.0-m1-" + target
    output = dest / (name + ".zip")
    with zipfile.ZipFile(output, "w", compression=zipfile.ZIP_DEFLATED) as z:
        for path, data in sorted(files.items()):
            item = zipfile.ZipInfo(name + "/" + path)
            item.create_system = 3
            item.external_attr = (
                0o100755 if path in ("phuket" + suffix, launcher) else 0o100644
            ) << 16
            z.writestr(item, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=8)
    with zipfile.ZipFile(output) as z:
        if z.testzip() or any(z.read(name + "/" + k) != v for k, v in files.items()):
            raise ValueError("bundle integrity check failed")
    return sha(output.read_bytes()) + "  " + output.name + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, default=ROOT / "build" / "m1")
    args = parser.parse_args()
    args.out.mkdir(mode=0o700, parents=True, exist_ok=True)
    go = os.environ.get("GO", "go")
    checksums = "".join(assemble(t, args.out, go) for t in TARGETS)
    (args.out / "SHA256SUMS").write_bytes(checksums.encode())
    print(checksums, end="")


if __name__ == "__main__":
    main()
