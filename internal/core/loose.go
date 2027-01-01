package core

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Loose is software whose app is not among the apps: it was thrown away, never
// was an app, or keeps its programs in a folder of its own. Its files are
// gathered under one name, so that it can be uninstalled as a whole.
type Loose struct {
	Key   string   `json:"key"`
	Name  string   `json:"name"`
	IDs   []string `json:"ids,omitempty"`
	Parts []Piece  `json:"parts"`
	// Doubt names an installed app that may still use this.
	Doubt string `json:"doubt,omitempty"`
	// Thrown means its app is in the Trash.
	Thrown bool `json:"thrown,omitempty"`
}

// LoosePlace starts the path by which loose software is known in the window.
const LoosePlace = "loose:"

func (l *Loose) Path() string { return LoosePlace + l.Key }

func (l *Loose) Size() (n int64) {
	for _, p := range l.Parts {
		n += p.Size
	}
	return n
}

// App lets loose software be listed between the apps.
func (l *Loose) App() *App {
	return &App{Path: l.Path(), Name: l.Name, Archs: []string{}, Loose: true, Doubt: l.Doubt, Trashed: l.Thrown}
}

// Footprint is its size in the form that apps have.
func (l *Loose) Footprint() *Footprint {
	return &Footprint{Path: l.Path(), Files: l.Size(), Items: len(l.Parts), Parts: map[Category]int64{}, Own: l.Parts, When: time.Now()}
}

// whose answers to whom a path belongs, from the scans of all apps.
type whose struct {
	own   map[string]bool   // certainly an app's
	above map[string]bool   // folders that hold something of an app
	maybe map[string]string // path to the name of an app that may use it
}

func claims(c *Catalog, known map[string]*Footprint) whose {
	w := whose{map[string]bool{}, map[string]bool{}, map[string]string{}}
	for _, a := range c.All() {
		f := known[a.Path]
		if f == nil {
			continue
		}
		for _, x := range f.Own {
			w.own[x.Path] = true
			for d := filepath.Dir(x.Path); len(d) > 1; d = filepath.Dir(d) {
				w.above[d] = true
			}
		}
		for _, p := range f.Maybe {
			w.maybe[p] = a.Name
		}
	}
	return w
}

func (w whose) owned(p string) bool {
	for d := p; len(d) > 1; d = filepath.Dir(d) {
		if w.own[d] {
			return true
		}
	}
	return false
}

// bareIdent strips what shared containers put before an identifier.
func bareIdent(ident string) string {
	for {
		switch {
		case strings.HasPrefix(ident, "group."):
			ident = ident[6:]
		case teamPrefix.MatchString(ident):
			ident = ident[11:]
		default:
			return ident
		}
	}
}

// callName finds the word in an identifier that names the software:
// "Scribbler" for com.gone.scribbler, and "Acme" for com.acme.app.
func callName(ident string) string {
	parts := strings.Split(ident, ".")
	if len(parts) == 2 {
		return parts[1]
	}
	for _, i := range []int{2, 1} {
		if f := fold(parts[i]); distinctive(f) || (i == 1 && len(f) > 1) {
			return parts[i]
		}
	}
	return ident
}

// shellFiles are hidden files in the home folder that belong to the person
// or to macOS, not to software that could be uninstalled.
var shellFiles = regexpSet(`.netrc .npmrc .yarnrc .password-store .vim .vimrc .viminfo .emacs .emacs.d .tmux.conf .screenrc .inputrc .hushlogin .lesshst
	.zshenv .zlogin .zlogout .zcompdump .bash_history .bash_sessions .bash_logout .python_history .node_repl_history .wget-hsts .gitignore .gitignore_global
	.editorconfig .dotfiles .swiftpm .sqlite_history .psql_history .mysql_history .irb_history .rediscli_history .curlrc .wgetrc .1password .terminfo`)

