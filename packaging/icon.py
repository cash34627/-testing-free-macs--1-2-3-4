"""Draws packaging/icon.icns: a pane of glass lifting off a coloured tile. Needs Pillow."""
from PIL import Image, ImageChops, ImageDraw, ImageFilter
import os

N = 2048
u = N / 1024


def shape(x0, y0, x1, y1, r):
    m = Image.new("L", (N, N), 0)
    ImageDraw.Draw(m).rounded_rectangle([v * u for v in (x0, y0, x1, y1)], r * u, fill=255)
    return m


def fade(top, bottom):
    strip = Image.new("RGB", (1, 256))
    for y in range(256):
        strip.putpixel((0, y), tuple(round(a + (b - a) * y / 255) for a, b in zip(top, bottom)))
    return strip.resize((N, N), Image.BICUBIC)


def rim(mask, width):
    return ImageChops.subtract(mask, mask.filter(ImageFilter.MinFilter(3)).filter(ImageFilter.GaussianBlur(width * u)))


def scaled(mask, k):
    return mask.point(lambda v: int(v * k))


tile = shape(100, 100, 924, 924, 186)
art = fade((255, 122, 92), (214, 32, 74)).convert("RGBA")

# A darker print stays behind where the pane was.
art.paste((120, 6, 40, 255), (0, 0), scaled(shape(262, 292, 702, 732, 104), .34))

pane = shape(330, 250, 770, 690, 104)
shadow = ImageChops.offset(pane, 0, int(26 * u)).filter(ImageFilter.GaussianBlur(30 * u))
art.paste((96, 0, 34, 255), (0, 0), scaled(shadow, .42))
frosted = art.filter(ImageFilter.GaussianBlur(20 * u))
frosted = Image.blend(frosted, Image.new("RGBA", (N, N), (255, 255, 255, 255)), .36)
art.paste(frosted, (0, 0), pane)
light = fade((255, 255, 255), (0, 0, 0)).convert("L")
art.paste((255, 255, 255, 255), (0, 0), ImageChops.multiply(scaled(pane, .3), light))
art.paste((255, 255, 255, 255), (0, 0), scaled(rim(pane, 5), .95))

cross = Image.new("L", (N, N), 0)
d = ImageDraw.Draw(cross)
for a, b in (((468, 388), (632, 552)), ((632, 388), (468, 552))):
    d.line([a[0] * u, a[1] * u, b[0] * u, b[1] * u], fill=255, width=int(54 * u))
    for x, y in (a, b):
        d.ellipse([(x - 27) * u, (y - 27) * u, (x + 27) * u, (y + 27) * u], fill=255)
art.paste((255, 255, 255, 255), (0, 0), cross)
art.paste((255, 255, 255, 255), (0, 0), scaled(ImageChops.multiply(rim(tile, 4), light), .7))

out = Image.new("RGBA", (N, N))
under = Image.new("RGBA", (N, N))
under.paste((0, 0, 0, 90), (0, int(10 * u)), tile)
out.alpha_composite(under.filter(ImageFilter.GaussianBlur(12 * u)))
out.paste(art, (0, 0), tile)
here = os.path.dirname(os.path.abspath(__file__))
out.resize((1024, 1024), Image.LANCZOS).save(os.path.join(here, "icon.icns"))
