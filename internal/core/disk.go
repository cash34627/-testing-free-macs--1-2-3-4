package core

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"howett.net/plist"
)

// Volume is the whole startup disk.
type Volume struct {
	Total  int64 `json:"total"`
	Free   int64 `json:"free"`
	System int64 `json:"system"` // macOS itself, on volumes nobody can write to
	// Spare is what macOS frees by itself as soon as something needs it.
	// Finder and System Settings count it as available.
	Spare int64 `json:"spare"`
	// Parts tells the pieces of System apart, by their role.
	Parts map[string]int64 `json:"parts"`
	OS    string           `json:"os"` // such as "macOS 26.2"
	// Snapshots is how many copies of the disk Time Machine keeps on it. They
	// hold on to deleted files until macOS needs the space, or for a day.
	Snapshots int `json:"snapshots"`
}

func (e *Env) Volume() (v Volume) {
	data := e.P("/System/Volumes/Data")
	if !exists(data) {
		data = e.Root
	}
	v.Total, v.Free = e.Space(data)
	v.Parts, v.OS = map[string]int64{}, e.Mac().OS
	if out, err := e.Run(e.Exe, "__available", e.Home); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil && n > v.Free && n < v.Total {
			v.Spare = n - v.Free
		}
	}
	if out, err := e.Run("/usr/bin/tmutil", "listlocalsnapshots", "/"); err == nil {
		v.Snapshots = strings.Count(string(out), "com.apple.TimeMachine")
	}
	var info struct {
		Container string `plist:"APFSContainerReference"`
	}
	out, err := e.Run("/usr/sbin/diskutil", "info", "-plist", data)
	if err != nil {
		return v
	}
	if _, err := plist.Unmarshal(out, &info); err != nil || info.Container == "" {
		return v
	}
	var list struct {
		Containers []struct {
			Volumes []struct {
				Roles []string `plist:"Roles"`
				Used  int64    `plist:"CapacityInUse"`
			} `plist:"Volumes"`
		} `plist:"Containers"`
	}
	if out, err = e.Run("/usr/sbin/diskutil", "apfs", "list", "-plist", info.Container); err != nil {
		return v
	}
	if _, err := plist.Unmarshal(out, &list); err != nil {
		return v
	}
	for _, c := range list.Containers {
		for _, vol := range c.Volumes {
			for _, role := range vol.Roles {
				switch role {
				case "System", "Preboot", "Recovery", "VM", "Update":
					v.System += vol.Used
					v.Parts[role] += vol.Used
				}
			}
		}
	}
	return v
}

// Node is a file or folder on the storage map. Small things are folded into
// their parent, which keeps a disk with millions of files in little memory.
type Node struct {
	Name  string
	Size  int64
	Files int
	Dir   bool
	Used  time.Time // last change
	Kids  []*Node
}

const (
	smallest  = 1 << 20   // worth its own place on the map
	largeFile = 100 << 20 // worth mentioning by itself
)

// DiskMap is a measured startup disk.
type DiskMap struct {
	Root   *Node
	Hidden []string // folders macOS would not open
	Large  []string
	Apps   []string // every app that was come across
	When   time.Time

	env    *Env
	mu     sync.Mutex
	assets map[string]int64 // parts of macOS among the files
}

// bundles are folders that Finder shows as a single file.
var bundleExts = map[string]bool{".app": true, ".photoslibrary": true, ".musiclibrary": true, ".tvlibrary": true, ".fcpbundle": true,
	".imovielibrary": true, ".logicx": true, ".band": true, ".bundle": true, ".framework": true, ".sparsebundle": true, ".xcarchive": true,
	".pvm": true, ".utm": true, ".vmwarevm": true, ".rtfd": true, ".pages": true, ".numbers": true, ".key": true, ".aplibrary": true}

func isBundle(p string) bool {
	ext := strings.ToLower(filepath.Ext(p))
	return bundleExts[ext] && (ext != ".app" || isApp(p))
}