// libraryTools are folders that software puts right into the Library, next to
// those of macOS. Only known ones count, because macOS adds new ones itself.
var libraryTools = regexpSet("android arduino15 pnpm python r unity haxelib jupyter flutter texlive texshop mathematica wolframresearch matlab supercollider racket godot epicgames unrealengine rider jetbrains ollama processing")

// macFolders are names that parts of macOS use for their files. Most are
// found on the Mac itself by macNames; these are for when one was renamed.
var macFolders = regexpSet(`addressbook airdrop animoji appplaceholdersyncd appstore assistantd automator biome calendars callhistorydb callhistorytransactions
	cloudkit contextstoreagent controlcenter coreparsec coresimulator defaultstore developer differentialprivacy diskimages duetexpertd extensionkit
	facetime familycircle familycircled fileprovider findmylocateagent freeform gamekit geoservices groupcontainers home homeenergyd icdd identityservicesd
	ilifemediabrowser instruments intelligenceplatform iphonesimulator journal keychains knowledge knowledgeconstruction livefsd locationaccessstored mail
	maps mds messages mobiledocuments mobilesync music musiclibrary networkserviceproxy news notes notificationcenter passkit passwords photos podcasts
	preview privatecloudcomputed quicklook reminders replicatord safari screensaver screensharing screentimeagent sesstorage shortcuts siri siritts spotlight
	stickers stickersd stocks summaryevents syncdefaultsd syncservices terminal textedit tipsd translation translationd transparencyd trustedpeershelper tv
	ubiquity btserver proapps scripteditor videosubscriptionsd wallpaper wallpaperagent weather xcode`)

// macNames are the names of the programs and frameworks of this macOS.
// A folder called after one of them is its own, whoever else might use it.
func (e *Env) macNames() map[string]bool {
	out := map[string]bool{}
	for name := range macFolders {
		out[name] = true
	}
	for _, d := range []string{"/System/Library/CoreServices", "/System/Library/CoreServices/Applications", "/System/Library/Frameworks", "/System/Library/PrivateFrameworks",
		"/System/Library/LaunchAgents", "/System/Library/LaunchDaemons", "/System/Library/ExtensionKit/Extensions", "/System/Library/PreferencePanes",
		"/System/iOSSupport/System/Library/Frameworks", "/System/iOSSupport/System/Library/PrivateFrameworks", "/System/Applications", "/System/Applications/Utilities",
		"/usr/libexec", "/usr/sbin"} {
		entries, _ := e.ReadDir(e.P(d))
		for _, en := range entries {
			name := strings.TrimPrefix(en.Name(), "com.apple.")
			switch ext := filepath.Ext(name); ext {
			case ".app", ".framework", ".plist", ".bundle", ".appex", ".prefPane", ".xpc":
				name = strings.TrimSuffix(name, ext)
			}
			if f := fold(name); len(f) > 1 {
				out[f] = true
			}
		}
	}
	return out
}

func regexpSet(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words) {
		out[w] = true
	}
	return out
}

