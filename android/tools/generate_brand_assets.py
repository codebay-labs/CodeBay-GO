#!/usr/bin/env python3
"""Derive Android assets from approved CodeBay captain logo and portrait splash.

Usage: python3 android/tools/generate_brand_assets.py logo.png mobile-splash.png
Requires Pillow and numpy; only the resulting image resources ship in the APK.
The artwork and wordmark come from the approved images, not a redraw.
"""
import argparse
from pathlib import Path

import numpy as np
from PIL import Image


def backdrop_of(rgb: np.ndarray, margin: int) -> np.ndarray:
    """Estimate the empty background from each image's unobstructed side margins."""
    h, w, _ = rgb.shape
    left = np.median(rgb[:, :margin], axis=1)[:, None, :]
    right = np.median(rgb[:, -margin:], axis=1)[:, None, :]
    blend = np.linspace(0, 1, w)[None, :, None]
    return left * (1 - blend) + right * blend


def transparent_art(rgb: np.ndarray, background: np.ndarray) -> Image.Image:
    # Keep the solid character, wordmark and their soft shadows; remove only
    # the nearly uniform outside matte. Uncomposite edge pixels so they don't
    # produce white fringes against a different surface.
    delta = np.max(np.abs(rgb - background), axis=2)
    alpha = np.clip((delta - 3.0) / 30.0, 0, 1)
    foreground = np.clip(
        (rgb - (1 - alpha[:, :, None]) * background)
        / np.maximum(alpha[:, :, None], 1e-6),
        0,
        255,
    )
    rgba = np.dstack((foreground, alpha * 255)).round().astype(np.uint8)
    rgba[rgba[:, :, 3] == 0, :3] = 0
    return Image.fromarray(rgba)


def make_launcher(logo: Path, dest: Path) -> None:
    im = np.asarray(Image.open(logo).convert("RGB"), dtype=np.float32)
    assert im.shape == (1254, 1254, 3), "Unexpected approved logo dimensions"
    mascot = transparent_art(im, backdrop_of(im, 100))
    alpha = np.asarray(mascot)[:, :, 3]
    yy, xx = np.nonzero(alpha >= 128)
    x0, y0, x1, y1 = (
        int(xx.min()), int(yy.min()), int(xx.max()) + 1, int(yy.max()) + 1
    )
    center_x, center_y = (x0 + x1) / 2, (y0 + y1) / 2
    radius = np.max(np.hypot(xx - center_x, yy - center_y))
    # Android adaptive-icon layers are 108dp wide and only a central 66dp
    # diameter is guaranteed against launcher-defined masks.
    side = 1024
    scale = (side * 0.59 / 2) / radius
    pad = 16
    crop = mascot.crop((x0 - pad, y0 - pad, x1 + pad, y1 + pad))
    size = (round(crop.width * scale), round(crop.height * scale))
    crop = crop.resize(size, Image.Resampling.LANCZOS)
    canvas = Image.new("RGBA", (side, side))
    canvas.paste(crop, ((side - size[0]) // 2, (side - size[1]) // 2))
    canvas.save(dest / "launcher_foreground.png", optimize=True)


def make_splash(splash: Path, dest: Path) -> None:
    rgb = np.asarray(Image.open(splash).convert("RGB"), dtype=np.float32).copy()
    assert rgb.shape == (1684, 934, 3), "Unexpected approved Night splash dimensions"
    # Preserve the approved otter, orbital mesh, wordmark and slogan verbatim.
    # Replace only the baked-in loading dots with neighboring background
    # samples so the runtime can animate them independently.
    x0, y0, x1, y1 = 395, 1340, 540, 1396
    top = rgb[y0 - 8:y0, x0:x1].mean(axis=0)
    bottom = rgb[y1:y1 + 8, x0:x1].mean(axis=0)
    blend = np.linspace(0, 1, y1 - y0)[:, None, None]
    rgb[y0:y1, x0:x1] = top * (1 - blend) + bottom * blend

    # Blend only the empty outer margin to the real app background. The source
    # artwork then scales proportionally without a hard rectangular seam
    # on tall phones, tablets and landscape displays.
    h, w, _ = rgb.shape
    ys, xs = np.indices((h, w))
    distance = np.minimum(np.minimum(xs, w - 1 - xs), np.minimum(ys, h - 1 - ys))
    opacity = np.clip(distance / 72, 0, 1)[:, :, None]
    background = np.array([16, 21, 21], dtype=np.float32)
    rgb = rgb * opacity + background * (1 - opacity)
    Image.fromarray(rgb.round().astype(np.uint8)).save(
        dest / "brand_splash_art.webp", lossless=True, method=6
    )

def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("logo", type=Path)
    parser.add_argument("mobile_splash", type=Path)
    args = parser.parse_args()
    dest = Path(__file__).resolve().parents[1] / "src/main/res/drawable-nodpi"
    make_launcher(args.logo, dest)
    make_splash(args.mobile_splash, dest)


if __name__ == "__main__":
    main()
