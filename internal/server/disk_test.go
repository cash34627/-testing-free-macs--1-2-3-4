package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"extirpate/internal/core"
)

func TestStorageOnlyRemovesWhatItOffered(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	e := core.NewEnv()
	e.Root, e.Home = root, filepath.Join(root, "Users/sam")
	slow := false
	e.Run = func(string, ...string) ([]byte, error) {
		if slow {
			time.Sleep(60 * time.Millisecond)
		}
		return nil, errors.New("unavailable")
	}
	big := func(p string) string {
		p = filepath.Join(e.Home, p)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, make([]byte, 2<<20), 0o644)
		return p
	}
	film, key, dl := big("Movies/film.mov"), big("Library/Keychains/login.keychain-db"), big("Downloads/Thing.dmg")
	s := New(e)
	s.patience = 10 * time.Millisecond
	addr, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	base, token, _ := strings.Cut(addr, "/#")
	call := func(method, path string, in any) (map[string]any, string) {
		b, _ := json.Marshal(in)
		req, _ := http.NewRequest(method, base+"/api/"+path, strings.NewReader(string(b)))
		req.Header.Set("X-Token", token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		out := map[string]any{}
		json.Unmarshal(raw, &out)
		return out, string(raw)
	}
	type m = map[string]any
	if out, _ := call("POST", "disk/pick", m{"path": film}); out["failed"] != true {
		t.Error("offered a file before measuring")
	}
	slow = true
	if out, raw := call("POST", "disk/measure", m{}); out["shares"] == nil || !strings.HasPrefix(raw, " ") {
		t.Errorf("no sign of life during slow work: %.80q", raw)
	}
	if out, raw := call("POST", "search", m{"query": "x"}); out["failed"] != true {
		t.Errorf("lost an error: %q", raw)
	}
	slow = false
	call("GET", "disk/cleanup", nil)
	for name, in := range map[string]m{
		"protected":           {"path": key},
		"not on the map":      {"path": filepath.Join(e.Home, "nope")},
		"roundabout spelling": {"path": e.Home + "/Movies/../Library/Keychains/login.keychain-db"},
	} {
		if out, _ := call("POST", "disk/pick", in); out["failed"] != true {
			t.Errorf("offered: %s", name)
		}
	}
	if out, _ := call("POST", "remove", m{"key": "clean:installers", "paths": []string{film, key}}); out["failed"] != true {
		t.Error("took files from outside the group")
	}
	if out, _ := call("POST", "remove", m{"key": "file:" + film, "paths": []string{film}}); out["failed"] != true {
		t.Error("removed something nobody picked")
	}
	call("POST", "disk/pick", m{"path": film})
	out, raw := call("POST", "remove", m{"key": "file:" + film, "paths": []string{film, key}})
	if out["gone"] != 1.0 || out["held"] == 0.0 {
		t.Errorf("%s", raw)
	}
	if _, err := os.Stat(e.Home + "/.Trash/film.mov"); err != nil {
		t.Error("not in the Trash")
	}
	look, raw := call("POST", "disk/look", m{"path": e.Home + "/.Trash"})
	if es, _ := look["entries"].([]any); len(es) != 1 {
		t.Errorf("the map did not follow it: %s", raw)
	}
	if out, _ := call("POST", "erase", m{"id": out["id"]}); out["held"] != 0.0 {
		t.Error("still in the Trash")
	}
	for p, want := range map[string]bool{film: false, key: true, dl: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s: %v", p, err)
		}
	}
	if out, _ := call("POST", "more", m{"id": out["id"], "paths": []string{key}}); out["failed"] != true {
		t.Error("removed more without an offer")
	}
}
