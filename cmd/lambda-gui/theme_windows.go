//go:build windows

package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

// initialWindowBackground picks the native window/WebView2 backing colour from
// the system theme so the pre-paint frame and any area not yet covered by
// WebView2 during a live resize match the page background instead of flashing
// black on the light theme. The frontend re-syncs it to the resolved theme
// (which may be an explicit user override) as soon as the shell boots.
func initialWindowBackground() application.RGBA {
	if w32.IsCurrentlyDarkMode() {
		return application.NewRGB(14, 15, 18)
	}
	return application.NewRGB(244, 245, 247)
}
