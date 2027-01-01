package core

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Confidence string

const (
	Certain  Confidence = "certain"
	Likely   Confidence = "likely"
	Possible Confidence = "possible"
)

// Finding is one file or folder tied to an app, with the evidence for it.
type Finding struct {
	Path       string     `json:"path"`
	Display    string     `json:"display"`
	Category   Category   `json:"category"`
	Confidence Confidence `json:"confidence"`
	Reason     string     `json:"reason"`
	Note       string     `json:"note,omitempty"`
	Size       int64      `json:"size"`
	Admin      bool       `json:"admin"`
	Selected   bool       `json:"selected"`
	// Left marks something the person already saw and did not remove.
	Left bool `json:"left,omitempty"`

	label string // launchd label
}

// Kept is something related to the app that is deliberately left alone.
type Kept struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

// Secret names a password the app stored in the keychain. Its value is
// never read.
type Secret struct {
	Service string `json:"service"`
	Account string `json:"account"`
}

// Report is the outcome of a scan.
type Report struct {
	Profile  *Profile  `json:"profile"`
	Findings []Finding `json:"findings"`
	Kept     []Kept    `json:"kept"`
	Secrets  []Secret  `json:"secrets"`
	Warnings []string  `json:"warnings"`
	Hidden   []string  `json:"hidden"` // folders macOS would not open
	Looked   int       `json:"looked"` // files and folders examined
	Seconds  float64   `json:"seconds"`
}

// Progress describes a scan while it runs.
type Progress struct {
	Step   int    `json:"step"`
	Steps  int    `json:"steps"`
	Text   string `json:"text"`
	Found  int    `json:"found"`
	Looked int    `json:"looked"`
	// Part is how much is done, from 0 to 1.
	Part float64 `json:"part"`
}

// Catalog is a snapshot of installed software. Others holds apps outside the
// Applications folders; they are never offered for removal but their files
// must be recognised as in use.
type Catalog struct {
	Apps   []*App
	Others []*App
	System []*App // part of macOS; only ever shown, and only filled in for that
	// Spotlight is false when apps in unusual places could not be looked up.
	Spotlight bool
}

func (e *Env) Catalog() *Catalog {
	c := &Catalog{Apps: e.Apps()}
	known := map[string]bool{}
	for _, a := range c.Apps {
		known[a.Path] = true
	}
	out, err := e.Run("/usr/bin/mdfind", "kMDItemContentType == 'com.apple.application-bundle'")
	var paths []string
	for _, p := range strings.Split(string(out), "\n") {
		low := strings.ToLower(p)
		if p == "" || known[p] || strings.Contains(low, ".app/") || strings.Contains(low, "/.trash") ||
			strings.Contains(low, ".noindex/") || strings.HasPrefix(p, e.P("/System")+"/") {
			continue
		}
		paths = append(paths, p)
	}
	c.Spotlight = err == nil && len(strings.TrimSpace(string(out))) > 0
	// Spotlight leaves out folders it was told to, or has not got to yet, so
	// look ourselves too, and remember what measuring the disk came across.
	more := append(e.seenApps(), e.runningApps()...)
	if e.FullDiskAccess() {
		more = append(more, e.homeApps()...)
	}
	for _, p := range paths {
		known[p] = true
	}
	for _, p := range more {
		if !known[p] && exists(p) {
			known[p] = true
			paths = append(paths, p)
		}
	}
	found := make([]*App, len(paths))
	parallel(len(paths), 8, func(i int) { found[i] = LoadApp(paths[i]) })
	var strays []*App
	for _, a := range found {
		switch {
		case a == nil || a.BundleID == BundleID:
		case e.isStrayCopy(a.Path) || (inside(a.Path, e.P("/Users/Shared")) && !strings.Contains(a.Path, "/.")):
			a.Stray, a.Disk = true, e.diskOf(a.Path)
			c.Apps = append(c.Apps, a)
			strays = append(strays, a)
		default:
			a.Nested = true
			c.Others = append(c.Others, a)
		}
	}
	e.markRunning(strays)
	e.markLastUsed(strays)
	sortApps(c.Apps)
	sortApps(c.Others)
	return c
}

// All is every app on the Mac, removable or not.
func (c *Catalog) All() []*App {
	return append(append(append([]*App{}, c.Apps...), c.Others...), c.System...)
}

// Installed returns the app with an identifier, if it is still there.
func (c *Catalog) Installed(id string) *App {
	for _, a := range c.Apps {
		if id != "" && !a.Stray && strings.EqualFold(a.BundleID, id) {
			return a
		}
	}
	return nil
}

// rivals are the other apps whose claims must be weighed against p's.
func (c *Catalog) rivals(p *Profile) []*App {
	var out []*App
	for _, b := range c.Apps {
		if b.Path != p.Path && !(b.Stray && b.BundleID == p.BundleID) {
			out = append(out, b)
		}
	}
	for _, b := range c.Others {
		// A copy on a disk image or in Downloads is not a second installation.
		if b.BundleID != p.BundleID && !p.houses(b) {
			out = append(out, b)
		}
	}
	return out
}

