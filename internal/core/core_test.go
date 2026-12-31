package core

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// mac is a pretend Mac in a temporary folder.
type mac struct {
	*Env
	t         *testing.T
	ps        string // canned `ps` output
	mdfind    string
	pkgutil   map[string]string
	calls     []string
	rootOwned map[string]bool
	killed    []int
	quits     bool
	last      *Report
	answers   map[string]string // canned output of other tools
	mu        sync.Mutex
}

func newMac(t *testing.T) *mac {
	quitPatience, settleTime, trashPause = 0, 0, 0
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &mac{t: t, pkgutil: map[string]string{}, rootOwned: map[string]bool{}, quits: true, answers: map[string]string{}}
	m.Env = &Env{Root: root, Home: filepath.Join(root, "Users/sam"), UID: 501, ReadDir: os.ReadDir}
	m.Run = func(name string, args ...string) ([]byte, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		cmd := filepath.Base(name) + " " + strings.Join(args, " ")
		m.calls = append(m.calls, cmd)
		switch filepath.Base(name) {
		case "ps":
			return []byte(m.ps), nil
		case "mdfind":
			return []byte(m.mdfind), nil
		case "pkgutil":
			if out, ok := m.pkgutil[strings.Join(args, " ")]; ok {
				return []byte(out), nil
			}
		}
		if out, ok := m.answers[cmd]; ok {
			return []byte(out), nil
		}
		return nil, errors.New("unavailable")
	}
	m.Detach = func(cmd *exec.Cmd) error {
		m.calls = append(m.calls, "detached "+strings.Join(cmd.Args, " "))
		return nil
	}
	m.Writable = func(p string) bool {
		for r := range m.rootOwned {
			if p == r {
				return false
			}
		}
		return true
	}
	m.Quit = func(pid int) bool {
		if m.quits {
			m.ps = ""
		}
		return true
	}
	m.Kill = func(pid int, _ syscall.Signal) error { m.killed = append(m.killed, pid); m.ps = ""; return nil }
	m.Elevate = func(p RootPlan) (RootResult, error) { return m.ApplyRoot(p) }
	for _, d := range []string{"/Applications", "/Library/LaunchDaemons", "/Library/PrivilegedHelperTools"} {
		os.MkdirAll(m.P(d), 0o755)
	}
	os.MkdirAll(m.Lib("Preferences"), 0o755)
	return m
}

func (m *mac) write(p, content string) string {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
	return p
}

func dict(kv ...string) string {
	s := `<?xml version="1.0"?><plist version="1.0"><dict>`
	for i := 0; i < len(kv); i += 2 {
		s += fmt.Sprintf("<key>%s</key><string>%s</string>", kv[i], kv[i+1])
	}
	return s + "</dict></plist>"
}

func (m *mac) app(name, id string, extra ...string) string {
	p := m.P("/Applications/" + name + ".app")
	m.write(p+"/Contents/Info.plist", dict(append([]string{"CFBundleIdentifier", id, "CFBundleName", name, "CFBundleExecutable", name}, extra...)...))
	m.write(p+"/Contents/MacOS/"+name, "binary")
	return p
}

func (m *mac) scan(name string) map[string]Finding {
	m.t.Helper()
	c := m.Catalog()
	for _, a := range c.Apps {
		if a.Name == name {
			out := map[string]Finding{}
			r, err := m.Scan(context.Background(), c, a, nil)
			if err != nil {
				m.t.Fatal(err)
			}
			m.last = r
			for _, f := range r.Findings {
				out[f.Display] = f
			}
			return out
		}
	}
	m.t.Fatalf("app %s not found", name)
	return nil
}

func (m *mac) remove(name string, force bool) (*Record, error) {
	c := m.Catalog()
	for _, a := range c.Apps {
		if a.Name == name {
			var pick []Finding
			r, err := m.Scan(context.Background(), c, a, nil)
			if err != nil {
				m.t.Fatal(err)
			}
			m.last = r
			for _, f := range r.Findings {
				if f.Selected {
					pick = append(pick, f)
				}
			}
			return m.Remove(Request{Name: a.Name, Profile: r.Profile, Findings: pick, Force: force, Secrets: r.Secrets})
		}
	}
	m.t.Fatalf("app %s not found", name)
	return nil, nil
}

