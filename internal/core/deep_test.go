package core

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func asar(pkg string) string {
	index := `{"files":{"package.json":{"size":` + itoa(len(pkg)) + `,"offset":"0"},"lib":{"files":{}}}}`
	le := binary.LittleEndian
	pad := (4 - len(index)%4) % 4
	b := le.AppendUint32(nil, 4)
	b = le.AppendUint32(b, uint32(8+len(index)+pad))
	b = le.AppendUint32(b, uint32(4+len(index)+pad))
	b = le.AppendUint32(b, uint32(len(index)))
	return string(b) + index + strings.Repeat("\x00", pad) + pkg
}

func TestElectronAppsNameTheirOwnFolders(t *testing.T) {
	m := newMac(t)
	app := m.app("Parley Desktop", "com.acme.parley")
	m.write(app+"/Contents/Resources/app.asar", asar(`{"name":"parley-client","productName":"Parleyer"}`))
	m.write(app+"/Contents/Resources/app-update.yml", "provider: generic\nupdaterCacheDirName: pclient-updater\n")
	m.write(m.Lib("Application Support/Parleyer/x"), "x")
	m.write(m.Lib("Application Support/parley-client/x"), "x")
	m.write(m.Lib("Caches/pclient-updater/x"), "x")
	fs := m.scan("Parley Desktop")
	want(t, fs, "~/Library/Application Support/Parleyer", Likely)
	want(t, fs, "~/Library/Application Support/parley-client", Likely)
	want(t, fs, "~/Library/Caches/pclient-updater", Certain)
}

func TestFoldersNamedInTheCode(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	m.app("Gizmo", "org.gizmo.app")
	// The first path straddles the reader's chunk border.
	body := strings.Repeat("\x00", 4<<20+490) + "/Library/Application Support/RelayEngine/db\x00" +
		"~/Library/Caches/Unrelated Thing/\x00Library/Application Support/Gizmo\x00Library/Logs/%@/x\x00"
	os.WriteFile(m.write(app+"/Contents/MacOS/Relay", ""), []byte(body), 0o755)
	os.Chmod(app+"/Contents/MacOS/Relay", 0o755)
	for _, p := range []string{"Application Support/RelayEngine/x", "Caches/Unrelated Thing/x", "Application Support/Gizmo/x"} {
		m.write(m.Lib(p), "x")
	}
	fs := m.scan("Relay")
	want(t, fs, "~/Library/Application Support/RelayEngine", Likely)
	want(t, fs, "~/Library/Caches/Unrelated Thing", Possible)
	absent(t, fs, "~/Library/Application Support/Gizmo")
}

func TestVersionedFolders(t *testing.T) {
	m := newMac(t)
	m.app("Fresco", "com.acme.fresco")
	m.app("Fresco 2", "com.acme.fresco2")
	m.write(m.Lib("Application Support/Fresco 1.8/x"), "x")
	m.write(m.Lib("Application Support/Fresco 2/x"), "x")
	fs := m.scan("Fresco")
	want(t, fs, "~/Library/Application Support/Fresco 1.8", Likely)
	absent(t, fs, "~/Library/Application Support/Fresco 2")
}

func TestDeepSearch(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	m.app("Launcher", "org.other.launcher")
	m.write(m.Lib("Application Support/Plugins Hub/data/com.acme.relay/x"), "x")
	m.write(m.Lib("Application Support/Launcher/shortcuts/com.acme.relay.json"), "x")
	m.write(m.Lib("Application Support/com.apple.thing/com.acme.relay/x"), "x")
	fs := m.scan("Relay")
	want(t, fs, "~/Library/Application Support/Plugins Hub/data/com.acme.relay", Likely)
	absent(t, fs, "~/Library/Application Support/Launcher/shortcuts/com.acme.relay.json")
	absent(t, fs, "~/Library/Application Support/com.apple.thing/com.acme.relay")
}

