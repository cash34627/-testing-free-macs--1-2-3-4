//go:build !darwin

package core

import (
	"errors"
	"os"
)

var errMac = errors.New("this needs a Mac")

func dataless(os.FileInfo) bool           { return false }
func systemProtected(string) bool         { return false }
func programOf(int) string                { return "" }
func PoliteQuit(int) error                { return errMac }
func NativeIcon(string) ([]byte, error)   { return nil, errMac }
func TrashItem(string) (string, error)    { return "", errMac }
func Available(string) (int64, error)     { return 0, errMac }
func OriginalPath(string) (string, error) { return "", errMac }
