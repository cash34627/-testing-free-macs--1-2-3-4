package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func (m *mac) refuse(dirs ...string) {
	m.ReadDir = func(d string) ([]os.DirEntry, error) {
		for _, r := range dirs {
			if d == r {
				return nil, &os.PathError{Op: "open", Path: d, Err: syscall.EPERM}
			}
		}
		return os.ReadDir(d)
	}
}

func TestAccessIsNotJudgedByOneFile(t *testing.T) {
	m := newMac(t)
	tcc, safari := m.Lib("Application Support/com.apple.TCC"), m.Lib("Safari")
	if m.Access() != "unknown" || !m.FullDiskAccess() {
		t.Error("nothing to go by must not count as a refusal")
	}
	os.MkdirAll(safari, 0o755)
	if m.Access() != "on" {
		t.Error("macOS 27 has no privacy database in the home folder")
	}
	os.MkdirAll(tcc, 0o755)
	m.refuse(tcc)
	if m.Access() != "on" {
		t.Error("one closed folder outweighed proof of access")
	}
	m.refuse(tcc, safari)
	if m.Access() != "off" {
		t.Error("missed a real refusal")
	}
}

func TestScanSaysWhatItCouldNotSee(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	os.MkdirAll(m.Lib("Containers"), 0o755)
	m.refuse(m.Lib("Containers"))
	m.scan("Relay")
	if len(m.last.Hidden) != 1 || m.last.Hidden[0] != "~/Library/Containers" {
		t.Errorf("hidden: %v", m.last.Hidden)
	}
}

// relay builds an app and starts its uninstall request.
func (m *mac) relay() Request {
	m.app("Relay", "com.acme.relay")
	m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	m.write(m.Lib("Caches/com.acme.relay/x"), "x")
	c := m.Catalog()
	r, err := m.Scan(context.Background(), c, c.Installed("com.acme.relay"), nil)
	if err != nil {
		m.t.Fatal(err)
	}
	req := Request{Name: "Relay", Profile: r.Profile}
	for _, f := range r.Findings {
		if f.Selected {
			req.Findings = append(req.Findings, f)
		} else {
			req.Skipped = append(req.Skipped, f.Path)
		}
	}
	return req
}

func TestUninstallKeepsGoingUntilClean(t *testing.T) {
	m := newMac(t)
	declined := m.write(filepath.Join(m.Home, ".relay/x"), "x")
	req := m.relay()
	// Something recreates a file and drops new ones, twice.
	old, n := m.Run, 0
	m.Run = func(name string, args ...string) ([]byte, error) {
		if filepath.Base(name) == "killall" && n < 2 {
			n++
			m.write(m.Lib("Preferences/com.acme.relay.plist"), "back")
			m.write(m.Lib("Logs/com.acme.relay."+itoa(n)+"/x"), "late")
		}
		return old(name, args...)
	}
	var parts []float64
	r, rep, err := m.Uninstall(context.Background(), req, func(p Progress) { parts = append(parts, p.Part) })
	if err != nil {
		t.Fatal(err)
	}
	if exists(m.Lib("Preferences/com.acme.relay.plist")) || exists(m.Lib("Logs/com.acme.relay.1")) || exists(m.Lib("Logs/com.acme.relay.2")) {
		t.Error("stopped before it was clean")
	}
	if len(rep.Findings) != 1 || rep.Findings[0].Path != filepath.Dir(declined) || !rep.Findings[0].Left {
		t.Errorf("left: %+v", rep.Findings)
	}
	if gone, all := r.Gone(); gone != all || all < 6 {
		t.Errorf("%d of %d gone", gone, all)
	}
	for i := 1; i < len(parts); i++ {
		if parts[i] < parts[i-1] {
			t.Fatalf("progress ran backwards: %v", parts)
		}
	}
	for i := range r.Items {
		if !r.Items[i].held() {
			t.Errorf("not in the Trash: %+v", r.Items[i])
		}
	}
}

