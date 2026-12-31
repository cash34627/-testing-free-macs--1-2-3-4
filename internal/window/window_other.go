//go:build !darwin

package window

import "errors"

func Run(Options) error { return errors.New("no native window on this system") }

// Quit ends the app.
func Quit() {}