func TestLearnsFromWhatItFinds(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	helper := m.Lib("Application Support/Relay/Agent.app")
	m.write(helper+"/Contents/Info.plist", dict("CFBundleIdentifier", "com.acme.background-agent"))
	m.write(m.Lib("Application Support/Relay/Tool.app/Contents/Info.plist"), dict("CFBundleIdentifier", "org.stranger.tool"))
	m.write(m.Lib("Caches/com.acme.background-agent/x"), "x")
	m.write(m.Lib("Caches/org.stranger.tool/x"), "x")
	m.write(m.Lib("LaunchAgents/zz.plist"), dict("Label", "zz", "Program", m.Lib("Application Support/Relay/run")))
	fs := m.scan("Relay")
	want(t, fs, "~/Library/Caches/com.acme.background-agent", Certain)
	absent(t, fs, "~/Library/Caches/org.stranger.tool")
}

func TestPluginsPointersAndReceipts(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	m.write(m.P("/Library/Audio/Plug-Ins/VST3/Shimmer.vst3/Contents/Info.plist"), dict("CFBundleIdentifier", "com.acme.relay.vst3"))
	m.write(m.Lib("Application Support/Google/Chrome/NativeMessagingHosts/x.y.json"), `{"path":"`+strings.ReplaceAll(app, "/", `\/`)+`\/Contents\/MacOS\/host"}`)
	m.write(m.Lib("Application Support/Google/Chrome/NativeMessagingHosts/other.json"), `{"path":"/Applications/Other.app/x"}`)
	m.write(m.P("/private/etc/paths.d/zz"), app+"/Contents/bin\n")
	m.write(m.P("/usr/local/bin/relayctl"), "#!/bin/sh\nexec '"+app+"/Contents/MacOS/Relay' \"$@\"\n")
	m.write(m.P("/usr/local/bin/mine"), "#!/bin/sh\necho hi\n")
	m.write(m.P("/private/var/db/receipts/com.acme.relay.pkg.bom"), "x")
	m.pkgutil["--pkgs"] = "com.acme.relay.pkg\ncom.apple.pkg.x\norg.other.pkg\n"
	m.pkgutil["--files com.acme.relay.pkg"] = "Applications\nLibrary/Fonts/Relay Serif.otf\n"
	m.write(m.P("/Library/Fonts/Relay Serif.otf"), "x")
	fs := m.scan("Relay")
	for _, p := range []string{"/Library/Audio/Plug-Ins/VST3/Shimmer.vst3", "~/Library/Application Support/Google/Chrome/NativeMessagingHosts/x.y.json",
		"/private/etc/paths.d/zz", "/usr/local/bin/relayctl", "/private/var/db/receipts/com.acme.relay.pkg.bom"} {
		want(t, fs, p, Certain)
	}
	absent(t, fs, "~/Library/Application Support/Google/Chrome/NativeMessagingHosts/other.json")
	absent(t, fs, "/usr/local/bin/mine")
	want(t, fs, "/Library/Fonts/Relay Serif.otf", Possible)
}

func TestOpenFilesAreEvidence(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	m.app("Gizmo", "org.gizmo.app")
	m.ps = "42 " + app + "/Contents/MacOS/Relay\n"
	m.write(m.Lib("Application Support/Odd Name/store.db"), "x")
	m.write(m.Lib("Application Support/Readonly/a"), "x")
	m.write(m.Lib("Application Support/Gizmo/b"), "x")
	m.answers["lsof -nPw -F fan -p 42"] = "p42\nf5\nau\nn" + m.Lib("Application Support/Odd Name/store.db") +
		"\nf6\nar\nn" + m.Lib("Application Support/Readonly/a") + "\nf7\naw\nn" + m.Lib("Application Support/Gizmo/b") + "\n"
	fs := m.scan("Relay")
	want(t, fs, "~/Library/Application Support/Odd Name", Likely)
	absent(t, fs, "~/Library/Application Support/Readonly")
	absent(t, fs, "~/Library/Application Support/Gizmo")
}

func TestPersonalFilesAreReportedNotOffered(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	m.write(m.Lib("CloudStorage/Relay-sam/thesis.txt"), "x")
	m.write(filepath.Join(m.Home, ".zshrc"), "alias r='"+app+"/Contents/MacOS/Relay'\n")
	fs := m.scan("Relay")
	if len(m.last.Kept) != 2 {
		t.Errorf("kept: %+v", m.last.Kept)
	}
	absent(t, fs, "~/Library/CloudStorage/Relay-sam")
	absent(t, fs, "~/.zshrc")
}

