package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (m *mac) known(c *Catalog) map[string]*Footprint {
	m.t.Helper()
	out := map[string]*Footprint{}
	for _, a := range c.Apps {
		r, err := m.Scan(context.Background(), c, a, nil)
		if err != nil {
			m.t.Fatal(err)
		}
		out[a.Path] = Sum(a, r)
	}
	return out
}

func (m *mac) loose(name string) (*Catalog, *Loose) {
	m.t.Helper()
	c := m.Catalog()
	var names []string
	for _, l := range m.Loose(c, m.known(c), m.Trashed(c), func(string) int64 { return 0 }) {
		if l.Name == name {
			return c, l
		}
		names = append(names, l.Name)
	}
	m.t.Fatalf("no %s, only %v", name, names)
	return nil, nil
}

// winepress lays out what Winepress really keeps, without its app.
func (m *mac) winepress() []string {
	data := m.Lib("Application Support/Winepress")
	m.write(data+"/games/shooter/drive_c/game.pak", strings.Repeat("x", 6<<20))
	m.write(data+"/engine/wine", strings.Repeat("x", 1<<20))
	m.write(data+"/engine/Steam.app/Contents/Info.plist", dict("CFBundleIdentifier", "com.valvesoftware.steam", "CFBundleName", "Steam"))
	return []string{data, filepath.Dir(m.write(m.Lib("Caches/local.winepress/x"), "x")), filepath.Dir(m.write(m.Lib("WebKit/local.winepress/x"), "x")),
		m.write(m.Lib("Preferences/local.winepress.plist"), "x")}
}