// houses reports whether an app lives in a folder of p's own. Several apps
// download a second app into their data, and often under the same name; that
// one is a part, and must not cast doubt on the folder it is in.
func (p *Profile) houses(b *App) bool {
	for d := filepath.Dir(b.Path); len(d) > 1; d = filepath.Dir(d) {
		if d == p.Path || p.named(filepath.Base(d)) {
			return true
		}
	}
	return false
}

type scanner struct {
	env     *Env
	ctx     context.Context
	p       *Profile
	c       *Catalog
	locs    []location
	names   map[string]bool
	groups  map[string]bool
	said    map[string]bool // folders the app's own code mentions
	rivals  []*App
	found   map[string]*Finding
	kept    []Kept
	looked  int
	blocked map[string]bool // folders macOS would not open
	shared  *shared
	asked   string // the last question to Spotlight
	tell    func(Progress)
	at      Progress
}

func (s *scanner) step(text string) {
	s.at.Step++
	s.at.Part = float64(s.at.Step) / float64(s.at.Steps+1)
	s.at.Text, s.at.Found, s.at.Looked = text, len(s.found), s.looked
	if s.tell != nil {
		s.tell(s.at)
	}
}

// Scan lists an installed app and everything on disk that can be traced to it.
func (e *Env) Scan(ctx context.Context, c *Catalog, a *App, tell func(Progress)) (*Report, error) {
	return e.scan(ctx, c, a, e.newShared(), tell)
}

func (e *Env) scan(ctx context.Context, c *Catalog, a *App, h *shared, tell func(Progress)) (*Report, error) {
	r, err := e.scanProfile(ctx, c, a.profile(), h, tell)
	if err != nil {
		return nil, err
	}
	if a.sysext {
		r.Warnings = append(r.Warnings, "This app installs a system extension. macOS switches it off when the app goes, and may ask you to approve that. If the developer ships an uninstaller, run it first.")
	}
	r.Warnings = append(r.Warnings, e.reliance(c, a)...)
	return r, nil
}

// ScanProfile searches for an app that may already be gone. It repeats until a
// pass teaches it nothing new: a helper found in one place often reveals an
// identifier used in another.
func (e *Env) ScanProfile(ctx context.Context, c *Catalog, p *Profile, tell func(Progress)) (*Report, error) {
	return e.scanProfile(ctx, c, p, e.newShared(), tell)
}

func (e *Env) scanProfile(ctx context.Context, c *Catalog, p *Profile, h *shared, tell func(Progress)) (*Report, error) {
	start := time.Now()
	s := &scanner{env: e, shared: h, ctx: ctx, p: p, c: c, locs: e.locations(), rivals: c.rivals(p), found: map[string]*Finding{}, blocked: map[string]bool{}, tell: tell}
	s.at.Steps = 9

	s.step("Reading what the app says about itself")
	if exists(p.Path) {
		p.harvest(ctx)
	}
	s.prepare()

	s.step("Checking which files it has open")
	s.openFiles()

	for pass := 0; pass < 4 && ctx.Err() == nil; pass++ {
		if pass == 0 {
			s.step("Looking through every Library folder")
		}
		known := len(p.IDs) + len(p.Packages)
		for _, l := range s.locs {
			entries := s.list(l.dir)
			for _, en := range entries {
				s.consider(l, en.Name())
			}
		}
		s.linkedHelpers()
		if pass == 0 {
			s.step("Reading installer receipts")
		}
		s.receipts()
		if pass == 0 {
			s.step("Following links, commands and browser connections")
		}
		s.commandLinks()
		s.homebrew()
		s.dotFolders()
		s.copies()
		if pass == 0 {
			s.step("Searching deeper for its identifiers")
		}
		s.everywhere()
		if pass == 0 {
			s.step("Asking Spotlight and checking your own folders")
		}
		s.spotlight()
		s.personal()
		if pass == 0 {
			s.step("Looking inside what was found")
		}
		s.learn()
		if len(p.IDs)+len(p.Packages) == known {
			break
		}
	}
	s.leftAlone()
	secrets := s.secrets()

	s.step("Comparing with your other apps and measuring")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	r := &Report{Profile: p, Findings: []Finding{}, Kept: append([]Kept{}, s.kept...), Secrets: secrets, Warnings: []string{}}
	if h.deepCut {
		r.Warnings = append(r.Warnings, "This Mac has so many files that the deep search stopped early. The usual places were all checked.")
	}
	for _, f := range s.withoutOverlaps() {
		if e.permitted(f.Path, p, false) == nil && exists(f.Path) {
			r.Findings = append(r.Findings, *f)
		}
	}
	if exists(p.Path) && !inside(p.Path, e.trash()) {
		r.Findings = append(r.Findings, Finding{Path: p.Path, Category: CatApp, Confidence: Certain, Reason: "The app itself", Selected: true})
	}
	e.finish(r.Findings)
	r.Hidden = s.hidden()
	p.Own = s.unclaimed()
	r.Looked, r.Seconds = s.looked, time.Since(start).Seconds()
	return r, nil
}

func (s *scanner) prepare() {
	s.names, s.groups, s.said = s.p.folded(), map[string]bool{}, map[string]bool{}
	for _, g := range s.p.Groups {
		s.groups[strings.ToLower(g)] = true
	}
	for _, m := range s.p.Mentions {
		s.said[m] = true
	}
}