// Loose lists software that no app on this Mac accounts for. It needs the
// scans of the apps, and leaves out everything those claim. gone are apps in
// the Trash, which still tell what their files are called.
func (e *Env) Loose(c *Catalog, known map[string]*Footprint, gone []*App, size func(string) int64) []*Loose {
	w, mac := claims(c, known), e.macNames()
	type candidate struct {
		path, name, ident string
		cat               Category
		makes             bool // enough to call it software, and not only a part of some
	}
	var all []candidate
	consider := func(l location, path, name string, hidden bool) {
		ident := identity(name)
		if l.sandbox {
			if id := containerIdentity(path, name); id != "" {
				ident = strings.ToLower(id)
			} else if uuidName.MatchString(name) {
				return
			}
		}
		ident = bareIdent(ident)
		isID := reverseDNS.MatchString(ident)
		if untouchable[strings.ToLower(name)] || strings.HasPrefix(ident, "com.apple.") || ofMac(ident) || sharedComponent(ident) || w.owned(path) ||
			(hidden && shellFiles[strings.ToLower(name)]) || (l.launchd && !e.idleJob(path)) || e.Allowed(path, nil) != nil {
			return
		}
		if !isID && !hidden && mac[fold(name)] {
			return
		}
		c := candidate{path: path, name: strings.TrimPrefix(name, "."), cat: l.cat}
		if isID || (strings.Count(ident, ".") == 1 && !hidden && !(l.cat == CatData && l.names)) {
			c.ident = ident
		}
		// Only folders meant for it prove that there is software of a name.
		// macOS scatters names of its own over the other places.
		folder := l.cat == CatData && l.names || hidden
		c.makes = isID || (folder && isDir(path) && len(fold(name)) > 1)
		all = append(all, c)
	}
	for _, l := range e.locations() {
		switch l.cat {
		case CatPlugin, CatOther:
			continue
		}
		if l.pointer || filepath.Base(l.dir) == "DiagnosticReports" || filepath.Base(l.dir) == "PrivilegedHelperTools" || inside(l.dir, e.P("/private")) {
			continue
		}
		entries, _ := e.ReadDir(l.dir)
		for _, en := range entries {
			path := filepath.Join(l.dir, en.Name())
			if !w.above[path] {
				consider(l, path, en.Name(), false)
				continue
			}
			if !l.vendors || untouchable[strings.ToLower(en.Name())] || strings.HasPrefix(strings.ToLower(en.Name()), "com.apple.") {
				continue
			}
			kids, _ := e.ReadDir(path) // a developer's folder that holds several apps
			for _, k := range kids {
				if p := filepath.Join(path, k.Name()); !w.above[p] && k.IsDir() {
					consider(l, p, k.Name(), false)
				}
			}
		}
	}
	library, _ := e.ReadDir(e.Lib())
	for _, en := range library {
		if p := filepath.Join(e.Lib(), en.Name()); libraryTools[fold(en.Name())] && !w.above[p] {
			consider(location{dir: e.Lib(), cat: CatData, names: true}, p, en.Name(), false)
		}
	}
	for i, d := range e.dotDirs() {
		entries, _ := e.ReadDir(d)
		for _, en := range entries {
			if p := filepath.Join(d, en.Name()); (i > 0 || strings.HasPrefix(en.Name(), ".")) && !w.above[p] {
				consider(location{dir: d, cat: CatData}, p, en.Name(), true)
			}
		}
	}

	out, order := map[string]*Loose{}, []string{}
	vendor := map[string]string{}
	add := func(key, name string, x candidate) {
		l := out[key]
		if l == nil {
			l = &Loose{Key: key, Name: name}
			out[key], order = l, append(order, key)
		}
		if x.ident == "" && fold(l.Name) == fold(x.name) && (strings.ToLower(l.Name) == l.Name) {
			l.Name = name // a folder spells it the way people do
		}
		if x.ident != "" && !containsFold(l.IDs, x.ident) {
			l.IDs = append(l.IDs, x.ident)
		}
		l.Parts = append(l.Parts, Piece{Path: x.path, Cat: x.cat})
	}
	keyOf := func(x candidate) (key, name string) {
		name = versionSuffix.ReplaceAllString(x.name, "")
		if x.ident != "" {
			name = callName(x.ident)
		}
		if len(fold(name)) < 2 { // .m2 is not version 2 of anything
			name = x.name
		}
		if name != "" && strings.ToLower(name) == name {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		if key = fold(name); key == "" {
			key = strings.ToLower(x.name)
		}
		return key, name
	}
	ofGone := func(x candidate) bool {
		for _, a := range gone {
			if kind, _ := bestID(x.ident, a.ids()); kind != noMatch || a.folded()[fold(x.name)] {
				add(fold(a.Name), a.Name, x)
				l := out[fold(a.Name)]
				l.Name, l.Thrown = a.Name, true
				return true
			}
		}
		return false
	}
	for _, x := range all {
		if !x.makes || ofGone(x) {
			continue
		}
		key, name := keyOf(x)
		if v := vendorOf(x.ident); v != "" {
			if was := vendor[key]; was != "" && was != v { // two developers, one name
				key, name = x.ident, x.ident
			} else {
				vendor[key] = v
			}
		}
		add(key, name, x)
	}
	for _, x := range all { // names and short identifiers only ever join
		if key, name := keyOf(x); !x.makes && out[key] != nil && distinctive(key) && !ofGone(x) {
			add(key, name, x)
		}
	}

	list := []*Loose{}
	for _, key := range order {
		l := out[key]
		parallel(len(l.Parts), 8, func(i int) {
			if l.Parts[i].Size = size(l.Parts[i].Path); l.Parts[i].Size == 0 {
				l.Parts[i].Size = DiskUsage(l.Parts[i].Path)
			}
		})
		sort.SliceStable(l.Parts, func(i, j int) bool { return l.Parts[i].Size > l.Parts[j].Size })
		l.Doubt = doubt(c, w, l)
		list = append(list, l)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Size() > list[j].Size() })
	return list
}