func want(t *testing.T, fs map[string]Finding, path string, c Confidence) {
	t.Helper()
	f, ok := fs[path]
	if !ok {
		t.Errorf("missed %s", path)
	} else if f.Confidence != c {
		t.Errorf("%s: got %s (%s), want %s", path, f.Confidence, f.Reason, c)
	} else if f.Selected != (c != Possible) {
		t.Errorf("%s: wrong preselection", path)
	}
}

func absent(t *testing.T, fs map[string]Finding, path string) {
	t.Helper()
	if f, ok := fs[path]; ok {
		t.Errorf("wrongly matched %s: %s", path, f.Reason)
	}
}

func TestFindsFilesByIdentifier(t *testing.T) {
	m := newMac(t)
	m.app("Sketchbook", "com.acme.sketchbook")
	for _, p := range []string{
		"Preferences/com.acme.sketchbook.plist", "Preferences/ByHost/com.acme.sketchbook.0A1B.plist",
		"Caches/com.acme.sketchbook/x", "Containers/com.acme.sketchbook/Data/x",
		"Saved Application State/com.acme.sketchbook.savedState/x", "HTTPStorages/com.acme.sketchbook.binarycookies",
		"Group Containers/ABCDE12345.com.acme.sketchbook/x", "Group Containers/group.com.acme.sketchbook/x",
		"Application Support/Sketchbook/x", "Caches/com.acme.sketchbook.ShipIt/x",
	} {
		m.write(m.Lib(p), "x")
	}
	fs := m.scan("Sketchbook")
	for _, p := range []string{
		"Preferences/com.acme.sketchbook.plist", "Preferences/ByHost/com.acme.sketchbook.0A1B.plist",
		"Caches/com.acme.sketchbook", "Containers/com.acme.sketchbook", "Saved Application State/com.acme.sketchbook.savedState",
		"HTTPStorages/com.acme.sketchbook.binarycookies", "Group Containers/ABCDE12345.com.acme.sketchbook",
		"Group Containers/group.com.acme.sketchbook", "Caches/com.acme.sketchbook.ShipIt",
	} {
		want(t, fs, "~/Library/"+p, Certain)
	}
	want(t, fs, "~/Library/Application Support/Sketchbook", Likely)
	want(t, fs, "/Applications/Sketchbook.app", Certain)
}

func TestDoesNotTouchSoundalikes(t *testing.T) {
	m := newMac(t)
	m.app("Edit", "com.acme.edit")
	m.app("Edit Pro", "com.acme.edit.pro")
	m.app("Editorial", "com.other.editorial")
	for _, p := range []string{
		"Preferences/com.acme.edit.plist", "Preferences/com.acme.edit.pro.plist", "Preferences/com.acme.edit.pro.helper.plist",
		"Preferences/com.acme.editor.plist", "Application Support/Editorial/x", "Application Support/Edit Pro/x",
		"Preferences/com.apple.edit.plist", "Application Support/Edited Photos/x",
	} {
		m.write(m.Lib(p), "x")
	}
	fs := m.scan("Edit")
	want(t, fs, "~/Library/Preferences/com.acme.edit.plist", Certain)
	if len(fs) != 2 {
		for p, f := range fs {
			t.Logf("  %s: %s", p, f.Reason)
		}
		t.Errorf("want only the app and its preferences, got %d items", len(fs))
	}
}

func TestSharedAndCommonNamesAreNotPreselected(t *testing.T) {
	m := newMac(t)
	m.app("Notes", "com.acme.notes")
	m.write(m.Lib("Application Support/Notes/x"), "x")
	want(t, m.scan("Notes"), "~/Library/Application Support/Notes", Possible)

	// Two apps shipping the same privileged helper.
	bless := `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>%s</string><key>SMPrivilegedExecutables</key><dict><key>com.big.updater</key><string>r</string></dict></dict></plist>`
	m.write(m.P("/Applications/Word.app/Contents/Info.plist"), fmt.Sprintf(bless, "com.big.word"))
	m.write(m.P("/Applications/Sheet.app/Contents/Info.plist"), fmt.Sprintf(bless, "com.big.sheet"))
	m.write(m.P("/Library/PrivilegedHelperTools/com.big.updater"), "x")
	f := m.scan("Word")["/Library/PrivilegedHelperTools/com.big.updater"]
	if f.Confidence != Possible || f.Selected || !strings.Contains(f.Note, "Sheet") {
		t.Errorf("shared helper: %+v", f)
	}
}

