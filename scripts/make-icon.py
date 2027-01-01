"""从 app/build/appicon.png（1024x1024 源图）重新生成 app/build/windows/icon.ico。

每个尺寸都从 1024 源图直接用 LANCZOS 缩放（不要先缩到 256 再缩，那样小尺寸
会二次插值发糊）；<256 帧存 32bpp BMP，256 帧存 PNG（Windows 资源管理器的惯例）。

小尺寸（<=48）先按不透明外框裁成正方形（源图若有留白/投影就裁掉,内容满画布则
不变）,再按白底合成做自动色阶 + 轻锐化,让细线条在 16/32px 不至于糊成一片。
大尺寸（>=64）保留原稿观感。换 logo / 换 appicon.png 后跑一次:
    python scripts/make-icon.py
"""
import io
import os
import struct

from PIL import Image, ImageFilter, ImageOps

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SRC = os.path.join(ROOT, "app", "build", "appicon.png")
OUT = os.path.join(ROOT, "app", "build", "windows", "icon.ico")
SIZES = [16, 24, 32, 48, 64, 128, 256]
CROP_UPTO = 48  # 该尺寸及以下裁掉留白与投影


def card_square(src):
    """卡片主体（不透明区）外接框扩成正方形，供小尺寸裁切。"""
    box = src.getchannel("A").point(lambda v: 255 if v >= 250 else 0).getbbox()
    l, t, r, b = box
    side = max(r - l, b - t)
    cx, cy = (l + r) // 2, (t + b) // 2
    x0, y0 = cx - side // 2, cy - side // 2
    return src.crop((x0, y0, x0 + side, y0 + side))


def enhance_small(img):
    """小尺寸细线条会糊成一片:按白底合成后自动色阶 + 轻锐化,让线条更实。
    只给 <=CROP_UPTO 用,大尺寸保留原稿观感。"""
    rgba = img.convert("RGBA")
    alpha = rgba.getchannel("A")
    white = Image.new("RGBA", rgba.size, (255, 255, 255, 255))
    gray = Image.alpha_composite(white, rgba).convert("L")
    gray = ImageOps.autocontrast(gray, cutoff=1)
    gray = gray.filter(ImageFilter.UnsharpMask(radius=0.6, percent=110, threshold=2))
    return Image.merge("RGBA", (gray, gray, gray, alpha))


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
    return data[:8] + struct.pack("<I", size * 2) + data[12:]


def main():
    src = Image.open(SRC).convert("RGBA")
    assert src.size == (1024, 1024), src.size
    small_src = card_square(src)

    frames = []
    for size in SIZES:
        # 每个尺寸独立从源图缩放，避免二次插值
        base = small_src if size <= CROP_UPTO else src
        img = base.resize((size, size), Image.LANCZOS)
        if size <= CROP_UPTO:
            img = enhance_small(img)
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

