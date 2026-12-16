"""Builds build/icon.ico: the app icon at every size Windows asks for.

The large sizes (64 px and up) are build/icon.png scaled down. The small ones
(16 to 48 px: the tray, the title bar, the taskbar, Explorer's lists) are
drawn here from the same shapes made bolder, because the full artwork scaled
to 16 px is a dark blur. Run it after changing icon.png:

    python3 build/make_icon.py
"""
import io
import math
import os
import struct

from PIL import Image, ImageDraw, ImageFilter

HERE = os.path.dirname(os.path.abspath(__file__))
SS = 16  # supersampling

# The gauge's colours going clockwise from its lower-left end to its
# lower-right end, as in icon.png.
STOPS = [(0.00, (217, 40, 86)), (0.22, (255, 82, 55)), (0.50, (255, 153, 34)),
         (0.78, (190, 226, 121)), (1.00, (69, 219, 132))]
TILE = (15, 9, 24)
GAP = 40  # degrees each side of straight down left open


def lerp(a, b, t):
    return tuple(round(x + (y - x) * t) for x, y in zip(a, b))


def color_at(t):
    for (t0, c0), (t1, c1) in zip(STOPS, STOPS[1:]):
        if t <= t1:
            return lerp(c0, c1, (t - t0) / (t1 - t0))
    return STOPS[-1][1]


def small(size):
    # Bolder at 16 px, closer to the artwork's proportions by 48 px.
    k = min(1.0, max(0.0, (size - 16) / 32))
    mix = lambda a, b: a + (b - a) * k
    S = size * SS
    margin = mix(0.02, 0.055) * S
    corner = mix(0.20, 0.17) * S
    radius = mix(0.32, 0.275) * S       # middle of the arc
    stroke = mix(0.15, 0.10) * S
    dot = mix(0.13, 0.085) * S
    halo = mix(0.20, 0.17) * S
    c = S / 2

    img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    d.rounded_rectangle([margin, margin, S - margin, S - margin], corner, fill=TILE + (255,))

    # Arc: one thin wedge per degree, each in its own colour, cut to a ring.
    arc = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    a = ImageDraw.Draw(arc)
    start, end = 90 + GAP, 90 + 360 - GAP  # PIL angles: 0 = right, clockwise
    box = [c - radius - stroke / 2, c - radius - stroke / 2, c + radius + stroke / 2, c + radius + stroke / 2]
    span = end - start
    for i in range(span):
        a.pieslice(box, start + i, start + i + 1.5, fill=color_at(i / span) + (255,))
    hole = Image.new("L", (S, S), 255)
    r = radius - stroke / 2
    ImageDraw.Draw(hole).ellipse([c - r, c - r, c + r, c + r], fill=0)
    arc.putalpha(Image.composite(arc.getchannel("A"), hole, hole))
    img.alpha_composite(arc)

    # The glowing centre: a warm halo, then a near-white core.
    glow = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    ImageDraw.Draw(glow).ellipse([c - halo, c - halo, c + halo, c + halo], fill=(231, 160, 80, 150))
    glow = glow.filter(ImageFilter.GaussianBlur(halo * 0.25))
    img.alpha_composite(glow)
    ImageDraw.Draw(img).ellipse([c - dot, c - dot, c + dot, c + dot], fill=(255, 244, 222, 255))

    return img.resize((size, size), Image.LANCZOS)


def write_ico(path, images):
    entries, blobs = [], []
    offset = 6 + 16 * len(images)
    for im in images:
        buf = io.BytesIO()
        im.save(buf, "PNG", optimize=True)
        b = buf.getvalue()
        w = im.width if im.width < 256 else 0
        entries.append(struct.pack("<BBBBHHII", w, w, 0, 0, 1, 32, len(b), offset))
        blobs.append(b)
        offset += len(b)
    with open(path, "wb") as f:
        f.write(struct.pack("<HHH", 0, 1, len(images)))
        f.writelines(entries)
        f.writelines(blobs)


if __name__ == "__main__":
    art = Image.open(os.path.join(HERE, "icon.png")).convert("RGBA")
    images = [small(s) for s in (16, 20, 24, 32, 40, 48)]
    images += [art.resize((s, s), Image.LANCZOS) for s in (64, 96, 128)] + [art]
    write_ico(os.path.join(HERE, "icon.ico"), images)
    # The browser tab's icon, for when the UI opens in a browser.
    images[3].save(os.path.join(HERE, "..", "internal", "app", "web", "favicon.png"), optimize=True)