// withoutOverlaps drops an item inside another found item, keeping whichever
// has the better evidence.
func (s *scanner) withoutOverlaps() []*Finding {
	paths := make([]string, 0, len(s.found))
	for p := range s.found {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	drop := map[string]bool{}
	for _, p := range paths {
		for up := filepath.Dir(p); len(up) > 1; up = filepath.Dir(up) {
			if parent := s.found[up]; parent != nil && !drop[up] {
				if weight(parent.Confidence) >= weight(s.found[p].Confidence) {
					drop[p] = true
				} else {
					drop[up] = true
				}
			}
		}
	}
	var out []*Finding
	for _, p := range paths {
		if !drop[p] {
			out = append(out, s.found[p])
		}
	}
	return out
}

// finish fills in the facts that do not depend on matching, and orders results.
func (e *Env) finish(fs []Finding) {
	parallel(len(fs), 8, func(i int) {
		f := &fs[i]
		f.Size = DiskUsage(f.Path)
		f.Admin = e.needsAdmin(f.Path)
		f.Display = e.Pretty(f.Path)
		if f.Note == "" && holdsDocuments(f.Path) {
			f.Note = "Contains documents you may have created"
		}
	})
	rank := map[Category]int{CatApp: 0, CatData: 1, CatSettings: 2, CatCache: 3, CatLogs: 4, CatBackground: 5, CatPlugin: 6, CatOther: 7}
	sort.SliceStable(fs, func(i, j int) bool {
		if a, b := rank[fs[i].Category], rank[fs[j].Category]; a != b {
			return a < b
		}
		if fs[i].Size != fs[j].Size {
			return fs[i].Size > fs[j].Size
		}
		return fs[i].Path < fs[j].Path
	})
}

func (e *Env) Pretty(p string) string {
	if inside(p, e.Home) {
		return "~" + strings.TrimPrefix(p, e.Home)
	}
	if e.Root != "/" {
		return strings.TrimPrefix(p, e.Root)
	}
	return p
}

// holdsDocuments spots sandboxed apps that keep the user's own files inside
// their container, where they are easily forgotten.
func holdsDocuments(p string) bool {
	d := filepath.Join(p, "Data", "Documents")
	if !isDir(d) {
		return false
	}
	entries, _ := os.ReadDir(d)
	for _, en := range entries {
		if !strings.HasPrefix(en.Name(), ".") {
			return true
		}
	}
	return false
}

func (s *scanner) add(path string, cat Category, conf Confidence, reason, note string) *Finding {
	if s.p.Typed {
		conf = Possible
	}
	if old := s.found[path]; old != nil && weight(old.Confidence) >= weight(conf) {
		return old
	}
	f := &Finding{Path: path, Category: cat, Confidence: conf, Reason: reason, Note: note, Selected: conf != Possible}
	s.found[path] = f
	return f
}

func weight(c Confidence) int { return map[Confidence]int{Possible: 0, Likely: 1, Certain: 2}[c] }

func (s *scanner) consider(l location, name string) {
	path := filepath.Join(l.dir, name)
	ident := identity(name)
	if l.sandbox {
		if id := containerIdentity(path, name); id != "" {
			ident = strings.ToLower(id)
		}
	}
	if untouchable[strings.ToLower(name)] || (strings.HasPrefix(ident, "com.apple.") && !s.p.Apple) {
		return
	}
	if l.launchd && s.launchItem(l, path) {
		return
	}
	if l.pointer && s.pointsHere(path) {
		s.add(path, l.cat, Certain, "Points into the app", "")
		return
	}
	if filepath.Base(l.dir) == "DiagnosticReports" {
		s.crashReport(l, path, name)
		return
	}
	if l.sandbox && s.groups[ident] {
		if other := s.sharedGroup(ident); other != "" {
			s.add(path, l.cat, Possible, "Shared storage declared in the app's signature", "Also used by "+other)
		} else {
			s.add(path, l.cat, Certain, "Shared storage declared in the app's signature", "")
		}
		return
	}
	if s.byID(l, path, ident) {
		return
	}
	if l.bundles && isDir(path) { // plug-ins are often named freely but carry an identifier
		var in infoPlist
		if readPlist(filepath.Join(path, "Contents", "Info.plist"), &in) == nil && in.ID != "" && s.byID(l, path, strings.ToLower(in.ID)) {
			return
		}
	}
	for _, f := range s.p.Folders {
		if strings.EqualFold(f, name) && l.names {
			s.add(path, l.cat, Certain, "Named in the app's updater settings", "")
			return
		}
	}

	if l.names && !s.p.Apple {
		s.byName(l, path, name, "")
		if l.vendors && s.isVendorFolder(name) && isDir(path) {
			kids := s.list(path)
			for _, k := range kids {
				kp := filepath.Join(path, k.Name())
				if !s.byID(l, kp, identity(k.Name())) {
					s.byName(l, kp, k.Name(), name)
				}
			}
		}
	}

	// Files from the same developer, when nothing else of theirs is installed.
	if v := vendorOf(s.p.BundleID); v != "" && !s.p.Apple && strings.HasPrefix(ident, v+".") && s.found[path] == nil {
		if s.vendorHasOthers(v) {
			return
		}
		s.add(path, l.cat, Possible, "From the same developer, who has no other app installed here", "").label = s.labelFor(l, path)
	}
	if s.p.Typed && s.found[path] == nil {
		s.guess(l, path, ident)
	}
}

func (s *scanner) vendorHasOthers(v string) bool {
	for _, r := range s.rivals {
		for _, id := range r.ids() {
			if strings.HasPrefix(strings.ToLower(id), v+".") {
				return true
			}
		}
	}
	return false
}

// byID settles files named with an identifier. It returns true when one of
// the app's identifiers matched, even if another app has the better claim.
func (s *scanner) byID(l location, path, ident string) bool {
	kind, id := bestID(ident, s.p.IDs)
	if kind == noMatch {
		return false
	}
	other, stronger := s.rivalID(ident, id)
	if stronger {
		return true
	}
	reason := "Named with the app's identifier"
	if !strings.EqualFold(id, s.p.BundleID) {
		reason = "Belongs to a component of the app (" + id + ")"
	}
	if other != "" {
		s.add(path, l.cat, Possible, reason, "Also used by "+other)
		return true
	}
	s.add(path, l.cat, Certain, reason, "").label = s.labelFor(l, path)
	return true
}

// guess connects identifiers to a typed name: "slack" to com.tinyspeck.slackmacgap.
func (s *scanner) guess(l location, path, ident string) {
	for strings.HasPrefix(ident, "group.") || teamPrefix.MatchString(ident) {
		if strings.HasPrefix(ident, "group.") {
			ident = ident[6:]
		} else {
			ident = ident[11:]
		}
	}
	q := fold(s.p.Name)
	if len(q) < 3 || !reverseDNS.MatchString(ident) || foreignID(ident) {
		return
	}
	parts := strings.SplitN(ident, ".", 4)
	if !(fold(parts[1]) == q || (len(q) >= 4 && strings.Contains(fold(parts[2]), q)) || fold(parts[2]) == q) {
		return
	}
	for _, r := range s.rivals {
		if kind, _ := bestID(ident, r.ids()); kind != noMatch {
			return
		}
	}
	s.add(path, l.cat, Possible, "Its identifier contains the name you entered", "").label = s.labelFor(l, path)
	s.p.learn(strings.Join(parts[:3], "."))
}

// rivalID reports another app with an equal claim, or whether one has a
// stronger claim: "com.acme.edit.pro" belongs to Edit Pro, not to Edit.
func (s *scanner) rivalID(ident, mine string) (equal string, stronger bool) {
	for _, r := range s.rivals {
		kind, id := bestID(ident, r.ids())
		if kind == noMatch {
			continue
		}
		if len(id) > len(mine) {
			return "", true
		}
		if len(id) == len(mine) && equal == "" {
			equal = r.Name
		}
	}
	return equal, false
}

func (s *scanner) sharedGroup(group string) string {
	for _, r := range s.rivals {
		for _, g := range r.groups {
			if strings.EqualFold(g, group) {
				return r.Name
			}
		}
	}
	return ""
}

func (s *scanner) isVendorFolder(name string) bool {
	v := vendorWord(s.p.BundleID)
	return v != "" && fold(name) == v
}

var versionSuffix = regexp.MustCompile(`[\s_-]*v?\d+([._]\d+)*$`)

// byName accepts only whole names, with or without a version number after
// them. Matching parts of words is what makes other cleaners delete things
// that merely sound alike.
func (s *scanner) byName(l location, path, name, vendor string) {
	plain := strings.TrimSuffix(name, ".plist")
	if ext := filepath.Ext(name); l.receipts && ext != "" {
		plain = strings.TrimSuffix(name, ext)
	}
	f, versioned := fold(plain), false
	for _, r := range s.rivals {
		if !s.names[f] && r.folded()[f] {
			return // someone else's exact name, such as "Photo 2" next to "Photo"
		}
	}
	if !s.names[f] {
		if g := fold(versionSuffix.ReplaceAllString(plain, "")); g != f && s.names[g] {
			f, versioned = g, true
		} else {
			s.bySaying(l, path, name, vendor)
			return
		}
	}
	if vendor == "" && s.isVendorFolder(name) {
		// The folder is named for the developer as well as the app ("Zoom").
		if v := vendorOf(s.p.BundleID); s.vendorHasOthers(v) {
			s.add(path, l.cat, Possible, "Named after the app and its developer", "The developer's other apps may use it too")
			return
		}
	}
	for _, r := range s.rivals {
		if r.folded()[f] && (vendor == "" || vendorOf(r.BundleID) == vendorOf(s.p.BundleID)) {
			s.add(path, l.cat, Possible, "Has the app's name", "May also be used by "+r.Name)
			return
		}
	}
	reason := "Has exactly the app's name"
	if versioned {
		reason = "Has the app's name and a version number"
	}
	switch {
	case vendor != "":
		s.add(path, l.cat, Likely, reason+", inside its developer's folder", "")
	case distinctive(f):
		s.add(path, l.cat, Likely, reason, "")
	default:
		s.add(path, l.cat, Possible, reason+", but the name is a common word", "")
	}
}

// bySaying uses folder names found in the app's own code. Apps also mention
// other apps' folders, to import from them, so this alone never selects.
func (s *scanner) bySaying(l location, path, name, vendor string) {
	key := filepath.Base(l.dir) + "/"
	if vendor != "" {
		key += vendor + "/"
	}
	key = strings.ToLower(key + name)
	if !s.said[key] && !s.said[key+"/"] {
		return
	}
	f := fold(name)
	for _, r := range s.rivals {
		if r.folded()[f] || vendorWord(r.BundleID) == f {
			return
		}
	}
	for n := range s.names {
		if distinctive(n) && (strings.HasPrefix(f, n) || (distinctive(f) && strings.HasPrefix(n, f))) {
			s.add(path, l.cat, Likely, "The app's own code uses this folder, and the name fits", "")
			return
		}
	}
	if !s.said[key] {
		return // only a folder inside it was mentioned, as in "Google/Chrome"
	}
	s.add(path, l.cat, Possible, "The app's own code mentions this folder", "It may belong to another app that this one works with")
}

var uuidName = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)

