package core

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"howett.net/plist"
)

// An app that is removed while in the Dock leaves a question mark behind.
// takeFromDock removes its icon.
func (e *Env) takeFromDock(app string) {
	dock, apps := e.readDock()
	for i, tile := range apps {
		if tilePath(tile) != app {
			continue
		}
		dock["persistent-apps"] = append(append([]any{}, apps[:i]...), apps[i+1:]...)
		e.writeDock(dock)
		return
	}
}

func (e *Env) readDock() (map[string]any, []any) {
	out, err := e.Run("/usr/bin/defaults", "export", "com.apple.dock", "-")
	if err != nil {
		return nil, nil
	}
	var dock map[string]any
	if _, err := plist.Unmarshal(out, &dock); err != nil {
		return nil, nil
	}
	apps, ok := dock["persistent-apps"].([]any)
	if !ok {
		return nil, nil
	}
	return dock, apps
}

func (e *Env) writeDock(dock map[string]any) bool {
	data, err := plist.Marshal(dock, plist.XMLFormat)
	if err != nil {
		return false
	}
	tmp, err := os.MkdirTemp("", "dock")
	if err != nil {
		return false
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "dock.plist")
	if os.WriteFile(file, data, 0o600) != nil {
		return false
	}
	if _, err := e.Run("/usr/bin/defaults", "import", "com.apple.dock", file); err != nil {
		return false
	}
	e.Run("/usr/bin/killall", "Dock")
	return true
}

func tilePath(tile any) string {
	t, _ := tile.(map[string]any)
	data, _ := t["tile-data"].(map[string]any)
	file, _ := data["file-data"].(map[string]any)
	s, _ := file["_CFURLString"].(string)
	if u, err := url.Parse(s); err == nil && u.Scheme == "file" {
		s = u.Path
	}
	return strings.TrimSuffix(s, "/")
}
