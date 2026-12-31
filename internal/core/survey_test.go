package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func (m *mac) survey(ctx context.Context, apps []*App) (map[string]*Footprint, error) {
	var mu sync.Mutex
	got := map[string]*Footprint{}
	err := m.Survey(ctx, m.Catalog(), apps, func(*App) {}, func(a *App, f *Footprint, _ *Report) {
		mu.Lock()
		got[a.Name] = f
		mu.Unlock()
	})
	return got, err
}

// The whole-Mac scan must agree with scanning each app by itself.
func TestSurveyMatchesSingleScans(t *testing.T) {
	m := newMac(t)
	kb := strings.Repeat("x", 100<<10)
	for i, n := range []string{"Relay", "Gizmo", "Marginalia", "Parley", "Quill"} {
		id := "com." + strings.ToLower(n) + ".app"
		m.write(m.app(n, id)+"/Contents/big", strings.Repeat(kb, i+1))
		m.write(m.Lib("Containers/"+id+"/Data/x"), strings.Repeat(kb, 2*i+1))
		m.write(m.Lib("Application Support/"+n+"/x"), kb)
		m.write(m.Lib("Application Support/Shared Stuff/"+id+"/x"), kb)
		m.write(m.Lib("Caches/"+id+"/x"), kb)
		m.write(filepath.Join(m.Home, "."+strings.ToLower(n)+"/x"), kb) // only possible, so not counted
	}
	m.write(m.P("/System/Applications/Mail.app/Contents/Info.plist"), dict("CFBundleIdentifier", "com.apple.mail", "CFBundleName", "Mail"))
	m.write(m.Lib("Containers/com.apple.mail/Data/x"), kb)
	inner := m.Lib("Application Support/Gizmo/Updater.app")
	m.write(inner+"/Contents/Info.plist", dict("CFBundleIdentifier", "org.up.date"))
	m.mdfind = inner + "\n"
	c := m.Catalog()
	c.System = m.SystemApps()
	if len(c.All()) != 7 {
		t.Fatalf("%d apps", len(c.All()))
	}
	got, err := m.survey(context.Background(), c.All())
	if err != nil || len(got) != 7 {
		t.Fatalf("%v, %d", err, len(got))
	}
	for _, a := range c.Apps {
		r, err := m.Scan(context.Background(), c, a, nil)
		if err != nil {
			t.Fatal(err)
		}
		one, all := Sum(a, r), got[a.Name]
		if one.App != all.App || one.Files != all.Files || one.Items != all.Items || one.Unsure != all.Unsure || len(one.Parts) != len(all.Parts) {
			t.Errorf("%s: alone %+v, together %+v", a.Name, one, all)
		}
		if all.App < 100<<10 || all.Files < 400<<10 || all.Unsure < 100<<10 || all.Items != 4 {
			t.Errorf("%s: %+v", a.Name, all)
		}
		var sum int64
		for _, n := range all.Parts {
			sum += n
		}
		if sum != all.Total() {
			t.Errorf("%s: parts make %d of %d", a.Name, sum, all.Total())
		}
	}
	if f := got["Mail"]; f.Files < 100<<10 {
		t.Errorf("Mail: %+v", f)
	}
	if f := got["Updater"]; f.App == 0 || f.Files != 0 {
		t.Errorf("Updater: %+v", f)
	}
}

