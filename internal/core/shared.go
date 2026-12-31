package core

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// shared is work that gives the same answer for every app, done once per
// scan or, when all apps are scanned, once for all of them.
type shared struct {
	env *Env

	mu   sync.Mutex
	dirs map[string]listing

	deepOnce sync.Once
	deep     []deepEntry
	deepSeen int
	deepCut  bool
	blocked  []string // folders macOS would not open during the deep walk

	pkgsOnce sync.Once
	pkgs     []string
	keysOnce sync.Once
	keys     []Secret
}

type listing struct {
	entries []os.DirEntry
	err     error
}

func (e *Env) newShared() *shared { return &shared{env: e, dirs: map[string]listing{}} }

func (h *shared) list(dir string) ([]os.DirEntry, error) {
	h.mu.Lock()
	l, ok := h.dirs[dir]
	h.mu.Unlock()
	if !ok {
		l.entries, l.err = h.env.ReadDir(dir)
		h.mu.Lock()
		h.dirs[dir] = l
		h.mu.Unlock()
	}
	return l.entries, l.err
}

// deepEntry is something named like an identifier, in a place apps write to.
type deepEntry struct {
	path, root, top string // top is the first folder inside root
	ident           string
	depth           int
	dir             bool
}

const (
	deepLimit = 4_000_000
	deepTime  = 3 * time.Minute
)

// walk collects, at any depth, everything whose name could carry an app's
// full identifier. Which app it belongs to is decided later.
func (h *shared) walk(ctx context.Context) []deepEntry {
	h.deepOnce.Do(func() {
		end := time.Now().Add(deepTime)
		for _, root := range h.env.deepRoots() {
			filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if h.deepSeen++; h.deepSeen > deepLimit || (h.deepSeen%1024 == 0 && time.Now().After(end)) {
					h.deepCut = true
				}
				if h.deepCut || ctx.Err() != nil {
					return fs.SkipAll
				}
				if err != nil {
					if errors.Is(err, syscall.EPERM) {
						h.blocked = append(h.blocked, p)
					}
					if d != nil && d.IsDir() {
						return fs.SkipDir
					}
					return nil
				}
				if p == root {
					return nil
				}
				rel, low := strings.TrimPrefix(p, root+"/"), strings.ToLower(d.Name())
				depth := strings.Count(rel, "/")
				if d.IsDir() && (depth > 7 || strings.HasPrefix(low, "com.apple.") || low == "node_modules" || low == ".git" ||
					isApp(p) || low == "extirpate") {
					return fs.SkipDir
				}
				if ident := identity(low); strings.Count(ident, ".") >= 2 {
					top, _, _ := strings.Cut(rel, "/")
					h.deep = append(h.deep, deepEntry{path: p, root: root, top: top, ident: ident, depth: depth, dir: d.IsDir()})
				}
				return nil
			})
		}
	})
	return h.deep
}

// packages lists the receipts of every installer that ever ran.
func (h *shared) packages() []string {
	h.pkgsOnce.Do(func() {
		if out, err := h.env.Run("/usr/sbin/pkgutil", "--pkgs"); err == nil {
			h.pkgs = strings.Fields(string(out))
		}
	})
	return h.pkgs
}

// passwords lists the labels of what is in the keychain, never the values.
// macOS allows that without asking.
func (h *shared) passwords() []Secret {
	h.keysOnce.Do(func() {
		dump, err := h.env.Run("/usr/bin/security", "dump-keychain")
		if err != nil {
			return
		}
		seen := map[Secret]bool{}
		for _, entry := range strings.Split(string(dump), "keychain: ") {
			if !strings.Contains(entry, `class: "genp"`) {
				continue
			}
			var sec Secret
			for _, line := range strings.Split(entry, "\n") {
				if m := keychainField.FindStringSubmatch(line); m != nil {
					if m[1] == "svce" {
						sec.Service = m[2]
					} else {
						sec.Account = m[2]
					}
				}
			}
			if sec.Service != "" && !seen[sec] {
				seen[sec] = true
				h.keys = append(h.keys, sec)
			}
		}
	})
	return h.keys
}
