**The Go app is installable and shows the plMail mark in the tab.** Its shell rendered a
`<head>` with a stylesheet and nothing else, so a tab wore a default glyph and every visit asked
for `/favicon.ico`, which the shell's catch-all answered with the page itself: 200, `text/html`, a
broken icon. The shell now serves the reference's own set — the wax-seal tab icon, the 180-pixel
apple-touch-icon, the 192 and 512 install icons with their maskable sibling, and a web manifest
that starts at the inbox — each with its own content type, and `/favicon.ico` built from the same
drawing at 16, 32 and 48 so the request a browser makes without a page is answered with an icon.
The head links the SVG alone and not the PNG beside it, because Firefox picks the smallest icon that
is big enough and the raster would win. No schema change.
[#149](https://github.com/muava12/pl_mail/issues/149)
