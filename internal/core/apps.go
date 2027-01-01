package core

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"howett.net/plist"
)

// App is an installed application.
type App struct {
	Path     string     `json:"path"`
	Name     string     `json:"name"`
	BundleID string     `json:"bundleId"`
	Version  string     `json:"version"`
	Archs    []string   `json:"archs"`
	IOS      bool       `json:"ios"`
	Store    bool       `json:"store"`
	Apple    bool       `json:"apple"`
	Running  bool       `json:"running"`
	Stray    bool       `json:"stray"`   // outside the Applications folders
	Trashed  bool       `json:"trashed"` // thrown away in Finder, its files still here
	System   bool       `json:"system"`  // part of macOS
	Nested   bool       `json:"nested"`  // inside another app's folder, or on another disk
	LastUsed *time.Time `json:"lastUsed"`
	Loose    bool       `json:"loose"`           // software without an app, see Loose
	Doubt    string     `json:"doubt,omitempty"` // an app that may use it
	Disk     string     `json:"disk,omitempty"`  // the name of another disk it is on

	exec     string   // CFBundleExecutable
	aliases  []string // other names the app is known by
	helpers  []string // bundle identifiers nested inside the app
	groups   []string // app groups declared by the app and its helpers
	clouds   []string
	names    map[string]bool
	iconFile string
	sysext   bool
}

type infoPlist struct {
	ID       string `plist:"CFBundleIdentifier"`
	Name     string `plist:"CFBundleName"`
	Display  string `plist:"CFBundleDisplayName"`
	Exec     string `plist:"CFBundleExecutable"`
	Short    string `plist:"CFBundleShortVersionString"`
	Version  string `plist:"CFBundleVersion"`
	IconFile string `plist:"CFBundleIconFile"`

	// Tools installed as root through SMJobBless, keyed by label.
	Privileged map[string]any `plist:"SMPrivilegedExecutables"`
}

func readPlist(p string, v any) error {
	data, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	_, err = plist.Unmarshal(data, v)
	return err
}

func (e *Env) appDirs() []string {
	return []string{e.P("/Applications"), filepath.Join(e.Home, "Applications")}
}

// Apps lists removable applications.
func (e *Env) Apps() []*App {
	var paths []string
	for _, d := range e.appDirs() {
		paths = append(paths, findBundles(d, 3)...)
	}
	found := make([]*App, len(paths))
	parallel(len(paths), 8, func(i int) { found[i] = LoadApp(paths[i]) })

	apps := []*App{}
	for _, a := range found {
		if a == nil || a.BundleID == BundleID || systemProtected(a.Path) || a.BundleID == "com.apple.Safari" {
			continue
		}
		apps = append(apps, a)
	}
	e.markRunning(apps)
	e.markLastUsed(apps)
	sortApps(apps)
	return apps
}

// isApp tells an app from a folder that merely carries an identifier such as
// com.acme.app, which is how many apps name the folders of their data.
func isApp(p string) bool {
	base := strings.ToLower(filepath.Base(p))
	if !strings.HasSuffix(base, ".app") {
		return false
	}
	return !reverseDNS.MatchString(base) || exists(filepath.Join(p, "Contents")) || exists(filepath.Join(p, "Wrapper"))
}

// SystemApps lists the apps that come with macOS and stay.
func (e *Env) SystemApps() []*App {
	paths := findBundles(e.P("/System/Applications"), 3)
	paths = append(paths, findBundles(e.P("/System/Cryptexes/App/System/Applications"), 1)...)
	for _, d := range e.appDirs() {
		for _, p := range findBundles(d, 2) {
			if systemProtected(p) || filepath.Base(p) == "Safari.app" {
				paths = append(paths, p)
			}
		}
	}
	found, seen, out := make([]*App, len(paths)), map[string]bool{}, []*App{}
	parallel(len(paths), 8, func(i int) { found[i] = LoadApp(paths[i]) })
	for _, a := range found {
		if a != nil && a.Apple && !seen[a.BundleID] {
			seen[a.BundleID], a.System = true, true
			out = append(out, a)
		}
	}
	e.markRunning(out)
	e.markLastUsed(out)
	sortApps(out)
	return out
}