func TestAdministratorsLibraryIsCleaned(t *testing.T) {
	m := newMac(t)
	tool := m.write(m.P("/Library/PrivilegedHelperTools/com.acme.relay.helper"), "x")
	m.rootOwned[filepath.Dir(tool)] = true
	root := m.P("/private/var/root/Library")
	pref := m.write(root+"/Preferences/com.acme.relay.plist", "x")
	m.rootOwned[filepath.Dir(pref)] = true
	m.refuse(root, filepath.Dir(pref))
	other := m.write(root+"/Preferences/com.acme.relayer.plist", "x")
	elevate, prompts := m.Elevate, 0
	m.Elevate = func(p RootPlan) (RootResult, error) {
		m.ReadDir = os.ReadDir
		prompts++
		return elevate(p)
	}
	r, _, err := m.Uninstall(context.Background(), m.relay(), nil)
	if err != nil || exists(pref) {
		t.Fatalf("missed the hidden file, %v", err)
	}
	if prompts != 1 || !exists(other) || exists(tool) {
		t.Errorf("%d prompts", prompts)
	}
	for i := range r.Items {
		if !r.Items[i].held() {
			t.Errorf("not in the Trash: %+v", r.Items[i])
		}
	}
}

func TestStubbornFilesGetASecondTry(t *testing.T) {
	m := newMac(t)
	p := m.write(m.Lib("Caches/com.acme.relay/x"), "x")
	dir := filepath.Dir(p)
	r := &Record{Name: "Relay", Profile: &Profile{Name: "Relay", IDs: []string{"com.acme.relay"}}, Items: []Item{m.item(Finding{Path: dir})}}
	// The Trash is out of order until the administrator steps in.
	m.write(m.trash(), "not a folder")
	elevate := m.Elevate
	m.Elevate = func(p RootPlan) (RootResult, error) { os.Remove(m.trash()); return elevate(p) }
	m.moveRest(r, nil)
	if it := r.Items[0]; exists(dir) || !it.Root || !it.held() {
		t.Errorf("left behind: %+v", it)
	}
	// And when even that fails, Finder is asked.
	m.write(p, "x")
	r.Items = []Item{m.item(Finding{Path: dir})}
	m.Elevate = func(p RootPlan) (RootResult, error) { return RootResult{Errors: map[int]string{0: "no"}}, nil }
	os.Rename(m.trash(), m.trash()+"-")
	m.write(m.trash(), "not a folder")
	old := m.Run
	m.Run = func(name string, args ...string) ([]byte, error) {
		if filepath.Base(name) == "osascript" {
			os.Remove(m.trash())
			os.Rename(m.trash()+"-", m.trash())
			return nil, os.Rename(args[2], m.trash()+"/by finder")
		}
		return old(name, args...)
	}
	m.moveRest(r, nil)
	if it := r.Items[0]; exists(dir) || !it.held() || filepath.Base(it.Trash) != "by finder" {
		t.Errorf("left behind: %+v", it)
	}
}

func TestReadOnlyFoldersCanBeDeleted(t *testing.T) {
	m := newMac(t)
	dir := filepath.Join(m.Home, "go/pkg/mod")
	m.write(dir+"/a/b", "x")
	os.Chmod(dir+"/a", 0o555)
	os.Chmod(dir, 0o555)
	r, err := m.Remove(Request{Name: "x", Files: true, Findings: []Finding{{Path: dir, Category: CatOther}}})
	if err != nil || !r.Items[0].held() {
		t.Fatal(err, r)
	}
	if r, err = m.Erase(r.ID); err != nil || exists(m.trash()+"/mod") || exists(dir) {
		t.Errorf("%v %+v", err, r)
	}
}

func TestThingsInTheTrashAreDeletedForGood(t *testing.T) {
	m := newMac(t)
	old := m.write(m.trash()+"/old/x", "x")
	r, err := m.Remove(Request{Name: "Trash", Files: true, Findings: []Finding{{Path: filepath.Dir(old), Category: CatOther}}})
	if err != nil || r.Items[0].State != Purged || exists(filepath.Dir(old)) {
		t.Errorf("%v %+v", err, r)
	}
}

