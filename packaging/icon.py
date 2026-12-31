"""Draws packaging/icon.icns: a grid of glass apps, one of them coming apart.

python3 icon.py svg > icon.svg      the drawing
python3 icon.py icns icon.png       packs a 1024 x 1024 picture of it (needs Pillow)
"""
import math
import random
import sys


def squircle(cx, cy, r, n=5.0, steps=180):
    """The shape of Mac icons: a superellipse, whose corners have no visible start."""
    pts = []
    for i in range(steps):
        t = 2 * math.pi * i / steps
        c, s = math.cos(t), math.sin(t)
        pts.append(f"{cx + r * math.copysign(abs(c) ** (2 / n), c):.2f},{cy + r * math.copysign(abs(s) ** (2 / n), s):.2f}")
    return "M" + "L".join(pts) + "Z"


def drawing():
    body = squircle(512, 512, 412)
    a, b, r = 378, 646, 118  # centres and half width of the four apps
    out = [f'''<svg xmlns="http://www.w3.org/2000/svg" width="1024" height="1024" viewBox="0 0 1024 1024">
<defs>
<linearGradient id="bg" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#5fb4ff"/><stop offset=".45" stop-color="#2f7bff"/><stop offset="1" stop-color="#3a2fe0"/></linearGradient>
<radialGradient id="glow" cx=".78" cy=".12" r=".75"><stop offset="0" stop-color="#b9f3ff" stop-opacity=".85"/><stop offset="1" stop-color="#b9f3ff" stop-opacity="0"/></radialGradient>
<radialGradient id="deep" cx=".1" cy="1" r=".8"><stop offset="0" stop-color="#7b2ff7" stop-opacity=".75"/><stop offset="1" stop-color="#7b2ff7" stop-opacity="0"/></radialGradient>
<linearGradient id="glass" x1="0" y1="0" x2=".5" y2="1"><stop offset="0" stop-color="#fff" stop-opacity=".97"/><stop offset="1" stop-color="#e3edff" stop-opacity=".74"/></linearGradient>
<linearGradient id="edge" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#fff" stop-opacity="1"/><stop offset=".5" stop-color="#fff" stop-opacity=".25"/><stop offset="1" stop-color="#fff" stop-opacity=".7"/></linearGradient>
<linearGradient id="rim" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#fff" stop-opacity=".75"/><stop offset=".35" stop-color="#fff" stop-opacity=".05"/><stop offset="1" stop-color="#fff" stop-opacity=".28"/></linearGradient>
<filter id="drop" x="-20%" y="-20%" width="140%" height="150%"><feDropShadow dx="0" dy="12" stdDeviation="14" flood-color="#000" flood-opacity=".32"/></filter>
<filter id="lift" x="-40%" y="-40%" width="180%" height="190%"><feDropShadow dx="0" dy="16" stdDeviation="18" flood-color="#120a6b" flood-opacity=".42"/></filter>
<clipPath id="in"><path d="{body}"/></clipPath>
</defs>
<path d="{body}" fill="url(#bg)" filter="url(#drop)"/>
<g clip-path="url(#in)"><rect width="1024" height="1024" fill="url(#glow)"/><rect width="1024" height="1024" fill="url(#deep)"/></g>
<path d="{squircle(512, 512, 409.5)}" fill="none" stroke="url(#rim)" stroke-width="5"/>''']
    for x, y in ((a, a), (a, b), (b, b)):
        out.append(f'<path d="{squircle(x, y, r)}" fill="url(#glass)" filter="url(#lift)"/>'
                   f'<path d="{squircle(x, y, r - 2.5)}" fill="none" stroke="url(#edge)" stroke-width="5"/>')
    # The fourth is made of small squares that drift off to the top right.
    rnd, n, w = random.Random(11), 5, 2 * r / 5
    out.append('<g filter="url(#lift)">')
    for i in range(n):
        for j in range(n):
            far = (i + (n - 1 - j)) / (2 * (n - 1))  # 0 at the near corner, 1 at the far one
            go = max(0, far - .3) / .7
            if i in (0, n - 1) and j in (0, n - 1) and not (i == n - 1 and j == 0):
                k = .8  # rounder corners
            else:
                k = 1
            x = b - r + w * (i + .5) + go ** 1.5 * (92 + rnd.uniform(-14, 26))
            y = a - r + w * (j + .5) - go ** 1.5 * (92 + rnd.uniform(-14, 26))
            size = w / 2 * k * (.93 - .5 * go ** 1.2)
            out.append(f'<path d="{squircle(x, y, size, 4, 60)}" fill="#fff" fill-opacity="{.95 - .5 * go:.2f}" transform="rotate({go * rnd.uniform(-35, 35):.1f} {x:.1f} {y:.1f})"/>')
    out.append('</g></svg>')
    return "\n".join(out)


if sys.argv[1] == "svg":
    print(drawing())
else:
    import os
    from PIL import Image
    here = os.path.dirname(os.path.abspath(__file__))
    art = Image.open(sys.argv[2]).convert("RGBA")
    art.save(os.path.join(here, "icon.icns"), append_images=[art.resize((s, s), Image.LANCZOS) for s in (512, 256, 128, 64, 32, 16)])
