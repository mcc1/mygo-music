// Package wholeframes has MyGo draw each frame whole on a PC with NVIDIA's
// overlay, by setting MYGO_PARTIAL.
//
// The overlay may take the app for a game and turn on RTX Dynamic Vibrance in
// it, which its own menu then can't turn off, as the app is no game it
// supports. The driver applies the filter to the whole back buffer each time
// a frame shows. MyGo draws only what changed and keeps the rest of the last
// frame, so what it kept took the filter again and again, until the dark
// background was bright pink. Drawn whole, a frame takes it once.
//
// The app's windows draw through the compositor, which the overlay leaves
// alone (openSettings). This is for when it doesn't.
//
// MyGo reads the variable as its renderer's package initializes, before
// main. This package has to initialize before that one: it imports only
// syscall, which makes it ready before the packages the renderer imports.
package wholeframes

import "syscall"

func init() { set(overlayInstalled()) }

// set has MyGo draw whole frames when overlay is true, unless the variable
// is set already.
func set(overlay bool) {
	if _, found := syscall.Getenv("MYGO_PARTIAL"); overlay && !found {
		syscall.Setenv("MYGO_PARTIAL", "0")
	}
}

// overlayInstalled reports whether NVIDIA's overlay is there: the library it
// loads into apps that draw with Direct3D.
func overlayInstalled() bool {
	root, found := syscall.Getenv("SystemRoot")
	if !found {
		return false
	}
	path, err := syscall.UTF16PtrFromString(root + `\System32\nvspcap64.dll`)
	if err != nil {
		return false
	}
	_, err = syscall.GetFileAttributes(path)
	return err == nil
}