type walker struct {
	env    *Env
	ctx    context.Context
	dev    uint64
	slots  chan struct{}
	files  atomic.Int64
	bytes  atomic.Int64
	mu     sync.Mutex
	links  map[uint64]bool
	hidden []string
	large  []string
	apps   []string
	tell   func(files, bytes int64)
}

// Measure walks everything on the startup disk that is not macOS itself.
func (e *Env) Measure(ctx context.Context, tell func(files, bytes int64)) (*DiskMap, error) {
	w := &walker{env: e, ctx: ctx, slots: make(chan struct{}, 8), links: map[uint64]bool{}, tell: tell}
	home, err := os.Lstat(e.Home)
	if err != nil {
		return nil, err
	}
	if st, ok := home.Sys().(*syscall.Stat_t); ok {
		w.dev = uint64(st.Dev)
	}
	root := &Node{Name: e.Root, Dir: true}
	entries, _ := e.ReadDir(e.Root)
	for _, en := range entries {
		switch en.Name() {
		case "System", "Volumes", "dev", "net", "home", ".vol", ".file", ".nofollow", ".resolve":
			continue
		case "usr": // only this part is not macOS
			if info, err := os.Lstat(e.P("/usr/local")); err == nil {
				if n := w.visit(e.P("/usr/local"), info, false); n != nil {
					root.Kids = append(root.Kids, &Node{Name: "usr", Dir: true, Size: n.Size, Files: n.Files, Kids: []*Node{n}})
				}
			}
			continue
		}
		if info, err := en.Info(); err == nil {
			if n := w.visit(filepath.Join(e.Root, en.Name()), info, false); n != nil {
				root.Kids = append(root.Kids, n)
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	root.sum()
	assets := w.assets()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	sort.Strings(w.apps)
	e.sawApps(w.apps)
	m := &DiskMap{Root: root, assets: assets, Hidden: w.hidden, Large: w.large, Apps: w.apps, When: time.Now(), env: e}
	sort.Strings(m.Hidden)
	return m, nil
}

func (n *Node) sum() {
	n.Size, n.Files = 0, 0
	for _, k := range n.Kids {
		n.Size += k.Size
		n.Files += k.Files
	}
	sort.Slice(n.Kids, func(i, j int) bool { return n.Kids[i].Size > n.Kids[j].Size })
}

func (w *walker) visit(p string, info fs.FileInfo, inBundle bool) *Node {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || uint64(st.Dev) != w.dev || w.ctx.Err() != nil {
		return nil // another disk, or a volume mounted inside a folder
	}
	n := &Node{Name: info.Name(), Size: int64(st.Blocks) * 512, Files: 1, Dir: info.IsDir(), Used: info.ModTime()}
	if !n.Dir {
		if st.Nlink > 1 {
			w.mu.Lock()
			if w.links[uint64(st.Ino)] {
				n.Size = 0
			}
			w.links[uint64(st.Ino)] = true
			w.mu.Unlock()
		}
		w.count(n.Size)
		w.mention(p, n, inBundle)
		return n
	}
	if dataless(info) {
		return n // in iCloud only; looking inside would download it
	}
	entries, err := w.env.ReadDir(p)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		w.mu.Lock()
		w.hidden = append(w.hidden, p)
		w.mu.Unlock()
	}
	bundle := inBundle || isBundle(p)
	if bundle && !inBundle && strings.EqualFold(filepath.Ext(p), ".app") {
		w.mu.Lock()
		w.apps = append(w.apps, p)
		w.mu.Unlock()
	}
	kids := make([]*Node, len(entries))
	var wg sync.WaitGroup
	for i, en := range entries {
		info, err := en.Info()
		if err != nil {
			continue
		}
		child := filepath.Join(p, en.Name())
		if info.IsDir() {
			select {
			case w.slots <- struct{}{}:
				wg.Add(1)
				go func() {
					defer func() { <-w.slots; wg.Done() }()
					kids[i] = w.visit(child, info, bundle)
				}()
				continue
			default: // every helper is busy, so do it here
			}
		}
		kids[i] = w.visit(child, info, bundle)
	}
	wg.Wait()
	for _, k := range kids {
		if k == nil {
			continue
		}
		n.Size += k.Size
		n.Files += k.Files
		if k.Used.After(n.Used) {
			n.Used = k.Used
		}
		if k.Size >= smallest && !bundle {
			n.Kids = append(n.Kids, k)
		}
	}
	sort.Slice(n.Kids, func(i, j int) bool { return n.Kids[i].Size > n.Kids[j].Size })
	if bundle && !inBundle {
		w.mention(p, n, false)
	}
	return n
}

func (w *walker) mention(p string, n *Node, inBundle bool) {
	if n.Size >= largeFile && !inBundle && inside(p, w.env.Home) && !inside(p, w.env.Lib()) {
		w.mu.Lock()
		w.large = append(w.large, p)
		w.mu.Unlock()
	}
}

func (w *walker) count(size int64) {
	files, bytes := w.files.Add(1), w.bytes.Add(size)
	if files%2000 == 0 && w.tell != nil {
		w.tell(files, bytes)
	}
}

// find returns a node with all its parents, outermost first.
func (m *DiskMap) find(p string) []*Node {
	n, path := m.Root, []*Node{m.Root}
	if p == m.env.Root {
		return path
	}
	if !inside(p, m.env.Root) {
		return nil
	}
	for _, part := range strings.Split(strings.TrimPrefix(p, strings.TrimSuffix(m.env.Root, "/")+"/"), "/") {
		var next *Node
		for _, k := range n.Kids {
			if k.Name == part {
				next = k
			}
		}
		if next == nil {
			return nil
		}
		n, path = next, append(path, next)
	}
	return path
}

// Stray lists the apps that were found in places of the person's own.
func (m *DiskMap) Stray() []string { return m.env.seenApps() }

// Size is what something takes up, or nothing if it is not on the map.
func (m *DiskMap) Size(p string) int64 { return m.size(p) }

func (m *DiskMap) size(p string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if path := m.find(p); path != nil {
		return path[len(path)-1].Size
	}
	return 0
}

// Has reports whether something is on the map.
func (m *DiskMap) Has(p string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return p != m.env.Root && filepath.Clean(p) == p && m.find(p) != nil
}

// File describes one thing on the map that is about to be removed.
func (e *Env) File(m *DiskMap, p string) Finding {
	return Finding{Path: p, Display: e.Pretty(p), Category: CatOther, Confidence: Possible, Size: m.size(p), Admin: e.needsAdmin(p)}
}

// Forget takes something that was removed off the map.
func (m *DiskMap) Forget(p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := m.find(p)
	if len(path) < 2 {
		return
	}
	gone := path[len(path)-1]
	size, files := gone.Size, gone.Files
	parent := path[len(path)-2]
	for i, k := range parent.Kids {
		if k == gone {
			parent.Kids = append(parent.Kids[:i:i], parent.Kids[i+1:]...)
			break
		}
	}
	for _, n := range path[:len(path)-1] {
		n.Size -= size
		n.Files -= files
	}
}

// Move accounts for something that went from its place to the Trash.
func (m *DiskMap) Move(from, to string) {
	m.mu.Lock()
	path := m.find(from)
	m.mu.Unlock()
	m.Forget(from)
	if len(path) < 2 || to == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := path[len(path)-1]
	chain := m.find(filepath.Dir(to))
	if chain == nil { // the Trash was too small to be on the map
		up := m.find(filepath.Dir(filepath.Dir(to)))
		if up == nil {
			return
		}
		bin := &Node{Name: filepath.Base(filepath.Dir(to)), Dir: true, Used: time.Now()}
		up[len(up)-1].Kids = append(up[len(up)-1].Kids, bin)
		chain = append(up, bin)
	}
	n.Name = filepath.Base(to)
	last := chain[len(chain)-1]
	last.Kids = append(last.Kids, n)
	for _, c := range chain {
		c.Size += n.Size
		c.Files += n.Files
		sort.Slice(c.Kids, func(i, j int) bool { return c.Kids[i].Size > c.Kids[j].Size })
	}
}

// Entry is one row or tile when looking inside a folder.
type Entry struct {
	Path  string    `json:"path"`
	Name  string    `json:"name"`
	Size  int64     `json:"size"`
	Files int       `json:"files"`
	Open  bool      `json:"open"` // can be looked into
	Used  time.Time `json:"used"`
	Kind  string    `json:"kind"`          // its share of the storage bar
	App   bool      `json:"app,omitempty"` // to be uninstalled, not deleted
	Why   string    `json:"why,omitempty"` // why it can't be removed here
	// Owner is the app that this belongs to, if that is known.
	Owner *Owner `json:"owner,omitempty"`
	Kids  []Tile `json:"kids,omitempty"` // the largest things inside
	Known bool   `json:"known"`          // false while its size is not
}

// Owner names an app by its path.
type Owner struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Fixed bool   `json:"fixed,omitempty"` // can't be uninstalled
}

// Tile is a small preview of something inside an entry.
type Tile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Kind string `json:"kind"`
}