func TestSoftwareWithoutItsApp(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	m.write(m.Lib("Application Support/Relay/x"), "x")
	all := m.winepress()
	games := filepath.Dir(m.write(m.Home+"/Winepress Games/save.dat", "x"))
	m.mdfind = m.Lib("Application Support/Winepress/engine/Steam.app") + "\n"
	c, l := m.loose("Winepress")
	if len(l.Parts) != 4 || l.Size() < 7<<20 || l.Doubt != "" {
		t.Errorf("found %+v", l)
	}
	r, err := m.ScanLoose(context.Background(), c, l, nil)
	if err != nil {
		t.Fatal(err)
	}
	var chosen []Finding
	asked := false
	for _, f := range r.Findings {
		if f.Selected {
			chosen = append(chosen, f)
		}
		asked = asked || f.Path == games && !f.Selected
	}
	if !asked {
		t.Error("the games in the home folder were not offered")
	}
	// Everything goes in one removal, and nothing of anyone else.
	rec, left, err := m.Uninstall(context.Background(), Request{Name: l.Name, Profile: r.Profile, Findings: chosen, Skipped: []string{games}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	if !exists(games) || !exists(m.Lib("Application Support/Relay")) {
		t.Error("removed what was not chosen")
	}
	if gone, n := rec.Gone(); gone != n || n != 4 || left == nil || len(left.Findings) != 1 {
		t.Errorf("%d of %d gone, left %+v", gone, n, left)
	}
}

// With its app somewhere else, all of it belongs to that app.
func TestAppOutsideApplications(t *testing.T) {
	for _, place := range []string{"/Users/sam/Games/Tools/Winepress.app", "/Users/sam/Winepress.app", "/Games/Winepress.app", "/Volumes/Fast/Winepress.app"} {
		m := newMac(t)
		all := m.winepress()
		app := m.P(place)
		m.write(app+"/Contents/Info.plist", dict("CFBundleIdentifier", "local.winepress", "CFBundleName", "Winepress"))
		if !strings.HasPrefix(place, "/Users") {
			m.mdfind = app + "\n"
		}
		m.write(m.Lib("Safari/x"), "x") // shows that macOS lets us see everything
		m.write(m.Lib("Application Support/com.apple.TCC/TCC.db"), "x")
		c := m.Catalog()
		if len(c.Apps) != 1 || !c.Apps[0].Stray {
			t.Errorf("%s: not among the apps", place)
			continue
		}
		f := m.known(c)[app]
		if f == nil || f.Files < 7<<20 {
			t.Errorf("%s: counts %+v", place, f)
		}
		r, _ := m.Scan(context.Background(), c, c.Apps[0], nil)
		if _, _, err := m.Uninstall(context.Background(), Request{Name: "Winepress", Profile: r.Profile, Findings: r.Findings}, nil); err != nil {
			t.Errorf("%s: %v", place, err)
		}
		for _, p := range append(all, app) {
			if exists(p) {
				t.Errorf("%s: %s is still there", place, p)
			}
		}
	}
}

// Nothing of macOS, of an installed app or of the person counts as software
// that could go.
func TestWhatIsNotLoose(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	for _, p := range []string{"Application Support/Relay/x", "Application Support/com.apple.sharedfilelist/x", "Application Support/Knowledge/x", "Application Support/AddressBook/x",
		"Application Support/CloudDocs/x", "Application Support/Extirpate/sizes.json", "Caches/GeoServices/x", "Preferences/pbs.plist", "Preferences/.GlobalPreferences.plist",
		"Containers/com.apple.Notes/x", "Group Containers/group.com.apple.notes/x", "Preferences/org.cups.PrintingPrefs.plist", "Logs/DiagnosticReports/x", "Application Support/loose.txt"} {
		m.write(m.Lib(p), "x")
	}
	for _, p := range []string{".ssh/id", ".zshrc", ".Trash/x", ".gitconfig", ".config/git/x", ".vim/x", ".netrc"} {
		m.write(filepath.Join(m.Home, p), "x")
	}
	c := m.Catalog()
	for _, l := range m.Loose(c, m.known(c), nil, func(string) int64 { return 0 }) {
		if l.Name != "Git" { // what a tool keeps in .config is its own
			t.Errorf("%s: %+v", l.Name, l.Parts)
		}
	}
}

func TestLooseNames(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	m.write(m.Lib("Application Support/Acme/Draft/x"), "x") // same developer as Relay
	m.write(m.Lib("Application Support/Acme/Relay/x"), "x") // Relay's
	m.write(m.Lib("Caches/com.acme.draft/x"), "x")          // names its developer
	m.write(m.Lib("Caches/com.one.parley/x"), "x")          // two developers,
	m.write(m.Lib("Caches/org.two.parley/x"), "x")          // one name
	m.write(m.Lib("Group Containers/ABCDE12345.com.gone.scribbler/x"), "x")
	m.write(m.Lib("Preferences/com.gone.scribbler.plist"), "x")
	m.write(m.Home+"/.ollama/models/x", "x")
	thrown := m.Home + "/.Trash/Retired.app"
	m.write(thrown+"/Contents/Info.plist", dict("CFBundleIdentifier", "com.old.retired", "CFBundleName", "Retired"))
	m.write(m.Lib("Caches/com.old.retired/x"), "x")
	c := m.Catalog()
	got := map[string]*Loose{}
	for _, l := range m.Loose(c, m.known(c), m.Trashed(c), func(string) int64 { return 0 }) {
		got[l.Name] = l
	}
	for name, n := range map[string]int{"Draft": 2, "Scribbler": 2, "Ollama": 1, "Parley": 1, "org.two.parley": 1, "Retired": 1} {
		if got[name] == nil || len(got[name].Parts) != n {
			t.Errorf("%s: %+v", name, got[name])
		}
	}
	if len(got) != 6 || got["Draft"].Doubt != "Relay" || got["Scribbler"].Doubt != "" || !got["Retired"].Thrown {
		t.Errorf("%v", got)
	}
}

// Everything on the disk is listed once, and adds up to what is used.
func TestEverythingAddsUp(t *testing.T) {
	m := newMac(t)
	mb := func(p string, n int) string { return m.write(p, strings.Repeat("x", n<<20)) }
	app := m.app("Relay", "com.acme.relay")
	mb(app+"/Contents/Resources/data", 5)
	mb(m.Lib("Application Support/Relay/db"), 9)
	mb(m.Home+"/Movies/a.mov", 20)
	mb(m.Home+"/Downloads/Portable.app/Contents/x", 4)
	m.write(m.Home+"/Downloads/Portable.app/Contents/Info.plist", dict("CFBundleIdentifier", "org.port.able", "CFBundleName", "Portable"))
	mb(m.Home+"/Downloads/list.pdf", 3)
	mb(m.Home+"/.Trash/old", 2)
	m.winepress()
	m.mdfind = m.Home + "/Downloads/Portable.app\n"
	c := m.Catalog()
	known := m.known(c)
	loose := m.Loose(c, known, nil, func(string) int64 { return 0 })
	d, err := m.Measure(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	used := d.Root.Size + 30<<20
	w := &World{Env: m.Env, Catalog: c, Known: known, Loose: loose, Map: d, Volume: Volume{Total: used + 100<<20, Free: 100 << 20, System: 30 << 20, OS: "macOS 26.2", Parts: map[string]int64{"System": 30 << 20}}}
	w.Index()
	f := w.All()
	var sum int64
	size := map[string]int64{}
	for _, en := range f.Entries {
		sum += en.Size
		size[en.Name] = en.Size >> 20
	}
	if used-sum > 1<<20 || sum > used {
		t.Errorf("adds up to %d, used is %d", sum, used)
	}
	for name, mb := range map[string]int64{"Relay": 14, "Winepress": 7, "Portable": 4, "Downloads": 3, "Movies": 20, "Trash": 2, "macOS 26.2": 30} {
		if size[name] != mb {
			t.Errorf("%s has %d MB, should be %d: %v", name, size[name], mb, size)
		}
	}
	// Whatever one looks at, its owner is known, and so is the way back.
	in, err := w.Open(m.Lib("Application Support/Winepress/games"))
	if err != nil || in.Owner == nil || in.Owner.Name != "Winepress" || len(in.Trail) != 4 || in.Entries[0].Owner == nil {
		t.Fatalf("%+v %v", in, err)
	}
	if in, err = w.Inside("loose:winepress"); err != nil || len(in.Entries) != 4 || !in.Entries[0].Open {
		t.Errorf("%+v %v", in, err)
	}
	if in, _ = w.Open(m.Home + "/Downloads"); len(in.Trail) != 2 || in.Entries[0].Owner == nil || in.Entries[0].Owner.Name != "Portable" {
		t.Errorf("%+v", in)
	}
}

// A game in Winepress' data runs under a Windows name, and there is no app to
// ask. An app that is open is found wherever it lies.
func TestWhatRunsFromItsFiles(t *testing.T) {
	m := newMac(t)
	all := m.winepress()
	m.Program = func(pid int) string { return map[int]string{7: all[0] + "/engine/wine"}[pid] }
	m.ps = "7 C:\\games\\shooter.exe\n8 kernel_task\n"
	c, l := m.loose("Winepress")
	r, err := m.ScanLoose(context.Background(), c, l, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b := m.Busy(r); !strings.Contains(b, "wine") {
		t.Errorf("not told about the game: %q", b)
	}
	var chosen []Finding
	for _, f := range r.Findings {
		if f.Selected {
			chosen = append(chosen, f)
		}
	}
	if _, err := m.Remove(Request{Name: l.Name, Profile: r.Profile, Findings: chosen}); err != nil || len(m.killed) != 1 || m.killed[0] != 7 || exists(all[0]) {
		t.Errorf("error %v, stopped %v", err, m.killed)
	}

	odd := m.Home + "/Stuff/Old/Deep/Winepress.app"
	if os.MkdirAll(filepath.Dir(odd), 0o755) != nil || os.Rename(m.app("Winepress", "local.winepress"), odd) != nil {
		t.Fatal("could not put it there")
	}
	safari := m.Lib("Safari")
	os.MkdirAll(safari, 0o755)
	m.refuse(safari, m.Lib("Application Support/com.apple.TCC")) // without Full Disk Access nobody looks there
	m.ps = ""
	if m.Catalog().Installed("local.winepress") != nil || slices.ContainsFunc(m.Catalog().All(), func(a *App) bool { return a.Path == odd }) {
		t.Fatal("found without being open, so this proves nothing")
	}
	m.ps = "9 " + odd + "/Contents/MacOS/Winepress\n"
	found := slices.ContainsFunc(m.Catalog().Apps, func(a *App) bool { return a.Path == odd && a.Running })
	if !found {
		t.Error("an open app was not found")
	}
}

// Parts of macOS keep files under plain names of their own. Those must never
// be offered as software, whether the name is known or only on the Mac.
func TestPartsOfMacOSAreNotSoftware(t *testing.T) {
	m := newMac(t)
	for _, p := range []string{"/System/Library/PrivateFrameworks/Gleamkit.framework/x", "/usr/libexec/gleamsyncd", "/System/Library/LaunchAgents/com.apple.gleamagent.plist"} {
		m.write(m.P(p), "x")
	}
	for _, n := range strings.Fields("Gleamkit gleamsyncd GleamAgent replicatord familycircled ContextStoreAgent livefsd default.store iLifeMediaBrowser GameKit Music CoreParsec TrustedPeersHelper") {
		m.write(m.Lib("Application Support", n, "x"), "x")
		m.write(m.Lib("Caches", n, "x"), "x")
	}
	m.write(m.Lib("Application Support/Gleam/x"), "x")
	m.write(m.Home+"/.m2/repository/x", "x")
	c := m.Catalog()
	var names []string
	for _, l := range m.Loose(c, m.known(c), nil, func(string) int64 { return 0 }) {
		names = append(names, l.Name)
	}
	if slices.Sort(names); !slices.Equal(names, []string{"Gleam", "M2"}) {
		t.Errorf("listed %v", names)
	}
}

// What belongs to nothing is listed folder by folder, and never twice.
func TestLargeFoldersGetTheirOwnLine(t *testing.T) {
	m := newMac(t)
	m.app("Relay", "com.acme.relay")
	m.app("Android Studio", "com.google.android.studio")
	big := func(p string, mb int) { m.write(p, strings.Repeat("x", mb<<20)) }
	big(m.Lib("Android/sdk/x"), 60)
	big(m.P("/Library/Developer/CommandLineTools/x"), 61)
	big(m.P("/opt/homebrew/Cellar/x"), 52)
	big(m.P("/opt/tools/x"), 53)
	big(m.Lib("Unheard/x"), 54)
	big(m.Lib("Smaller/x"), 3)
	d, err := m.Measure(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	c := m.Catalog()
	known := m.known(c)
	w := &World{Env: m.Env, Catalog: c, Known: known, Loose: m.Loose(c, known, nil, d.Size), Map: d}
	w.Volume = d.Complete(Volume{OS: "macOS", Free: 100 << 20, System: 50 << 20, Total: d.Root.Size + 150<<20})
	w.Index()
	f, got, sum := w.All(), map[string]string{}, int64(0)
	for _, en := range f.Entries {
		got[en.Name] = en.Kind
		sum += en.Size
	}
	for _, name := range []string{"CommandLineTools", "Homebrew", "tools", "Unheard", "Everything else"} {
		if got[name] != ThingRest {
			t.Errorf("%s is %q in %v", name, got[name], got)
		}
	}
	if used := w.Volume.Total - w.Volume.Free; got["Android"] != ThingLoose || got["Smaller"] != "" || sum != used {
		t.Errorf("%v make %d of %d", got, sum, used)
	}
	for _, l := range w.Loose {
		if l.Name == "Android" && l.Doubt != "Android Studio" {
			t.Errorf("nobody says that Android Studio may use it: %q", l.Doubt)
		}
	}
	if m.Allowed(m.Lib("Android"), nil) != nil || m.Allowed(m.Lib("Unheard"), nil) == nil {
		t.Error("only known folders right in the Library may go")
	}
}