func TestVendorFolders(t *testing.T) {
	m := newMac(t)
	m.app("Globe Browser", "com.globe.Browser", "CFBundleDisplayName", "Globe Atlas")
	m.app("Globe Drive", "com.globe.drive")
	m.write(m.Lib("Application Support/Globe/Atlas/x"), "x")
	m.write(m.Lib("Application Support/Globe/Drive/x"), "x")
	fs := m.scan("Globe Browser")
	want(t, fs, "~/Library/Application Support/Globe/Atlas", Likely)
	absent(t, fs, "~/Library/Application Support/Globe/Drive")
	absent(t, fs, "~/Library/Application Support/Globe")
}

func TestBackgroundItemsAndLinks(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	m.write(m.Lib("LaunchAgents/odd-name.plist"), dict("Label", "odd", "Program", app+"/Contents/MacOS/Relay"))
	tool := m.write(m.P("/Library/PrivilegedHelperTools/relayd"), "x")
	m.write(m.P("/Library/LaunchDaemons/com.acme.relay.daemon.plist"), dict("Label", "com.acme.relay.daemon", "Program", tool))
	os.MkdirAll(m.P("/usr/local/bin"), 0o755)
	os.Symlink(app+"/Contents/MacOS/Relay", m.P("/usr/local/bin/relay"))
	os.Symlink("/bin/sh", m.P("/usr/local/bin/other"))
	os.MkdirAll(m.P("/opt/homebrew/Caskroom/relay/1.0"), 0o755)
	os.Symlink(app, m.P("/opt/homebrew/Caskroom/relay/1.0/Relay.app"))
	m.write(m.Lib("Caches/Homebrew/downloads/ab12--Relay.zip"), "x")
	m.write(m.Lib("Caches/Homebrew/downloads/cd34--Other.zip"), "x")
	os.MkdirAll(m.Lib("Caches/Homebrew/Cask"), 0o755)
	os.Symlink("../downloads/ab12--Relay.zip", m.Lib("Caches/Homebrew/Cask/relay--1.0.zip"))
	os.Symlink("../downloads/cd34--Other.zip", m.Lib("Caches/Homebrew/Cask/relay-pro--1.0.zip"))
	fs := m.scan("Relay")
	for _, p := range []string{"~/Library/LaunchAgents/odd-name.plist", "/Library/PrivilegedHelperTools/relayd",
		"/Library/LaunchDaemons/com.acme.relay.daemon.plist", "/usr/local/bin/relay", "/opt/homebrew/Caskroom/relay",
		"~/Library/Caches/Homebrew/downloads/ab12--Relay.zip", "~/Library/Caches/Homebrew/Cask/relay--1.0.zip"} {
		want(t, fs, p, Certain)
	}
	absent(t, fs, "/usr/local/bin/other")
	absent(t, fs, "~/Library/Caches/Homebrew/downloads/cd34--Other.zip")
	absent(t, fs, "~/Library/Caches/Homebrew/Cask/relay-pro--1.0.zip")
}

func TestIPhoneAppsOnAppleSilicon(t *testing.T) {
	m := newMac(t)
	m.write(m.P("/Applications/Pocket Game.app/Wrapper/game.app/Info.plist"), dict("CFBundleIdentifier", "com.acme.pocket", "CFBundleName", "game"))
	uuid := "0F2B1C7E-1111-2222-3333-444455556666"
	m.write(m.Lib("Containers", uuid, ".com.apple.containermanagerd.metadata.plist"), dict("MCMMetadataIdentifier", "com.acme.pocket"))
	m.write(m.Lib("Containers", uuid, "Data/Documents/save.dat"), "x")
	f := m.scan("Pocket Game")["~/Library/Containers/"+uuid]
	if f.Confidence != Certain || !strings.Contains(f.Note, "documents") {
		t.Errorf("got %+v", f)
	}
}

func TestInstallerReceipts(t *testing.T) {
	m := newMac(t)
	app := m.app("Synth", "com.acme.synth")
	m.write(m.P("/Library/Audio/Plug-Ins/VST3/AcmeVerb.vst3/x"), "x")
	m.pkgutil["--file-info "+app] = "volume: /\npath: x\n\npkgid: com.acme.pkg\n"
	m.pkgutil["--pkg-info com.acme.pkg"] = "package-id: com.acme.pkg\nlocation: /\n"
	m.pkgutil["--files com.acme.pkg"] = "Library\nLibrary/Audio\nLibrary/Audio/Plug-Ins/VST3\nLibrary/Audio/Plug-Ins/VST3/AcmeVerb.vst3\nLibrary/Audio/Plug-Ins/VST3/AcmeVerb.vst3/x\n"
	want(t, m.scan("Synth"), "/Library/Audio/Plug-Ins/VST3/AcmeVerb.vst3", Likely)
}