type Folder struct {
	Path    string  `json:"path"`
	Display string  `json:"display"`
	Size    int64   `json:"size"`
	Entries []Entry `json:"entries"`
	Rest    int64   `json:"rest"` // files too small to list
	Owner   *Owner  `json:"owner,omitempty"`
	Trail   []Crumb `json:"trail"`
}

// mainKind is the kind that takes up the most space in a folder.
func (m *DiskMap) mainKind(p string, n *Node, mixed map[string]bool) string {
	sums := map[string]int64{}
	var add func(p string, n *Node)
	add = func(p string, n *Node) {
		if !mixed[p] {
			sums[m.env.kindOf(p)] += n.Size
			return
		}
		for _, k := range n.Kids {
			add(filepath.Join(p, k.Name), k)
		}
	}
	add(p, n)
	best := m.env.kindOf(p)
	for kind, size := range sums {
		if size > sums[best] || size == sums[best] && kind < best {
			best = kind
		}
	}
	return best
}

func (m *DiskMap) entry(p string, n *Node, mixed map[string]bool) Entry {
	en := Entry{Path: p, Name: n.Name, Size: n.Size, Files: n.Files, Open: n.Dir && len(n.Kids) > 0, Used: n.Used, Kind: m.mainKind(p, n, mixed), App: isApp(p)}
	if err := m.env.Removable(p); err != nil {
		en.Why = err.Error()
	}
	for i, k := range n.Kids {
		if i == 14 {
			break
		}
		en.Kids = append(en.Kids, Tile{Name: k.Name, Size: k.Size, Kind: m.mainKind(filepath.Join(p, k.Name), k, mixed)})
	}
	return en
}