// containerIdentity resolves the UUID-named containers that iPhone and iPad
// apps use on Apple silicon to the identifier of their owner.
func containerIdentity(path, name string) string {
	if !uuidName.MatchString(name) {
		return ""
	}
	var meta struct {
		ID string `plist:"MCMMetadataIdentifier"`
	}
	if readPlist(filepath.Join(path, ".com.apple.containermanagerd.metadata.plist"), &meta) != nil {
		return ""
	}
	return meta.ID
}

type launchJob struct {
	Label   string `plist:"Label"`
	Program string `plist:"Program"`
	Args    []any  `plist:"ProgramArguments"`
}

func readJob(path string) (launchJob, bool) {
	var j launchJob
	if !strings.HasSuffix(strings.ToLower(path), ".plist") || readPlist(path, &j) != nil {
		return j, false
	}
	if j.Program == "" && len(j.Args) > 0 {
		j.Program, _ = j.Args[0].(string)
	}
	return j, true
}

func (s *scanner) labelFor(l location, path string) string {
	if !l.launchd {
		return ""
	}
	j, _ := readJob(path)
	return j.Label
}

// launchItem decides on background jobs by what they run. It returns true
// when the question is settled.
func (s *scanner) launchItem(l location, path string) bool {
	j, ok := readJob(path)
	if !ok {
		return false
	}
	if strings.HasPrefix(strings.ToLower(j.Label), "com.apple.") {
		return true
	}
	for _, a := range append([]any{j.Program}, j.Args...) {
		arg, _ := a.(string)
		if s.p.Path != "" && inside(arg, s.p.Path) {
			s.add(path, l.cat, Certain, "Starts a program inside the app", "").label = j.Label
			return true
		}
		for dir, f := range s.found { // or one the app installed elsewhere
			if f.Confidence == Certain && inside(arg, dir) && isDir(dir) {
				s.add(path, l.cat, Certain, "Starts a program the app installed", "").label = j.Label
				return true
			}
		}
	}
	for _, r := range s.rivals {
		if inside(j.Program, r.Path) {
			return true
		}
	}
	return false
}