// idleJob reports whether a background job starts something that is gone. Any
// other job still does its work, for software that is not among the apps.
func (e *Env) idleJob(path string) bool {
	j, ok := readJob(path)
	return ok && filepath.IsAbs(j.Program) && !exists(j.Program)
}

// doubt names an app that is installed and may use loose software: one that
// was seen to, or one by the same developer.
func doubt(c *Catalog, w whose, l *Loose) string {
	for _, x := range l.Parts {
		if name := w.maybe[x.Path]; name != "" {
			return name
		}
	}
	for _, a := range append(append([]*App{}, c.Apps...), c.Others...) {
		if l.holds(a.Path) {
			continue // a part of the same software
		}
		if first, _, more := strings.Cut(a.Name, " "); more && distinctive(l.Key) && fold(first) == l.Key {
			return a.Name // Android Studio works with the Android folder
		}
		for _, mine := range l.IDs {
			for _, id := range a.ids() {
				if v := vendorOf(id); idMatch(mine, id) != noMatch || (v != "" && v == vendorOf(mine)) {
					return a.Name
				}
			}
		}
	}
	return ""
}

func (l *Loose) holds(p string) bool {
	for _, x := range l.Parts {
		if p == x.Path || inside(p, x.Path) {
			return true
		}
	}
	return false
}

// ScanLoose finds everything of loose software. What made it known is chosen
// already; what merely carries its name is for the person to decide.
func (e *Env) ScanLoose(ctx context.Context, c *Catalog, l *Loose, tell func(Progress)) (*Report, error) {
	p := &Profile{Name: l.Name, Aliases: []string{l.Name}, IDs: append([]string{}, l.IDs...)}
	others := *c // its own programs can't be rivals of it
	others.Others = nil
	for _, a := range c.Others {
		if !l.holds(a.Path) {
			others.Others = append(others.Others, a)
		}
	}
	r, err := e.ScanProfile(ctx, &others, p, tell)
	if err != nil {
		return nil, err
	}
	var fs []Finding
	for _, f := range r.Findings {
		if !l.holds(f.Path) {
			fs = append(fs, f)
		}
	}
	var mine []Finding
	for _, x := range l.Parts {
		if !exists(x.Path) || e.permitted(x.Path, p, false) != nil {
			continue
		}
		mine = append(mine, Finding{Path: x.Path, Category: x.Cat, Confidence: Likely, Selected: true, Reason: "Carries its name, and no app on this Mac accounts for it"})
	}
	e.finish(mine)
	r.Findings = append(mine, fs...)
	if l.Doubt != "" {
		r.Warnings = append(r.Warnings, l.Doubt+" may still use this. If you want to keep "+l.Doubt+" working, leave it.")
	}
	return r, nil
}