// Places that only exist in Extirpate, for what has no folder on the map.
const (
	PlaceSystem = "macos:"
	PlaceHidden = "hidden:"
)

// hidden is what macOS counts as used but shows to nobody, without the part
// that it clears by itself when space is needed, which comes second.
func (m *DiskMap) hidden(v Volume) (rest, spare int64) {
	rest = max(0, v.Total-v.Free-v.System-m.Root.Size)
	spare = min(max(0, v.Spare), rest)
	return rest - spare, spare
}

// Complete adds to what macOS says about the disk what only measuring shows.
func (m *DiskMap) Complete(v Volume) Volume {
	m.mu.Lock()
	defer m.mu.Unlock()
	parts := map[string]int64{}
	for k, n := range v.Parts {
		parts[k] = n
	}
	for k, n := range m.assets {
		parts[k] += n
		v.System += n
	}
	v.Parts = parts
	_, v.Spare = m.hidden(v)
	return v
}

// assets measures what macOS downloads for itself. That is stored next to the
// person's own files, in a folder that the usual paths don't lead to.
func (w *walker) assets() map[string]int64 {
	out := map[string]int64{}
	dir := w.env.P("/System/Volumes/Data/System")
	info, err := os.Lstat(dir)
	if err != nil {
		return out
	}
	n := w.visit(dir, info, false)
	if n == nil {
		return out
	}
	out["Downloads"] = n.Size
	for _, name := range []string{"Library", "AssetsV2"} {
		i := slices.IndexFunc(n.Kids, func(k *Node) bool { return k.Name == name })
		if i < 0 {
			return out
		}
		n = n.Kids[i]
	}
	for _, k := range n.Kids {
		part := ""
		switch {
		case strings.Contains(k.Name, "SimulatorRuntime"):
			part = "Simulators"
		case strings.Contains(k.Name, "_UAF_"), strings.Contains(k.Name, "Siri"), strings.Contains(k.Name, "Trial"), strings.Contains(k.Name, "Linguistic"),
			strings.Contains(k.Name, "Speech"), strings.Contains(k.Name, "Voice"), strings.Contains(k.Name, "Generative"):
			part = "Intelligence"
		default:
			continue
		}
		out[part] += k.Size
		out["Downloads"] -= k.Size
	}
	return out
}