// pointsHere reads small files that register a program with something else:
// browser connections and additions to the terminal's search path.
func (s *scanner) pointsHere(path string) bool {
	if s.p.Path == "" {
		return false
	}
	text := string(small(path))
	return strings.Contains(text, s.p.Path+"/") || strings.Contains(text, strings.ReplaceAll(s.p.Path, "/", `\/`)+`\/`)
}

// linkedHelpers adds the privileged tools that the app's daemons run.
func (s *scanner) linkedHelpers() {
	tools := s.env.P("/Library/PrivilegedHelperTools")
	for path, f := range s.found {
		if f.label == "" || f.Confidence != Certain {
			continue
		}
		if j, ok := readJob(path); ok && filepath.Dir(j.Program) == tools && exists(j.Program) {
			s.add(j.Program, CatBackground, Certain, "Run by the app's background service", "")
		}
	}
}

var reportName = regexp.MustCompile(`^(.+?)[-_]\d{4}-\d{2}-\d{2}`)

func (s *scanner) crashReport(l location, path, name string) {
	m := reportName.FindStringSubmatch(name)
	if m == nil {
		return
	}
	if id := reportBundleID(path); id != "" {
		if kind, mine := bestID(strings.ToLower(id), s.p.IDs); kind != noMatch {
			if other, stronger := s.rivalID(strings.ToLower(id), mine); other == "" && !stronger {
				s.add(path, l.cat, Certain, "Crash report recorded for this app", "")
			}
		}
		return
	}
	if f := fold(m[1]); s.names[f] && distinctive(f) {
		s.add(path, l.cat, Likely, "Crash report with the app's name", "")
	}
}

func reportBundleID(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(f, 64<<10).ReadSlice('\n')
	var head struct {
		ID string `json:"bundleID"`
	}
	json.Unmarshal(line, &head)
	return head.ID
}

// openFiles asks a running app which files it is writing to right now.
func (s *scanner) openFiles() {
	if s.p.Path == "" || s.p.Apple {
		return
	}
	var pids []string
	for _, pr := range processesIn([]string{s.p.Path}, s.env.processes()) {
		pids = append(pids, itoa(pr.pid))
	}
	if len(pids) == 0 {
		return
	}
	// lsof exits with an error when any single file cannot be described.
	out, _ := s.env.Run("/usr/sbin/lsof", "-nPw", "-F", "fan", "-p", strings.Join(pids, ","))
	writing := false
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'f':
			writing = false
		case 'a':
			writing = line[1:] == "w" || line[1:] == "u"
		case 'n':
			if writing {
				s.openFile(line[1:])
			}
		}
	}
}