func TestCrashReports(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	m.write(m.Lib("Logs/DiagnosticReports/Relay-2026-01-02-101010.ips"), `{"app_name":"Relay","bundleID":"com.acme.relay"}`+"\n{}")
	m.write(m.Lib("Logs/DiagnosticReports/Relay-2026-01-03-101010.ips"), `{"app_name":"Relay","bundleID":"org.other.relay"}`+"\n{}")
	fs := m.scan("Relay")
	want(t, fs, "~/Library/Logs/DiagnosticReports/Relay-2026-01-02-101010.ips", Certain)
	absent(t, fs, "~/Library/Logs/DiagnosticReports/Relay-2026-01-03-101010.ips")
}

func TestAllowedRefusesDangerousPaths(t *testing.T) {
	m := newMac(t)
	m.write(m.Lib("Preferences/com.apple.finder.plist"), "x")
	m.write(filepath.Join(m.Home, "Documents/thesis.txt"), "x")
	os.MkdirAll(m.Lib("Application Support"), 0o755)
	os.Symlink(filepath.Join(m.Home, "Documents"), m.Lib("Application Support/Acme"))
	m.app("Relay", "com.acme.relay")
	for _, p := range []string{
		"/", m.Root, m.Home, m.Lib(), m.Lib("Preferences"), m.Lib("Application Support"), m.P("/Applications"), m.P("/Library"),
		m.Lib("Preferences/com.apple.finder.plist"), filepath.Join(m.Home, "Documents"), filepath.Join(m.Home, "Documents/thesis.txt"),
		filepath.Join(m.Home, ".ssh"), filepath.Join(m.Home, ".config"), m.Lib("Application Support/Acme/thesis.txt"),
		m.Lib("Preferences") + "/../Preferences/x.plist", m.P("/Applications/Relay.app/Contents"), m.P("/System/Applications/Mail.app"),
		m.Lib("Application Support/com.apple.TCC/TCC.db"), m.Lib("Application Support/Apple"), "Library/x", "",
	} {
		if m.Allowed(p, []string{"com.acme.relay"}) == nil {
			t.Errorf("allowed %q", p)
		}
	}
}

