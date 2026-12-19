#!/usr/bin/env python3
"""Pack a clean M2 trial using only allowlisted source files and the selected executable."""

import argparse
import os
import sys
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
from bundle import ROOT, TARGETS, licenses, sha

INSTRUCTIONS = """Phuket Agent · 0.2.0-m2 · 七天隔离协作试用

先读 README.md，按其中的步骤在每台设备上生成各自的身份，再相互核对指纹。
初始化和加入时将 PHUKET_MESH_HOME 设置为解压目录中的 profile。
新设备需要在核心上明确登记。本包没有附带已配对的身份、现成配置或模型凭据。
只把 public-card.json 和指定设备的邀请文件交给对方，不要共享整个目录。

完成配对后，每台电脑运行一次相应的 Start 启动器，先打开指定的核心。
终端窗口保持开启才能收到派工。重新双击启动器可打开现有工作台。
建议只使用包内的 orders.csv 试验。「文件统计」应显示三条订单，数量 9、金额 46。
如果只想单机运行，请使用独立的 M1 试用包。

这是开发版，未完成正式分发签名或公证。运行时保存本地明文任务数据。
安装包内的校验清单只供检查文件完整性。不要将已初始化的工作目录打包转发。
"""


def build(target, out, go):
    windows = target.startswith("windows")
    ext = ".exe" if windows else ""
    exe = "phuket-mesh" + ext
    binary = ROOT / "build" / ("phuket-mesh-" + target + ext)
    entry = (
        "Start.cmd"
        if windows
        else "Start.command"
        if target.startswith("darwin")
        else "Start.sh"
    )
    src = HERE / "launch" / ("Start.cmd" if windows else "Start.sh")
    text = src.read_text(encoding="utf-8")
    files = {
        exe: binary.read_bytes(),
        entry: (text.replace("\n", "\r\n") if windows else text).encode(),
        "README.md": (HERE / "README.md").read_bytes(),
        "RESULTS.md": (HERE / "RESULTS.md").read_bytes(),
        "orders.csv": (HERE.parent / "examples" / "orders.csv").read_bytes(),
        "先读我.txt": INSTRUCTIONS.encode(),
        **licenses(go, binary, "phuket/mesh"),
    }
    files["SHA256SUMS"] = "".join(
        sha(files[k]) + "  " + k + "\n" for k in sorted(files)
    ).encode()
    name = "Phuket-Agent-0.2.0-m2-" + target
    dest = out / (name + ".zip")
    with zipfile.ZipFile(dest, "w") as z:
        for path, value in sorted(files.items()):
            item = zipfile.ZipInfo(name + "/" + path)
            item.create_system = 3
            item.external_attr = (0o100755 if path in (entry, exe) else 0o100644) << 16
            z.writestr(item, value, compress_type=zipfile.ZIP_DEFLATED, compresslevel=8)
    with zipfile.ZipFile(dest) as z:
        if z.testzip() or any(z.read(name + "/" + k) != v for k, v in files.items()):
            raise RuntimeError("bundle failed validation")
    return sha(dest.read_bytes()) + "  " + dest.name + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, default=ROOT / "build" / "m2")
    out = parser.parse_args().out
    out.mkdir(mode=0o700, exist_ok=True, parents=True)
    checksums = "".join(
        build(target, out, os.environ.get("GO", "go")) for target in TARGETS
    )
    (out / "SHA256SUMS").write_bytes(checksums.encode())
    print(checksums, end="")


if __name__ == "__main__":
    main()