func (s *scanner) openFile(file string) {
	for _, l := range s.locs {
		if !l.names || !inside(file, l.dir) {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(file, l.dir+"/"), "/")
		name := parts[0]
		if untouchable[strings.ToLower(name)] || strings.HasPrefix(strings.ToLower(name), "com.apple.") || len(parts) < 2 {
			return
		}
		if l.vendors && s.isVendorFolder(name) {
			if len(parts) < 3 {
				return
			}
			name = filepath.Join(name, parts[1])
		}
		f := fold(filepath.Base(name))
		for _, r := range s.rivals {
			if kind, _ := bestID(identity(filepath.Base(name)), r.ids()); kind != noMatch || r.folded()[f] || vendorWord(r.BundleID) == f {
				return
			}
		}
		s.add(filepath.Join(l.dir, name), l.cat, Likely, "The app is writing to it right now", "")
		return
	}
}

// commandLinks finds terminal commands that point into the app.
func (s *scanner) commandLinks() {
	if s.p.Path == "" {
		return
	}
	for _, d := range s.env.binDirs() {
		entries := s.list(d)
		for _, en := range entries {
			p := filepath.Join(d, en.Name())
			if en.Type()&os.ModeSymlink != 0 {
				if linkTarget(p, s.p.Path) {
					s.add(p, CatOther, Certain, "Terminal command that opens the app", "")
				}
			} else if en.Type().IsRegular() && startsApp(p) && s.pointsHere(p) {
				s.add(p, CatOther, Certain, "Terminal command that opens the app", "")
			}
		}
	}
}

func linkTarget(link, appPath string) bool {
	t, err := os.Readlink(link)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(link), t)
	}
	t = filepath.Clean(t)
	return t == appPath || inside(t, appPath)
}

// homebrew finds the cask record, so brew does not think the app still exists.
func (s *scanner) homebrew() {
	if s.p.Path == "" {
		return
	}
	for _, room := range s.env.caskrooms() {
		links, _ := filepath.Glob(filepath.Join(room, "*", "*", "*.app"))
		for _, l := range links {
			if linkTarget(l, s.p.Path) {
				s.add(filepath.Dir(filepath.Dir(l)), CatOther, Certain, "Homebrew's record of installing the app", "")
				s.brewed(filepath.Base(filepath.Dir(filepath.Dir(l))))
			}
		}
	}
}

// brewed finds the installers of an app that Homebrew keeps after using them.
func (s *scanner) brewed(cask string) {
	kept := s.env.Lib("Caches", "Homebrew")
	entries, _ := s.env.ReadDir(filepath.Join(kept, "Cask"))
	for _, en := range entries {
		if !strings.HasPrefix(en.Name(), cask+"--") {
			continue
		}
		p := filepath.Join(kept, "Cask", en.Name())
		if to, err := os.Readlink(p); err == nil {
			if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(p), to)
			}
			if filepath.Dir(to) == filepath.Join(kept, "downloads") && exists(to) {
				s.add(to, CatCache, Certain, "The installer that Homebrew downloaded for the app", "")
			}
		}
		s.add(p, CatCache, Certain, "The installer that Homebrew downloaded for the app", "")
	}
}

func (s *scanner) dotFolders() {
	if s.p.Apple {
		return
	}
	names := map[string]bool{}
	for n := range s.names {
		names[n] = true
	}
	if id := s.p.BundleID; id != "" {
		names[fold(id[strings.LastIndex(id, ".")+1:])] = true
	}
	for i, d := range s.env.dotDirs() {
		entries := s.list(d)
		for _, en := range entries {
			n := en.Name()
			if i == 0 && !strings.HasPrefix(n, ".") {
				continue
			}
			p := filepath.Join(d, n)
			if kind, _ := bestID(identity(strings.TrimPrefix(n, ".")), s.p.IDs); kind != noMatch {
				s.add(p, CatOther, Certain, "Named with the app's identifier", "")
			} else if f := fold(n); names[f] && distinctive(f) {
				s.add(p, CatOther, Possible, "Hidden folder with the app's name", "Command-line tools may use it too")
			}
		}
	}
}

var installerWords = regexp.MustCompile(`(?i)(mac ?os|osx|mac|darwin|universal|arm64|aarch64|apple ?silicon|x86_64|x64|intel|installer|install|setup|latest|stable|release|\d+|v|\W|_)+$`)

// copies finds second copies of the app and the installer it came from.
func (s *scanner) copies() {
	for _, o := range append(append([]*App{}, s.c.Others...), s.c.Apps...) {
		if s.p.BundleID != "" && o.Path != s.p.Path && strings.EqualFold(o.BundleID, s.p.BundleID) {
			s.add(o.Path, CatOther, Possible, "Another copy of the app", "")
		}
	}
	downloads := filepath.Join(s.env.Home, "Downloads")
	if s.p.Apple || !s.env.FullDiskAccess() {
		return // looking there would make macOS interrupt with a question
	}
	entries := s.list(downloads)
	for _, en := range entries {
		if n := en.Name(); isInstaller(n) {
			plain := strings.TrimSuffix(n, filepath.Ext(n))
			if f := fold(installerWords.ReplaceAllString(plain, "")); s.names[f] && distinctive(f) {
				s.add(filepath.Join(downloads, n), CatOther, Possible, "Looks like the app's installer", "")
			}
		}
	}
}

