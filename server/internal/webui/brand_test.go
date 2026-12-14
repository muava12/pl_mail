package webui

import (
	"strings"
	"testing"
)

// The rendered head must carry the icon links, not only the files that answer
// them: a browser reads the links, and the ones it needs are the tab icon, the
// Home Screen icon and the manifest. The .ico is deliberately absent — see the
// comment in shell.html.tmpl: a raster listed beside the SVG wins in Firefox.
func TestShellHeadLinksTheIcons(t *testing.T) {
	h, err := New(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	page := renderShell(t, h, nil, "")

	for _, want := range []string{
		`<link rel="icon" type="image/svg+xml" href="/favicon.svg" />`,
		`<link rel="apple-touch-icon" href="/apple-touch-icon.png" />`,
		`<link rel="manifest" href="/manifest.webmanifest" />`,
		`<meta name="theme-color" content="#a21caf" />`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("shell head missing %s", want)
		}
	}

	if strings.Contains(page, `href="/favicon.ico"`) {
		t.Error("the .ico must not be linked beside the SVG: a browser prefers the raster")
	}
}