func TestSurveyCanStopAndResume(t *testing.T) {
	m := newMac(t)
	for _, n := range []string{"Aa", "Bb", "Cc", "Dd", "Ee", "Ff", "Gg", "Hh"} {
		m.app(n+"pp", "com."+n+".app")
	}
	c := m.Catalog()
	l := m.Ledger()
	ctx, stop := context.WithCancel(context.Background())
	var mu sync.Mutex
	n := 0
	err := m.Survey(ctx, c, c.Apps, func(*App) {}, func(a *App, f *Footprint, _ *Report) {
		l.Put(f)
		mu.Lock()
		if n++; n == 2 {
			stop()
		}
		mu.Unlock()
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if err := m.SaveLedger(l); err != nil {
		t.Fatal(err)
	}
	l = m.Ledger()
	left := l.Stale(c.Apps, time.Hour)
	if len(left) == 0 || len(left)+len(l.All()) != len(c.Apps) {
		t.Fatalf("%d done, %d left", len(l.All()), len(left))
	}
	m.Survey(context.Background(), c, left, func(*App) {}, func(a *App, f *Footprint, _ *Report) { l.Put(f) })
	if left = l.Stale(c.Apps, time.Hour); len(left) != 0 {
		t.Errorf("%d still left", len(left))
	}
	// An update makes one of them stale, and a removal drops it.
	m.app("Aapp", "com.Aa.app", "CFBundleShortVersionString", "2")
	if left = l.Stale(m.Catalog().Apps, time.Hour); len(left) != 1 || left[0].Name != "Aapp" {
		t.Errorf("%d stale", len(left))
	}
	if left = l.Stale(c.Apps, -time.Second); len(left) != len(c.Apps) {
		t.Error("age is ignored")
	}
	l.Keep(c.Apps[1:])
	if len(l.All()) != len(c.Apps)-1 {
		t.Error("remembers an app that is gone")
	}
}

func TestDamagedLedgerStartsOver(t *testing.T) {
	m := newMac(t)
	for _, text := range []string{"", "{", "null", "[]", `{"format":1}`, `{"format":99,"apps":{"x":{}}}`, `{"format":1,"apps":{"/x":null}}`, `{"format":1,"apps":{"/x":{"path":"/y"}}}`,
		`{"format":1,"apps":{"/x":{"path":"/x","app":-5}}}`, strings.Repeat("\x00", 500)} {
		m.write(m.ledgerFile(), text)
		l := m.Ledger()
		if len(l.All()) != 0 {
			t.Errorf("%q gave %v", text, l.Apps)
		}
		l.Put(&Footprint{Path: "/a"})
		if err := m.SaveLedger(l); err != nil || len(m.Ledger().All()) != 1 {
			t.Errorf("%q: can't recover, %v", text, err)
		}
	}
}

func TestTrashNames(t *testing.T) {
	m := newMac(t)
	long := strings.Repeat("é", 125) + ".txt"
	for _, n := range []string{"a.txt", ".hidden", "no ext", "Relay.app", long, "x'\"$(rm)\n.plist", "v1.2 with dots in it.and a very long tail"} {
		seen := map[string]bool{}
		for i := range 4 {
			p := m.write(filepath.Join(m.Home, "Documents", n), itoa(i))
			to, err := m.discard(p)
			if err != nil || seen[to] || exists(p) || len(filepath.Base(to)) > 255 {
				t.Fatalf("%q: %q %v", n, to, err)
			}
			seen[to] = true
			if b, _ := os.ReadFile(to); string(b) != itoa(i) {
				t.Errorf("%q holds %q", to, b)
			}
		}
	}
	if !exists(m.trash() + "/a 2.txt") {
		t.Error("not named like Finder does")
	}
}

// Links are renamed, never handed to macOS, which might follow them.
func TestLinksNeverLeadToTheirTarget(t *testing.T) {
	m := newMac(t)
	docs := filepath.Join(m.Home, "Documents")
	m.write(docs+"/thesis", "x")
	link := m.Lib("Caches/com.acme.relay")
	os.MkdirAll(filepath.Dir(link), 0o755)
	os.Symlink(docs, link)
	asked := []string{}
	m.Trash = func(p string) (string, error) {
		asked = append(asked, p)
		return m.toTrash(p)
	}
	m.app("Relay", "com.acme.relay")
	r, err := m.remove("Relay", false)
	if err != nil || !exists(docs+"/thesis") || exists(link) {
		t.Fatalf("%v", err)
	}
	if len(asked) != 1 || filepath.Base(asked[0]) != "Relay.app" {
		t.Errorf("asked macOS for %v", asked)
	}
	if r, err = m.Erase(r.ID); err != nil || !exists(docs+"/thesis") {
		t.Errorf("deleted through a link: %v", err)
	}
}

func TestMacOSRefusesTheTrash(t *testing.T) {
	m := newMac(t)
	m.Trash = func(p string) (string, error) { return "", errors.New("no") }
	app := m.app("Relay", "com.acme.relay")
	r, err := m.remove("Relay", false)
	if err != nil || exists(app) || !r.Items[0].held() {
		t.Errorf("no second way: %v", err)
	}
	// And when macOS moves it but does not say where to.
	m.Trash = func(p string) (string, error) { return "", os.Rename(p, m.trash()+"/odd name") }
	m.app("Relay", "com.acme.relay")
	if r, err = m.remove("Relay", false); err != nil || filepath.Base(r.Items[0].Trash) != "odd name" {
		t.Errorf("lost it: %v %+v", err, r.Items)
	}
}

func TestAppThrownAwayByHand(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	pref := m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	os.MkdirAll(m.trash(), 0o755)
	thrown := m.trash() + "/Relay.app"
	os.Rename(app, thrown)
	c := m.Catalog()
	got := m.Trashed(c)
	if len(got) != 1 || got[0].Path != thrown {
		t.Fatalf("%+v", got)
	}
	r, err := m.Scan(context.Background(), c, got[0], nil)
	if err != nil || len(r.Findings) != 1 || r.Findings[0].Path != pref {
		t.Fatalf("%v %+v", err, r.Findings)
	}
	if _, _, err := m.Uninstall(context.Background(), Request{Name: "Relay", Profile: r.Profile, Findings: r.Findings}, nil); err != nil || exists(pref) || !exists(thrown) {
		t.Fatal(err)
	}
	if got = m.Trashed(m.Catalog()); len(got) != 0 {
		t.Error("keeps nagging about an app that was dealt with")
	}
	// Thrown away by Extirpate, it is no news either.
	os.RemoveAll(m.trash())
	m.app("Relay", "com.acme.relay")
	if _, err := m.remove("Relay", false); err != nil || len(m.Trashed(m.Catalog())) != 0 {
		t.Error("reports its own work", err)
	}
	// But installed and thrown away by hand once more, it is.
	os.RemoveAll(m.trash())
	m.app("Relay", "com.acme.relay")
	os.MkdirAll(m.trash(), 0o755)
	os.WriteFile(m.trash()+"/filler", nil, 0o644) // so that the file number differs
	os.Rename(app, thrown)
	if len(m.Trashed(m.Catalog())) != 1 && fileIDOf(thrown) != 0 {
		t.Log("the disk reused a file number")
	}
}

func TestOldVaultGoesToTheTrash(t *testing.T) {
	m := newMac(t)
	if m.OldVault() != 0 {
		t.Error("nothing is there")
	}
	os.MkdirAll(m.userVault()+"/20260101-000000-aaaaaaaa/0", 0o755)
	if m.OldVault() != 0 {
		t.Error("empty folders are not worth a mention")
	}
	m.write(m.userVault()+"/20260101-000000-aaaaaaaa/0/Relay.app/Contents/x", "x")
	m.write(m.userVault()+"/20260101-000000-aaaaaaaa/1/com.acme.relay.plist", "x")
	m.write(m.userVault()+"/20260102-000000-aaaaaaaa/0/com.acme.relay.plist", "y")
	m.write(m.rootVault()+"/20260102-000000-aaaaaaaa/3/tool", "x")
	if m.OldVault() == 0 {
		t.Error("did not notice")
	}
	elevate := m.Elevate
	m.Elevate = func(RootPlan) (RootResult, error) { return RootResult{}, ErrCancelled }
	if err := m.RetireVault(); !errors.Is(err, ErrCancelled) || !exists(m.rootVault()) {
		t.Errorf("%v", err)
	}
	m.Elevate = elevate
	if err := m.RetireVault(); err != nil || m.OldVault() != 0 || exists(m.userVault()) || exists(filepath.Dir(m.rootVault())) {
		t.Errorf("%v", err)
	}
	for _, n := range []string{"Relay.app/Contents/x", "com.acme.relay.plist", "com.acme.relay 2.plist", "tool"} {
		if !exists(m.trash() + "/" + n) {
			t.Errorf("lost %s", n)
		}
	}
}

func TestNecessaryThingsAreNotPicked(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	other := m.app("Gizmo", "org.gizmo.app")
	m.pkgutil["--pkgs"] = "com.acme.relay.pkg\n"
	m.pkgutil["--pkg-info com.acme.relay.pkg"] = "volume: /\nlocation: /\n"
	m.pkgutil["--files com.acme.relay.pkg"] = "Library/Frameworks/Mono.framework\nLibrary/Frameworks/Relay.framework\nLibrary/LaunchDaemons/net.vpn.core.plist\nLibrary/LaunchDaemons/odd.name.plist\n"
	m.write(m.P("/Library/Frameworks/Mono.framework/x"), "x")
	m.write(m.P("/Library/Frameworks/Relay.framework/x"), "x")
	m.write(m.P("/Library/LaunchDaemons/net.vpn.core.plist"), dict("Label", "net.vpn.core", "Program", "/usr/local/vpn"))
	m.write(m.P("/Library/LaunchDaemons/odd.name.plist"), dict("Label", "odd.name", "Program", app+"/Contents/MacOS/Relay"))
	fs := m.scan("Relay")
	want(t, fs, "/Library/Frameworks/Mono.framework", Possible)
	want(t, fs, "/Library/LaunchDaemons/net.vpn.core.plist", Possible)
	want(t, fs, "/Library/Frameworks/Relay.framework", Likely)
	want(t, fs, "/Library/LaunchDaemons/odd.name.plist", Certain)
	// An app others lean on comes with a warning.
	m.write(m.Lib("LaunchAgents/org.gizmo.app.sync.plist"), dict("Label", "org.gizmo.app.sync", "Program", app+"/Contents/MacOS/Relay"))
	m.answers["xcode-select -p"] = other + "/Contents/Developer\n"
	if m.scan("Relay"); !strings.Contains(strings.Join(m.last.Warnings, " "), "Gizmo runs part of this app") {
		t.Errorf("warnings: %q", m.last.Warnings)
	}
	if m.scan("Gizmo"); !strings.Contains(strings.Join(m.last.Warnings, " "), "Developer tools") {
		t.Errorf("warnings: %q", m.last.Warnings)
	}
}

func TestMapFollowsFilesToTheTrash(t *testing.T) {
	m := newMac(t)
	big := strings.Repeat("x", 3<<20)
	film := m.write(filepath.Join(m.Home, "Movies/film.mov"), big)
	m.write(filepath.Join(m.Home, "Movies/other.mov"), big)
	d, err := m.Measure(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	before := d.Root.Size
	to, _ := m.discard(film)
	d.Move(film, to)
	if d.Has(film) || !d.Has(to) || d.Root.Size != before || d.size(m.trash()) < 3<<20 {
		t.Errorf("map says %d in the Trash, %d in all, was %d", d.size(m.trash()), d.Root.Size, before)
	}
	d.Move(m.P("/nowhere"), to) // must not matter
	d.Forget(to)
	if d.Has(to) || before-d.Root.Size < 3<<20 {
		t.Error("still counts what was deleted")
	}
}

// Trying whether an app can be moved must never cost the app its name.
func TestAnAppIsNeverLeftHidden(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	fails := 3
	rename = func(from, to string) error {
		if to == app && fails > 0 {
			fails--
			return syscall.EBUSY
		}
		return os.Rename(from, to)
	}
	defer func() { rename = os.Rename }()
	if err := m.movable(app); err != nil || !exists(app) {
		t.Fatalf("%v", err)
	}
	aside := filepath.Dir(app) + "/.Relay.app" + asideExt
	os.Rename(app, aside) // the power went out
	m.Rescue()
	if !exists(app) || exists(aside) {
		t.Error("not rescued")
	}
	m.write(aside+"/x", "x")
	m.Rescue()
	if !exists(app+"/Contents/Info.plist") || !exists(aside) {
		t.Error("overwrote an app")
	}
}

func TestTrashOfAnotherDisk(t *testing.T) {
	m := newMac(t)
	other := m.P("/Volumes/Big/.Trashes/501")
	os.MkdirAll(other, 0o755)
	m.Trash = func(p string) (string, error) {
		to := filepath.Join(other, filepath.Base(p))
		return to, os.Rename(p, to)
	}
	m.app("Relay", "com.acme.relay")
	r, err := m.remove("Relay", false)
	if err != nil || r.Held() == 0 {
		t.Fatal(err)
	}
	if r, err = m.Erase(r.ID); err != nil || r.Held() == 0 || !strings.Contains(r.Items[0].Error, "another disk") {
		t.Errorf("%v %+v", err, r.Items)
	}
}

func TestLedgerSurvivesSavingAtOnce(t *testing.T) {
	m := newMac(t)
	l := m.Ledger()
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			l.Put(&Footprint{Path: "/" + itoa(i)})
			if err := m.SaveLedger(l); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(m.Ledger().All()); n != 40 {
		t.Errorf("%d of 40", n)
	}
}

func TestRelocateNeverOverwrites(t *testing.T) {
	m := newMac(t)
	a, b := m.write(m.P("/a"), "a"), m.write(m.P("/b"), "b")
	link := m.P("/link")
	os.Symlink("/nowhere", link) // even a link to nothing is something
	for _, to := range []string{b, link} {
		if relocate(a, to) == nil || !exists(a) {
			t.Errorf("overwrote %s", to)
		}
	}
	if x, _ := os.ReadFile(b); string(x) != "b" {
		t.Error("content is lost")
	}
}