// homeApps looks for apps in the home folder without Spotlight's help.
func (e *Env) homeApps() (out []string) {
	entries, _ := e.ReadDir(e.Home)
	for _, en := range entries {
		n, p := en.Name(), filepath.Join(e.Home, en.Name())
		if !en.IsDir() || strings.HasPrefix(n, ".") || n == "Library" || n == "Applications" {
			continue
		}
		if strings.HasSuffix(strings.ToLower(n), ".app") {
			out = append(out, p)
		} else {
			out = append(out, findBundles(p, 4)...)
		}
	}
	return append(out, findBundles(e.P("/Users/Shared"), 4)...)
}

func sortApps(apps []*App) {
	sort.SliceStable(apps, func(i, j int) bool {
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
}

func findBundles(dir string, depth int) []string {
	var out []string
	entries, _ := os.ReadDir(dir)
	for _, en := range entries {
		p := filepath.Join(dir, en.Name())
		if !en.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(en.Name()), ".app") {
			out = append(out, p)
		} else if depth > 1 && !strings.HasPrefix(en.Name(), ".") {
			out = append(out, findBundles(p, depth-1)...)
		}
	}
	return out
}

// LoadApp reads a bundle, or returns nil if it is not a usable app.
func LoadApp(path string) *App {
	var info infoPlist
	contents := filepath.Join(path, "Contents")
	a := &App{Path: path, Archs: []string{}}
	execDir := filepath.Join(contents, "MacOS")
	resources := filepath.Join(contents, "Resources")

	if readPlist(filepath.Join(contents, "Info.plist"), &info) != nil {
		// iPhone and iPad apps on Apple silicon keep a flat bundle in Wrapper/.
		inner, _ := filepath.Glob(filepath.Join(escapeGlob(path), "Wrapper", "*.app", "Info.plist"))
		if len(inner) == 0 || readPlist(inner[0], &info) != nil {
			return nil
		}
		contents = filepath.Dir(inner[0])
		execDir, resources = contents, contents
		a.IOS, a.Store = true, true
	}
	if info.ID == "" {
		return nil
	}
	a.BundleID = info.ID
	a.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	a.exec = info.Exec
	a.aliases = []string{a.Name, info.Name, info.Display, info.Exec}
	a.Version = info.Short
	if a.Version == "" {
		a.Version = info.Version
	}
	a.Apple = strings.HasPrefix(strings.ToLower(info.ID), "com.apple.")
	if exists(filepath.Join(contents, "_MASReceipt", "receipt")) {
		a.Store = true
	}
	if info.IconFile != "" {
		a.iconFile = filepath.Join(resources, info.IconFile)
		if filepath.Ext(a.iconFile) == "" {
			a.iconFile += ".icns"
		}
	}
	if info.Exec != "" {
		if b, err := ReadBinary(filepath.Join(execDir, info.Exec)); err == nil {
			a.Archs, a.groups, a.clouds = b.Archs, b.Groups, b.Clouds
		}
	}
	for label := range info.Privileged {
		a.helpers = append(a.helpers, label)
	}
	a.readNested(contents)
	a.folded() // computed once here, because scans share the app
	return a
}

func escapeGlob(p string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(p)
}

// readNested collects the identifiers of helpers, extensions, login items and
// embedded privileged tools; each of them can own files outside the bundle.
func (a *App) readNested(contents string) {
	ids, groups := map[string]bool{}, map[string]bool{}
	for _, id := range a.helpers {
		ids[id] = true
	}
	for _, g := range a.groups {
		groups[g] = true
	}
	filepath.WalkDir(contents, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "Resources", "_CodeSignature", "Headers", "Developer", "node_modules", "app.asar.unpacked":
				if p != contents {
					return fs.SkipDir
				}
			}
			rel, _ := filepath.Rel(contents, p)
			if strings.Count(rel, "/") > 9 {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() != "Info.plist" || p == filepath.Join(contents, "Info.plist") {
			if filepath.Base(filepath.Dir(p)) == "LaunchServices" && strings.Count(d.Name(), ".") >= 2 {
				ids[d.Name()] = true // SMJobBless tools are named by label
			}
			return nil
		}
		bundle, execDir := filepath.Dir(p), filepath.Dir(p)
		if filepath.Base(bundle) == "Contents" {
			execDir = filepath.Join(bundle, "MacOS")
			bundle = filepath.Dir(bundle)
		}
		switch filepath.Ext(bundle) {
		case ".app", ".xpc", ".appex", ".systemextension", ".bundle", ".plugin":
		default:
			return nil // frameworks are commonly shared between vendors
		}
		if filepath.Ext(bundle) == ".systemextension" {
			a.sysext = true
		}
		var in infoPlist
		if readPlist(p, &in) != nil || in.ID == "" {
			return nil
		}
		low := strings.ToLower(in.ID)
		if sharedComponent(low) || (strings.HasPrefix(low, "com.apple.") && !a.Apple) {
			return nil
		}
		ids[in.ID] = true
		if in.Exec != "" && filepath.Ext(bundle) != ".bundle" {
			if b, err := ReadBinary(filepath.Join(execDir, in.Exec)); err == nil {
				for _, g := range b.Groups {
					groups[g] = true
				}
			}
		}
		return nil
	})
	delete(ids, a.BundleID)
	a.helpers, a.groups = keys(ids), keys(groups)
}