// receipts uses the records of .pkg installers to find plug-ins and drivers
// placed alongside the app, and the records themselves.
func (s *scanner) receipts() {
	if s.p.Apple || s.p.Store {
		return
	}
	pkgs := map[string]bool{}
	for _, p := range s.p.Packages {
		pkgs[p] = true
	}
	if s.p.Path != "" {
		if out, err := s.env.Run("/usr/sbin/pkgutil", "--file-info", s.p.Path); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if pkg, ok := strings.CutPrefix(line, "pkgid: "); ok {
					pkgs[strings.TrimSpace(pkg)] = true
				}
			}
		}
	}
	for _, pkg := range s.shared.packages() {
		if kind, id := bestID(strings.ToLower(pkg), s.p.IDs); kind != noMatch {
			if other, stronger := s.rivalID(strings.ToLower(pkg), id); other == "" && !stronger {
				pkgs[pkg] = true
			}
		}
	}
	s.p.Packages = nil
	for _, pkg := range keys(pkgs) {
		if !strings.HasPrefix(pkg, "com.apple.") {
			s.p.Packages = append(s.p.Packages, pkg)
			s.receipt(pkg)
		}
	}
}

// runsApp reports whether a background job starts something of the app.
func (s *scanner) runsApp(l location, p string) bool {
	j, ok := readJob(p)
	return l.launchd && ok && ((s.p.Path != "" && inside(j.Program, s.p.Path)) || s.covered(j.Program))
}

// vendorOnly reports whether a file carries the name of the app's developer,
// who has nothing else installed that could need it.
func (s *scanner) vendorOnly(p string) bool {
	v, word := vendorOf(s.p.BundleID), vendorWord(s.p.BundleID)
	if v == "" || len(word) < 4 || s.vendorHasOthers(v) {
		return false
	}
	base := filepath.Base(p)
	return strings.HasPrefix(fold(base), word) || vendorOf(identity(base)) == v
}

func (s *scanner) receipt(pkg string) {
	base := "/"
	if info, err := s.env.Run("/usr/sbin/pkgutil", "--pkg-info", pkg); err == nil {
		for _, line := range strings.Split(string(info), "\n") {
			if loc, ok := strings.CutPrefix(line, "location: "); ok {
				base = filepath.Join("/", strings.TrimSpace(loc))
			}
		}
	}
	files, err := s.env.Run("/usr/sbin/pkgutil", "--files", pkg)
	if err != nil {
		return
	}
	places := map[string]location{}
	for _, l := range s.locs {
		if l.receipts || l.launchd || filepath.Base(l.dir) == "PrivilegedHelperTools" {
			places[l.dir] = l
		}
	}
	shared := ""
	for _, f := range strings.Split(string(files), "\n") {
		if f == "" {
			continue
		}
		p := s.env.P(filepath.Join(base, f))
		s.looked++
		for _, r := range s.rivals {
			if p == r.Path {
				shared = r.Name // one installer, several apps
			}
		}
		if l, ok := places[filepath.Dir(p)]; ok && exists(p) {
			if filepath.Base(l.dir) == "Fonts" {
				s.add(p, l.cat, Possible, "Placed by the app's installer ("+pkg+")", "Your documents may use this font")
				continue
			}
			reason := "Placed by the app's installer (" + pkg + ")"
			switch kind, _ := bestID(identity(filepath.Base(p)), s.p.IDs); {
			case kind == noMatch && !s.p.named(filepath.Base(p)) && !s.p.named(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))) && !s.runsApp(l, p) && !s.vendorOnly(p):
				// Installers also place things that other software shares.
				s.add(p, l.cat, Possible, reason, "Its name does not mention the app, so other software may need it").label = s.labelFor(l, p)
			default:
				s.add(p, l.cat, Likely, reason, "").label = s.labelFor(l, p)
			}
		}
	}
	for _, ext := range []string{".bom", ".plist"} {
		p := filepath.Join(s.env.receiptDir(), pkg+ext)
		if !exists(p) {
			continue
		}
		if shared != "" {
			s.add(p, CatOther, Possible, "Record left by the app's installer", "The same installer also placed "+shared)
		} else {
			s.add(p, CatOther, Certain, "Record left by the app's installer", "")
		}
	}
}