func TestKeychainLabels(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	entry := func(class, svce, acct string) string {
		return "keychain: \"/x\"\nclass: \"" + class + "\"\nattributes:\n    \"acct\"<blob>=\"" + acct + "\"\n    \"svce\"<blob>=\"" + svce + "\"\n"
	}
	m.answers["security dump-keychain"] = entry("genp", "Relay Safe Storage", "Relay") + entry("genp", "com.acme.relay.token", "sam") +
		entry("genp", "Gizmo Safe Storage", "x") + entry("genp", "com.apple.relay", "x") + entry("inet", "com.acme.relay", "x")
	m.answers["security delete-generic-password -s Relay Safe Storage -a Relay"] = ""
	m.scan("Relay")
	if len(m.last.Secrets) != 2 {
		t.Fatalf("secrets: %+v", m.last.Secrets)
	}
	r, err := m.remove("Relay", false)
	if err != nil || r.Passwords != 1 {
		t.Errorf("deleted %d, %v", r.Passwords, err)
	}
}

func TestRecheckAfterRemoval(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	m.app("Gizmo", "org.gizmo.app")
	pref := m.write(m.Lib("Preferences/com.acme.relay.plist"), "x")
	m.write(m.Lib("Preferences/org.gizmo.app.plist"), "x")
	hidden := m.write(filepath.Join(m.Home, ".relay/config"), "x") // only possible, so left behind
	r, err := m.remove("Relay", false)
	if err != nil {
		t.Fatal(err)
	}
	m.write(pref, "again")
	late := m.write(m.Lib("Caches/com.acme.relay/x"), "x")
	rep, err := m.Recheck(context.Background(), r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Finding{}
	for _, f := range rep.Findings {
		got[f.Path] = f
	}
	if len(got) != 3 || !strings.Contains(got[pref].Note, "Came back") || got[filepath.Dir(late)].Confidence != Certain || got[filepath.Dir(hidden)].Path == "" {
		t.Errorf("got %+v", rep.Findings)
	}
	if got[pref].Left || got[filepath.Dir(late)].Left {
		t.Error("a missed file must not count as left on purpose")
	}
	// What the second look found can be removed on its own.
	r2, err := m.Remove(Request{Name: r.Name, Profile: rep.Profile, Findings: rep.Findings})
	if err != nil || exists(pref) || exists(filepath.Dir(late)) {
		t.Fatalf("second removal: %v", err)
	}
	if rep, err = m.Recheck(context.Background(), r2.ID, nil); err != nil || len(rep.Findings) != 0 {
		t.Errorf("still finds %+v, %v", rep, err)
	}
	m.app("Relay", "com.acme.relay") // it was put back
	if _, err := m.Recheck(context.Background(), r.ID, nil); err == nil {
		t.Error("must not treat an installed app as leftovers")
	}
}

func TestSearchForAnAppDeletedByHand(t *testing.T) {
	m := newMac(t)
	m.app("Gizmo", "org.gizmo.app")
	m.write(m.Lib("Application Support/Parley/x"), "x")
	m.write(m.Lib("Preferences/com.tinyacme.parleymacgap.plist"), "x")
	m.write(m.Lib("Containers/com.tinyacme.parleymacgap/Data/x"), "x")
	m.write(m.Lib("Preferences/org.gizmo.app.plist"), "x")
	rep, err := m.Search(context.Background(), "Parley", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Findings) != 3 {
		t.Errorf("got %+v", rep.Findings)
	}
	for _, f := range rep.Findings {
		if f.Selected {
			t.Errorf("%s was selected on a typed name alone", f.Display)
		}
	}
	for _, q := range []string{"Gizmo", "x", ""} {
		if _, err := m.Search(context.Background(), q, nil); err == nil {
			t.Errorf("accepted %q", q)
		}
	}
}

func TestDockIconLeaves(t *testing.T) {
	m := newMac(t)
	app := m.app("Relay", "com.acme.relay")
	tile := func(p string) string {
		return `<dict><key>tile-data</key><dict><key>file-data</key><dict><key>_CFURLString</key><string>file://` + p + `/</string></dict></dict></dict>`
	}
	dock := `<plist version="1.0"><dict><key>tilesize</key><integer>48</integer><key>persistent-apps</key><array>` + tile("/Applications/Other.app") + tile(app) + `</array></dict></plist>`
	old := m.Run
	m.Run = func(name string, args ...string) ([]byte, error) {
		if filepath.Base(name) == "defaults" {
			if args[0] == "export" {
				return []byte(dock), nil
			}
			b, err := os.ReadFile(args[2])
			dock = string(b)
			return nil, err
		}
		return old(name, args...)
	}
	if _, err := m.remove("Relay", false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dock, "Relay.app") || !strings.Contains(dock, "Other.app") || !strings.Contains(dock, "<integer>48</integer>") {
		t.Errorf("dock is %s", dock)
	}
}

func TestUninstallsItself(t *testing.T) {
	m := newMac(t)
	own := m.P("/Applications/Extirpate.app")
	m.write(own+"/Contents/Info.plist", dict("CFBundleIdentifier", BundleID))
	m.write(own+"/Contents/MacOS/extirpate", "x")
	m.Exe = own + "/Contents/MacOS/extirpate"
	impostor := m.P("/Applications/Extirpate Notes.app")
	m.write(impostor+"/Contents/Info.plist", dict("CFBundleIdentifier", "org.other.notes"))
	m.app("Relay", "com.acme.relay")
	tool := m.write(m.P("/Library/PrivilegedHelperTools/com.acme.relay.helper"), "x")
	m.rootOwned[filepath.Dir(tool)] = true
	if _, err := m.remove("Relay", false); err != nil {
		t.Fatal(err)
	}
	kept := m.write(m.userVault()+"/20260101-000000-aaaaaaaa/0/old.plist", "x") // by version 3
	kept2 := m.write(m.rootVault()+"/20260101-000000-aaaaaaaa/1/old.tool", "x")
	if parts := m.SelfParts(); len(parts) != 3 || parts[2].Size == 0 {
		t.Errorf("parts: %+v", parts)
	}

	elevate := m.Elevate
	m.Elevate = func(RootPlan) (RootResult, error) { return RootResult{}, ErrCancelled }
	if _, err := m.SelfUninstall(); err == nil || !exists(own) {
		t.Error("cancelling the password must keep the app")
	}
	m.Elevate = elevate
	res, err := m.SelfUninstall()
	if err != nil || len(res.Left) != 0 || res.Stuck != "" {
		t.Fatalf("%+v %v", res, err)
	}
	for _, p := range []string{own, m.supportDir(), filepath.Dir(m.rootVault())} {
		if exists(p) {
			t.Errorf("%s is left", p)
		}
	}
	if exists(kept) || exists(kept2) || !exists(m.trash()+"/old.plist") || !exists(m.trash()+"/old.tool") {
		t.Error("what version 3 kept did not end up in the Trash")
	}
	if !exists(impostor) {
		t.Error("removed an app that only sounds alike")
	}
	if !strings.Contains(strings.Join(m.calls, "\n"), "detached /bin/sh") {
		t.Error("nothing clears what macOS writes on exit")
	}
}

func TestMovesItselfToApplications(t *testing.T) {
	m := newMac(t)
	from := filepath.Join(m.Home, "Downloads/Extirpate.app")
	m.write(from+"/Contents/Info.plist", dict("CFBundleIdentifier", BundleID))
	m.Exe = from + "/Contents/MacOS/extirpate"
	if m.Settled() {
		t.Error("Downloads is not a place to stay")
	}
	to := m.P("/Applications/Extirpate.app")
	m.write(to+"/Contents/Info.plist", dict("CFBundleIdentifier", "org.other.app"))
	if m.Settle() == nil || !exists(to) {
		t.Error("replaced somebody else's app")
	}
}

func TestSweepWaitsForTheAppToQuit(t *testing.T) {
	app := exec.Command("sleep", "1")
	app.Start()
	go app.Wait()
	dir := t.TempDir()
	trace, other := filepath.Join(dir, "with space"), filepath.Join(dir, "other")
	os.MkdirAll(filepath.Join(trace, "x"), 0o755)
	os.WriteFile(other, nil, 0o644)
	sweep := exec.Command("/bin/sh", "-c", strings.Replace(sweepScript, "in 1 5", "in 0", 1), "sh", itoa(app.Process.Pid), "app.example.none", trace)
	if err := sweep.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if !exists(trace) {
		t.Error("swept while the app was still open")
	}
	sweep.Wait()
	if exists(trace) || !exists(other) {
		t.Error("swept the wrong things")
	}
}
