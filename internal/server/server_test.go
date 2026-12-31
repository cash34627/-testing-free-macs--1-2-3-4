package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extirpate/internal/core"
)

func TestRequestsAreGuarded(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	e := core.NewEnv()
	e.Root, e.Home = root, filepath.Join(root, "Users/sam")
	e.Run = func(string, ...string) ([]byte, error) { return nil, errors.New("unavailable") }
	info := filepath.Join(root, "Applications/Relay.app/Contents/Info.plist")
	os.MkdirAll(filepath.Dir(info), 0o755)
	os.WriteFile(info, []byte(`<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.acme.relay</string></dict></plist>`), 0o644)
	victim := filepath.Join(root, "Applications/Other.app")
	os.MkdirAll(victim, 0o755)

	s := New(e)
	addr, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	base, token, _ := strings.Cut(addr, "/#")
	call := func(method, path, tok, host, body string) int {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("X-Token", tok)
		if host != "" {
			req.Host = host
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	app := filepath.Join(root, "Applications/Relay.app")
	for _, c := range []struct {
		name                          string
		method, path, tok, host, body string
		want                          int
	}{
		{"no token", "GET", "/api/apps", "", "", "", 403},
		{"wrong token", "GET", "/api/apps", strings.Repeat("0", 64), "", "", 403},
		{"rebound host", "GET", "/api/apps", token, "evil.example", "", 403},
		{"icon without token", "GET", "/api/icon?path=x", "", "", "", 403},
		{"good", "GET", "/api/apps", token, "", "", 200},
		{"scan", "POST", "/api/scan", token, "", `{"path":"` + app + `"}`, 200},
		{"path that was never offered", "POST", "/api/remove", token, "", `{"key":"app:` + app + `","paths":["` + victim + `"]}`, 409},
		{"a scan that never ran", "POST", "/api/remove", token, "", `{"key":"app:/x","paths":["` + victim + `"]}`, 409},
		{"search for an installed app", "POST", "/api/search", token, "", `{"query":"Relay"}`, 409},
		{"uninstall without token", "POST", "/api/self/uninstall", "", "", "", 403},
		{"reveal unknown", "POST", "/api/reveal", token, "", `{"path":"/etc/passwd"}`, 409},
		{"erase with a path", "POST", "/api/erase", token, "", `{"id":"../../x"}`, 409},
		{"erase without token", "POST", "/api/erase", "", "", `{"id":"x"}`, 403},
		{"undo is no more", "POST", "/api/undo", token, "", `{"id":"x"}`, 405},
	} {
		if got := call(c.method, c.path, c.tok, c.host, c.body); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
	if _, err := os.Stat(victim); err != nil {
		t.Error("removed something that was never offered")
	}
}
