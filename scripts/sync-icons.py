#!/usr/bin/env python3
"""从 icon/lambda-256.png 同步所有派生图标资源。

用法：
    python scripts/sync-icons.py
    make icons   # 同步 PNG/ICO 并重新生成 Windows .syso 资源
"""

from __future__ import annotations

import shutil
import sys
from pathlib import Path

try:
    from PIL import Image
except ImportError:
    sys.exit("缺少 Pillow，请先安装：python -m pip install pillow")

ROOT = Path(__file__).resolve().parent.parent
SOURCE = ROOT / "icon" / "lambda-256.png"
ICO_SIZES = [(16, 16), (24, 24), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)]
PNG_OUTPUTS = [
    (ROOT / "build" / "appicon.png", 1024),
    (ROOT / "frontend" / "dist" / "logo.png", 256),
    (ROOT / "frontend" / "dist" / "favicon.png", 64),
]


def resize_icon(source: Image.Image, edge: int) -> Image.Image:
    """按预乘 alpha 缩放，避免透明像素的 RGB 值在边缘产生杂色光晕。"""
    premultiplied = source.convert("RGBa").resize((edge, edge), Image.Resampling.LANCZOS)
    return premultiplied.convert("RGBA")


def main() -> int:
    if not SOURCE.exists():
        print(f"找不到图标源文件：{SOURCE}", file=sys.stderr)
        return 1

    with Image.open(SOURCE) as opened:
        source = opened.convert("RGBA")

    for path, edge in PNG_OUTPUTS:
        path.parent.mkdir(parents=True, exist_ok=True)
        resize_icon(source, edge).save(path, format="PNG", optimize=True)
        print(f"已生成 {path.relative_to(ROOT).as_posix()} ({edge}x{edge})")

    frames = [resize_icon(source, edge) for edge, _ in ICO_SIZES]
    ico_path = ROOT / "build" / "windows" / "icon.ico"
    ico_path.parent.mkdir(parents=True, exist_ok=True)
    frames[-1].save(ico_path, format="ICO", sizes=ICO_SIZES, append_images=frames[:-1])
    shutil.copyfile(ico_path, ROOT / "build" / "icon.ico")
    sizes = ", ".join(str(edge) for edge, _ in ICO_SIZES)
    print(f"已生成 build/windows/icon.ico 与 build/icon.ico ({sizes})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
