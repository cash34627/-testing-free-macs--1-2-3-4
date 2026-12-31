// Package window shows a web address in a native macOS window made of the
// system's own materials.
package window

// Options connects the window to the rest of the app.
type Options struct {
	Title string
	// Address builds the page's address for the look the window ended up
	// with: "glass" on macOS 26 and newer, "vibrant" before that.
	Address func(look string) string
	// Busy is consulted before quitting.
	Busy func() bool
	// Open receives an app dropped onto the Dock icon.
	Open func(path string)
}
