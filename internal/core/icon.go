package core

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
)

// Icon returns the app's icon as PNG, or nil.
func (e *Env) Icon(a *App) []byte {
	if a.iconFile != "" {
		if png := e.iconFromFile(a.iconFile); png != nil {
			return png
		}
	}
	// Newer apps keep their icon in a format only macOS can draw.
	png, err := e.Run(e.Exe, "__icon", a.Path)
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG")) {
		return nil
	}
	return png
}

func (e *Env) iconFromFile(file string) []byte {
	if data, err := os.ReadFile(file); err == nil {
		if png := pngFromICNS(data); png != nil {
			return png
		}
	}
	tmp, err := os.MkdirTemp("", "icon")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmp)
	out := filepath.Join(tmp, "icon.png")
	if _, err := e.Run("/usr/bin/sips", "-s", "format", "png", "-Z", "256", file, "--out", out); err != nil {
		return nil
	}
	data, _ := os.ReadFile(out)
	return data
}

// pngFromICNS picks the embedded image closest to what the interface needs.
func pngFromICNS(data []byte) []byte {
	if len(data) < 8 || string(data[:4]) != "icns" {
		return nil
	}
	images := map[string][]byte{}
	for rest := data[8:]; len(rest) >= 8; {
		n := int64(binary.BigEndian.Uint32(rest[4:]))
		if n < 8 || n > int64(len(rest)) {
			break
		}
		if body := rest[8:n]; bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n")) {
			images[string(rest[:4])] = body
		}
		rest = rest[n:]
	}
	for _, kind := range []string{"ic13", "ic08", "ic07", "ic14", "ic09", "ic10", "ic12"} {
		if images[kind] != nil {
			return images[kind]
		}
	}
	return nil
}
