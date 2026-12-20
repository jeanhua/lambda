//go:build !windows

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// initialWindowBackground is a conservative dark default on non-Windows
// platforms; the frontend syncs the real theme background as soon as the shell
// boots.
func initialWindowBackground() application.RGBA {
	return application.NewRGB(14, 15, 18)
}