func TestRemovableProtectsWhatMatters(t *testing.T) {
	m := newMac(t)
	h := func(p string) string { return filepath.Join(m.Home, p) }
	for _, p := range []string{m.Home, h("Documents"), h("Library"), m.Lib("Preferences"), m.Lib("Keychains/login.keychain-db"), m.Lib("Preferences/x.plist"),
		m.Lib("Mobile Documents/com~apple~CloudDocs/a"), m.Lib("CloudStorage/Dropbox/a"), h(".ssh/id_ed25519"), h(".zshrc"), h("Pictures/Photos Library.photoslibrary"),
		h("Pictures/Photos Library.photoslibrary/originals"), m.Lib("Caches/com.apple.Safari"), m.Lib("Containers/com.apple.Notes/Data"), m.Lib("Mail/V10"), m.Lib("Messages/chat.db"),
		m.Lib("Application Support/AddressBook"), m.Lib("Application Support/MobileSync/Backup"), m.Lib("Application Support/MobileSync/Backup/x/Manifest.db"), m.supportDir(), m.userVault() + "/x",
		h("Applications/Relay.app"), m.P("/Applications/Relay.app"), m.P("/Applications/Relay.app/Contents"), m.P("/Users/other/Documents/x"), m.P("/System/Library/x"), m.P("/usr/bin/x"),
		m.P("/private/var/db/x"), m.P("/Library/Keychains/x"), m.P("/Library"), m.P("/opt/homebrew/bin"), h("Documents/../Library"), "relative", m.Lib("Application Support/Relay"), m.Lib("Containers/com.acme.relay"), h(".docker"), h(".vscode/extensions"), h(".npm"), m.P("/Library/Application Support/Acme"), m.Lib("Caches/CloudKit")} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if m.Removable(p) == nil {
			t.Errorf("would delete %s", strings.TrimPrefix(p, m.Root))
		}
	}
	for _, p := range []string{h("Documents/old.zip"), h("Downloads/a.dmg"), h(".Trash/a"), h("Movies/clip.mov"), m.Lib("Caches/com.acme.relay"), h("go/pkg/mod"), h(".cache/pip"), m.Lib("Developer/Xcode/DerivedData/a"),
		m.Lib("Application Support/MobileSync/Backup/abc"), h("projects"), h(".npm/_cacache"), m.P("/Users/Shared/games")} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := m.Removable(p); err != nil {
			t.Errorf("refused %s: %v", strings.TrimPrefix(p, m.Root), err)
		}
	}
	os.Symlink(m.Lib("Keychains"), h("Documents/link"))
	if m.Removable(h("Documents/link/login.keychain-db")) == nil {
		t.Error("followed a link")
	}
}

