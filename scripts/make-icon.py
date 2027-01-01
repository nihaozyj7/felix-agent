"""从前端品牌 SVG 生成 Wails 的 appicon.png 和 Windows 多尺寸 icon.ico。

仓库根目录运行: python scripts/make-icon.py (依赖 Pillow、resvg-py)。
"""
import io
import struct
from pathlib import Path

import resvg_py
from PIL import Image, ImageFilter

APP = Path(__file__).resolve().parents[1] / "app"
SRC = APP / "frontend/src/assets/logo.svg"
PNG = APP / "build/appicon.png"
OUT = APP / "build/windows/icon.ico"
SIZES = [16, 24, 32, 48, 64, 128, 256]


def frame_bytes(img, size):
    """返回该尺寸的帧数据: 256 用 PNG，其余用 32bpp DIB（含高度翻倍修正）。"""
    if size >= 256:
        buf = io.BytesIO()
        img.save(buf, format="PNG", optimize=True)
        return buf.getvalue()
    buf = io.BytesIO()
    img.save(buf, format="DIB")
    data = buf.getvalue()
    # ICO 里 DIB 的 biHeight 要写成 XOR+AND 两张位图的总高（原高 * 2）
    mask = bytes(((size + 31) // 32) * 4 * size)  # 32bpp 由 alpha 控制透明度，AND 行补齐到 DWORD。
    return data[:8] + struct.pack("<I", size * 2) + data[12:] + mask


def main():
    png = resvg_py.svg_to_bytes(svg_path=str(SRC), width=1024, height=1024)
    src = Image.open(io.BytesIO(png)).convert("RGBA")
    src.save(PNG, optimize=True)

    frames = []
    for size in SIZES:
        # 各帧直接从大图缩放。小尺寸只锐化预乘颜色，保留金瞳和透明边缘。
        img = src.resize((size, size), Image.Resampling.LANCZOS)
        if size <= 48:
            rgb = Image.merge("RGB", img.convert("RGBa").split()[:3])
            rgb = rgb.filter(ImageFilter.UnsharpMask(radius=0.6, percent=90, threshold=2))
            img = Image.merge("RGBa", (*rgb.split(), img.getchannel("A"))).convert("RGBA")
        frames.append((size, frame_bytes(img, size)))

    offset = 6 + 16 * len(frames)
    out = bytearray(struct.pack("<HHH", 0, 1, len(frames)))
    for size, data in frames:
        out += struct.pack(
            "<BBBBHHII", size if size < 256 else 0, size if size < 256 else 0,
            0, 0, 1, 32, len(data), offset,
        )
        offset += len(data)
    for _, data in frames:
        out += data

    with open(OUT, "wb") as f:
        f.write(out)
    print("wrote", OUT, len(out), "bytes")


if __name__ == "__main__":
    main()

