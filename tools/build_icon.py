"""Build transparent master PNG, embedded header PNG, multi-size Win32 ICO,
and a light/dark taskbar QA preview sheet from Variant A logo source.
"""

from __future__ import annotations

import argparse
import io
import math
import os
import struct
from pathlib import Path

import numpy as np
from PIL import Image, ImageFilter


def rounded_rect_sdf(
    xs: np.ndarray, ys: np.ndarray, cx: float, cy: float, hw: float, hh: float, r: float
) -> np.ndarray:
    qx = np.abs(xs - cx) - (hw - r)
    qy = np.abs(ys - cy) - (hh - r)
    out = np.hypot(np.maximum(qx, 0.0), np.maximum(qy, 0.0))
    inn = np.minimum(np.maximum(qx, qy), 0.0)
    return out + inn - r


def extract_masked_squircle(src_path: Path) -> Image.Image:
    rgb_im = Image.open(src_path).convert("RGB")
    arr = np.array(rgb_im, dtype=np.float32)
    h, w, _ = arr.shape

    border = np.concatenate([arr[0, :], arr[-1, :], arr[:, 0], arr[:, -1]], axis=0)
    bg = np.median(border, axis=0)
    diff = np.linalg.norm(arr - bg, axis=2)

    # Measure bright shadow-free left & top outer edges (diff > 22) and gold-frame center
    # so subtle directional shading on the right/bottom rim does not shift the center.
    mid_left = diff[h // 2 - 48 : h // 2 + 48, : w // 2] > 22.0
    x_min = float(np.where(mid_left.mean(axis=0) > 0.5)[0][0])

    top_mid = diff[: h // 2, w // 2 - 48 : w // 2 + 48] > 22.0
    y_min = float(np.where(top_mid.mean(axis=1) > 0.5)[0][0])

    gold_x = np.where(
        (arr[h // 2, :, 0] > 150) & (arr[h // 2, :, 1] > 120) & (arr[h // 2, :, 2] < 130)
    )[0]
    gold_y = np.where(
        (arr[:, w // 2, 0] > 150) & (arr[:, w // 2, 1] > 120) & (arr[:, w // 2, 2] < 130)
    )[0]
    cx = float(gold_x[0] + gold_x[-1]) / 2.0
    cy = float(gold_y[0] + gold_y[-1]) / 2.0
    hw = cx - x_min
    hh = cy - y_min
    half = (hw + hh) / 2.0
    hw = half
    hh = half

    yy, xx = np.mgrid[0:h, 0:w].astype(np.float32)

    # Fit exact corner radius R against the bright top-left corner (zero drop shadow / dark shading).
    tl_corner_mask = (yy < cy - 0.45 * hh) & (xx < cx - 0.45 * hw)
    observed_inside = (diff > 22.0)[tl_corner_mask]
    best_r = 167.5
    best_err = float("inf")
    for r_cand in np.linspace(150.0, 195.0, 181):
        sdf_c = rounded_rect_sdf(xx[tl_corner_mask], yy[tl_corner_mask], cx, cy, hw, hh, float(r_cand))
        pred_inside = sdf_c <= 0.0
        err = int(np.count_nonzero(pred_inside != observed_inside))
        if err < best_err:
            best_err = err
            best_r = float(r_cand)

    print(
        f"Fitted squircle: cx={cx:.2f}, cy={cy:.2f}, half={hw:.2f}, R={best_r:.2f} "
        f"(top-left corner mismatch={best_err} px), bg={bg.round(1).tolist()}"
    )

    # Inset slightly by 0.6px so zero dark border or drop-shadow pixels bleed through.
    sdf = rounded_rect_sdf(xx, yy, cx, cy, hw, hh, best_r) + 0.6
    alpha = np.clip((0.5 - sdf) / 1.25, 0.0, 1.0)

    # Unmix edge foreground RGB against background to prevent dark halo on light taskbars.
    out_rgb = arr.copy()
    edge = (alpha > 0.0) & (alpha < 0.999)
    a_edge = alpha[edge, None]
    out_rgb[edge] = np.clip((arr[edge] - (1.0 - a_edge) * bg[None, :]) / np.maximum(a_edge, 0.25), 0.0, 255.0)
    out_rgb[alpha <= 0.0] = 0.0

    rgba = np.dstack([
        np.rint(out_rgb).astype(np.uint8),
        np.rint(alpha * 255.0).astype(np.uint8),
    ])

    # Tight square crop around the masked badge.
    pad_crop = 1
    side = int(math.ceil(hw * 2.0)) + pad_crop * 2
    x0 = int(round(cx - side / 2.0))
    y0 = int(round(cy - side / 2.0))
    crop = rgba[y0 : y0 + side, x0 : x0 + side]
    return Image.fromarray(crop, mode="RGBA")


def render_size(
    badge: Image.Image,
    target_size: int,
    pad: int,
    unsharp: tuple[float, int, int] | None = None,
) -> Image.Image:
    inner = target_size - pad * 2
    # Premultiplied-alpha resize avoids dark RGB bleeding along transparent corners.
    resized = badge.convert("RGBa").resize((inner, inner), Image.Resampling.LANCZOS).convert("RGBA")

    if unsharp is not None:
        r, g, b, a = resized.split()
        rgb = Image.merge("RGB", (r, g, b)).filter(
            ImageFilter.UnsharpMask(radius=unsharp[0], percent=unsharp[1], threshold=unsharp[2])
        )
        r2, g2, b2 = rgb.split()
        resized = Image.merge("RGBA", (r2, g2, b2, a))

    if pad == 0:
        return resized
    canvas = Image.new("RGBA", (target_size, target_size), (0, 0, 0, 0))
    canvas.paste(resized, (pad, pad))
    return canvas


def encode_dib_frame(im: Image.Image) -> bytes:
    """Encode RGBA image as a Win32 32-bit BGRA BITMAPINFOHEADER DIB + 1-bit AND mask."""
    im = im.convert("RGBA")
    w, h = im.size
    arr = np.array(im, dtype=np.uint8)

    # Bottom-up BGRA XOR mask.
    flipped = arr[::-1, :, :]
    bgra = flipped[:, :, [2, 1, 0, 3]].tobytes()

    # Bottom-up 1-bit AND mask, MSB-first, each row padded to 4 bytes (DWORD).
    and_stride = ((w + 31) // 32) * 4
    and_rows = bytearray(and_stride * h)
    alpha_flipped = flipped[:, :, 3]
    for y in range(h):
        row_off = y * and_stride
        row_alpha = alpha_flipped[y]
        for x in range(w):
            if row_alpha[x] == 0:
                and_rows[row_off + (x >> 3)] |= 0x80 >> (x & 7)

    bi_size_image = len(bgra) + len(and_rows)
    header = struct.pack(
        "<IiiHHIIiiII",
        40,            # biSize
        w,             # biWidth
        h * 2,         # biHeight (XOR + AND masks combined)
        1,             # biPlanes
        32,            # biBitCount
        0,             # biCompression = BI_RGB
        bi_size_image, # biSizeImage
        0,             # biXPelsPerMeter
        0,             # biYPelsPerMeter
        0,             # biClrUsed
        0,             # biClrImportant
    )
    return header + bgra + bytes(and_rows)


def encode_png_frame(im: Image.Image) -> bytes:
    buf = io.BytesIO()
    im.save(buf, format="PNG", optimize=True)
    return buf.getvalue()


def write_ico(frames: list[tuple[int, bytes]], dst: Path) -> None:
    count = len(frames)
    icondir = struct.pack("<HHH", 0, 1, count)
    offset = 6 + 16 * count
    entries = bytearray()
    payloads = bytearray()
    for sz, data in frames:
        dim = 0 if sz >= 256 else sz
        entries += struct.pack(
            "<BBBBHHII",
            dim,        # bWidth
            dim,        # bHeight
            0,          # bColorCount
            0,          # bReserved
            1,          # wPlanes
            32,         # wBitCount
            len(data),  # dwBytesInRes
            offset,     # dwImageOffset
        )
        payloads += data
        offset += len(data)
    dst.write_bytes(icondir + bytes(entries) + bytes(payloads))


def build_preview_sheet(images_by_size: dict[int, Image.Image], dst: Path) -> None:
    """Composite 256/64/32/16 icons over light (#F3F3F3) and dark (#1C1C1C) strips."""
    sizes = [256, 64, 32, 16]
    gap = 36
    pad_x = 36
    strip_h = 304
    total_w = pad_x * 2 + sum(sizes) + gap * (len(sizes) - 1)
    sheet = Image.new("RGB", (total_w, strip_h * 2), (243, 243, 243))

    for idx, bg_col in enumerate([(243, 243, 243), (28, 28, 28)]):
        strip = Image.new("RGBA", (total_w, strip_h), bg_col + (255,))
        x = pad_x
        for sz in sizes:
            im = images_by_size[sz]
            y = (strip_h - sz) // 2
            strip.alpha_composite(im, (x, y))
            x += sz + gap
        sheet.paste(strip.convert("RGB"), (0, idx * strip_h))

    dst.parent.mkdir(parents=True, exist_ok=True)
    sheet.save(dst, format="PNG")


def load_badge(src_path: Path) -> Image.Image:
    im = Image.open(src_path)
    if im.mode == "RGBA" and im.getpixel((0, 0))[3] == 0:
        bbox = im.getbbox()
        if bbox is not None:
            return im.crop(bbox)
        return im
    return extract_masked_squircle(src_path)


def main() -> None:
    repo_root = Path(__file__).resolve().parent.parent
    assets_dir = repo_root / "assets"
    assets_dir.mkdir(parents=True, exist_ok=True)
    uiapp_dir = repo_root / "internal" / "uiapp"
    master_path = assets_dir / "icon.png"

    parser = argparse.ArgumentParser(description="Build GBFR Lobby Browser icon assets.")
    parser.add_argument(
        "--src",
        type=Path,
        default=master_path,
        help="Source icon PNG (transparent RGBA master or opaque raw artwork).",
    )
    parser.add_argument(
        "--preview",
        type=Path,
        default=None,
        help="Optional output path for light/dark taskbar preview sheet.",
    )
    args = parser.parse_args()

    src = args.src
    if not src.exists():
        raise FileNotFoundError(f"Source icon image not found: {src}")

    badge = load_badge(src)
    written: list[Path] = []

    # 1. Master 512x512 transparent PNG (8px margin per side) when building from a separate source.
    if src.resolve() != master_path.resolve():
        master_512 = render_size(badge, 512, pad=8)
        master_512.save(master_path, format="PNG", optimize=True)
        written.append(master_path)

    # 2. Embedded 64x64 header PNG (full-bleed, gentle RGB unsharp).
    header_path = uiapp_dir / "icon_header.png"
    header_64 = render_size(badge, 64, pad=0, unsharp=(0.7, 80, 2))
    header_64.save(header_path, format="PNG", optimize=True)
    written.append(header_path)

    # 3. Spec-compliant multi-resolution Win32 ICO.
    specs: list[tuple[int, int, tuple[float, int, int] | None, str]] = [
        (16, 0, (0.65, 115, 2), "dib"),
        (24, 0, (0.65, 115, 2), "dib"),
        (32, 1, (0.70, 85, 2), "dib"),
        (48, 1, (0.70, 85, 2), "dib"),
        (64, 1, (0.70, 85, 2), "dib"),
        (256, 4, None, "png"),
    ]
    ico_frames: list[tuple[int, bytes]] = []
    rendered_map: dict[int, Image.Image] = {}
    for sz, pad, usm, mode in specs:
        im = render_size(badge, sz, pad=pad, unsharp=usm)
        rendered_map[sz] = im
        payload = encode_dib_frame(im) if mode == "dib" else encode_png_frame(im)
        ico_frames.append((sz, payload))

    ico_path = assets_dir / "icon.ico"
    write_ico(ico_frames, ico_path)
    written.append(ico_path)

    # 4. Optional light/dark taskbar QA preview sheet.
    if args.preview is not None:
        build_preview_sheet(rendered_map, args.preview)
        written.append(args.preview)

    for p in written:
        print(f"Wrote {p} ({os.path.getsize(p):,} bytes)")


if __name__ == "__main__":
    main()