func TestDiskMapAddsUp(t *testing.T) {
	m := newMac(t)
	mb := strings.Repeat("x", 1<<20)
	big := func(p string, n int) string { return m.write(p, strings.Repeat(mb, n)) }
	app := m.app("Relay", "com.acme.relay")
	big(app+"/Contents/big", 3)
	clip := big(filepath.Join(m.Home, "Movies/clip.mov"), 101)
	big(filepath.Join(m.Home, "Documents/work/a"), 2)
	big(m.Lib("Caches/com.acme.relay/x"), 2)
	os.Link(filepath.Join(m.Home, "Documents/work/a"), filepath.Join(m.Home, "Documents/work/b"))
	inst := big(filepath.Join(m.Home, "Downloads/Thing.dmg"), 1)
	old := big(filepath.Join(m.Home, "Downloads/notes.txt"), 1)
	long := time.Now().AddDate(0, -6, 0)
	os.Chtimes(old, long, long)
	big(m.P("/System/Library/x"), 5)

	d, err := m.Measure(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want, got := DiskUsage(m.Root)-DiskUsage(m.P("/System")), d.Root.Size; got > want || want-got > 64<<10 {
		t.Errorf("measured %d of %d", got, want)
	}
	sh := d.Shares(Volume{Total: 1 << 40, Free: 1<<40 - d.Root.Size, System: 0})
	for k, min := range map[string]int64{KindApps: 3, KindMedia: 101, KindDocuments: 2, KindClutter: 2, KindDownloads: 2} {
		if sh[k] < min<<20 || sh[k] > min<<20+1<<20 {
			t.Errorf("%s is %d MB, want %d", k, sh[k]>>20, min)
		}
	}
	var sum int64
	for _, n := range sh {
		sum += n
	}
	if sum != d.Root.Size {
		t.Errorf("parts make %d of %d", sum, d.Root.Size)
	}
	f, err := d.Look(filepath.Join(m.Home, "Movies"))
	if err != nil || len(f.Entries) != 1 || f.Entries[0].Path != clip || f.Entries[0].Why != "" {
		t.Errorf("%+v %v", f, err)
	}
	if f, _ = d.Look(m.Home); f.Entries[0].Why == "" {
		t.Error("offered a standard folder")
	}
	got := map[string]string{}
	for _, g := range m.Cleanup(d) {
		for _, it := range g.Items {
			if it.Selected {
				t.Error("preselected", it.Path)
			}
			got[it.Path] = g.ID
		}
	}
	if got[clip] != "large" || got[inst] != "installers" || got[old] != "downloads" || got[m.Lib("Caches/com.acme.relay")] != "caches" {
		t.Errorf("groups: %v", got)
	}
	before := d.Root.Size
	d.Forget(clip)
	if d.Root.Size != before-101<<20 && before-d.Root.Size-101<<20 > 8192 {
		t.Errorf("shrank by %d", before-d.Root.Size)
	}
	if f, _ := d.Look(filepath.Join(m.Home, "Movies")); len(f.Entries) != 0 {
		t.Error("still on the map")
	}
}

func TestAppsOutsideApplications(t *testing.T) {
	m := newMac(t)
	main := m.app("Relay", "com.acme.relay")
	stray := filepath.Join(m.Home, "Downloads/Portable.app")
	m.write(stray+"/Contents/Info.plist", dict("CFBundleIdentifier", "org.port.able", "CFBundleName", "Portable"))
	copyOf := filepath.Join(m.Home, "Downloads/Relay.app")
	m.write(copyOf+"/Contents/Info.plist", dict("CFBundleIdentifier", "com.acme.relay", "CFBundleName", "Relay"))
	m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	m.mdfind = main + "\n" + stray + "\n" + copyOf + "\n"
	c := m.Catalog()
	if len(c.Apps) != 3 || c.Installed("com.acme.relay").Path != main {
		t.Fatalf("%d apps", len(c.Apps))
	}
	r, err := m.Scan(context.Background(), c, c.Installed("com.acme.relay"), nil)
	if err != nil {
		t.Fatal(err)
	}
	fs := map[string]Finding{}
	for _, f := range r.Findings {
		fs[f.Display] = f
	}
	want(t, fs, "~/Library/Preferences/com.acme.relay.plist", Certain)
	want(t, fs, "~/Downloads/Relay.app", Possible)
	if _, err := m.remove("Portable", false); err != nil || exists(stray) {
		t.Errorf("portable app stayed: %v", err)
	}
}

func TestOwnFolderNamedAfterTheApp(t *testing.T) {
	m := newMac(t)
	m.app("Marginalia", "com.inkwell.marginalia")
	os.MkdirAll(m.Lib("Safari"), 0o755)
	m.write(filepath.Join(m.Home, "Documents/Marginalia/essay"), "x")
	m.write(filepath.Join(m.Home, "Documents/Marginalia notes/essay"), "x")
	fs := m.scan("Marginalia")
	want(t, fs, "~/Documents/Marginalia", Possible)
	absent(t, fs, "~/Documents/Marginalia notes")
	other := &Profile{Name: "Other", IDs: []string{"a.b.c"}, Aliases: []string{"Other"}}
	if m.permitted(filepath.Join(m.Home, "Documents/Marginalia"), other, false) == nil {
		t.Error("another app may not take it")
	}
}

func TestNoSurprisePasswordPrompt(t *testing.T) {
	m := newMac(t)
	req := m.relay()
	tools := m.P("/Library/PrivilegedHelperTools")
	m.rootOwned[tools] = true
	late, old := "", m.Run
	m.Run = func(name string, args ...string) ([]byte, error) {
		if filepath.Base(name) == "killall" && late == "" {
			late = m.write(tools+"/com.acme.relay.late", "x")
		}
		return old(name, args...)
	}
	m.Elevate = func(p RootPlan) (RootResult, error) {
		t.Error("asked for a password nobody expected")
		return m.ApplyRoot(p)
	}
	_, rep, err := m.Uninstall(context.Background(), req, nil)
	if err != nil || !exists(late) || len(rep.Findings) != 1 || rep.Findings[0].Path != late {
		t.Errorf("should be listed instead: %+v %v", rep, err)
	}
}
