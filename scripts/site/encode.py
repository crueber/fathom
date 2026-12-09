#!/usr/bin/env python3
"""Encodes raw 2x PNG captures into responsive 1280w and 640w WebP assets under site/img/."""
import glob
import os
import sys
from PIL import Image


def encode_webp(src_path: str, dst_path: str, target_w: int, quality: int) -> int:
    with Image.open(src_path) as im:
        w, h = im.size
        target_h = round(h * (target_w / w))
        resized = im.resize((target_w, target_h), Image.Resampling.LANCZOS)
        resized.save(dst_path, format="WEBP", quality=quality, method=6)
    return os.path.getsize(dst_path)


def optimize_png(path: str) -> int:
    with Image.open(path) as im:
        if im.size != (1200, 630):
            raise RuntimeError(f"{path} must be 1200x630, got {im.size}")
        # Keep truecolor RGB (no 256-color quantization) so radial gradients stay band-free.
        rgb = im.convert("RGB")
    rgb.save(path, format="PNG", optimize=True)
    return os.path.getsize(path)


def main() -> int:
    if len(sys.argv) != 3:
        print(f"usage: {sys.argv[0]} RAW_DIR OUT_IMG_DIR", file=sys.stderr)
        return 2

    raw_dir, out_dir = sys.argv[1], sys.argv[2]
    os.makedirs(out_dir, exist_ok=True)

    pngs = sorted(glob.glob(os.path.join(raw_dir, "*.png")))
    if not pngs:
        print(f"no PNG screenshots found in {raw_dir}", file=sys.stderr)
        return 1

    total_bytes = 0
    for src in pngs:
        stem = os.path.splitext(os.path.basename(src))[0]
        # Slightly lower lossy quality on small thumbnails to keep the whole site lightweight.
        s1280 = encode_webp(src, os.path.join(out_dir, f"{stem}-1280.webp"), 1280, 84)
        s640 = encode_webp(src, os.path.join(out_dir, f"{stem}-640.webp"), 640, 80)
        total_bytes += s1280 + s640
        print(f"{stem}: 1280w={s1280 // 1024} KiB, 640w={s640 // 1024} KiB")

    og_path = os.path.join(out_dir, "og.png")
    if os.path.isfile(og_path):
        og_bytes = optimize_png(og_path)
        total_bytes += og_bytes
        print(f"og.png: {og_bytes // 1024} KiB (1200x630)")

    print(f"total images: {total_bytes} B ({total_bytes / 1024:.1f} KiB)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