// system describes macOS itself, and what macOS counts but shows to nobody.
func (m *DiskMap) system(v Volume) (out []Entry) {
	if v.System > 0 {
		en := Entry{Path: PlaceSystem, Name: v.OS, Size: v.System, Kind: KindSystem, Open: len(v.Parts) > 1, Why: "This is macOS itself"}
		for _, x := range systemParts(v) {
			en.Kids = append(en.Kids, Tile{Name: x.Name, Size: x.Size, Kind: KindSystem})
		}
		out = append(out, en)
	}
	if rest, _ := m.hidden(v); rest >= smallest {
		out = append(out, Entry{Path: PlaceHidden, Name: "System data", Size: rest, Kind: KindHidden,
			Why: "macOS counts this but shows it to no app: snapshots, search indexes and other accounts"})
	}
	return out
}

func systemParts(v Volume) (out []Entry) {
	about := map[string][2]string{
		"System":       {"System files", "macOS runs from here, and nothing can change it"},
		"Preboot":      {"Start-up files and Safari", "your Mac needs these to start"},
		"VM":           {"Memory on disk", "macOS uses this when memory is full, and empties it by itself"},
		"Recovery":     {"Recovery", "repairs or reinstalls macOS when it can't start"},
		"Update":       {"Software updates", "macOS keeps this while it updates"},
		"Downloads":    {"Fonts, wallpapers and other extras", "macOS downloads these when it needs them"},
		"Intelligence": {"Siri, dictation and Apple Intelligence", "macOS downloads these when they are switched on in System Settings"},
		"Simulators":   {"Simulators for Xcode", "remove these in Xcode, under Settings > Components"},
	}
	for role, n := range v.Parts {
		if n < smallest {
			continue
		}
		out = append(out, Entry{Path: PlaceSystem + role, Name: about[role][0], Size: n, Kind: KindSystem, Why: about[role][1]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

func last[T any](s []T) T { return s[len(s)-1] }

// Whole is Look for the disk itself, with everything that takes up space on
// it, whether or not it has a place among the files.
func (m *DiskMap) Whole(v Volume) (*Folder, error) {
	f, err := m.Look(m.env.Root)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// The folder that only holds home folders says nothing by itself.
	mixed, users := m.mixed(), m.env.P("/Users")
	for i, en := range f.Entries {
		if en.Path == users && en.Open {
			n := last(m.find(users))
			f.Entries = slices.Delete(f.Entries, i, i+1)
			f.Rest += n.Size
			for _, k := range n.Kids {
				f.Entries = append(f.Entries, m.entry(filepath.Join(users, k.Name), k, mixed))
				f.Rest -= k.Size
			}
			break
		}
	}
	f.Entries = slices.DeleteFunc(f.Entries, func(en Entry) bool {
		if en.Size < smallest {
			f.Rest += en.Size
		}
		return en.Size < smallest
	})
	f.Entries = append(f.Entries, m.system(v)...)
	sort.SliceStable(f.Entries, func(i, j int) bool { return f.Entries[i].Size > f.Entries[j].Size })
	f.Size = f.Rest
	for _, en := range f.Entries {
		f.Size += en.Size
	}
	return f, nil
}

// LookSystem lists what macOS consists of.
func LookSystem(v Volume) *Folder {
	return &Folder{Path: PlaceSystem, Display: v.OS, Size: v.System, Entries: systemParts(v)}
}

// Largest lists the biggest things of one kind, wherever they are.
func (m *DiskMap) Largest(kind string, v Volume, most int) *Folder {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.env
	f := &Folder{Path: "kind:" + kind, Entries: []Entry{}}
	// These only group things. What is in them is worth listing.
	mixed, groups := m.mixed(), m.mixed()
	for _, d := range append(e.appDirs(), e.Lib("Application Support"), e.Lib("Containers"), e.Lib("Group Containers"), e.Lib("Caches"), e.Lib("Logs"),
		e.Lib("Developer"), e.Lib("Mobile Documents"), e.P("/Library/Caches"), e.P("/Library/Logs"), e.P("/Library/Developer"), e.P("/Users"), e.P("/private"), e.P("/private/var"),
		e.P("/opt"), e.P("/usr"), e.trash(), filepath.Join(e.Home, "Documents"), filepath.Join(e.Home, "Desktop"), filepath.Join(e.Home, "Downloads"),
		filepath.Join(e.Home, "Movies"), filepath.Join(e.Home, "Music"), filepath.Join(e.Home, "Pictures")) {
		groups[d] = true
	}
	var add func(p string, n *Node)
	add = func(p string, n *Node) {
		if groups[p] {
			for _, k := range n.Kids {
				add(filepath.Join(p, k.Name), k)
			}
		} else if e.kindOf(p) == kind {
			f.Entries = append(f.Entries, m.entry(p, n, mixed))
		}
	}
	add(e.Root, m.Root)
	if kind == KindSystem {
		f.Entries = append(f.Entries, systemParts(v)...)
	}
	for _, en := range m.system(v) {
		if kind == KindHidden && en.Kind == KindHidden {
			f.Entries = append(f.Entries, en)
		}
	}
	sort.SliceStable(f.Entries, func(i, j int) bool { return f.Entries[i].Size > f.Entries[j].Size })
	f.Size = m.shares(v)[kind]
	f.Rest = f.Size
	if len(f.Entries) > most {
		f.Entries = f.Entries[:most]
	}
	for _, en := range f.Entries {
		f.Rest -= en.Size
	}
	return f
}

// Look lists what is in a folder on the map.
func (m *DiskMap) Look(p string) (*Folder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := m.find(p)
	if path == nil {
		return nil, errors.New("that folder is not on the map")
	}
	n := last(path)
	f := &Folder{Path: p, Display: m.env.Pretty(p), Size: n.Size, Rest: n.Size, Entries: []Entry{}}
	for _, k := range n.Kids {
		f.Entries = append(f.Entries, m.entry(filepath.Join(p, k.Name), k, m.mixed()))
		f.Rest -= k.Size
	}
	return f, nil
}

// Kinds of storage, in the order they appear in the bar.
const (
	KindApps      = "apps"
	KindData      = "appdata"
	KindDocuments = "documents"
	KindMedia     = "media"
	KindDownloads = "downloads"
	KindClutter   = "clutter"
	KindOther     = "other"
	KindSystem    = "system"
	KindDeveloper = "developer"
	KindHidden    = "hidden"
)

func (e *Env) kindOf(p string) string {
	in := func(dirs ...string) bool {
		for _, d := range dirs {
			if p == d || inside(p, d) {
				return true
			}
		}
		return false
	}
	switch {
	case in(e.appDirs()...):
		return KindApps
	case in(e.Lib("Developer"), e.P("/Library/Developer"), e.P("/opt/homebrew"), e.P("/usr/local")):
		return KindDeveloper
	case in(e.P("/private"), e.P("/usr"), e.P("/bin"), e.P("/sbin"), e.P("/cores")):
		return KindSystem
	case in(e.Lib("Caches"), e.Lib("Logs"), filepath.Join(e.Home, ".Trash"), filepath.Join(e.Home, ".cache"), filepath.Join(e.Home, ".npm"),
		e.P("/Library/Caches"), e.P("/Library/Logs"), e.userVault(), e.rootVault()):
		return KindClutter
	case in(filepath.Join(e.Home, "Downloads")):
		return KindDownloads
	case in(filepath.Join(e.Home, "Movies"), filepath.Join(e.Home, "Music"), filepath.Join(e.Home, "Pictures")):
		return KindMedia
	case in(e.Lib("Mobile Documents"), e.Lib("CloudStorage")):
		return KindDocuments
	case in(e.Lib(), e.P("/Library")):
		return KindData
	case in(e.Home) && !strings.HasPrefix(strings.TrimPrefix(p, e.Home), "/."):
		return KindDocuments
	}
	return KindOther
}

// Shares adds the map up into the parts of the storage bar.
func (m *DiskMap) Shares(v Volume) map[string]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shares(v)
}

// mixed are the folders that hold several kinds, and have to be opened up.
func (m *DiskMap) mixed() map[string]bool {
	e := m.env
	return map[string]bool{e.Root: true, filepath.Dir(e.Home): true, e.Home: true, e.Lib(): true, e.P("/Library"): true,
		e.Lib("Application Support"): true, e.supportDir(): true, e.P("/Library/Application Support"): true, filepath.Dir(e.rootVault()): true,
		e.P("/opt"): true, e.P("/usr"): true}
}

func (m *DiskMap) shares(v Volume) map[string]int64 {
	e, out, mixed := m.env, map[string]int64{KindSystem: v.System}, m.mixed()
	var add func(p string, n *Node)
	add = func(p string, n *Node) {
		if !mixed[p] {
			out[e.kindOf(p)] += n.Size
			return
		}
		rest := n.Size
		for _, k := range n.Kids {
			add(filepath.Join(p, k.Name), k)
			rest -= k.Size
		}
		out[e.kindOf(p)] += rest
	}
	add(e.Root, m.Root)
	// What macOS counts but shows to nobody: snapshots, indexes, other volumes.
	known := int64(0)
	for _, n := range out {
		known += n
	}
	if rest := v.Total - v.Free - known; rest > 0 {
		out[KindHidden] += rest - min(max(0, v.Spare), rest)
	}
	return out
}

// standard folders must exist for macOS and apps to work normally.
var standard = map[string]bool{"desktop": true, "documents": true, "downloads": true, "movies": true, "music": true, "pictures": true,
	"public": true, "library": true, "applications": true, "sites": true, "parallels": false}

// remade are hidden folders whose contents tools fetch again when needed.
var remade = []string{".npm/_cacache", ".gradle/caches", ".cargo/registry", ".cocoapods/repos", ".pnpm-store", ".yarn/cache", ".bun/install/cache", ".m2/repository"}

// Removable decides what may be deleted from the storage map. It is a list of
// what is known to be the person's own, not of what is dangerous: anything
// not recognised stays.
func (e *Env) Removable(p string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return errors.New("not a plain path")
	}
	parent, base := filepath.Dir(p), strings.ToLower(filepath.Base(p))
	if real, err := filepath.EvalSymlinks(parent); err != nil || real != parent {
		return errors.New("its folder is reached through a link")
	}
	if systemProtected(p) {
		return errors.New("macOS needs this")
	}
	if inside(p, e.supportDir()) || p == e.supportDir() || p == filepath.Dir(e.rootVault()) || inside(p, filepath.Dir(e.rootVault())) {
		return errors.New("Extirpate keeps its own lists here")
	}
	low := strings.ToLower(p)
	for d := p; len(d) > 1; d = filepath.Dir(d) {
		switch strings.ToLower(filepath.Ext(d)) {
		case ".app":
			if !isApp(d) {
				continue
			}
			if d == p {
				return errors.New("uninstall it instead, so its other files go too")
			}
			return errors.New("part of an app")
		case ".photoslibrary", ".musiclibrary", ".tvlibrary", ".aplibrary", ".imovielibrary":
			return errors.New("a library with your photos, music or films; use its own app")
		}
	}
	apple := strings.Contains(low, "/com.apple.") || strings.Contains(low, ".com.apple.")

	switch {
	case inside(p, e.Lib()):
		rel := strings.TrimPrefix(p, e.Lib()+"/")
		top, rest, deeper := strings.Cut(rel, "/")
		if top == "Mobile Documents" || top == "CloudStorage" {
			return errors.New("synced; deleting it here would delete it everywhere")
		}
		if !deeper {
			return errors.New("macOS and your apps need this folder")
		}
		switch top {
		case "Developer":
			return nil
		case "iTunes":
			if strings.HasPrefix(rest, "iPhone Software Updates/") || strings.HasPrefix(rest, "iPad Software Updates/") {
				return nil
			}
		case "Application Support":
			if strings.HasPrefix(rest, "MobileSync/Backup/") {
				if strings.Count(rest, "/") == 2 {
					return nil
				}
				return errors.New("part of a backup")
			}
			return errors.New("an app keeps its data here; uninstall that app instead")
		case "Containers", "Group Containers", "HTTPStorages", "WebKit", "Saved Application State":
			return errors.New("an app keeps its data here; uninstall that app instead")
		case "Caches", "Logs":
			if apple || untouchable[base] {
				return errors.New("macOS keeps its own data here")
			}
			return nil
		}
		return errors.New("macOS and your apps need this folder")
	case inside(p, e.Home):
		rel := strings.TrimPrefix(low, strings.ToLower(e.Home)+"/")
		first, _, deeper := strings.Cut(rel, "/")
		if !deeper && standard[first] {
			return errors.New("macOS needs this folder; choose something inside it")
		}
		if first == "library" { // the disk ignores case, so this is the same folder
			return errors.New("macOS and your apps need this folder")
		}
		if strings.HasPrefix(first, ".") {
			for _, d := range remade {
				if in := filepath.Join(strings.ToLower(e.Home), d); low == in || inside(low, in) {
					return nil
				}
			}
			if deeper && (first == ".trash" || first == ".cache") {
				return nil
			}
			return errors.New("hidden, because other software relies on it")
		}
		return nil
	case p == e.Home:
		return errors.New("your home folder")
	case parent == e.P("/Users/Shared"):
		if untouchable[base] || strings.HasPrefix(base, ".") {
			return errors.New("macOS needs this")
		}
		return nil
	case inside(p, e.P("/Users")):
		return errors.New("belongs to another person on this Mac")
	case parent == e.P("/Library/Caches"), parent == e.P("/Library/Logs"):
		if apple || untouchable[base] {
			return errors.New("macOS needs this")
		}
		return nil
	case inside(p, e.P("/Library/Developer")):
		return errors.New("Xcode and its tools manage this; see Settings > Components in Xcode")
	case inside(p, e.P("/opt/homebrew")), inside(p, e.P("/usr/local")):
		return errors.New("managed by command-line tools such as Homebrew")
	}
	return errors.New("macOS needs this")
}