func TestRemovedThingsAreInTheTrash(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	pref := m.write(m.Lib("Preferences/com.acme.relay.plist"), "settings")
	daemon := m.write(m.P("/Library/LaunchDaemons/com.acme.relay.plist"), dict("Label", "com.acme.relay.d", "Program", app+"/x"))
	m.rootOwned[filepath.Dir(daemon)] = true
	m.ps = "42 " + app + "/Contents/MacOS/Relay\n"
	m.write(m.trash()+"/com.acme.relay.plist", "older") // its name is taken

	r, err := m.remove("Relay", false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, it := range r.Items {
		if exists(it.Path) || it.State != Moved || !it.held() || filepath.Dir(it.Trash) != m.trash() {
			t.Errorf("%+v", it)
		}
		got[it.Path] = it.Trash
	}
	if len(got) != 3 || got[app] != m.trash()+"/Relay.app" {
		t.Fatalf("got %v", got)
	}
	if b, _ := os.ReadFile(got[pref]); string(b) != "settings" {
		t.Errorf("wrong content at %s", got[pref])
	}
	if b, _ := os.ReadFile(m.trash() + "/com.acme.relay.plist"); string(b) != "older" {
		t.Error("overwrote what was in the Trash already")
	}
	if !strings.Contains(strings.Join(m.calls, "\n"), "launchctl bootout system/com.acme.relay.d") {
		t.Error("daemon was not unloaded")
	}
	if h := m.History(); len(h) != 1 || h[0].Held() == 0 {
		t.Fatalf("history: %+v", h)
	}
	if !strings.Contains(strings.Join(m.calls, "\n"), "tccutil reset All com.acme.relay") {
		t.Error("permissions stay behind")
	}
}

func TestCancelledPasswordChangesNothing(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	pref := m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	tool := m.write(m.P("/Library/PrivilegedHelperTools/com.acme.relay.helper"), "x")
	m.rootOwned[filepath.Dir(tool)] = true
	m.Elevate = func(RootPlan) (RootResult, error) { return RootResult{}, ErrCancelled }
	_, err := m.remove("Relay", false)
	if !errors.As(err, &ErrUntouched{}) {
		t.Fatalf("got %v", err)
	}
	for _, p := range []string{app, pref, tool} {
		if !exists(p) {
			t.Errorf("%s was moved", p)
		}
	}
	if exists(m.trash()) || strings.Contains(strings.Join(m.calls, "\n"), "tccutil") {
		t.Error("something changed all the same")
	}
	if len(m.History()) != 0 {
		t.Error("left a history entry")
	}
}

func TestHelperCrashIsNoticed(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	tool := m.write(m.P("/Library/PrivilegedHelperTools/com.acme.relay.helper"), "x")
	m.rootOwned[filepath.Dir(tool)] = true
	real := m.Elevate
	m.Elevate = func(p RootPlan) (RootResult, error) { real(p); return RootResult{}, errors.New("lost contact") }
	r, err := m.remove("Relay", false)
	if err == nil || r == nil {
		t.Fatalf("got %v, %v", r, err)
	}
	for _, it := range r.Items {
		if it.Path == tool && !it.held() {
			t.Errorf("lost track of %+v", it)
		}
	}
	// Without any file moved, it counts as nothing having happened.
	m = newMac(t)
	app := m.app("Relay", "com.acme.relay")
	tool = m.write(m.P("/Library/PrivilegedHelperTools/com.acme.relay.helper"), "x")
	m.rootOwned[filepath.Dir(tool)] = true
	m.Elevate = func(p RootPlan) (RootResult, error) { return RootResult{}, errors.New("lost contact") }
	if _, err := m.remove("Relay", false); !errors.As(err, &ErrUntouched{}) || !exists(app) || len(m.History()) != 0 {
		t.Errorf("got %v", err)
	}
}

func TestAppThatWontMoveIsLeftWhole(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	pref := m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	m.rootOwned[app] = true
	m.Elevate = func(p RootPlan) (RootResult, error) {
		return RootResult{Errors: map[int]string{0: "blocked"}}, nil
	}
	if _, err := m.remove("Relay", false); !errors.As(err, &ErrUntouched{}) {
		t.Fatalf("got %v", err)
	}
	if !exists(app) || !exists(pref) {
		t.Error("something was removed")
	}
}

func TestUnsavedWorkIsRespected(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	m.ps, m.quits = "42 "+app+"/Contents/MacOS/Relay\n", false
	if _, err := m.remove("Relay", false); !errors.Is(err, ErrStillRunning) {
		t.Fatalf("got %v", err)
	}
	if !exists(app) || len(m.killed) != 0 {
		t.Fatal("app was disturbed")
	}
	if _, err := m.remove("Relay", true); err != nil || len(m.killed) == 0 || exists(app) {
		t.Errorf("force failed: %v", err)
	}
}

func TestErasingFromTheTrash(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	back := m.write(m.Lib("Caches/com.acme.relay/x"), "x")
	tool := m.write(m.P("/Library/PrivilegedHelperTools/com.acme.relay.helper"), "x")
	m.rootOwned[filepath.Dir(tool)] = true
	mine := m.write(m.trash()+"/thesis.txt", "x")
	r, err := m.remove("Relay", false)
	if err != nil {
		t.Fatal(err)
	}
	// One thing was put back, and another replaced by something of that name.
	swapped := ""
	for _, it := range r.Items {
		switch it.Path {
		case filepath.Dir(back):
			os.Rename(it.Trash, it.Path)
		case tool:
			os.Rename(it.Trash, m.P("/kept"))
			swapped = m.write(it.Trash, "mine")
		}
	}
	if r, err = m.Erase(r.ID); err != nil || r.Held() != 0 {
		t.Fatalf("%v %+v", err, r)
	}
	if !exists(back) || !exists(mine) || !exists(swapped) {
		t.Error("deleted something else")
	}
	left, _ := os.ReadDir(m.trash())
	if len(left) != 2 {
		t.Errorf("left: %v", left)
	}
}

func TestRootHelperRejectsForgedPlans(t *testing.T) {
	m := newMac(t)
	victim := m.write(m.P("/etc/sudoers"), "x")
	res, _ := m.ApplyRoot(RootPlan{Op: "remove", Items: []RootItem{{Path: victim}}})
	if len(res.Errors) != 1 || !exists(victim) {
		t.Error("moved a file it must not")
	}
	bin := m.write(m.trash()+"/a", "x")
	os.Symlink(filepath.Dir(victim), m.trash()+"/link")
	for _, it := range []RootItem{{Trash: victim, File: fileIDOf(victim)}, {Trash: m.trash() + "/../../../etc/sudoers", File: fileIDOf(victim)},
		{Trash: m.trash() + "/link/sudoers", File: fileIDOf(victim)}, {Trash: bin, File: 0}, {Trash: bin, File: 1}, {Trash: m.trash(), File: fileIDOf(m.trash())}} {
		if res, _ := m.ApplyRoot(RootPlan{Op: "erase", Items: []RootItem{it}}); len(res.Errors) != 1 || !exists(victim) || !exists(bin) {
			t.Errorf("accepted %+v", it)
		}
	}
	if _, err := m.ApplyRoot(RootPlan{Op: "purge", Items: []RootItem{{Path: victim}}}); err == nil {
		t.Error("accepted an unknown operation")
	}
	// A Trash that is really a link must not lead the administrator astray.
	os.RemoveAll(m.trash())
	os.Symlink(m.P("/etc"), m.trash())
	tool := m.write(m.P("/Library/PrivilegedHelperTools/com.acme.relay.helper"), "x")
	if res, _ := m.ApplyRoot(RootPlan{Op: "remove", IDs: []string{"com.acme.relay"}, Items: []RootItem{{Path: tool}}}); len(res.Errors) != 1 || !exists(tool) {
		t.Error("followed a link out of the Trash")
	}
}

func TestOrphans(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	other := m.P("/Users/sam/Tools/Gizmo.app")
	m.write(other+"/Contents/Info.plist", dict("CFBundleIdentifier", "org.gizmo.app"))
	m.mdfind = other + "\n"
	gone := m.write(m.Lib("Preferences/com.gone.thing.plist"), "x")
	m.write(m.Lib("Caches/com.gone.thing/x"), "x")
	m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	m.write(m.Lib("Preferences/com.acme.somethingelse.plist"), "x") // same developer
	m.write(m.Lib("Preferences/org.gizmo.app.plist"), "x")          // installed elsewhere
	m.write(m.Lib("Preferences/com.apple.dock.plist"), "x")
	m.write(m.Lib("Preferences/org.cups.PrintingPrefs.plist"), "x") // macOS under other names
	m.write(m.P("/Library/Preferences/org.cups.printers.plist"), "x")
	m.write(m.Lib("WebKit/app.extirpate.Extirpate/x"), "x") // Extirpate itself
	for _, p := range []string{m.P("/Library/Preferences/org.cups.printers.plist"), m.Lib("WebKit/app.extirpate.Extirpate")} {
		if m.Allowed(p, []string{"com.acme.relay"}) == nil {
			t.Error("may remove", p)
		}
	}
	m.write(m.Lib("Application Support/My Research/x"), "x") // no identifier
	m.write(m.Lib("LaunchAgents/net.live.agent.plist"), dict("Label", "a", "Program", app+"/Contents/MacOS/Relay"))
	m.write(m.Lib("LaunchAgents/net.dead.agent.plist"), dict("Label", "b", "Program", "/nope/gone"))
	got := m.Orphans(m.Catalog())
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for _, o := range got {
		for _, f := range o.Findings {
			if f.Selected {
				t.Error("leftovers must not be preselected")
			}
		}
		if o.ID == "com.gone.thing" && len(o.Findings) != 2 {
			t.Errorf("want 2 files in %s", o.ID)
		}
	}
	if !exists(gone) {
		t.Error("scanning changed something")
	}
}

func TestEntitlementsParsing(t *testing.T) {
	xml := `<?xml version="1.0"?><plist version="1.0"><dict><key>com.apple.security.application-groups</key><array><string>group.acme</string></array></dict></plist>`
	be := binary.BigEndian
	blob := be.AppendUint32(nil, magicEntitlements)
	blob = append(be.AppendUint32(blob, uint32(8+len(xml))), xml...)
	sig := be.AppendUint32(nil, magicSuperBlob)
	sig = be.AppendUint32(sig, uint32(20+len(blob)))
	for _, v := range []uint32{1, 5, 20} {
		sig = be.AppendUint32(sig, v)
	}
	var b Binary
	b.parseSuperBlob(append(sig, blob...))
	if len(b.Groups) != 1 || b.Groups[0] != "group.acme" {
		t.Errorf("got %v", b.Groups)
	}
	for i := 0; i < len(sig); i++ { // truncated input must not panic
		new(Binary).parseSuperBlob(append(append([]byte{}, sig...), blob...)[:i])
	}
}
