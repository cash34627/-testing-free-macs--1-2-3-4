package core

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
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
	// Snapshots is how many copies of the disk Time Machine keeps on it. They
	// hold on to deleted files until macOS needs the space, or for a day.
	Snapshots int `json:"snapshots"`
}

func (e *Env) Volume() (v Volume) {
	data := e.P("/System/Volumes/Data")
	if !exists(data) {
		data = e.Root
	}
	var st syscall.Statfs_t
	if syscall.Statfs(data, &st) == nil {
		v.Total, v.Free = int64(st.Blocks)*int64(st.Bsize), int64(st.Bavail)*int64(st.Bsize)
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
	When   time.Time

	env *Env
	mu  sync.Mutex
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
	m := &DiskMap{Root: root, Hidden: w.hidden, Large: w.large, When: time.Now(), env: e}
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
}

type Folder struct {
	Path    string  `json:"path"`
	Display string  `json:"display"`
	Size    int64   `json:"size"`
	Entries []Entry `json:"entries"`
	Rest    int64   `json:"rest"` // files too small to list
}

// Look lists what is in a folder on the map.
func (m *DiskMap) Look(p string) (*Folder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := m.find(p)
	if path == nil {
		return nil, errors.New("that folder is not on the map")
	}
	n := path[len(path)-1]
	f := &Folder{Path: p, Display: m.env.Pretty(p), Size: n.Size, Rest: n.Size, Entries: []Entry{}}
	for _, k := range n.Kids {
		kp := filepath.Join(p, k.Name)
		en := Entry{Path: kp, Name: k.Name, Size: k.Size, Files: k.Files, Open: k.Dir && len(k.Kids) > 0, Used: k.Used, Kind: m.env.kindOf(kp)}
		en.App = isApp(kp)
		if err := m.env.Removable(kp); err != nil {
			en.Why = err.Error()
		}
		f.Entries = append(f.Entries, en)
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
	e, out := m.env, map[string]int64{KindSystem: v.System}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Only folders that hold several kinds have to be opened up.
	mixed := map[string]bool{e.Root: true, filepath.Dir(e.Home): true, e.Home: true, e.Lib(): true, e.P("/Library"): true,
		e.Lib("Application Support"): true, e.supportDir(): true, e.P("/Library/Application Support"): true, filepath.Dir(e.rootVault()): true}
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
		out[KindOther] += rest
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
	case inside(p, e.P("/opt/homebrew")), inside(p, e.P("/usr/local")):
		return errors.New("managed by command-line tools such as Homebrew")
	}
	return errors.New("macOS needs this")
}
