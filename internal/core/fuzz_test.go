package core

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// snapshot records every file and folder outside Extirpate's own.
func (m *mac) snapshot() map[string]string {
	out := map[string]string{}
	filepath.WalkDir(m.Root, func(p string, d fs.DirEntry, err error) error {
		if strings.HasPrefix(d.Name(), AppName) {
			return fs.SkipDir
		}
		v := d.Type().String()
		if d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			v += string(b)
		}
		out[p] = v
		return nil
	})
	return out
}

// Whatever mix of files an app leaves, everything chosen must really be gone,
// nothing else may change, and every byte must be in the Trash.
func TestRandomMacs(t *testing.T) {
	for seed := range uint64(150) {
		m := newMac(t)
		t.Cleanup(func() {
			filepath.WalkDir(m.Root, func(p string, d fs.DirEntry, _ error) error {
				if d.IsDir() {
					os.Chmod(p, 0o755)
				}
				return nil
			})
		})
		r := rand.New(rand.NewPCG(seed, 1))
		m.app("Relay", "com.acme.relay")
		m.app("Gizmo", "org.gizmo.app")
		m.rootOwned[m.P("/Library/LaunchDaemons")] = true
		m.rootOwned[m.P("/Library/PrivilegedHelperTools")] = true
		m.rootOwned[m.P("/private/var/root/Library/Preferences")] = true
		var dirs []string
		for _, l := range m.locations() {
			dirs = append(dirs, l.dir)
		}
		dirs = append(dirs, m.Home, filepath.Join(m.Home, "Documents"), filepath.Join(m.Home, "Downloads"), m.P("/private/var/root/Library/Preferences"))
		names := []string{"com.acme.relay", "com.acme.relay.plist", "com.acme.relay.helper", "Relay", "relay", ".relay", "ABCDE12345.com.acme.relay", "group.com.acme.relay", "Relay Helper", "Relay.dmg",
			"org.gizmo.app", "org.gizmo.app.plist", "Gizmo", "com.acme.relayer", "Relayed", "thesis.txt", "com.apple.relay", "Acme", "acme.txt", "Reläy – Kopie", "relay'; rm -rf $HOME", "a\nb"}
		for range 40 {
			p := filepath.Join(dirs[r.IntN(len(dirs))], names[r.IntN(len(names))])
			if exists(p) {
				continue
			}
			switch r.IntN(4) {
			case 0:
				m.write(p, fmt.Sprint(r.Uint64()))
			case 1:
				m.write(filepath.Join(p, "sub", "x"), fmt.Sprint(r.Uint64()))
				if r.IntN(3) == 0 {
					os.Chmod(filepath.Join(p, "sub"), 0o500)
				}
			case 2:
				os.MkdirAll(filepath.Dir(p), 0o755)
				os.Symlink(filepath.Join(m.Home, "Documents"), p)
			case 3:
				m.write(filepath.Join(p, "com.acme.relay", "x"), fmt.Sprint(r.Uint64()))
			}
		}
		before := m.snapshot()
		c := m.Catalog()
		rep, err := m.Scan(context.Background(), c, c.Installed("com.acme.relay"), nil)
		if err != nil {
			t.Fatal(err)
		}
		req := Request{Name: "Relay", Profile: rep.Profile}
		for _, f := range rep.Findings {
			if f.Category == CatApp || (f.Selected && r.IntN(5) > 0) || r.IntN(2) == 0 {
				req.Findings = append(req.Findings, f)
			} else {
				req.Skipped = append(req.Skipped, f.Path)
			}
		}
		rec, left, err := m.Uninstall(context.Background(), req, nil)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if gone, all := rec.Gone(); gone != all {
			t.Fatalf("seed %d: %d of %d gone: %+v", seed, gone, all, rec.Items)
		}
		for _, f := range left.Findings {
			if f.Confidence == Certain && !f.Left {
				t.Errorf("seed %d: left %s", seed, f.Display)
			}
		}
		for _, p := range req.Skipped {
			if !exists(p) {
				t.Errorf("seed %d: took %s although it was declined", seed, p)
			}
		}
		after := m.snapshot()
		for i := range rec.Items {
			it := &rec.Items[i]
			if !it.held() {
				t.Fatalf("seed %d: not in the Trash: %+v", seed, it)
			}
			for p, v := range before {
				if (p == it.Path || inside(p, it.Path)) && after[it.Trash+strings.TrimPrefix(p, it.Path)] != v {
					t.Errorf("seed %d: %s changed on its way to the Trash", seed, p)
				}
			}
		}
		for p := range before {
			covered := false
			for _, it := range rec.Items {
				covered = covered || p == it.Path || inside(p, it.Path)
			}
			if _, still := after[p]; still == covered {
				t.Errorf("seed %d: %s gone=%v, on the list=%v", seed, p, !still, covered)
			}
		}
		for p := range after {
			if _, had := before[p]; !had && p != m.trash() && !inside(p, m.trash()) && !inside(m.supportDir(), p) {
				t.Errorf("seed %d: created %s", seed, p)
			}
		}
		if r.IntN(2) == 0 {
			if rec, err = m.Erase(rec.ID); err != nil || rec.Held() != 0 {
				t.Fatalf("seed %d: %v", seed, err)
			}
			if left, _ := os.ReadDir(m.trash()); len(left) != 0 {
				t.Errorf("seed %d: still in the Trash: %v", seed, left)
			}
		}
	}
}

// No spelling of a protected place may slip through either rule.
func TestProtectedPlacesUnderAnySpelling(t *testing.T) {
	m := newMac(t)
	protected := []string{"", "Library", "Library/Keychains", "Library/Preferences", "Library/Mobile Documents/x", "Library/Application Support", "Documents", "Desktop", "Pictures/Photos Library.photoslibrary",
		".ssh", ".ssh/id_rsa", ".zshrc", "Library/Mail", "Library/Messages/chat.db", "Library/Application Support/com.apple.TCC", "Library/Containers/com.apple.Notes"}
	system := []string{"/", "/System", "/System/Library/CoreServices/Finder.app", "/usr/bin/env", "/bin", "/private/etc/hosts", "/Library", "/Library/Apple", "/Users", "/Applications", "/private/var/db/dslocal"}
	r := rand.New(rand.NewPCG(7, 7))
	twist := func(p string) string {
		switch r.IntN(7) {
		case 0:
			return p + "/"
		case 1:
			return strings.Replace(p, "/", "//", 1)
		case 2:
			return p + "/../" + filepath.Base(p)
		case 3:
			return filepath.Dir(p) + "/./" + filepath.Base(p)
		case 4:
			return strings.Replace(p, "Library", "LIBRARY", 1)
		case 5:
			return strings.Replace(p, "Documents", "documents", 1)
		}
		return p
	}
	var all []string
	for _, p := range protected {
		all = append(all, filepath.Join(m.Home, p))
	}
	for _, p := range system {
		all = append(all, m.P(p))
	}
	for _, p := range all {
		os.MkdirAll(p, 0o755)
	}
	ids := []string{"com.acme.relay", "ssh", "library", "a.b"}
	for range 20000 {
		p := twist(all[r.IntN(len(all))])
		os.MkdirAll(filepath.Dir(p), 0o755)
		if m.Removable(p) == nil {
			t.Fatalf("storage would delete %q", strings.TrimPrefix(p, m.Root))
		}
		if m.permitted(p, &Profile{Name: "library", IDs: ids, Aliases: []string{"library", "documents"}}, false) == nil {
			t.Fatalf("an app would take %q", strings.TrimPrefix(p, m.Root))
		}
	}
}
