# The icon set the Go shell serves

These files are what a browser fetches before it has a page: the tab icon, the
icons an installed app wears, and the web manifest that names them. The reference
carries the same set in `public/icons/` and `public/manifest.webmanifest`; the
Copied column says which file each one came from.

| File | Copied from | Notes |
| --- | --- | --- |
| `favicon.svg` | `public/icons/favicon.svg` | The wax seal on its tile, the product's default motif. Byte for byte. |
| `apple-touch-icon.png` | `public/icons/apple-touch-icon.png` | 180x180. iOS rounds the corners itself, so the square is filled. |
| `icon-192.png` | `public/icons/icon-192.png` | Named by the manifest. |
| `icon-512.png` | `public/icons/icon-512.png` | Named by the manifest. |
| `icon-maskable-512.png` | `public/icons/icon-maskable-512.png` | The maskable purpose, so a launcher may crop it to any shape. |
| `favicon.ico` | drawn from `favicon.svg` | 16, 32 and 48, PNG-compressed entries in an ICO container. The reference has none; see below. |
| `manifest.webmanifest` | `public/manifest.webmanifest` | Edited: `start_url` is `/`, no `protocol_handlers`, `background_color` is the port's own. See `../brand.go`. |

## Why the .ico is new

The reference links only the SVG, and records why in
`templates/_partials/_favicon.html.twig`: the browser requests `/favicon.ico`
anyway, no route matches it, and the 404 reaches the log at error level. Nobody
made that request; the browser did. Serving the file answers it instead, and the
implicit request no longer depends on which icon a browser decides to prefer.

## Rebuilding it

`cairosvg` renders the SVG at the three sizes, and a few lines pack them into an
ICO. The packer is the format's own layout: a 6-byte header, one 16-byte
directory entry per image, then the PNG payloads. Run this from a checkout root
with `cairosvg` installed (`pipx install cairosvg`), and replace `favicon.ico`
with what it writes.

```python
import io, struct, cairosvg

sizes = [16, 32, 48]
src = "server/internal/webui/brand/favicon.svg"
pngs = [cairosvg.svg2png(url=src, output_width=s, output_height=s) for s in sizes]

out = io.BytesIO()
out.write(struct.pack("<HHH", 0, 1, len(sizes)))
offset = 6 + 16 * len(sizes)
for size, png in zip(sizes, pngs):
    out.write(struct.pack("<BBBBHHII", size, size, 0, 0, 1, 32, len(png), offset))
    offset += len(png)
for png in pngs:
    out.write(png)
open("server/internal/webui/brand/favicon.ico", "wb").write(out.getvalue())
```

The PNGs beside it are not regenerated this way: they came from the reference, and
redrawing them here would drift from it. Copy a new set from `public/icons/`
instead, and update the reference's own files first.