// sharedComponent recognises third-party building blocks that ship inside many
// unrelated apps. Treating their identifiers as the app's own would sweep up
// other apps' files.
func sharedComponent(id string) bool {
	for _, p := range []string{"org.sparkle-project.", "org.chromium.", "com.github.electron", "com.github.squirrel",
		"org.python.", "net.java.", "com.oracle.java", "org.cocoapods.", "org.qt-project.", "org.mozilla.updater"} {
		if strings.HasPrefix(id, p) {
			return true
		}
	}
	return false
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ids returns every identifier the app answers to, main identifier first.
func (a *App) ids() []string { return append([]string{a.BundleID}, a.helpers...) }

type process struct {
	pid  int
	path string
}

func (e *Env) processes() []process {
	out, err := e.Run("/bin/ps", "-axo", "pid=,comm=")
	if err != nil {
		return nil
	}
	var ps []process
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.SplitN(strings.TrimSpace(line), " ", 2)
		if len(f) != 2 {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil {
			p := process{pid, strings.TrimSpace(f[1])}
			// Windows programs rename themselves, to C:\Games\game.exe say.
			if !strings.HasPrefix(p.path, "/") && e.Program != nil {
				if real := e.Program(pid); real != "" {
					p.path = real
				}
			}
			ps = append(ps, p)
		}
	}
	return ps
}

func (e *Env) markRunning(apps []*App) {
	ps := e.processes()
	for _, a := range apps {
		a.Running = len(processesOf(a, ps)) > 0
	}
}

// runningApps are the apps that are open, wherever they lie.
func (e *Env) runningApps() (out []string) {
	for _, p := range e.processes() {
		if i := strings.Index(p.path, ".app/"); i > 0 && inside(p.path, e.Root) && !inside(p.path, e.P("/System")) {
			out = append(out, p.path[:i+4])
		}
	}
	return out
}

// Busy tells what runs from the files that were found, outside of the app
// itself. It is closed when they are removed.
func (e *Env) Busy(r *Report) string {
	var places, names []string
	for _, f := range r.Findings {
		if f.Selected && f.Category != CatApp && f.Category != CatOther && f.Category != CatBackground {
			places = append(places, f.Path)
		}
	}
	for _, p := range processesIn(places, e.processes()) {
		if name := filepath.Base(p.path); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	if len(names) > 3 {
		names = append(names[:3], "others")
	}
	return "Running from these files right now: " + strings.Join(names, ", ") + ". That will be closed first, so save your work or game."
}

func processesOf(a *App, ps []process) []process { return processesIn([]string{a.Path}, ps) }

// processesIn lists the programs running from any of the given places.
func processesIn(places []string, ps []process) []process {
	var out []process
	for _, p := range ps {
		for _, dir := range places {
			if p.path == dir || inside(p.path, dir) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

func (e *Env) markLastUsed(apps []*App) {
	if len(apps) == 0 {
		return
	}
	args := []string{"-raw", "-name", "kMDItemLastUsedDate"}
	for _, a := range apps {
		args = append(args, a.Path)
	}
	out, err := e.Run("/usr/bin/mdls", args...)
	if err != nil {
		return
	}
	vals := bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0})
	if len(vals) != len(apps) {
		return // never attribute a date to the wrong app
	}
	for i, v := range vals {
		if t, err := time.Parse("2006-01-02 15:04:05 -0700", strings.TrimSpace(string(v))); err == nil {
			apps[i].LastUsed = &t
		}
	}
}
