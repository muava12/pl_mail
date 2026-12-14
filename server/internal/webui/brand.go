// The product's tab icon, install icons and web manifest, embedded rather than
// read from the webroot.
//
// Why embedded: these are the files a browser asks for before, or without, the
// page — /favicon.ico on the first visit, the manifest when someone installs the
// app, an apple-touch-icon when they add it to a Home Screen. The webroot holds
// what `npm run build` wrote, and a static file dropped there is one deploy step
// more to forget. The embed is checked at build time, so a missing file fails the
// compile instead of the tab.
//
// The files are the PHP app's own (public/icons/*, public/manifest.webmanifest),
// copied byte for byte, with two differences and one addition:
//
//   - favicon.ico does not exist in the reference. Its _partials/_favicon.html.twig
//     records what that costs: the browser asks for it anyway, no route matches,
//     and Symfony logs a 404 at error level for a request nobody made. Here it is
//     a real icon, drawn from favicon.svg at 16, 32 and 48, so the implicit
//     request is answered with an image.
//   - The manifest's start_url is "/" (the port's inbox route) and it has no
//     protocol_handlers: the reference starts at /mail/inbox and handles mailto:
//     with /compose/new, and the port has neither route.
//   - Its background_color is the port's own --bg (#f7f5ef, web/src/styles.css)
//     instead of the reference's #faf7f2. A splash screen in a colour the app
//     never paints is a flash nobody asked for. theme_color stays #a21caf, the
//     mark's own colour, which is also app.html.twig:191's fallback.
//
// See brand/README.md for where each file came from and how favicon.ico is
// rebuilt.

package webui

import (
	"bytes"
	"embed"
	"net/http"
	"time"
)

//go:embed brand/favicon.ico brand/favicon.svg brand/apple-touch-icon.png brand/icon-192.png brand/icon-512.png brand/icon-maskable-512.png brand/manifest.webmanifest
var brandFS embed.FS

// brandFile is one embedded file, the path it answers on, and the type it is
// served as.
//
// The type is written out, never sniffed. Go's mime table has no entry for
// .webmanifest on every host, and a manifest served as octet-stream is not a
// manifest. The type this change exists to end is worse: every one of these
// paths used to fall through to the shell's catch-all and answer 200 text/html,
// so a browser that asked for an icon was handed a page.
type brandFile struct {
	path  string
	ctype string
	data  []byte
}

var brandFiles = []brandFile{
	// The implicit request every browser makes, and the reference's one 404.
	{path: "/favicon.ico", ctype: "image/vnd.microsoft.icon", data: mustBrand("favicon.ico")},
	// The tab icon, linked from shell.html.tmpl. SVG rather than the raster: it is
	// sharp at 16px and at any pixel ratio, and Firefox prefers the smallest icon
	// that is big enough, so a PNG candidate here would win and look worse.
	{path: "/favicon.svg", ctype: "image/svg+xml", data: mustBrand("favicon.svg")},
	// Linked, and probed by iOS at this path when someone adds the app to a Home
	// Screen: iOS ignores the manifest's icons and wants this one.
	{path: "/apple-touch-icon.png", ctype: "image/png", data: mustBrand("apple-touch-icon.png")},
	// The manifest's own three, at the paths it names.
	{path: "/icons/icon-192.png", ctype: "image/png", data: mustBrand("icon-192.png")},
	{path: "/icons/icon-512.png", ctype: "image/png", data: mustBrand("icon-512.png")},
	{path: "/icons/icon-maskable-512.png", ctype: "image/png", data: mustBrand("icon-maskable-512.png")},
	// The install manifest, linked from shell.html.tmpl. application/manifest+json
	// is the type the Web App Manifest spec names.
	{path: "/manifest.webmanifest", ctype: "application/manifest+json", data: mustBrand("manifest.webmanifest")},
}

// mustBrand reads one embedded file. It panics rather than returning an error:
// the file list above is checked by the compiler, so a read that fails is a
// build that shipped an empty file, which is worth failing at startup.
func mustBrand(name string) []byte {
	data, err := brandFS.ReadFile("brand/" + name)
	if err != nil {
		panic("webui: embedded brand file " + name + ": " + err.Error())
	}
	if len(data) == 0 {
		panic("webui: embedded brand file " + name + " is empty")
	}
	return data
}

// RegisterBrand puts the icons and the manifest on the server's mux, ahead of the
// shell's catch-all: an exact path wins over "/", so a browser that asks for an
// icon gets the icon.
//
// A day of cache: the paths are fixed and what they hold changes with a deploy,
// not with a request. No ETag and no Last-Modified, because an embedded file has
// no modification time that means anything here.
func (h *Handler) RegisterBrand(mux *http.ServeMux) {
	for _, f := range brandFiles {
		ctype, data := f.ctype, f.data
		mux.HandleFunc("GET "+f.path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ctype)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		})
	}
}