// everywhere goes through what the deep walk found, at any depth, for names
// that contain one of the app's identifiers.
func (s *scanner) everywhere() {
	var ids []string
	for _, id := range s.p.IDs {
		if strings.Count(id, ".") >= 2 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	entries := s.shared.walk(s.ctx)
	for _, p := range s.shared.blocked {
		s.blocked[p] = true
	}
	if s.asked == "" { // count once, not in every pass
		s.looked += s.shared.deepSeen
	}
	others, within := map[string]bool{}, ""
	for i := range entries {
		en := &entries[i]
		if within != "" && inside(en.path, within) {
			continue
		}
		if en.depth > 0 || en.dir {
			other, known := others[en.top]
			if !known {
				other = s.ownedByOther(en.top)
				others[en.top] = other
			}
			if other {
				continue
			}
		}
		if s.covered(en.path) {
			within = en.path
			continue
		}
		kind, id := bestID(en.ident, ids)
		if kind == noMatch {
			continue
		}
		within = en.path
		other, stronger := s.rivalID(en.ident, id)
		if stronger {
			continue
		}
		where, conf, note := "", Certain, ""
		if en.depth > 0 {
			where, conf = ", inside "+filepath.Dir(strings.TrimPrefix(en.path, en.root+"/")), Likely
		}
		if other != "" {
			conf, note = Possible, "Also used by "+other
		}
		s.add(en.path, deepCategory(en.root), conf, "Named with the app's identifier"+where, note)
	}
}

func deepCategory(root string) Category {
	switch filepath.Base(root) {
	case "Caches", ".cache":
		return CatCache
	case "Logs", "log":
		return CatLogs
	case "Preferences":
		return CatSettings
	case "Application Support":
		return CatData
	}
	return CatOther
}

// ownedByOther keeps the deep search out of other apps' data, where our
// identifier only shows that the other app knows about this one.
func (s *scanner) ownedByOther(name string) bool {
	ident, f := identity(name), fold(name)
	for _, r := range s.rivals {
		if kind, _ := bestID(ident, r.ids()); kind != noMatch {
			mine, _ := bestID(ident, s.p.IDs)
			return mine == noMatch
		}
		if r.folded()[f] && !s.names[f] && !s.isVendorFolder(name) {
			return true
		}
	}
	return false
}

// learn reads the programs inside certain finds for identifiers that the app
// bundle itself never mentioned.
func (s *scanner) learn() {
	if s.p.Apple {
		return
	}
	for path, f := range s.found {
		if weight(f.Confidence) < weight(Likely) || !isDir(path) {
			continue
		}
		switch f.Category {
		case CatData, CatBackground, CatPlugin:
		default:
			continue
		}
		for _, id := range bundlesInside(path) {
			kind, _ := bestID(strings.ToLower(id), s.p.IDs)
			if kind != noMatch {
				continue
			}
			claimed := false
			for _, r := range s.rivals {
				if k, _ := bestID(strings.ToLower(id), r.ids()); k != noMatch {
					claimed = true
				}
			}
			// Only the same developer's: apps also download other people's tools.
			if v := vendorOf(id); !claimed && v != "" && v == vendorOf(s.p.BundleID) {
				s.p.learn(id)
			}
		}
	}
}

// leftAlone reports related things that must not be removed for the user.
func (s *scanner) leftAlone() {
	for _, c := range unique(s.p.Clouds) {
		dir := s.env.Lib("Mobile Documents", strings.ReplaceAll(c, ".", "~"))
		if exists(dir) {
			s.kept = append(s.kept, Kept{s.env.Pretty(dir), "Documents in iCloud. Removing them here would delete them from all your devices."})
		}
	}
	entries := s.list(s.env.Lib("CloudStorage"))
	for _, en := range entries {
		name, _, _ := strings.Cut(en.Name(), "-")
		if f := fold(name); s.names[f] && distinctive(f) {
			s.kept = append(s.kept, Kept{s.env.Pretty(s.env.Lib("CloudStorage", en.Name())), "Your files, synced by the app. Move out anything you want to keep on this Mac."})
		}
	}
	if s.p.Path == "" {
		return
	}
	for _, n := range []string{".zshrc", ".zprofile", ".zshenv", ".bash_profile", ".bashrc", ".profile", ".config/fish/config.fish"} {
		file := filepath.Join(s.env.Home, n)
		if strings.Contains(string(small(file)), s.p.Path+"/") {
			s.kept = append(s.kept, Kept{s.env.Pretty(file), "Has a line that refers to the app. Delete that line yourself if you no longer want it."})
		}
	}
	if out, err := s.env.Run("/usr/bin/crontab", "-l"); err == nil && strings.Contains(string(out), s.p.Path+"/") {
		s.kept = append(s.kept, Kept{"Scheduled command (crontab)", "Runs something inside the app. Type “crontab -e” in Terminal to remove it."})
	}
}

var keychainField = regexp.MustCompile(`^\s+"(svce|acct)"<blob>="(.*)"$`)

// secrets lists passwords the app saved.
func (s *scanner) secrets() []Secret {
	out := []Secret{}
	if s.p.Apple || s.p.Typed {
		return out
	}
	for _, sec := range s.shared.passwords() {
		if s.ownsSecret(sec.Service) {
			out = append(out, sec)
		}
	}
	return out
}

func (s *scanner) ownsSecret(service string) bool {
	low := strings.ToLower(service)
	if strings.HasPrefix(low, "com.apple.") {
		return false
	}
	if kind, id := bestID(low, s.p.IDs); kind != noMatch {
		other, stronger := s.rivalID(low, id)
		return other == "" && !stronger
	}
	f := fold(strings.TrimSuffix(low, " safe storage"))
	if !s.names[f] || !distinctive(f) {
		return false
	}
	for _, r := range s.rivals {
		if r.folded()[f] {
			return false
		}
	}
	return true
}
