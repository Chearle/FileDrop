from __future__ import annotations

from pathlib import Path

import numpy as np
from PIL import Image, ImageDraw, ImageFilter


ROOT = Path(__file__).resolve().parents[1]
ASSETS = ROOT / "assets"
WEB = ROOT / "web"
ASSETS.mkdir(exist_ok=True)
WEB.mkdir(exist_ok=True)

SIZE = 2048


def rounded_mask(size: int, box: tuple[int, int, int, int], radius: int) -> Image.Image:
    mask = Image.new("L", (size, size), 0)
    ImageDraw.Draw(mask).rounded_rectangle(box, radius=radius, fill=255)
    return mask


def gradient_background() -> Image.Image:
    y, x = np.mgrid[0:SIZE, 0:SIZE]
    progress = np.clip((x * 0.42 + y * 0.58) / (SIZE - 1), 0, 1)
    top = np.array([27, 48, 37], dtype=np.float32)
    bottom = np.array([7, 34, 23], dtype=np.float32)
    rgb = top[None, None, :] * (1 - progress[:, :, None]) + bottom[None, None, :] * progress[:, :, None]

    glow_distance = ((x - 700) ** 2 + (y - 620) ** 2) / (850**2)
    glow = np.clip(1 - glow_distance, 0, 1)[:, :, None]
    glow_color = np.array([63, 126, 83], dtype=np.float32)
    rgb = rgb + glow * glow_color * 0.22

    rgba = np.zeros((SIZE, SIZE, 4), dtype=np.uint8)
    rgba[:, :, :3] = np.clip(rgb, 0, 255).astype(np.uint8)
    rgba[:, :, 3] = 255
    image = Image.fromarray(rgba, "RGBA")
    image.putalpha(rounded_mask(SIZE, (92, 92, SIZE - 92, SIZE - 92), 455))
    return image


def polygon(draw: ImageDraw.ImageDraw, points, fill, outline, width=0):
    draw.polygon(points, fill=fill)
    if width:
        draw.line(points + [points[0]], fill=outline, width=width, joint="curve")


def create_master() -> Image.Image:
    image = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
    image.alpha_composite(gradient_background())

    overlay = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
    draw = ImageDraw.Draw(overlay)
    draw.rounded_rectangle(
        (101, 101, SIZE - 101, SIZE - 101),
        radius=447,
        outline=(133, 181, 148, 72),
        width=12,
    )

    ring_layer = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
    ring_draw = ImageDraw.Draw(ring_layer)
    for radius, alpha, width in ((760, 25, 5), (880, 18, 4), (990, 12, 3)):
        ring_draw.ellipse(
            (SIZE // 2 - radius, SIZE // 2 - radius, SIZE // 2 + radius, SIZE // 2 + radius),
            outline=(167, 226, 183, alpha),
            width=width,
        )
    image.alpha_composite(ring_layer)

    shadow = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
    shadow_draw = ImageDraw.Draw(shadow)
    shadow_draw.ellipse((540, 1320, 1510, 1570), fill=(0, 17, 10, 120))
    shadow = shadow.filter(ImageFilter.GaussianBlur(65))
    image.alpha_composite(shadow)

    top = [(1024, 570), (674, 795), (1024, 1014), (1374, 795)]
    left = [(674, 795), (1024, 1014), (1024, 1450), (674, 1228)]
    right = [(1374, 795), (1024, 1014), (1024, 1450), (1374, 1228)]

    line_color = (10, 43, 29, 255)
    polygon(draw, top, (229, 255, 198, 255), line_color, 26)
    polygon(draw, left, (104, 205, 142, 255), line_color, 26)
    polygon(draw, right, (41, 145, 94, 255), line_color, 26)

    # Soft facet highlights preserve depth at larger icon sizes.
    draw.polygon([(1024, 607), (711, 805), (1024, 981), (1337, 805)], fill=(244, 255, 225, 92))
    draw.line([(705, 835), (1016, 1043)], fill=(194, 255, 209, 90), width=12)
    draw.line([(1016, 1043), (1016, 1410)], fill=(176, 238, 192, 58), width=8)

    arrow = [(1024, 716), (884, 849), (965, 849), (965, 944), (1083, 944), (1083, 849), (1164, 849)]
    draw.polygon(arrow, fill=(20, 71, 45, 255))
    draw.line(arrow + [arrow[0]], fill=(21, 60, 42, 255), width=12, joint="curve")
    image.alpha_composite(overlay)

    # Tiny transfer spark suggests motion without adding a second focal point.
    spark_layer = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
    spark = ImageDraw.Draw(spark_layer)
    spark.ellipse((1425, 480, 1535, 590), fill=(255, 118, 61, 255))
    spark.ellipse((1455, 510, 1505, 560), fill=(255, 206, 164, 230))
    image.alpha_composite(spark_layer)

    highlight = Image.new("RGBA", (SIZE, SIZE), (0, 0, 0, 0))
    highlight_draw = ImageDraw.Draw(highlight)
    highlight_draw.arc((160, 155, SIZE - 160, SIZE - 160), 198, 292, fill=(220, 255, 197, 55), width=9)
    image.alpha_composite(highlight)
    return image


def main() -> None:
    master = create_master()
    master.save(ASSETS / "filedrop-icon-master.png")

    png_sizes = (16, 24, 32, 40, 48, 64, 128, 256, 512)
    for size in png_sizes:
        master.resize((size, size), Image.Resampling.LANCZOS).save(
            ASSETS / f"filedrop-{size}.png", optimize=True
        )

    master.save(
        ASSETS / "filedrop.ico",
        format="ICO",
        sizes=[(16, 16), (24, 24), (32, 32), (40, 40), (48, 48), (64, 64), (128, 128), (256, 256)],
    )
    (WEB / "favicon.ico").write_bytes((ASSETS / "filedrop.ico").read_bytes())


if __name__ == "__main__":
    main()
